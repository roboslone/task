package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-task/task/v3/internal/taskevents"
	"github.com/go-task/task/v3/taskfile/ast"
)

func TestLiveAndFinalKeepAllTasksWithLongOutput(t *testing.T) {
	const n = 30
	m := newTestModel()
	m.height = 40
	now := time.Now()
	commands := make(map[string][]string, n)
	delims := make(map[string]string, n)
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("q%d", i)
		commands[name] = []string{fmt.Sprintf("echo %s", name)}
		delims[name] = "&&"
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
	m.configure(commands, delims, "logs")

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
	m.configure(
		map[string][]string{
			"build": {"echo building", "echo built"},
			"ok":    {"echo ok"},
		},
		map[string]string{"build": "&&", "ok": "&&"},
		"logs",
	)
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
	for _, want := range []string{"echo building && echo built", "boom", "line 9", "logs/build.log"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in final failure block:\n%s", want, out)
		}
	}
	if strings.Contains(plain, "line 0\n") {
		t.Errorf("expected truncated failure output, got line 0:\n%s", out)
	}
}

func TestFinalMultipleFailureBlocks(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure(
		map[string][]string{
			"ok":     {"echo ok"},
			"fail-1": {"echo one"},
			"fail-2": {"echo two"},
		},
		map[string]string{"ok": "&&", "fail-1": "&&", "fail-2": "&&"},
		"logs",
	)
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
	for _, want := range []string{"first failure", "second failure", "logs/fail-1.log", "logs/fail-2.log", "fail-1 9", "fail-2 9"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in multiple failure blocks:\n%s", want, out)
		}
	}
}

func TestFinalFailureNoLogWhenOutputComplete(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure(
		map[string][]string{"build": {"echo one", "echo two"}},
		map[string]string{"build": "&&"},
		"logs",
	)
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
	m.configure(map[string][]string{}, map[string]string{}, "logs")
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
	m.configure(map[string][]string{}, map[string]string{}, "logs")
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

func TestTaskStepCommandsDelimitedInLiveAndFinal(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure(
		map[string][]string{"build": {"echo one", "echo two"}},
		map[string]string{"build": "&&"},
		"logs",
	)
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "build", Step: "build#0", Stream: "out", Data: "hello\n"})
	live := stripANSI(m.render())
	t.Logf("\nlive:\n%s", live)
	if !strings.Contains(live, "echo one && echo two") {
		t.Errorf("missing delimited step command in live view:\n%s", live)
	}
	if !strings.Contains(live, "hello") {
		t.Errorf("missing live output in:\n%s", live)
	}
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "build", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: true})
	final := stripANSI(m.render())
	t.Logf("\nfinal:\n%s", final)
	if !strings.Contains(final, "echo one && echo two") {
		t.Errorf("missing delimited step command in final view:\n%s", final)
	}
	if !strings.Contains(final, "build") {
		t.Errorf("missing task title in final view:\n%s", final)
	}
}

func TestTaskStepCommandsSemicolonDelimiter(t *testing.T) {
	m := newTestModel()
	m.height = 100
	now := time.Now()
	m.configure(
		map[string][]string{"build": {"echo one", "echo two"}},
		map[string]string{"build": ";"},
		"logs",
	)
	m.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "build", Status: taskevents.StatusRunning, StartTime: now})
	m.apply(taskevents.Event{Kind: taskevents.TaskSuccess, Task: "build", EndTime: now})
	m.apply(taskevents.Event{Kind: taskevents.RunFinished, Success: true})
	out := stripANSI(m.render())
	t.Logf("\n%s", out)
	if !strings.Contains(out, "echo one ; echo two") {
		t.Errorf("missing semicolon-delimited step command in final view:\n%s", out)
	}
}

func TestTaskCommandMaps(t *testing.T) {
	tf := &ast.Taskfile{Tasks: ast.NewTasks(
		&ast.TaskElement{Key: "build", Value: &ast.Task{Task: "build", Cmds: []*ast.Cmd{
			{Cmd: "echo one"},
			{Cmd: "echo two"},
		}}},
		&ast.TaskElement{Key: "lenient", Value: &ast.Task{Task: "lenient", Cmds: []*ast.Cmd{
			{Cmd: "echo one"},
			{Cmd: "echo two", IgnoreError: true},
		}}},
		&ast.TaskElement{Key: "call", Value: &ast.Task{Task: "call", Cmds: []*ast.Cmd{
			{Task: "build"},
		}}},
	)}
	commands, delims := TaskCommandMaps(tf)
	if got := strings.Join(commands["build"], "|"); got != "echo one|echo two" {
		t.Errorf("build commands = %q", commands["build"])
	}
	if delims["build"] != "&&" {
		t.Errorf("build delimiter = %q, want &&", delims["build"])
	}
	if got := strings.Join(commands["lenient"], "|"); got != "echo one|echo two" {
		t.Errorf("lenient commands = %q", commands["lenient"])
	}
	if delims["lenient"] != ";" {
		t.Errorf("lenient delimiter = %q, want ;", delims["lenient"])
	}
	if got := strings.Join(commands["call"], "|"); got != "build" {
		t.Errorf("call commands = %q", commands["call"])
	}
	if delims["call"] != "&&" {
		t.Errorf("call delimiter = %q, want &&", delims["call"])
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

func TestLiveOutputAndFinalColors(t *testing.T) {
	now := time.Now()
	m := newTestModel()
	m.height = 100
	m.configure(
		map[string][]string{"ok": {"echo ok"}, "bad": {"echo bad"}},
		map[string]string{"ok": "&&", "bad": "&&"},
		"logs",
	)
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

	run := newTestModel()
	run.height = 100
	run.configure(
		map[string][]string{"run": {"echo one", "echo two"}},
		map[string]string{"run": "&&"},
		"logs",
	)
	run.apply(taskevents.Event{Kind: taskevents.TaskStart, Task: "run", Status: taskevents.StatusRunning, StartTime: now})
	run.apply(taskevents.Event{Kind: taskevents.StepOutput, Task: "run", Step: "run#0", Stream: "out", Data: "live output\n"})
	live := run.render()
	if !strings.Contains(live, m.pal.output.Render("live output")) {
		t.Errorf("live output should be gray in:\n%s", live)
	}
	if !strings.Contains(live, run.pal.muted.Render("echo one && echo two")) {
		t.Errorf("live step command should be muted in:\n%s", live)
	}
}
