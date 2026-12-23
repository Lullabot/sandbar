---
id: 3
group: "entry-points"
dependencies: [1]
status: "completed"
created: 2026-12-22
skills:
  - go
  - cli
complexity_score: 3
---
# Add `sandbar code NAME`

## Objective
Add the CLI equivalent of `c`. It runs in the foreground until Ctrl-C.

## Skills Required
`go`, `cli`

## Acceptance Criteria
- [x] `go test ./cmd/sandbar -race` passes
- [x] `go run ./cmd/sandbar code -h` prints usage and exits 0
- [x] Tests cover: declining the license, no terminal without a stored yes, a VM that is not running, and Ctrl-C waiting for teardown and exiting 0

Use your internal Todo tool to track these and keep on track.

## Technical Requirements
Follow `cmd/sandbar/paste_image.go` for arguments, profile resolution, preflight and the running check.

## Input Dependencies
Task 1's `internal/webeditor` API.

## Output Artifacts
`cmd/sandbar/code.go` and its tests, wired into `main.go`'s dispatch, usage text and package comment.

## Implementation Notes
<details>
<summary>Detailed guidance</summary>

- `sandbar code NAME [--profile <name>]`, flags before or after NAME (`reorderShellFlags`).
- Check the license before contacting the guest beyond resolving the VM. Prompt `[y/N]` with both URLs. If stdin is not a terminal and there is no stored yes, fail with a message that says to run the command once in a terminal. See how the repo already detects a terminal.
- Handle SIGINT, SIGTERM and SIGHUP with `signal.NotifyContext`. After the first signal, restore default handling so a second Ctrl-C can force an exit.
- The browser opener is the one `land --review` uses.
- Do not touch `internal/ui`, `docs/` or `AGENTS.md`; other tasks own them.

Comments explain why, and must not mention the plan or task. No new module dependencies.

Tests: write a few, mostly integration. Test custom logic, critical paths and error handling. Do not test library behaviour or trivial getters.
</details>
