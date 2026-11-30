package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/sshx"
	"github.com/lullabot/sandbar/internal/vm"
)

// testHostKey is the host key every fake guest presents when a connection
// records a pin; oldHostKey is the key of a VM that a reset replaced.
const (
	testHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFakeGuestHostKeyForSandbarTests0000000000"
	oldHostKey  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOldGuestHostKeyBeforeTheReset000000000000"
)

// argOpt returns the value of `-o <name>=<value>` in argv.
func argOpt(argv []string, name string) (string, bool) {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "-o" && strings.HasPrefix(argv[i+1], name+"=") {
			return strings.TrimPrefix(argv[i+1], name+"="), true
		}
	}
	return "", false
}

// isRecording reports whether argv is the connection that records a pin.
func isRecording(argv []string) bool {
	v, _ := argOpt(argv, "StrictHostKeyChecking")
	return v == "accept-new"
}

// fakeRecordHostKey does what ssh does on a connection that records a pin:
// writes the host's key, under the alias, to the known-hosts file the argv
// names. Every ssh fake in this package calls it, so a create or reset can pin
// its clone without a real guest.
func fakeRecordHostKey(argv []string, key string) {
	if !isRecording(argv) {
		return
	}
	path, _ := argOpt(argv, "UserKnownHostsFile")
	alias, _ := argOpt(argv, "HostKeyAlias")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s %s\n", alias, key)
}

// argvTarget returns the user@host argv names.
func argvTarget(argv []string) string {
	for _, a := range argv {
		if strings.HasPrefix(a, "dev@") {
			return a
		}
	}
	return ""
}

// vmConfig serves one VM's /config from mutable state, so the marker the
// provider writes reads back the way it would from PVE.
type vmConfig struct {
	mu   sync.Mutex
	vals map[string]string
}

func serveConfig(m *pveMock, vmid int, initial map[string]string) *vmConfig {
	c := &vmConfig{vals: initial}
	m.on(fmt.Sprintf("/nodes/pve1/qemu/%d/config", vmid), func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPut {
			_ = r.ParseForm()
			for k, v := range r.PostForm {
				c.vals[k] = v[0]
			}
			_, _ = w.Write([]byte(`{"data":null}`))
			return
		}
		body, _ := json.Marshal(c.vals)
		_, _ = fmt.Fprintf(w, `{"data":%s}`, body)
	})
	return c
}

// marker decodes the provenance marker currently stored in the config.
func (c *vmConfig) marker(t *testing.T) Provenance {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	pv, ok := decodeProvenanceBlock(c.vals["description"])
	if !ok {
		t.Fatalf("no provenance marker in description %q", c.vals["description"])
	}
	return pv
}

func markerDescription(pv Provenance) string {
	payload, _ := json.Marshal(pv)
	return provenanceBeginMarker + "\n" + string(payload) + "\n" + provenanceEndMarker
}

// pinnedWeb serves "web" (VMID 100, running) with a marker carrying keys (none
// when keys is ""), an agent reporting ip, and the ssh transport recorded.
func pinnedWeb(t *testing.T, keys, ip string) (*pveMock, *proxmoxProvider, *vmConfig, *[][]string) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current", `{"vmid":100,"name":"web","status":"running"}`)
	pv := NewProvenance(webConfig(), false)
	pv.HostKeys = keys
	cfg := serveConfig(m, 100, map[string]string{
		"name":        "web",
		"net0":        "virtio=" + testMAC + ",bridge=vmbr0",
		"tags":        "sandbar",
		"description": markerDescription(pv),
	})
	reportAddress(m, 100, ip)
	p := newProxmoxForTest(t, m)
	argvs := recordSSH(p)
	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	return m, p, cfg, argvs
}

// reportAddress makes VMID's guest agent report ip on net0's MAC — honestly
// or not; the agent's answer is the guest's to choose.
func reportAddress(m *pveMock, vmid int, ip string) {
	m.data(fmt.Sprintf("/nodes/pve1/qemu/%d/agent/network-get-interfaces", vmid), fmt.Sprintf(`{"result":[
	  {"name":"enp6s18","hardware-address":%q,"ip-addresses":[{"ip-address":%q,"ip-address-type":"ipv4","prefix":24}]}
	]}`, strings.ToLower(testMAC), ip))
}

// assertPinned fails unless argv checks the host key strictly against a
// known-hosts file holding exactly keys under web's alias.
func assertPinned(t *testing.T, what string, argv []string, keys string) {
	t.Helper()
	if v, _ := argOpt(argv, "StrictHostKeyChecking"); v != "yes" {
		t.Errorf("%s: StrictHostKeyChecking = %q; want yes: %v", what, v, argv)
	}
	if v, _ := argOpt(argv, "HostKeyAlias"); v != "sandbar-vm-web" {
		t.Errorf("%s: HostKeyAlias = %q; want sandbar-vm-web: %v", what, v, argv)
	}
	path, ok := argOpt(argv, "UserKnownHostsFile")
	if !ok || path == "/dev/null" {
		t.Errorf("%s: no pinned known-hosts file: %v", what, argv)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("%s: known-hosts file %s: %v", what, path, err)
		return
	}
	var want strings.Builder
	for _, k := range strings.Split(keys, "\n") {
		want.WriteString("sandbar-vm-web " + k + "\n")
	}
	if string(data) != want.String() {
		t.Errorf("%s: known-hosts file holds %q; want %q", what, data, want.String())
	}
}

// TestProxmoxEveryGuestSessionIsPinned drives each kind of guest connection
// against a VM whose marker records its host key, and requires every one of
// them to check that key: a command, the stdout-only and captured forms, a
// copy, the attach (full-screen and control mode), the Landing pane's run, the
// review port forward, and the master stop after provisioning. Any one left
// on the throwaway posture would be a way to log in to whatever machine
// answers at the address the guest reported.
func TestProxmoxEveryGuestSessionIsPinned(t *testing.T) {
	_, p, _, argvs := pinnedWeb(t, testHostKey, "192.168.1.50")
	ctx := context.Background()
	v := vm.VM{Name: "web"}

	sessions := map[string]func() []string{
		"Shell": func() []string {
			if err := p.Shell(ctx, "web", nil, io.Discard, "true"); err != nil {
				t.Fatalf("Shell: %v", err)
			}
			return (*argvs)[len(*argvs)-1]
		},
		"ShellOut": func() []string {
			if _, err := p.ShellOut(ctx, "web", "true"); err != nil {
				t.Fatalf("ShellOut: %v", err)
			}
			return (*argvs)[len(*argvs)-1]
		},
		"ShellStreamOut": func() []string {
			if err := p.ShellStreamOut(ctx, "web", nil, io.Discard, "true"); err != nil {
				t.Fatalf("ShellStreamOut: %v", err)
			}
			return (*argvs)[len(*argvs)-1]
		},
		"Copy": func() []string {
			if err := p.Copy(ctx, io.Discard, false, p.GuestPath("web", "/home/dev/f"), "/tmp/f"); err != nil {
				t.Fatalf("Copy: %v", err)
			}
			return (*argvs)[len(*argvs)-1]
		},
		"renewGuestLogin": func() []string {
			p.renewGuestLogin(ctx, "web", io.Discard)
			argv := (*argvs)[len(*argvs)-1]
			if !slices.Contains(argv, "-O") || !slices.Contains(argv, "stop") {
				t.Fatalf("renewGuestLogin built %v; want the master stop", argv)
			}
			return argv
		},
		"AttachArgv":        func() []string { return p.AttachArgv(v) },
		"AttachArgvControl": func() []string { return p.AttachArgvControl(v) },
		"RunArgv":           func() []string { return p.RunArgv(v, "/home/dev/x", "true") },
		"ForwardArgv":       func() []string { return p.ForwardArgv(v, 8080, 3000) },
	}
	for name, run := range sessions {
		argv := run()
		assertPinned(t, name, argv, testHostKey)
		if !slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "192.168.1.50") }) {
			t.Errorf("%s: argv does not target the guest: %v", name, argv)
		}
	}
	if slices.ContainsFunc(*argvs, isRecording) {
		t.Error("a VM with a recorded key was pinned again")
	}
}

// TestProxmoxPinFollowsTheVMNotItsAddress covers both directions of an address
// change. A legitimate one (a new DHCP lease after a reboot) must still connect,
// with the same pin, because ssh matches the key by the VM's alias rather than
// by address. An address the guest made up gets exactly the same pinned argv:
// ssh then completes the connection only if the machine there holds the VM's
// host key, which is what keeps a redirected connection from logging in.
func TestProxmoxPinFollowsTheVMNotItsAddress(t *testing.T) {
	m, p, _, argvs := pinnedWeb(t, testHostKey, "192.168.1.50")
	ctx := context.Background()
	if err := p.Shell(ctx, "web", nil, io.Discard, "true"); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	first := (*argvs)[len(*argvs)-1]

	for _, ip := range []string{"192.168.1.77", "203.0.113.10"} {
		reportAddress(m, 100, ip)
		p.invalidateGuest("web") // a power transition
		if err := p.Shell(ctx, "web", nil, io.Discard, "true"); err != nil {
			t.Fatalf("Shell after the agent reported %s: %v", ip, err)
		}
		argv := (*argvs)[len(*argvs)-1]
		if got := argvTarget(argv); got != "dev@"+ip {
			t.Errorf("target = %q; want dev@%s", got, ip)
		}
		assertPinned(t, "after the agent reported "+ip, argv, testHostKey)
		a, _ := argOpt(first, "UserKnownHostsFile")
		b, _ := argOpt(argv, "UserKnownHostsFile")
		if a != b {
			t.Errorf("the pin changed with the address: %s then %s", a, b)
		}
	}
}

// TestProxmoxHostKeyMismatchFailsClosed proves a host that does not present the
// pinned key is reported as not being the VM, with the way back, and that the
// error is not a transport failure: a reset retries those for minutes, and a
// refused key will be refused again.
func TestProxmoxHostKeyMismatchFailsClosed(t *testing.T) {
	_, p, _, _ := pinnedWeb(t, testHostKey, "203.0.113.10")
	p.runSSH = func(_ context.Context, _ []string, _ io.Reader, _, stderr io.Writer) error {
		_, _ = io.WriteString(stderr, "Host key for sandbar-vm-web has changed and you have requested strict checking.\nHost key verification failed.\n")
		return exitStatus(t, 255)
	}
	ctx := context.Background()
	calls := map[string]func() error{
		"Shell":          func() error { return p.Shell(ctx, "web", nil, io.Discard, "true") },
		"ShellStreamOut": func() error { return p.ShellStreamOut(ctx, "web", nil, io.Discard, "true") },
		"ShellOut":       func() error { _, err := p.ShellOut(ctx, "web", "true"); return err },
		"Copy":           func() error { return p.Copy(ctx, io.Discard, false, "/tmp/f", p.GuestPath("web", "/home/dev")) },
	}
	for name, call := range calls {
		err := call()
		if err == nil {
			t.Fatalf("%s: a refused host key must fail", name)
		}
		for _, want := range []string{"203.0.113.10", "is not web", "sandbar reset web"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q does not mention %q", name, err, want)
			}
		}
		if sshx.IsTransportFailure(err) {
			t.Errorf("%s: a refused host key reads as a transport failure, which a reset would retry: %v", name, err)
		}
		if _, ok := p.cachedGuestIP("web"); ok {
			t.Errorf("%s: the address stayed cached; the next attempt must re-read the marker", name)
		}
	}
}

// TestProxmoxUnpinnedVMIsPinnedOnFirstUse covers a VM created before host keys
// were pinned: its first connection records the key in its marker, says so
// once, and every connection from then on (including that one's command) is
// pinned. Everything else in the marker is kept.
func TestProxmoxUnpinnedVMIsPinnedOnFirstUse(t *testing.T) {
	_, p, cfg, argvs := pinnedWeb(t, "", "192.168.1.50")
	before := cfg.marker(t)
	ctx := context.Background()

	if err := p.Shell(ctx, "web", nil, io.Discard, "true"); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if len(*argvs) != 2 || !isRecording((*argvs)[0]) {
		t.Fatalf("want one recording connection then the command; ran %v", *argvs)
	}
	if v, _ := argOpt((*argvs)[0], "ControlMaster"); v != "no" {
		t.Errorf("the recording connection may become a shared master: %v", (*argvs)[0])
	}
	assertPinned(t, "the command after pinning", (*argvs)[1], testHostKey)

	after := cfg.marker(t)
	if after.HostKeys != testHostKey {
		t.Errorf("marker HostKeys = %q; want the recorded %q", after.HostKeys, testHostKey)
	}
	after.HostKeys = ""
	if after != before {
		t.Errorf("pinning changed more than HostKeys:\nbefore %+v\nafter  %+v", before, after)
	}
	notices := p.Notices()
	if len(notices) != 1 || !strings.Contains(notices[0], "web") || !strings.Contains(notices[0], "first connection") {
		t.Errorf("notices = %q; want one saying web's key was recorded on first use", notices)
	}

	if err := p.Shell(ctx, "web", nil, io.Discard, "true"); err != nil {
		t.Fatalf("second Shell: %v", err)
	}
	if len(*argvs) != 3 || isRecording((*argvs)[2]) {
		t.Errorf("a pinned VM was pinned again: %v", *argvs)
	}
	if n := p.Notices(); len(n) != 0 {
		t.Errorf("notices after the second connection = %q; want none", n)
	}
}

// TestProxmoxFirstUsePinFollowsAnotherControllersPin: if another controller
// recorded the key while this one was connecting, its record wins, so every
// controller checks the same key.
func TestProxmoxFirstUsePinFollowsAnotherControllersPin(t *testing.T) {
	_, p, cfg, argvs := pinnedWeb(t, "", "192.168.1.50")
	p.runSSH = func(_ context.Context, argv []string, _ io.Reader, _, _ io.Writer) error {
		*argvs = append(*argvs, argv)
		if isRecording(argv) {
			fakeRecordHostKey(argv, oldHostKey)
			pv := cfg.marker(t)
			pv.HostKeys = testHostKey
			cfg.mu.Lock()
			cfg.vals["description"] = markerDescription(pv)
			cfg.mu.Unlock()
		}
		return nil
	}
	if err := p.Shell(context.Background(), "web", nil, io.Discard, "true"); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	assertPinned(t, "the command", (*argvs)[len(*argvs)-1], testHostKey)
	if got := cfg.marker(t).HostKeys; got != testHostKey {
		t.Errorf("marker HostKeys = %q; the other controller's record was overwritten", got)
	}
}

// TestProxmoxVMWithoutAMarkerKeepsTheOldPosture: the base VM while its template
// is built has no marker and nowhere to record a pin, so it is reached as every
// guest was before pinning, and nothing is recorded.
func TestProxmoxVMWithoutAMarkerKeepsTheOldPosture(t *testing.T) {
	_, p, cfg, argvs := pinnedWeb(t, "", "192.168.1.50")
	cfg.mu.Lock()
	delete(cfg.vals, "description")
	cfg.mu.Unlock()
	if err := p.Shell(context.Background(), "web", nil, io.Discard, "true"); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if len(*argvs) != 1 || isRecording((*argvs)[0]) {
		t.Fatalf("ran %v; want just the command", *argvs)
	}
	if v, _ := argOpt((*argvs)[0], "StrictHostKeyChecking"); v != "no" {
		t.Errorf("StrictHostKeyChecking = %q; want the unchanged throwaway posture", v)
	}
}

// TestProxmoxMarkerWritesKeepThePin proves every marker write that does not
// record a new key carries the stored one across: a build's progress
// republish, the ready flip (manage.RecordSuccess and the provider's own
// markCompleted both write a fresh NewProvenance), and the board's
// abandoned-build healing (Ready). Dropping it would quietly send the VM back
// to trust-on-first-use.
func TestProxmoxMarkerWritesKeepThePin(t *testing.T) {
	_, p, cfg, _ := pinnedWeb(t, testHostKey, "192.168.1.50")
	ctx := context.Background()
	inFlight := NewProvenance(webConfig(), true)
	inFlight.HostKeys = testHostKey
	inFlight.RebuildID = "rid"
	cfg.mu.Lock()
	cfg.vals["description"] = markerDescription(inFlight)
	cfg.mu.Unlock()

	progress := NewProvenance(webConfig(), true)
	progress.Progress = BuildProgress{Role: "user", Index: 3, Total: 9}
	if err := p.MarkProgress(ctx, "web", progress); err != nil {
		t.Fatalf("MarkProgress: %v", err)
	}
	if got := cfg.marker(t); got.HostKeys != testHostKey || got.RebuildID != "rid" || got.Progress.Index != 3 {
		t.Errorf("after MarkProgress: %+v; want the pin and rebuild id kept and the progress applied", got)
	}

	if err := p.MarkManaged(ctx, "web", NewProvenance(webConfig(), false)); err != nil {
		t.Fatalf("ready flip: %v", err)
	}
	ready := cfg.marker(t)
	if ready.HostKeys != testHostKey || ready.Provisioning {
		t.Errorf("after the ready flip: %+v; want ready with the pin kept", ready)
	}

	if err := p.MarkManaged(ctx, "web", ready.Ready()); err != nil {
		t.Fatalf("heal: %v", err)
	}
	if got := cfg.marker(t).HostKeys; got != testHostKey {
		t.Errorf("after healing: HostKeys = %q; want it kept", got)
	}

	// The field round-trips through the marker's JSON under its own key.
	payload, _ := json.Marshal(ready)
	if !strings.Contains(string(payload), `"host_keys":`) || !strings.Contains(string(payload), fmt.Sprintf(`"schema":%d`, MarkerSchemaVersion)) {
		t.Errorf("marker JSON %s; want host_keys and the current schema", payload)
	}
	var back Provenance
	if err := json.Unmarshal(payload, &back); err != nil || back != ready {
		t.Errorf("marker round trip = %+v, %v; want %+v", back, err, ready)
	}
}

// TestProxmoxGoldenTemplateDoesNotCarryThePin: a template copies its source's
// marker so clones can read its base revision, and every clone of it copies
// that description. The source VM's key must not travel along.
func TestProxmoxGoldenTemplateDoesNotCarryThePin(t *testing.T) {
	m, p, _, _ := pinnedWeb(t, testHostKey, "192.168.1.50")
	src := NewProvenance(webConfig(), false)
	src.HostKeys = testHostKey
	src.BaseRevision = "rev-1"
	serveConfig(m, 100, map[string]string{"name": "web", "description": markerDescription(src)})
	tpl := serveConfig(m, 200, map[string]string{"name": "golden"})

	res := p.snapshotResult(context.Background(), "web", "golden", 200)
	if res.PlaybookVersion != "rev-1" {
		t.Fatalf("snapshotResult = %+v; want the source revision", res)
	}
	got := tpl.marker(t)
	if got.HostKeys != "" || got.BaseRevision != "rev-1" {
		t.Errorf("template marker = %+v; want the revision without the source VM's host key", got)
	}
}

// registerStatefulClone replaces registerVM's fixed /config for id with a
// stateful one, so the marker a create or reset writes onto the clone reads
// back.
func registerStatefulClone(m *pveMock, id int) *vmConfig {
	return serveConfig(m, id, map[string]string{"net0": "virtio=" + testMAC + ",bridge=vmbr0"})
}

// assertPinnedBeforeUse requires the first connection to the clone at ip to be
// the one recording its key, and every later one to check it.
func assertPinnedBeforeUse(t *testing.T, argvs [][]string, ip string) {
	t.Helper()
	var toClone [][]string
	for _, a := range argvs {
		if argvTarget(a) == "dev@"+ip || slices.ContainsFunc(a, func(s string) bool { return strings.HasPrefix(s, "dev@"+ip+":") }) {
			toClone = append(toClone, a)
		}
	}
	if len(toClone) < 2 {
		t.Fatalf("only %d connection(s) to the clone at %s: %v", len(toClone), ip, argvs)
	}
	if !isRecording(toClone[0]) {
		t.Fatalf("the first connection to the clone did not record its key: %v", toClone[0])
	}
	for _, a := range toClone[1:] {
		if v, _ := argOpt(a, "StrictHostKeyChecking"); v != "yes" {
			t.Errorf("a later connection to the clone is not pinned: %v", a)
		}
	}
}

// TestProxmoxCreatePinsTheCloneBeforeFinalize: a create records the clone's
// host key on its first connection, before the playbook is staged, and the
// finished VM's marker carries it.
func TestProxmoxCreatePinsTheCloneBeforeFinalize(t *testing.T) {
	m := newPVEMock(t)
	registerBaseBuild(m, &createRecorder{})
	clone := registerStatefulClone(m, 101)
	p := newCreateProvider(t, m)
	argvs := recordSSH(p)

	if err := p.Create(context.Background(), webConfig(), provision.CreateOptions{}, io.Discard); err != nil {
		t.Fatalf("Create: %v", err)
	}
	assertPinnedBeforeUse(t, *argvs, "192.168.1.101")
	if got := clone.marker(t); got.HostKeys != testHostKey || got.Provisioning {
		t.Errorf("clone marker = %+v; want ready with the recorded key", got)
	}
}

// TestProxmoxResetRepinsFromTheNewClone: a reset replaces the VM, so it must not
// keep the old VM's key, and it must record the new clone's key before anything
// from the preserved home reaches it. Staging out of the OLD VM still checks
// the old VM's key.
func TestProxmoxResetRepinsFromTheNewClone(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	m := newPVEMock(t)
	rec := &createRecorder{nextID: 100}
	stubProvisioning(t)
	shortAgentPolling(t, 5*time.Second)
	m.data("/cluster/resources", `[
	  {"vmid":100,"name":"sandbar-base","node":"pve1","pool":"sandbar","status":"stopped","type":"qemu","template":1},
	  {"vmid":105,"name":"web","node":"pve1","pool":"sandbar","status":"running","type":"qemu","tags":"sandbar"}
	]`)
	m.data("/nodes/pve1/qemu/105/status/current", `{"vmid":105,"name":"web","status":"running"}`)
	old := NewProvenance(webConfig(), false)
	old.HostKeys = oldHostKey
	serveConfig(m, 105, map[string]string{"name": "web", "net0": "virtio=" + testMAC + ",bridge=vmbr0", "description": markerDescription(old)})
	reportAddress(m, 105, "192.168.1.50")
	m.on("/nodes/pve1/qemu/105/status/stop", func(w http.ResponseWriter, _ *http.Request) { upidData(w, testUPID) })
	m.on("/nodes/pve1/qemu/105", func(w http.ResponseWriter, _ *http.Request) { upidData(w, testUPID) })
	m.on("/cluster/nextid", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":%q}`, strconv.Itoa(rec.nextVMID()))
	})
	m.on("/nodes/pve1/qemu/100/clone", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		newid, _ := strconv.Atoi(r.PostForm.Get("newid"))
		rec.setName(newid, r.PostForm.Get("name"))
		upidData(w, testUPID)
	})
	registerVM(m, rec, 101)
	clone := registerStatefulClone(m, 101)
	m.okTask(testUPID)

	p := newProxmoxForTest(t, m)
	argvs := recordSSH(p)
	want, _ := p.templateVersion(webConfig())
	_ = provision.WriteBaseVersion(p.files, "sandbar-base", want, time.Now())

	if err := p.Reset(context.Background(), webConfig(), provision.ResetOptions{PreserveHome: true}, io.Discard); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	staged := false
	for _, a := range *argvs {
		if argvTarget(a) == "dev@192.168.1.50" {
			staged = true
			if v, _ := argOpt(a, "StrictHostKeyChecking"); v != "yes" {
				t.Errorf("staging out of the old VM is not pinned: %v", a)
				continue
			}
			path, _ := argOpt(a, "UserKnownHostsFile")
			if data, _ := os.ReadFile(path); !strings.Contains(string(data), oldHostKey) {
				t.Errorf("staging out of the old VM checks %q; want the old VM's key", data)
			}
		}
	}
	if !staged {
		t.Fatal("the reset staged nothing out of the old VM")
	}
	assertPinnedBeforeUse(t, *argvs, "192.168.1.101")
	if got := clone.marker(t).HostKeys; got != testHostKey {
		t.Errorf("new clone's marker HostKeys = %q; want its own recorded key %q, not the old VM's", got, testHostKey)
	}
}

// TestProxmoxCloneDoesNotAdoptItsTemplatesBlock: a clone's description starts
// as a copy of its template's, and a golden template carries a block naming the
// template. Recording the clone's key must write a marker for the clone itself
// (in flight, under its own name), not stamp the key into the template's block,
// which would make the half-built clone read as a ready VM named after the
// template.
func TestProxmoxCloneDoesNotAdoptItsTemplatesBlock(t *testing.T) {
	_, p, cfg, _ := pinnedWeb(t, "", "192.168.1.50")
	tpl := NewProvenance(webConfig(), false)
	tpl.Config.Name = "golden"
	tpl.BaseRevision = "rev-template"
	cfg.mu.Lock()
	cfg.vals["description"] = markerDescription(tpl)
	delete(cfg.vals, "tags")
	cfg.mu.Unlock()

	if err := p.pinFreshClone(context.Background(), webConfig(), "rev-source", io.Discard); err != nil {
		t.Fatalf("pinFreshClone: %v", err)
	}
	got := cfg.marker(t)
	if got.Config.Name != "web" || !got.Provisioning || got.HostKeys != testHostKey || got.BaseRevision != "rev-source" {
		t.Errorf("clone marker = %+v; want web's own in-flight marker with its key and the clone's source revision", got)
	}
}

// TestNormalizeHostKeysRefusesAnythingButKeys: the marker's key text becomes a
// known_hosts file, so anything that would make that file trust more than the
// listed keys (a marker line, a second host pattern) is refused.
func TestNormalizeHostKeysRefusesAnythingButKeys(t *testing.T) {
	if got, err := normalizeHostKeys(" " + testHostKey + " comment\n\n"); err != nil || got != testHostKey {
		t.Errorf("normalizeHostKeys(key with comment) = %q, %v; want the bare key", got, err)
	}
	for _, bad := range []string{
		"",
		"@cert-authority * " + testHostKey,
		"ssh-ed25519",
		"ssh-ed25519 not*base64",
		"*,ssh-ed25519 AAAA",
	} {
		if got, err := normalizeHostKeys(bad); err == nil {
			t.Errorf("normalizeHostKeys(%q) = %q; want it refused", bad, got)
		}
	}
}

// TestProxmoxGuestSessionsArePinnedAndDenyForwarding asserts the two guest
// transport protections together, on every kind of connection: each one checks
// the pinned host key (or, the one recording it, accepts and records it) AND
// refuses to forward the operator's agent or any port, whatever their
// ssh_config says. The port forward keeps its own -L, so it carries
// ForwardAgent=no without ClearAllForwardings, which would discard it.
//
// Every session that can open the shared ControlMaster carries the denial
// itself, so no master is ever opened without it; a session that rides a master
// inherits that master's forwardings.
func TestProxmoxGuestSessionsArePinnedAndDenyForwarding(t *testing.T) {
	hasPair := func(argv []string, opt string) bool {
		for i := 0; i+1 < len(argv); i++ {
			if argv[i] == "-o" && argv[i+1] == opt {
				return true
			}
		}
		return false
	}
	check := func(t *testing.T, what string, argv []string, isForward bool) {
		t.Helper()
		for _, opt := range []string{"ForwardAgent=no", "ForwardX11=no"} {
			if !hasPair(argv, opt) {
				t.Errorf("%s: no %s: %v", what, opt, argv)
			}
		}
		if got := hasPair(argv, "ClearAllForwardings=yes"); got == isForward {
			t.Errorf("%s: ClearAllForwardings=yes present=%v; want %v: %v", what, got, !isForward, argv)
		}
		if v, _ := argOpt(argv, "StrictHostKeyChecking"); v != "yes" && !isRecording(argv) {
			t.Errorf("%s: not pinned (StrictHostKeyChecking=%q): %v", what, v, argv)
		}
		if _, ok := argOpt(argv, "HostKeyAlias"); !ok {
			t.Errorf("%s: no HostKeyAlias: %v", what, argv)
		}
	}

	t.Run("every session on a VM pinned on first use", func(t *testing.T) {
		_, p, _, argvs := pinnedWeb(t, "", "192.168.1.50")
		ctx := context.Background()
		v := vm.VM{Name: "web"}
		if err := p.Shell(ctx, "web", nil, io.Discard, "true"); err != nil {
			t.Fatalf("Shell: %v", err)
		}
		if _, err := p.ShellOut(ctx, "web", "true"); err != nil {
			t.Fatalf("ShellOut: %v", err)
		}
		if err := p.ShellStreamOut(ctx, "web", nil, io.Discard, "true"); err != nil {
			t.Fatalf("ShellStreamOut: %v", err)
		}
		if err := p.Copy(ctx, io.Discard, false, p.GuestPath("web", "/home/dev/f"), "/tmp/f"); err != nil {
			t.Fatalf("Copy: %v", err)
		}
		p.renewGuestLogin(ctx, "web", io.Discard)
		if !isRecording((*argvs)[0]) {
			t.Fatalf("the first connection did not record the key: %v", (*argvs)[0])
		}
		for i, argv := range *argvs {
			check(t, fmt.Sprintf("executed argv %d", i), argv, false)
		}
		check(t, "AttachArgv", p.AttachArgv(v), false)
		check(t, "AttachArgvControl", p.AttachArgvControl(v), false)
		check(t, "RunArgv", p.RunArgv(v, "/home/dev/x", "true"), false)
		check(t, "ForwardArgv", p.ForwardArgv(v, 8080, 3000), true)
	})

	t.Run("every provisioning session of a create", func(t *testing.T) {
		m := newPVEMock(t)
		registerBaseBuild(m, &createRecorder{})
		registerStatefulClone(m, 101)
		p := newCreateProvider(t, m)
		argvs := recordSSH(p)
		if err := p.Create(context.Background(), webConfig(), provision.CreateOptions{}, io.Discard); err != nil {
			t.Fatalf("Create: %v", err)
		}
		n := 0
		for _, argv := range *argvs {
			if argvTarget(argv) != "dev@192.168.1.101" {
				// The base VM during its template build is the one guest left
				// unpinned; it still must not receive a forwarded agent.
				if !hasPair(argv, "ForwardAgent=no") || !hasPair(argv, "ForwardX11=no") || !hasPair(argv, "ClearAllForwardings=yes") {
					t.Errorf("base build argv allows forwarding: %v", argv)
				}
				continue
			}
			n++
			check(t, "clone argv", argv, false)
		}
		if n < 3 {
			t.Fatalf("only %d connection(s) to the clone: %v", n, *argvs)
		}
	})
}
