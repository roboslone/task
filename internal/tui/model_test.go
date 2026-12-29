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
	m.configure("logs")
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

func TestMinimalRenderFailureShowsFullOutput(t *testing.T) {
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
	if !strings.Contains(plain, "✗") {
		t.Errorf("expected FAIL in:\\n%s", out)
	}
	if !strings.Contains(plain, "boom") {
		t.Errorf("expected failure error in:\\n%s", out)
	}
	// The final must not truncate the failure output that is in memory.
	if !strings.Contains(plain, "line 0") || !strings.Contains(plain, "line 9") {
		t.Errorf("expected full failure output in:\\n%s", out)
	}
	if strings.Contains(plain, "log:") {
		t.Errorf("expected no log path when in-memory output is complete:\\n%s", out)
	}
	for _, unwanted := range []string{"task TUI", "0 ok", "1 ok"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("unexpected %q in:\\n%s", unwanted, out)
		}
	}
}

func TestFinalFailureShowsLogWhenOutputCapped(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	for i := 0; i < maxTaskLines+10; i++ {
		m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: fmt.Sprintf("line %d\n", i)})
	}
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "build", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})
	out := stripANSI(m.render())
	if !strings.Contains(out, "logs/build.log") {
		t.Errorf("expected log path when in-memory output is capped:\\n%s", out)
	}
	if strings.Contains(out, "line 0\n") {
		t.Errorf("expected capped tail to omit the oldest line:\\n%s", out)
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

func TestFinalNeverDropsTasksWhenOverflow(t *testing.T) {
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
	out := stripANSI(m.render())
	t.Logf("\n%s", out)
	for i := 1; i <= 6; i++ {
		if !strings.Contains(out, fmt.Sprintf("q%d", i)) {
			t.Errorf("task q%d missing from final on a short terminal:\\n%s", i, out)
		}
	}
	if strings.Contains(out, "terminal too short") {
		t.Errorf("final must not summarize or truncate:\\n%s", out)
	}
}

func TestFinalReportNeverDropsTasks(t *testing.T) {
	m := newTestModel()
	m.height = 5
	now := time.Now()
	for i := 1; i <= 40; i++ {
		name := fmt.Sprintf("task%02d", i)
		m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: name, Status: taskevents.StatusRunning, StartTime: now.Add(-time.Duration(i) * time.Second)})
		m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: name, EndTime: now})
	}
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: true})
	out := m.finalReport("")
	t.Logf("\n%s", out)
	for i := 1; i <= 40; i++ {
		if !strings.Contains(out, fmt.Sprintf("task%02d", i)) {
			t.Errorf("task %02d missing from plain final report:\\n%s", i, out)
		}
	}
	if strings.Contains(out, "more tasks above") || strings.Contains(out, "terminal too short") {
		t.Errorf("plain final report must not summarize or truncate:\\n%s", out)
	}
}

func TestFinalReportIncludesFullLogOutput(t *testing.T) {
	dir := t.TempDir()
	m := newTestModel()
	m.height = 10
	now := time.Now()
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: "only one line\n"})
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "build", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	var log strings.Builder
	log.WriteString("# task build\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&log, "[out] line %d\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "build.log"), []byte(log.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	out := m.finalReport(dir)
	t.Logf("\n%s", out)
	for _, want := range []string{"✗ build", "boom", "line 0", "line 99"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q from plain final report:\\n%s", want, out)
		}
	}
	if strings.Contains(out, "log:") {
		t.Errorf("expected full log output, not a log path:\n%s", out)
	}
	if strings.Contains(out, "[out]") || strings.Contains(out, "[err]") {
		t.Errorf("expected log stream prefixes stripped:\n%s", out)
	}
}

func TestViewUsesAlternateScreen(t *testing.T) {
	m := newTestModel()
	if !m.View().AltScreen {
		t.Errorf("expected the alternate screen so live frames don't pollute normal scrollback")
	}
}

func TestFinalReportKeepsStatusColors(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "ok", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "ok", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "bad", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "bad", Step: "bad#0", Stream: "out", Data: "boom out\n"})
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "bad", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	out := m.finalReportColor("")
	plain := stripANSI(out)
	t.Logf("\n%s", out)
	for _, want := range []string{"✓ ok", "✗ bad", "boom out", "error: boom"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q from colored final report:\n%s", want, plain)
		}
	}
	if !strings.Contains(out, m.pal.success.Render("ok")) {
		t.Errorf("successful task should be blue in final report:\n%s", out)
	}
	if !strings.Contains(out, m.pal.failure.Render("bad")) {
		t.Errorf("failed task should be red in final report:\n%s", out)
	}
	if !strings.Contains(out, m.pal.white.Render("boom out")) {
		t.Errorf("failure output should be white in final report:\n%s", out)
	}
	if plain == out {
		t.Errorf("expected ANSI colors in final report")
	}

	plainReport := m.finalReport("")
	if strings.Contains(plainReport, "\x1b") {
		t.Errorf("plain final report should not contain ANSI:\n%s", plainReport)
	}
	if !strings.Contains(plainReport, "boom out") {
		t.Errorf("plain final report lost output:\n%s", plainReport)
	}
}

func TestFinalReportFallsBackToModelAndLogPath(t *testing.T) {
	m := newTestModel()
	m.height = 10
	now := time.Now()
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: "only line\n"})
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "build", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	out := m.finalReport(t.TempDir())
	t.Logf("\n%s", out)
	if !strings.Contains(out, "only line") {
		t.Errorf("expected in-memory fallback output in:\n%s", out)
	}
	if !strings.Contains(out, "log: logs/build.log") {
		t.Errorf("expected log path when the log is unavailable:\n%s", out)
	}
}
