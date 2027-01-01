---
id: 2
group: "entry-points"
dependencies: [1]
status: "completed"
created: 2026-12-22
skills:
  - go
  - bubbletea
complexity_score: 5
---
# Add the `c` verb to the TUI

## Objective
Pressing `c` on a running VM's tile opens VS Code for it, using `internal/webeditor`.

## Skills Required
`go`, `bubbletea`

## Acceptance Criteria
- [x] `go test ./internal/ui -race` passes, and changed golden files show only the new key
- [x] Tests show: the license prompt appears once and declining starts nothing; a second `c` while starting only reports it; `c` when ready reopens the URL; two VMs, and same-named VMs in two scopes, have separate sessions
- [x] Tests show that quit waits for every session's teardown, and that stop, restart, reset, delete and snapshot end that VM's session before acting
- [x] `c` is not offered on a stopped or building VM

Use your internal Todo tool to track these and keep on track.

## Technical Requirements
Read the TUI section of `AGENTS.md`. Relevant files: `internal/ui/commandreg.go`, `landing.go` (activeReview, startLandingReview, reviewTeardownQuitCmd), `board.go` (quit), `commands.go`, `snapshot.go`, `model.go`.

## Input Dependencies
Task 1's `internal/webeditor` API.

## Output Artifacts
The TUI verb.

## Implementation Notes
<details>
<summary>Detailed guidance</summary>

- Put the code in a new `internal/ui/editor.go`. Keep a map of active sessions keyed by scope and VM name, each with cancel, done channel, url and an identity so a late message from an old session cannot clear a newer one.
- Add an injectable run function on the model, like `reviewRun`, so tests never start a guest or browser.
- Enabled when `notBuilding` and `v.Status == limaRunning`. Help: `c`, `vs code`.
- License: if not accepted, raise `m.confirm` with the terms and privacy URLs. On yes, save it, then start through a message handled in Update. A failure to save is logged and the session still starts.
- Log start, ready (with the URL) and failure. Sanitize guest text as the existing log code does.
- Teardown before a lifecycle action must happen inside the command goroutine, bounded by a timeout, never in Update. Only end a session once the user has confirmed the action. Cover stop-all (`X`) too.
- A quit cancels all sessions and the review, and waits for all of them within one shared timeout.
- Hidden tests must not write real host state: use the existing isolation helpers, including `XDG_STATE_HOME`.
- Do not touch `cmd/`, `docs/` or `AGENTS.md`; other tasks own them.

Comments explain why, and must not mention the plan or task. No `t.Parallel()`.

Tests: write a few, mostly integration. Test custom logic, critical paths and error handling. Do not test library behaviour or trivial getters.
</details>
