---
id: 4
group: "docs"
dependencies: [1]
status: "completed"
created: 2026-12-11
skills:
  - technical-writing
  - mkdocs
complexity_score: 3
---
# Document lifecycle scripts

## Objective
Document the feature for users (MkDocs site) and for agents (`AGENTS.md`).

## Skills Required
Technical writing following `docs/contributing/writing-guide.md`; MkDocs nav.

## Acceptance Criteria
- [x] A new page, `docs/using-sandbar/lifecycle-scripts.md`, covers:
  - the directory layout (`~/.config/sandbar/scripts/{after-create,after-reset,after-start}/` on the workstation, honouring `XDG_CONFIG_HOME`) and the run rules: executable regular files, hidden ones skipped, name order, run in the VM as the VM user, `sudo` available, each script's own shebang;
  - the environment variables `SANDBAR_VM_NAME`, `SANDBAR_PROFILE` and `SANDBAR_LIFECYCLE`;
  - the 5-minute timeout and the requirement to detach long-running work;
  - that a failure warns but doesn't fail, and that after-start runs only when the board starts or restarts the VM, never for a start-at-boot or a bare `limactl start`;
  - that `sandbar create --recreate` runs after-reset;
  - two examples: installing the `xterm-ghostty` terminfo (`infocmp -x xterm-ghostty` on the workstation, pasted into a script that pipes it to `sudo tic -x -`), and starting Claude Code detached in tmux session `main` with `--dangerously-skip-permissions --remote-control "$SANDBAR_VM_NAME"`. The second notes that a new VM must sign in to Claude on first attach, and that the `claude` launcher's one-time questions already offer Remote Control and bypass mode.
- [x] The page is added to `mkdocs.yml` `nav:` under "Using sandbar".
- [x] `docs/reference/files-and-state.md` has a row for the scripts directory.
- [x] `AGENTS.md` gets a short paragraph covering:
  - the runner is shared (`provision.RunLifecycleScripts`) and called only on success paths, after secrets, in both CLI and TUI;
  - warn-not-fail;
  - script names and values travel as argv only;
  - after-start covers only sandbar-initiated starts.
- [x] `uvx --with-requirements docs/requirements.txt mkdocs build --strict` succeeds.

## Technical Requirements
Read `docs/contributing/writing-guide.md` first and follow its voice, word list and review passes.

## Input Dependencies
Task 1, for the exact names, timeout and behaviour. Read `internal/provision/lifecycle.go`.

## Output Artifacts
New docs page, nav entry, reference row, AGENTS.md paragraph.

## Implementation Notes
<details>
<summary>Detailed guidance</summary>

- Look at `docs/using-sandbar/secrets.md` or `shells.md` for page structure, and place the nav entry near them.
- Example scripts must start with `#!/bin/sh` or `#!/bin/bash` and be shown with `chmod +x`.
- The Claude example should guard against an existing `main` session (`tmux has-session -t =main 2>/dev/null || tmux new-session -d -s main …`) so after-start on a running session doesn't fail.
</details>
