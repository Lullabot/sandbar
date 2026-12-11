package provision

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// lifecycleGuest is a guestRunner that records each Shell call's argv and
// stdin, and fails the calls whose stdin (the script body) contains
// failSubstr with failErr.
type lifecycleGuest struct {
	argvs      [][]string
	stdins     []string
	failSubstr string
	failErr    error
}

func (g *lifecycleGuest) Shell(_ context.Context, _ string, stdin io.Reader, out io.Writer, argv ...string) error {
	var body []byte
	if stdin != nil {
		body, _ = io.ReadAll(stdin)
	}
	g.argvs = append(g.argvs, argv)
	g.stdins = append(g.stdins, string(body))
	_, _ = io.WriteString(out, "guest output\n")
	if g.failSubstr != "" && strings.Contains(string(body), g.failSubstr) {
		return g.failErr
	}
	return nil
}

func (g *lifecycleGuest) ShellStreamOut(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error {
	return g.Shell(ctx, name, stdin, out, argv...)
}

func (g *lifecycleGuest) ShellOut(context.Context, string, ...string) ([]byte, error) {
	return nil, nil
}

// writeLifecycleScript creates a script under the isolated scripts dir.
func writeLifecycleScript(t *testing.T, lifecycle, name, body string, mode os.FileMode) {
	t.Helper()
	dir := filepath.Join(LifecycleScriptsDir(), lifecycle)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleScriptsDirHonoursXDGConfigHome(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if got, want := LifecycleScriptsDir(), filepath.Join(cfg, "sandbar", "scripts"); got != want {
		t.Fatalf("LifecycleScriptsDir() = %q, want %q", got, want)
	}

	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	if got, want := LifecycleScriptsDir(), filepath.Join(home, ".config", "sandbar", "scripts"); got != want {
		t.Fatalf("LifecycleScriptsDir() fallback = %q, want %q", got, want)
	}
}

func TestRunLifecycleScriptsDiscoveryOrderAndArgv(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeLifecycleScript(t, LifecycleAfterCreate, "20-second", "#!/bin/sh\necho two\n", 0o755)
	writeLifecycleScript(t, LifecycleAfterCreate, "10-first", "#!/bin/sh\necho one\n", 0o700)
	writeLifecycleScript(t, LifecycleAfterCreate, "B-upper", "#!/bin/sh\necho B\n", 0o755)
	writeLifecycleScript(t, LifecycleAfterCreate, ".hidden", "#!/bin/sh\n", 0o755)
	writeLifecycleScript(t, LifecycleAfterCreate, "notes.txt", "not executable\n", 0o644)
	if err := os.Mkdir(filepath.Join(LifecycleScriptsDir(), LifecycleAfterCreate, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A symlink to an executable regular file counts; one to a directory
	// does not.
	target := filepath.Join(t.TempDir(), "linked")
	if err := os.WriteFile(target, []byte("#!/bin/sh\necho linked\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(LifecycleScriptsDir(), LifecycleAfterCreate, "30-linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(LifecycleScriptsDir(), LifecycleAfterCreate, "40-dirlink")); err != nil {
		t.Fatal(err)
	}
	// Another lifecycle's scripts must not run.
	writeLifecycleScript(t, LifecycleAfterStart, "00-other", "#!/bin/sh\n", 0o755)

	g := &lifecycleGuest{}
	var out bytes.Buffer
	warns := RunLifecycleScripts(context.Background(), g, "vm1", "andy", "local", LifecycleAfterCreate, &out)
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings: %q", warns)
	}

	// Bytewise order: digits sort before upper case.
	wantNames := []string{"10-first", "20-second", "30-linked", "B-upper"}
	if len(g.argvs) != len(wantNames) {
		t.Fatalf("ran %d scripts, want %d: %q", len(g.argvs), len(wantNames), g.argvs)
	}
	secs := "300"
	for i, name := range wantNames {
		want := []string{"sudo", "-H", "-u", "andy", "bash", "-c", lifecycleRunnerScript,
			"sandbar-lifecycle", name, "vm1", "local", LifecycleAfterCreate, secs}
		if !reflect.DeepEqual(g.argvs[i], want) {
			t.Errorf("call %d argv = %q, want %q", i, g.argvs[i], want)
		}
	}
	if !strings.Contains(g.stdins[0], "echo one") || !strings.Contains(g.stdins[2], "echo linked") {
		t.Errorf("script bodies not streamed on stdin: %q", g.stdins)
	}
	if !strings.Contains(out.String(), "==> lifecycle after-create: 10-first") {
		t.Errorf("missing per-script header in output: %q", out.String())
	}
	if strings.Contains(lifecycleRunnerScript, "10-first") {
		t.Error("runner script must be literal, never carrying a script name")
	}
}

func TestRunLifecycleScriptsMissingDirMakesNoGuestContact(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	g := &lifecycleGuest{}
	warns := RunLifecycleScripts(context.Background(), g, "vm1", "andy", "local", LifecycleAfterReset, io.Discard)
	if len(warns) != 0 || len(g.argvs) != 0 {
		t.Fatalf("missing dir: warnings %q, calls %d; want none", warns, len(g.argvs))
	}
}

func TestRunLifecycleScriptsUnreadableDirIsOneWarning(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	// A file where the lifecycle directory should be makes ReadDir fail
	// with something other than "not exist".
	if err := os.MkdirAll(LifecycleScriptsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(LifecycleScriptsDir(), LifecycleAfterStart), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	g := &lifecycleGuest{}
	warns := RunLifecycleScripts(context.Background(), g, "vm1", "andy", "local", LifecycleAfterStart, io.Discard)
	if len(warns) != 1 || len(g.argvs) != 0 {
		t.Fatalf("got warnings %q and %d calls; want one warning, no calls", warns, len(g.argvs))
	}
}

// exitErr produces a real *exec.ExitError with the given status.
func exitErr(t *testing.T, code string) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit "+code).Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("expected ExitError, got %v", err)
	}
	return err
}

func TestRunLifecycleScriptsFailuresWarnAndContinue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		wantSub string
	}{
		{"exit status", exitErr(t, "3"), "10-fail exited with status 3"},
		{"timeout 124", exitErr(t, "124"), "10-fail timed out after 300 s"},
		{"killed 137", exitErr(t, "137"), "10-fail timed out after 300 s"},
		{"transport", errors.New("ssh: connection reset"), "10-fail failed: ssh: connection reset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			writeLifecycleScript(t, LifecycleAfterCreate, "10-fail", "#!/bin/sh\n# FAIL\n", 0o755)
			writeLifecycleScript(t, LifecycleAfterCreate, "20-ok", "#!/bin/sh\n", 0o755)
			g := &lifecycleGuest{failSubstr: "FAIL", failErr: tc.err}
			warns := RunLifecycleScripts(context.Background(), g, "vm1", "andy", "local", LifecycleAfterCreate, io.Discard)
			if len(g.argvs) != 2 {
				t.Fatalf("ran %d scripts, want 2 (a failure must not stop later scripts)", len(g.argvs))
			}
			if len(warns) != 1 || !strings.Contains(warns[0], tc.wantSub) {
				t.Fatalf("warnings %q, want one containing %q", warns, tc.wantSub)
			}
		})
	}
}

// runRunnerScript executes the literal guest runner locally, the way sudo's
// `bash -c` would in the guest, with body on stdin.
func runRunnerScript(t *testing.T, secs, body string) (string, int, time.Duration) {
	t.Helper()
	cmd := exec.Command("bash", "-c", lifecycleRunnerScript, "sandbar-lifecycle", "s", "vm1", "local", LifecycleAfterCreate, secs)
	cmd.Stdin = strings.NewReader(body)
	// Separate pipes (not *os.File) so a child holding them open would keep
	// Wait blocked, exactly as it would hold an ssh session open.
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run runner script: %v", err)
	}
	return out.String(), code, elapsed
}

func TestLifecycleRunnerScriptInGuestBehaviour(t *testing.T) {
	if _, err := exec.LookPath("timeout"); err != nil {
		t.Skip("timeout not on PATH")
	}
	t.Setenv("TMPDIR", t.TempDir())

	t.Run("env, output, status and cleanup", func(t *testing.T) {
		out, code, _ := runRunnerScript(t, "5", `#!/bin/sh
echo "vm=$SANDBAR_VM_NAME profile=$SANDBAR_PROFILE lifecycle=$SANDBAR_LIFECYCLE"
echo "dir=$(dirname "$0")"
echo oops >&2
exit 7
`)
		if code != 7 {
			t.Errorf("exit code %d, want 7", code)
		}
		if !strings.Contains(out, "vm=vm1 profile=local lifecycle=after-create") {
			t.Errorf("env not visible: %q", out)
		}
		if !strings.Contains(out, "oops") {
			t.Errorf("stderr not captured: %q", out)
		}
		var dir string
		for _, l := range strings.Split(out, "\n") {
			if d, ok := strings.CutPrefix(l, "dir="); ok {
				dir = d
			}
		}
		if dir == "" {
			t.Fatalf("script dir not printed: %q", out)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("temp dir %q still exists after run (err=%v)", dir, err)
		}
	})

	t.Run("stdin is not inherited", func(t *testing.T) {
		out, code, _ := runRunnerScript(t, "5", "#!/bin/sh\nif read -r x; then echo got-input; else echo no-input; fi\n")
		if code != 0 || !strings.Contains(out, "no-input") {
			t.Errorf("code %d out %q; want script stdin to be /dev/null", code, out)
		}
	})

	t.Run("timeout gives 124", func(t *testing.T) {
		_, code, elapsed := runRunnerScript(t, "1", "#!/bin/sh\nsleep 30\n")
		if code != 124 {
			t.Errorf("exit code %d, want 124", code)
		}
		if elapsed > 15*time.Second {
			t.Errorf("took %v; timeout not enforced", elapsed)
		}
	})

	t.Run("background child does not hold the pipe", func(t *testing.T) {
		out, code, elapsed := runRunnerScript(t, "10", "#!/bin/sh\nsleep 30 &\necho started\n")
		if code != 0 || !strings.Contains(out, "started") {
			t.Errorf("code %d out %q", code, out)
		}
		if elapsed > 8*time.Second {
			t.Errorf("took %v; a detached child kept the output pipe open", elapsed)
		}
	})
}
