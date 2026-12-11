---
id: 5
group: "documentation"
dependencies: [4]
status: "completed"
created: 2026-12-11
skills:
  - technical-writing
  - mkdocs
complexity_score: 3
---
# Document the managed ssh config (docs site and AGENTS.md)

## Objective
Tell users how to use the generated file, and record the invariants future agents must keep.

## Skills Required
Technical writing to the repository's writing guide; MkDocs Material nav.

## Acceptance Criteria
- [x] Read `docs/contributing/writing-guide.md` first, and follow it.
- [x] New page `docs/using-sandbar/ssh-config.md`, added to `nav:` in `mkdocs.yml` beside the other using-sandbar pages. It covers:
  - the `Include ~/.config/sandbar/ssh/config` line, placed near the top of `~/.ssh/config`, before any `Host *` block;
  - `ssh sb-<name>`, and the `sb-<profile>-<name>` rule when two profiles hold a VM of the same name;
  - which backends get entries (local Lima, Proxmox), and why remote Lima doesn't (the guest only accepts a key held on the remote host; use `sandbar shell`);
  - that the file is generated and hand edits are lost;
  - when it changes: CLI create and reset, and each TUI refresh, so a VM stopped outside sandbar only disappears while the TUI is running;
  - host-key checking: Proxmox entries check sandbar's pinned key strictly, local Lima entries match Lima's own unchecked loopback posture, and a Proxmox VM created before pinning appears only after sandbar has connected to it once.
- [x] `docs/reference/files-and-state.md` lists the file, its owner (sandbar) and its mode (0600).
- [x] `docs/background/security-model.md` gets a short note: entries deny agent and X11 forwarding, and Proxmox entries reuse the pin.
- [x] `AGENTS.md` gets a concise entry describing:
  - the `provider.SSHEndpointer` capability, and that remote Lima deliberately opts out by override because it embeds `*limaProvider`;
  - the per-profile merge rule: a partial view never deletes other profiles' entries, and a failed listing writes nothing;
  - validating guest-supplied values before rendering;
  - that the Proxmox endpoint never pins or connects and stays off the per-VM polling path.
- [x] `uvx --with-requirements docs/requirements.txt mkdocs build --strict` passes.

## Technical Requirements
Docs follow the writing guide. Keep `AGENTS.md` style consistent with neighbouring bullets: a short "why" for each rule. Don't refer to plans or tasks.

## Input Dependencies
Task 4 (final behaviour and names).

## Output Artifacts
New docs page, updated reference and background pages, and `AGENTS.md`.

## Implementation Notes
<details>
Check the actual function and type names in the code before writing them into AGENTS.md. Place the AGENTS.md entry near the `internal/` package layout list (add an `sshconfig` bullet) or as a short section after "VM naming".
</details>
