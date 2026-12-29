package main

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/internal/tui"
)

// tuiSession owns the live TUI for one run. It installs the event capture on
// the executor, buffers executor diagnostics, and guarantees that the final
// frame is rendered. Logs are written per task under logs/ and are retained;
// the UI only reveals the path of a failed task.
// errTUIInterrupted is wrapped (with the underlying error) when a TUI run is
// interrupted, so main can exit 130 without printing the cancellation error.
var errTUIInterrupted = errors.New("TUI interrupted")

// interruptedError tags runErr when the TUI was interrupted. The raw error is
// just the runner's cancellation error and is not TUI-specific, so it is
// wrapped rather than matched directly.
func interruptedError(runErr error, interrupted bool) error {
	if !interrupted {
		return runErr
	}
	if runErr == nil {
		return errTUIInterrupted
	}
	return fmt.Errorf("%w: %w", errTUIInterrupted, runErr)
}

func isTUIInterrupted(err error) bool { return errors.Is(err, errTUIInterrupted) }

type tuiSession struct {
	runner   *tui.Runner
	executor *task.Executor
}

func startTUISession(e *task.Executor, concurrency int, noColor bool) (*tuiSession, error) {
	// Keep going after a failure so the final screen shows every requested
	// task and every failure. The sequential engine stops at the first error
	// and fail-fast cancels the parallel group.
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
	s.runner.Finish(success, runErr, s.executor.TUIInterrupted())
	s.runner.Stop(success)
}
