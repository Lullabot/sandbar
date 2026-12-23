package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/vm"
)

// proxmox_transport_test.go covers the guest-path/identity helpers and the
// remaining transport surface that the lifecycle tests do not reach directly:
// the status-vocabulary mapping the UI branches on, the guest home/user derived
// from the cloud-init user, GuestPath's resolved-vs-deferred forms, and a
// streaming Copy over the recorded ssh transport.

func TestProxmoxLimaStatusMapping(t *testing.T) {
	cases := []struct{ in, want string }{
		{"running", "Running"},
		{"stopped", "Stopped"},
		{"", ""},
		{"paused", "Paused"}, // unfamiliar state: capitalised, not forced
		{"prelaunch", "Prelaunch"},
	}
	for _, c := range cases {
		if got := limaStatus(c.in); got != c.want {
			t.Errorf("limaStatus(%q) = %q; want %q", c.in, got, c.want)
		}
	}
}

func TestProxmoxByteString(t *testing.T) {
	if got := byteString(0); got != "" {
		t.Errorf("byteString(0) = %q; want empty (unknown, not a VM with no memory)", got)
	}
	if got := byteString(-5); got != "" {
		t.Errorf("byteString(negative) = %q; want empty", got)
	}
	if got := byteString(2048); got != "2048" {
		t.Errorf("byteString(2048) = %q; want the decimal string", got)
	}
}

func TestProxmoxGuestHomeAndUser(t *testing.T) {
	m := newPVEMock(t)
	p := newProxmoxForTest(t, m, func(c *TargetConfig) { c.User = "dev" })
	if got := p.GuestHome(vm.VM{}); got != "/home/dev" {
		t.Errorf("GuestHome = %q; want /home/dev", got)
	}
	if got := p.GuestUser(vm.VM{}); got != "dev" {
		t.Errorf("GuestUser = %q; want dev", got)
	}
	if got := p.HostUser(); got != "dev" {
		t.Errorf("HostUser = %q; want the guest login user dev", got)
	}
}

func TestProxmoxGuestPathIsAlwaysDeferred(t *testing.T) {
	_, p := withGuest(t) // caches web -> 192.168.1.50

	// Even a cached address yields the deferred form: Copy resolves it, by
	// name, so it can check the guest's pinned host key.
	if got := p.GuestPath("web", "/home/dev/x"); got != "web:/home/dev/x" {
		t.Errorf("GuestPath(cached) = %q; want the deferred web:/home/dev/x", got)
	}
	// An unknown VM yields the deferred name:path form for Copy to resolve.
	if got := p.GuestPath("api", "/home/dev/y"); got != "api:/home/dev/y" {
		t.Errorf("GuestPath(unknown) = %q; want the deferred api:/home/dev/y", got)
	}
}

func TestProxmoxCopyRunsSCPToTheGuest(t *testing.T) {
	_, p := withGuest(t)
	argvs := recordSSH(p)

	var out bytes.Buffer
	if err := p.Copy(context.Background(), &out, false, p.GuestPath("web", "/home/dev/f"), "/tmp/f"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if len(*argvs) == 0 {
		t.Fatal("Copy issued no scp command")
	}
	joined := strings.Join((*argvs)[0], " ")
	if !strings.Contains(joined, "dev@192.168.1.50:/home/dev/f") {
		t.Errorf("scp argv %q does not carry the resolved guest source", joined)
	}
}

// TestProxmoxShellStreamOutFoldsStderr covers the binary-safe stdout path: on
// failure, stderr is folded into the error rather than into the payload stream.
func TestProxmoxShellStreamOutFoldsStderr(t *testing.T) {
	_, p := withGuest(t)
	// A transport that writes a byte to stdout, a diagnostic to stderr, and fails.
	p.runSSH = func(_ context.Context, _ []string, _ io.Reader, stdout, stderr io.Writer) error {
		_, _ = stdout.Write([]byte{0x00})
		_, _ = io.WriteString(stderr, "disk warning")
		return errAfterOutput{}
	}
	var out bytes.Buffer
	err := p.ShellStreamOut(context.Background(), "web", nil, &out, "tar", "-czf", "-", ".")
	if err == nil {
		t.Fatal("ShellStreamOut returned nil on a failing command")
	}
	if !strings.Contains(err.Error(), "disk warning") {
		t.Errorf("error %q does not carry the folded stderr", err)
	}
	if out.String() != "\x00" {
		t.Errorf("stdout payload = %q; stderr must NOT be mixed into it", out.String())
	}
}

// TestProxmoxShellInteractive covers the empty-argv (interactive login shell)
// form of Shell, which merges stdout and stderr onto one writer for display.
func TestProxmoxShellInteractive(t *testing.T) {
	_, p := withGuest(t)
	argvs := recordSSH(p)
	if err := p.Shell(context.Background(), "web", nil, &bytes.Buffer{}); err != nil {
		t.Fatalf("Shell (interactive): %v", err)
	}
	if len(*argvs) != 1 {
		t.Fatalf("ran %d commands; want 1", len(*argvs))
	}
	if !strings.Contains(strings.Join((*argvs)[0], " "), "dev@192.168.1.50") {
		t.Errorf("interactive shell argv missing the guest target: %v", (*argvs)[0])
	}
}

// TestProxmoxGuestSSHAcceptsEphemeralHostKey is the regression guard for the
// hang-then-fail a fresh Proxmox guest caused: sand ssh's to a VM it just
// created, at a DHCP IP a prior (now-deleted) VM likely used, so the guest's
// host key is unknown and OpenSSH's default would open /dev/tty to prompt —
// which the TUI cannot answer, so provisioning hung and then died "Host key
// verification failed". Every guest ssh AND scp must therefore disable strict
// host-key checking and route known_hosts to /dev/null. This runs under plain
// `go test ./...` (the real-host proxmoxe2e suite never runs in CI), so it is
// the coverage that actually guards the fix.
func TestProxmoxGuestSSHAcceptsEphemeralHostKey(t *testing.T) {
	_, p := withGuest(t) // caches web -> 192.168.1.50
	argvs := recordSSH(p)

	// A guest command (ssh) and a guest copy (scp) must both carry the flags.
	if err := p.Shell(context.Background(), "web", nil, &bytes.Buffer{}, "true"); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if err := p.Copy(context.Background(), &bytes.Buffer{}, false, p.GuestPath("web", "/home/dev/f"), "/tmp/f"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if len(*argvs) != 2 {
		t.Fatalf("recorded %d transport commands; want 2 (ssh + scp)", len(*argvs))
	}
	for _, argv := range *argvs {
		joined := strings.Join(argv, " ")
		for _, want := range []string{
			"-o StrictHostKeyChecking=no",
			"-o UserKnownHostsFile=/dev/null",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("guest transport argv %q missing %q", joined, want)
			}
		}
	}
}

// TestProxmoxGuestSSHOffersOnlyTheCloudInitKey is the regression guard for a
// "Too many authentication failures" disconnect from a guest that was built
// correctly. The guest trusts EXACTLY ONE key — the identity_path public half
// cloud-init installed for the login user — so every key the ssh agent or
// ssh_config volunteers is refused and spends one of the guest sshd's
// MaxAuthTries (6 by default). A locked agent key therefore turns a clean
// "Permission denied" into a disconnect, and an agent holding six or more keys
// exhausts the budget before ssh ever offers the right one, failing a guest and
// a key that are both perfectly good. Every guest ssh AND scp must pin the offer
// to identity_path.
func TestProxmoxGuestSSHOffersOnlyTheCloudInitKey(t *testing.T) {
	_, p := withGuest(t) // caches web -> 192.168.1.50
	argvs := recordSSH(p)

	if err := p.Shell(context.Background(), "web", nil, &bytes.Buffer{}, "true"); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if err := p.Copy(context.Background(), &bytes.Buffer{}, false, p.GuestPath("web", "/home/dev/f"), "/tmp/f"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if len(*argvs) != 2 {
		t.Fatalf("recorded %d transport commands; want 2 (ssh + scp)", len(*argvs))
	}
	for _, argv := range *argvs {
		joined := strings.Join(argv, " ")
		if !strings.Contains(joined, "-o IdentitiesOnly=yes") {
			t.Errorf("guest transport argv %q missing -o IdentitiesOnly=yes", joined)
		}
		// The restriction is only meaningful with the key it restricts ssh to.
		if !strings.Contains(joined, "-i /keys/id_ed25519") {
			t.Errorf("guest transport argv %q missing the identity_path key", joined)
		}
	}
}

// errAfterOutput is a stand-in for an ssh exit error that arrives after the
// command has already written some output.
type errAfterOutput struct{}

func (errAfterOutput) Error() string { return "exit status 2" }

// TestProxmoxRunArgvPassesWorkdirAsData pins RunArgv's safety contract: the
// workdir (a low-trust, guest-swept path) is an ssh -t argv element and a bash
// POSITIONAL parameter, never spliced into the script text where a hostile path
// could execute. The expr, by contrast, is the caller's fixed literal script.
func TestProxmoxRunArgvPassesWorkdirAsData(t *testing.T) {
	_, p := withGuest(t) // caches web -> 192.168.1.50

	hostile := "/home/dev/$(touch pwned)"
	argv := p.RunArgv(vm.VM{Name: "web"}, hostile, "git status")
	if len(argv) == 0 {
		t.Fatal("RunArgv returned no argv")
	}
	if argv[0] != "ssh" {
		t.Fatalf("argv[0] = %q; want ssh", argv[0])
	}
	// It must be an interactive (-t) ssh to the resolved guest.
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "-t") || !strings.Contains(joined, "dev@192.168.1.50") {
		t.Errorf("RunArgv is not an interactive ssh to the guest: %v", argv)
	}
	// The hostile workdir must ride in its OWN argv element (sshCommand may
	// single-quote it for the remote shell — that quoting is itself part of the
	// protection), never concatenated into the element that carries the script.
	var inOwnElement bool
	for _, a := range argv {
		if strings.Contains(a, hostile) && !strings.Contains(a, "git status") {
			inOwnElement = true
		}
		if strings.Contains(a, "git status") && strings.Contains(a, hostile) {
			t.Errorf("workdir was spliced into the script element %q — it must stay separate data", a)
		}
	}
	if !inOwnElement {
		t.Errorf("workdir %q was not carried as its own data element; argv=%v", hostile, argv)
	}
	// The script element itself references the workdir only as the positional
	// $1 (data), never the literal path.
	for _, a := range argv {
		if strings.Contains(a, "git status") && !strings.Contains(a, `cd "$1"`) {
			t.Errorf("script element does not cd via the $1 data param: %q", a)
		}
	}
}

// TestProxmoxRunArgvUnresolvableFailsLoudly proves an unresolvable guest yields a
// real, runnable command that exits non-zero rather than a bad ssh target.
func TestProxmoxRunArgvUnresolvableFailsLoudly(t *testing.T) {
	m := newPVEMock(t)
	p := newProxmoxForTest(t, m)
	// No cached IP and an empty listing → guestIP cannot resolve.
	m.data("/cluster/resources", `[]`)
	argv := p.RunArgv(vm.VM{Name: "ghost"}, "/x", "git status")
	if len(argv) == 0 || argv[0] == "ssh" {
		t.Fatalf("RunArgv(unresolvable) = %v; want a non-ssh failure command", argv)
	}
}

// --- transport-level failure annotation -----------------------------------------

// exitStatus returns a real *exec.ExitError carrying code, by running a command
// that exits with it. Constructing one by hand is not possible (os.ProcessState
// has no exported constructor), and a hand-rolled stand-in would prove nothing
// about the errors.As match the production code actually performs.
func exitStatus(t *testing.T, code int) error {
	t.Helper()
	err := exec.Command("sh", "-c", fmt.Sprintf("exit %d", code)).Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("sh -c 'exit %d' did not yield an *exec.ExitError: %v", code, err)
	}
	return err
}

// TestProxmoxShellAnnotatesTransportFailure proves an ssh-level 255 is reported
// as a TRANSPORT failure rather than passed through bare.
//
// A bare "exit status 255" attached to whichever provisioning phase was running
// reads as if that phase failed, which sends the reader after the Ansible task
// that happened to be on screen — a task that in fact never reported anything.
// The annotation names the layer that failed and the two env vars that make the
// next occurrence self-diagnosing.
func TestProxmoxShellAnnotatesTransportFailure(t *testing.T) {
	_, p := withGuest(t)
	p.runSSH = func(context.Context, []string, io.Reader, io.Writer, io.Writer) error {
		return exitStatus(t, 255)
	}

	err := p.Shell(context.Background(), "web", nil, io.Discard, "true")
	if err == nil {
		t.Fatal("Shell: want the ssh failure to surface")
	}
	for _, want := range []string{"ssh transport failed", "exit status 255", "SAND_SSH_DEBUG", "SAND_KEEP_FAILED"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q; want it to mention %q", err, want)
		}
	}
}

// TestProxmoxShellLeavesGuestFailuresAlone is the other half, and the one that
// matters more: a status the GUEST produced must pass through untouched. The
// in-guest script is `set -e` bash around ansible-playbook, whose own failure
// statuses (2 failed, 4 unreachable, 250 unexpected) are real diagnoses —
// dressing one of those up as a transport problem would send the reader away
// from the actual error.
func TestProxmoxShellLeavesGuestFailuresAlone(t *testing.T) {
	_, p := withGuest(t)
	for _, code := range []int{1, 2, 4, 137} {
		p.runSSH = func(context.Context, []string, io.Reader, io.Writer, io.Writer) error {
			return exitStatus(t, code)
		}
		err := p.Shell(context.Background(), "web", nil, io.Discard, "true")
		if err == nil {
			t.Fatalf("Shell: want the exit-%d failure to surface", code)
		}
		if strings.Contains(err.Error(), "ssh transport failed") {
			t.Errorf("exit %d was annotated as a transport failure: %q", code, err)
		}
	}
}

// TestProxmoxTransportErrorNamesTheDebugLog proves that when a transport log IS
// being written, the error points at the file instead of telling the user how to
// turn it on — the whole reason SSHHost remembers the path it resolved.
func TestProxmoxTransportErrorNamesTheDebugLog(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SAND_SSH_DEBUG", dir)

	_, p := withGuest(t)
	p.runSSH = func(context.Context, []string, io.Reader, io.Writer, io.Writer) error {
		return exitStatus(t, 255)
	}

	err := p.Shell(context.Background(), "web", nil, io.Discard, "true")
	if err == nil {
		t.Fatal("Shell: want the ssh failure to surface")
	}
	if !strings.Contains(err.Error(), dir) {
		t.Errorf("error = %q; want it to name the ssh debug log under %q", err, dir)
	}
}

// TestProxmoxTransportErrorPassesNilThrough guards the trivial-but-fatal case:
// the annotation sits on the success path of every guest command, so it must
// return a nil error unchanged rather than manufacturing one.
func TestProxmoxTransportErrorPassesNilThrough(t *testing.T) {
	if err := transportError(nil, nil); err != nil {
		t.Fatalf("transportError(nil) = %v; want nil", err)
	}
	plain := errors.New("resolve guest ip: no such vm")
	if err := transportError(plain, nil); !errors.Is(err, plain) {
		t.Fatalf("transportError(non-exit error) = %v; want it passed through", err)
	}
}

// TestProxmoxGuestTransportDeniesForwarding pins that no ssh or scp the Proxmox
// provider builds for a guest lets the operator's ssh_config forward their
// agent (or any port) into it: the guest runs a coding agent, and its
// ~/.ssh/rc and tmux config would hand a forwarded agent to every pane. The
// port forward is the one argv that keeps its own -L, so it gets ForwardAgent=no
// only.
func TestProxmoxGuestTransportDeniesForwarding(t *testing.T) {
	_, p := withGuest(t) // caches web -> 192.168.1.50
	v := vm.VM{Name: "web"}
	has := func(argv []string, opt string) bool {
		for i := 0; i+1 < len(argv); i++ {
			if argv[i] == "-o" && argv[i+1] == opt {
				return true
			}
		}
		return false
	}

	h, err := p.sshHost("web", "192.168.1.50", "")
	if err != nil {
		t.Fatalf("sshHost: %v", err)
	}

	for name, argv := range map[string][]string{
		"attach": p.AttachArgv(v),
		"run":    p.RunArgv(v, "/home/dev", "git status"),
		"copy":   h.SCPArgv(false, "/a", "dev@192.168.1.50:/b"),
		"exec":   h.SSHArgv(false, "true"),
	} {
		for _, opt := range []string{"ForwardAgent=no", "ForwardX11=no", "ClearAllForwardings=yes"} {
			if !has(argv, opt) {
				t.Errorf("%s argv %v missing `-o %s`", name, argv, opt)
			}
		}
	}
	fwd := p.ForwardArgv(v, 8080, 3000)
	if !has(fwd, "ForwardAgent=no") || !has(fwd, "ForwardX11=no") || has(fwd, "ClearAllForwardings=yes") {
		t.Errorf("forward argv %v: want ForwardAgent=no, ForwardX11=no and no ClearAllForwardings", fwd)
	}
}

// TestProxmoxRunArgvLoadsTheGuestsGlobalSecrets runs the command the guest's
// sshd would be handed. The token exists only where ApplySecrets puts it, behind
// ~/.profile, so a shell that does not read that file leaves Landing's `git push`
// with no credential, asking for a username.
func TestProxmoxRunArgvLoadsTheGuestsGlobalSecrets(t *testing.T) {
	_, p := withGuest(t)
	home, work := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte("export GH_TOKEN=from-profile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	argv := p.RunArgv(vm.VM{Name: "web"}, work, `printf '%s %s' "$GH_TOKEN" "$PWD"`)
	dest := slices.Index(argv, "dev@192.168.1.50")
	if dest < 0 {
		t.Fatalf("no guest destination in %v", argv)
	}
	// ssh joins the remaining elements with spaces for the remote shell.
	cmd := exec.Command("sh", "-c", strings.Join(argv[dest+1:], " "))
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("guest command: %v", err)
	}
	if want := "from-profile " + work; string(out) != want {
		t.Errorf("guest command printed %q, want %q", out, want)
	}
}
