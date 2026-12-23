---
id: 29
summary: "Open VS Code in the workstation's browser for a running VM, with `c` in the TUI and `sandbar code NAME`"
created: 2026-12-22
---

# Plan: Open VS Code in the Browser

## Original Work Order

> New feature: from the sandbar TUI, launch VS code in the browser. Typing `c` sets off a chain of events:
>
> 1. Downloads & installs VS Code CLI https://code.visualstudio.com/sha/download?build=stable&os=cli-alpine-x64 (if needed)
> 2. Starts the code server with browser-based VS code ui. `code serve-web --without-connection-token --host 0.0.0.0 --port <PORT>`
> 3. Launches host's browser to `<IP>:<PORT>` allowing users to interact with VM via the VS Code UI

## Plan Clarifications

| Question | Answer |
| --- | --- |
| How does the browser reach the server? | Bind the guest's loopback, not `0.0.0.0`, and reuse the browser review's forwarding on every backend. |
| Is a connection token required? | Yes, a random token per session. The user first chose no token, then changed the answer once tests showed that a tokenless server accepts any `Host` header. |
| How long does a session last? | Until sandbar quits or the VM stops, restarts, resets or is deleted. A second `c` reopens the browser on the same session. |
| How is Microsoft's license handled? | Ask once per workstation and remember a yes. |
| Which folder opens? | None. VS Code decides. |
| Is there a CLI equivalent? | Yes: `sandbar code NAME`, in the foreground until Ctrl-C. |
| Is backwards compatibility needed? | Existing VMs work without a reset. VM markers, profiles and existing CLI flags do not change. |
| What must be true before a PR opens? | The user said an earlier attempt to connect with a token did not work. Token access must be verified as working **before the PR is opened**. The user later recalled that the VS Code UI loaded and then an error box appeared; its text is not known. |

## Executive Summary

Pressing `c` on a running VM's tile, or running `sandbar code NAME`, opens VS Code in the workstation's browser, connected to that VM. sandbar installs the VS Code CLI in the guest if it is missing, starts `code serve-web`, makes it reachable from the workstation, waits for it to answer and opens the browser.

The access method differs from the work order. Binding `0.0.0.0` without a token would give anyone on a Proxmox VM's network an editor and terminal in it, and a Lima guest's IP is generally not reachable from the workstation. The server therefore binds guest loopback and requires a random token. The connection uses `Provider.ForwardArgv`, as the browser review does.

Each VM gets its own `*.localhost` hostname in the browser. This is required for correctness: VS Code's token cookie is scoped to the hostname and ignores the port, so sessions that share `127.0.0.1` sign each other out. That may be related to the earlier failure, but this has not been confirmed.

## Context

### Current State vs Target State

| Current State | Target State | Why? |
| --- | --- | --- |
| `c` does nothing on the board | `c` opens VS Code for the focused running VM | The requested feature |
| Editing in a VM means a shell or a manual setup | A browser editor with a terminal, on all three backends | Work with a VM's files without setup |
| The VS Code CLI is not in the guest | Installed on first use, for the guest's architecture | No base image change; existing VMs work |
| Only the browser review forwards a guest port | Editor sessions do too, and several VMs can have one at once | Same private path to the guest |
| No CLI equivalent | `sandbar code NAME` | `AGENTS.md` requires CLI and TUI parity |

### Background

These facts were measured on 2026-12-22 with the stable x64 CLI (1.151.1), in a Debian VM. Browser results come from headless Chromium.

- **Token:** with `--connection-token-file`, requests without the token got 403, including those with a foreign `Host`. Opening `/?tkn=<token>` redirects and sets a `vscode-tkn` cookie. The token did not appear in any process's arguments.
- **No token:** page and WebSocket requests with `Host: evil.example` were accepted, which allows DNS rebinding.
- **Cookie clash:** with two sessions on `127.0.0.1`, opening B made a reload of A return 403. `--server-base-path` did not help, because the cookie path stays `/`. With `a.localhost` and `b.localhost`, both sessions loaded the workbench, opened WebSockets and survived a reload, through a proxy listening on a different port from the server.
- **Startup:** `--port 0` picks a free port and prints `Web UI available at http://127.0.0.1:<port>?tkn=<token>`. The first request triggers the server download. Until it is ready the server returns 202, then 200. This took about 10 seconds.
- **Disk:** the downloaded server uses about 610 MB under the CLI data directory. `--cli-data-dir` moves it out of the home directory. Extensions and settings stay in `~/.vscode-server`.
- **Shutdown:** SIGTERM to the CLI process alone leaves its `code-server` and `node` children running. Signalling the process group stops all of them.
- **License:** without a terminal, the CLI prints the license notice and starts anyway, so sandbar must do the asking.
- **Architecture:** Microsoft publishes `cli-alpine-arm64` at the same endpoint. VMs on Apple Silicon need it.

## Architectural Approach

A new internal package owns one editor session. The TUI and the CLI both use it, in the way `internal/landreview` serves both today.

```mermaid
sequenceDiagram
    participant U as User
    participant S as sandbar
    participant G as Guest VM
    participant B as Browser
    U->>S: c, or sandbar code NAME
    S->>U: License prompt (first use only)
    S->>G: Install the CLI if missing
    S->>G: Start serve-web on loopback (token over stdin)
    G-->>S: Port it chose
    S->>S: Start a forward if the backend needs one
    S->>G: Poll with the token until 200
    S->>B: Open http://<vm label>.localhost:<port>/?tkn=…
    U->>S: Quit, or stop the VM
    S->>G: Close stdin; the wrapper stops the process group
```

### Guest CLI installation

**Objective**: Have a working VS Code CLI in the guest without changing the base image.

sandbar keeps its own copy and does not look for another `code` on `PATH`, which may be a desktop launcher. The guest maps its own architecture to `cli-alpine-x64` or `cli-alpine-arm64` and reports any other architecture as unsupported. It downloads over HTTPS to a temporary location, checks that the binary runs, then moves it into place, so an interrupted download is not mistaken for an install.

The binary and its data directory live outside the home directory, owned by the guest user. Otherwise a reset that keeps the whole home would copy about 610 MB of re-downloadable files through the workstation. The user's extensions and settings remain in the home and follow the existing preserve rules.

### Session lifecycle

**Objective**: Start, reach and reliably stop one editor server per VM.

- **Start:** a literal guest script receives values as arguments, never as interpolated text. It reads the token from stdin and writes it to a file only the guest user can read. It then starts the server in its own process group on `127.0.0.1` with port 0.
- **Stop:** the script treats end of input on stdin as the signal to stop the whole process group and remove the token file. This covers a clean quit, a lost connection and a killed sandbar. The host also waits for teardown with a time limit, as the review does on quit.
- **Forward:** parse the port from the complete startup line, then follow the review's rules. Local Lima uses the guest port directly. Remote Lima and Proxmox get a free workstation port and the `ForwardArgv` command. If the forward dies, the session ends and reports it.
- **Readiness:** poll with the token until 200, treating 202 as still downloading. The time limit must allow a first download of several minutes on a slow connection. A 403 is a token failure, reported as such.

Reuse the review's port, forwarding and buffer helpers by sharing them where they fit unchanged. Do not reshape the review session to serve both.

### Browser address and token

**Objective**: Make token access work with several VMs open.

The URL host is a label under `.localhost`, unique to the VM and its connection scope. It is made from the VM name reduced to valid DNS characters plus a short suffix, because Lima names may contain characters DNS labels cannot and two profiles can hold the same name. sandbar's own readiness check connects to `127.0.0.1` directly and does not depend on the name resolving.

The token comes from a cryptographic random source and is never written to disk on the workstation. The full URL is shown in the TUI's session log and the CLI's output, for when a browser cannot be opened. Errors that include server output must redact it.

### TUI and CLI

**Objective**: Offer the same operation from both entry points.

- **TUI:** a `c` entry in `vmCommands`, enabled for a running VM that is not being built. The work runs in the background, with progress and failures in the session log. Sessions are tracked per connection scope and VM. While one is starting, another `c` reports that. Once it is ready, `c` reopens the browser. Stop, restart, reset, delete and template snapshot of that VM end its session first, and quitting ends all of them.
- **CLI:** `sandbar code NAME [--profile <name>]` resolves the VM as `sandbar shell` does, prints the URL and runs until Ctrl-C.

### License acceptance

**Objective**: Make sure the user, not sandbar, accepts Microsoft's terms.

On first use, both entry points show a yes/no prompt with links to the license terms and privacy statement. A yes is stored in sandbar's state directory beside the onboarding record. A no stops before anything is downloaded. Without a terminal and without a stored yes, the CLI refuses and explains how to accept.

## Risk Considerations and Mitigation Strategies

<details>
<summary>Technical Risks</summary>

- **Token access fails in real use, as it did before**: the measurements covered one VM's loopback and Chromium, not a real backend.
    - **Mitigation**: the pre-PR gate under Self Validation. If it fails, stop and bring the evidence to the user. Do not fall back to running without a token.
- **A browser does not resolve `*.localhost`**: Chromium was tested; Safari and Firefox were not.
    - **Mitigation**: include the user's own browser in the gate. If one fails, report it and agree on the fix with the user, because `127.0.0.1` brings the cookie clash back.
- **Local Lima cannot forward the port** because the workstation already uses it.
    - **Mitigation**: explain the conflict as the review does. A retry picks another port.
- **Microsoft changes the CLI's output or endpoint**.
    - **Mitigation**: keep parsing in one tested place, and include redacted server output in the error.

</details>

<details>
<summary>Security Risks</summary>

- **The guest serves the page**: it is untrusted content in the user's browser, as with the review and development sites.
    - **Mitigation**: document it. The per-VM hostname also keeps the token cookie away from other VMs' pages at `127.0.0.1`.
- **The token is briefly visible in the workstation's process list** while the browser opener runs.
    - **Mitigation**: accept and document it. The review's session key has the same exposure.
- **The download is protected by HTTPS only**, with no pinned checksum, because it follows the stable release.
    - **Mitigation**: document it. It runs only inside the guest.

</details>

<details>
<summary>Implementation Risks</summary>

- **Processes left behind in the guest or on the workstation**.
    - **Mitigation**: stop by process group, and check the guest's process list after each way of ending a session.
- **Browser settings may not carry over**, because the port changes each session and browsers store them per address.
    - **Mitigation**: document it. A fixed port is out of scope.

</details>

## Success Criteria

### Primary Success Criteria

1. Before any PR is opened, token access is shown to work in a real browser against a real VM, and requests without the token get 403.
2. `c` and `sandbar code NAME` each open a working VS Code, with file editing and a terminal, on a VM that has never had the CLI.
3. Two VMs can be open at once, and reloading either one works.
4. After quitting sandbar, killing it, or pressing Ctrl-C in the CLI, no editor process or token file remains in the guest and no forward remains on the workstation.
5. The server listens only on the guest's loopback.
6. The license prompt appears once per workstation, and declining downloads nothing.
7. `c` is not offered on a stopped or building VM.

## Self Validation

**Pre-PR gate.** Do not open the PR until steps 1 to 4 pass and their output has been shown to the user. If a step cannot run in the development environment, ask the user to run it and wait for the result. Never report it as passed.

1. On a real local Lima VM without the CLI, run `sandbar code NAME` and open the printed URL in a real browser with Playwright. Confirm the workbench loads and that no error dialog or error notification appears within 30 seconds, create and save a file, run a command in its terminal, and confirm from `sandbar shell` that the file exists. Take a screenshot.
2. With `curl`, confirm 403 without a token, with a wrong token and with a foreign `Host`.
3. Open a second VM in the same browser profile, then reload the first. Both must still work.
4. Repeat steps 1 and 2 on a backend that uses an SSH forward (remote Lima or Proxmox), and ask the user to confirm `c` works in their own browser on their workstation. Record which backends and browsers were tested, and which were not.

Then:

5. In the TUI, press `c` twice and confirm that only one server runs in the guest. Confirm the board responds during the first download.
6. End sessions by quitting, by Ctrl-C and by `kill -9` on sandbar. After each, list the guest's processes and listening ports, and the workstation's `ssh` processes.
7. Run `ss -ltn` in the guest during a session and confirm the port is bound to `127.0.0.1` only.
8. Remove the stored license answer, decline the prompt, and confirm nothing was installed in the guest.
9. Run `gofmt -l .`, `go vet ./...`, `go test ./... -race` with the coverage floor, and the strict docs build. Review any changed golden files.

## Documentation

Both the user documentation and `AGENTS.md` need updates. Read `docs/contributing/writing-guide.md` first.

- `docs/using-sandbar/web-servers.md`, or a new page beside it: how to open VS Code, what to expect on first use, and how a session ends.
- `docs/reference/board.md` and `docs/reference/cli.md`: the `c` key and `sandbar code`.
- `docs/reference/files-and-state.md`: the license answer on the workstation, and the CLI and data directory in the guest.
- `docs/background/security-model.md`: loopback, the token, the per-VM hostname and the accepted risks above.
- `docs/reference/troubleshooting.md`: a 403 page, a port conflict and a slow first download.
- `AGENTS.md`: the new package, and why the token, the `*.localhost` name, the process group stop and the location outside the home must stay. Add `sandbar code` to the CLI/TUI parity list.

## Resource Requirements

### Development Skills

Go, Bubble Tea v2, POSIX shell, process and SSH handling, and browser automation for validation.

### Technical Infrastructure

- A host that can boot Lima VMs, plus a remote Lima or Proxmox target.
- Playwright with Chromium for validation only.
- No new Go module dependency. The guest downloads the VS Code CLI and server from Microsoft at run time.

## Integration Strategy

The feature uses the existing `Provider` interface, command registry, confirmation overlay and browser opener. The base image, provisioning roles and base version stamp do not change.

## Notes

Out of scope: VS Code in the base image, choosing a folder or port, preinstalled extensions, and sessions that outlive sandbar.

## Dependency Diagram

```mermaid
graph TD
    001[Task 001: Editor session package] --> 002[Task 002: TUI verb]
    001 --> 003[Task 003: CLI command]
    001 --> 004[Task 004: Documentation]
```

## Execution Blueprint

**Validation Gates:**
- Reference: `/config/hooks/POST_PHASE.md`

### ✅ Phase 1: Editor session
**Status:** completed
**Parallel Tasks:**
- ✔️ Task 001: Build the shared editor session package

### ✅ Phase 2: Entry points and documentation
**Status:** completed
**Parallel Tasks:**
- ✔️ Task 002: Add the `c` verb to the TUI (depends on: 001)
- ✔️ Task 003: Add `sandbar code NAME` (depends on: 001)
- ✔️ Task 004: Document the feature (depends on: 001)

### Post-phase Actions

Run the plan's Self Validation, including the pre-PR gate, after Phase 2.

### Execution Summary
- Total Phases: 2
- Total Tasks: 4

## Validation Status

**Pre-PR gate passed (2026-12-22):** the user confirmed that `c` works from an Apple silicon workstation to a Proxmox VM, using the build of commit `626a074`.

| Check | Result |
| --- | --- |
| Token in a real browser, local Lima | Passed: workbench loaded, no error dialog in 30 seconds, terminal wrote a file, reload worked |
| Token in a real browser, remote Lima over SSH (loopback account) | Passed, the same steps |
| No token, wrong token, foreign `Host` | 403 on both backends; 200 with the token |
| Two VMs in one browser profile | Passed: 10 of 10 reloads with 2.3 GB VMs. With 1.5 GB VMs, pages stalled because the guests ran out of memory; documented in troubleshooting |
| `c` from macOS on Apple silicon to a Proxmox VM | Passed, reported by the user. The browser, a reload and a second VM were not reported |
| `c`, second `c`, license prompt, stop, quit | Passed in the real TUI |
| Cleanup after quit, SIGINT and `kill -9` | No server process, token file or forward left |
| `go test ./... -race`, coverage, vet, gofmt, strict docs build | Passed; coverage 90.5%, floor 90.2% |

Not tested: arm64 guests and local Lima on macOS. Safari and Firefox are not confirmed. The automated browser tests used headless Chromium on Linux.

## Execution Summary

**Status**: ✅ Completed Successfully
**Completed Date**: 2026-12-22

### Results
Pressing `c` on a running VM, or running `sandbar code NAME`, opens VS Code in the workstation's browser. The server listens on the guest's loopback and requires a random token for each session. `internal/webeditor` holds the shared session and `internal/portforward` the forwarding it shares with the browser review. User docs, the security model and `AGENTS.md` are updated.

### Noteworthy Events
- **Code Review:** Failed. No result was produced, because the `st-code-review` skill is not installed in this repository. There is no JSON line to record, and no findings were acted on or ignored.
- **Token failure reproduced:** VS Code's token cookie ignores the port, so two VMs on `127.0.0.1` signed each other out. Each VM now has its own `*.localhost` name. Whether this caused the user's earlier failure is not known.
- **Page stalls traced to guest memory:** pages hung in 1.5 GB test VMs, and plain `ssh -L` did the same. With 2.3 GB, 10 of 10 reloads worked. Documented in troubleshooting.
- **Test host ran out of memory once**, which killed a test VM during the first attempt. The run was repeated from a clean install.
- **Typed Ctrl-C:** in tests with a stand-in server, `sandbar code` returned about a second before the guest finished stopping. The guest still cleaned up.

### Necessary follow-ups
- Confirm Safari and Firefox, then update the browser advice in `docs/using-sandbar/vscode.md`.
- Proposed, not agreed: once `feat/ddev-socks-proxy` merges, move the editor onto its `StreamArgv` connection, with a fixed local port for each VM. Measure page load speed first.
- `TestResetDiskFloorAndDispatch` appears to download a real base image and can leave it in the temporary directory. It predates this work.
