package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/stopwatch"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/mattn/go-runewidth"

	"github.com/go-task/task/v3/internal/taskevents"
)

type viewStatus int

const (
	statusPending viewStatus = iota
	statusRunning
	statusSuccess
	statusFailure
	statusSkipped
	statusUpToDate
	statusCancelled
)

const (
	maxTaskLines = 300
	maxTaskLine  = 1000
)

type taskView struct {
	name     string
	status   viewStatus
	start    time.Time
	end      time.Time
	exitCode int
	err      string

	lines    []string
	partial  string
	lastLine string
	warnings []string
	clk      stopwatch.Model
}

type palette struct {
	noColor bool
	running lipgloss.Style
	success lipgloss.Style
	failure lipgloss.Style
	skipped lipgloss.Style
	muted   lipgloss.Style
	warn    lipgloss.Style
	accent  lipgloss.Style
	sel     lipgloss.Style
}

func newPalette(noColor bool) palette {
	if noColor {
		return palette{
			noColor: true,
			running: lipgloss.NewStyle().Bold(true),
			success: lipgloss.NewStyle(),
			failure: lipgloss.NewStyle().Bold(true),
			skipped: lipgloss.NewStyle(),
			muted:   lipgloss.NewStyle(),
			warn:    lipgloss.NewStyle().Bold(true),
			accent:  lipgloss.NewStyle().Bold(true),
			sel:     lipgloss.NewStyle().Bold(true),
		}
	}
	return palette{
		running: lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Bold(true),
		success: lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
		failure: lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Bold(true),
		skipped: lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		muted:   lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		warn:    lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Bold(true),
		accent:  lipgloss.NewStyle().Bold(true),
		sel:     lipgloss.NewStyle().Background(lipgloss.Color("236")),
	}
}

type model struct {
	tasks         map[string]*taskView
	order         []string
	selected      int
	detailOff     int
	follow        bool
	width, height int

	startTime   time.Time
	finishedAt  time.Time
	final       bool
	success     bool
	keepLog     bool
	runErr      string
	logPath     string
	generation  int
	concurrency int
	noColor     bool
	pal         palette

	dropped *int64
	lastOut map[string]time.Time
	spin    spinner.Model

	onInterrupt func()
	interrupted bool
	failed      string
}

func newModel(concurrency int, noColor bool, logPath string) *model {
	return &model{
		tasks:       make(map[string]*taskView),
		follow:      true,
		selected:    0,
		detailOff:   0,
		concurrency: concurrency,
		noColor:     noColor,
		pal:         newPalette(noColor),
		logPath:     logPath,
		startTime:   time.Now(),
		dropped:     new(int64),
		lastOut:     make(map[string]time.Time),
		spin:        spinner.New(spinner.WithSpinner(spinner.Dot)),
	}
}

func (m *model) Init() tea.Cmd {
	return spinnerTick(m.spin)
}

func spinnerTick(m spinner.Model) tea.Cmd {
	return func() tea.Msg { return m.Tick() }
}

type batchMsg struct{ evs []taskevents.Event }
type fallbackMsg struct{}
type quitMsg struct{}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		return m, nil
	case batchMsg:
		var cmds []tea.Cmd
		for _, ev := range msg.evs {
			if cmd := m.apply(ev); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if len(cmds) == 0 {
			return m, nil
		}
		return m, tea.Batch(cmds...)
	case taskevents.Event:
		cmd := m.apply(msg)
		if msg.Kind == taskevents.RunFinished {
			if cmd == nil {
				return m, tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return quitMsg{} })
			}
			return m, tea.Batch(cmd, tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return quitMsg{} }))
		}
		return m, cmd
	case fallbackMsg:
		m.follow = false
		return m, tea.Quit
	case stopwatch.TickMsg:
		var cmds []tea.Cmd
		for _, v := range m.tasks {
			if v == nil {
				continue
			}
			var cmd tea.Cmd
			v.clk, cmd = v.clk.Update(msg)
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if len(cmds) == 0 {
			return m, nil
		}
		return m, tea.Batch(cmds...)
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case quitMsg:
		return m, tea.Quit
	case tea.KeyPressMsg:
		return m.updateKey(msg)
	}
	return m, nil
}

func (m *model) updateKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.Keystroke() {
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.detailOff += 5
	case "pgdown":
		m.detailOff = max(0, m.detailOff-5)
	case "g":
		m.selected = 0
		m.detailOff = 0
	case "G":
		m.selected = max(0, len(m.order)-1)
		m.detailOff = 0
	case "f":
		m.follow = !m.follow
		if m.follow {
			if len(m.order) > 0 {
				m.selectTask(m.order[len(m.order)-1])
			}
		}
	case "ctrl+c", "q":
		if m.onInterrupt != nil && !m.final {
			m.interrupted = true
			m.onInterrupt()
		} else {
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m *model) move(delta int) {
	if len(m.order) == 0 {
		return
	}
	m.selected = clamp(m.selected+delta, 0, len(m.order)-1)
	m.detailOff = 0
	m.follow = false
}

func (m *model) selectTask(name string) {
	if i := m.index(name); i >= 0 {
		m.selected = i
	}
}

func (m *model) index(name string) int {
	for i, n := range m.order {
		if n == name {
			return i
		}
	}
	return -1
}

func (m *model) apply(ev taskevents.Event) tea.Cmd {
	switch ev.Kind {
	case taskevents.RunStarted:
		m.tasks = make(map[string]*taskView)
		m.order = nil
		m.lastOut = make(map[string]time.Time)
		m.selected = 0
		m.detailOff = 0
		m.follow = true
		m.final = false
		m.success = false
		m.runErr = ""
		m.interrupted = false
		m.startTime = time.Now()
		m.finishedAt = time.Time{}
		m.generation = ev.Generation
		m.logPath = ev.LogPath
	case taskevents.RunFinished:
		m.final = true
		m.success = ev.Success
		m.keepLog = ev.KeepLog
		m.runErr = ev.Error
		m.interrupted = ev.Interrupted
		m.finishedAt = time.Now()
		if ev.Interrupted {
			// The run was cancelled: anything still running or marked failed
			// by the context shutdown is cancelled, not a real failure.
			for _, v := range m.tasks {
				if v.status == statusRunning || v.status == statusFailure {
					v.status = statusCancelled
				}
			}
		}
		if ev.LogPath != "" {
			m.logPath = ev.LogPath
		}
		// Show the failure (or the last task) in the detail pane.
		if !ev.Success {
			if m.failed != "" {
				m.selectTask(m.failed)
			} else if len(m.order) > 0 {
				m.selectTask(m.order[len(m.order)-1])
			}
		} else if len(m.order) > 0 {
			m.selectTask(m.order[len(m.order)-1])
		}
	case taskevents.TaskStart:
		v := m.task(ev.Task)
		v.status = statusRunning
		if !ev.StartTime.IsZero() {
			v.start = ev.StartTime
		} else {
			v.start = time.Now()
		}
		if m.follow {
			m.selectTask(ev.Task)
		}
		v.clk = stopwatch.New(stopwatch.WithInterval(250 * time.Millisecond))
		return v.clk.Start()
	case taskevents.TaskSuccess:
		v := m.task(ev.Task)
		v.status = statusSuccess
		v.end = ev.EndTime
		v.exitCode = ev.ExitCode
		if !v.start.IsZero() && !ev.EndTime.IsZero() {
			v.end = ev.EndTime
		}
	case taskevents.TaskFailure:
		v := m.task(ev.Task)
		v.status = statusFailure
		v.end = ev.EndTime
		v.exitCode = ev.ExitCode
		v.err = ev.Error
		m.failed = ev.Task
		m.selectTask(ev.Task)
		m.follow = false
	case taskevents.TaskSkipped, taskevents.TaskUpToDate, taskevents.TaskCancelled:
		v := m.task(ev.Task)
		switch ev.Kind {
		case taskevents.TaskSkipped:
			v.status = statusSkipped
		case taskevents.TaskUpToDate:
			v.status = statusUpToDate
		case taskevents.TaskCancelled:
			v.status = statusCancelled
		}
		v.end = ev.EndTime
		if ev.Error != "" {
			v.err = ev.Error
		}
	case taskevents.StepOutput:
		v := m.tasks[ev.Task]
		if v == nil {
			// Output before a start event (should not happen, but never lose it).
			v = m.task(ev.Task)
		}
		v.appendOutput(ev.Data)
		m.lastOut[ev.Task] = time.Now()
	case taskevents.StepExit:
		v := m.tasks[ev.Task]
		if v == nil {
			v = m.task(ev.Task)
		}
		if ev.ExitCode != 0 {
			v.warnings = append(v.warnings, fmt.Sprintf("command %s exited %d%s", shortStep(ev.Step), ev.ExitCode, stepSuffix(ev.Error)))
		}
	}
	var cmds []tea.Cmd
	for _, v := range m.tasks {
		if v.status != statusRunning && v.clk.Running() {
			cmds = append(cmds, v.clk.Stop())
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (m *model) task(name string) *taskView {
	if v, ok := m.tasks[name]; ok {
		return v
	}
	v := &taskView{name: name, status: statusPending}
	m.tasks[name] = v
	m.order = append(m.order, name)
	return v
}

func (v *taskView) appendOutput(data string) {
	if v == nil || data == "" {
		return
	}
	if v.partial != "" {
		data = v.partial + data
		v.partial = ""
	}
	parts := strings.Split(data, "\n")
	if strings.HasSuffix(data, "\n") {
		parts = parts[:len(parts)-1]
		v.partial = ""
	} else if len(parts) > 0 {
		v.partial = parts[len(parts)-1]
		parts = parts[:len(parts)-1]
	}
	for _, line := range parts {
		v.addLine(line)
	}
}

func (v *taskView) addLine(raw string) {
	line := truncate(stripANSI(raw), maxTaskLine)
	if len(v.lines) >= maxTaskLines {
		// Keep the tail; the log is the source of truth.
		n := max(0, len(v.lines)-(maxTaskLines-1))
		v.lines = append(v.lines[:0], v.lines[n:]...)
	}
	v.lines = append(v.lines, line)
	if strings.TrimSpace(line) != "" {
		v.lastLine = line
	}
}

func (v *taskView) elapsed() time.Duration {
	if v.status == statusRunning {
		if d := v.clk.Elapsed(); d > 0 {
			return d
		}
		if !v.start.IsZero() {
			return time.Since(v.start)
		}
		return 0
	}
	end := v.end
	if end.IsZero() {
		end = time.Now()
	}
	if v.start.IsZero() {
		return 0
	}
	return end.Sub(v.start)
}

// shortStep trims the task prefix from a step id for warnings.
func shortStep(step string) string {
	if i := strings.LastIndexByte(step, '#'); i >= 0 {
		return step[i+1:]
	}
	return step
}

func stepSuffix(err string) string {
	if err == "" {
		return ""
	}
	return ": " + truncate(err, 120)
}

// clamp is a small helper to keep the model logic readable.
func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (m *model) View() tea.View {
	return tea.NewView(m.render())
}

func (m *model) render() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	if m.final {
		return m.renderFinal()
	}
	return m.renderLive()
}

// renderLive shows the task list with live timings and recent output. While
// tasks run, the pane shows the chronological output of all tasks; once one
// is selected (or after a failure), it shows that task's output instead.
func (m *model) renderLive() string {
	rows := make([]string, 0, len(m.order))
	for _, name := range m.order {
		rows = append(rows, m.listRow(m.tasks[name]))
	}
	if len(rows) == 0 {
		return truncate(m.pal.muted.Render("waiting for tasks…"), m.width)
	}

	// Give the output pane at least 3 lines (blank, header, one line); the
	// list gets the rest.
	maxList := m.height * 2 / 5
	if maxList < 3 {
		maxList = 3
	}
	if maxList > len(rows) {
		maxList = len(rows)
	}
	if m.height-maxList < 3 {
		maxList = m.height - 3
	}
	if maxList < 1 {
		maxList = 1
	}
	if maxList > len(rows) {
		maxList = len(rows)
	}
	listLines := append([]string{}, rows[:maxList]...)
	if more := len(rows) - maxList; more > 0 {
		listLines = append(listLines, m.pal.muted.Render(fmt.Sprintf("+%d more", more)))
	}

	outH := m.height - len(listLines) - 1 // blank line before the pane
	if outH < 1 {
		outH = 1
	}
	header, body := m.outputPane()
	if avail := outH - 1; avail > 0 {
		if avail > len(body) {
			avail = len(body)
		}
		body = body[:avail]
	}
	lines := append(append([]string{}, listLines...), "")
	lines = append(lines, header)
	lines = append(lines, body...)
	return fitLines(lines, m.width, m.height)
}

// outputPane returns the pane header and the lines to show. In follow mode it
// shows only the active running task's output (the one that most recently
// produced output); otherwise it shows the selected task's output. Parallel
// tasks therefore don't turn into a wall of mixed output.
func (m *model) outputPane() (string, []string) {
	if m.follow {
		v := m.activeTask()
		if v == nil {
			if len(m.order) == 0 {
				return "output", nil
			}
			v = m.tasks[m.order[len(m.order)-1]]
		}
		body := m.taskBody(v)
		if len(body) == 0 {
			body = []string{m.pal.muted.Render("waiting for output…")}
		}
		return "output · " + v.name, body
	}
	if m.selected >= 0 && m.selected < len(m.order) {
		v := m.tasks[m.order[m.selected]]
		body := m.taskBody(v)
		if len(body) == 0 {
			body = []string{m.pal.muted.Render("waiting for output…")}
		}
		return "output · " + v.name, body
	}
	return "output", nil
}

// activeTask returns the running task that most recently produced output,
// falling back to the most recently started running task.
func (m *model) activeTask() *taskView {
	var best *taskView
	var bestTime time.Time
	for _, name := range m.order {
		v := m.tasks[name]
		if v.status != statusRunning {
			continue
		}
		if t := m.lastOut[name]; t.After(bestTime) {
			best, bestTime = v, t
		}
	}
	if best != nil {
		return best
	}
	for _, name := range m.order {
		v := m.tasks[name]
		if v.status == statusRunning && (best == nil || v.start.After(best.start)) {
			best = v
		}
	}
	return best
}

func (m *model) taskBody(v *taskView) []string {
	lines := append([]string{}, v.lines...)
	if v.partial != "" {
		lines = append(lines, v.partial)
	}
	return lines
}

// renderFinal keeps every executed task in the results, including fast ones,
// with timings. If the terminal is too short it keeps the earliest tasks and
// the footer and summarizes the remainder instead of dropping the head.
func (m *model) renderFinal() string {
	rows := make([]string, 0, len(m.order))
	for _, name := range m.order {
		rows = append(rows, m.listRow(m.tasks[name]))
	}
	footer := ""
	if !m.success {
		if m.interrupted {
			footer = m.pal.muted.Render("interrupted")
		} else if m.logPath != "" {
			footer = m.pal.muted.Render("log: " + truncate(m.logPath, m.width))
		}
	}
	total := len(rows)
	if footer != "" {
		total++
	}
	if total <= m.height {
		lines := rows
		if footer != "" {
			lines = append(lines, footer)
		}
		return fitLines(lines, m.width, m.height)
	}
	// Reserve the footer (if any) and one line for the "+N more" indicator.
	show := m.height - 1
	if footer != "" {
		show--
	}
	if show < 0 {
		show = 0
	}
	if show > len(rows) {
		show = len(rows)
	}
	hidden := len(rows) - show
	lines := append([]string{}, rows[:show]...)
	if hidden > 0 {
		lines = append(lines, m.pal.muted.Render(fmt.Sprintf("+%d more (see logs)", hidden)))
	}
	if footer != "" {
		lines = append(lines, footer)
	}
	return fitLines(lines, m.width, m.height)
}

const indicatorWidth = 2

func (m *model) listRow(v *taskView) string {
	name := v.name
	if v.status != statusRunning && v.status != statusFailure {
		name = m.pal.muted.Render(name)
	}
	return truncate(m.indicator(v)+name+" "+m.pal.muted.Render(m.duration(v)), m.width)
}

// indicator renders a fixed-width status cell so the task name column does
// not move as statuses change. Done/failed/running use check/cross/spinner;
// the other states use single-width symbols, all padded to the same width.
func (m *model) indicator(v *taskView) string {
	sym := "○"
	switch v.status {
	case statusSuccess:
		sym = "✓"
	case statusFailure:
		sym = "✗"
	case statusRunning:
		sym = m.spin.View()
	case statusUpToDate:
		sym = "≡"
	case statusSkipped:
		sym = "⊘"
	case statusCancelled:
		sym = "◌"
	}
	return m.statusStyle(v.status).Render(padIndicator(sym, indicatorWidth))
}

func padIndicator(s string, w int) string {
	if d := w - runewidth.StringWidth(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return runewidth.Truncate(s, w, "")
}

func (m *model) duration(v *taskView) string {
	switch v.status {
	case statusUpToDate:
		return "cached"
	case statusPending, statusSkipped:
		return "-"
	}
	return formatDuration(v.elapsed())
}

func formatDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func (m *model) statusStyle(s viewStatus) lipgloss.Style {
	switch s {
	case statusRunning:
		return m.pal.running
	case statusSuccess:
		return m.pal.success
	case statusFailure:
		return m.pal.failure
	case statusSkipped, statusUpToDate, statusCancelled:
		return m.pal.skipped
	default:
		return m.pal.muted
	}
}

// ---------------------------------------------------------------------------
// Small text helpers
// ---------------------------------------------------------------------------

func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	return runewidth.Truncate(s, w-1, "…")
}

func fitLines(lines []string, w, h int) string {
	if h <= 0 {
		return ""
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	for i := range lines {
		lines[i] = truncate(lines[i], w)
	}
	return strings.Join(lines, "\n")
}

// stripANSI removes CSI/OSC escape sequences so child colors cannot corrupt
// the layout. The log keeps the raw bytes.
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				b.WriteByte(s[i])
			} else {
				b.WriteRune(r)
			}
			i += size
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '[':
			j := i + 2
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
			i = j
		case ']':
			j := i + 2
			for j < len(s) {
				if s[j] == 0x07 {
					j++
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
			i = j
		default:
			i += 2
		}
	}
	return b.String()
}
