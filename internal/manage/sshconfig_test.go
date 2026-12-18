package manage

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

func sshEP(name string) sshconfig.Endpoint {
	return sshconfig.Endpoint{
		VM: name, HostName: "127.0.0.1", Port: 60022, User: "tester",
		IdentityFile: "/home/tester/.lima/_config/user", KnownHostsFile: "/dev/null",
	}
}

func readSSHConfig(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(sshconfig.Path())
	if err != nil {
		t.Fatalf("read managed ssh config: %v", err)
	}
	return string(b)
}

// TestUpdateSSHConfigAfterLifecycle is the CLI's half: after a create or
// reset the VM's entry is written when the backend reports an endpoint, and
// removed when it does not, so a rebuilt VM never keeps the previous one's
// port or pin. Another profile's entry is never touched.
func TestUpdateSSHConfigAfterLifecycle(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	other := sshEP("web")
	other.ProfileID, other.ProfileName = "other", "Other"
	if _, err := (sshconfig.File{Path: sshconfig.Path()}).Upsert(other); err != nil {
		t.Fatal(err)
	}

	running := true
	p := &providerfake.WithSSHEndpoint{
		Provider: &providerfake.Provider{
			GetFunc: func(name string) (vm.VM, error) { return vm.VM{Name: name, Status: "Running"}, nil },
		},
		SSHEndpointFunc: func(_ context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
			return sshEP(v.Name), running, nil
		},
	}
	if w := UpdateSSHConfig(context.Background(), p, "local", "Local", "web"); len(w) != 0 {
		t.Fatalf("warnings = %v", w)
	}
	got := readSSHConfig(t)
	if !strings.Contains(got, "profile=local vm=web") || !strings.Contains(got, "profile=other vm=web") {
		t.Fatalf("want both profiles' web entries, got:\n%s", got)
	}

	running = false
	if w := UpdateSSHConfig(context.Background(), p, "local", "Local", "web"); len(w) != 0 {
		t.Fatalf("warnings = %v", w)
	}
	got = readSSHConfig(t)
	if strings.Contains(got, "profile=local vm=web") || !strings.Contains(got, "profile=other vm=web") {
		t.Fatalf("want only the other profile's entry left, got:\n%s", got)
	}
}

// TestUpdateSSHConfigReportsWithoutFailing: a lookup or listing failure is a
// warning for the caller to print. It never reaches the command's exit
// status; the VM itself is fine.
func TestUpdateSSHConfigReportsWithoutFailing(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := &providerfake.WithSSHEndpoint{
		Provider: &providerfake.Provider{
			GetFunc: func(string) (vm.VM, error) { return vm.VM{}, errors.New("host unreachable") },
		},
	}
	w := UpdateSSHConfig(context.Background(), p, "local", "Local", "web")
	if len(w) != 1 || !strings.Contains(w[0], "host unreachable") {
		t.Fatalf("warnings = %v, want the Get failure", w)
	}

	// A backend without the capability is not a failure at all.
	if w := UpdateSSHConfig(context.Background(), &providerfake.Provider{}, "local", "Local", "web"); len(w) != 0 {
		t.Fatalf("warnings without the capability = %v", w)
	}
	if _, err := os.Stat(sshconfig.Path()); !os.IsNotExist(err) {
		t.Fatalf("a write with nothing to write created the file (stat err %v)", err)
	}
}

// TestReconcileSSHConfigOnlyRunningManaged: the reconcile writes entries for
// running VMs the caller calls managed, and nothing for a stopped VM or one
// without a marker (a base image, an unrelated Lima VM).
func TestReconcileSSHConfigOnlyRunningManaged(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := &providerfake.WithSSHEndpoint{
		Provider: &providerfake.Provider{},
		SSHEndpointFunc: func(_ context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
			return sshEP(v.Name), true, nil
		},
	}
	vms := []vm.VM{
		{Name: "web", Status: "Running"},
		{Name: "api", Status: "Stopped"},
		{Name: "sandbar-base", Status: "Running"},
	}
	managed := func(name string) bool { return name != "sandbar-base" }
	if w := ReconcileSSHConfig(context.Background(), p, "local", "Local", vms, managed); len(w) != 0 {
		t.Fatalf("warnings = %v", w)
	}
	got := readSSHConfig(t)
	if !strings.Contains(got, "Host sb-web\n") || strings.Contains(got, "sb-api") || strings.Contains(got, "sb-sandbar-base") {
		t.Fatalf("want only sb-web, got:\n%s", got)
	}
}

// TestReconcileSSHConfigTimeoutWritesNothing: a lookup cut short by the
// deadline leaves the profile's entries as they were. The VMs not yet asked
// about would otherwise be dropped as if they had stopped.
func TestReconcileSSHConfigTimeoutWritesNothing(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	seed := sshEP("api")
	seed.ProfileID, seed.ProfileName = "local", "Local"
	if _, err := (sshconfig.File{Path: sshconfig.Path()}).Upsert(seed); err != nil {
		t.Fatal(err)
	}
	before := readSSHConfig(t)

	ctx, cancel := context.WithCancel(context.Background())
	p := &providerfake.WithSSHEndpoint{
		Provider: &providerfake.Provider{},
		SSHEndpointFunc: func(ctx context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
			cancel()
			return sshconfig.Endpoint{}, false, ctx.Err()
		},
	}
	vms := []vm.VM{{Name: "web", Status: "Running"}, {Name: "api", Status: "Running"}}
	w := ReconcileSSHConfig(ctx, p, "local", "Local", vms, func(string) bool { return true })
	if len(w) != 1 {
		t.Fatalf("warnings = %v, want one", w)
	}
	if got := readSSHConfig(t); got != before {
		t.Fatalf("file changed after an interrupted lookup:\n%s", got)
	}
}
