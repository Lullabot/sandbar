---
id: 3
group: "lifecycle-wiring"
dependencies: [1]
status: "completed"
created: 2026-12-11
skills:
  - go
  - bubbletea
complexity_score: 5
---
# Run lifecycle scripts from the TUI's create, reset, start and restart

## Objective
Run the TUI's lifecycle scripts:

- after-create after a successful create (`n`);
- after-reset after a successful reset (`R`);
- after-start after the board's start and restart.

Each runs after secrets are applied. Failures surface as warnings.

## Skills Required
Go and the Bubble Tea v2 command/message model (`internal/ui`).

## Acceptance Criteria
- [x] In the `provisionDoneMsg` success path (`internal/ui/model.go`, where `applySecretsCmd` is built), the apply becomes a command that applies secrets and then runs lifecycle scripts, in sequence and in one goroutine. The lifecycle is `LifecycleAfterReset` when `job.Recreates` is set, otherwise `LifecycleAfterCreate`. Script output goes to `io.Discard` or a buffer, never to the terminal.
- [x] Script warnings reach the user through the existing `actionDoneMsg` warn path or `logWarn`. Any guest-derived text is sanitized with `guesttext.Line`.
- [x] `startCmd` and `restartCmd` (`internal/ui/commands.go`) run `LifecycleAfterStart` after `ApplySecrets`, appending any warnings to the existing `warn` string (joined with `; `).
- [x] The profile name is the owning member's profile `Name`. The command builders take it as a parameter, the way they take `scope`.
- [x] Failed or cancelled builds and failed starts run no scripts.
- [x] Tests in `internal/ui`, using `isolateHostState(t)` plus a `t.Setenv("XDG_CONFIG_HOME", t.TempDir())` holding an executable script, and a `providerfake.Provider` whose `Shell` records argv, prove that:
  - start runs the script with lifecycle `after-start` and the right VM/profile argv;
  - a failing `Shell` produces a warning on the action result;
  - with no scripts directory, start makes no lifecycle `Shell` call.
- [x] `go test ./internal/ui` passes, including the goldens (regenerate only if a rendering change is intended, then review the diff). `gofmt -l internal` is empty.

## Technical Requirements
- Keep guest I/O off the Update goroutine: everything runs inside the returned `tea.Cmd` closures.
- Don't add a new view or key.

## Input Dependencies
Task 1: `provision.RunLifecycleScripts` and the constants.

## Output Artifacts
TUI behaviour for all three lifecycles.

## Implementation Notes
<details>
<summary>Detailed guidance</summary>

- `applySecretsCmd(p, scope, name, user, scopes)` returns `actionDoneMsg{action: "apply secrets", …, err}`. Add a sibling, for example `settleGuestCmd(p, scope, name, user, profileName, lifecycle, scopes)`, that:
  1. calls `provision.ApplySecrets`;
  2. calls `provision.RunLifecycleScripts`;
  3. returns `actionDoneMsg{action: "apply secrets", err: secretsErr, warn: strings.Join(scriptWarnings, "; ")}`.
  Check how `actionDoneMsg`'s handler renders `warn` (search `case actionDoneMsg`) and that warnings are logged with `logWarn`. If `warn` is ignored for that action, make it logged.
- Find the profile name from `m.memberByScope(scope)`, through its `profile` field (`profiles.Profile.Name`). Look at how `fleetMember` stores it.
- Callers of `startCmd`/`restartCmd`: search `startCmd(` and `restartCmd(` in `internal/ui`, and update every call site and test.
- Test philosophy: write a few tests, mostly integration. Cover start/restart wiring and the create-vs-reset lifecycle choice. Skip trivial ones.
</details>
