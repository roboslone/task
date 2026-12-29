package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-task/task/v3/internal/taskevents"
)

func TestUpToDateRender(t *testing.T) {
	m := newModel(1, false, "")
	m.width, m.height = 100, 30
	m.startTime = time.Now()
	m.apply(taskevents.Event{
		Kind:      taskevents.TaskUpToDate,
		Task:      "gen",
		Status:    taskevents.StatusUpToDate,
		EndTime:   time.Now(),
		StartTime: time.Now(),
	})
	out := m.render()
	t.Logf("\n%s", out)
	if !strings.Contains(out, "UPDATED") {
		t.Fatalf("expected UPDATED in output:\n%s", out)
	}
}

func TestMinimalRenderSuccessHasNoLogOrChrome(t *testing.T) {
	m := newModel(1, false, "")
	m.width, m.height = 100, 20
	m.startTime = time.Now()
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "build", EndTime: time.Now()})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: true})
	out := m.render()
	for _, want := range []string{"build", "OK"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"task TUI", "0 ok", "1 ok", "log:"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("unexpected %q in:\n%s", unwanted, out)
		}
	}
}

func TestMinimalRenderFailureShowsLog(t *testing.T) {
	m := newModel(1, false, "")
	m.width, m.height = 100, 20
	m.startTime = time.Now()
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning})
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "build", Error: "boom", EndTime: time.Now()})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false, LogPath: "logs/build.log"})
	out := m.render()
	if !strings.Contains(out, "FAIL") || !strings.Contains(out, "logs/build.log") {
		t.Errorf("expected FAIL and log path in:\n%s", out)
	}
	for _, unwanted := range []string{"task TUI", "0 ok", "1 ok"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("unexpected %q in:\n%s", unwanted, out)
		}
	}
}

func TestMinimalRenderInterruptedHasNoLog(t *testing.T) {
	m := newModel(1, false, "")
	m.width, m.height = 100, 20
	m.startTime = time.Now()
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false, Interrupted: true, LogPath: "logs/build.log"})
	out := m.render()
	if !strings.Contains(out, "interrupted") {
		t.Errorf("expected interrupted in:\n%s", out)
	}
	if strings.Contains(out, "log:") {
		t.Errorf("expected no log path for interrupted run in:\n%s", out)
	}
}

func TestPerTaskLogs(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{
		opts:     Options{LogDir: dir, LogDisplay: "logs"},
		taskLogs: make(map[string]*os.File),
	}
	r.resetTaskLog("build")
	r.logTaskLine("build", "out", "hello")
	r.logTaskLine("build", "err", "boom")

	got, err := os.ReadFile(filepath.Join(dir, "build.log"))
	if err != nil {
		t.Fatal(err)
	}
	want := "# task build\n[out] hello\n[err] boom\n"
	if string(got) != want {
		t.Errorf("build.log = %q, want %q", got, want)
	}

	// One log per task: a rerun truncates the same file, and nested task
	// names keep their separator in the filename.
	r.resetTaskLog("build")
	r.logTaskLine("build", "out", "second")
	got, _ = os.ReadFile(filepath.Join(dir, "build.log"))
	if want := "# task build\n[out] second\n"; string(got) != want {
		t.Errorf("build.log after rerun = %q, want %q", got, want)
	}

	r.resetTaskLog("foo/bar")
	r.logTaskLine("foo/bar", "out", "namespaced")
	if _, err := os.Stat(filepath.Join(dir, "foo_bar.log")); err != nil {
		t.Errorf("namespaced log not created: %v", err)
	}

	r.Emit(taskevents.Event{Kind: taskevents.TaskFailure, Task: "build"})
	if got, want := r.FailureLogPath(), "logs/build.log"; got != want {
		t.Errorf("FailureLogPath() = %q, want %q", got, want)
	}

	r.logsMu.Lock()
	for _, f := range r.taskLogs {
		_ = f.Close()
	}
	r.logsMu.Unlock()
}