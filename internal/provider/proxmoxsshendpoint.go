package provider

import (
	"context"

	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

var _ SSHEndpointer = (*proxmoxProvider)(nil)

// SSHEndpoint describes how the workstation's own ssh reaches a Proxmox guest:
// directly, at the address its guest agent reports, checking the host key
// recorded in its marker under the same alias and known_hosts file sandbar's
// connections use (proxmoxhostkey.go).
//
// The guest-agent address authenticates nothing, so the entry is only safe
// because it is pinned. A VM without a recorded pin therefore gets no entry,
// rather than an unchecked one; and this method never records a pin itself
// (pinOnFirstUse), because that is a connection to the guest and this only
// describes one. guestAddr, not guestConn, is what keeps it that way.
//
// Every "cannot say yet" is ok=false with no error: a stopped VM, an agent
// that is not answering or is in its backoff, an address two VMs share. The
// caller writes one file for the whole fleet, and one guest that is still
// booting must not cost every other VM its entry. Only a failure to write the
// known_hosts file on the workstation is reported, since it is local and
// would hit every entry alike.
//
// Cost: the address and pin are read from the guest cache guestAddr fills, so
// a VM already resolved costs the node no request, and a caller on the
// polling path (provider.AsPoll) gets guestAddr's per-VM agent backoff.
func (p *proxmoxProvider) SSHEndpoint(ctx context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
	if v.Status != "Running" {
		return sshconfig.Endpoint{}, false, nil
	}
	ip, pin, err := p.guestAddr(ctx, v.Name)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return sshconfig.Endpoint{}, false, ctxErr
		}
		return sshconfig.Endpoint{}, false, nil
	}
	if pin.keys == "" {
		return sshconfig.Endpoint{}, false, nil
	}
	// A pin that does not parse is a marker problem, which every sandbar
	// connection to this VM will already report; it is no reason to drop
	// the other VMs' entries.
	if _, err := normalizeHostKeys(pin.keys); err != nil {
		return sshconfig.Endpoint{}, false, nil
	}
	known, err := p.knownHostsFile(v.Name, pin.keys)
	if err != nil {
		return sshconfig.Endpoint{}, false, err
	}
	return sshconfig.Endpoint{
		VM:                    v.Name,
		HostName:              ip,
		User:                  p.ciUser,
		IdentityFile:          p.identityPath,
		KnownHostsFile:        known,
		HostKeyAlias:          hostKeyAlias(v.Name),
		StrictHostKeyChecking: true,
	}, true, nil
}
