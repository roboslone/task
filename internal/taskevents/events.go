// Package taskevents defines the task lifecycle and output events exchanged
// between the executor and optional front-ends such as the live TUI.
//
// The events are deliberately small and optional: the default (plain) path
// leaves the sink nil and therefore pays for nothing beyond a nil check.
package taskevents

import (
	"io"
	"time"
)

// Kind identifies the kind of event.
type Kind string

const (
	// RunStarted marks the beginning of a run (or of a single watch rerun).
	RunStarted Kind = "run.started"
	// RunFinished marks the end of a run (or of a single watch rerun).
	RunFinished Kind = "run.finished"
	// TaskStart marks a task that is about to execute.
	TaskStart Kind = "task.start"
	// TaskSuccess marks a task that completed successfully.
	TaskSuccess Kind = "task.success"
	// TaskFailure marks a task that failed.
	TaskFailure Kind = "task.failure"
	// TaskSkipped marks a task that was skipped (platform, if, ignore_error, ...).
	TaskSkipped Kind = "task.skipped"
	// TaskUpToDate marks a task that was skipped because it is up to date.
	TaskUpToDate Kind = "task.up-to-date"
	// TaskCancelled marks a task that was cancelled (e.g. Ctrl-C).
	TaskCancelled Kind = "task.cancelled"
	// StepOutput carries a chunk of command output. Data is complete lines
	// (each terminated by "\n") plus at most one partial line.
	StepOutput Kind = "step.output"
	// StepExit carries the exit status of a single command.
	StepExit Kind = "step.exit"
)

// Status is the lifecycle status of a task.
type Status string

const (
	StatusRunning   Status = "running"
	StatusSuccess   Status = "success"
	StatusFailure   Status = "failure"
	StatusSkipped   Status = "skipped"
	StatusUpToDate  Status = "up-to-date"
	StatusCancelled Status = "cancelled"
	StatusPending   Status = "pending"
)

// Event is a single task, step or run event.
type Event struct {
	Kind Kind

	// Task is the display name of the task (namespace included).
	Task string
	// Step is a stable per-command key: Task + "#" + command index. It is
	// not the display prefix, which may be empty or repeated.
	Step string
	// Stream is "out" or "err" for StepOutput/StepExit events.
	Stream string

	Status   Status
	ExitCode int
	Error    string
	Data     string

	StartTime time.Time
	EndTime   time.Time
	Elapsed   time.Duration

	// Success is set on RunFinished.
	Success bool
	// Interrupted is set on RunFinished when the run was cancelled by the user
	// or a signal rather than failing normally.
	Interrupted bool
	// KeepLog is set on RunFinished when the log file should be retained.
	KeepLog bool
	// LogPath is set on RunStarted/RunFinished so the UI can show it.
	LogPath string
	// Generation identifies a watch rerun; the TUI resets on a new value.
	Generation int
}

// Sink receives events. Implementations must be safe for concurrent use and
// must not block the caller: dropping is preferred over stalling a task.
type Sink interface {
	Emit(Event)
}

// Capture combines the event sink with the command writers used by the TUI.
// It is nil in plain mode, which keeps the default path unchanged.
type Capture interface {
	Sink
	// StepWriter returns a writer for one command stream. The caller must
	// call CloseStep when the command finishes.
	StepWriter(task, step, stream string) io.Writer
	// CloseStep flushes any pending output and reports the command exit.
	CloseStep(task, step string, err error)
	// Fallback asks the front-end to leave TUI mode (e.g. an interactive
	// task was discovered after the UI started) and wait until it has
	// restored the terminal. It returns nil when the switch happened.
	Fallback() error
	// LogPath returns the current per-run log file.
	LogPath() string
	// Active reports whether the front-end still owns the terminal and is
	// capturing output. When it returns false the executor should fall back
	// to plain output.
	Active() bool
}
