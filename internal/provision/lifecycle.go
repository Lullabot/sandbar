package provision

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Lifecycle names. Each is also the name of the directory under
// LifecycleScriptsDir that holds that lifecycle's scripts, and the value of
// SANDBAR_LIFECYCLE inside the guest.
const (
	LifecycleAfterCreate = "after-create"
	LifecycleAfterReset  = "after-reset"
	LifecycleAfterStart  = "after-start"
)

// defaultLifecycleTimeout bounds one lifecycle script. It is generous because
// a script may install packages, but it must exist: the scripts run while a
// build is still reported as in progress, and a script that never exits
// would otherwise leave the VM "Building" forever. Long-running work belongs
// in something the script detaches, such as `tmux new-session -d`.
const defaultLifecycleTimeout = 300 * time.Second

// lifecycleTimeout is the timeout actually applied, a var so tests can lower
// it without waiting five minutes.
var lifecycleTimeout = defaultLifecycleTimeout

// lifecycleRunnerScript runs one lifecycle script inside the guest. It is a
// literal: the script's name, the VM name and the profile arrive as
// positional parameters ($1..$5, with $0 = sandbar-lifecycle), never spliced
// into this text, so nothing a user names a file can change what the guest
// shell parses. The script's bytes arrive on stdin, the ApplySecrets pattern,
// which every backend's Shell already carries.
//
// The script runs with stdin from /dev/null and its output sent to a log
// file, not to this shell's stdout. That is deliberate: a script that
// backgrounds a child (`sleep 30 &`, a dev server) would otherwise leave that
// child holding the ssh session's stdout open, and the host would wait on the
// session until the child exited. The log is copied to stdout once the
// script itself has finished. `timeout --kill-after=10` sends TERM at the
// deadline and KILL ten seconds later, so the status is 124 for a script that
// honoured TERM and 137 for one that had to be killed. The EXIT trap removes
// the private temp dir on every path, including a failed write.
const lifecycleRunnerScript = `set -u
vm=$2 profile=$3 lifecycle=$4 secs=$5
d=$(mktemp -d) || exit 1
trap 'rm -rf -- "$d"' EXIT
cat >"$d/script" && chmod 700 "$d/script" || exit 1
SANDBAR_VM_NAME=$vm SANDBAR_PROFILE=$profile SANDBAR_LIFECYCLE=$lifecycle \
  timeout --kill-after=10 "$secs" "$d/script" </dev/null >"$d/log" 2>&1
rc=$?
cat "$d/log"
exit $rc
`

// LifecycleScriptsDir is the workstation directory holding the user's
// lifecycle scripts, one subdirectory per lifecycle:
// ${XDG_CONFIG_HOME:-~/.config}/sandbar/scripts. It returns "" only when
// neither XDG_CONFIG_HOME nor a home directory can be resolved.
func LifecycleScriptsDir() string {
	dir, err := lifecycleScriptsDir()
	if err != nil {
		return ""
	}
	return dir
}

func lifecycleScriptsDir() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "sandbar", "scripts"), nil
}

// discoverLifecycleScripts lists the scripts to run for one lifecycle, as
// absolute workstation paths in bytewise name order, so a user can order
// them with numeric prefixes. Only regular files with any execute bit count,
// following symlinks so a script can live in a dotfiles repo. Hidden names
// are skipped so editor swap files and `.keep` placeholders never run, and a
// file without an execute bit is how a user parks a script without deleting
// it. A missing directory is the normal case and yields nothing.
func discoverLifecycleScripts(lifecycle string) ([]string, error) {
	root, err := lifecycleScriptsDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, lifecycle)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
			continue
		}
		paths = append(paths, p)
	}
	// os.ReadDir already sorts by name; sort again so the order is a stated
	// property of this function rather than an inherited detail.
	sort.Strings(paths)
	return paths, nil
}

// RunLifecycleScripts runs every script the user keeps for lifecycle inside
// the guest name, one at a time, as user, and returns one warning per
// problem. It never returns an error: by the time it runs the VM is built and
// usable, and a typo in a personal script must not turn a good build into a
// failed one. A failing script does not stop the ones after it.
//
// Each script runs as `sudo -H -u <user>` for the reason documented above
// ApplySecrets (never `sudo -i`, which re-parses a multi-line script through
// the login shell). Output, including a `==> lifecycle …` header per script,
// goes to out.
func RunLifecycleScripts(ctx context.Context, cli guestRunner, name, user, profile, lifecycle string, out io.Writer) []string {
	scripts, err := discoverLifecycleScripts(lifecycle)
	if err != nil {
		return []string{fmt.Sprintf("%s scripts: %v", lifecycle, err)}
	}
	if len(scripts) == 0 {
		return nil
	}

	secs := int(lifecycleTimeout / time.Second)
	if secs < 1 {
		secs = 1
	}
	var warns []string
	for _, p := range scripts {
		if ctx.Err() != nil {
			warns = append(warns, fmt.Sprintf("%s scripts: stopped before %s: %v", lifecycle, filepath.Base(p), ctx.Err()))
			break
		}
		if w := runLifecycleScript(ctx, cli, name, user, profile, lifecycle, p, secs, out); w != "" {
			warns = append(warns, w)
		}
	}
	return warns
}

// runLifecycleScript runs one script and returns a warning, or "" on success.
func runLifecycleScript(ctx context.Context, cli guestRunner, name, user, profile, lifecycle, path string, secs int, out io.Writer) string {
	script := filepath.Base(path)
	label := lifecycle + " script " + script
	f, err := os.Open(path)
	if err != nil {
		return fmt.Sprintf("%s: %v", label, err)
	}
	defer f.Close()

	fmt.Fprintf(out, "==> lifecycle %s: %s\n", lifecycle, script)
	err = cli.Shell(ctx, name, f, out,
		"sudo", "-H", "-u", user, "bash", "-c", lifecycleRunnerScript,
		"sandbar-lifecycle", script, name, profile, lifecycle, strconv.Itoa(secs))
	if err == nil {
		return ""
	}
	// A local exec wraps *exec.ExitError; match on the method rather than the
	// type so any transport that surfaces a status is understood. One that
	// does not (or a signal, reported as -1) falls back to the raw error.
	var coder interface{ ExitCode() int }
	if errors.As(err, &coder) {
		switch code := coder.ExitCode(); code {
		case 124, 137:
			return fmt.Sprintf("%s timed out after %d s", label, secs)
		case -1:
		default:
			return fmt.Sprintf("%s exited with status %d", label, code)
		}
	}
	return fmt.Sprintf("%s failed: %v", label, err)
}
