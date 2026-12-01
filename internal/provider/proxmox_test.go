package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lullabot/sandbar/internal/baseimage"
	"github.com/lullabot/sandbar/internal/guestsh"
	"github.com/lullabot/sandbar/internal/pve"
	"github.com/lullabot/sandbar/internal/vm"
)

// --- mock PVE server ------------------------------------------------------------

// pveMock is an httptest stand-in for the Proxmox API. It records EVERY request
// path in order, which is how the tests below assert not just what an operation
// returned but which endpoints it did and did not touch — the difference between
// Get asking about one VM and Get scanning the whole cluster, and the difference
// between a readiness wait aborting on a 403 and spinning on it.
type pveMock struct {
	srv    *httptest.Server
	mu     sync.Mutex
	paths  []string
	routes map[string]http.HandlerFunc
}

func newPVEMock(t *testing.T) *pveMock {
	t.Helper()
	m := &pveMock{routes: map[string]http.HandlerFunc{}}
	m.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.paths = append(m.paths, r.URL.Path)
		h, ok := m.routes[r.URL.Path]
		m.mu.Unlock()
		if !ok {
			// Not a silent 404: an unregistered path means the code under test
			// reached for an endpoint the test did not expect, which is a
			// finding, not a fixture gap to paper over with a default body.
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = fmt.Fprintf(w, `{"data":null,"message":"unmocked path %s"}`, r.URL.Path)
			return
		}
		h(w, r)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *pveMock) host() string { return strings.TrimPrefix(m.srv.URL, "https://") }

// on registers a handler for one exact (decoded) request path.
func (m *pveMock) on(path string, h http.HandlerFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.routes["/api2/json"+path] = h
}

// data registers a 200 response wrapping body in PVE's {"data": …} envelope.
func (m *pveMock) data(path, body string) {
	m.on(path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":%s}`, body)
	})
}

// fail registers a non-2xx response, the shape every PVE error path takes.
func (m *pveMock) fail(path string, code int, message string) {
	m.on(path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"data":null,"message":%q}`, message)
	})
}

func (m *pveMock) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.paths)
}

func (m *pveMock) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.paths = nil
}

// count reports how many times a path was requested.
func (m *pveMock) count(path string) int {
	n := 0
	for _, p := range m.seen() {
		if p == "/api2/json"+path {
			n++
		}
	}
	return n
}

// sawPath reports whether a path was requested at all.
func (m *pveMock) sawPath(path string) bool { return m.count(path) > 0 }

// --- fixtures -------------------------------------------------------------------

const (
	testUPID = "UPID:pve1:0000ABCD:00000000:65000000:qmstart:100:sandbar@pve!prov:"
	// testMAC is net0's MAC as PVE renders it in the config (upper case) — the
	// guest agent reports it lower case, which is exactly why the match must be
	// case-insensitive.
	testMAC = "BC:24:11:AA:BB:CC"
)

// okTask registers a task that is already finished and succeeded, so WaitTask
// returns on its first poll without sleeping.
func (m *pveMock) okTask(upid string) {
	m.data("/nodes/pve1/tasks/"+upid+"/status", `{"status":"stopped","exitstatus":"OK"}`)
}

// newProxmoxForTest builds a provider pointed at the mock, with local state
// isolated to a temp dir (no test may touch the developer's real state) and a
// 0600 token file, so the real constructor — including its token load — is what
// is under test.
func newProxmoxForTest(t *testing.T, m *pveMock, mutate ...func(*TargetConfig)) *proxmoxProvider {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("sandbar@pve!prov=1234\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}

	cfg := TargetConfig{
		Provider:     ProxmoxProviderID,
		Host:         m.host(),
		Node:         "pve1",
		Pool:         "sandbar",
		Storage:      "local-lvm",
		Bridge:       "vmbr0",
		User:         "dev",
		IdentityPath: "/keys/id_ed25519",
		TokenFile:    tokenFile,
		Insecure:     true,
	}
	for _, f := range mutate {
		f(&cfg)
	}

	p, err := NewProxmox(cfg)
	if err != nil {
		t.Fatalf("NewProxmox: %v", err)
	}
	pp, ok := p.(*proxmoxProvider)
	if !ok {
		t.Fatalf("NewProxmox returned %T; want *proxmoxProvider", p)
	}
	return pp
}

// shortAgentPolling shrinks the readiness-wait timings for the duration of a
// test. The suite is deliberately serial (AGENTS.md), so pinning these package
// vars is safe.
func shortAgentPolling(t *testing.T, timeout time.Duration) {
	t.Helper()
	oldInterval, oldTimeout := agentPollInterval, agentWaitTimeout
	agentPollInterval, agentWaitTimeout = time.Millisecond, timeout
	t.Cleanup(func() { agentPollInterval, agentWaitTimeout = oldInterval, oldTimeout })
}

// --- construction ---------------------------------------------------------------

// TestProxmoxSatisfiesProviderInterface is the compile-time proof restated as a
// test so the acceptance criterion has a named home.
func TestProxmoxSatisfiesProviderInterface(t *testing.T) {
	var _ Provider = (*proxmoxProvider)(nil)
}

// TestProxmoxNewDoesNoNetworkIO pins the constructor's contract: BuildFleet
// constructs one provider per enabled profile on the TUI's startup path, so a
// round trip here would make launching sand as slow as the least reachable
// endpoint. Reachability is Preflight's job.
func TestProxmoxNewDoesNoNetworkIO(t *testing.T) {
	m := newPVEMock(t)
	p := newProxmoxForTest(t, m)

	if got := m.seen(); len(got) != 0 {
		t.Fatalf("NewProxmox made %d request(s): %v; want none", len(got), got)
	}
	if p.HostFiles() == nil {
		t.Error("HostFiles() = nil; want a usable handle")
	}
}

// TestProxmoxNewRejectsMissingIdentity proves the fields without which nothing
// can work fail at construction (where BuildFleet turns them into a clear
// per-profile error binding) rather than as an opaque 404 on first use.
func TestProxmoxNewRejectsMissingIdentity(t *testing.T) {
	m := newPVEMock(t)
	cases := []struct {
		name  string
		blank func(*TargetConfig)
		want  string
	}{
		{"no host", func(c *TargetConfig) { c.Host = "" }, "host"},
		{"no node", func(c *TargetConfig) { c.Node = "" }, "node"},
		{"no pool", func(c *TargetConfig) { c.Pool = "" }, "pool"},
		{"no token file", func(c *TargetConfig) { c.TokenFile = "" }, "token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			tokenFile := filepath.Join(t.TempDir(), "token")
			if err := os.WriteFile(tokenFile, []byte("tok"), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := TargetConfig{Provider: ProxmoxProviderID, Host: m.host(), Node: "pve1", Pool: "sandbar", TokenFile: tokenFile}
			tc.blank(&cfg)
			_, err := NewProxmox(cfg)
			if err == nil {
				t.Fatalf("NewProxmox with %s: want an error", tc.name)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Errorf("error = %q; want it to name the missing %s", err, tc.want)
			}
		})
	}
}

// TestProxmoxScopeMatchesProfileTarget pins the registry identity: it must equal
// profiles.Profile.proxmoxTarget's "host:node/pool" exactly, or the same pool
// would own two different sets of managed VMs depending on which code path
// derived the scope.
func TestProxmoxScopeMatchesProfileTarget(t *testing.T) {
	cfg := TargetConfig{Provider: ProxmoxProviderID, Host: "pve.example.com", Node: "pve1", Pool: "sandbar", User: "dev", Port: 22}
	got := cfg.Scope()
	if got.Provider != ProxmoxProviderID {
		t.Errorf("Scope().Provider = %q; want %q", got.Provider, ProxmoxProviderID)
	}
	if want := "pve.example.com:pve1/sandbar"; got.RemoteTarget != want {
		t.Errorf("Scope().RemoteTarget = %q; want %q", got.RemoteTarget, want)
	}
}

// TestProxmoxHostUserIsGuestLoginUser pins the interface's explicit warning:
// HostUser seeds a new VM's user, so returning the LAPTOP's user would leave the
// guest login account unprovisioned. For Proxmox the answer is the cloud-init
// ciuser this provider itself configures.
func TestProxmoxHostUserIsGuestLoginUser(t *testing.T) {
	m := newPVEMock(t)
	p := newProxmoxForTest(t, m, func(c *TargetConfig) { c.User = "sandbox" })

	if got := p.HostUser(); got != "sandbox" {
		t.Fatalf("HostUser() = %q; want the configured guest user %q", got, "sandbox")
	}
	if got := p.GuestUser(vm.VM{Name: "web"}); got != "sandbox" {
		t.Errorf("GuestUser() = %q; want %q", got, "sandbox")
	}
	if got, want := p.GuestHome(vm.VM{Name: "web"}), "/home/sandbox"; got != want {
		t.Errorf("GuestHome() = %q; want %q", got, want)
	}
}

// TestProxmoxHostResourcesReadsNodeAndConfiguredStorage pins the happy path:
// CPUs/MemBytes come from /nodes/{node}/status (cpuinfo.cpus, memory.total —
// NOT a computed total-used headroom), and disk free/total come from the
// CONFIGURED VM storage's own status endpoint, never the node's rootfs.
func TestProxmoxHostResourcesReadsNodeAndConfiguredStorage(t *testing.T) {
	m := newPVEMock(t)
	m.data("/nodes/pve1/status", `{"cpuinfo":{"cpus":8},"memory":{"total":34359738368,"used":30000000000,"free":1000000000,"available":4359738368}}`)
	m.data("/nodes/pve1/storage/local-lvm/status", `{"total":1000000000000,"avail":400000000000,"active":1,"enabled":1,"content":"images"}`)
	p := newProxmoxForTest(t, m)

	got := p.HostResources()
	want := HostResources{CPUs: 8, MemBytes: 34359738368, DiskFreeBytes: 400000000000, DiskTotalBytes: 1000000000000}
	if got != want {
		t.Fatalf("HostResources() = %+v; want %+v", got, want)
	}
}

// TestProxmoxHostResourcesInactiveStorageLeavesDiskUnknown pins the single
// most important correctness property of this method: an enabled-but-
// unreachable storage OMITS its size fields (decoding to the Go zero value),
// and that must render as "unknown" (0), never as a fabricated "0 bytes free"
// that would trip the low-capacity warning falsely.
func TestProxmoxHostResourcesInactiveStorageLeavesDiskUnknown(t *testing.T) {
	m := newPVEMock(t)
	m.data("/nodes/pve1/status", `{"cpuinfo":{"cpus":8},"memory":{"total":34359738368}}`)
	m.data("/nodes/pve1/storage/local-lvm/status", `{"active":0,"enabled":1,"content":"images"}`)
	p := newProxmoxForTest(t, m)

	got := p.HostResources()
	if got.DiskFreeBytes != 0 || got.DiskTotalBytes != 0 {
		t.Fatalf("HostResources() = %+v; want DiskFreeBytes/DiskTotalBytes 0 for an inactive storage, not a fabricated zero", got)
	}
	if got.CPUs != 8 || got.MemBytes != 34359738368 {
		t.Fatalf("HostResources() = %+v; want CPUs/MemBytes still populated from the node", got)
	}
}

// TestProxmoxHostResourcesDegradesToZeroOnAPIFailure proves the interface's
// no-error contract: a node this token cannot Sys.Audit (or an unreachable
// storage endpoint) yields zeroed stats, never a propagated error that would
// break the whole refresh — this runs on the TUI's refresh timer.
func TestProxmoxHostResourcesDegradesToZeroOnAPIFailure(t *testing.T) {
	m := newPVEMock(t)
	m.fail("/nodes/pve1/status", http.StatusForbidden, "")
	m.fail("/nodes/pve1/storage/local-lvm/status", http.StatusForbidden, "")
	p := newProxmoxForTest(t, m)

	if got := p.HostResources(); got != (HostResources{}) {
		t.Fatalf("HostResources() = %+v; want the zero value on API failure", got)
	}
}

// The Create/Recreate/Reset lifecycle is exercised in proxmoxprovision_test.go;
// they are no longer stubbed (see task 06).

// --- discovery ------------------------------------------------------------------

// clusterResources is the fixture List reads: one running and one stopped qemu
// VM in the configured pool, an LXC container in the same pool, a qemu VM in
// ANOTHER pool, and a qemu VM in the pool but on another node.
const clusterResources = `[
  {"vmid":100,"name":"web","node":"pve1","pool":"sandbar","status":"running","type":"qemu","maxmem":8589934592,"maxdisk":107374182400,"maxcpu":4},
  {"vmid":101,"name":"api","node":"pve1","pool":"sandbar","status":"stopped","type":"qemu","maxmem":4294967296,"maxdisk":53687091200,"maxcpu":2},
  {"vmid":102,"name":"ct","node":"pve1","pool":"sandbar","status":"running","type":"lxc","maxmem":1073741824},
  {"vmid":103,"name":"other","node":"pve1","pool":"tenants","status":"running","type":"qemu"},
  {"vmid":104,"name":"elsewhere","node":"pve2","pool":"sandbar","status":"running","type":"qemu"}
]`

func TestProxmoxListReturnsOnlyPoolQemuOnThisNode(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	p := newProxmoxForTest(t, m)

	vms, err := p.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	var names []string
	for _, v := range vms {
		names = append(names, v.Name)
	}
	if want := []string{"web", "api"}; !slices.Equal(names, want) {
		t.Fatalf("List() names = %v; want %v (no lxc, no other pool, no other node)", names, want)
	}

	web := vms[0]
	if web.Status != "Running" {
		t.Errorf("running VM Status = %q; want %q — the UI's status bands match this string exactly", web.Status, "Running")
	}
	if vms[1].Status != "Stopped" {
		t.Errorf("stopped VM Status = %q; want %q", vms[1].Status, "Stopped")
	}
	if web.CPUs != 4 {
		t.Errorf("CPUs = %d; want 4 from cluster/resources maxcpu", web.CPUs)
	}
	if vms[1].CPUs != 2 {
		t.Errorf("stopped VM CPUs = %d; want 2 from cluster/resources maxcpu", vms[1].CPUs)
	}
	if web.Memory != "8589934592" || web.Disk != "107374182400" {
		t.Errorf("Memory/Disk = %q/%q; want the decimal byte strings the UI humanizes", web.Memory, web.Disk)
	}
	if want := filepath.Join(p.files.LimaHome(), "web"); web.Dir != want {
		t.Errorf("Dir = %q; want the per-VM state dir %q", web.Dir, want)
	}
}

// storageContentFixture is the fixture StorageContent returns for the
// configured "local-lvm" storage: web's (VMID 100) boot disk and cloud-init
// drive, api's (VMID 101) boot disk, an ISO with no owning VMID at all (a
// shared, unattached resource), and a backup of web's disk (content "backup",
// not "images") — the two entries that must NOT be folded into any VM's
// DiskUsed.
const storageContentFixture = `[
  {"volid":"local-lvm:vm-100-disk-0","content":"images","format":"raw","size":53687091200,"vmid":100},
  {"volid":"local-lvm:vm-100-cloudinit","content":"images","format":"raw","size":4194304,"vmid":100},
  {"volid":"local-lvm:vm-101-disk-0","content":"images","format":"raw","size":10737418240,"vmid":101},
  {"volid":"local-lvm:iso/debian-12.iso","content":"iso","format":"iso","size":700000000},
  {"volid":"local-lvm:backup/vzdump-qemu-100.vma.zst","content":"backup","format":"vma.zst","size":999999999,"vmid":100}
]`

// TestProxmoxListPopulatesDiskUsedFromStorageContent is the acceptance
// criterion's mock-server test: PVE hardcodes a running QEMU guest's own
// `disk` field to 0 (status/current), so DiskUsed must come from the
// storage's content listing instead — summed per owning VMID over "images"
// content only, which is why web's DiskUsed is boot-disk + cloud-init while
// the unowned ISO and the "backup"-content entry never contribute to anyone's
// total.
func TestProxmoxListPopulatesDiskUsedFromStorageContent(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/storage/local-lvm/content", storageContentFixture)
	p := newProxmoxForTest(t, m)

	vms, err := p.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	var web, api vm.VM
	for _, v := range vms {
		switch v.Name {
		case "web":
			web = v
		case "api":
			api = v
		}
	}
	if want := "53691285504"; web.DiskUsed != want { // 53687091200 + 4194304
		t.Fatalf("web.DiskUsed = %q; want %q (boot disk + cloud-init, backup and ISO excluded)", web.DiskUsed, want)
	}
	if want := "10737418240"; api.DiskUsed != want {
		t.Fatalf("api.DiskUsed = %q; want %q", api.DiskUsed, want)
	}
	if n := m.count("/nodes/pve1/storage/local-lvm/content"); n != 1 {
		t.Errorf("storage content fetched %d times for a 2-VM listing; want exactly 1 (fetched once per List, not once per VM)", n)
	}
}

// TestProxmoxListDiskUsedUnknownWhenStorageContentFails proves a failed
// storage-content read degrades every VM's DiskUsed to "" (unknown) rather
// than failing the whole listing or fabricating a zero.
func TestProxmoxListDiskUsedUnknownWhenStorageContentFails(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.fail("/nodes/pve1/storage/local-lvm/content", http.StatusInternalServerError, "storage unavailable")
	p := newProxmoxForTest(t, m)

	vms, err := p.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, v := range vms {
		if v.DiskUsed != "" {
			t.Errorf("%s.DiskUsed = %q; want \"\" (unknown) when storage content cannot be read", v.Name, v.DiskUsed)
		}
	}
}

// TestProxmoxGetPopulatesDiskUsed proves the single-VM lookup path gets the
// same treatment as List, per the task's explicit requirement that both fill
// in DiskUsed.
func TestProxmoxGetPopulatesDiskUsed(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current",
		`{"vmid":100,"name":"web","status":"running","maxmem":8589934592,"maxdisk":107374182400,"cpus":4}`)
	m.data("/nodes/pve1/storage/local-lvm/content", storageContentFixture)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil { // warm the name->VMID index
		t.Fatalf("List: %v", err)
	}
	got, err := p.Get("web")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if want := "53691285504"; got.DiskUsed != want {
		t.Fatalf("Get(web).DiskUsed = %q; want %q", got.DiskUsed, want)
	}
}

// TestProxmoxGetUsesSingleVMEndpoint is the interface's explicit contract: Get
// must ask about ONE VM, never scan a listing. The cluster-wide endpoint is the
// thing being asserted absent.
func TestProxmoxGetUsesSingleVMEndpoint(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current",
		`{"vmid":100,"name":"web","status":"running","maxmem":8589934592,"maxdisk":107374182400,"cpus":4}`)
	p := newProxmoxForTest(t, m)

	// Warm the name->VMID index the way the board does, then watch only what
	// Get itself asks for. PVE addresses VMs by numeric id and offers no
	// lookup-by-name endpoint, so the index is the one thing a listing is
	// legitimately needed for — and it must not be re-fetched per Get.
	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	m.reset()

	got, err := p.Get("web")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name != "web" || got.Status != "Running" {
		t.Errorf("Get() = %+v; want the single-VM status of web", got)
	}
	if m.sawPath("/cluster/resources") {
		t.Errorf("Get scanned /cluster/resources; the interface forbids implementing Get over a listing (requests: %v)", m.seen())
	}
	if !m.sawPath("/nodes/pve1/qemu/100/status/current") {
		t.Errorf("Get did not use the single-VM endpoint; requests: %v", m.seen())
	}
}

// TestProxmoxGetUnknownIsErrNotFound covers both ways a VM can be unknown:
// absent from the pool entirely, and a cached id the API now 404s. Consumers
// branch on this sentinel, so a differently-shaped error silently breaks them.
func TestProxmoxGetUnknownIsErrNotFound(t *testing.T) {
	t.Run("absent from the pool", func(t *testing.T) {
		m := newPVEMock(t)
		m.data("/cluster/resources", clusterResources)
		p := newProxmoxForTest(t, m)

		_, err := p.Get("ghost")
		if !errors.Is(err, vm.ErrNotFound) {
			t.Fatalf("Get(ghost) err = %v; want vm.ErrNotFound", err)
		}
	})

	t.Run("404 from the single-VM endpoint", func(t *testing.T) {
		m := newPVEMock(t)
		m.data("/cluster/resources", clusterResources)
		m.fail("/nodes/pve1/qemu/100/status/current", http.StatusNotFound, "Configuration file 'nodes/pve1/qemu-server/100.conf' does not exist")
		p := newProxmoxForTest(t, m)

		if _, err := p.List(); err != nil {
			t.Fatalf("List: %v", err)
		}
		_, err := p.Get("web")
		if !errors.Is(err, vm.ErrNotFound) {
			t.Fatalf("Get after a 404 err = %v; want vm.ErrNotFound", err)
		}
	})
}

// TestProxmoxGetPermissionErrorIsNotMistakenForAbsence proves a 403 stays a 403.
// Reporting "no such instance" for a permission problem would send an operator
// looking for a missing VM instead of a missing privilege — and, worse, a caller
// that treats the sentinel as "safe to create" would build a duplicate.
func TestProxmoxGetPermissionErrorIsNotMistakenForAbsence(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.fail("/nodes/pve1/qemu/100/status/current", http.StatusForbidden, "")
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	_, err := p.Get("web")
	if err == nil {
		t.Fatal("Get: want an error for a 403")
	}
	if errors.Is(err, vm.ErrNotFound) {
		t.Fatalf("Get err = %v; a 403 must NOT be reported as a missing instance", err)
	}
	if !strings.Contains(err.Error(), "Forbidden") {
		t.Errorf("Get err = %q; want the 403's reason phrase, which is the only detail PVE gives", err)
	}
}

// TestProxmoxStaleVMIDIsNotActedOn is the safety property behind caching a
// name->id mapping at all: PVE hands out the LOWEST free VMID, so a deleted VM's
// id is quickly reused by an unrelated one. If a stale entry were trusted, a
// `sand delete web` could delete a stranger's VM. The provider must notice the
// id now answers to a different name and re-resolve.
func TestProxmoxStaleVMIDIsNotActedOn(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	// VMID 100 has been recycled and now belongs to "unrelated"; "web" moved to 105.
	m.data("/nodes/pve1/qemu/100/status/current", `{"vmid":100,"name":"unrelated","status":"running"}`)
	m.data("/nodes/pve1/qemu/105/status/current", `{"vmid":105,"name":"web","status":"running","maxmem":1024}`)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil { // warms web -> 100
		t.Fatalf("List: %v", err)
	}
	// The cluster now reports web at 105.
	m.data("/cluster/resources", `[{"vmid":105,"name":"web","node":"pve1","pool":"sandbar","status":"running","type":"qemu"}]`)

	got, err := p.Get("web")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name != "web" {
		t.Fatalf("Get() = %+v; want the VM actually named web", got)
	}
	if !m.sawPath("/nodes/pve1/qemu/105/status/current") {
		t.Errorf("Get did not re-resolve to the new VMID; requests: %v", m.seen())
	}
}

func TestProxmoxStatusMapsPVEStates(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/101/status/current", `{"vmid":101,"name":"api","status":"stopped"}`)
	p := newProxmoxForTest(t, m)

	got, err := p.Status("api")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if got != "Stopped" {
		t.Fatalf("Status() = %q; want %q", got, "Stopped")
	}
}

// --- guest IP discovery ---------------------------------------------------------

// agentInterfaces is the deliberately hostile fixture: `lo` first (always
// present, always carrying 127.0.0.1), then a second NIC that is UP but
// UNADDRESSED — which omits the ip-addresses key ENTIRELY rather than sending an
// empty array — then a decoy NIC holding a perfectly plausible global address on
// a MAC that is not net0's, and finally net0 itself, whose IPv6 link-local comes
// before the address actually wanted. Only a MAC match with link-local filtering
// gets this right; matching by name, or taking the first global address, picks
// the decoy.
const agentInterfaces = `{"result":[
  {"name":"lo","hardware-address":"00:00:00:00:00:00","ip-addresses":[
    {"ip-address":"127.0.0.1","ip-address-type":"ipv4","prefix":8},
    {"ip-address":"::1","ip-address-type":"ipv6","prefix":128}]},
  {"name":"eth0","hardware-address":"BC:24:11:DE:AD:00"},
  {"name":"eth1","hardware-address":"BC:24:11:DE:AD:01","ip-addresses":[
    {"ip-address":"10.9.9.9","ip-address-type":"ipv4","prefix":24}]},
  {"name":"enp6s18","hardware-address":"bc:24:11:aa:bb:cc","ip-addresses":[
    {"ip-address":"fe80::be24:11ff:feaa:bbcc","ip-address-type":"ipv6","prefix":64},
    {"ip-address":"192.168.1.50","ip-address-type":"ipv4","prefix":24}]}
]}`

func TestProxmoxGuestIPMatchesNet0MAC(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current", `{"vmid":100,"name":"web","status":"running"}`)
	m.data("/nodes/pve1/qemu/100/config",
		fmt.Sprintf(`{"name":"web","net0":"virtio=%s,bridge=vmbr0,firewall=1"}`, testMAC))
	m.data("/nodes/pve1/qemu/100/agent/network-get-interfaces", agentInterfaces)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	got, err := p.guestIP(context.Background(), "web")
	if err != nil {
		t.Fatalf("guestIP: %v", err)
	}
	if got != "192.168.1.50" {
		t.Fatalf("guestIP = %q; want 192.168.1.50 (net0's MAC, skipping lo, the unaddressed NIC, the decoy, and fe80::/10)", got)
	}
}

// TestProxmoxGuestIPIsCachedAndInvalidated proves the cache both saves round
// trips and does not outlive a power transition, which is precisely when a DHCP
// lease can change hands.
func TestProxmoxGuestIPIsCachedAndInvalidated(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current", `{"vmid":100,"name":"web","status":"running"}`)
	m.data("/nodes/pve1/qemu/100/config", fmt.Sprintf(`{"net0":"virtio=%s,bridge=vmbr0"}`, testMAC))
	m.data("/nodes/pve1/qemu/100/agent/network-get-interfaces", agentInterfaces)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	for range 3 {
		if _, err := p.guestIP(context.Background(), "web"); err != nil {
			t.Fatalf("guestIP: %v", err)
		}
	}
	if n := m.count("/nodes/pve1/qemu/100/agent/network-get-interfaces"); n != 1 {
		t.Errorf("agent queried %d times for 3 resolutions; want 1 (cached)", n)
	}

	p.invalidateGuest("web")
	if _, err := p.guestIP(context.Background(), "web"); err != nil {
		t.Fatalf("guestIP after invalidation: %v", err)
	}
	if n := m.count("/nodes/pve1/qemu/100/agent/network-get-interfaces"); n != 2 {
		t.Errorf("agent queried %d times after invalidation; want a fresh resolution", n)
	}
}

// TestProxmoxGuestIPNoUsableAddress proves an up-but-unaddressed net0 is
// reported as such, rather than falling back to some other interface's address —
// which would send every guest command to the wrong machine.
func TestProxmoxGuestIPNoUsableAddress(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current", `{"vmid":100,"name":"web","status":"running"}`)
	m.data("/nodes/pve1/qemu/100/config", fmt.Sprintf(`{"net0":"virtio=%s,bridge=vmbr0"}`, testMAC))
	// net0's own NIC is present but carries only a link-local address.
	m.data("/nodes/pve1/qemu/100/agent/network-get-interfaces", `{"result":[
	  {"name":"lo","hardware-address":"00:00:00:00:00:00","ip-addresses":[{"ip-address":"127.0.0.1","ip-address-type":"ipv4","prefix":8}]},
	  {"name":"enp6s18","hardware-address":"bc:24:11:aa:bb:cc","ip-addresses":[{"ip-address":"fe80::1","ip-address-type":"ipv6","prefix":64}]},
	  {"name":"eth9","hardware-address":"BC:24:11:DE:AD:01","ip-addresses":[{"ip-address":"10.9.9.9","ip-address-type":"ipv4","prefix":24}]}
	]}`)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	got, err := p.guestIP(context.Background(), "web")
	if err == nil {
		t.Fatalf("guestIP = %q; want an error — net0 has no routable address", got)
	}
	if !strings.Contains(err.Error(), "web") {
		t.Errorf("guestIP err = %q; want it to name the VM", err)
	}
}

// TestProxmoxGuestIPNoMatchingInterface covers the guest agent answering before
// net0 appears at all — a real state during boot.
func TestProxmoxGuestIPNoMatchingInterface(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current", `{"vmid":100,"name":"web","status":"running"}`)
	m.data("/nodes/pve1/qemu/100/config", fmt.Sprintf(`{"net0":"virtio=%s,bridge=vmbr0"}`, testMAC))
	m.data("/nodes/pve1/qemu/100/agent/network-get-interfaces", `{"result":[
	  {"name":"lo","hardware-address":"00:00:00:00:00:00","ip-addresses":[{"ip-address":"127.0.0.1","ip-address-type":"ipv4","prefix":8}]}
	]}`)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := p.guestIP(context.Background(), "web"); err == nil {
		t.Fatal("guestIP: want an error when no interface carries net0's MAC")
	}
}

// registerIPResolution wires one VM's whole address-resolution path (status,
// config with mac on net0, agent interfaces reporting ip on that mac) so the
// shared-address tests below can give each VM its own — or deliberately the
// same — lease.
func registerIPResolution(m *pveMock, vmid int, name, mac, ip string) {
	base := fmt.Sprintf("/nodes/pve1/qemu/%d", vmid)
	m.data(base+"/status/current", fmt.Sprintf(`{"vmid":%d,"name":%q,"status":"running"}`, vmid, name))
	m.data(base+"/config", fmt.Sprintf(`{"name":%q,"net0":"virtio=%s,bridge=vmbr0"}`, name, mac))
	m.data(base+"/agent/network-get-interfaces", fmt.Sprintf(`{"result":[
	  {"name":"eth0","hardware-address":%q,"ip-addresses":[{"ip-address":%q,"ip-address-type":"ipv4","prefix":24}]}
	]}`, strings.ToLower(mac), ip))
}

// TestProxmoxGuestIPRefusesASharedAddress proves the DHCP-collision guard: two
// VMs whose guest agents genuinely both claim one address (the observed result
// of clones sharing a machine-id-derived DHCP client identity) must make
// guestIP fail LOUDLY for BOTH names, naming both VMs — because a connection
// to that address reaches whichever guest last won the ARP fight, and sand
// must never stream one VM's commands (or secrets) into the other.
func TestProxmoxGuestIPRefusesASharedAddress(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	registerIPResolution(m, 100, "web", testMAC, "192.168.1.50")
	registerIPResolution(m, 101, "api", "BC:24:11:AA:BB:DD", "192.168.1.50")
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := p.guestIP(context.Background(), "web"); err != nil {
		t.Fatalf("the first VM's address resolves without a rival: %v", err)
	}
	_, err := p.guestIP(context.Background(), "api")
	if err == nil {
		t.Fatal("guestIP(api) succeeded on an address web already claims; want a refusal")
	}
	for _, want := range []string{"web", "api", "192.168.1.50", "machine-id"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the shared-address error must mention %q for the user to act on it; got:\n%v", want, err)
		}
	}

	// SYMMETRIC: the first claimant's address is exactly as ambiguous as the
	// second's, so it must now be refused too — not quietly kept working
	// against whichever guest answers.
	if _, err := p.guestIP(context.Background(), "web"); err == nil {
		t.Fatal("guestIP(web) still succeeded after the address was found to be shared")
	}
}

// TestProxmoxGuestIPSharedAddressStaleCacheRecovers proves the guard does not
// condemn on a stale cache entry: when the earlier claimant's agent now
// reports a DIFFERENT address (its lease moved), the collision was historical
// — the cache is corrected and both VMs resolve.
func TestProxmoxGuestIPSharedAddressStaleCacheRecovers(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	registerIPResolution(m, 100, "web", testMAC, "192.168.1.50")
	registerIPResolution(m, 101, "api", "BC:24:11:AA:BB:DD", "192.168.1.50")
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := p.guestIP(context.Background(), "web"); err != nil {
		t.Fatalf("guestIP(web): %v", err)
	}

	// web's lease moves on: its agent now reports .60, while the cache still
	// says .50 — the one staleness invalidateGuest's power-transition hook
	// cannot see.
	registerIPResolution(m, 100, "web", testMAC, "192.168.1.60")

	ip, err := p.guestIP(context.Background(), "api")
	if err != nil {
		t.Fatalf("guestIP(api) refused an address whose rival claim was stale: %v", err)
	}
	if ip != "192.168.1.50" {
		t.Fatalf("guestIP(api) = %q; want 192.168.1.50", ip)
	}
	// And the re-resolution corrected web's entry in passing.
	if ip, _ := p.guestIP(context.Background(), "web"); ip != "192.168.1.60" {
		t.Fatalf("guestIP(web) = %q after its lease moved; want the fresh 192.168.1.60", ip)
	}
}

// TestProxmoxGuestIPSharedAddressUnreachableClaimantIsDropped proves the guard
// treats a claimant it cannot re-verify (stopped, agent down) as not answering
// on the address: its stale entry is dropped and the resolving VM proceeds.
func TestProxmoxGuestIPSharedAddressUnreachableClaimantIsDropped(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	registerIPResolution(m, 100, "web", testMAC, "192.168.1.50")
	registerIPResolution(m, 101, "api", "BC:24:11:AA:BB:DD", "192.168.1.50")
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := p.guestIP(context.Background(), "web"); err != nil {
		t.Fatalf("guestIP(web): %v", err)
	}

	// web goes dark: its agent no longer answers (a stopped VM outside sand's
	// own power path, so nothing invalidated the cache).
	m.fail("/nodes/pve1/qemu/100/agent/network-get-interfaces", 500, "QEMU guest agent is not running")

	if _, err := p.guestIP(context.Background(), "api"); err != nil {
		t.Fatalf("guestIP(api) refused an address whose rival cannot be answering on it: %v", err)
	}
	if _, ok := p.cachedGuestIP("web"); ok {
		t.Fatal("web's unverifiable address claim should have been dropped from the cache")
	}
}

func TestProxmoxNet0MACParsing(t *testing.T) {
	cases := []struct {
		name, net0, want string
	}{
		{"model=mac form", "virtio=BC:24:11:AA:BB:CC,bridge=vmbr0,firewall=1", "bc:24:11:aa:bb:cc"},
		{"other model", "e1000=00:11:22:33:44:55,bridge=vmbr1", "00:11:22:33:44:55"},
		{"explicit macaddr", "model=virtio,macaddr=AA:BB:CC:DD:EE:FF,bridge=vmbr0", "aa:bb:cc:dd:ee:ff"},
		{"no mac", "model=virtio,bridge=vmbr0", ""},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := net0MAC(tc.net0); got != tc.want {
				t.Fatalf("net0MAC(%q) = %q; want %q", tc.net0, got, tc.want)
			}
		})
	}
}

// --- guest-agent readiness ------------------------------------------------------

// TestProxmoxAgentWait403AbortsImmediately is the canonical failure mode this
// provider must not reproduce: a readiness predicate that swallows a 403 as "not
// ready yet" hangs forever instead of reporting a permission problem. One ping,
// then out.
func TestProxmoxAgentWait403AbortsImmediately(t *testing.T) {
	shortAgentPolling(t, 10*time.Second) // long enough that a retry loop would hang the test
	m := newPVEMock(t)
	m.fail("/nodes/pve1/qemu/100/agent/ping", http.StatusForbidden, "")
	p := newProxmoxForTest(t, m)

	start := time.Now()
	err := p.waitAgent(context.Background(), 100, "web", io.Discard)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("waitAgent: want an error for a 403")
	}
	if n := m.count("/nodes/pve1/qemu/100/agent/ping"); n != 1 {
		t.Errorf("agent pinged %d times; want exactly 1 — a permission failure is PERMANENT and must never be retried", n)
	}
	if elapsed > time.Second {
		t.Errorf("waitAgent took %v; want an immediate abort", elapsed)
	}
	if !strings.Contains(err.Error(), "Forbidden") {
		t.Errorf("err = %q; want the 403's reason phrase, where PVE puts the only detail", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "permission") {
		t.Errorf("err = %q; want it to name the failure as a permission problem", err)
	}
}

// TestProxmoxAgentWaitNotConfiguredIsPermanent proves the other permanent arm: a
// VM with no guest agent configured will never become ready, so polling until
// the timeout only delays a certain failure.
func TestProxmoxAgentWaitNotConfiguredIsPermanent(t *testing.T) {
	shortAgentPolling(t, 10*time.Second)
	m := newPVEMock(t)
	m.fail("/nodes/pve1/qemu/100/agent/ping", http.StatusInternalServerError, "No QEMU guest agent configured")
	p := newProxmoxForTest(t, m)

	err := p.waitAgent(context.Background(), 100, "web", io.Discard)
	if err == nil {
		t.Fatal("waitAgent: want an error when no agent is configured")
	}
	if n := m.count("/nodes/pve1/qemu/100/agent/ping"); n != 1 {
		t.Errorf("agent pinged %d times; want exactly 1 for a permanent condition", n)
	}
	if !strings.Contains(err.Error(), "guest agent") {
		t.Errorf("err = %q; want it to name the missing guest agent", err)
	}
}

// TestProxmoxAgentWaitRetriesTransient proves the transient arms really do keep
// polling — the whole point of the wait — so a VM that is merely still booting
// is not reported as broken.
func TestProxmoxAgentWaitRetriesTransient(t *testing.T) {
	shortAgentPolling(t, 5*time.Second)
	m := newPVEMock(t)

	var mu sync.Mutex
	attempt := 0
	m.on("/nodes/pve1/qemu/100/agent/ping", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		attempt++
		n := attempt
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"data":null,"message":"VM 100 is not running"}`))
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"data":null,"message":"QEMU guest agent is not running"}`))
		case 3:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"data":null,"message":"got timeout"}`))
		default:
			_, _ = w.Write([]byte(`{"data":null}`))
		}
	})
	p := newProxmoxForTest(t, m)

	if err := p.waitAgent(context.Background(), 100, "web", io.Discard); err != nil {
		t.Fatalf("waitAgent: %v", err)
	}
	if n := m.count("/nodes/pve1/qemu/100/agent/ping"); n != 4 {
		t.Errorf("agent pinged %d times; want 4 (three transient failures then success)", n)
	}
}

// TestProxmoxAgentWaitTimesOut proves the wait is bounded and says what it was
// still waiting for.
func TestProxmoxAgentWaitTimesOut(t *testing.T) {
	shortAgentPolling(t, 50*time.Millisecond)
	m := newPVEMock(t)
	m.fail("/nodes/pve1/qemu/100/agent/ping", http.StatusInternalServerError, "QEMU guest agent is not running")
	p := newProxmoxForTest(t, m)

	err := p.waitAgent(context.Background(), 100, "web", io.Discard)
	if err == nil {
		t.Fatal("waitAgent: want a timeout error")
	}
	if !strings.Contains(err.Error(), "web") || !strings.Contains(err.Error(), "guest agent") {
		t.Errorf("err = %q; want it to name the VM and what it waited for", err)
	}
}

// --- power ----------------------------------------------------------------------

func TestProxmoxStartWaitsForTaskAndAgent(t *testing.T) {
	shortAgentPolling(t, 5*time.Second)
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/101/status/current", `{"vmid":101,"name":"api","status":"stopped"}`)
	m.on("/nodes/pve1/qemu/101/status/start", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":%q}`, testUPID)
	})
	m.okTask(testUPID)
	m.data("/nodes/pve1/qemu/101/agent/ping", `null`)
	m.data("/nodes/pve1/qemu/101/config", `{"net0":"virtio=BC:24:11:AA:BB:CC,bridge=vmbr0"}`)
	m.data("/nodes/pve1/qemu/101/agent/network-get-interfaces", agentInterfaces)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	var out bytes.Buffer
	if err := p.StartStreaming(context.Background(), "api", &out); err != nil {
		t.Fatalf("StartStreaming: %v", err)
	}
	for _, want := range []string{
		"/nodes/pve1/qemu/101/status/start",
		"/nodes/pve1/tasks/" + testUPID + "/status",
		"/nodes/pve1/qemu/101/agent/ping",
	} {
		if !m.sawPath(want) {
			t.Errorf("start did not request %s; requests: %v", want, m.seen())
		}
	}
	if out.Len() == 0 {
		t.Error("StartStreaming wrote no progress; the TUI shows this while the boot runs")
	}
	if ip, ok := p.cachedGuestIP("api"); !ok || ip != "192.168.1.50" {
		t.Errorf("cached IP after start = %q, %v; a boot must leave the address resolved (a ping alone can precede DHCP)", ip, ok)
	}
}

// TestProxmoxStartOnRunningVMIsIdempotent proves a start against an already
// running VM does not issue a doomed power call — PVE rejects it — and instead
// just confirms readiness, matching `limactl start`'s behaviour.
func TestProxmoxStartOnRunningVMIsIdempotent(t *testing.T) {
	shortAgentPolling(t, 5*time.Second)
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current", `{"vmid":100,"name":"web","status":"running"}`)
	m.data("/nodes/pve1/qemu/100/agent/ping", `null`)
	m.data("/nodes/pve1/qemu/100/config", `{"net0":"virtio=BC:24:11:AA:BB:CC,bridge=vmbr0"}`)
	m.data("/nodes/pve1/qemu/100/agent/network-get-interfaces", agentInterfaces)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	if err := p.Start("web"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if m.sawPath("/nodes/pve1/qemu/100/status/start") {
		t.Errorf("Start powered on an already-running VM; requests: %v", m.seen())
	}
}

func TestProxmoxStopShutsDownGracefully(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/qemu/100/status/current", `{"vmid":100,"name":"web","status":"running"}`)
	m.on("/nodes/pve1/qemu/100/status/shutdown", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":%q}`, testUPID)
	})
	m.okTask(testUPID)
	p := newProxmoxForTest(t, m)

	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	// Warm the IP cache so the invalidation below is observable.
	p.setGuestIP("web", "192.168.1.50")

	if err := p.Stop("web"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !m.sawPath("/nodes/pve1/qemu/100/status/shutdown") {
		t.Errorf("Stop did not issue a graceful shutdown; requests: %v", m.seen())
	}
	if _, ok := p.cachedGuestIP("web"); ok {
		t.Error("Stop left a stale IP cached; a power transition can change the lease")
	}
}

func TestProxmoxDeletePurgesAndRefusesRunningWithoutForce(t *testing.T) {
	newMock := func(t *testing.T, status string) (*pveMock, *proxmoxProvider) {
		m := newPVEMock(t)
		m.data("/cluster/resources", clusterResources)
		m.data("/nodes/pve1/qemu/100/status/current", fmt.Sprintf(`{"vmid":100,"name":"web","status":%q}`, status))
		m.on("/nodes/pve1/qemu/100/status/stop", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"data":%q}`, testUPID)
		})
		m.on("/nodes/pve1/qemu/100", func(w http.ResponseWriter, r *http.Request) {
			if got := r.URL.Query().Get("purge"); got != "1" {
				t.Errorf("delete purge = %q; want 1 so backup jobs and HA resources go too", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"data":%q}`, testUPID)
		})
		m.okTask(testUPID)
		p := newProxmoxForTest(t, m)
		if _, err := p.List(); err != nil {
			t.Fatalf("List: %v", err)
		}
		return m, p
	}

	t.Run("running without force is refused", func(t *testing.T) {
		m, p := newMock(t, "running")
		err := p.Delete("web", false)
		if err == nil {
			t.Fatal("Delete: want a refusal for a running VM without force")
		}
		if m.sawPath("/nodes/pve1/qemu/100") {
			t.Errorf("Delete issued the destructive call anyway; requests: %v", m.seen())
		}
	})

	t.Run("force stops then deletes", func(t *testing.T) {
		m, p := newMock(t, "running")
		if err := p.Delete("web", true); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if !m.sawPath("/nodes/pve1/qemu/100/status/stop") || !m.sawPath("/nodes/pve1/qemu/100") {
			t.Errorf("forced delete should stop then delete; requests: %v", m.seen())
		}
	})

	t.Run("stopped deletes directly and forgets the VM", func(t *testing.T) {
		m, p := newMock(t, "stopped")
		if err := p.Delete("web", false); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if m.sawPath("/nodes/pve1/qemu/100/status/stop") {
			t.Errorf("Delete stopped an already-stopped VM; requests: %v", m.seen())
		}
		if _, ok := p.cachedVMID("web"); ok {
			t.Error("Delete left the VMID cached; the id is now free for PVE to reuse")
		}
	})
}

// --- guest transport ------------------------------------------------------------

// recordSSH swaps the provider's ssh execution for a recorder, so the exact argv
// is the assertion target and no test ever needs a real ssh binary or a real VM
// (AGENTS.md's hard rule, extended to this transport).
func recordSSH(p *proxmoxProvider) *[][]string {
	var argvs [][]string
	p.runSSH = func(_ context.Context, argv []string, _ io.Reader, stdout, _ io.Writer) error {
		argvs = append(argvs, argv)
		fakeRecordHostKey(argv, testHostKey)
		if stdout != nil {
			_, _ = io.WriteString(stdout, "hello\n")
		}
		return nil
	}
	return &argvs
}

// withGuest builds a provider whose "web" VM is already resolved to an IP, the
// state every guest-transport call starts from.
func withGuest(t *testing.T) (*pveMock, *proxmoxProvider) {
	t.Helper()
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	p := newProxmoxForTest(t, m)
	if _, err := p.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	p.setGuestIP("web", "192.168.1.50")
	return m, p
}

func TestProxmoxShellRunsSSHToTheGuest(t *testing.T) {
	_, p := withGuest(t)
	argvs := recordSSH(p)

	var out bytes.Buffer
	if err := p.Shell(context.Background(), "web", nil, &out, "uname", "-a"); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if len(*argvs) != 1 {
		t.Fatalf("ran %d commands; want 1", len(*argvs))
	}
	argv := (*argvs)[0]
	if argv[0] != "ssh" {
		t.Fatalf("argv[0] = %q; want ssh: %v", argv[0], argv)
	}
	if !slices.Contains(argv, "dev@192.168.1.50") {
		t.Errorf("argv missing the guest target dev@192.168.1.50: %v", argv)
	}
	if !slices.Contains(argv, "/keys/id_ed25519") {
		t.Errorf("argv missing the configured identity: %v", argv)
	}
	if tail := argv[len(argv)-2:]; !slices.Equal(tail, []string{"uname", "-a"}) {
		t.Errorf("argv tail = %v; want the guest command last", tail)
	}
	if out.String() != "hello\n" {
		t.Errorf("Shell out = %q; want the command's stdout", out.String())
	}
}

func TestProxmoxShellOutReturnsStdout(t *testing.T) {
	_, p := withGuest(t)
	recordSSH(p)

	got, err := p.ShellOut(context.Background(), "web", "echo", "hi")
	if err != nil {
		t.Fatalf("ShellOut: %v", err)
	}
	if string(got) != "hello\n" {
		t.Fatalf("ShellOut = %q; want the captured stdout", got)
	}
}

// TestProxmoxShellFoldsStderrIntoTheError proves the parseable-output contract:
// stderr must never reach the caller's writer, only the error.
func TestProxmoxShellOutFoldsStderrIntoError(t *testing.T) {
	_, p := withGuest(t)
	p.runSSH = func(_ context.Context, _ []string, _ io.Reader, stdout, stderr io.Writer) error {
		_, _ = io.WriteString(stdout, "partial")
		_, _ = io.WriteString(stderr, "permission denied")
		return errors.New("exit status 1")
	}

	_, err := p.ShellOut(context.Background(), "web", "cat", "/etc/shadow")
	if err == nil {
		t.Fatal("ShellOut: want an error")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("err = %q; want the guest's stderr folded in", err)
	}
}

// TestProxmoxGuestPathAndCopy pins the endpoint round trip: GuestPath is called
// on the TUI's Update goroutine, so it must never block on the network — it
// always defers to Copy, which has a context and an error to report with, and
// which needs the VM's name, not just its address, to check its host key.
func TestProxmoxGuestPathAndCopy(t *testing.T) {
	m, p := withGuest(t)
	argvs := recordSSH(p)

	if got, want := p.GuestPath("web", "/home/dev"), "web:/home/dev"; got != want {
		t.Fatalf("GuestPath with a known IP = %q; want the deferred %q", got, want)
	}

	// An unresolved VM yields the deferred form and, crucially, no network I/O.
	m.reset()
	deferred := p.GuestPath("api", "/tmp")
	if deferred != "api:/tmp" {
		t.Fatalf("GuestPath with an unknown IP = %q; want the deferred %q", deferred, "api:/tmp")
	}
	if got := m.seen(); len(got) != 0 {
		t.Fatalf("GuestPath made %d request(s): %v; it runs on the UI goroutine and must not block", len(got), got)
	}

	// Copy resolves whichever endpoint still needs it, and passes host paths through.
	p.setGuestIP("api", "10.0.0.7")
	if err := p.Copy(context.Background(), io.Discard, true, "/local/dir", deferred); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	argv := (*argvs)[len(*argvs)-1]
	if argv[0] != "scp" {
		t.Fatalf("argv[0] = %q; want scp: %v", argv[0], argv)
	}
	if !slices.Contains(argv, "-r") {
		t.Errorf("recursive copy missing -r: %v", argv)
	}
	if tail := argv[len(argv)-2:]; !slices.Equal(tail, []string{"/local/dir", "dev@10.0.0.7:/tmp"}) {
		t.Errorf("scp endpoints = %v; want the host path and the resolved guest endpoint", tail)
	}
}

// TestProxmoxAttachArgvWrapsTheGuestTmuxExpression proves `sandbar shell` and the
// TUI's S verb get an ssh -t wrapper around the SAME guest expression Lima uses.
// The expression is compared against lima's own so a future edit to either
// cannot drift them apart — a copy that set destroy-unattached on `main` would
// silently destroy the user's work on detach.
func TestProxmoxAttachArgvWrapsTheGuestTmuxExpression(t *testing.T) {
	_, p := withGuest(t)
	t.Setenv("COLORTERM", "truecolor")

	got := p.AttachArgv(vm.VM{Name: "web"})
	if len(got) < 2 || got[0] != "ssh" || got[1] != "-t" {
		t.Fatalf("AttachArgv must start `ssh -t …`: %v", got)
	}
	idx := slices.Index(got, "dev@192.168.1.50")
	if idx < 0 {
		t.Fatalf("AttachArgv missing the guest target: %v", got)
	}
	want := guestsh.AttachArgv("truecolor")
	if tail := got[idx+1:]; len(tail) != 3 || tail[0] != want[0] || tail[1] != want[1] {
		t.Fatalf("AttachArgv tail = %v; want %v", tail, want)
	}
	// The expression is shell-quoted for the remote shell, so compare the
	// unquoted payload rather than the literal token.
	if !strings.Contains(got[len(got)-1], "destroy-unattached") {
		t.Fatalf("guest expression lost the tmux semantics: %q", got[len(got)-1])
	}
}

// TestProxmoxForwardArgv proves the Proxmox provider forwards DIRECTLY to the
// guest's own sshd — there is no Lima auto-forward to ride here at all — with
// `ssh -N -L <hostPort>:127.0.0.1:<guestPort> <ciUser>@<guestIP>`, over the
// SAME connection identity (sshHost) AttachArgv and RunArgv already use.
func TestProxmoxForwardArgv(t *testing.T) {
	_, p := withGuest(t)

	got := p.ForwardArgv(vm.VM{Name: "web"}, 8080, 3000)
	t.Logf("proxmox ForwardArgv(web, 8080, 3000) = %v", got)
	if len(got) == 0 || got[0] != "ssh" {
		t.Fatalf("ForwardArgv must start with `ssh`, got %v", got)
	}
	if !slices.Contains(got, "-N") {
		t.Fatalf("ForwardArgv missing -N (no remote command): %v", got)
	}
	idx := slices.Index(got, "-L")
	if idx < 0 || idx+1 >= len(got) || got[idx+1] != "127.0.0.1:8080:127.0.0.1:3000" {
		t.Fatalf("ForwardArgv missing `-L 127.0.0.1:8080:127.0.0.1:3000`: %v", got)
	}
	if got[len(got)-1] != "dev@192.168.1.50" {
		t.Fatalf("ForwardArgv must target the resolved guest address dev@192.168.1.50, got %v", got)
	}
	// Shared with the remote-Lima backend via SSHHost.ForwardArgv, and required
	// for the same reason: without it, losing the race for hostPort leaves a
	// live ssh with no forward attached and a readiness probe that can succeed
	// against an unrelated local service.
	if !slices.Contains(got, "ExitOnForwardFailure=yes") {
		t.Fatalf("ForwardArgv must pass -o ExitOnForwardFailure=yes so a failed local bind is fatal: %v", got)
	}
}

// TestProxmoxForwardArgvUnresolvableFailsLoudly mirrors
// TestProxmoxAttachArgvUnresolvableFailsLoudly: an unreachable guest must never
// produce an argv that could connect to something else, and nil would panic a
// caller that indexes argv[0].
func TestProxmoxForwardArgvUnresolvableFailsLoudly(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", `[]`)
	p := newProxmoxForTest(t, m)

	got := p.ForwardArgv(vm.VM{Name: "ghost"}, 8080, 3000)
	if len(got) == 0 {
		t.Fatal("ForwardArgv returned nothing; the caller indexes argv[0] and would panic")
	}
	if slices.Contains(got, "ssh") {
		t.Fatalf("ForwardArgv built an ssh command for an unresolvable guest: %v", got)
	}
	out, err := runArgvForTest(t, got)
	if err == nil {
		t.Fatalf("the fallback argv exited 0; it must fail: %v", got)
	}
	if !strings.Contains(out, "ghost") {
		t.Errorf("fallback argv output = %q; want it to name the VM", out)
	}
}

// TestProxmoxAttachArgvUnresolvableFailsLoudly proves an unreachable guest never
// produces an argv that could connect to SOMETHING ELSE. Returning `ssh …web…`
// with an unresolved name could reach an unrelated host of that name on the
// LAN, and returning nil would panic the caller, which indexes argv[0].
func TestProxmoxAttachArgvUnresolvableFailsLoudly(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", `[]`)
	p := newProxmoxForTest(t, m)

	got := p.AttachArgv(vm.VM{Name: "ghost"})
	if len(got) == 0 {
		t.Fatal("AttachArgv returned nothing; the caller indexes argv[0] and would panic")
	}
	if slices.Contains(got, "ssh") {
		t.Fatalf("AttachArgv built an ssh command for an unresolvable guest: %v", got)
	}
	out, err := runArgvForTest(t, got)
	if err == nil {
		t.Fatalf("the fallback argv exited 0; it must fail: %v", got)
	}
	if !strings.Contains(out, "ghost") {
		t.Errorf("fallback argv output = %q; want it to name the VM", out)
	}
}

// TestProxmoxImageStorageDefaultAndOverride proves image_storage falls back to
// the "local" default when unset, and is honored when set — so a block disk
// storage (the common case) gets a file-based image-staging storage for free.
func TestProxmoxImageStorageDefaultAndOverride(t *testing.T) {
	m := newPVEMock(t)

	def := newProxmoxForTest(t, m)
	if def.imageStorage != defaultImageStorage {
		t.Errorf("unset image_storage = %q; want the %q default", def.imageStorage, defaultImageStorage)
	}

	over := newProxmoxForTest(t, m, func(c *TargetConfig) { c.ImageStorage = "nfs-images" })
	if over.imageStorage != "nfs-images" {
		t.Errorf("image_storage override = %q; want %q", over.imageStorage, "nfs-images")
	}
}

// TestProxmoxBaseImageDefaultAndOverride proves base_image defaults to the
// built-in Debian image and is honored when set, with the import filename
// derived from the URL (query/fragment stripped).
func TestProxmoxBaseImageDefaultAndOverride(t *testing.T) {
	m := newPVEMock(t)

	def := newProxmoxForTest(t, m)
	image, err := baseimage.PinnedManifest.ForArch("amd64")
	if err != nil {
		t.Fatal(err)
	}
	ext := filepath.Ext(image.Filename)
	wantFile := strings.TrimSuffix(image.Filename, ext) + "-" + baseimage.PinnedManifest.Version + ext
	if def.imageURL != image.URL || def.imageFile != wantFile {
		t.Errorf("unset base_image = (%q, %q); want the built-in default (%q, %q)",
			def.imageURL, def.imageFile, image.URL, wantFile)
	}
	if def.baseImageSHA256 != image.SHA256 {
		t.Errorf("default image checksum = %q; want the pinned %q", def.baseImageSHA256, image.SHA256)
	}

	const url = "https://example.test/golden/sandbar-base.qcow2?sig=abc"
	over := newProxmoxForTest(t, m, func(c *TargetConfig) { c.BaseImage = url })
	if over.imageURL != url {
		t.Errorf("base_image URL = %q; want the override %q", over.imageURL, url)
	}
	if over.imageFile != "sandbar-base.qcow2" {
		t.Errorf("derived filename = %q; want %q (query stripped)", over.imageFile, "sandbar-base.qcow2")
	}
	if over.baseImageSHA256 != "" {
		t.Errorf("custom base_image must carry no pinned checksum, got %q", over.baseImageSHA256)
	}
}

// TestProxmoxExpandsTildeInIdentityPath proves a leading ~ in identity_path is
// resolved to the home directory — sand execs ssh and reads the .pub with no
// shell, so a literal "~" would open a nonexistent path.
func TestProxmoxExpandsTildeInIdentityPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := newPVEMock(t)

	p := newProxmoxForTest(t, m, func(c *TargetConfig) { c.IdentityPath = "~/.ssh/id_ed25519" })
	want := filepath.Join(home, ".ssh", "id_ed25519")
	if p.identityPath != want {
		t.Errorf("identityPath = %q; want the ~ expanded to %q", p.identityPath, want)
	}
}

// --- preflight ------------------------------------------------------------------

// stubPublicKey makes readPublicKey succeed without a real key pair on disk —
// the same seam stubProvisioning uses, exposed for the preflight tests, which
// build a provider directly (newProxmoxForTest) without the create-path stubs.
func stubPublicKey(t *testing.T) {
	t.Helper()
	old := readPublicKey
	readPublicKey = func(string) (string, error) { return "ssh-ed25519 AAAAtest sand@test", nil }
	t.Cleanup(func() { readPublicKey = old })
}

// preflightHappyPath registers every endpoint a good preflight touches.
func preflightHappyPath(m *pveMock) {
	m.data("/nodes/pve1/status", `{"pveversion":"pve-manager/9.0.4/abcdef","cpuinfo":{"cpus":16}}`)
	m.data("/pools", `[{"poolid":"sandbar"},{"poolid":"other"}]`)
	m.data("/nodes/pve1/storage/local-lvm/status", `{"total":1000,"avail":900,"active":1,"enabled":1,"content":"images,rootdir"}`)
	// The image storage (the "local" default) must accept content=import for the
	// cloud-image download — a separate check from the disk storage's "images".
	m.data("/nodes/pve1/storage/local/status", `{"total":500,"avail":400,"active":1,"enabled":1,"content":"iso,vztmpl,import,backup"}`)
}

func TestProxmoxPreflightHappyPath(t *testing.T) {
	stubPublicKey(t)
	m := newPVEMock(t)
	preflightHappyPath(m)
	p := newProxmoxForTest(t, m)

	if err := p.Preflight(); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
}

// TestProxmoxPreflightRequiresIdentityPath proves Preflight fails FAST — before
// any API call — when the profile has no identity_path, since cloud-init would
// have no public key to install for the guest login user.
func TestProxmoxPreflightRequiresIdentityPath(t *testing.T) {
	m := newPVEMock(t) // no routes registered: the check must fail before touching the API
	p := newProxmoxForTest(t, m, func(c *TargetConfig) { c.IdentityPath = "" })

	err := p.Preflight()
	if err == nil {
		t.Fatal("Preflight: want an error when identity_path is unset")
	}
	if !strings.Contains(err.Error(), "identity_path") {
		t.Errorf("Preflight error = %q; want it to name identity_path", err)
	}
	if len(m.seen()) != 0 {
		t.Errorf("Preflight hit the API before checking identity_path; requests: %v", m.seen())
	}
}

func TestProxmoxPreflightNamesTheSpecificFailure(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*pveMock)
		want  []string
	}{
		{
			name: "token rejected",
			setup: func(m *pveMock) {
				preflightHappyPath(m)
				m.fail("/nodes/pve1/status", http.StatusUnauthorized, "")
			},
			want: []string{"token"},
		},
		{
			name: "node unknown",
			setup: func(m *pveMock) {
				preflightHappyPath(m)
				m.fail("/nodes/pve1/status", http.StatusNotFound, "no such node")
			},
			want: []string{"node", "pve1"},
		},
		{
			name: "version too old",
			setup: func(m *pveMock) {
				preflightHappyPath(m)
				// Even the latest 8.x is now too old — the floor is PVE 9.0.
				m.data("/nodes/pve1/status", `{"pveversion":"pve-manager/8.4.1/aaaa"}`)
			},
			want: []string{"9.0", "8.4.1"},
		},
		{
			name: "pool missing",
			setup: func(m *pveMock) {
				preflightHappyPath(m)
				m.data("/pools", `[{"poolid":"other"}]`)
			},
			want: []string{"sandbar", "pool"},
		},
		{
			name: "storage missing",
			setup: func(m *pveMock) {
				preflightHappyPath(m)
				m.fail("/nodes/pve1/storage/local-lvm/status", http.StatusInternalServerError, "storage 'local-lvm' does not exist")
			},
			want: []string{"local-lvm", "storage"},
		},
		{
			name: "storage without images content",
			setup: func(m *pveMock) {
				preflightHappyPath(m)
				m.data("/nodes/pve1/storage/local-lvm/status", `{"total":10,"avail":9,"active":1,"enabled":1,"content":"iso,vztmpl"}`)
			},
			want: []string{"local-lvm", "images"},
		},
		{
			name: "image storage without import content",
			setup: func(m *pveMock) {
				preflightHappyPath(m)
				// The disk storage is fine; the image storage ("local") lacks import,
				// which is what the cloud-image download needs.
				m.data("/nodes/pve1/storage/local/status", `{"total":10,"avail":9,"active":1,"enabled":1,"content":"iso,vztmpl"}`)
			},
			want: []string{"local", "import", "image_storage"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubPublicKey(t) // these cases exercise failures PAST the identity check
			m := newPVEMock(t)
			tc.setup(m)
			p := newProxmoxForTest(t, m)

			err := p.Preflight()
			if err == nil {
				t.Fatalf("Preflight: want an error for %s", tc.name)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Preflight error = %q; want it to name %q", err, want)
				}
			}
		})
	}
}

// TestProxmoxPreflightToleratesAnUnparseableVersion proves a version string this
// code cannot read is not treated as evidence of an old one: PVE has changed the
// format before, and locking a working host out over a cosmetic change would be
// worse than skipping a check the other failures already cover.
func TestProxmoxPreflightToleratesAnUnparseableVersion(t *testing.T) {
	stubPublicKey(t)
	m := newPVEMock(t)
	preflightHappyPath(m)
	m.data("/nodes/pve1/status", `{"pveversion":"something-unexpected"}`)
	p := newProxmoxForTest(t, m)

	if err := p.Preflight(); err != nil {
		t.Fatalf("Preflight with an unreadable version = %v; want it tolerated", err)
	}
}

func TestPVEVersionAtLeast(t *testing.T) {
	cases := []struct {
		in         string
		major, min int
		want, ok   bool
	}{
		{"pve-manager/9.2.4/abcdef", 9, 0, true, true},
		{"pve-manager/9.0.0/abcdef", 9, 0, true, true},
		{"pve-manager/8.4.1/abcdef", 9, 0, false, true},
		{"pve-manager/10.0.0/abcdef", 9, 0, true, true},
		{"pve-manager/7.4.17/abcdef", 9, 0, false, true},
		{"9.0.4", 9, 0, true, true},
		{"garbage", 9, 0, false, false},
		{"", 9, 0, false, false},
	}
	for _, tc := range cases {
		got, ok := pveVersionAtLeast(tc.in, tc.major, tc.min)
		if got != tc.want || ok != tc.ok {
			t.Errorf("pveVersionAtLeast(%q, %d, %d) = (%v, %v); want (%v, %v)", tc.in, tc.major, tc.min, got, ok, tc.want, tc.ok)
		}
	}
}

// runArgvForTest runs an argv and returns its combined output. Used only for the
// deliberately-failing fallback attach command, which must be a real executable
// that exits non-zero with a readable message.
func runArgvForTest(t *testing.T, argv []string) (string, error) {
	t.Helper()
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	return string(out), err
}

// TestProxmoxPreflightSingleStorageMustAcceptBothContentTypes covers the
// profile that points disk storage and image storage at the SAME storage. That
// configuration takes a different branch — one status lookup, two content
// requirements — and the check it must not skip is "import": a storage accepting
// "images" but not "import" passes the disk check and then rejects the cloud
// image download with a 500 minutes into the first base build, which is exactly
// the failure Preflight exists to move forward.
func TestProxmoxPreflightSingleStorageMustAcceptBothContentTypes(t *testing.T) {
	sameStorage := func(cfg *TargetConfig) { cfg.ImageStorage = cfg.Storage }

	t.Run("accepts both", func(t *testing.T) {
		stubPublicKey(t)
		m := newPVEMock(t)
		preflightHappyPath(m)
		m.data("/nodes/pve1/storage/local-lvm/status", `{"total":1000,"avail":900,"active":1,"enabled":1,"content":"images,import"}`)
		p := newProxmoxForTest(t, m, sameStorage)

		if err := p.Preflight(); err != nil {
			t.Fatalf("Preflight: %v", err)
		}
		if m.sawPath("/nodes/pve1/storage/local/status") {
			t.Error("looked up the default image storage even though the profile names one storage for both")
		}
	})

	t.Run("images but not import", func(t *testing.T) {
		stubPublicKey(t)
		m := newPVEMock(t)
		preflightHappyPath(m) // local-lvm accepts "images,rootdir" — no import
		p := newProxmoxForTest(t, m, sameStorage)

		err := p.Preflight()
		if err == nil {
			t.Fatal("Preflight: expected the missing \"import\" content type to be caught")
		}
		if !strings.Contains(err.Error(), "image_storage") {
			t.Errorf("err = %q; want it to point at the setting that fixes this", err)
		}
	})
}

// TestProxmoxPreflightReportsEachStageFailure walks the checks Preflight makes
// after the token is accepted. Each produces its own advice, and the value of
// this method is entirely in that specificity — a generic "preflight failed"
// would leave an operator with the same opaque mid-create 403 the method exists
// to replace.
func TestProxmoxPreflightReportsEachStageFailure(t *testing.T) {
	t.Run("API unreachable", func(t *testing.T) {
		stubPublicKey(t)
		m := newPVEMock(t)
		// Neither a 401/403 (a token problem) nor a 404 (a node-name problem):
		// this arm must name the endpoint rather than mis-attributing the cause.
		m.fail("/nodes/pve1/status", http.StatusBadGateway, "proxy error")
		p := newProxmoxForTest(t, m)

		err := p.Preflight()
		if err == nil {
			t.Fatal("Preflight: expected an error")
		}
		if !strings.Contains(err.Error(), "cannot reach") {
			t.Errorf("err = %q; want it phrased as a reachability problem", err)
		}
	})

	t.Run("pool listing fails", func(t *testing.T) {
		stubPublicKey(t)
		m := newPVEMock(t)
		preflightHappyPath(m)
		m.fail("/pools", http.StatusInternalServerError, "boom")
		p := newProxmoxForTest(t, m)

		err := p.Preflight()
		if err == nil {
			t.Fatal("Preflight: expected an error")
		}
		if !strings.Contains(err.Error(), "resource pools") {
			t.Errorf("err = %q; want it to say the pool listing is what failed", err)
		}
	})

	t.Run("no storage configured", func(t *testing.T) {
		stubPublicKey(t)
		m := newPVEMock(t)
		preflightHappyPath(m)
		p := newProxmoxForTest(t, m, func(cfg *TargetConfig) { cfg.Storage = "" })

		err := p.Preflight()
		if err == nil {
			t.Fatal("Preflight: expected a profile with no storage to be rejected")
		}
		if !strings.Contains(err.Error(), "storage") {
			t.Errorf("err = %q; want it to name the missing setting", err)
		}
	})

	t.Run("image storage does not exist", func(t *testing.T) {
		stubPublicKey(t)
		m := newPVEMock(t)
		preflightHappyPath(m)
		m.fail("/nodes/pve1/storage/local/status", http.StatusNotFound, "storage 'local' does not exist")
		p := newProxmoxForTest(t, m)

		err := p.Preflight()
		if err == nil {
			t.Fatal("Preflight: expected an unusable image storage to be caught")
		}
		if !strings.Contains(err.Error(), "image storage") {
			t.Errorf("err = %q; want it to distinguish the image storage from the disk storage", err)
		}
	})
}

// TestPVEVersionAtLeastRejectsNonNumericComponents completes the parse
// classification: a version with the right SHAPE but non-numeric components must
// report "unparseable" (which Preflight tolerates), never "older than required"
// (which locks the host out). The distinction is the whole reason the function
// returns two bools.
func TestPVEVersionAtLeastRejectsNonNumericComponents(t *testing.T) {
	for _, in := range []string{"nine.zero.four", "pve-manager/x.y/abcdef", "9.x"} {
		atLeast, parsed := pveVersionAtLeast(in, 9, 0)
		if parsed {
			t.Errorf("pveVersionAtLeast(%q) reported the version as parsed; want unparseable", in)
		}
		if atLeast {
			t.Errorf("pveVersionAtLeast(%q) = true; an unparseable version must never satisfy the minimum", in)
		}
	}
}

// TestIsMACAddressRejectsMisplacedSeparators pins the hand-rolled parser's
// positional rules. It decides which guest interface is net0, so anything it
// wrongly accepts becomes a MAC that matches no interface (a create that hangs
// waiting for an address) — and the separator positions are the part a
// hex-only check would miss.
func TestIsMACAddressRejectsMisplacedSeparators(t *testing.T) {
	cases := map[string]bool{
		"BC:24:11:AA:BB:CC": true,
		"bc:24:11:aa:bb:cc": true,
		"BC-24-11-AA-BB-CC": false, // right length, wrong separator
		"BC:24:11:AA:BBCC:": false, // right length, separators misplaced
		"BC:24:11:AA:BB:CG": false, // not hex
		"BC:24:11:AA:BB:C":  false, // too short
		"":                  false,
	}
	for in, want := range cases {
		if got := isMACAddress(in); got != want {
			t.Errorf("isMACAddress(%q) = %v; want %v", in, got, want)
		}
	}
}

// TestFirstRoutablePrefersIPv4AndSkipsUnusableAddresses pins the address choice
// made for every guest ssh. The link-local cases are the load-bearing ones: a
// guest whose DHCP has not answered assigns itself 169.254/16 (or fe80::/10),
// which looks like an address and routes nowhere — accepting it turns "still
// booting" into a connection that fails much later, with a worse error.
func TestFirstRoutablePrefersIPv4AndSkipsUnusableAddresses(t *testing.T) {
	addr := func(ips ...string) []pve.IPAddress {
		out := make([]pve.IPAddress, 0, len(ips))
		for _, ip := range ips {
			out = append(out, pve.IPAddress{IPAddress: ip})
		}
		return out
	}

	cases := []struct {
		name string
		in   []pve.IPAddress
		want string
	}{
		{"ipv4 wins over an earlier ipv6", addr("2001:db8::1", "10.0.0.5"), "10.0.0.5"},
		{"ipv6 only", addr("2001:db8::1"), "2001:db8::1"},
		{"first ipv6 wins", addr("2001:db8::1", "2001:db8::2"), "2001:db8::1"},
		{"4-in-6 counts as ipv4", addr("::ffff:10.0.0.5"), "10.0.0.5"},
		{"unparseable entries are skipped", addr("not-an-ip", "10.0.0.5"), "10.0.0.5"},
		{"dhcp never answered", addr("169.254.3.4", "fe80::1"), ""},
		{"loopback only", addr("127.0.0.1", "::1"), ""},
		{"nothing at all", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := firstRoutable(tc.in); got != tc.want {
				t.Errorf("firstRoutable(%v) = %q; want %q", tc.in, got, tc.want)
			}
		})
	}
}

// Every VM's architecture comes from the NODE's current-kernel.machine, cached
// after one read: PVE has no per-VM arch for a QEMU guest (its `arch` config key
// is container-only) and a guest runs the architecture of the node hosting it. A
// board with an empty arch badge was the symptom — the field was simply never
// populated for this backend.
func TestProxmoxListPopulatesArchFromTheNodeAndCachesIt(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/storage/local-lvm/content", storageContentFixture)
	m.data("/nodes/pve1/status", `{"cpuinfo":{"cpus":8},"current-kernel":{"sysname":"Linux","release":"6.14.0-2-pve","machine":"x86_64"}}`)
	p := newProxmoxForTest(t, m)

	vms, err := p.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(vms) == 0 {
		t.Fatal("no VMs listed")
	}
	for _, v := range vms {
		if v.Arch != "x86_64" {
			t.Fatalf("%s.Arch = %q, want the node's x86_64", v.Name, v.Arch)
		}
	}

	// A node's architecture cannot change under it, so a second listing must
	// not pay for another read.
	if _, err := p.List(); err != nil {
		t.Fatalf("second List: %v", err)
	}
	if n := m.count("/nodes/pve1/status"); n != 1 {
		t.Errorf("node status fetched %d times across two listings; want 1 (cached)", n)
	}
}

// A token that cannot read the node leaves the architecture UNKNOWN — never a
// guess, and never a failed listing. The tile renders unknown as an absence
// (internal/ui's tileBadges), which is why "" is the honest value here.
func TestProxmoxListArchUnknownWhenTheNodeCannotBeRead(t *testing.T) {
	m := newPVEMock(t)
	m.data("/cluster/resources", clusterResources)
	m.data("/nodes/pve1/storage/local-lvm/content", storageContentFixture)
	m.fail("/nodes/pve1/status", http.StatusForbidden, "")
	p := newProxmoxForTest(t, m)

	vms, err := p.List()
	if err != nil {
		t.Fatalf("List must survive an unreadable node: %v", err)
	}
	for _, v := range vms {
		if v.Arch != "" {
			t.Fatalf("%s.Arch = %q, want \"\" (unknown) when the node status is refused", v.Name, v.Arch)
		}
	}
}

// TestExecSSHTreatsAHeldPipeSuccessAsSuccess pins the fix for a field failure:
// the base build's dependency install — the FIRST ssh into the fresh guest,
// and therefore the connection that becomes the ControlPersist mux master —
// succeeded after ten minutes of apt and was then reported "Failed: … exec:
// WaitDelay expired before I/O complete", because on some OpenSSH builds the
// forked master inherits and holds the stderr pipe past WaitDelay. Go returns
// exec.ErrWaitDelay only IN PLACE OF a nil error, so mapping it to success can
// never mask a real failure — which the second half proves against a child
// that fails with the same pipe-holder behind it.
func TestExecSSHTreatsAHeldPipeSuccessAsSuccess(t *testing.T) {
	var out bytes.Buffer
	err := execSSH(context.Background(), []string{"sh", "-c", "(sleep 5 &); echo done"}, nil, &out, &out)
	if err != nil {
		t.Fatalf("execSSH reported %v for a command that exited 0; a lingering pipe-holder (the ControlPersist master) is not the command's failure", err)
	}
	if !strings.Contains(out.String(), "done") {
		t.Fatalf("execSSH output %q lost the command's own output", out.String())
	}

	err = execSSH(context.Background(), []string{"sh", "-c", "(sleep 5 &); exit 7"}, nil, &out, &out)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 7 {
		t.Fatalf("execSSH error = %v; want the child's own exit status 7 — the held-pipe mapping must never mask a real failure", err)
	}
}

func TestProxmoxIndexOwnsSnapshot(t *testing.T) {
	p := &proxmoxProvider{ips: map[string]string{"removed": "192.0.2.1"}}
	snapshot := map[string]int{"web": 101}
	p.setIndex(snapshot)
	p.setVMID("api", 102)
	if _, ok := snapshot["api"]; ok {
		t.Fatal("cache write mutated caller's listing snapshot")
	}
	snapshot["web"] = 999
	if got, _ := p.cachedVMID("web"); got != 101 {
		t.Fatalf("caller mutated cache: VMID = %d", got)
	}
	if _, ok := p.cachedGuestIP("removed"); ok {
		t.Fatal("stale address survived listing refresh")
	}
}
