package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-task/task/v3/internal/taskevents"
)

// TestStopPrintsFullFinalReport checks the handoff from the applier to Stop:
// the complete plain report (all tasks, full failure output from the log) is
// printed even when the terminal is much shorter than the report.
func TestStopPrintsFullFinalReport(t *testing.T) {
	dir := t.TempDir()
	m := newTestModel()
	m.height = 5
	now := time.Now()
	for _, name := range []string{"ok1", "ok2", "ok3"} {
		m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: name, Status: taskevents.StatusRunning, StartTime: now})
		m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: name, EndTime: now})
	}
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "bad", Status: taskevents.StatusRunning, StartTime: now})
	for i := 0; i < 50; i++ {
		m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "bad", Step: "bad#0", Stream: "out", Data: fmt.Sprintf("line %d\n", i)})
	}
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "bad", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	var log strings.Builder
	log.WriteString("# task bad\n")
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&log, "[out] line %d\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.log"), []byte(log.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	r := &Runner{
		opts:      Options{LogDir: dir, LogDisplay: "logs"},
		model:     m,
		exited:    make(chan struct{}),
		finalized: make(chan struct{}),
		taskLogs:  make(map[string]*os.File),
	}
	close(r.exited)
	r.finalize()
	if m.finalText != r.finalText {
		t.Errorf("final frame text was not published to the model")
	}
	if got := m.render(); got != r.finalText {
		t.Errorf("final frame does not render the published report")
	}

	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "stdout.txt")
	outFile, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = outFile
	r.Stop(true)
	outFile.Close()
	os.Stdout = oldStdout

	out, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	report := string(out)
	for _, name := range []string{"ok1", "ok2", "ok3", "bad"} {
		if !strings.Contains(report, name) {
			t.Errorf("missing task %q in report:\n%s", name, report)
		}
	}
	for _, want := range []string{"line 0", "line 49", "boom"} {
		if !strings.Contains(report, want) {
			t.Errorf("missing %q from full failure output in report:\n%s", want, report)
		}
	}
	if strings.Contains(report, "more tasks above") || strings.Contains(report, "terminal too short") {
		t.Errorf("report must not summarize or truncate:\n%s", report)
	}
}
