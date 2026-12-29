package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-task/task/v3/internal/taskevents"
)

func TestLiveAndFinalKeepAllTasksWithLongOutput(t *testing.T) {
	const n = 30
	m := newTestModel()
	m.height = 40
	now := time.Now()
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("q%d", i)
		if i == 1 {
			m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: name, Status: taskevents.StatusRunning, StartTime: now.Add(-2 * time.Second)})
			for j := 0; j < 20; j++ {
				m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: name, Step: "q1#0", Stream: "out", Data: fmt.Sprintf("line %d\n", j)})
			}
		} else {
			m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: name, Status: taskevents.StatusRunning, StartTime: now.Add(-time.Duration(i) * time.Second)})
			m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: name, EndTime: now})
		}
	}
	m.configure("logs")

	live := stripANSI(m.render())
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("q%d", i)
		if !strings.Contains(live, name) {
			t.Errorf("missing task %s from live view:\n%s", name, live)
		}
	}
	if !strings.Contains(live, "line 19") {
		t.Errorf("missing latest long-output line from live view:\n%s", live)
	}
	if strings.Contains(live, "line 0\n") {
		t.Errorf("expected long output to be truncated in live view:\n%s", live)
	}

	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "q1", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: true})
	final := stripANSI(m.render())
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("q%d", i)
		if !strings.Contains(final, name) {
			t.Errorf("missing task %s from final view:\n%s", name, final)
		}
	}
}

func TestFinalFailureBlocksUnderSuccessfulTasks(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	for i := 0; i < 10; i++ {
		m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: fmt.Sprintf("line %d\n", i)})
	}
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "build", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "ok", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "ok", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	out := m.render()
	plain := stripANSI(out)
	t.Logf("\n%s", out)
	okIdx := strings.Index(plain, " ok ")
	failIdx := strings.Index(plain, "✗ build")
	if okIdx < 0 || failIdx < 0 || okIdx > failIdx {
		t.Errorf("failed block should follow successful tasks:\n%s", out)
	}
	for _, want := range []string{"boom", "line 0", "line 9"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in final failure block:\n%s", want, out)
		}
	}
	if strings.Contains(plain, "logs/build.log") {
		t.Errorf("expected full in-memory output, not a log path:\n%s", out)
	}
	if strings.Contains(plain, "echo building") {
		t.Errorf("task command should not be rendered in final:\n%s", out)
	}
}

func TestFinalNeverSummarizesOnShortTerminal(t *testing.T) {
	m := newTestModel()
	m.height = 20
	now := time.Now()
	m.configure("logs")
	for i := 1; i <= 12; i++ {
		name := fmt.Sprintf("ok%d", i)
		m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: name, Status: taskevents.StatusRunning, StartTime: now.Add(-time.Duration(i) * time.Second)})
		m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: name, EndTime: now})
	}
	for _, tc := range []struct{ name, err string }{{"bad-1", "first failure"}, {"bad-2", "second failure"}} {
		m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: tc.name, Status: taskevents.StatusRunning, StartTime: now})
		for j := 0; j < 5; j++ {
			m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: tc.name, Step: tc.name + "#0", Stream: "out", Data: fmt.Sprintf("%s %d\n", tc.name, j)})
		}
		m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: tc.name, Error: tc.err, EndTime: now})
	}
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	out := m.render()
	plain := stripANSI(out)
	t.Logf("\n%s", out)
	names := []string{"bad-1", "bad-2"}
	for i := 1; i <= 12; i++ {
		names = append(names, fmt.Sprintf("ok%d", i))
	}
	for _, name := range names {
		if !strings.Contains(plain, name) {
			t.Errorf("task %q missing from short final (must not summarize):\n%s", name, out)
		}
	}
	if strings.Contains(plain, "more tasks above") {
		t.Errorf("final must not summarize hidden tasks:\n%s", out)
	}
}

func TestFinalMultipleFailureBlocks(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "ok", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "ok", EndTime: now})
	for _, tc := range []struct {
		name, err string
	}{
		{"fail-1", "first failure"},
		{"fail-2", "second failure"},
	} {
		m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: tc.name, Status: taskevents.StatusRunning, StartTime: now})
		for i := 0; i < 10; i++ {
			m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: tc.name, Step: tc.name + "#0", Stream: "out", Data: fmt.Sprintf("%s %d\n", tc.name, i)})
		}
		m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: tc.name, Error: tc.err, EndTime: now})
	}
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	out := m.render()
	plain := stripANSI(out)
	t.Logf("\n%s", out)
	okIdx := strings.Index(plain, " ok ")
	firstIdx := strings.Index(plain, "✗ fail-1")
	secondIdx := strings.Index(plain, "✗ fail-2")
	if okIdx < 0 || firstIdx < 0 || secondIdx < 0 || okIdx > firstIdx || firstIdx > secondIdx {
		t.Errorf("failed blocks should follow successful tasks in internal order:\n%s", out)
	}
	for _, want := range []string{"first failure", "second failure", "fail-1 9", "fail-2 9"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in multiple failure blocks:\n%s", want, out)
		}
	}
}

func TestFinalFailureNoLogWhenOutputComplete(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: "one\ntwo\n"})
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "build", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	out := m.render()
	plain := stripANSI(out)
	t.Logf("\n%s", out)
	for _, want := range []string{"boom", "one", "two"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in complete failure block:\n%s", want, out)
		}
	}
	if strings.Contains(plain, "logs/build.log") {
		t.Errorf("expected no log path when output is complete:\n%s", out)
	}
}

func TestCancelledSkippedShownInFinal(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "ok", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "ok", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "skip", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskSkipped, Task: "skip", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "cancel", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskCancelled, Task: "cancel", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "fail", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "fail", Step: "fail#0", Stream: "out", Data: "boom output\n"})
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "fail", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})

	out := m.render()
	plain := stripANSI(out)
	t.Logf("\n%s", out)
	for _, tc := range []struct{ name, symbol string }{
		{"ok", "✓"},
		{"skip", "⊘"},
		{"cancel", "◌"},
		{"fail", "✗"},
	} {
		if !strings.Contains(plain, tc.symbol) {
			t.Errorf("missing symbol %q for %s in:\n%s", tc.symbol, tc.name, out)
		}
	}
	okIdx := strings.Index(plain, " ok ")
	skipIdx := strings.Index(plain, " skip ")
	cancelIdx := strings.Index(plain, " cancel ")
	failIdx := strings.Index(plain, "✗ fail")
	if okIdx < 0 || skipIdx < 0 || cancelIdx < 0 || failIdx < 0 ||
		okIdx > skipIdx || skipIdx > cancelIdx || cancelIdx > failIdx {
		t.Errorf("expected cancelled/skipped rows before the failed block:\n%s", out)
	}
}

func TestLiveTruncatesOutputWithIndicator(t *testing.T) {
	m := newTestModel()
	m.height = 8
	now := time.Now()
	for _, name := range []string{"a", "b", "c"} {
		m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: name, Status: taskevents.StatusRunning, StartTime: now})
		for j := 0; j < 10; j++ {
			m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: name, Step: name + "#0", Stream: "out", Data: fmt.Sprintf("%s %d\n", name, j)})
		}
	}
	m.configure("logs")
	out := stripANSI(m.render())
	t.Logf("\n%s", out)
	for _, name := range []string{"a", "b", "c"} {
		if !strings.Contains(out, name) {
			t.Errorf("missing task %s from live view:\n%s", name, out)
		}
		if !strings.Contains(out, name+" 9") {
			t.Errorf("missing latest output line for %s:\n%s", name, out)
		}
	}
	if !strings.Contains(out, "terminal too short") {
		t.Errorf("expected truncation indicator in:\n%s", out)
	}
}

func TestTaskCommandsNotRendered(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: "hello\n"})
	live := stripANSI(m.render())
	t.Logf("\nlive:\n%s", live)
	for _, forbidden := range []string{"echo one", "echo two", "&&", "; echo"} {
		if strings.Contains(live, forbidden) {
			t.Errorf("task command/delimiter %q rendered in live:\n%s", forbidden, live)
		}
	}
	if !strings.Contains(live, "build") || !strings.Contains(live, "hello") {
		t.Errorf("missing task/output in live:\n%s", live)
	}
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "build", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: true})
	final := stripANSI(m.render())
	t.Logf("\nfinal:\n%s", final)
	for _, forbidden := range []string{"echo one", "echo two", "&&", "; echo"} {
		if strings.Contains(final, forbidden) {
			t.Errorf("task command/delimiter %q rendered in final:\n%s", forbidden, final)
		}
	}
	if !strings.Contains(final, "build") {
		t.Errorf("missing task title in final view:\n%s", final)
	}
}

func TestPaletteRoles(t *testing.T) {
	m := newModel(1, false, "")
	if m.pal.success.Render("x") == m.pal.failure.Render("x") {
		t.Error("success and failure should use different colors")
	}
	if m.pal.success.Render("x") == m.pal.upToDate.Render("x") {
		t.Error("success and up-to-date should use different colors")
	}
	if m.pal.failure.Render("x") != m.pal.cancelled.Render("x") {
		t.Error("failure and cancelled should both be red")
	}
	if m.pal.output.Render("x") == m.pal.white.Render("x") {
		t.Error("live output and failure block text should use different colors")
	}
	if m.pal.skipped.Render("x") == m.pal.white.Render("x") {
		t.Error("skipped and failure block text should use different colors")
	}
}

func TestLiveFailedTaskShowsRedOutputWhileRunning(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "bad", Status: taskevents.StatusRunning, StartTime: now})
	for j := 0; j < 10; j++ {
		m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "bad", Step: "bad#0", Stream: "out", Data: fmt.Sprintf("bad line %d\n", j)})
	}
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "bad", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "slow", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "slow", Step: "slow#0", Stream: "out", Data: "slow output\n"})

	live := m.render()
	plain := stripANSI(live)
	t.Logf("\nlive:\n%s", live)
	for _, name := range []string{"bad", "slow"} {
		if !strings.Contains(plain, name) {
			t.Errorf("missing task %s from live view:\n%s", name, live)
		}
	}
	if !strings.Contains(live, m.pal.failure.Render("bad")) {
		t.Errorf("failed task title should be red in live view:\n%s", live)
	}
	if !strings.Contains(live, m.pal.output.Render("    bad line 9")) {
		t.Errorf("failed task output should be gray and indented in live view:\n%s", live)
	}
	if strings.Contains(plain, "bad line 0\n") {
		t.Errorf("failed task output should be truncated in live view:\n%s", live)
	}
	if !strings.Contains(live, m.pal.output.Render("    slow output")) {
		t.Errorf("running task output should be gray and indented in live view:\n%s", live)
	}

	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "slow", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})
	final := m.render()
	plainFinal := stripANSI(final)
	t.Logf("\nfinal:\n%s", final)
	if !strings.Contains(final, m.pal.failure.Render("bad")) {
		t.Errorf("failed task title should be red in final view:\n%s", final)
	}
	if !strings.Contains(final, m.pal.white.Render("bad line 9")) {
		t.Errorf("failed task output should be white in final fail block:\n%s", final)
	}
	if strings.Contains(final, m.pal.output.Render("bad line 9")) {
		t.Errorf("failed task output should not be gray in final view:\n%s", final)
	}
	if !strings.Contains(plainFinal, "bad line 0") || !strings.Contains(plainFinal, "bad line 9") {
		t.Errorf("expected full failure output in final view:\n%s", final)
	}
}

func TestLiveOutputAndFinalColors(t *testing.T) {
	now := time.Now()
	m := newTestModel()
	m.height = 100
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "ok", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "ok", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "bad", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "bad", Step: "bad#0", Stream: "out", Data: "boom output\n"})
	m.apply(taskevents.Event{Kind: taskevents.TaskFailure, Task: "bad", Error: "boom", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: false})
	final := m.render()
	if !strings.Contains(final, m.pal.success.Render("ok")) {
		t.Errorf("completed task title/timing should be blue in:\n%s", final)
	}
	if !strings.Contains(final, m.pal.failure.Render("bad")) {
		t.Errorf("failed task title should be red in:\n%s", final)
	}
	if !strings.Contains(final, m.pal.white.Render("boom output")) {
		t.Errorf("failure output should be white in:\n%s", final)
	}
	if !strings.Contains(final, m.pal.white.Render("error: boom")) {
		t.Errorf("failure error should be white in:\n%s", final)
	}
	if strings.Contains(final, "echo bad") {
		t.Errorf("task command should not be rendered in final:\n%s", final)
	}

	run := newTestModel()
	run.height = 100
	run.configure("logs")
	run.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "run", Status: taskevents.StatusRunning, StartTime: now})
	run.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "run", Step: "run#0", Stream: "out", Data: "live output\n"})
	live := run.render()
	if !strings.Contains(live, run.pal.output.Render("    live output")) {
		t.Errorf("live output should be gray and indented in:\n%s", live)
	}
	if strings.Contains(live, "echo one") || strings.Contains(live, "echo two") {
		t.Errorf("task command should not be rendered in live:\n%s", live)
	}
}

func TestLiveOutputIndentedClearsSkippedTaskColumn(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure("logs")
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "skip", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskSkipped, Task: "skip", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: "compiled\n"})

	plain := stripANSI(m.render())
	t.Logf("\n%s", plain)
	foundSkipped, foundOutput := false, false
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "skip") {
			foundSkipped = true
			if !strings.HasPrefix(line, "⊘") {
				t.Errorf("skipped task row should start at column 0, got %q", line)
			}
		}
		if strings.Contains(line, "compiled") {
			foundOutput = true
			if !strings.HasPrefix(line, "    compiled") {
				t.Errorf("live output should be indented by 4 spaces, got %q", line)
			}
		}
	}
	if !foundSkipped || !foundOutput {
		t.Errorf("missing skipped task or indented output in:\n%s", plain)
	}
}
