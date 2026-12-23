---
id: 2
group: "lifecycle-wiring"
dependencies: [1]
status: "completed"
created: 2026-12-11
skills:
  - go
complexity_score: 4
---
# Run lifecycle scripts from `sandbar create` and `sandbar reset`

## Objective
Run after-create and after-reset scripts from the headless CLI on success, after secrets are applied. This gives the CLI parity with the TUI.

## Skills Required
Go (`cmd/sandbar`).

## Acceptance Criteria
- [x] `sandbar create`, without `--recreate`, calls `provision.RunLifecycleScripts(..., provision.LifecycleAfterCreate, os.Stdout)` after `settleSecrets`, and only when `doHeadlessCreate` succeeded.
- [x] `sandbar create --recreate` and `sandbar reset`, including a completed `--from-backup` resume, run `LifecycleAfterReset` after `settleSecrets`. A recreate rebuilds an existing VM, matching the TUI's `job.Recreates`.
- [x] The profile name passed is the target profile's `Name`, and the user is `cfg.User`, falling back to `p.HostUser()`/`vm.HostUser()` as `settleSecretsIn` does.
- [x] Each returned warning is printed to stdout as `warning: VM ready, but lifecycle script …`, and the command still exits 0.
- [x] A test in `cmd/sandbar` proves, with an isolated `XDG_CONFIG_HOME` holding one executable script and a fake provider via `providerfake`, that create runs it with lifecycle `after-create` and reset with `after-reset`. A test also proves a failed create runs nothing. Mirror the existing `settleSecrets` test seams; add a function-var seam (like `guestSecretsApplier`) if that is the simplest.
- [x] `go test ./cmd/sandbar` passes, and `gofmt -l cmd` is empty.

## Technical Requirements
- Call sites: `cmd/sandbar/create.go`, around the `settleSecrets(ctx, p, scope, cfg, os.Stdout)` call (~line 426), and `cmd/sandbar/reset.go` (~line 318).
- Put the "run and print warnings" glue in one small helper (for example `runLifecycle(ctx, p, cfg, profileName, lifecycle, out)` in `cmd/sandbar/secrets.go` or a new `cmd/sandbar/lifecycle.go`) so both commands share it.

## Input Dependencies
Task 1: `provision.RunLifecycleScripts` and the constants.

## Output Artifacts
CLI behaviour for both lifecycles.

## Implementation Notes
<details>
<summary>Detailed guidance</summary>

- Find the profile variable in scope in each command. `reset.go` has `target` (with `.Name`). In `create.go`, look for the resolved profile used for `SetLastUsed`.
- Tests isolate `XDG_DATA_HOME`, `XDG_CONFIG_HOME` and `TMPDIR` with `t.Setenv`. Do not add `t.Parallel()`.
- Test philosophy: write a few tests, mostly integration. Cover the create/reset choice of lifecycle and the no-run-on-failure path. Do not test discovery again; task 1 covers it.
</details>
