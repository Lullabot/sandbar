package main

import (
	"context"
	"fmt"
	"io"

	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/vm"
)

// runLifecycle runs the user's workstation scripts for lifecycle inside the
// VM cfg names, after a successful create or reset, and prints each problem
// as a warning. It is the CLI's half of the same step the TUI takes once a
// build finishes, so a VM comes out customised the same way whichever
// entrypoint built it.
//
// It never fails the command: the VM is already built and usable by the time
// this runs, and a broken personal script is worth reporting loudly but not
// worth a non-zero exit that would invite rebuilding the whole VM.
//
// profileName is the connection profile's display name, handed to the script
// as SANDBAR_PROFILE so one script can behave differently per location.
func runLifecycle(ctx context.Context, p provider.Provider, cfg vm.CreateConfig, profileName, lifecycle string, out io.Writer) {
	// The same fallback settleSecretsIn uses: a recorded config always names
	// its user, so this only matters for a config built without one.
	user := cfg.User
	if user == "" {
		user = vm.HostUser()
	}
	for _, w := range provision.RunLifecycleScripts(ctx, p, cfg.Name, user, profileName, lifecycle, out) {
		fmt.Fprintln(out, "warning: VM ready, but lifecycle", w)
	}
}
