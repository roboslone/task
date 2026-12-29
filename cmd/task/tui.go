package main

import (
	"path/filepath"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/internal/tui"
)

// tuiSession owns the live TUI for one run. It installs the event capture on
// the executor, buffers executor diagnostics, and guarantees that the final
// frame is rendered. Logs are written per task under logs/ and are retained;
// the UI only reveals the path of a failed task.
// lastRunInterrupted makes main exit with 130 for TUI runs cancelled by the
// user or a signal, after the final frame and log have been written.
var lastRunInterrupted bool

type tuiSession struct {
	runner   *tui.Runner
	executor *task.Executor
}

func startTUISession(e *task.Executor, concurrency int, noColor bool) (*tuiSession, error) {
	// The TUI must continue after a failure so every requested task is shown
	// and all failures are reported. The sequential engine stops at the first
	// error, and fail-fast cancels the parallel group; run all requested tasks
	// in parallel with fail-fast disabled.
	e.Failfast = false
	e.Parallel = true
	logDir := filepath.Join(e.Dir, "logs")
	r, err := tui.NewRunner(tui.Options{
		LogDir:      logDir,
		LogDisplay:  "logs",
		Concurrency: concurrency,
		NoColor:     noColor,
	})
	if err != nil {
		return nil, err
	}
	e.Options(task.WithCapture(r))
	// The logger owns the terminal in TUI mode; route its output to the
	// diagnostics buffer so it cannot corrupt the UI. It is printed on
	// failure by finish().
	e.Logger.Stdout = r
	e.Logger.Stderr = r
	r.Start()
	return &tuiSession{runner: r, executor: e}, nil
}

func (s *tuiSession) finish(runErr error) {
	success := runErr == nil && !s.executor.TUIInterrupted()
	if !success && s.executor.TUIInterrupted() {
		lastRunInterrupted = true
	}
	s.runner.Finish(success, runErr, s.executor.TUIInterrupted())
	s.runner.Stop(success)
	// The final frame is left on screen and shows the log path for failures.
	// Keep stderr to the task error (printed by main) so logger banners are
	// not duplicated after the TUI exits.
}
