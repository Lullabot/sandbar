package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
	"github.com/lullabot/sandbar/internal/webeditor"
)

// errGuest ends a session at its first guest command, so an in-process test
// can tell "went on to the guest" from "refused before it".
var errGuest = errors.New("reached the guest")

// tryCode runs doCode against a VM with the given status and reports how many
// guest commands it made.
func tryCode(t *testing.T, status, answer string, tty bool) (guestCalls int, out string, err error) {
	t.Helper()
	p := &providerfake.Provider{
		GetFunc: func(name string) (vm.VM, error) { return vm.VM{Name: name, Status: status}, nil },
		ShellFunc: func(context.Context, string, io.Reader, io.Writer, ...string) error {
			guestCalls++
			return errGuest
		},
	}
	open := func(context.Context, string) error { t.Error("a browser was opened"); return nil }
	var buf bytes.Buffer
	err = doCode(p, registry.LocalScope, "dev", strings.NewReader(answer), tty, &buf, open)
	return guestCalls, buf.String(), err
}

// TestCodeLicense: nothing may reach the guest without a yes from a person,
// and one yes is enough for good.
func TestCodeLicense(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	for _, answer := range []string{"\n", "n\n", "maybe\n"} {
		calls, out, err := tryCode(t, limaRunning, answer, true)
		if err != nil || calls != 0 {
			t.Errorf("answer %q: %d guest commands, err %v; want a quiet stop before the guest", answer, calls, err)
		}
		for _, want := range []string{webeditor.LicenseURL, webeditor.PrivacyURL, "[y/N]", "nothing was installed"} {
			if !strings.Contains(out, want) {
				t.Errorf("answer %q: output lacks %q:\n%s", answer, want, out)
			}
		}
	}

	// /dev/null is a character device, so it passes isTerminal; only the
	// missing answer gives it away. The piped "y" must not count either.
	for name, tc := range map[string]struct {
		answer string
		tty    bool
	}{"a pipe": {"y\n", false}, "/dev/null": {"", true}} {
		calls, _, err := tryCode(t, limaRunning, tc.answer, tc.tty)
		if err == nil || !strings.Contains(err.Error(), "once in a terminal") || calls != 0 {
			t.Errorf("%s: %d guest commands, err %v; want a refusal that says how to accept", name, calls, err)
		}
	}
	if ok, err := webeditor.LicenseAccepted(); ok || err != nil {
		t.Fatalf("after only refusals LicenseAccepted = %v, %v", ok, err)
	}

	if _, _, err := tryCode(t, limaRunning, "y\n", true); !errors.Is(err, errGuest) {
		t.Errorf("after a yes: %v, want the session to start", err)
	}
	if _, out, err := tryCode(t, limaRunning, "", false); !errors.Is(err, errGuest) || strings.Contains(out, "[y/N]") {
		t.Errorf("with a stored yes and no terminal: %v, want the session to start unasked:\n%s", err, out)
	}
}

// TestCodeNeedsARunningVM: the refusal comes before the license question,
// which would be pointless to answer.
func TestCodeNeedsARunningVM(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	calls, out, err := tryCode(t, "Stopped", "y\n", true)
	if err == nil || !strings.Contains(err.Error(), "not running (status: Stopped)") || calls != 0 || out != "" {
		t.Errorf("%d guest commands, err %v, output %q; want only a refusal", calls, err, out)
	}
}

// fakeLimactl answers for one running VM and runs guest commands here. It
// swaps the install directory, the last argument, for one the test owns.
const fakeLimactl = `#!/bin/sh
case $1 in
  --version) echo "limactl version 2.1.3" ;;
  list) echo '{"name":"dev","status":"Running","dir":"/nonexistent"}' ;;
  shell) exec sh -c "$5" sh "$FAKE/root" ;;
esac
`

// fakeCodeCLI is a server that takes a moment to stop, and records both ends
// of that moment.
const fakeCodeCLI = `#!/bin/sh
[ "$1" = --version ] && exit 0
trap 'touch "$FAKE/stopping"; sleep 1; touch "$FAKE/stopped"; exit 0' TERM
echo "Web UI available at http://127.0.0.1:$FAKE_PORT?tkn=x"
while :; do sleep 0.05; done
`

// startCode runs the real binary on fakes placed on its PATH, and returns once
// it has asked for a browser.
func startCode(t *testing.T) (cmd *exec.Cmd, out *bytes.Buffer, reached func(string) bool) {
	t.Helper()
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("no setsid; the guest scripts need a Linux userland")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<meta id="vscode-workbench-web-configuration">`)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	for path, content := range map[string]string{
		"bin/limactl":  fakeLimactl,
		"bin/xdg-open": "#!/bin/sh\necho \"$1\" > \"$FAKE/url.tmp\" && mv \"$FAKE/url.tmp\" \"$FAKE/url\"\n",
		"root/code":    fakeCodeCLI,
	} {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	if err := webeditor.SaveLicenseAccepted(); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "sandbar")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	out = &bytes.Buffer{}
	cmd = exec.Command(binary, "code", "dev")
	cmd.Env = append(os.Environ(), "FAKE="+dir, "FAKE_PORT="+srv.URL[strings.LastIndex(srv.URL, ":")+1:],
		"PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "HOME="+dir, "TMPDIR="+t.TempDir(),
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"), "XDG_DATA_HOME="+filepath.Join(dir, "data"))
	cmd.Stdout, cmd.Stderr = out, out
	// A force-exited sandbar leaves guest processes holding its output.
	cmd.WaitDelay = 100 * time.Millisecond
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	reached = func(mark string) bool {
		_, err := os.Stat(filepath.Join(dir, mark))
		return err == nil
	}
	waitUntil(t, "the browser to open", func() bool { return reached("url") })
	url, _ := os.ReadFile(filepath.Join(dir, "url"))
	if !regexp.MustCompile(`^http://dev-[0-9a-f]+\.localhost:\d+/\?tkn=[0-9a-f]+\n$`).Match(url) {
		t.Errorf("opened %q, want the VM's own address with a token", url)
	}
	return cmd, out, reached
}

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
	}
}

// TestCodeSignalsStopCleanly crosses the process boundary, because an exit
// status and what the guest was left with are both outside the program.
func TestCodeSignalsStopCleanly(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			cmd, out, reached := startCode(t)
			_ = cmd.Process.Signal(sig)
			if err := cmd.Wait(); err != nil {
				t.Errorf("exit after %v = %v, want 0:\n%s", sig, err, out)
			}
			if !reached("stopped") {
				t.Error("sandbar exited before the server in the guest had stopped")
			}
		})
	}
}

// TestCodeSecondSignalForcesExit: a teardown that hangs must not trap the
// user, and the guest still stops without sandbar.
func TestCodeSecondSignalForcesExit(t *testing.T) {
	cmd, _, reached := startCode(t)
	_ = cmd.Process.Signal(os.Interrupt)
	waitUntil(t, "teardown to begin", func() bool { return reached("stopping") })
	_ = cmd.Process.Signal(os.Interrupt)
	_ = cmd.Wait()
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGINT {
		t.Errorf("state after a second interrupt = %v, want killed by it", cmd.ProcessState)
	}
	waitUntil(t, "the guest to finish stopping", func() bool { return reached("stopped") })
}
