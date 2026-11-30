package main

import (
	"context"
	"io"
	"testing"

	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/vm"
)

// A new VM defaults to If running, so a VM the user stopped stays stopped when
// a Proxmox host reboots; an explicit mode, in either spelling, still wins.
func TestCreateStartAtBootDefault(t *testing.T) {
	for _, tc := range []struct {
		extra []string
		want  string
	}{
		{nil, vm.StartAtBootIfRunning},
		{[]string{"--start-at-boot", "always"}, vm.StartAtBootAlways},
		{[]string{"--no-start-at-boot"}, vm.StartAtBootNever},
		{[]string{"--no-start-at-boot=false"}, vm.StartAtBootAlways},
	} {
		isolateCreateState(t)
		var got vm.CreateConfig
		p := &providerfake.Provider{
			HostFilesFunc: lima.LocalFiles,
			CreateFunc: func(_ context.Context, cfg vm.CreateConfig, _ provision.CreateOptions, _ io.Writer) error {
				got = cfg
				return nil
			},
		}
		if err := runCreateWithBinding(createAgentArgs("web", tc.extra...), bindCreateFake(p)); err != nil {
			t.Fatalf("%v: %v", tc.extra, err)
		}
		if mode := got.StartAtBoot(); mode != tc.want {
			t.Errorf("%v: mode = %q, want %q", tc.extra, mode, tc.want)
		}
	}
}
