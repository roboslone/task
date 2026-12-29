# TUI Renderer — Fix Spec

Base: `b83cfd32` (branch `tui-renderer`)
Status: implementation on tui-renderer; decisions below supersede the provisional closed decisions.

## Confirmed issues to fix

### 1. Output is not buildkit's output
- Target: buildkit's default TTY live progress view only (not `--progress=plain`).
- Required: match the live step view: step headers, logs, timings, failure blocks. Omit the decorative build header/counts the user rejected. The final report follows the task rules in #4/#6, not necessarily buildkit's final.
- Acceptance: screen/side-by-side match against the buildkit default TTY live view for a simple task graph; no invented decorations.

### 2. Tasks are dropped even when the terminal is not short
- Current: final/render drops tasks at normal heights (tail/truncation or model/task loss).
- Required: the final must show every executed task when the terminal is tall enough; no silent drops. Reproduce with a large height and many tasks, concurrent deps, and a failing run. Determine whether the cause is renderer height/tail handling or missing task events/model order; fix both. No head/tail heuristic that hides tasks. If the terminal is genuinely too short, use clear scroll/pagination/an indicator, not silent drops — but the reported bug is drops at non-short heights.
- Acceptance: N tasks at a normal/large height → all names/statuses/timings; count matches the runner; concurrent deps and failures covered. Final order = task internal order, with failed tasks rendered under successful/skipped/etc (#4). Regression test.

### 5. One row per task; no cmd/instruction/args; no sub-step timings
- Current: task names/timings only; no step/command information.
- Required: do not render step commands or delimiters (`&&`/`;`). Task names identify tasks; task title stays the same live/final; no per-step timings (per-task timing is fine). No task-core changes.
- Acceptance: a multi-command task shows no command/delimiter text in live/final; only the task name/status/timing (and output where the report shows it); test.

### 6. Live output shows only the single most recent active task (biggest issue)
- Current: one active task's output; other concurrent running tasks hidden.
- Required: show output for all running/active tasks (buildkit live behavior), clearly labeled/prefixed per task/step; do not hide other concurrent tasks' output. While the run also has failed tasks, those failed tasks must be visible in live with a red title and truncated gray output, using the same per-task layout as running tasks. Completed tasks' output remains accessible via logs/final, not necessarily all at once. Define layout: per-task output sections or interleaved prefixed lines. When a task finishes, its output remains visible/accessible and the active set updates; no single-active fallback. When all tasks finish, the final renders fail blocks with a red title and white output. Terminal height: viewport/scroll; no silent dropping.
- Acceptance: two or more concurrent tasks producing output both appear in the live view, labeled; a finishing task's output remains accessible; a failed task visible alongside a running task shows a red title and truncated gray output; the final fail block shows a red title and white output; no "only active" behavior; test.

### 8. Failure final shows only `✗`/duration/log path; missing error/output
- Current: final list + log path; no failing task error/output.
- Required (final report; user decision): failed tasks are rendered under successful/skipped/etc tasks; each failed task has red title+timing, then truncated output, and an optional log file location if the output was actually truncated. Order doesn't matter; use task internal order. The failure block/error is normal/white (buildkit), not red; only the failed task title+timing is red. Multiple failures each get a block under the successful/skipped/etc tasks; internal order; exact placement/order among failures not critical. The full output is in the per-task log; the final shows truncated output and the log location only if truncated.
- Acceptance: failing task with multi-line stderr → red title+timing, truncated output, optional log path if truncated, failure block/output/error white; failed tasks under successful/skipped/etc; internal order; multiple failures distinguishable; test.

### 9. Colors
- Current: whole completed row muted gray (name/title/timing); live output plain/default.
- Required (exact user palette): live output gray; completed title+timing blue; running title/timing default/white with accent spinner; failed task title+timing red; up-to-date/cached cyan; cancelled red; skipped gray/dim. Indicator symbols match the title color. Failure block/output/error/log location white. No whole-row mute; output gray only; task titles must not be gray.
- Acceptance: color assertions/screenshots for all statuses; indicators match title; failure block white; live gray; no whole-row mute.

## Failure/cancellation display (task behavior; no task-core changes)

- Task executes whatever it can, then reports failures (task behavior; buildkit stop-on-failure is irrelevant for task). The TUI must render all tasks and their outcomes as task reports them: successes, failures, skipped, cancelled. No task-core changes.
- Cancelled/skipped tasks must not be hidden. Show their status/color (cancelled ◌/red, skipped ⊘/gray) and whatever task reports. If task provides reasons/context (dependency failed, run stopped, user interrupted, direct cancel), show them; if not, show the status and available context. Do not invent/infer reasons or change task internals. The earlier requirement to plumb/derive cancellation reasons is retracted: the TUI should not require task changes or invented reasons.
- The final failure layout per #8: failed tasks under successful/skipped/etc; red title+timing; truncated output; optional log location if truncated; failure block/error white; task internal order.
- Acceptance: runs with failures/skips/cancellations show all tasks/statuses; cancelled/skipped not hidden; reasons shown only if task provides; no task-core changes; test with a failing dependency/siblings (whatever task reports).

## Explicitly out of scope (do not change)

- 3: internal order is fine; use task internal order.
- 4: per-task timing is fine; no per-step timings.
- 7: output tail cap not an issue (at least yet); revisit only if reported.
- 10: successful tasks not showing output/log location is fine; do not add.
- Task core/semantics: no changes to execution, stop/continue, cancellation reasons, or task behavior; only progress rendering.

## Data/model changes needed

- No task-core changes. The renderer needs what task reports: all task statuses/outcomes (including skipped/cancelled), failed live output/truncated output, and failure output/truncation/log path. If task does not expose reasons, show status only. Identify the existing `taskevents`/runner surface before adding anything.
- Current model: `taskView` has lines/partial/status/start/end/failed; extend for colors, failed live output, and truncated failure blocks, without task-core changes.

## Acceptance / tests

- Large terminal, 10–20 tasks including fast/slow/concurrent deps/failures → final shows all in task internal order; failed tasks under successful/skipped/etc; no drops; count matches.
- Two or more concurrent tasks producing output → live shows both labeled; no single-active; finishing output accessible.
- Multi-command task → no command/delimiter rendering; task name/status/timing only; no per-step timings.
- Live failure coexistence → failed task visible with running tasks (red title/truncated gray output); final fail block red title/white output; test.
- Failure final → failed tasks under successful/skipped/etc; red title+timing; truncated output; optional log path if truncated; failure block/output/error white; multiple failures distinguishable; internal order.
- Cancelled/skipped → shown with statuses; reasons only if task provides; no task-core changes; no hidden tasks.
- Colors: exact palette; indicators match title; failure block white; live gray; no whole-row mute.
- Buildkit default TTY live view match/screen diff against the reference.
- Full `go test ./...`, `go vet ./...`, build; manual PTY captures.

## Constraints

- No task-core changes; only progress rendering.
- Do not change: order (#3), per-task timing/per-step timings (#4), output tail cap (#7), success logs (#10).
- No `website/src/latest/*` edits; use `website/src/next/*` if docs are needed. Branch `tui-renderer`; build/test. `TODO.md` is untracked.
- Implementation on tui-renderer; branch; build/test.

## User decisions (answered)

1. **Buildkit mode:** default TTY live progress view only; plain not used.
2. **Stop-on-failure:** irrelevant for `task`; task executes whatever it can, then reports failures; no task-core changes; TUI renders task outcomes.
3. **Multi-step:** no step command/delimiter rendering; task names identify tasks; task title unchanged live/final; no per-step headers/timings.
4. **Failure final:** failed tasks under successful/skipped/etc; red title+timing; truncated output; optional log location if truncated; order doesn't matter, use task internal order; failure block/error white (see 6).
5. **Cancellation:** task internals unchanged; TUI renders task statuses/outcomes; reasons only if task provides; no task changes. My earlier "plumb/derive reasons" requirement was based on an assumption and is retracted; no task changes needed. If task does not provide reasons, show status only.
6. **Colors:** up-to-date/cached cyan; cancelled red; otherwise completed blue, running default/white, failed red, skipped gray/dim; indicators match title; failure block/error white.
7. **No command rendering:** step commands and `&&`/`;` delimiters are not rendered; task names identify tasks.
8. **Live failures:** while the run has running tasks, failed tasks are visible in live with red titles and truncated gray output; when all tasks finish, final fail blocks have red titles and white output.