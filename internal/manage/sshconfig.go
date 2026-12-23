package manage

import (
	"context"
	"fmt"

	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

// The managed ssh config (internal/sshconfig) is kept in step from two
// places: the TUI reconciles each profile from every successful refresh, and
// `sandbar create` and `sandbar reset` update the one VM they acted on. Both
// go through this file so the two cannot drift on which VMs get an entry or
// on how a failure is treated.
//
// Every function here returns warnings rather than an error. A failure to
// update the ssh config never fails the lifecycle action around it: the VM is
// fine, only the convenience entry is stale, and the caller says so.

// sshConfigFile is the file at its default path, resolved on each call so a
// test's XDG_CONFIG_HOME is honoured.
func sshConfigFile() sshconfig.File { return sshconfig.File{Path: sshconfig.Path()} }

// ReconcileSSHConfig makes the managed file's entries for profileID exactly
// the running VMs in vms that managed reports true for, leaving every other
// profile's entries alone. vms must be a listing that SUCCEEDED: an absent VM
// loses its entry, so a failed or partial listing must not be passed here.
//
// A backend without the provider.SSHEndpointer capability is skipped
// entirely. A lookup cut short by ctx (the caller's deadline) writes nothing,
// since the VMs not yet asked about would be dropped as if they had stopped.
func ReconcileSSHConfig(ctx context.Context, p provider.Provider, profileID, profileName string, vms []vm.VM, managed func(name string) bool) []string {
	if _, ok := p.(provider.SSHEndpointer); !ok {
		return nil
	}
	var warnings []string
	var eps []sshconfig.Endpoint
	for _, v := range vms {
		if v.Status != "Running" || !managed(v.Name) {
			continue
		}
		ep, ok, err := provider.SSHEndpointOf(ctx, p, v)
		if err != nil {
			if ctx.Err() != nil {
				return append(warnings, fmt.Sprintf("ssh config not updated for %s: %v", profileName, err))
			}
			warnings = append(warnings, fmt.Sprintf("ssh config: no entry for %s: %v", v.Name, err))
			continue
		}
		if !ok {
			continue
		}
		ep.ProfileID, ep.ProfileName = profileID, profileName
		eps = append(eps, ep)
	}
	res, err := sshConfigFile().ReplaceProfile(profileID, eps)
	return append(warnings, resultWarnings(res, err)...)
}

// UpdateSSHConfig refreshes the one entry for name after a lifecycle action
// on it: written when the backend reports an endpoint, removed when it does
// not (or when the lookup fails), so a rebuilt VM never keeps the previous
// one's port or host-key pin. Use a lifecycle context, not provider.AsPoll:
// the user just acted on this VM, and a polling backoff must not refuse it.
func UpdateSSHConfig(ctx context.Context, p provider.Provider, profileID, profileName, name string) []string {
	if _, ok := p.(provider.SSHEndpointer); !ok {
		return nil
	}
	v, err := p.Get(name)
	if err != nil {
		// Without the VM's state there is no telling whether the old entry
		// is right; leave it for the next write that knows.
		return []string{fmt.Sprintf("ssh config not updated for %s: %v", name, err)}
	}
	var warnings []string
	ep, ok, err := provider.SSHEndpointOf(ctx, p, v)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("ssh config: no entry for %s: %v", name, err))
		ok = false
	}
	var res sshconfig.Result
	if ok {
		ep.ProfileID, ep.ProfileName = profileID, profileName
		res, err = sshConfigFile().Upsert(ep)
	} else {
		res, err = sshConfigFile().Remove(profileID, name)
	}
	return append(warnings, resultWarnings(res, err)...)
}

// PruneSSHConfig drops the entries of every profile not in keep. The TUI
// calls it with its enabled profiles: a disabled or deleted profile's VMs are
// never refreshed again, so their entries would otherwise go stale forever.
func PruneSSHConfig(keep []string) []string {
	res, err := sshConfigFile().PruneProfiles(keep)
	return resultWarnings(res, err)
}

func resultWarnings(res sshconfig.Result, err error) []string {
	var warnings []string
	for _, r := range res.Rejected {
		warnings = append(warnings, fmt.Sprintf("ssh config: skipped %s: %s", r.VM, r.Reason))
	}
	if err != nil {
		warnings = append(warnings, err.Error())
	}
	return warnings
}
