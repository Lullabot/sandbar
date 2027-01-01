package ui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/lullabot/sandbar/internal/manage"
)

// sshConfigPrunedMsg reports a prune of the managed ssh config that had
// something to say.
type sshConfigPrunedMsg struct{ warnings []string }

// pruneSSHConfigCmd drops the managed ssh config's entries for every profile
// this fleet does not have enabled. Each member's refresh rewrites only its
// own profile's entries, so a profile disabled or deleted (here, or in
// another sandbar process while this one was closed) would otherwise keep
// entries that nothing ever refreshes again. It runs at startup and after a
// disable or delete; enabling a profile needs nothing, since that member's
// first refresh writes its entries.
//
// Every member that is not disabled counts as enabled, including one whose
// provider failed to construct: its profile is still enabled, it just has no
// fresh view of its VMs, and a partial view never deletes entries.
func (m model) pruneSSHConfigCmd() tea.Cmd {
	keep := make([]string, 0, len(m.members))
	for _, mem := range m.members {
		if mem.state != connDisabled {
			keep = append(keep, mem.profile.ID)
		}
	}
	return func() tea.Msg {
		if w := manage.PruneSSHConfig(keep); len(w) > 0 {
			return sshConfigPrunedMsg{warnings: w}
		}
		return nil
	}
}
