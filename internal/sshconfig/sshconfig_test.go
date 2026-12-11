package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "sandbar", "ssh", "config")
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// proxmoxEP and limaEP are the two shapes the backends produce: a guest with
// its own address and a pinned host key, and a loopback port with Lima's
// non-checking posture.
func proxmoxEP(profileID, profileName, vm, ip string) Endpoint {
	return Endpoint{
		VM:                    vm,
		ProfileID:             profileID,
		ProfileName:           profileName,
		HostName:              ip,
		User:                  "andy",
		IdentityFile:          "/home/u/.ssh/id_ed25519",
		KnownHostsFile:        "/home/u/.local/state/sandbar/known_hosts/ab12",
		HostKeyAlias:          "sandbar-vm-" + vm,
		StrictHostKeyChecking: true,
	}
}

func limaEP(vm string, port int) Endpoint {
	return Endpoint{
		VM:             vm,
		ProfileID:      "local",
		ProfileName:    "Local",
		HostName:       "127.0.0.1",
		Port:           port,
		User:           "andy",
		IdentityFile:   "/home/u/.lima/_config/user",
		KnownHostsFile: "/dev/null",
	}
}

// TestRenderedFileFormat pins the exact bytes for one entry of each backend
// shape: the header, the ownership comment the merge depends on, the quoting
// of paths (and the unquoted /dev/null), and the forwarding denial on every
// block.
func TestRenderedFileFormat(t *testing.T) {
	path := testPath(t)
	f := File{Path: path}
	if _, err := f.ReplaceProfile("local", []Endpoint{limaEP("web", 60022)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReplaceProfile("ab12cd34ef", []Endpoint{proxmoxEP("ab12cd34ef", "Lab", "dev", "10.0.0.42")}); err != nil {
		t.Fatal(err)
	}
	want := header + `
# sandbar: profile=ab12cd34ef vm=dev profile-name=lab
Host sb-dev
  HostName 10.0.0.42
  User andy
  IdentityFile "/home/u/.ssh/id_ed25519"
  IdentitiesOnly yes
  UserKnownHostsFile "/home/u/.local/state/sandbar/known_hosts/ab12"
  HostKeyAlias sandbar-vm-dev
  StrictHostKeyChecking yes
  ForwardAgent no
  ForwardX11 no
  ClearAllForwardings yes

# sandbar: profile=local vm=web profile-name=local
Host sb-web
  HostName 127.0.0.1
  Port 60022
  User andy
  IdentityFile "/home/u/.lima/_config/user"
  IdentitiesOnly yes
  UserKnownHostsFile /dev/null
  StrictHostKeyChecking no
  ForwardAgent no
  ForwardX11 no
  ClearAllForwardings yes
`
	if got := readFile(t, path); got != want {
		t.Fatalf("rendered file mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if !strings.Contains(header, "Include ~/.config/sandbar/ssh/config") {
		t.Fatal("header must tell the user which Include line to add")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, want 0600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v, want 0700", dirInfo.Mode().Perm())
	}
}

// TestMergeOperations drives the per-profile merge through a sequence of
// writes and checks which aliases the file holds after each one. The central
// property is that a write for one profile never deletes another's entries:
// a CLI command binds one profile, and a TUI member whose listing failed
// contributes nothing, so a partial view must leave the rest alone.
func TestMergeOperations(t *testing.T) {
	type step struct {
		name string
		do   func(f File) error
		want []string // aliases in file order
	}
	a := func(vm string) Endpoint { return proxmoxEP("aaaaaaaaaaaa", "Prod A", vm, "10.0.0.1") }
	b := func(vm string) Endpoint { return proxmoxEP("bbbbbbbbbbbb", "Staging!!", vm, "10.0.0.2") }
	lab1 := func(vm string) Endpoint { return proxmoxEP("1111111111aa", "Lab", vm, "10.0.0.3") }
	lab2 := func(vm string) Endpoint { return proxmoxEP("2222222222bb", "lab", vm, "10.0.0.4") }

	steps := []step{
		{"profile A writes two VMs", func(f File) error {
			_, err := f.ReplaceProfile("aaaaaaaaaaaa", []Endpoint{a("dev"), a("api")})
			return err
		}, []string{"sb-api", "sb-dev"}},
		{"profile B writes its own VM, A's survive", func(f File) error {
			_, err := f.ReplaceProfile("bbbbbbbbbbbb", []Endpoint{b("web")})
			return err
		}, []string{"sb-api", "sb-dev", "sb-web"}},
		{"replacing A drops A's stopped VM and keeps B's", func(f File) error {
			_, err := f.ReplaceProfile("aaaaaaaaaaaa", []Endpoint{a("dev")})
			return err
		}, []string{"sb-dev", "sb-web"}},
		{"a collision renames every colliding entry", func(f File) error {
			_, err := f.Upsert(b("dev"))
			return err
		}, []string{"sb-prod-a-dev", "sb-staging-dev", "sb-web"}},
		{"the collision disappearing restores the short alias", func(f File) error {
			_, err := f.Remove("bbbbbbbbbbbb", "dev")
			return err
		}, []string{"sb-dev", "sb-web"}},
		{"profile names normalising alike fall back to the ID prefix", func(f File) error {
			if _, err := f.ReplaceProfile("1111111111aa", []Endpoint{lab1("db")}); err != nil {
				return err
			}
			_, err := f.ReplaceProfile("2222222222bb", []Endpoint{lab2("db")})
			return err
		}, []string{"sb-dev", "sb-lab-11111111-db", "sb-lab-22222222-db", "sb-web"}},
		{"pruning drops profiles no longer enabled", func(f File) error {
			_, err := f.PruneProfiles([]string{"aaaaaaaaaaaa", "1111111111aa"})
			return err
		}, []string{"sb-db", "sb-dev"}},
		{"an empty replacement removes the profile's entries", func(f File) error {
			_, err := f.ReplaceProfile("aaaaaaaaaaaa", nil)
			return err
		}, []string{"sb-db"}},
	}

	f := File{Path: testPath(t)}
	for _, s := range steps {
		if err := s.do(f); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		got := hostAliases(readFile(t, f.Path))
		if strings.Join(got, ",") != strings.Join(s.want, ",") {
			t.Fatalf("%s: aliases = %v, want %v", s.name, got, s.want)
		}
	}
}

func hostAliases(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		if alias, ok := strings.CutPrefix(line, "Host "); ok {
			out = append(out, alias)
		}
	}
	return out
}

// TestHostileValuesNeverReachTheFile feeds guest-influenced values that would
// add directives to the user's ssh config if written. Each must be rejected
// (named in the result) and none of its text may appear in the file, while a
// valid endpoint in the same write still lands.
func TestHostileValuesNeverReachTheFile(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Endpoint)
		marker string // text that must not appear in the file
	}{
		{"newline in IP", func(e *Endpoint) { e.HostName = "1.2.3.4\n  ProxyCommand evil" }, "evil"},
		{"hostname not an IP", func(e *Endpoint) { e.HostName = "attacker.example" }, "attacker.example"},
		{"space in user", func(e *Endpoint) { e.User = "andy ProxyCommand=evil" }, "evil"},
		{"newline in identity path", func(e *Endpoint) { e.IdentityFile = "/home/u/key\nProxyCommand evil" }, "evil"},
		{"quote in known_hosts path", func(e *Endpoint) { e.KnownHostsFile = `/tmp/k" ProxyCommand "evil` }, "evil"},
		{"percent token in path", func(e *Endpoint) { e.IdentityFile = "/home/%u/evil" }, "evil"},
		{"backslash in path", func(e *Endpoint) { e.KnownHostsFile = `/tmp/evil\" x` }, "evil"},
		{"relative path", func(e *Endpoint) { e.IdentityFile = "evil/key" }, "evil"},
		{"newline in proxy command", func(e *Endpoint) { e.ProxyCommand = "nc %h %p\nevil yes" }, "evil"},
		{"control char in proxy jump", func(e *Endpoint) { e.ProxyJump = "jump\x1bevil" }, "evil"},
		{"space in host key alias", func(e *Endpoint) { e.HostKeyAlias = "a evil" }, "evil"},
		{"port out of range", func(e *Endpoint) { e.Port = 70000 }, "70000"},
		{"VM name with a space", func(e *Endpoint) { e.VM = "evil vm" }, "evil"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := testPath(t)
			bad := proxmoxEP("aaaaaaaaaaaa", "Lab", "bad", "10.0.0.9")
			tc.mutate(&bad)
			good := proxmoxEP("aaaaaaaaaaaa", "Lab", "good", "10.0.0.8")
			res, err := File{Path: path}.ReplaceProfile("aaaaaaaaaaaa", []Endpoint{bad, good})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Rejected) != 1 || res.Rejected[0].VM != bad.VM || res.Rejected[0].Reason == "" {
				t.Fatalf("rejected = %+v, want exactly %q with a reason", res.Rejected, bad.VM)
			}
			content := readFile(t, path)
			if strings.Contains(content, tc.marker) {
				t.Fatalf("hostile value reached the file:\n%s", content)
			}
			if got := hostAliases(content); len(got) != 1 || got[0] != "sb-good" {
				t.Fatalf("aliases = %v, want only sb-good", got)
			}
		})
	}
}

// TestNoWriteWhenUnchanged is what lets the TUI reconcile on every refresh
// without touching the file every few seconds.
func TestNoWriteWhenUnchanged(t *testing.T) {
	path := testPath(t)
	f := File{Path: path}
	eps := []Endpoint{limaEP("web", 60022)}
	res, err := f.ReplaceProfile("local", eps)
	if err != nil || !res.Changed {
		t.Fatalf("first write: changed=%v err=%v", res.Changed, err)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	res, err = f.ReplaceProfile("local", eps)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatal("an identical write reported a change")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Fatalf("mtime moved from %v to %v: the file was rewritten", old, info.ModTime())
	}
}

// TestHandWrittenFileIsReplaced: the path is sandbar-owned, so a file the user
// wrote before sandbar managed it carries no entries and is overwritten.
func TestHandWrittenFileIsReplaced(t *testing.T) {
	path := testPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	hand := "Host sb-old\n  HostName 192.168.1.5\n  User me\n"
	if err := os.WriteFile(path, []byte(hand), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (File{Path: path}).Upsert(limaEP("web", 60022)); err != nil {
		t.Fatal(err)
	}
	content := readFile(t, path)
	if strings.Contains(content, "sb-old") || strings.Contains(content, "192.168.1.5") {
		t.Fatalf("hand-written entry survived:\n%s", content)
	}
	if got := hostAliases(content); len(got) != 1 || got[0] != "sb-web" {
		t.Fatalf("aliases = %v, want [sb-web]", got)
	}
}

func TestPathHonoursXDGConfigHome(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if got, want := Path(), filepath.Join(xdg, "sandbar", "ssh", "config"); got != want {
		t.Fatalf("Path() = %q, want %q", got, want)
	}

	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	if got, want := Path(), filepath.Join(home, ".config", "sandbar", "ssh", "config"); got != want {
		t.Fatalf("Path() without XDG_CONFIG_HOME = %q, want %q", got, want)
	}
}

// TestNothingToWriteCreatesNoFile: a write that leaves no entries must not
// create the file (or its directory) when there is none yet. The TUI
// reconciles every profile on every refresh, so on a workstation with no
// running VM a header-only file would otherwise appear in ~/.config the first
// time sandbar ran, for a feature the user may never Include.
func TestNothingToWriteCreatesNoFile(t *testing.T) {
	path := testPath(t)
	f := File{Path: path}
	if _, err := f.ReplaceProfile("p1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Remove("p1", "web"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PruneProfiles([]string{"p1"}); err != nil {
		t.Fatal(err)
	}
	res, err := f.Upsert(Endpoint{VM: "bad vm", ProfileID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rejected) != 1 {
		t.Errorf("rejected = %v, want the invalid endpoint reported", res.Rejected)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("directory created by a write with nothing to write (stat err %v)", err)
	}

	// Once the file exists, removing its last entry still rewrites it.
	if _, err := f.Upsert(proxmoxEP("p1", "Work", "web", "10.0.0.5")); err != nil {
		t.Fatal(err)
	}
	res, err = f.Remove("p1", "web")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || strings.Contains(readFile(t, path), "Host ") {
		t.Errorf("removing the last entry: changed=%v, file=%q", res.Changed, readFile(t, path))
	}
}
