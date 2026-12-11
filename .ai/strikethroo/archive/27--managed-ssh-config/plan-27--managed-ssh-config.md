---
id: 27
summary: "Maintain a sandbar-owned ssh config file with an sb-<name> Host entry for every running local-Lima and Proxmox VM"
created: 2026-12-11
---

# Plan: Managed SSH Config for Running VMs

## Original Work Order

> I want sandbar to manage an ssh config file with the necessary information for the active VMs. When a VM is provisioned or started, the ssh config should add the new VM info and when it is stopped that info should be removed.
>
> I'm currently manually handling this with `~/.config/sandbar/ssh/config` on my local and including that in my `~/.ssh/config`. It's contents look like this:
>
> ```
> Host sb-<VM NAME>
>   HostName <VM IP>
>   User <USER>
>   IdentityFile <PATH>
>   IdentitiesOnly yes
>   ForwardAgent no
>   UserKNownHostsFile <PATH>
>   StrictHostKeyChecking accept-new
> ```
>
> Then, when needed, I can ssh in with `ssh sb-<VM NAME>`

## Plan Clarifications

| Question | Answer |
|---|---|
| Which backends get entries? | Local Lima and Proxmox. Remote Lima is **out of scope**: its guest accepts only Lima's key, which lives on the remote host, and a ProxyJump/ProxyCommand cannot use a key that is not on the workstation (authentication is end-to-end from the workstation). Remote-Lima users keep using `sandbar shell`. |
| How do Proxmox entries verify the host key? | Reuse sandbar's existing pin: `UserKnownHostsFile` points at the pinned known_hosts file sandbar already materializes, with `HostKeyAlias sandbar-vm-<name>` and `StrictHostKeyChecking yes`. Not `accept-new`. |
| Where does the file live, and who edits `~/.ssh/config`? | `${XDG_CONFIG_HOME:-~/.config}/sandbar/ssh/config`, wholly owned by sandbar. Sandbar never edits `~/.ssh/config`; the docs show the one `Include` line the user adds. |
| When is the file updated? | Immediately after sandbar's own lifecycle actions (create, start, stop, reset, delete; CLI and TUI), **and** reconciled from each TUI refresh's VM listing so out-of-band starts/stops are picked up, writing only when the content changes. |
| Opt-in or always on? | Always on, no setting. The file is inert until the user `Include`s it. |
| Backwards compatibility with the user's hand-written file at the same path? | None required. Sandbar overwrites it; the docs state the file is generated and hand edits are lost. |
| Alias collisions across profiles (same VM name in two scopes)? | `sb-<name>` when unique; when two enabled profiles hold a running VM of the same name, each colliding VM gets `sb-<profile>-<name>` instead. |
| Does a VM get an entry during its build? | Yes. An entry exists while a managed VM is running and its connection details can be resolved, including while provisioning; it is removed when the VM stops or is deleted. |

## Executive Summary

Sandbar will generate and maintain a single ssh config file containing one `Host sb-<name>` block per running, managed VM on the local-Lima and Proxmox backends, so the user can run `ssh sb-<name>` (and `scp`, `git`, editors' remote-SSH) without maintaining the file by hand. The user adds one `Include` line to their own `~/.ssh/config`; sandbar never touches that file.

The file is rewritten from the current state of the fleet: after each lifecycle action sandbar performs, and on each TUI refresh, so a VM started or stopped outside sandbar (Proxmox web UI, `limactl`, a reboot) converges while the TUI is open. Each backend supplies its own connection details through an optional provider capability, because they differ materially: a Proxmox guest has its own IP and a pinned host key, while a local Lima guest is reached on a 127.0.0.1 port Lima picks at start.

The Proxmox entries are stricter than the user's manual template: they check the same pinned host key sandbar itself checks (`StrictHostKeyChecking yes` against sandbar's known_hosts file), so a spoofed guest address is refused and a reset (which yields a new host key and therefore a new pin file) needs no manual `known_hosts` cleanup.

## Context

### Current State vs Target State

| Current State | Target State | Why? |
|---|---|---|
| User hand-maintains `~/.config/sandbar/ssh/config` with each VM's IP, user, key and known_hosts path | Sandbar writes that file from the fleet's live state | Removes manual bookkeeping that goes stale whenever an IP, port or pin changes |
| Entries persist after a VM stops | Entries exist only while the VM is running | A stale entry points at a dead or reassigned address |
| Proxmox entries use `StrictHostKeyChecking accept-new` with a personal known_hosts | Entries use sandbar's pinned known_hosts, `HostKeyAlias sandbar-vm-<name>`, `StrictHostKeyChecking yes` | The guest-agent-reported IP authenticates nothing; the pin is the only real check, and a reset's new key no longer triggers a "host key changed" error |
| Local Lima VMs need `limactl shell` or Lima's per-instance `ssh.config` | Local Lima VMs get `sb-<name>` entries derived from Lima's `ssh.config` | One naming scheme across backends; Lima's port can change across starts, so it must be regenerated |
| No defined behaviour for duplicate VM names across profiles | `sb-<profile>-<name>` for colliding names | Two `Host` blocks with one alias would silently connect to the first |

### Background

- **Fleet model.** The TUI binds every enabled connection profile at once (`provider.BuildFleet`); a CLI command binds one. The file therefore covers the union of all enabled profiles' running VMs when written from the TUI. A CLI action must not erase entries belonging to profiles it did not bind: it updates only the entries for the VM it acted on and preserves the rest of the file's current entries.
- **Proxmox pinning** (`internal/provider/proxmoxhostkey.go`): the pin is recorded in the VM's marker (`host_keys`) and materialized as a content-hashed, write-once known_hosts file under the endpoint's state dir, keyed by `HostKeyAlias sandbar-vm-<name>`. A managed VM whose marker predates pinning gets pinned on sandbar's first connection (`pinOnFirstUse`). The guest IP comes from the QEMU guest agent and "authenticates nothing" (AGENTS.md).
- **Local Lima** writes `<LimaHome>/<name>/ssh.config` with the host-side forwarded port, user and identity file; sandbar already parses it for the guest user (`lima.GuestUserVia`). The port is chosen at start.
- **Polling-path rule** (AGENTS.md): no per-VM API call on the Proxmox polling path; `TestProxmoxRefreshCostDoesNotGrowWithFleetSize` enforces it. Guest-agent IP lookups are per-VM calls.
- **Remote Lima excluded** for the authentication reason in the clarifications. Installing a workstation key in the guest, or a `RemoteCommand limactl shell` entry, were considered and declined.
- **TUI start/stop** exist only in the TUI (`internal/ui/commands.go`); the CLI has create, reset and shell, plus whatever deletes it performs.

## Architectural Approach

```mermaid
flowchart LR
  subgraph Triggers
    A[CLI create / reset] --> W
    B[TUI start / stop / create / reset / delete] --> W
    C[TUI refresh: vmsLoadedMsg per member] --> W
  end
  W[sshconfig writer: render + compare + atomic write under statelock] --> F[(~/.config/sandbar/ssh/config)]
  W -. asks .-> P1[local Lima: SSHEndpoint from instance ssh.config]
  W -. asks .-> P2[Proxmox: SSHEndpoint from cached IP + recorded pin]
  P3[remote Lima: no capability] -. omitted .-> W
  F --> U[user's ~/.ssh/config: Include line]
```

### Provider SSH-endpoint capability

**Objective**: Let each backend describe how a workstation `ssh` reaches one of its VMs, without the writer knowing backend details.

An optional interface on `provider` (detected by type assertion, like `VMHostMemoryProvider`), returning a small value: host name, port, user, identity file, known_hosts file, host-key alias and strict-checking posture. Remote Lima does not implement it and so gets no entries. A VM whose endpoint cannot be resolved (no IP yet, no ssh.config yet, no pin yet) yields "not available", and the VM is simply omitted from this write rather than failing it.

- **Proxmox**: host = the VM's guest-agent IP; user = guest login user; identity = the profile's `identity_path`; known_hosts = the file `knownHostsFile` already materializes for the recorded pin; alias = `hostKeyAlias(name)`; strict checking on. If the marker has no `host_keys` yet, the VM is omitted; the endpoint lookup must not itself trigger `pinOnFirstUse` (that would be a guest connection on the polling path). The IP lookup must respect the polling rule: the reconcile path uses a cached IP and only resolves on a VM newly seen running or with no cached address, under `provider.AsPoll` so the existing per-VM guest-agent backoff applies; lifecycle actions may resolve live.
- **Local Lima**: copy the connection directives Lima itself writes in the instance's `ssh.config` (host name, port, user, identity file, and any proxy directive Lima emits) rather than reconstructing them, so the entry stays correct if Lima changes its transport. Host-key posture matches Lima's own (it does not check, because loopback ports are reused across instances); this is documented as weaker than Proxmox's.
- Every entry adds `IdentitiesOnly yes`, `ForwardAgent no` and `ForwardX11 no`, matching sandbar's forwarding denial for guests (`sshx.DenyForwarding`).

### Config rendering and writing

**Objective**: Produce a deterministic file from a list of endpoints and write it safely.

A small, dependency-free package renders the file: a generated-file header ("managed by sandbar; edits are overwritten; add `Include …` to ~/.ssh/config"), then one block per VM sorted by alias so output is stable and a no-change refresh is detectable by byte comparison. Alias rule: `sb-<name>`, or `sb-<profile>-<name>` for every VM whose name collides across profiles (profile names normalized to characters valid in an ssh `Host` pattern).

**Every value is validated before it is written.** Guest-influenced values (the IP from the guest agent, the user parsed from a file) are a config-injection surface: a value containing whitespace, a newline, `#` or a quote could add directives to the user's ssh config. The IP must parse as an IP address; user, alias and paths must match a conservative character set, and paths are quoted. An endpoint that fails validation is omitted with a logged warning, never written.

Writes go through the established pattern: `statelock` on the file, re-read, merge, compare, write a temp file (mode 0600, directory 0700) and rename. Writing only on change keeps the TUI from touching the file every 5 s.

### Merge semantics across controllers

**Objective**: A partial view of the fleet must never delete entries it cannot see.

Each entry records, in a comment line, the profile it belongs to. A write is a per-profile replacement: the caller supplies the complete set of running endpoints for the profiles it currently has a fresh listing for, and entries from other profiles are kept as they are. A TUI member whose listing failed (including the Lima #5236 clone race, where the TUI keeps the previous fleet) contributes no update for that refresh, so its entries are left as they were. A CLI create/reset updates only its target VM's entry; a delete or stop removes only that VM's entry. Entries for profiles that no longer exist or are disabled are dropped when the TUI writes, since the TUI binds every enabled profile.

### Trigger wiring

**Objective**: Update the file at the moments the user named, plus out-of-band reconciliation.

- TUI: after start, stop, create, reset and delete complete, and in each member's refresh handling once its listing lands. Writing happens off the render path, in a command, never in `View`.
- CLI: after a successful `sandbar create` and `sandbar reset`, and after any delete the CLI performs. Failures to update the ssh config are reported as warnings and never fail the lifecycle action.
- A failed or abandoned build leaves an entry only while the VM is actually running; once stopped or deleted it is removed by the next write.

## Risk Considerations and Mitigation Strategies

<details>
<summary>Technical Risks</summary>

- **Proxmox polling cost**: resolving each VM's IP every refresh would be a per-VM guest-agent call on the polling path.
    - **Mitigation**: cache the IP per VM and resolve only on transition or absence, under `AsPoll` so backoff applies; extend `TestProxmoxRefreshCostDoesNotGrowWithFleetSize` (or an equivalent) to cover the reconcile.
- **Config injection from guest-reported values**: an IP or user with a newline could inject `ProxyCommand` or similar into the user's ssh config.
    - **Mitigation**: strict validation of every value before rendering; a unit test feeds hostile values and asserts they are omitted, not escaped into the file.
- **Lima port changes across starts**: a stale port could connect to another instance's sshd.
    - **Mitigation**: entries are regenerated on start and on every refresh; for Proxmox the strict pin refuses a wrong host outright.
- **Pin file path changes on reset**: the content-hashed known_hosts filename changes with a new key.
    - **Mitigation**: the entry is rewritten after reset completes, pointing at the new file.
- **VM without a recorded pin** (marker predates pinning): writing a non-strict entry would weaken the check.
    - **Mitigation**: omit the VM until sandbar has pinned it on its own first connection.
</details>

<details>
<summary>Implementation Risks</summary>

- **Lost updates between concurrent controllers** (two TUIs, or TUI plus CLI).
    - **Mitigation**: `statelock` + re-read + per-profile merge, the same discipline as the registry's `mutate`.
- **Tests writing to the developer's real `~/.config`**.
    - **Mitigation**: tests isolate `XDG_CONFIG_HOME` (`isolateHostState` already sets it for the profiles store); add a guard test that the writer honors it.
- **Out-of-band changes are only seen while the TUI runs**: with CLI-only use, a VM stopped elsewhere keeps its entry.
    - **Mitigation**: accepted and documented; the stale entry fails to connect (Proxmox: refused by the pin) rather than reaching a wrong host silently.
</details>

## Success Criteria

### Primary Success Criteria

1. With the file `Include`d, `ssh sb-<name>` opens a shell on a running local-Lima VM and on a running Proxmox VM without prompts.
2. Starting a VM (TUI) or creating/resetting one (CLI or TUI) adds its entry; stopping or deleting it removes the entry; a VM stopped out of band disappears from the file at the TUI's next refresh.
3. Proxmox entries use sandbar's pinned known_hosts with `HostKeyAlias sandbar-vm-<name>` and `StrictHostKeyChecking yes`; a guest presenting a different host key is refused by `ssh`.
4. Remote-Lima VMs never appear in the file; entries from profiles not bound by the current process are preserved.
5. Colliding VM names across profiles render as `sb-<profile>-<name>`; non-colliding names render as `sb-<name>`.
6. Guest-supplied values containing whitespace, newlines or ssh-config syntax are never written.
7. `gofmt -l .` is empty, `go vet ./...` and `go test ./... -race` pass, the coverage floor holds, and `mkdocs build --strict` passes.

## Self Validation

1. Run `go build ./cmd/sandbar`, `gofmt -l .`, `go vet ./...` and `go test ./... -race`; confirm all clean.
2. In a scratch environment (`XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME` pointed at temp dirs, separate `LIMA_HOME`), run `sandbar create` for a small local-Lima VM; `cat` the generated `$XDG_CONFIG_HOME/sandbar/ssh/config` and confirm an `sb-<name>` block with `HostName 127.0.0.1`, the Lima port, user and identity file, plus `IdentitiesOnly yes` and `ForwardAgent no`.
3. Run `ssh -F <generated file> sb-<name> true` and confirm exit 0; run `ssh -G -F <generated file> sb-<name>` and confirm the resolved options match the block.
4. Stop the VM via `limactl stop <name>` while the TUI is running (driven in tmux); within one refresh, confirm the block is gone from the file and the file's mtime changed only once. Start it from the TUI and confirm the block returns, with the port matching the new `ssh.config`.
5. Run the unit tests that feed hostile IP/user values and confirm the rendered file contains no injected directives.
6. If a Proxmox profile is available, create a VM, confirm its block's `UserKnownHostsFile` is an existing file containing `sandbar-vm-<name>` keys, and that `ssh -F <file> sb-<name> true` succeeds; then point the entry's known_hosts at a file with a different key and confirm `ssh` refuses. If no Proxmox profile is available, report that this step was skipped.
7. Delete the scratch VM and confirm its block is removed.
8. Run `uvx --with-requirements docs/requirements.txt mkdocs build --strict`.

## Documentation

Yes, documentation and AGENTS.md both need updates:

- **Docs site**: a how-to page (under `docs/using-sandbar/`) covering the `Include` line, the alias rule, which backends are covered and why remote Lima is not, the generated-file warning, and the TUI-only out-of-band reconciliation; add it to `nav:` in `mkdocs.yml`. Add the file to `docs/reference/files-and-state.md`. Note the Proxmox host-key posture in `docs/background/security-model.md`. Follow `docs/contributing/writing-guide.md`.
- **AGENTS.md**: a short entry describing the SSH-endpoint capability, the per-profile merge rule (a partial view never deletes other profiles' entries), the validation-before-render rule for guest-supplied values, and that the Proxmox reconcile must stay off the per-VM polling path.

## Resource Requirements

### Development Skills

Go; the provider seam and fleet bindings; Bubble Tea message flow in `internal/ui`; OpenSSH client config semantics (`Include`, `HostKeyAlias`, `IdentitiesOnly`, quoting rules); Lima's instance layout; the Proxmox pinning code.

### Technical Infrastructure

Existing packages only: `statelock`, `provider`, `lima`, `profiles`. No new module dependencies. Lima with KVM for local validation; a Proxmox profile for the optional Proxmox validation step.

## Integration Strategy

The capability is optional, so `providerfake.Provider` and remote Lima need nothing; tests that exercise the writer add the capability to a fake. The writer is called from the same places that already do post-lifecycle bookkeeping (alongside `manage.RecordSuccess`/registry updates and the TUI's refresh handling), keeping CLI and TUI behaviour consistent per the repo's shared-operation rule.

## Notes

- Out of scope: editing `~/.ssh/config`, a setting to disable the feature, preserving hand-written entries, remote-Lima entries, and any change to guest provisioning.
- The user's existing hand-written file will be overwritten on first write.

## Task Dependencies

```mermaid
graph TD
    001[Task 1: sshconfig package] --> 002[Task 2: SSHEndpointer + local Lima]
    001 --> 003[Task 3: Proxmox SSHEndpoint]
    002 --> 003
    001 --> 004[Task 4: Wire into TUI and CLI]
    002 --> 004
    003 --> 004
    004 --> 005[Task 5: Docs and AGENTS.md]
```

## Execution Blueprint

**Validation Gates:**
- Reference: `/config/hooks/POST_PHASE.md`

### ✅ Phase 1: File format and writer
**Parallel Tasks:**
- ✔️ Task 001: Build the `internal/sshconfig` package

### ✅ Phase 2: Provider capability (Lima)
**Parallel Tasks:**
- ✔️ Task 002: `provider.SSHEndpointer` and the local Lima implementation (depends on: 001)

### ✅ Phase 3: Provider capability (Proxmox)
**Parallel Tasks:**
- ✔️ Task 003: Proxmox `SSHEndpoint` (depends on: 001, 002)

### ✅ Phase 4: Wiring
**Parallel Tasks:**
- ✔️ Task 004: Reconcile on TUI refresh; update after CLI create and reset (depends on: 001, 002, 003)

### ✅ Phase 5: Documentation
**Parallel Tasks:**
- ✔️ Task 005: Docs site and AGENTS.md (depends on: 004)

### Post-phase Actions

### Execution Summary
- Total Phases: 5
- Total Tasks: 5

## Execution Summary

**Status**: ✅ Completed Successfully
**Completed Date**: 2026-12-11

### Results
- `internal/sshconfig`: renders, validates and per-profile-merges the managed file at `${XDG_CONFIG_HOME:-~/.config}/sandbar/ssh/config`. It writes under a statelock, only on a change, at mode 0600.
- `provider.SSHEndpointer` and `SSHEndpointOf`:
  - Local Lima copies the connection directives from the instance's `ssh.config`.
  - Proxmox uses the cached guest address and the recorded pin (`HostKeyAlias`, sandbar's known_hosts, `StrictHostKeyChecking yes`) and never connects or pins.
  - Remote Lima opts out.
- Wiring:
  - Each TUI refresh reconciles its profile's entries; a failed listing or marker read writes nothing.
  - The TUI prunes disabled and deleted profiles.
  - `sandbar create` and `sandbar reset` update the VM's entry and only warn on problems.
- Docs: new page `docs/using-sandbar/ssh-config.md`, plus updates to files-and-state, the security model and AGENTS.md.
- Commits: 3957e23, ddf7b1f, bbf7b35, efabdfc, f368ac4, 3cd07f2.

### Noteworthy Events
- Code review gate: the `st-code-review` skill is not installed in this repository, so no review result was produced and the gate did not run. No findings were acted on or ignored.
- `SSHEndpointOf`'s parameter order was changed to put `ctx` first, as Go convention expects.
- Task 4 changed the writer so a write with nothing to write creates no file. Without it, every TUI start with no running VMs would create a header-only file.
- `ClearAllForwardings yes`, which was in the task 1 spec but not in the user's template, was removed after the docs work showed it silently disables `ssh -L` on `sb-` entries. Agent and X11 forwarding stay denied.
- Self Validation:
  - Steps 2–4, 6 and 7 need a real Lima or Proxmox VM. This guest has no `limactl` or QEMU, and no Proxmox profile, so those steps were **not run**.
  - Ran instead: rendered entries through the production package and checked them with real `ssh -G`. Injected values were rejected, and collision aliases (`sb-local-dev`, `sb-home-lab-dev`) rendered.
  - Real `ssh` against the guest's own sshd refused a wrong pinned key ("Host key verification failed"). With the right pin it got past host-key checking to authentication.
  - Steps 1, 5 and 8 passed: gofmt, vet, `go test ./... -race`, coverage 90.5% against the 90.2% floor, and `mkdocs build --strict`.

### Necessary follow-ups
- Run the real-VM self-validation (create, start and stop a local Lima VM; a Proxmox VM if available) on a host with Lima or Proxmox before merging.
- A stale local Lima entry, left by a VM stopped while the TUI was closed, can reach another local VM that Lima gave the same port, because Lima's posture doesn't check host keys. This is documented. Consider whether that is acceptable.
