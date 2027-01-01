---
id: 4
group: "wiring"
dependencies: [1, 2, 3]
status: "completed"
created: 2026-12-11
skills:
  - go
  - bubbletea
complexity_score: 6
complexity_notes: "Touches the TUI refresh path and two CLI commands; the per-profile merge rule must hold so a partial view never deletes other profiles' entries."
---
# Keep the managed ssh config in step: reconcile on each TUI refresh, update after CLI create and reset

## Objective
Call the `sshconfig` writer at the moments the plan names: from each TUI member's successful refresh, so out-of-band starts and stops are picked up and TUI start, stop, create, reset and delete converge on their next refresh, and after a successful `sandbar create` and `sandbar reset`.

## Skills Required
Go; Bubble Tea v2 message flow in `internal/ui`.

## Acceptance Criteria
- [x] TUI: in `refreshCmd` (`internal/ui/commands.go`), off the Update goroutine and only when `prov.List()` succeeded:
  - collect endpoints for VMs that are Running and managed (they carry a provenance marker in this refresh's provenance map), using `provider.SSHEndpointOf` with a `provider.AsPoll` context;
  - fill in each endpoint's profile ID and name from the member's profile;
  - call `sshconfig.ReplaceProfile` for that profile.

  A failed listing, including the Lima #5236 clone race, makes no ssh-config call, so that profile's entries are left as they were. Rejected endpoints and write errors are returned on the message and logged once with `logWarn`. Only report a changed error, not every 5 s tick.
- [x] The refresh command needs the member's `profiles.Profile` (ID and Name). Thread it through `refreshCmd`'s parameters or the member, and update every call site.
- [x] At startup, and whenever the fleet's set of enabled profiles changes, the TUI drops entries for profile IDs that aren't enabled.
- [x] Confirm, by reading the code, that the TUI requests a refresh after start, stop, create, reset and delete complete. If any of them doesn't, add the refresh.
- [x] CLI: after `manage.RecordSuccess*` succeeds in `cmd/sandbar/create.go` and `cmd/sandbar/reset.go`, look up the VM through the bound provider (`Get`), compute its endpoint, and `Upsert` it. When `ok=false`, `Remove` it. A failure prints a warning on stderr and never changes the command's exit status.
- [x] Test isolation: `isolateHostState` (`internal/ui/model_test.go`) already sets `XDG_CONFIG_HOME`. Confirm the `cmd/sandbar` tests that drive create or reset also isolate it, and add `t.Setenv("XDG_CONFIG_HOME", t.TempDir())` where they don't.
- [x] Tests:
  - A UI test drives two refreshes of one member through `providerfake.Provider` with the capability added (a VM running, then stopped). It asserts that the file under the temp `XDG_CONFIG_HOME` gains, then loses, the `sb-<name>` block, and that a second member's pre-seeded entry survives both.
  - A failed listing leaves the file unchanged.
  - A `cmd/sandbar` test shows a successful headless create writes the entry.
- [x] `go test ./... -race` passes, `go vet ./...` and `gofmt -l .` are clean, and the coverage floor in `.github/workflows/test.yml` still holds (`go test ./internal/... -coverprofile`, then compare the total with `COVERAGE_FLOOR`).

## Technical Requirements
- No guest contact or file write on the render path (`View`). The write happens inside the tea.Cmd.
- Keep CLI and TUI behaviour consistent (AGENTS.md "shared operations"). If the endpoint-and-upsert step is more than a few lines, put one helper in `internal/manage` that both CLI commands call.
- `providerfake.Provider` may need an optional field or a small wrapper type to provide `SSHEndpoint`. Follow that package's defaulting contract, where unset means "not supported".

## Input Dependencies
Tasks 1–3.

## Output Artifacts
The working feature end to end; tests.

## Implementation Notes
<details>
- `vmsLoadedMsg` handling is at `internal/ui/model.go` ~1230; `refreshCmd` at `internal/ui/commands.go` ~157. The provenance map is fetched in the same command, after `List`.
- Members and profiles: look at `internal/ui/fleet.go` for how a member holds `profile` (`mem.profile`) and where refresh commands are built. Search for `refreshCmd(` to find every call site.
- Prune disabled profiles where the fleet is (re)built, such as model construction and the profile enable/disable handling in `profilesview.go`. Keep it to one call site if possible.
- Test philosophy: write a few tests, mostly integration. Test critical workflows (refresh adds and removes, partial view preserved, CLI create writes) and skip trivial getters.
</details>
