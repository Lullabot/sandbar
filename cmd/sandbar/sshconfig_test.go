package main

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

// TestHeadlessCreateWritesSSHConfigEntry: a successful `sandbar create`
// leaves the new VM reachable as `ssh sb-<name>`, read back from the managed
// file under the test's XDG_CONFIG_HOME, attributed to the profile the create
// bound.
func TestHeadlessCreateWritesSSHConfigEntry(t *testing.T) {
	isolateCreateState(t)
	created := false
	p := &providerfake.WithSSHEndpoint{
		Provider: &providerfake.Provider{
			HostFilesFunc: lima.LocalFiles,
			CreateFunc: func(context.Context, vm.CreateConfig, provision.CreateOptions, io.Writer) error {
				created = true
				return nil
			},
			GetFunc: func(name string) (vm.VM, error) {
				if !created {
					return vm.VM{}, nil
				}
				return vm.VM{Name: name, Status: "Running"}, nil
			},
		},
		SSHEndpointFunc: func(_ context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
			if v.Status != "Running" {
				return sshconfig.Endpoint{}, false, nil
			}
			return sshconfig.Endpoint{
				VM: v.Name, HostName: "127.0.0.1", Port: 60022, User: "tester",
				IdentityFile: "/home/tester/.lima/_config/user", KnownHostsFile: "/dev/null",
			}, true, nil
		},
	}
	if err := runCreateWithBinding(createAgentArgs("web"), bindCreateFake(p)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(sshconfig.Path())
	if err != nil {
		t.Fatalf("no managed ssh config after a successful create: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "Host sb-web\n") || !strings.Contains(got, "  Port 60022\n") {
		t.Fatalf("create wrote no entry for the VM:\n%s", got)
	}
	if !strings.Contains(got, "profile="+profiles.LocalProfileID+" vm=web") {
		t.Fatalf("entry not attributed to the bound profile:\n%s", got)
	}
}
