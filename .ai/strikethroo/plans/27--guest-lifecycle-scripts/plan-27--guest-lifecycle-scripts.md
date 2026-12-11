---
id: 27
summary: "Run user-supplied scripts from ~/.config/sandbar/scripts/<lifecycle>/ inside a VM after it is created, reset, or started by sandbar"
created: 2026-12-11
---

# Plan: Guest Lifecycle Scripts

## Original Work Order

> I am not an expert in this project, so there may already be solutions that I am not aware of. I'd like to have a way to customize VMs either as they are provisioned or immediately afterwords. Specific things that I need include configuring a custom TERM to avoid errors like:
>
> ```
> Setting up xterm-ghostty terminfo ...
> Warning: failed to install terminfo
> ```
>
> I'd also like to automatically spin up my claude code when the VM is ready with
>
> ```
> claude --dangerously-skip-permissions --remote-control <VM NAME>
> ```
>
> There may be a few other things, but the solution I have envisioned is scripts in ~/.config/sandbar/scripts/<LIFECYCLE>.

## Plan Clarifications

| Question | Answer |
| --- | --- |
| Where does the Ghostty terminfo warning appear? | When attaching with `sandbar shell` / the board's `S`. |
| Where should a lifecycle script run? | In the guest, as the VM user. sandbar copies the script in and runs it. |
| Which lifecycle points run scripts? | After create, after reset, after start. |
| What does "after start" cover? | Only starts sandbar initiates (the board's start and restart). Boots sandbar did not trigger (Proxmox start-at-boot, a bare `limactl start`) run nothing. |
| What happens when a script fails? | sandbar warns, naming the script and its exit status. The create, reset or start still counts as successful. |
| Global, per-profile or per-VM scripts? | Global only. Scripts get the VM name, profile and lifecycle as environment variables and can branch on them. |
| Is backwards compatibility required? | No. The feature is new and opt-in: with no scripts directory, behaviour is unchanged. |
| Should sandbar also ship Ghostty's terminfo built in? | No. That case is handled by a user script. |

## Executive Summary

sandbar provisions VMs with a fixed Ansible playbook. Users have no supported way to add their own setup without editing the repository. This plan adds **guest lifecycle scripts**: executable files in `${XDG_CONFIG_HOME:-~/.config}/sandbar/scripts/{after-create,after-reset,after-start}/` on the workstation. sandbar copies each one into the VM and runs it as the VM user once the matching step succeeds. This covers the user's two concrete needs:

- installing the `xterm-ghostty` terminfo entry, which Debian 13's `ncurses-term` does not ship;
- launching Claude Code detached in tmux with `--dangerously-skip-permissions --remote-control "$SANDBAR_VM_NAME"`.

Users can add other customizations the same way.

Scripts run in the guest, not on the workstation, so one transport works on every backend (local Lima, remote Lima, Proxmox). The provider's existing guest-command and copy methods carry it, just as saved secrets are already applied after a start. Script failures warn rather than fail: by the time the scripts run, the VM is built, and a typo in a personal script should not turn a good VM's tile red. A fixed timeout stops a script that never exits, so a VM can't stay "Building" forever.

Some of this already exists. The `claude` launcher asks once whether to enable Remote Control and bypass-permissions mode, and a reset can preserve those answers. What's missing is starting Claude automatically and running arbitrary setup, and this feature fills those two gaps.

## Context

### Current State vs Target State

| Current State | Target State | Why? |
| --- | --- | --- |
| No supported way to run user setup in a VM after provisioning | Executable files in `~/.config/sandbar/scripts/<lifecycle>/` run in the guest after create, reset and sandbar-initiated start | Users customize VMs without forking the playbook |
| Ghostty users see a terminfo warning and lack `xterm-ghostty` in the guest | An after-create/after-reset script can install the terminfo entry with `tic` | Removes the warning without a sandbar-specific Ghostty feature |
| Claude Code must be launched by hand after every create, reset or start | A script can start Claude detached in tmux, named after the VM | The session appears in Remote Control without attaching first |
| CLI and TUI share create/reset post-success steps (`settleSecrets` / `provisionDoneMsg`) | Both also run the same lifecycle-script step, through one shared operation | AGENTS.md requires CLI and TUI parity for shared operations |

### Background

- **Where secrets are applied today:** saved secrets are written into a running guest by `provision.ApplySecrets`. The board calls it after `startCmd` and `restartCmd` (`internal/ui/commands.go`), and create/reset call it through `settleSecrets` (CLI, `cmd/sandbar/secrets.go`) and the `provisionDoneMsg` handler (TUI). A secrets failure there is a warning, not a failure. Lifecycle scripts follow the same placement and the same warn-not-fail rule, and run after secrets are applied so scripts can use them.
- **No CLI start:** there is no `sandbar start` command, so after-start applies only to the board's start (`s`) and restart.
- **Guest transport:** `provider.Provider` exposes `Copy`, `Shell`, `ShellOut` and `ShellStreamOut`, and these work on all three backends. Script delivery must use them, so no backend-specific path is needed. Proxmox guest connections must go through the pinned `guestConn` path, and these provider methods already do.
- **Claude Code login:** a freshly created VM is not signed in to Claude Code. An after-create script that starts `claude` in a detached tmux session leaves it at the sign-in prompt, which the user completes on first attach. A reset that preserved agent state is already signed in. The docs must state this. The feature does not try to automate sign-in.
- **tmux session name:** the attach expression (`internal/guestsh`) attaches to session `main` when it exists, otherwise it creates it. A script that runs `tmux new-session -d -s main …` therefore puts Claude where `sandbar shell` will open.
- **Ghostty warning origin:** the user sees the warning when attaching via `sandbar shell`. The fix offered is that a script can install the `xterm-ghostty` terminfo entry in the guest (system-wide with `sudo tic -x`, or in `~/.terminfo`). The plan does not add built-in Ghostty support.

## Architectural Approach

```mermaid
flowchart LR
    subgraph Workstation
      D["~/.config/sandbar/scripts/&lt;lifecycle&gt;/"]
      O[Create / Reset / Start succeeds]
      R[Shared runner]
    end
    subgraph Guest VM
      T[Temporary script dir]
      X[Run each script as VM user\nwith SANDBAR_* env and a timeout]
    end
    O --> R
    D -->|discover executables, name order| R
    R -->|Provider.Copy| T
    R -->|Provider guest command| X
    X -->|exit status + output| R
    R -->|warnings| UI[CLI stderr / TUI log]
```

### Script discovery (workstation side)

**Objective**: Decide which files run, in a predictable order, without surprises.

- Root directory: `${XDG_CONFIG_HOME:-~/.config}/sandbar/scripts/`, with one subdirectory per lifecycle: `after-create`, `after-reset`, `after-start`. These exact names are the contract.
- A missing root or lifecycle directory means "no scripts" and is silent.
- Runs every **regular, executable** file directly inside the lifecycle directory, sorted by name (bytewise), like `run-parts`. Skips hidden files, non-executables, directories and anything that isn't a regular file. sandbar does not recurse into subdirectories.
- Each script runs through its own shebang, so any interpreter present in the guest works.
- Discovery is pure filesystem reads on the workstation and does no guest I/O.

### Shared runner

**Objective**: One operation that both the CLI and the TUI call, so the lifecycles can't drift between surfaces.

- Lives beside `ApplySecrets` in `internal/provision`, or in a small new `internal` package if that reads more cleanly. Either way it is not in `cmd/sandbar`, because the TUI cannot import that package.
- Inputs: a guest-command/copy seam (the same shape `ApplySecrets` uses, so tests can fake it), the VM name, the connection profile name, the lifecycle, and an output writer.
- Steps:
  1. Discover scripts. If none exist, return immediately with no guest contact.
  2. Copy them into a fresh temporary directory under the guest user's home.
  3. Run each in order as the guest user, with these environment variables: `SANDBAR_VM_NAME`, `SANDBAR_PROFILE`, `SANDBAR_LIFECYCLE`.
  4. Remove the temporary directory.
- Each script's stdout/stderr goes to the output writer, which is the job log for create and reset, and the terminal for CLI commands.
- Script names and paths reach the guest only as separately quoted argv elements, never spliced into a `bash -c` string.
- Each script has a fixed, generous timeout. A script that exceeds it is killed and reported as timed out. Long-running work, such as an agent session, must be detached by the script (for example `tmux new-session -d`).
- Result: a list of per-script warnings (script name plus exit status, or "timed out"). One script's failure does not stop the scripts after it. A failure to copy or set up the temporary directory is a single warning.
- Any guest output folded into a warning shown in the TUI passes through `guesttext.Line`, per the existing guest-text rule.

### Lifecycle wiring

**Objective**: Run the right lifecycle at the right point on every surface the user chose.

- **after-create**:
  - CLI: `sandbar create`, after `settleSecrets`.
  - TUI: the `provisionDoneMsg` success path for a fresh create, after secrets are applied.
  - Templates: a create from a template counts as a create.
- **after-reset**:
  - CLI: `sandbar reset`, after a successful `manage.Reset`, including a `--from-backup` resume that completes, and after secrets are settled.
  - TUI: the `R` success path, at the same point.
  - `sandbar create --recreate` rebuilds an existing VM. Treat it as a reset if the code path is the reset path, otherwise as a create. Implementation must pick one and document it.
- **after-start**: the board's `startCmd` and `restartCmd`, after `ApplySecrets`. Script warnings join the existing `warn` string on `actionDoneMsg`.
- Failed or cancelled operations run no scripts.

### Documentation

**Objective**: Make the feature discoverable and safe to use.

- A new docs page or section under `docs/using-sandbar/`. It covers:
  - the directory layout, the run rules (executable, name order, guest user, `sudo` available) and the environment variables;
  - the timeout and the requirement to detach long-running work;
  - the warn-not-fail behaviour, and that after-start runs only for starts sandbar performs;
  - two worked examples: installing the `xterm-ghostty` terminfo entry, and launching Claude in a detached tmux session named for the VM, with the note that a fresh VM must sign in to Claude first.
- Add the scripts directory to `docs/reference/files-and-state.md`.
- Add the page to `mkdocs.yml` `nav:`.

## Risk Considerations and Mitigation Strategies

<details>
<summary>Technical Risks</summary>

- **A script that never exits hangs a create, reset or start**: a VM would stay "Building", or a start would never report.
    - **Mitigation**: a fixed per-script timeout, enforced in the guest, plus documentation that long-running work must be detached.
- **The Ghostty terminfo warning may have a cause a guest script cannot fix**: the warning is printed by the terminal's integration, and installing the entry may not silence it on every path.
    - **Mitigation**: validation installs the entry in a real VM and confirms `infocmp xterm-ghostty` succeeds in the guest and that `sandbar shell` from a Ghostty terminal no longer prints the warning. If the warning persists, report it to the user instead of claiming a fix.
- **Script names with unusual characters**: names come from the workstation, but they still cross into a guest shell.
    - **Mitigation**: pass names as argv elements with the existing remote-token quoting. Never build a shell string from them.
</details>

<details>
<summary>Implementation Risks</summary>

- **CLI/TUI drift**: wiring the hook in one surface and forgetting the other is exactly the failure AGENTS.md warns about for `settleSecrets`/`provisionDoneMsg`.
    - **Mitigation**: one shared runner, and tests on both surfaces asserting it is called for create and reset.
- **Tests touching host state**: discovery reads `XDG_CONFIG_HOME`.
    - **Mitigation**: every test isolates `XDG_CONFIG_HOME` (and the existing `isolateHostState` variables) to a temp dir.
- **Scripts running on failed builds**: a script against a half-provisioned VM would produce confusing errors.
    - **Mitigation**: call the runner only on success paths. Add a test that a failed create runs nothing.
</details>

<details>
<summary>Security Considerations</summary>

- **New host → guest channel**: scripts are workstation-authored code delivered into the guest, in the same direction secrets already travel. Nothing flows back except exit status and output text.
    - **Mitigation**: no new writable mount. Copy only through the provider's existing copy method, and remove the temporary directory afterwards. Guest output shown in the TUI is sanitized via `guesttext`.
</details>

## Success Criteria

### Primary Success Criteria

1. With no `~/.config/sandbar/scripts/` directory, create, reset and start behave exactly as before, with no extra guest commands. A test with a failing fake guest runner proves the runner is never contacted.
2. With executable scripts in `after-create`, `after-reset` and `after-start`, each runs in the guest as the VM user, in name order, with `SANDBAR_VM_NAME`, `SANDBAR_PROFILE` and `SANDBAR_LIFECYCLE` set correctly. This holds for the CLI (`sandbar create`, `sandbar reset`) and the TUI (`n`, `R`, board start and restart).
3. A script exiting non-zero, or exceeding the timeout, produces a warning naming it, and the operation still reports success. Later scripts still run.
4. In a real VM, an after-create script installing `xterm-ghostty` terminfo makes `infocmp xterm-ghostty` succeed in the guest, and an after-create script launching Claude detached in tmux session `main` leaves a `claude` process running that `sandbar shell` attaches to.
5. `go vet ./...`, `gofmt -l .` (empty), `go test ./...` and `mkdocs build --strict` pass. The coverage floor is not lowered.

## Self Validation

1. Run `gofmt -l .` (expect no output), `go vet ./...` and `go test ./... -race`, and confirm all pass.
2. Run `uvx --with-requirements docs/requirements.txt mkdocs build --strict` and confirm it succeeds.
3. Build the binary with `go build ./cmd/sandbar`. Create `$XDG_CONFIG_HOME/sandbar/scripts/after-create/` in an isolated `XDG_CONFIG_HOME` and add three scripts:
   - `10-env`: writes `env | grep SANDBAR_` and `id -un` to `~/lifecycle-proof.txt`;
   - `20-fail`: runs `exit 3`;
   - `30-after`: touches `~/after-fail-ran`.
   Add a non-executable `40-skip` file as well.
4. Run `sandbar create` for a small test VM against local Lima (requires `limactl` and KVM, available in this dev VM). Confirm the CLI prints a warning naming `20-fail` and exit status 3, and that the create still exits 0.
5. With `sandbar shell <vm>` or `limactl shell`, confirm the guest state:
   - `~/lifecycle-proof.txt` shows the correct VM name, profile `local` and lifecycle `after-create`, and the user is the VM user, not root;
   - `~/after-fail-ran` exists;
   - nothing from `40-skip` ran;
   - the guest's temporary script directory has been removed.
6. Replace the scripts with an after-create script that installs `xterm-ghostty` terminfo (`tic -x` from an embedded `infocmp -x` dump) and one that runs `tmux new-session -d -s main "claude --dangerously-skip-permissions --remote-control \"$SANDBAR_VM_NAME\""`. Recreate the VM, then confirm `infocmp xterm-ghostty` succeeds in the guest and `pgrep -a claude` shows the process with the VM name.
7. Add an `after-reset` script that writes a marker file. Run `sandbar reset <vm>` and confirm the marker exists and `after-create` scripts did not run again.
8. Add a script that sleeps beyond the timeout (temporarily lowered through the test seam, or verified in a unit test with a fake clock) and confirm it is reported as timed out without hanging the operation.
9. Launch the TUI (`go run ./cmd/sandbar`) under tmux, stop the test VM, start it with `s`, and confirm an `after-start` marker file appears and any warning shows in the board's log line.
10. Delete the test VM.

## Documentation

- **User docs (required):** a new page or section under `docs/using-sandbar/` as described under Documentation in the architectural approach, linked from `mkdocs.yml` `nav:`. Follow `docs/contributing/writing-guide.md`.
- **`docs/reference/files-and-state.md`:** add the workstation `scripts/` directory row.
- **`AGENTS.md`:** yes, a short entry is needed. It states that lifecycle scripts run only through the shared runner, on success paths, after secrets are applied, in both CLI and TUI. It also restates the warn-not-fail rule, the argv-only script-name rule, and that after-start covers only sandbar-initiated starts. Future agents need this to avoid wiring one surface only, or turning a script failure into a failed build.

## Resource Requirements

### Development Skills

- Go, including the Bubble Tea v2 TUI's command/message flow.
- Familiarity with the `provider.Provider` guest transport and the `ApplySecrets` pattern.
- Shell scripting for the guest-side runner (timeout, environment, cleanup).

### Technical Infrastructure

- Existing toolchain only: Go, `limactl` with KVM for real-VM validation, `uvx` for the docs build.
- No new module dependencies.

## Integration Strategy

The runner hooks into the success paths that already apply secrets: `settleSecrets` / `provisionDoneMsg` for create and reset, and `startCmd` / `restartCmd` for start. No provider interface changes are needed: the runner uses existing guest command and copy methods, so all three backends get the feature at once.

## Notes

- Out of scope: per-profile or per-VM scripts, workstation-side scripts, every-boot (systemd) hooks, built-in Ghostty terminfo, and a `sandbar start` command.
- The existing `claude` launcher already offers Remote Control and bypass-permissions mode as one-time opt-ins. The docs example should mention that.

## Task Dependencies

```mermaid
graph TD
    001[Task 001: Shared lifecycle-script runner] --> 002[Task 002: CLI wiring]
    001 --> 003[Task 003: TUI wiring]
    001 --> 004[Task 004: Documentation]
```

## Execution Blueprint

**Validation Gates:**
- Reference: `/config/hooks/POST_PHASE.md`

### ✅ Phase 1: Shared runner
**Parallel Tasks:**
- ✔️ Task 001: Shared lifecycle-script runner

### ✅ Phase 2: Wiring and documentation
**Parallel Tasks:**
- ✔️ Task 002: Run lifecycle scripts from `sandbar create` and `sandbar reset` (depends on: 001)
- ✔️ Task 003: Run lifecycle scripts from the TUI's create, reset, start and restart (depends on: 001)
- ✔️ Task 004: Document lifecycle scripts (depends on: 001)

### Post-phase Actions

### Execution Summary
- Total Phases: 2
- Total Tasks: 4

## Execution Summary

**Status**: ✅ Completed Successfully (real-VM validation still outstanding; see follow-ups)
**Completed Date**: 2026-12-11

### Results
- `internal/provision/lifecycle.go`: `RunLifecycleScripts` and `LifecycleScriptsDir`, plus the `after-create`, `after-reset` and `after-start` constants.
  - Discovers executable regular files in `${XDG_CONFIG_HOME:-~/.config}/sandbar/scripts/<lifecycle>/`, in name order.
  - Streams each one over stdin into the guest. There it runs as `sudo -H -u <user>`, with the `SANDBAR_*` variables, under `timeout --kill-after=10 300`, with output redirected so detached children can't hold the session open, and its temp dir removed afterwards.
  - Returns warnings, never errors.
- CLI (`cmd/sandbar/lifecycle.go`):
  - `sandbar create` runs after-create.
  - `sandbar create --recreate`, `sandbar reset` and a completed `--from-backup` resume run after-reset.
  - All of these run after `settleSecrets`.
- TUI:
  - `settleGuestCmd` runs after-create or after-reset after a successful build, chosen by `job.Recreates`.
  - `startCmd` and `restartCmd` run after-start, after `ApplySecrets`.
  - Warnings go through the existing `actionDoneMsg` → `logMsg` path, which sanitizes them with `guesttext.Line`.
- Docs:
  - New page `docs/using-sandbar/lifecycle-scripts.md`, with the Ghostty terminfo and Claude Remote Control examples.
  - A nav entry, and a row in `files-and-state.md`.
  - An `AGENTS.md` paragraph on the runner's invariants.

### Noteworthy Events
- **Delivery mechanism:** scripts reach the guest over stdin via `Shell`, the `ApplySecrets` pattern, instead of `Provider.Copy` as the plan sketched. This works on every backend with no new provider surface.
- **actionDoneMsg change:** the handler now shows `warn` even when `err` is set, so a failed secrets apply cannot hide script warnings.
- **New test seam:** `cmd/sandbar/reset.go` gained a `resetProviderFor` function-var seam so `runReset` can be tested against `providerfake`.
- **Gates passed:**
  - `gofmt -l .` is empty;
  - `go vet ./...`, `go build ./cmd/sandbar` and `go test ./...` all exit 0;
  - `mkdocs build --strict` exits 0;
  - all four tasks are `completed`.
- **Self Validation steps 4–9 (real Lima VM) could not run:** `limactl` is not installed in this dev VM. Substitute check: the real `RunLifecycleScripts` drove a local runner that executes its exact argv, with real `sudo -H -u` and the real guest script. Confirmed:
  - the `SANDBAR_*` values and the user;
  - the non-executable file skipped;
  - exit 3 producing a warning while later scripts still ran;
  - the docs' Ghostty example installing an entry `infocmp` resolves;
  - the docs' Claude example leaving a detached tmux `main` session whose (fake) `claude` received `--dangerously-skip-permissions --remote-control demo-vm`;
  - after-start re-run exiting cleanly through the guard;
  - the runner returning in under 0.1 s;
  - no temp dirs left behind.
- **Code review gate:** the `st-code-review` skill is not installed in this repository, so the review gate did not run. No review JSON line was produced.

### Necessary follow-ups
- Run Self Validation steps 4–9 on a host with Lima (and ideally a Proxmox profile), including `sandbar shell` from Ghostty, to confirm the terminfo warning is gone.
- Confirm that `claude --remote-control <name>` takes the session name as its argument, as the docs example assumes.
- Run a code review of the branch (for example `/code-review`), since the strikethroo review gate was unavailable.
