package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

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
	}
}

func (m *model) Init() tea.Cmd {
	return tea.Every(250*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

type tickMsg struct{}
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
		for _, ev := range msg.evs {
			m.apply(ev)
		}
		return m, nil
	case taskevents.Event:
		m.apply(msg)
		if msg.Kind == taskevents.RunFinished {
			// Leave the final frame on screen for a moment before exiting so
			// it is definitely rendered (and captured) before the program stops.
			return m, tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return quitMsg{} })
		}
		return m, nil
	case fallbackMsg:
		m.follow = false
		return m, tea.Quit
	case tickMsg:
		return m, nil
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

func (m *model) apply(ev taskevents.Event) {
	switch ev.Kind {
	case taskevents.RunStarted:
		m.tasks = make(map[string]*taskView)
		m.order = nil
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
	case taskevents.StepExit:
		v := m.tasks[ev.Task]
		if v == nil {
			v = m.task(ev.Task)
		}
		if ev.ExitCode != 0 {
			v.warnings = append(v.warnings, fmt.Sprintf("command %s exited %d%s", shortStep(ev.Step), ev.ExitCode, stepSuffix(ev.Error)))
		}
	}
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
	return m.renderList()
}

// renderList is the minimal, buildx-style view: just the tasks and their
// status. No header, counters, footer or detail pane.
func (m *model) renderList() string {
	if len(m.order) == 0 {
		if m.final {
			return ""
		}
		return truncate(m.pal.muted.Render("waiting for tasks…"), m.width)
	}
	rows := make([]string, 0, len(m.order))
	for _, name := range m.order {
		rows = append(rows, m.listRow(m.tasks[name]))
	}
	// Fit the terminal: show the most recent tasks when there are more than
	// a terminal can display.
	if len(rows) > m.height {
		rows = rows[len(rows)-m.height:]
	}
	lines := rows
	if m.final && !m.success {
		if m.interrupted {
			lines = append(lines, "")
			lines = append(lines, m.pal.muted.Render("interrupted"))
		} else if m.logPath != "" {
			lines = append(lines, "")
			lines = append(lines, m.pal.muted.Render("log: "+truncate(m.logPath, m.width)))
		}
	}
	return fitLines(lines, m.width, m.height)
}

func (m *model) listRow(v *taskView) string {
	label := statusLabel(v.status)
	style := m.statusStyle(v.status)
	name := v.name
	if v.status != statusRunning && v.status != statusFailure {
		name = m.pal.muted.Render(name)
	}
	line := style.Render(label) + " " + name
	if v.status == statusRunning {
		line = m.pal.accent.Render(line)
	}
	return truncate(line, m.width)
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

func statusLabel(s viewStatus) string {
	switch s {
	case statusRunning:
		return "RUNNING"
	case statusSuccess:
		return "OK"
	case statusFailure:
		return "FAIL"
	case statusSkipped:
		return "SKIP"
	case statusUpToDate:
		return "UPDATED"
	case statusCancelled:
		return "CANCEL"
	default:
		return "PENDING"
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
