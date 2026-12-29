package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-task/task/v3/internal/taskevents"
)

func newTestModel() *model {
	m := newModel(1, false, "")
	m.width, m.height = 100, 40
	m.startTime = time.Now()
	m.configure(map[string][]string{}, map[string]string{}, "logs")
	return m
}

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
	if !strings.Contains(out, "≡") || !strings.Contains(out, "cached") {
		t.Fatalf("expected UPDATED/cached in output:\n%s", out)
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
	for _, want := range []string{"build", "✓"} {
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
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	for i := 0; i < 10; i++ {
		m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: fmt.Sprintf("line %d\n", i)})
	}
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "build", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})
	out := m.render()
	plain := stripANSI(out)
	if !strings.Contains(plain, "✗") || !strings.Contains(plain, "logs/build.log") {
		t.Errorf("expected FAIL and truncated log path in:\n%s", out)
	}
	if !strings.Contains(plain, "boom") {
		t.Errorf("expected failure error in:\n%s", out)
	}
	if !strings.Contains(plain, "line 9") || strings.Contains(plain, "line 0") {
		t.Errorf("expected truncated tail output in:\n%s", out)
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

func TestLiveShowsOutputAndTiming(t *testing.T) {
	m := newModel(1, false, "")
	m.width, m.height = 100, 30
	m.startTime = time.Now()
	m.apply(taskevents.Event{
		Kind:      taskevents.TaskStart,
		Task:      "slow",
		Status:    taskevents.StatusRunning,
		StartTime: time.Now().Add(-2 * time.Second),
	})
	m.apply(taskevents.Event{
		Kind:   taskevents.StepOutput,
		Task:   "slow",
		Step:   "slow#0",
		Stream: "out",
		Data:   "hello\nworld\n",
	})
	out := m.render()
	t.Logf("\n%s", out)
	plain := stripANSI(out)
	for _, want := range []string{"slow", "hello", "world"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if !regexp.MustCompile(`slow \d+s`).MatchString(plain) {
		t.Errorf("missing live timing in:\n%s", out)
	}
}

func TestLiveShowsAllActiveOutputs(t *testing.T) {
	m := newTestModel()
	m.height = 30
	now := time.Now()
	for _, name := range []string{"a", "b", "c"} {
		m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: name, Status: taskevents.StatusRunning, StartTime: now})
	}
	for _, tc := range []struct{ name, data string }{
		{"a", "a out\n"},
		{"b", "b out\n"},
		{"c", "c out\n"},
	} {
		m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: tc.name, Step: tc.name + "#0", Stream: "out", Data: tc.data})
	}
	out := m.render()
	plain := stripANSI(out)
	t.Logf("\n%s", out)
	for _, want := range []string{"a", "b", "c", "a out", "b out", "c out"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "output ·") {
		t.Errorf("unexpected output pane in:\n%s", out)
	}
}

func TestFinalKeepsFastAndSlowWithTimings(t *testing.T) {
	m := newModel(1, false, "")
	m.width, m.height = 100, 20
	m.startTime = time.Now()
	now := time.Now()
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "fast", Status: taskevents.StatusRunning, StartTime: now.Add(-3 * time.Second)})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "fast", EndTime: now.Add(-2 * time.Second)})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "slow", Status: taskevents.StatusRunning, StartTime: now.Add(-8 * time.Second)})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "slow", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: true})
	out := m.render()
	t.Logf("\n%s", out)
	for _, want := range []string{"fast", "slow", "✓", "1s", "8s"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "+") {
		t.Errorf("unexpected truncation:\n%s", out)
	}
}

func TestFinalKeepsTailWhenOverflow(t *testing.T) {
	m := newModel(1, false, "")
	m.width, m.height = 100, 5
	m.startTime = time.Now()
	now := time.Now()
	for i := 1; i <= 6; i++ {
		name := fmt.Sprintf("q%d", i)
		m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: name, Status: taskevents.StatusRunning, StartTime: now.Add(-10 * time.Second)})
		m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: name, EndTime: now})
	}
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: true})
	out := m.render()
	t.Logf("\n%s", out)
	if !strings.Contains(out, "q6") {
		t.Errorf("last task missing from final tail:\n%s", out)
	}
	if !strings.Contains(out, "terminal too short") {
		t.Errorf("expected truncation indicator in:\n%s", out)
	}
	if strings.Contains(out, "q1") {
		t.Errorf("expected head to be omitted only with an indicator in a too-short terminal:\n%s", out)
	}
}
