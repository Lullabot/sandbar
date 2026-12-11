package ui

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

// sshTestProvider is a backend with both capabilities the reconcile needs:
// markers (which VMs are managed) and workstation ssh endpoints. A double
// missing either would make the reconcile skip itself, and every assertion
// below would pass without the write ever happening.
type sshTestProvider struct {
	*providerfake.WithSSHEndpoint
	markers map[string]provider.Provenance
}

func (p sshTestProvider) Provenance(context.Context) (map[string]provider.Provenance, error) {
	return p.markers, nil
}
func (p sshTestProvider) ProvenanceOf(_ context.Context, name string) (provider.Provenance, bool, error) {
	v, ok := p.markers[name]
	return v, ok, nil
}
func (p sshTestProvider) MarkManaged(context.Context, string, provider.Provenance) error { return nil }
func (p sshTestProvider) Unmark(context.Context, string) error                           { return nil }

// newSSHTestProvider lists whatever *listed holds (or fails with *listErr),
// with every listed VM managed, and reports an endpoint for a running VM the
// way the local Lima backend does.
func newSSHTestProvider(listed *[]vm.VM, listErr *error) sshTestProvider {
	fake := &providerfake.Provider{ListFunc: func() ([]vm.VM, error) {
		if *listErr != nil {
			return nil, *listErr
		}
		return *listed, nil
	}}
	return sshTestProvider{
		WithSSHEndpoint: &providerfake.WithSSHEndpoint{
			Provider: fake,
			SSHEndpointFunc: func(ctx context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
				if v.Status != "Running" {
					return sshconfig.Endpoint{}, false, nil
				}
				return sshconfig.Endpoint{
					VM: v.Name, HostName: "127.0.0.1", Port: 60022, User: "tester",
					IdentityFile: "/home/tester/.lima/_config/user", KnownHostsFile: "/dev/null",
				}, true, nil
			},
		},
		markers: map[string]provider.Provenance{
			"web": provider.NewProvenance(vm.CreateConfig{Name: "web", BaseName: "sandbar-base"}, false),
		},
	}
}

// refreshOnce runs the member's real refresh command and feeds its result
// through Update, as the Bubble Tea runtime does.
func refreshOnce(t *testing.T, m model) model {
	t.Helper()
	mem := m.members[0]
	next, _ := m.Update(refreshCmd(mem.scope, mem.profile, mem.prov, mem.hostFiles, false)())
	got, ok := next.(model)
	if !ok {
		t.Fatal("Update did not return a model")
	}
	return got
}

func sshConfigText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(sshconfig.Path())
	if err != nil {
		t.Fatalf("read managed ssh config: %v", err)
	}
	return string(b)
}

// seedOtherProfile writes an entry owned by a second profile, standing in for
// another member (or another sandbar process) this refresh has no view of.
func seedOtherProfile(t *testing.T) {
	t.Helper()
	other := sshconfig.Endpoint{
		VM: "api", ProfileID: "remote-1", ProfileName: "Work",
		HostName: "10.0.0.7", User: "tester", IdentityFile: "/home/tester/.ssh/id_ed25519",
		KnownHostsFile: "/home/tester/.local/state/sandbar/known_hosts/ab12",
		HostKeyAlias:   "sandbar-vm-api", StrictHostKeyChecking: true,
	}
	if _, err := (sshconfig.File{Path: sshconfig.Path()}).Upsert(other); err != nil {
		t.Fatal(err)
	}
}

// TestRefreshKeepsSSHConfigInStep is the TUI's reconcile end to end, read
// back from the file on disk: a running managed VM gains its sb-<name> block
// on a refresh, and loses it on the refresh after it stops (out of band, or
// from the board). Another profile's entry survives both writes, because a
// refresh replaces only its own profile's entries.
func TestRefreshKeepsSSHConfigInStep(t *testing.T) {
	m := newTestModel(t)
	seedOtherProfile(t)
	listed := []vm.VM{{Name: "web", Status: "Running"}}
	var listErr error
	m.members[0].prov = newSSHTestProvider(&listed, &listErr)

	m = refreshOnce(t, m)
	got := sshConfigText(t)
	if !strings.Contains(got, "Host sb-web\n") || !strings.Contains(got, "  Port 60022\n") {
		t.Fatalf("running VM has no entry:\n%s", got)
	}
	if !strings.Contains(got, "Host sb-api\n") {
		t.Fatalf("the other profile's entry was dropped:\n%s", got)
	}
	if !strings.Contains(got, "profile="+profiles.LocalProfileID+" vm=web") {
		t.Fatalf("entry not attributed to the member's profile:\n%s", got)
	}

	listed = []vm.VM{{Name: "web", Status: "Stopped"}}
	refreshOnce(t, m)
	got = sshConfigText(t)
	if strings.Contains(got, "sb-web") {
		t.Fatalf("stopped VM kept its entry:\n%s", got)
	}
	if !strings.Contains(got, "Host sb-api\n") {
		t.Fatalf("the other profile's entry was dropped:\n%s", got)
	}
}

// TestFailedRefreshLeavesSSHConfigAlone: a listing that failed, including
// the lima#5236 clone window where the board keeps its previous fleet, is no
// evidence any VM stopped. The member's entries must stay exactly as they
// were rather than be replaced from an empty listing.
func TestFailedRefreshLeavesSSHConfigAlone(t *testing.T) {
	m := newTestModel(t)
	seedOtherProfile(t)
	listed := []vm.VM{{Name: "web", Status: "Running"}}
	var listErr error
	m.members[0].prov = newSSHTestProvider(&listed, &listErr)
	m = refreshOnce(t, m)
	before := sshConfigText(t)

	for _, err := range []error{lima.ErrListRacedInstanceDir, errors.New("ssh: connection refused")} {
		listErr = err
		m = refreshOnce(t, m)
		if got := sshConfigText(t); got != before {
			t.Fatalf("listing failed with %v, yet the file changed:\nbefore:\n%s\nafter:\n%s", err, before, got)
		}
	}
}

// TestSSHConfigWarningIsLoggedOnce: a problem that persists across refreshes
// (here an endpoint that fails validation) reaches the Messages log once, not
// every 5s, and is said again only after it has cleared and come back.
func TestSSHConfigWarningIsLoggedOnce(t *testing.T) {
	m := newTestModel(t)
	listed := []vm.VM{{Name: "web", Status: "Running"}}
	var listErr error
	p := newSSHTestProvider(&listed, &listErr)
	bad := true
	good := p.SSHEndpointFunc
	p.SSHEndpointFunc = func(ctx context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
		ep, ok, err := good(ctx, v)
		if bad {
			ep.User = "evil\n  ProxyCommand touch /tmp/pwned"
		}
		return ep, ok, err
	}
	m.members[0].prov = p

	count := func(m model) int {
		n := 0
		for _, msg := range m.messages {
			if strings.Contains(msg.text, "ssh config: skipped web") {
				n++
			}
		}
		return n
	}
	for range 3 {
		m = refreshOnce(t, m)
	}
	if n := count(m); n != 1 {
		t.Fatalf("warning logged %d times over three refreshes, want 1", n)
	}
	bad = false
	m = refreshOnce(t, m)
	bad = true
	m = refreshOnce(t, m)
	if n := count(m); n != 2 {
		t.Fatalf("warning logged %d times after clearing and recurring, want 2", n)
	}
}

// TestPruneDropsDisabledProfilesEntries: startup (Init) and a disable both
// drop the entries of profiles that are not enabled in this fleet, since no
// member will ever refresh them again. The enabled member's entry stays.
func TestPruneDropsDisabledProfilesEntries(t *testing.T) {
	m := newTestModel(t)
	seedOtherProfile(t)
	local := sshconfig.Endpoint{
		VM: "web", ProfileID: profiles.LocalProfileID, ProfileName: "Local",
		HostName: "127.0.0.1", Port: 60022, User: "tester",
		IdentityFile: "/home/tester/.lima/_config/user", KnownHostsFile: "/dev/null",
	}
	if _, err := (sshconfig.File{Path: sshconfig.Path()}).Upsert(local); err != nil {
		t.Fatal(err)
	}
	if msg := m.pruneSSHConfigCmd()(); msg != nil {
		t.Fatalf("prune reported %+v", msg)
	}
	got := sshConfigText(t)
	if strings.Contains(got, "sb-api") || !strings.Contains(got, "Host sb-web\n") {
		t.Fatalf("want only the enabled profile's entry, got:\n%s", got)
	}

	m.members[0].state = connDisabled
	m.pruneSSHConfigCmd()()
	if got := sshConfigText(t); strings.Contains(got, "sb-web") {
		t.Fatalf("a disabled profile kept its entry:\n%s", got)
	}
}
