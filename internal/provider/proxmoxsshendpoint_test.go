package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

// A pinned, running VM gets an entry that checks the recorded host key
// strictly, under the same alias sandbar's own connections use, so an ssh run
// from the workstation refuses the same impostor sandbar would.
func TestProxmoxSSHEndpointPinnedVMIsStrict(t *testing.T) {
	_, p, _, argvs := pinnedWeb(t, testHostKey, "192.0.2.10")

	ep, ok, err := p.SSHEndpoint(context.Background(), vm.VM{Name: "web", Status: "Running"})
	if err != nil || !ok {
		t.Fatalf("SSHEndpoint = ok %v, err %v; want an entry", ok, err)
	}
	if ep.VM != "web" || ep.HostName != "192.0.2.10" || ep.User != "dev" || ep.Port != 0 {
		t.Errorf("endpoint = %+v; want web at 192.0.2.10 as dev on the default port", ep)
	}
	if ep.IdentityFile != "/keys/id_ed25519" {
		t.Errorf("IdentityFile = %q; want the profile's key", ep.IdentityFile)
	}
	if !ep.StrictHostKeyChecking || ep.HostKeyAlias != "sandbar-vm-web" {
		t.Errorf("host-key posture = strict %v, alias %q; want strict under sandbar-vm-web", ep.StrictHostKeyChecking, ep.HostKeyAlias)
	}
	if !filepath.IsAbs(ep.KnownHostsFile) {
		t.Fatalf("KnownHostsFile %q is not absolute", ep.KnownHostsFile)
	}
	data, err := os.ReadFile(ep.KnownHostsFile)
	if err != nil {
		t.Fatalf("reading known_hosts: %v", err)
	}
	if want := "sandbar-vm-web " + testHostKey; !strings.Contains(string(data), want) {
		t.Errorf("known_hosts = %q; want a line %q", data, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("SSHEndpoint ran ssh: %v", *argvs)
	}
	// The managed file's writer must accept it as it stands, once the
	// caller has filled in the profile.
	ep.ProfileID, ep.ProfileName = "pve", "pve"
	res, err := sshconfig.File{Path: filepath.Join(t.TempDir(), "config")}.Upsert(ep)
	if err != nil || len(res.Rejected) != 0 {
		t.Errorf("sshconfig rejected the endpoint: %v %+v", err, res.Rejected)
	}
}

// A managed VM whose marker predates pinning gets no entry. Writing one would
// mean either an unchecked entry (the guest-agent address authenticates
// nothing) or recording a pin from here, which is a connection; neither
// happens, and the marker is left as it was.
func TestProxmoxSSHEndpointUnpinnedVMHasNoEntry(t *testing.T) {
	_, p, cfg, argvs := pinnedWeb(t, "", "192.0.2.10")

	_, ok, err := p.SSHEndpoint(context.Background(), vm.VM{Name: "web", Status: "Running"})
	if err != nil || ok {
		t.Fatalf("SSHEndpoint = ok %v, err %v; want no entry and no error", ok, err)
	}
	if len(*argvs) != 0 {
		t.Errorf("SSHEndpoint ran ssh (a pin attempt): %v", *argvs)
	}
	if keys := cfg.marker(t).HostKeys; keys != "" {
		t.Errorf("marker gained host keys %q; SSHEndpoint must not pin", keys)
	}
}

// A stopped VM gets no entry, and asking costs the node nothing.
func TestProxmoxSSHEndpointStoppedVMHasNoEntry(t *testing.T) {
	m, p, _, argvs := pinnedWeb(t, testHostKey, "192.0.2.10")
	m.reset()

	_, ok, err := p.SSHEndpoint(context.Background(), vm.VM{Name: "web", Status: "Stopped"})
	if err != nil || ok {
		t.Fatalf("SSHEndpoint = ok %v, err %v; want no entry and no error", ok, err)
	}
	if got := m.seen(); len(got) != 0 {
		t.Errorf("a stopped VM's endpoint requested %v", got)
	}
	if len(*argvs) != 0 {
		t.Errorf("SSHEndpoint ran ssh: %v", *argvs)
	}
}

// A guest agent that cannot answer yet is "no entry", not an error that would
// fail the whole file write for every other VM. Asked again on the polling
// path, the endpoint honours the agent backoff and costs the node nothing.
func TestProxmoxSSHEndpointAgentFailureIsNoEntry(t *testing.T) {
	m, p, _, argvs := pinnedWeb(t, testHostKey, "192.0.2.10")
	m.fail("/nodes/pve1/qemu/100/agent/network-get-interfaces", 500, "QEMU guest agent is not running")
	running := vm.VM{Name: "web", Status: "Running"}

	_, ok, err := p.SSHEndpoint(AsPoll(context.Background()), running)
	if err != nil || ok {
		t.Fatalf("SSHEndpoint with a failing agent = ok %v, err %v; want no entry and no error", ok, err)
	}
	m.reset()
	if _, ok, err := p.SSHEndpoint(AsPoll(context.Background()), running); err != nil || ok {
		t.Fatalf("SSHEndpoint during agent backoff = ok %v, err %v; want no entry and no error", ok, err)
	}
	for _, path := range m.seen() {
		if strings.Contains(path, "/agent/") {
			t.Errorf("a polling SSHEndpoint asked the agent during its backoff: %s", path)
		}
	}
	if len(*argvs) != 0 {
		t.Errorf("SSHEndpoint ran ssh: %v", *argvs)
	}
}

// Writing the ssh config for a whole fleet whose addresses are already cached
// costs the node no requests at all, whatever the fleet size: the endpoint
// reads the address and pin cache, never the API.
func TestProxmoxSSHEndpointCostDoesNotGrowWithFleetSize(t *testing.T) {
	for _, n := range []int{1, 22, 60} {
		m := fleetMock(t, n)
		pv := NewProvenance(webConfig(), false)
		pv.HostKeys = testHostKey
		for i := range n {
			vmid := 100 + i
			serveConfig(m, vmid, map[string]string{
				"name":        fmt.Sprintf("vm%d", i),
				"net0":        "virtio=" + testMAC + ",bridge=vmbr0",
				"tags":        "sandbar",
				"description": markerDescription(pv),
			})
			m.data(fmt.Sprintf("/nodes/pve1/qemu/%d/status/current", vmid), fmt.Sprintf(`{"vmid":%d,"name":"vm%d","status":"running"}`, vmid, i))
			reportAddress(m, vmid, fmt.Sprintf("10.0.%d.%d", i/200, i%200+1))
		}
		p := newProxmoxForTest(t, m)
		vms, err := p.List()
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		// Cold pass: resolves (and caches) each address once.
		for _, v := range vms {
			if _, ok, err := p.SSHEndpoint(context.Background(), v); err != nil || !ok {
				t.Fatalf("n=%d: cold SSHEndpoint(%s) = ok %v, err %v", n, v.Name, ok, err)
			}
		}
		m.reset()
		for range 3 {
			for _, v := range vms {
				if _, ok, err := p.SSHEndpoint(AsPoll(context.Background()), v); err != nil || !ok {
					t.Fatalf("n=%d: SSHEndpoint(%s) = ok %v, err %v", n, v.Name, ok, err)
				}
			}
		}
		if got := m.seen(); len(got) != 0 {
			t.Errorf("n=%d: endpoints for a cached fleet requested %d paths (%v); want none", n, len(got), got[:min(len(got), 5)])
		}
	}
}
