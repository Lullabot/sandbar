---
id: 1
group: "lifecycle-runner"
dependencies: []
status: "completed"
created: 2026-12-11
skills:
  - go
  - bash
complexity_score: 5
---
# Shared lifecycle-script runner

## Objective
Add one shared Go operation, used by both the CLI and the TUI, that finds the user's lifecycle scripts on the workstation and runs each one inside a guest as the VM user. Each run gets the `SANDBAR_*` environment variables, a timeout and cleanup, and the operation returns warnings rather than errors.

## Skills Required
Go (the `internal/provision` package, testable seams) and Bash (the literal guest-side runner script).

## Acceptance Criteria
- [x] New file `internal/provision/lifecycle.go` exports:
  - lifecycle constants `LifecycleAfterCreate = "after-create"`, `LifecycleAfterReset = "after-reset"` and `LifecycleAfterStart = "after-start"`;
  - `LifecycleScriptsDir()`, returning `${XDG_CONFIG_HOME:-~/.config}/sandbar/scripts`;
  - `RunLifecycleScripts(ctx, cli guestRunner, name, user, profile, lifecycle string, out io.Writer) []string`, which returns warnings.
- [x] Discovery takes only regular, executable (any x bit), non-hidden files directly inside `<dir>/<lifecycle>/`, sorted bytewise. A missing directory yields no scripts and causes no guest contact.
- [x] Each script runs in the guest as `sudo -H -u <user> bash -c <literal runner script> sandbar-lifecycle <script-name> <vm> <profile> <lifecycle> <timeout-seconds>`. The script's bytes arrive on stdin. Script names, VM name and profile reach the guest only as argv, never spliced into the script text.
- [x] The guest runner script:
  1. writes stdin to a private temp dir (`mktemp -d`) and makes it executable;
  2. runs it under `timeout --kill-after=10 <secs>` with `SANDBAR_VM_NAME`, `SANDBAR_PROFILE` and `SANDBAR_LIFECYCLE` exported, stdin from `/dev/null`, and stdout/stderr redirected to a log file in the temp dir, so detached background children can't hold the ssh pipe open;
  3. cats the log to stdout;
  4. removes the temp dir (via `trap … EXIT`);
  5. exits with the script's status, so 124 means timed out.
- [x] A non-zero exit yields a warning naming the script and its exit status. A timeout (status 124 or 137) yields a "timed out after N s" warning. Later scripts still run. Discovery errors (for example an unreadable directory) are one warning.
- [x] The default timeout is a package constant (300 s) with a package-level var seam so tests can lower it.
- [x] Tests pass:
  - `go test ./internal/provision -run Lifecycle` passes;
  - `gofmt -l internal/provision` prints nothing;
  - `go vet ./internal/provision` is clean.

## Technical Requirements
- Reuse the existing `guestRunner` interface in `internal/provision/secrets.go` (`Shell`, `ShellStreamOut`, `ShellOut`). Do NOT add a provider interface method and do NOT use `Provider.Copy`: streaming the script over stdin via `Shell` is the proven `ApplySecrets` pattern and works on all backends. The plan mentioned `Provider.Copy`; stdin streaming replaces it for the same purpose with less surface.
- Use `sudo -H -u` (never `sudo -i`) for the reason documented above `ApplySecrets`.
- Tests isolate `XDG_CONFIG_HOME` with `t.Setenv`. Do not use `t.Parallel()`.

## Input Dependencies
None.

## Output Artifacts
`provision.RunLifecycleScripts`, `provision.LifecycleScriptsDir` and the three lifecycle constants, consumed by tasks 2, 3 and 4.

## Implementation Notes
<details>
<summary>Detailed guidance</summary>

- **Discovery:** `os.ReadDir(filepath.Join(LifecycleScriptsDir(), lifecycle))`. Treat `os.IsNotExist` as empty. For each entry, skip names starting with `.`, use `os.Stat` (follow symlinks to a regular file), and require `Mode().IsRegular() && Mode()&0o111 != 0`. Sort names.
- **XDG:** use `os.Getenv("XDG_CONFIG_HOME")`, and fall back to `os.UserHomeDir()/.config`. Mirror how `internal/drupalorg/token.go`'s `TokenPath` does it.
- **Runner script:** a Go const, single-quoted where possible. Sketch:
  ```
  set -u
  name=$1 vm=$2 profile=$3 lifecycle=$4 secs=$5
  d=$(mktemp -d) || exit 1
  trap 'rm -rf -- "$d"' EXIT
  cat >"$d/script" && chmod 700 "$d/script" || exit 1
  SANDBAR_VM_NAME=$vm SANDBAR_PROFILE=$profile SANDBAR_LIFECYCLE=$lifecycle \
    timeout --kill-after=10 "$secs" "$d/script" </dev/null >"$d/log" 2>&1
  rc=$?
  cat "$d/log"
  exit $rc
  ```
  `$0` is `sandbar-lifecycle`. `name` is used only for clarity or logging; it may be unused in the script.
- **Script output** goes to `out`. Print a header line per script (for example `==> lifecycle after-create: 10-env`) so the TUI job log and the CLI show which script produced it.
- **Exit status:** the `Shell` error wraps `*exec.ExitError` on local exec. For remote transports the status may not be recoverable, so a generic warning (`"<name> failed: <err>"`) is acceptable. Use `errors.As` for `ExitCode()` when available.
- **Test 1, unit:** use a fake guestRunner that records argv and stdin. Assert:
  - order, filtering (hidden, non-exec, directory skipped);
  - that argv carries the name, VM, profile and lifecycle as separate elements after the script;
  - that no directory means zero calls;
  - that a failing call yields a warning and later scripts still run.
- **Test 2, integration of the guest script:** execute the const locally with `exec.Command("bash", "-c", runnerScript, "sandbar-lifecycle", "s", "vm1", "local", "after-create", "2")` and a stdin script. Check that:
  - env vars are visible;
  - the temp dir is gone afterwards (have the script print `$0`'s dir);
  - `sleep 30` gives exit 124 in about 2 s;
  - a backgrounded `sleep 30 &` does not keep the command running, which proves the pipe is released.
  Skip if `timeout` is not on PATH.
- Test philosophy: write a few tests, mostly integration. Test custom logic (discovery, ordering, warn-not-fail, the guest script). Do not test the standard library.
</details>
