package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

	lines           []string
	partial         string
	lastLine        string
	warnings        []string
	outputTruncated bool
	clk             stopwatch.Model
}

type palette struct {
	noColor   bool
	running   lipgloss.Style
	success   lipgloss.Style
	failure   lipgloss.Style
	skipped   lipgloss.Style
	upToDate  lipgloss.Style
	cancelled lipgloss.Style
	muted     lipgloss.Style
	output    lipgloss.Style
	white     lipgloss.Style
	warn      lipgloss.Style
	accent    lipgloss.Style
	sel       lipgloss.Style
}

func newPalette(noColor bool) palette {
	if noColor {
		return palette{
			noColor:   true,
			running:   lipgloss.NewStyle().Bold(true),
			success:   lipgloss.NewStyle(),
			failure:   lipgloss.NewStyle().Bold(true),
			skipped:   lipgloss.NewStyle(),
			upToDate:  lipgloss.NewStyle(),
			cancelled: lipgloss.NewStyle().Bold(true),
			muted:     lipgloss.NewStyle(),
			output:    lipgloss.NewStyle(),
			white:     lipgloss.NewStyle(),
			warn:      lipgloss.NewStyle().Bold(true),
			accent:    lipgloss.NewStyle().Bold(true),
			sel:       lipgloss.NewStyle().Bold(true),
		}
	}
	return palette{
		running:   lipgloss.NewStyle(),
		success:   lipgloss.NewStyle().Foreground(lipgloss.Color("12")),
		failure:   lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Bold(true),
		skipped:   lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		upToDate:  lipgloss.NewStyle().Foreground(lipgloss.Color("14")),
		cancelled: lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Bold(true),
		muted:     lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		output:    lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		white:     lipgloss.NewStyle().Foreground(lipgloss.Color("15")),
		warn:      lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Bold(true),
		accent:    lipgloss.NewStyle().Bold(true),
		sel:       lipgloss.NewStyle().Background(lipgloss.Color("236")),
	}
}

type model struct {
	mu sync.Mutex

	tasks         map[string]*taskView
	order         []string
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

	logDisplay string
}

func newModel(concurrency int, noColor bool, logPath string) *model {
	return &model{
		tasks:       make(map[string]*taskView),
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

// configure attaches the display log directory. It is called by
// Runner.NewRunner; tests use it to render without a runner.
func (m *model) configure(logDisplay string) {
	m.logDisplay = logDisplay
}

func (m *model) Init() tea.Cmd {
	return spinnerTick(m.spin)
}

func spinnerTick(m spinner.Model) tea.Cmd {
	return func() tea.Msg { return m.Tick() }
}

type fallbackMsg struct{}
type refreshMsg struct{}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		return m, nil
	case refreshMsg:
		return m, nil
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
	case tea.KeyPressMsg:
		return m.updateKey(msg)
	}
	return m, nil
}

// updateKey handles the only interactive key: Ctrl+C cancels the run. There is
// deliberately no task selection/navigation, matching buildkit's non-interactive
// progress view.
func (m *model) updateKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.Keystroke() != "ctrl+c" {
		return m, nil
	}
	if m.onInterrupt != nil && !m.final {
		m.interrupted = true
		m.onInterrupt()
	} else {
		return m, tea.Quit
	}
	return m, nil
}

func (m *model) apply(ev taskevents.Event) tea.Cmd {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch ev.Kind {
	case taskevents.RunStarted:
		m.tasks = make(map[string]*taskView)
		m.order = nil
		m.lastOut = make(map[string]time.Time)
		m.failed = ""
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
	case taskevents.TaskStart:
		v := m.task(ev.Task)
		v.status = statusRunning
		if !ev.StartTime.IsZero() {
			v.start = ev.StartTime
		} else {
			v.start = time.Now()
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
	stripped := stripANSI(raw)
	if visibleWidth(stripped) > maxTaskLine {
		v.outputTruncated = true
	}
	line := truncate(stripped, maxTaskLine)
	if len(v.lines) >= maxTaskLines {
		// Keep the tail; the log is the source of truth.
		v.outputTruncated = true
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

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (m *model) View() tea.View {
	v := tea.NewView(m.render())
	// Use the alternate screen so the live frames never land in the normal
	// scrollback. Bubble Tea restores the previous screen when the program
	// quits; Stop then prints the plain final report on that screen.
	v.AltScreen = true
	return v
}

func (m *model) render() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	if m.final {
		return m.renderFinal()
	}
	return m.renderLive()
}

// renderLive shows every task row and, for every running or failed task,
// its recent output. Completed tasks stay visible; output is truncated
// per task, never by dropping task rows.
func (m *model) renderLive() string {
	for _, budget := range []int{4, 2, 1, 0} {
		lines := m.liveLines(budget)
		if len(lines) <= m.height {
			if budget < 4 && len(lines) < m.height {
				lines = append(lines, m.pal.muted.Render("output truncated (terminal too short)"))
			}
			return fitLines(lines, m.width, m.height)
		}
	}
	base := m.liveBaseRows()
	if len(base) <= m.height-1 {
		return fitLines(append(base, m.pal.muted.Render("output hidden (terminal too short)")), m.width, m.height)
	}
	if len(base) <= m.height {
		return fitLines(base, m.width, m.height)
	}
	hidden := len(base) - (m.height - 1)
	indicator := m.pal.muted.Render(fmt.Sprintf("+%d more above (terminal too short)", hidden))
	tail := base[len(base)-(m.height-1):]
	return fitLines(append([]string{indicator}, tail...), m.width, m.height)
}

func (m *model) liveLines(budget int) []string {
	lines := make([]string, 0, len(m.order)*2)
	for _, name := range m.order {
		v := m.tasks[name]
		lines = append(lines, m.listRow(v))
		if v.status != statusRunning && v.status != statusFailure {
			continue
		}
		for _, line := range m.outputLines(v, budget) {
			// Indent gray output so it doesn't collide with the task row
			// column (skipped/cancelled rows start at column 0).
			lines = append(lines, m.pal.output.Render("    "+line))
		}
	}
	return lines
}

func (m *model) liveBaseRows() []string {
	lines := make([]string, 0, len(m.order))
	for _, name := range m.order {
		lines = append(lines, m.listRow(m.tasks[name]))
	}
	return lines
}

// renderFinal renders the complete final frame: every task in internal order,
// followed by failure blocks. It never summarizes or drops tasks because the
// terminal is short. The plain report printed after the TUI exits is
// finalReport; it also includes output beyond the in-memory cap by reading the
// per-task logs.
func (m *model) renderFinal() string {
	return strings.Join(m.finalFull(), "\n")
}

func (m *model) finalFull() []string {
	lines := make([]string, 0, len(m.order)*2)
	for _, name := range m.order {
		v := m.tasks[name]
		if v == nil {
			continue
		}
		if v.status == statusFailure {
			continue
		}
		lines = append(lines, m.listRow(v))
	}
	for _, name := range m.order {
		v := m.tasks[name]
		if v == nil || v.status != statusFailure {
			continue
		}
		lines = append(lines, m.failureBlock(v)...)
	}
	if m.interrupted {
		lines = append(lines, m.pal.muted.Render("interrupted"))
	}
	return lines
}

func (m *model) failureBlock(v *taskView) []string {
	lines := []string{m.listRow(v)}
	if v.err != "" {
		lines = append(lines, m.pal.white.Render("error: "+truncate(v.err, m.width)))
	}
	for _, line := range m.allOutputLines(v) {
		lines = append(lines, m.pal.white.Render(line))
	}
	if v.outputTruncated {
		// The in-memory tail is capped; the log holds the rest.
		if p := m.logPathFor(v.name); p != "" {
			lines = append(lines, m.pal.white.Render("log: "+p))
		}
	}
	return lines
}

// finalReport returns the complete final screen as plain text (no ANSI).
// Unlike the renderer it never truncates or summarizes: every task is listed
// in internal order and every failure block includes the task's full output
// from its log (or the in-memory tail when the log is unavailable).
func (m *model) finalReport(logDir string) string {
	return joinReportLines(m.finalReportLines(logDir, false))
}

// finalReportColor is the report the TUI prints on exit: the same complete,
// untruncated report with status colors. With noColor the palette styles are
// plain, so the output remains plain.
func (m *model) finalReportColor(logDir string) string {
	return joinReportLines(m.finalReportLines(logDir, true))
}

func joinReportLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// finalReportLines builds the complete final report. When styled is true the
// rows, errors, output and log paths use the status palette; otherwise they
// are plain text. Output is never truncated or summarized.
func (m *model) finalReportLines(logDir string, styled bool) []string {
	row := func(v *taskView) string {
		if styled {
			return m.listRow(v)
		}
		return m.plainRow(v)
	}
	styledLine := func(s string) string {
		if styled {
			return m.pal.white.Render(s)
		}
		return s
	}
	out := make([]string, 0, len(m.order))
	failures := make([]*taskView, 0)
	for _, name := range m.order {
		v := m.tasks[name]
		if v == nil {
			continue
		}
		if v.status == statusFailure {
			failures = append(failures, v)
			continue
		}
		out = append(out, row(v))
	}
	for _, v := range failures {
		out = append(out, row(v))
		if v.err != "" {
			out = append(out, styledLine("error: "+v.err))
		}
		lines, ok := m.logOutputLines(v, logDir)
		if !ok {
			lines = m.allOutputLines(v)
			if p := m.logPathFor(v.name); p != "" {
				out = append(out, styledLine("log: "+p))
			}
		}
		for _, l := range lines {
			out = append(out, styledLine(l))
		}
	}
	if m.interrupted {
		if styled {
			out = append(out, m.pal.muted.Render("interrupted"))
		} else {
			out = append(out, "interrupted")
		}
	}
	return out
}

// plainRow is the uncolored form of a task row.
func (m *model) plainRow(v *taskView) string {
	return stripANSI(m.indicator(v)) + v.name + " " + m.duration(v)
}

// logOutputLines returns the full task log, or ok=false when the log is
// unavailable so the caller can fall back to the in-memory output.
func (m *model) logOutputLines(v *taskView, logDir string) ([]string, bool) {
	if logDir == "" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(logDir, safeTaskName(v.name)+".log"))
	if err != nil {
		return nil, false
	}
	return parseTaskLog(string(data)), true
}

// parseTaskLog strips the per-task log header and [out]/[err] stream
// prefixes, leaving the task's own output.
func parseTaskLog(data string) []string {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	lines := strings.Split(data, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	if len(lines) > 0 && strings.HasPrefix(lines[0], "# task ") {
		lines = lines[1:]
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		line = strings.TrimPrefix(line, "[out] ")
		line = strings.TrimPrefix(line, "[err] ")
		out = append(out, line)
	}
	return out
}

func (m *model) logPathFor(task string) string {
	if m.logDisplay == "" {
		return ""
	}
	return filepath.Join(m.logDisplay, safeTaskName(task)+".log")
}

func (m *model) allOutputLines(v *taskView) []string {
	lines := append([]string{}, v.lines...)
	if v.partial != "" {
		lines = append(lines, v.partial)
	}
	return lines
}

func (m *model) outputLines(v *taskView, n int) []string {
	if n <= 0 {
		return nil
	}
	lines := m.allOutputLines(v)
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

const indicatorWidth = 2

func (m *model) listRow(v *taskView) string {
	style := m.statusStyle(v.status)
	return truncate(m.indicator(v)+style.Render(v.name)+" "+style.Render(m.duration(v)), m.width)
}

// indicator renders a fixed-width status cell so the task name column does
// not move as statuses change. Done/failed/running use check/cross/spinner;
// the other states use single-width symbols, all padded to the same width.
func (m *model) indicator(v *taskView) string {
	if v.status == statusRunning {
		return m.pal.accent.Render(padIndicator(m.spin.View(), indicatorWidth))
	}
	sym := "○"
	switch v.status {
	case statusSuccess:
		sym = "✓"
	case statusFailure:
		sym = "✗"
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
	case statusUpToDate:
		return m.pal.upToDate
	case statusSkipped:
		return m.pal.skipped
	case statusCancelled:
		return m.pal.cancelled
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
	if visibleWidth(s) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	var b strings.Builder
	vis := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			// Preserve ANSI sequences so styled text keeps its color.
			j := i + 1
			if j < len(s) && s[j] == '[' {
				k := j + 1
				for k < len(s) && !(s[k] >= 0x40 && s[k] <= 0x7e) {
					k++
				}
				if k < len(s) {
					k++
				}
				b.WriteString(s[i:k])
				i = k
				continue
			}
			if j < len(s) && s[j] == ']' {
				k := j + 1
				for k < len(s) {
					if s[k] == 0x07 {
						k++
						break
					}
					if s[k] == 0x1b && k+1 < len(s) && s[k+1] == '\\' {
						k += 2
						break
					}
					k++
				}
				b.WriteString(s[i:k])
				i = k
				continue
			}
			b.WriteString(s[i : i+2])
			i += 2
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := runewidth.RuneWidth(r)
		if vis+rw > w-1 {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		vis += rw
		i += size
	}
	return b.String()
}

func visibleWidth(s string) int {
	return runewidth.StringWidth(stripANSI(s))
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
