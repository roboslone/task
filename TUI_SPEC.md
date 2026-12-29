# TUI Renderer — Fix Spec

Base: `b83cfd32` (branch `tui-renderer`)
Status: spec only; no code changes in this session.
Purpose: give the next session a fixed scope so the confirmed fixes are not re-litigated.

## Confirmed issues to fix

### 1. Output is not buildkit's output
- Current: custom symbol list, not buildkit's actual output.
- Required: match buildkit's output exactly for the reference mode. Determine and record whether the target is the default TTY view or `--progress=plain`; do not implement a hybrid. Capture a reference sample and map every element: step headers, IDs, `DONE`/`CACHED`/`ERROR` lines, timings, logs, failure blocks, final. Default assumption if the user does not answer: default TTY (live step view); confirm before final formatting.
- Acceptance: side-by-side/screen match against the reference for a simple task graph; no invented decorations.

### 2. Tasks are dropped even when the terminal is not short
- Current: final/render drops tasks at normal heights (tail/truncation or model/task loss).
- Required: the final must show every executed task when the terminal is tall enough; no silent drops. Reproduce with a large height and many tasks, concurrent deps, and a failing run. Determine whether the cause is renderer height/tail handling or missing task events/model order; fix both. No head/tail heuristic that hides tasks. If the terminal is genuinely too short, use clear scroll/pagination/an indicator, not silent dropping — but the reported bug is drops at non-short heights.
- Acceptance: N tasks at a normal/large height → all names/statuses/timings; count matches the runner; concurrent deps and failed runs covered. Regression test.

### 5. One row per task; no cmd/instruction/args; no sub-step timings
- Current: task names/timings only; no step/command information.
- Required: show buildkit-style step/command information (the actual instruction/args; current/last step or all steps, to be defined) in the live/final, while keeping one timing per task and no per-step timings. The runner/TUI needs step/command metadata (StepExit/StepOutput have step IDs; command text may need plumbing).
- Acceptance: a task with multiple cmds shows the step/command headers; the final includes command info; no per-step durations.

### 6. Live output shows only the single most recent active task (biggest issue)
- Current: one active task's output; other concurrent running tasks hidden.
- Required: show output for all running/active tasks (buildkit behavior), clearly labeled/prefixed per task/step; do not hide other concurrent tasks' output. Completed tasks' output remains accessible via logs/final, not necessarily all at once. Define layout: per-task output sections or interleaved prefixed lines. When a task finishes, its output remains visible/accessible and the active set updates; no single-active fallback. Terminal height: viewport/scroll; no silent dropping.
- Acceptance: two or more concurrent tasks producing output both appear in the live view, labeled; a finishing task's output remains accessible; no "only active" behavior; test.

### 8. Failure final shows only `✗`/duration/log path; missing error/output
- Current: final list + log path; no failing task error/output.
- Required: the final (and live failure view) includes a failure block per failed task: task/step header, command/instruction, exit code, error, output; keep/placement of log path; multiple failures each get a block. Buildkit shows the error and step output.
- Acceptance: failing task with multi-line stderr → headed block with command/exit/error and prefixed lines; multiple failures → separate distinguishable blocks; final includes them.

### 9. Colors
- Current: whole completed row muted gray (name/title/timing); live output plain/default.
- Required: live output gray (user-requested), not the task title; completed task title and timing blue (buildkit). Define color roles: completed title+timing blue; live output gray; running/failed/up-to-date/skipped/cancelled per buildkit/consistent; indicator symbols unchanged; no whole-row mute. Task titles must not be gray.
- Acceptance: color assertions/screenshots: completed row title+timing blue, live output gray, no entire row gray.

## New: failure and cancellation

The first failed task stops the entire run. Two problems:

1. Cancelled tasks aren't displayed, so the user can't know at which point they were cancelled.
2. The failed command's output is not prefixed/described/headed, so it is hard to decipher, especially with multiple failures.

Required:

- Show every task affected by a failure: completed, failed, cancelled (running dependents), skipped (not started/dependencies), with status symbol, timing if available, and a reason (dependency X failed, run stopped, user cancelled). The final must include them; no silent omission. The cancelled symbol/reason must be rendered; show where/why cancellation happened.
- Define/keep stop-on-failure semantics (buildkit-like stop vs continue). The TUI must accurately represent the cascade either way. If it stops, show the stop/cancellation point and all cancelled/skipped tasks; if it continues, show all failures. The complaint is visibility, not necessarily changing the stop.
- Failure output blocks: headed/prefixed/described. Per failure: header (task, step/command, exit code, error), then output lines prefixed with a stable discriminator (task/step ID, stdout/stderr marker) so multiple failures are distinguishable. The live failure view and final failure section use the same format. The final includes the failure blocks (or a dedicated failure section), not just the list/log path.
- No raw unheaded wall; no mixing failures without headers.
- Cancelled tasks: status, reason, timing if available, output up to cancellation if available; show the cancelling failure/dependency.
- Acceptance: failing dependency with siblings (some cancelled, some skipped, some completed) → all appear with statuses/reasons; concurrent failures → multiple headed/prefixed blocks; final includes them; run-stop/cancellation semantics documented/tested.

## Explicitly out of scope (do not change)

- 3: internal order is fine.
- 4: per-task timing is fine; no per-step timings.
- 7: output tail cap not an issue (at least yet); revisit only if reported.
- 10: successful tasks not showing output/log location is fine; do not add.

## Data/model changes needed

- Identify what `taskevents`/the runner already provides vs what must be added: all tasks including cancelled/skipped with reasons; step/command metadata; all failures/blocks; color roles; no single-active; final all tasks when tall enough.
- Current model: `taskView` has lines/partial/status/start/end/failed; no step commands, cancellation reasons, or all-failure blocks. Extend as needed.

## Acceptance / tests

- Large terminal, 10–20 tasks including fast/slow/concurrent deps → final shows all; count matches; no drops.
- Two or more concurrent tasks producing output → live shows both labeled; finishing output remains accessible; no single-active.
- Multi-command task → step/command headers; one timing per task; no per-step timings.
- Failing dependency with siblings → failure block headed/prefixed; cancelled/skipped with reasons; final includes all; concurrent failures → separate blocks.
- Colors: completed title+timing blue, live output gray, no whole-row mute.
- Buildkit output diff/screen match against the reference once the mode is confirmed.
- Full `go test ./...`, `go vet ./...`, build; manual PTY captures.

## Constraints

- Do not change: order (#3), per-task timing/per-step timings (#4), output tail cap (#7), success logs (#10).
- No `website/src/latest/*` edits; use `website/src/next/*` if docs are needed. Branch `tui-renderer`; build/test. `TODO.md` is untracked.
- Spec only; no code changes in this session.

## Closed decisions

1. **Buildkit mode:** default TTY progress view (live step view). Match step headers, logs, timings, failure blocks, and the final step list. Omit the decorative build header/counts the user already rejected. Do not implement plain's `#N`/`DONE` line format as the TUI layout; plain is a separate non-TTY output mode if ever needed.
2. **Stop-on-failure:** keep buildkit's stop-on-failure. Do not add keep-going in this spec. The fix is visibility: show the failure and the full cancellation/skip cascade with reasons.
3. **Multi-step tasks:** show all steps/commands for each task. Live: current step header under the task header/timing, with its output. Final: all step/command headers as indented sub-lines under the task row; the task keeps one timing; no per-step timings.
4. **Failure output in the final:** dedicated failure section after the task list, one headed block per failure (task/step/command, exit code, error, prefixed output), then the log path footer if any. The task list stays compact; the failure section makes multiple failures distinguishable. Live failure view uses the same blocks.
5. **Cancellation:** every cancelled/skipped task must show a reason; if the runner does not provide one, plumb it or derive it from the dependency graph/event sequence. Known reasons: dependency X failed (direct/indirect), run stopped after the first failure, user interrupted, task cancelled directly. No bare "cancelled"; show the failing dependency/point. Acceptance test: failing dependency with siblings → all statuses/reasons visible.
6. **Colors:** live output gray; completed title+timing blue; running title/timing default/white with accent spinner; failed title/timing/error red; up-to-date/cached yellow; skipped gray/dim; cancelled magenta. Indicators follow status; no whole-row mute; output gray only.