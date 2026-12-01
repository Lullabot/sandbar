package sshx

import (
	"slices"
	"strings"
	"testing"
)

// optValue returns the value of `-o <name>=<value>` in argv, and whether the
// option is present as its own -o pair.
func optValue(argv []string, name string) (string, bool) {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "-o" && strings.HasPrefix(argv[i+1], name+"=") {
			return strings.TrimPrefix(argv[i+1], name+"="), true
		}
	}
	return "", false
}

// pinnedCfg is a guest pinned to the key in /state/known_hosts/abc. It also
// asks for EphemeralHostKeys, as the Proxmox provider always does: the pin must
// win over it.
func pinnedCfg() Config {
	return Config{
		Host: "10.0.0.9", User: "dev", IdentityPath: "/keys/id", IdentitiesOnly: true,
		EphemeralHostKeys: true,
		KnownHostsFile:    "/state/known_hosts/abc",
		HostKeyAlias:      "sandbar-vm-web",
	}
}

// TestSSHPinnedHostKeyOnEverySession proves a pinned connection checks the host
// key strictly against the pin alone, on every argv this package builds for it:
// a command, an attach (tty), an scp, a port forward and a master stop. A
// session type that fell back to the throwaway posture would be a way to log in
// to whatever machine answers at the guest-reported address.
func TestSSHPinnedHostKeyOnEverySession(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := New(pinnedCfg())
	want := map[string]string{
		"StrictHostKeyChecking": "yes",
		"UserKnownHostsFile":    "/state/known_hosts/abc",
		"GlobalKnownHostsFile":  "/dev/null",
		"HostKeyAlias":          "sandbar-vm-web",
		"CheckHostIP":           "no",
		"VerifyHostKeyDNS":      "no",
		"UpdateHostKeys":        "no",
	}
	for name, argv := range map[string][]string{
		"command":     h.SSHArgv(false, "true"),
		"attach":      h.SSHArgv(true, "tmux", "attach"),
		"scp":         h.SCPArgv(true, "/local", "dev@10.0.0.9:/remote"),
		"forward":     h.ForwardArgv(8080, 3000),
		"master stop": h.StopMasterArgv(),
	} {
		for opt, v := range want {
			if got, ok := optValue(argv, opt); !ok || got != v {
				t.Errorf("%s: -o %s = %q (present %v), want %q: %v", name, opt, got, ok, v, argv)
			}
		}
		for _, weak := range []string{"StrictHostKeyChecking=no", "UserKnownHostsFile=/dev/null"} {
			if slices.Contains(argv, weak) {
				t.Errorf("%s: pinned argv still carries %q: %v", name, weak, argv)
			}
		}
	}
}

// TestSSHPinnedControlPathIsKeyedByThePin proves a pinned connection never
// shares a ControlMaster socket with a connection verified against another pin,
// or against none. A client that finds a live master rides it without checking
// any host key itself, so a shared socket would carry one VM's commands over a
// connection another VM (or an unpinned lookup) authenticated.
func TestSSHPinnedControlPathIsKeyedByThePin(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	pinned := New(pinnedCfg())
	other := pinnedCfg()
	other.KnownHostsFile = "/state/known_hosts/def"
	unpinned := New(Config{Host: "10.0.0.9", User: "dev", EphemeralHostKeys: true})

	pathOf := func(argv []string) string {
		v, ok := optValue(argv, "ControlPath")
		if !ok {
			t.Fatalf("no ControlPath in %v", argv)
		}
		return v
	}
	a := pathOf(pinned.SSHArgv(false, "true"))
	if !strings.HasPrefix(a, pinned.controlDir+"/p") || strings.Contains(a, "%C") {
		t.Errorf("pinned ControlPath = %q; want sandbar's own pin hash under %s, not %%C", a, pinned.controlDir)
	}
	sameHostOtherUser := pinnedCfg()
	sameHostOtherUser.User = "someone-else"
	if b := pathOf(New(sameHostOtherUser).SSHArgv(false, "true")); a == b {
		t.Errorf("two users on one pinned host share the ControlPath %q", a)
	}
	if b := pathOf(New(other).SSHArgv(false, "true")); a == b {
		t.Errorf("two different pins share the ControlPath %q", a)
	}
	if c := pathOf(unpinned.SSHArgv(false, "true")); a == c {
		t.Errorf("a pinned and an unpinned connection share the ControlPath %q", a)
	}
	// Every session that shares the master must name the same socket, or the
	// master stop would miss the master it is meant to stop.
	for name, argv := range map[string][]string{
		"scp":         pinned.SCPArgv(false, "/a", "dev@10.0.0.9:/b"),
		"master stop": pinned.StopMasterArgv(),
	} {
		if got := pathOf(argv); got != a {
			t.Errorf("%s ControlPath = %q; want the command's %q", name, got, a)
		}
	}
}

// TestSSHRecordHostKey proves the connection that records a pin accepts a new
// key into the given file, and neither uses nor becomes a shared master: a later
// session riding it would inherit a trust decision made without a pin.
// TestSSHPinnedControlPathFitsMacOSSocketLimit guards the AF_UNIX path limit
// on the platform where it is tightest. macOS allows 104 bytes including the
// NUL, its cache directory is ~/Library/Caches, and ssh appends a 17-byte
// random suffix to the ControlPath while it creates the master. A pinned path
// built as %C (40 hex) plus a pin suffix came to 107 bytes for a six-letter
// username, and ssh refused to listen at all.
func TestSSHPinnedControlPathFitsMacOSSocketLimit(t *testing.T) {
	c := New(pinnedCfg())
	c.controlDir = "/Users/andrew/Library/Caches/sandbar/ssh"
	const sunPathMax = 104 // bytes, including the terminating NUL
	const masterSuffix = len(".UpZIZxNnTMzrpK4U")
	// ssh expands %C to 40 hex digits; measure what ssh actually binds.
	expand := func(p string) string { return strings.Replace(p, "%C", strings.Repeat("0", 40), 1) }
	path := expand(c.controlPath())
	if got := len(path) + masterSuffix + 1; got > sunPathMax {
		t.Errorf("pinned ControlPath %q needs %d bytes while ssh creates the master; macOS allows %d", path, got, sunPathMax)
	}
	unpinned := New(Config{Host: "10.0.0.9", User: "dev"})
	unpinned.controlDir = c.controlDir
	expanded := expand(unpinned.controlPath())
	if len(path) > len(expanded) {
		t.Errorf("pinned ControlPath %q is longer than the unpinned one (%d bytes)", path, len(expanded))
	}
}

func TestSSHRecordHostKey(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cfg := pinnedCfg()
	cfg.RecordHostKey = true
	h := New(cfg)
	for name, argv := range map[string][]string{
		"command": h.SSHArgv(false, "true"),
		"scp":     h.SCPArgv(false, "/a", "dev@10.0.0.9:/b"),
	} {
		if got, _ := optValue(argv, "StrictHostKeyChecking"); got != "accept-new" {
			t.Errorf("%s: StrictHostKeyChecking = %q; want accept-new: %v", name, got, argv)
		}
		if got, _ := optValue(argv, "UserKnownHostsFile"); got != "/state/known_hosts/abc" {
			t.Errorf("%s: UserKnownHostsFile = %q: %v", name, got, argv)
		}
		if got, _ := optValue(argv, "HashKnownHosts"); got != "no" {
			t.Errorf("%s: HashKnownHosts = %q; want no, so the recorded entry can be read back: %v", name, got, argv)
		}
		if got, _ := optValue(argv, "ControlMaster"); got != "no" {
			t.Errorf("%s: ControlMaster = %q; want no: %v", name, got, argv)
		}
		if got, _ := optValue(argv, "ControlPath"); got != "none" {
			t.Errorf("%s: ControlPath = %q; want none: %v", name, got, argv)
		}
	}
	if argv := h.StopMasterArgv(); argv != nil {
		t.Errorf("StopMasterArgv = %v; a recording connection has no master to stop", argv)
	}
}

func TestHostKeyRejected(t *testing.T) {
	refused := "@@@@\nHost key for sandbar-vm-web has changed and you have requested strict checking.\nHost key verification failed.\n"
	if !HostKeyRejected([]byte(refused)) {
		t.Error("HostKeyRejected missed ssh's refusal")
	}
	for _, s := range []string{"", "ssh: connect to host 10.0.0.9 port 22: Connection refused\n", "dev@10.0.0.9: Permission denied (publickey).\n"} {
		if HostKeyRejected([]byte(s)) {
			t.Errorf("HostKeyRejected(%q) = true; only a refused host key counts", s)
		}
	}
}
