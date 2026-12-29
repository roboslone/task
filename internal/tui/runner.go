package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"mvdan.cc/sh/v3/interp"

	"github.com/go-task/task/v3/internal/taskevents"
)

// ---------------------------------------------------------------------------
// Per-command writers
// ---------------------------------------------------------------------------

type stepWriter struct {
	r      *Runner
	task   string
	step   string
	stream string

	mu      sync.Mutex
	pending []byte
}

func (w *stepWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.pending = append(w.pending, p...)
	var complete strings.Builder
	for {
		i := strings.IndexByte(string(w.pending), '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSuffix(string(w.pending[:i]), "\r")
		w.pending = w.pending[i+1:]
		w.r.logTaskLine(w.task, w.stream, line)
		complete.WriteString(line)
		complete.WriteByte('\n')
	}

	// Emit complete lines now; the final partial line is emitted by flush so it
	// is not emitted twice (which used to concatenate duplicate lines).
	if data := complete.String(); data != "" {
		w.r.emitStepOutput(w.task, w.step, w.stream, data)
	}

	// Pathological output without newlines (progress bars, logs on one line):
	// bound memory by dropping the live tail, never the log.
	if len(w.pending) > 64*1024 {
		line := strings.TrimSuffix(string(w.pending), "\r")
		w.pending = nil
		w.r.logTaskLine(w.task, w.stream, line)
		w.r.emitStepOutput(w.task, w.step, w.stream, line+"\n")
	}
	return len(p), nil
}

func (w *stepWriter) flush(err error) {
	w.mu.Lock()
	if len(w.pending) > 0 {
		line := strings.TrimSuffix(string(w.pending), "\r")
		w.pending = nil
		w.r.logTaskLine(w.task, w.stream, line)
		w.r.emitStepOutput(w.task, w.step, w.stream, line+"\n")
	}
	w.mu.Unlock()
}

func (w *stepWriter) close(err error) {
	w.flush(err)
	w.r.Emit(taskevents.Event{
		Kind:     taskevents.StepExit,
		Task:     w.task,
		Step:     w.step,
		Stream:   w.stream,
		ExitCode: exitCode(err),
		Error:    errText(err),
		Status:   stepStatus(err),
	})
}

// ---------------------------------------------------------------------------
// Runner / capture
// ---------------------------------------------------------------------------

// Options configures a Runner. Logs are written one file per task under
// LogDir; LogDisplay is the path shown in the UI (relative to the task
// directory, e.g. "logs").
type Options struct {
	LogDir      string
	LogDisplay  string
	Concurrency int
	NoColor     bool
}

// Runner is the TUI front-end and the command capture installed on the
// executor. It implements taskevents.Capture.
type Runner struct {
	opts Options

	events chan taskevents.Event
	prog   *tea.Program
	model  *model

	stepsMu sync.Mutex
	steps   map[string]*stepWriter

	logsMu   sync.Mutex
	taskLogs map[string]*os.File

	dropped   int64
	dead      atomic.Bool
	fallback  atomic.Bool
	exited    chan struct{}
	exitedOne sync.Once

	finalMu   sync.Mutex
	finalized chan struct{}
	finalText string
	finalDone bool

	stateMu  sync.Mutex
	failed   string
	lastTask string

	diagMu sync.Mutex
	diag   bytes.Buffer
}

// NewRunner creates the runner but does not start the terminal UI. Logs are
// created per task when it starts.
func NewRunner(opts Options) (*Runner, error) {
	if opts.LogDir == "" {
		opts.LogDir = "logs"
	}
	if opts.LogDisplay == "" {
		opts.LogDisplay = "logs"
	}
	if err := os.MkdirAll(opts.LogDir, 0o755); err != nil {
		return nil, err
	}
	r := &Runner{
		opts:      opts,
		events:    make(chan taskevents.Event, 1024),
		taskLogs:  make(map[string]*os.File),
		steps:     make(map[string]*stepWriter),
		exited:    make(chan struct{}),
		finalized: make(chan struct{}),
	}
	r.model = newModel(opts.Concurrency, opts.NoColor, "")
	r.model.dropped = &r.dropped
	r.model.logDir = opts.LogDir
	r.model.configure(opts.LogDisplay)
	r.prog = tea.NewProgram(r.model,
		tea.WithInput(os.Stdin),
		tea.WithOutput(os.Stdout),
	)
	go r.applier()
	return r, nil
}

// Start launches the Bubble Tea program in its own goroutine so the executor
// can keep running on the caller's goroutine.
func (r *Runner) Start() {
	go func() {
		if _, runErr := r.prog.Run(); runErr != nil {
			// The terminal went away or the program crashed. Keep writing to
			// the log and let the executor fall back to plain output.
			r.dead.Store(true)
		}
		r.exitedOne.Do(func() { close(r.exited) })
	}()
}

// Active reports whether the TUI still owns the terminal and should be used.
func (r *Runner) Active() bool {
	return !r.dead.Load() && !r.fallback.Load()
}

// Fallback leaves TUI mode and waits for the terminal to be restored. It is
// called when an interactive task is discovered mid-run or the UI dies.
func (r *Runner) Fallback() error {
	if !r.Active() {
		return nil
	}
	r.fallback.Store(true)
	r.prog.Send(fallbackMsg{})
	select {
	case <-r.exited:
	case <-time.After(3 * time.Second):
		r.prog.Kill()
		<-r.exited
	}
	return nil
}

// finalize builds the plain report and closes the channel Stop waits on.
// It runs once per run; RunStarted resets it for watch reruns.
func (r *Runner) finalize() {
	r.finalMu.Lock()
	defer r.finalMu.Unlock()
	if r.finalDone {
		return
	}
	r.finalDone = true
	r.finalText = r.model.finalReportColor(r.opts.LogDir)
	// Publish the same report to the model so the transient alternate-screen
	// final frame matches what Stop prints after restoring the normal screen.
	r.model.mu.Lock()
	r.model.finalText = r.finalText
	r.model.mu.Unlock()
	close(r.finalized)
}

func (r *Runner) resetFinal() {
	r.finalMu.Lock()
	defer r.finalMu.Unlock()
	r.finalText = ""
	r.finalDone = false
	r.finalized = make(chan struct{})
}

// Quit quits the UI and restores the terminal without printing a final report.
// It is used for the third interrupt, mirroring plain mode's forced shutdown.
func (r *Runner) Quit() {
	select {
	case <-r.exited:
	default:
		r.prog.Quit()
		select {
		case <-r.exited:
		case <-time.After(2 * time.Second):
			r.prog.Kill()
			<-r.exited
		}
	}
}

// Stop quits the UI, closes the per-task log files, and prints the complete
// plain final report. The report is built by finalize from the RunFinished
// event; the terminal is cleared first so the report is the last thing on
// screen. The terminal scrolls when the report is taller than the screen:
// nothing is summarized or dropped.
func (r *Runner) Stop(success bool) {
	r.finalMu.Lock()
	finalized := r.finalized
	r.finalMu.Unlock()

	select {
	case <-finalized:
	case <-time.After(2 * time.Second):
	}
	// Re-read after the run finished: Stop can grab the fields before the
	// applier builds the report, and the channel close is the signal that
	// the report is complete.
	r.finalMu.Lock()
	finalText := r.finalText
	r.finalMu.Unlock()
	select {
	case <-r.exited:
	case <-time.After(2 * time.Second):
		r.prog.Quit()
		select {
		case <-r.exited:
		case <-time.After(2 * time.Second):
			r.prog.Kill()
			<-r.exited
		}
	}

	r.logsMu.Lock()
	for task, f := range r.taskLogs {
		_ = f.Close()
		delete(r.taskLogs, task)
	}
	r.logsMu.Unlock()

	if finalText != "" {
		fmt.Print("\x1b[2J\x1b[H")
		fmt.Print(finalText)
	}
}

// Write implements io.Writer for executor diagnostics (logger output). It is
// kept in a bounded buffer that cmd/task prints on failure. In TUI mode the
// logger must not write to the live screen.
func (r *Runner) Write(p []byte) (int, error) {
	r.diagMu.Lock()
	r.diag.Write(p)
	if r.diag.Len() > 64*1024 {
		// Keep the tail; the beginning is the least useful.
		b := r.diag.Bytes()
		r.diag.Reset()
		r.diag.Write(b[len(b)-32*1024:])
	}
	r.diagMu.Unlock()
	return len(p), nil
}

func (r *Runner) Diagnostics() string {
	r.diagMu.Lock()
	defer r.diagMu.Unlock()
	return r.diag.String()
}

func safeTaskName(task string) string {
	return strings.NewReplacer("/", "_", "\\", "_").Replace(task)
}

func taskLogPath(dir, task string) string {
	return filepath.Join(dir, safeTaskName(task)+".log")
}

// taskFileLocked returns the open log for task, creating it if needed. The
// caller must hold r.logsMu.
func (r *Runner) taskFileLocked(task string, truncate bool) *os.File {
	if f, ok := r.taskLogs[task]; ok {
		return f
	}
	if r.taskLogs == nil {
		r.taskLogs = make(map[string]*os.File)
	}
	flags := os.O_CREATE | os.O_WRONLY
	if truncate {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_APPEND
	}
	f, err := os.OpenFile(taskLogPath(r.opts.LogDir, task), flags, 0o644)
	if err != nil {
		return nil
	}
	r.taskLogs[task] = f
	if truncate {
		fmt.Fprintf(f, "# task %s\n", task)
	}
	return f
}

// resetTaskLog truncates the log for a task at the start of a new run.
func (r *Runner) resetTaskLog(task string) {
	r.logsMu.Lock()
	defer r.logsMu.Unlock()
	if f, ok := r.taskLogs[task]; ok {
		_ = f.Close()
		delete(r.taskLogs, task)
	}
	r.taskFileLocked(task, true)
}

// removeTaskLog deletes a task's log. Used for up-to-date tasks, which ran no
// commands and therefore have no new output to log.
func (r *Runner) removeTaskLog(task string) {
	r.logsMu.Lock()
	defer r.logsMu.Unlock()
	if f, ok := r.taskLogs[task]; ok {
		_ = f.Close()
		delete(r.taskLogs, task)
	}
	_ = os.Remove(taskLogPath(r.opts.LogDir, task))
}

// logTaskLine appends one complete line to the task's log.
func (r *Runner) logTaskLine(task, stream, line string) {
	r.logsMu.Lock()
	defer r.logsMu.Unlock()
	f := r.taskFileLocked(task, false)
	if f == nil {
		return
	}
	fmt.Fprintf(f, "[%s] %s\n", stream, line)
}

// FailureLogPath returns the display path of the log for the failed task (or
// the last started task when the run was interrupted), or empty if there is
// no log to show.
func (r *Runner) FailureLogPath() string {
	r.stateMu.Lock()
	task := r.failed
	if task == "" {
		task = r.lastTask
	}
	r.stateMu.Unlock()
	if task == "" {
		return ""
	}
	real := taskLogPath(r.opts.LogDir, task)
	if _, err := os.Stat(real); err != nil {
		return ""
	}
	display := r.opts.LogDisplay
	if display == "" {
		display = r.opts.LogDir
	}
	return filepath.Join(display, safeTaskName(task)+".log")
}

// LogPath implements taskevents.Capture: the log for the failed (or last
// started) task, which is what the UI shows on failure.
func (r *Runner) LogPath() string {
	return r.FailureLogPath()
}

func (r *Runner) emitStepOutput(task, step, stream, data string) {
	r.Emit(taskevents.Event{
		Kind:   taskevents.StepOutput,
		Task:   task,
		Step:   step,
		Stream: stream,
		Data:   data,
	})
}

func (r *Runner) Emit(ev taskevents.Event) {
	switch ev.Kind {
	case taskevents.RunStarted:
		r.stateMu.Lock()
		r.failed = ""
		r.lastTask = ""
		r.stateMu.Unlock()
	case taskevents.TaskStart:
		r.stateMu.Lock()
		r.lastTask = ev.Task
		r.stateMu.Unlock()
		r.resetTaskLog(ev.Task)
	case taskevents.TaskFailure:
		r.stateMu.Lock()
		r.failed = ev.Task
		r.stateMu.Unlock()
	case taskevents.TaskUpToDate:
		r.removeTaskLog(ev.Task)
	}
	// All events (including lifecycle) go through the single applier goroutine,
	// which applies them in order to the model and renders from that state.
	// The program never receives raw events, so a full output queue cannot
	// delay or drop a task's lifecycle/final state.
	select {
	case r.events <- ev:
	default:
		atomic.AddInt64(&r.dropped, 1)
	}
}

// SetInterruptHandler wires the UI's Ctrl-C to the executor's context
// cancellation (and, via the flag, the non-zero exit status).
func (r *Runner) SetInterruptHandler(f func()) {
	r.model.onInterrupt = f
}

// Finish reports the end of the run to the UI. The final frame is left on
// screen and the program exits shortly after.
func (r *Runner) Finish(success bool, err error, interrupted bool) {
	logPath := ""
	if !success && !interrupted {
		logPath = r.FailureLogPath()
	}
	r.Emit(taskevents.Event{
		Kind:        taskevents.RunFinished,
		Success:     success,
		Interrupted: interrupted,
		Error:       errText(err),
		LogPath:     logPath,
		Generation:  r.model.generation,
	})
}

func (r *Runner) StepWriter(task, step, stream string) io.Writer {
	key := stepKey(task, step, stream)
	r.stepsMu.Lock()
	defer r.stepsMu.Unlock()
	w := r.steps[key]
	if w == nil {
		w = &stepWriter{r: r, task: task, step: step, stream: stream}
		r.steps[key] = w
	}
	return w
}

func (r *Runner) CloseStep(task, step string, err error) {
	// The stream is not part of the key for closing: flush both streams, then
	// emit a single StepExit for the command (closing each stream separately
	// would otherwise duplicate the exit status).
	var writers []*stepWriter
	for _, stream := range []string{"out", "err"} {
		key := stepKey(task, step, stream)
		r.stepsMu.Lock()
		w := r.steps[key]
		delete(r.steps, key)
		r.stepsMu.Unlock()
		if w != nil {
			writers = append(writers, w)
		}
	}
	for _, w := range writers {
		w.flush(err)
	}
	if len(writers) > 0 {
		w := writers[0]
		w.r.Emit(taskevents.Event{
			Kind:     taskevents.StepExit,
			Task:     w.task,
			Step:     w.step,
			Stream:   "out",
			ExitCode: exitCode(err),
			Error:    errText(err),
			Status:   stepStatus(err),
		})
	}
}

func stepKey(task, step, stream string) string {
	return task + "\x00" + step + "\x00" + stream
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ec, ok := errors.AsType[interp.ExitStatus](err); ok {
		return int(ec)
	}
	return 1
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func stepStatus(err error) taskevents.Status {
	if err == nil {
		return taskevents.StatusSuccess
	}
	return taskevents.StatusFailure
}

// applier is the single goroutine that applies task events to the model.
// The Bubble Tea program only receives refresh/quit/tick messages, never raw
// events, so a full render queue cannot delay or drop lifecycle/final state.
func (r *Runner) applier() {
	var cmds []tea.Cmd
	flush := func() {
		if r.prog == nil {
			cmds = cmds[:0]
			return
		}
		for _, cmd := range cmds {
			if msg := cmd(); msg != nil {
				r.prog.Send(msg)
			}
		}
		cmds = cmds[:0]
		r.prog.Send(refreshMsg{})
	}

	timer := time.NewTimer(66 * time.Millisecond)
	timer.Stop()
	for {
		select {
		case ev, ok := <-r.events:
			if !ok {
				flush()
				return
			}
			if cmd := r.model.apply(ev); cmd != nil {
				cmds = append(cmds, cmd)
			}
			switch ev.Kind {
			case taskevents.RunStarted:
				r.resetFinal()
			case taskevents.RunFinished:
				flush()
				r.finalize()
				if r.prog != nil {
					r.prog.Quit()
				}
				select {
				case <-r.exited:
				case <-time.After(2 * time.Second):
					r.prog.Kill()
					<-r.exited
				}
				return
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(66 * time.Millisecond)
		case <-timer.C:
			flush()
		}
	}
}
