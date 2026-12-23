package webeditor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// stubCLI stands in for the VS Code CLI. Like the real one it announces a port
// and runs a tree of children that a signal to it alone would leave behind. It
// records what the tests need: every PID, its arguments and the token file.
const stubCLI = `#!/bin/sh
if [ "$1" = --version ]; then echo "code 1.0.0"; exit 0; fi
printf '%s\n' "$*" > "$STUB_DIR/args"
while [ $# -gt 0 ]; do
  [ "$1" = --connection-token-file ] && tokenfile=$2
  shift
done
printf %s "$tokenfile" > "$STUB_DIR/tokenpath"
cat "$tokenfile" > "$STUB_DIR/token"
ls -l "$tokenfile" > "$STUB_DIR/mode"
umask > "$STUB_DIR/umask"
sh -c 'echo $$ >> "$STUB_DIR/pids"; sleep 300 & echo $! >> "$STUB_DIR/pids"; wait' &
echo $$ >> "$STUB_DIR/pids"
until [ "$(wc -l < "$STUB_DIR/pids")" -ge 3 ]; do sleep 0.02; done
if [ -n "$STUB_DIE" ]; then echo "it broke, tkn=$(cat "$tokenfile")"; exit 3; fi
echo "Web UI available at http://127.0.0.1:$STUB_PORT?tkn=$(cat "$tokenfile")"
wait
`

// guest is a stand-in VM: a directory holding an installed stub CLI, and a
// Shell that runs the real guest scripts on this machine.
type guest struct {
	t    *testing.T
	dir  string // the stub's records
	root string // the install root
	tmp  string // the guest's TMPDIR
	env  []string
}

func newGuest(t *testing.T, env ...string) *guest {
	t.Helper()
	for _, tool := range []string{"sh", "setsid"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s; the guest scripts need a Linux userland", tool)
		}
	}
	g := &guest{t: t, dir: t.TempDir(), root: t.TempDir(), tmp: t.TempDir()}
	writeExec(t, filepath.Join(g.root, "code"), stubCLI)
	g.env = append(os.Environ(), append([]string{"STUB_DIR=" + g.dir, "TMPDIR=" + g.tmp}, env...)...)
	return g
}

func (g *guest) shell(ctx context.Context, _ string, stdin io.Reader, out io.Writer, argv ...string) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = g.env, stdin, out, out
	cmd.WaitDelay = 100 * time.Millisecond
	return cmd.Run()
}

func (g *guest) record(name string) string {
	g.t.Helper()
	data, err := os.ReadFile(filepath.Join(g.dir, name))
	if err != nil {
		g.t.Fatalf("the stub CLI left no record: %v", err)
	}
	return strings.TrimSpace(string(data))
}

// assertStopped checks the far side: no process of the stub's tree and no
// token file may remain.
func (g *guest) assertStopped() {
	g.t.Helper()
	pids := strings.Fields(g.record("pids"))
	if len(pids) != 3 {
		g.t.Fatalf("the stub recorded %d processes, want 3", len(pids))
	}
	for _, field := range pids {
		pid, err := strconv.Atoi(field)
		if err != nil {
			g.t.Fatal(err)
		}
		waitFor(g.t, "process "+field+" to stop", func() bool { return !running(pid) })
	}
	if left, _ := os.ReadDir(g.tmp); len(left) != 0 {
		g.t.Errorf("the guest's temporary directory still holds %v", left)
	}
}

// running ignores a zombie: an orphan's exit status waits on init, which a
// minimal container may not have.
func running(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && !strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func writeExec(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// editorServer answers `/` as `code serve-web` does: 202 while it downloads,
// then the workbench. want supplies the token it accepts; "" rejects all.
func editorServer(t *testing.T, downloads int32, want func() string) (port string) {
	t.Helper()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("vscode-tkn")
		if err != nil || c.Value != want() {
			http.Error(w, "Forbidden: missing or invalid connection token", http.StatusForbidden)
			return
		}
		if requests.Add(1) <= downloads {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		fmt.Fprint(w, `<html><meta `+workbenchMark+` data-settings="{}"></html>`)
	}))
	t.Cleanup(srv.Close)
	return portOf(t, srv)
}

func portOf(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

// output is a writer the test can read while Run writes to it.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

func (g *guest) session(p *providerfake.Provider) *Session {
	p.ShellFunc = g.shell
	return &Session{
		Provider: p, VM: vm.VM{Name: "dev_box"}, Scope: registry.LocalScope,
		PollInterval: 5 * time.Millisecond, ReachTimeout: 200 * time.Millisecond, root: g.root,
	}
}

var launchURL = regexp.MustCompile(`^http://dev-box-[0-9a-f]{6}\.localhost:([0-9]+)/\?tkn=([0-9a-f]{64})$`)

// TestRunWithoutForward is a whole session on a backend that forwards ports
// itself, through the real guest scripts: the browser gets the guest's own
// port, and cancelling leaves nothing behind in the guest.
func TestRunWithoutForward(t *testing.T) {
	var g *guest
	port := editorServer(t, 2, func() string { return g.record("token") })
	g = newGuest(t, "STUB_PORT="+port)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := g.session(&providerfake.Provider{})
	var events []string
	s.OnReady = func(u string) { events = append(events, "ready "+u) }
	s.Open = func(_ context.Context, u string) error {
		events = append(events, "open "+u)
		cancel()
		return nil
	}
	var out output
	if err := s.Run(ctx, &out); err != nil {
		t.Fatalf("Run after a cancellation = %v, want nil", err)
	}
	g.assertStopped()

	if len(events) != 2 || !strings.HasPrefix(events[0], "ready ") || !strings.HasPrefix(events[1], "open ") {
		t.Fatalf("callbacks = %q, want OnReady and then Open", events)
	}
	u := strings.TrimPrefix(events[1], "open ")
	m := launchURL.FindStringSubmatch(u)
	if m == nil || m[1] != port || m[2] != g.record("token") {
		t.Errorf("opened %q, want the guest's port %s and token", u, port)
	}
	if n := strings.Count(out.String(), "downloading the VS Code server"); n != 1 {
		t.Errorf("the download was reported %d times, want once:\n%s", n, out.String())
	}
	if n := strings.Count(out.String(), g.record("token")); n != 1 {
		t.Errorf("the token appears %d times in the output, want only in the URL:\n%s", n, out.String())
	}

	if args := g.record("args"); strings.Contains(args, g.record("token")) || !strings.Contains(args, "--host 127.0.0.1 --port 0") {
		t.Errorf("server arguments = %q, want loopback, port 0 and no token", args)
	}
	if mode := g.record("mode"); !strings.HasPrefix(mode, "-rw-------") {
		t.Errorf("token file = %q, want it readable by its owner only", mode)
	}
	// The user's own files must not become private because the token file is.
	want, err := exec.Command("sh", "-c", "umask").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := g.record("umask"); got != strings.TrimSpace(string(want)) {
		t.Errorf("the server runs with umask %s, want the login's own %s", got, want)
	}
}

// TestRunWithForward covers a backend that needs one: the browser gets the
// workstation's port, and a forward that dies ends the session with its own
// explanation. STUB_PORT=1 is a guest port that nothing here can answer on.
func TestRunWithForward(t *testing.T) {
	var g *guest
	port := editorServer(t, 0, func() string { return g.record("token") })
	hostPort, _ := strconv.Atoi(port)
	g = newGuest(t, "STUB_PORT=1")

	die := filepath.Join(t.TempDir(), "die")
	var asked [][2]int
	s := g.session(&providerfake.Provider{ForwardArgvFunc: func(_ vm.VM, host, guest int) []string {
		asked = append(asked, [2]int{host, guest})
		return []string{"sh", "-c", `until [ -e "$1" ]; do sleep 0.02; done; echo "connection reset"; exit 255`, "sh", die}
	}})
	s.PickPort = func() (int, error) { return hostPort, nil }
	var opened string
	s.Open = func(_ context.Context, u string) error {
		opened = u
		writeExec(t, die, "")
		return errors.New("no browser for " + u)
	}
	var out output
	// Bounded, so an unnoticed death fails here and not at the suite's limit.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err := s.Run(ctx, &out)
	if !errors.Is(err, errForwardGone) || !strings.Contains(err.Error(), "connection reset") {
		t.Errorf("Run = %v, want the forward's death with its output", err)
	}
	g.assertStopped()

	if m := launchURL.FindStringSubmatch(opened); m == nil || m[1] != port {
		t.Errorf("opened %q, want workstation port %s", opened, port)
	}
	if last := asked[len(asked)-1]; last != [2]int{hostPort, 1} {
		t.Errorf("forward = %v, want workstation %d to guest 1", last, hostPort)
	}
	if !strings.Contains(out.String(), "could not open a browser (no browser for http://") {
		t.Errorf("a failed Open was not reported:\n%s", out.String())
	}
	if n := strings.Count(out.String(), g.record("token")); n != 1 {
		t.Errorf("the token appears %d times in the output, want only in the URL:\n%s", n, out.String())
	}
}

// TestRunFailures: each way a session can fail before it is ready names its
// cause, redacts the token and still leaves the guest clean.
func TestRunFailures(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "hello") }))
	defer other.Close()
	for _, tc := range []struct {
		name string
		env  string
		want string
	}{
		{"token rejected", "STUB_PORT=" + editorServer(t, 0, func() string { return "" }), "rejected this session's token (403"},
		{"another program on the port", "STUB_PORT=" + portOf(t, other), "another program probably holds this port"},
		{"nothing answers", "STUB_PORT=1", "never answered at 127.0.0.1:1"},
		{"server exits by itself", "STUB_DIE=1", "exit status 3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGuest(t, tc.env)
			var out output
			err := g.session(&providerfake.Provider{}).Run(context.Background(), &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run = %v, want an error containing %q", err, tc.want)
			}
			g.assertStopped()
			if all := err.Error() + out.String(); strings.Contains(all, g.record("token")) {
				t.Errorf("the token leaked:\n%s", all)
			} else if !strings.Contains(err.Error(), "tkn=[redacted]") {
				t.Errorf("the error lacks the server's output with the token redacted: %v", err)
			}
		})
	}
}

// TestCancelBeforeReadyIsAnError: a caller must be able to tell a session that
// worked and ended from one that never opened.
func TestCancelBeforeReadyIsAnError(t *testing.T) {
	var g *guest
	g = newGuest(t, "STUB_PORT="+editorServer(t, 1<<30, func() string { return g.record("token") }))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out output
	done := make(chan error, 1)
	go func() { done <- g.session(&providerfake.Provider{}).Run(ctx, &out) }()
	waitFor(t, "the download notice", func() bool { return strings.Contains(out.String(), "downloading") })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v, want context.Canceled", err)
	}
	g.assertStopped()
}

// TestRunScriptStops drives runScript by itself through the other ways a
// guest shell can learn the session is over, with stdin still open.
func TestRunScriptStops(t *testing.T) {
	for _, sig := range []os.Signal{syscall.SIGHUP, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			g := newGuest(t, "STUB_PORT=1")
			cmd := exec.Command("sh", "-c", runScript, "sh", g.root)
			var out output
			cmd.Env, cmd.Stdout, cmd.Stderr = g.env, &out, &out
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(stdin, "secret")
			waitFor(t, "the server", func() bool { return parsePort(out.String()) == 1 })
			_ = cmd.Process.Signal(sig)
			_ = cmd.Wait()
			g.assertStopped()
		})
	}
}

// TestInstallScript runs the real script against a fake download.
func TestInstallScript(t *testing.T) {
	install := func(t *testing.T, machine, curl string) (root, log string, err error) {
		t.Helper()
		bin, dir := t.TempDir(), t.TempDir()
		root = filepath.Join(t.TempDir(), "vscode")
		writeExec(t, filepath.Join(dir, "code"), stubCLI)
		if out, err := exec.Command("tar", "-czf", filepath.Join(dir, "cli.tgz"), "-C", dir, "code").CombinedOutput(); err != nil {
			t.Skipf("tar: %v: %s", err, out)
		}
		writeExec(t, filepath.Join(bin, "uname"), "#!/bin/sh\necho "+machine+"\n")
		writeExec(t, filepath.Join(bin, "sudo"), "#!/bin/sh\n[ \"$1\" = -n ] && shift\nexec \"$@\"\n")
		writeExec(t, filepath.Join(bin, "curl"), "#!/bin/sh\necho \"$*\" >> \"$FAKE/log\"\n"+
			"while [ $# -gt 1 ]; do [ \"$1\" = -o ] && out=$2; shift; done\n"+curl+"\n")
		run := func() error {
			cmd := exec.Command("sh", "-c", installScript, "sh", root)
			cmd.Env = append(os.Environ(), "FAKE="+dir, "PATH="+bin+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				return fmt.Errorf("%w: %s", err, out)
			}
			return nil
		}
		if err = run(); err == nil {
			err = run() // an installed CLI must not be downloaded again
		}
		data, _ := os.ReadFile(filepath.Join(dir, "log"))
		return root, string(data), err
	}
	entries := func(root string) (names []string) {
		list, _ := os.ReadDir(root)
		for _, e := range list {
			names = append(names, e.Name())
		}
		return names
	}
	const works = `cp "$FAKE/cli.tgz" "$out"`

	for machine, build := range map[string]string{"x86_64": "cli-alpine-x64", "aarch64": "cli-alpine-arm64"} {
		root, log, err := install(t, machine, works)
		if err != nil {
			t.Fatalf("%s: %v", machine, err)
		}
		if strings.Count(log, "\n") != 1 || !strings.Contains(log, "os="+build+"\n") {
			t.Errorf("%s: downloads = %q, want one of %s", machine, log, build)
		}
		if got := entries(root); len(got) != 1 || got[0] != "code" {
			t.Errorf("%s: installed %v, want only the CLI", machine, got)
		}
	}

	if _, log, err := install(t, "riscv64", works); err == nil || !strings.Contains(err.Error(), "riscv64") || log != "" {
		t.Errorf("an unsupported architecture gave %v after downloading %q", err, log)
	}
	for name, curl := range map[string]string{"failed": "exit 22", "truncated": `head -c 40 "$FAKE/cli.tgz" > "$out"`} {
		root, _, err := install(t, "x86_64", curl)
		if err == nil {
			t.Errorf("a %s download was accepted", name)
		}
		if got := entries(root); len(got) != 0 {
			t.Errorf("a %s download left %v behind", name, got)
		}
	}
}

// TestParsePortWaitsForTheWholeLine: every prefix of the announcement is
// something a transport may deliver first, and none may yield a short port.
func TestParsePortWaitsForTheWholeLine(t *testing.T) {
	const line = "*\r\nWeb UI available at http://127.0.0.1:45681?tkn=abc\n"
	var out tail
	for i := range len(line) {
		if port := parsePort(out.String()); port != 0 {
			t.Fatalf("parsePort(%q) = %d before the line was complete", line[:i], port)
		}
		_, _ = out.Write([]byte{line[i]})
	}
	if port := parsePort(out.String()); port != 45681 {
		t.Errorf("parsePort = %d, want 45681", port)
	}
	for _, bad := range []string{
		"Web UI available at http://0.0.0.0:80\n",
		"Web UI available at http://127.0.0.1:99999\n",
		"Web UI available at http://127.0.0.1:80.example.com\n",
	} {
		if port := parsePort(bad); port != 0 {
			t.Errorf("parsePort(%q) = %d, want 0", bad, port)
		}
	}
}

func TestHostLabel(t *testing.T) {
	remote := registry.Scope{Provider: "remote", RemoteTarget: "me@host:22"}
	valid := regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	seen := map[string]string{}
	for _, tc := range []struct {
		scope        registry.Scope
		name, prefix string
	}{
		{registry.LocalScope, "dev", "dev-"},
		{remote, "dev", "dev-"},
		{registry.LocalScope, "My_VM.1", "my-vm-1-"},
		{registry.LocalScope, "my-vm-1", "my-vm-1-"},
		{registry.LocalScope, "__", "vm-"},
		{registry.LocalScope, strings.Repeat("a", 55) + "." + strings.Repeat("b", 40), strings.Repeat("a", 55) + "-"},
	} {
		label := hostLabel(tc.scope, tc.name)
		if len(label) > 63 || !valid.MatchString(label) || !strings.HasPrefix(label, tc.prefix) {
			t.Errorf("hostLabel(%v, %q) = %q, want a DNS label starting %q", tc.scope, tc.name, label, tc.prefix)
		}
		if other, dup := seen[label]; dup {
			t.Errorf("%q and %q share the label %q", tc.name, other, label)
		}
		seen[label] = tc.name
	}
}

func TestCleanRedactsAndNeutralises(t *testing.T) {
	const token = "0123456789abcdef"
	// The escape inside the token vanishes when stripped, which joins it.
	got := clean("saw 01234567\x1b[31m89abcdef\n\x1b]8;;http://evil\x07link /?tkn=other&x=1", token)
	if want := "saw [redacted]\nlink /?tkn=[redacted]&x=1"; got != want {
		t.Errorf("clean = %q, want %q", got, want)
	}
}

// TestTailDropsWholeLines: output beyond the limit must not leave part of a
// token at the cut.
func TestTailDropsWholeLines(t *testing.T) {
	const token = "0123456789abcdef"
	var out tail
	for range 3 * maxTail / len(token) {
		fmt.Fprintf(&out, "%s\n", token)
	}
	got := out.String()
	if len(got) == 0 || len(got) > maxTail {
		t.Fatalf("kept %d bytes, want some and at most %d", len(got), maxTail)
	}
	if rest := strings.ReplaceAll(got, token+"\n", ""); rest != "" {
		t.Errorf("a partial line survived: %q", rest)
	}
}

func TestLicenseAnswerIsStoredPrivately(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if ok, err := LicenseAccepted(); ok || err != nil {
		t.Fatalf("LicenseAccepted before any answer = %v, %v", ok, err)
	}
	if err := SaveLicenseAccepted(); err != nil {
		t.Fatal(err)
	}
	if ok, err := LicenseAccepted(); !ok || err != nil {
		t.Errorf("LicenseAccepted after saving = %v, %v", ok, err)
	}
	path := filepath.Join(state, "sandbar", "vscode-license.json")
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v; want mode %o", p, info, err, want)
		}
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := LicenseAccepted(); ok || err == nil {
		t.Errorf("LicenseAccepted on a damaged file = %v, %v; want an error", ok, err)
	}
}
