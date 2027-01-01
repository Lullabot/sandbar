---
id: 1
group: "session"
dependencies: []
status: "completed"
created: 2026-12-22
skills:
  - go
  - posix-shell
complexity_score: 6
complexity_notes: "One session has one lifecycle; splitting install, start and stop would separate code that must be tested together."
---
# Build the shared editor session package

## Objective
Provide `internal/webeditor`: install the VS Code CLI in a guest if missing, run one token-protected `code serve-web` session, make it reachable, open the browser, and stop everything. Also store the workstation's license answer.

## Skills Required
`go`, `posix-shell`

## Acceptance Criteria
- [x] `go test ./internal/webeditor/... ./internal/landreview/... -race` passes
- [x] A test runs the real guest scripts with `sh` against a stub `code` that spawns children, and shows that closing stdin leaves no process and no token file
- [x] Tests cover the port parser with split writes, 202 then 200 readiness, 403, a dead forward, the forward and no-forward backends, hostname labels, and redaction
- [x] `gofmt -l .` is empty and `go vet ./...` passes

Use your internal Todo tool to track these and keep on track.

## Technical Requirements
Read the plan's Background and Architectural Approach first: they hold measured behaviour. Follow `internal/landreview/landreview.go` for injection seams, forwarding and teardown.

## Input Dependencies
None.

## Output Artifacts
The API below, used by tasks 2 and 3.

## Implementation Notes
<details>
<summary>Detailed guidance</summary>

API (names are a contract for the other tasks):

- `type Provider interface { Shell; ShellOut; ForwardArgv }`, the same signatures as `landreview.Provider`.
- `type Session struct { Provider Provider; VM vm.VM; Scope registry.Scope (or its string, if that avoids an import cycle); Open func(ctx, url) error; OnReady func(url string); ...test seams }`.
- `func (s *Session) Run(ctx context.Context, w io.Writer) error`: installs, starts, forwards, waits, calls `OnReady` with the full URL, then `Open`, and blocks until ctx is cancelled or the session dies. It returns only after teardown. Cancellation after ready is a normal end and returns nil. It writes short progress lines to `w`. An `Open` failure is reported to `w` and does not end the session.
- `LicenseAccepted() (bool, error)`, `SaveLicenseAccepted() error`, `LicenseURL`, `PrivacyURL`. Store `vscode-license.json` in the sandbar state directory, written atomically like `internal/ui/onboarding.go`, mode 0600 in a 0700 directory.

Guest side:

- Everything is a literal script run as `sh -c SCRIPT sh ARGS...`. Values are arguments or stdin, never interpolated.
- Install under `/var/lib/sandbar/vscode` (outside the home), created with the guest's passwordless `sudo` and owned by the guest user. Do not store the token there. Map `uname -m`: x86_64 to `cli-alpine-x64`, aarch64/arm64 to `cli-alpine-arm64`, else fail clearly. Download over HTTPS with curl (`--proto '=https' --proto-redir '=https'`, fail on HTTP errors) to a temporary directory on the same filesystem, run `code --version`, then rename into place. Remove the temporary directory on every exit.
- Run: first stdin line is the token. With umask 077 write it to a file in a fresh `mktemp -d` directory. Start `code serve-web --cli-data-dir DIR --accept-server-license-terms --connection-token-file FILE --host 127.0.0.1 --port 0` with `setsid`, so its PID is the process group ID. When stdin reaches EOF, or the server exits, or the shell gets HUP/INT/TERM, kill the group (TERM, short wait, then KILL) and remove the directory. The script must also exit promptly when the server dies on its own, even though stdin is still open.
- dash rejects `kill -TERM -- -PID`; use `kill -TERM -PID`. `setsid` forks when it is already a group leader, so make sure the PID you record really is the group.
- SIGTERM to the CLI alone leaves `code-server` and `node` running. That is why the group matters.

Host side:

- Keep stdin open with an `io.Pipe`; closing it is the graceful stop. Wait with a limit for the guest to finish, then cancel the command context.
- Token: 32 bytes from `crypto/rand`, hex. Never in an argument to a guest command, never in an error or in `w` except the final URL. Redact it from server output, including `?tkn=`.
- Port: regexp on the complete line `Web UI available at http://127.0.0.1:<port>...\n`.
- Forward: as landreview. nil argv means the guest port on workstation loopback; otherwise pick a free port. If the forward process exits, end the session with its output in the error.
- Readiness: request `http://127.0.0.1:<hostport>/` with the `vscode-tkn` cookie set and do not follow redirects. 200 is ready, 202 is downloading, 403 is reported as a token rejection. Allow 10 minutes; report progress once while downloading. Check that the 200 body is VS Code's workbench page, since another program may hold the port.
- URL: `http://<label>.localhost:<hostport>/?tkn=<token>`. Label: VM name lowercased, characters outside [a-z0-9-] replaced, trimmed, limited to 63 characters including a `-` and 6 hex characters of a SHA-256 over scope and name.
- Share landreview's `freePort`, `startForwardChild` and `lockedBuffer` by moving them to a small internal package if they fit unchanged. Do not change landreview's behaviour.
- Escape guest text in errors with `internal/guesttext` where it will be shown.

Comments explain why, and must not mention the plan or task. No new module dependencies. No `t.Parallel()`. Keep each test fast; no fixed long sleeps.

Tests: write a few, mostly integration. Test custom logic, critical paths and error handling. Do not test library behaviour or trivial getters.
</details>
