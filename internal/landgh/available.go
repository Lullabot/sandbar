package landgh

import (
	"context"
	"time"
)

// availabilityTimeout bounds the `gh auth status` probe. Without it a gh that
// hangs — a wedged credential helper, an unreachable GHES host — leaves the
// Landing pane on "checking host gh…" forever with no way to move it along.
// A failed probe degrades to the gh-free browser path, which is a working
// fallback, so timing out is strictly better than waiting indefinitely.
const availabilityTimeout = 10 * time.Second

// Availability is the result of the host-gh probe: not just whether the
// one-key draft-create path is usable, but WHY it is not when it is not.
//
// The distinction is the whole point of this type. The probe has two
// independent failure modes with two completely different fixes — gh missing
// from PATH (install it) versus gh present but holding no credential this
// process can see (authenticate it) — and collapsing them into one boolean
// produced a "gh: unavailable" message that told a user with gh very much
// installed nothing they could act on.
//
// The authentication case is worth spelling out, because it is the one people
// hit without understanding why: gh is invoked DIRECTLY, argv-only, never
// through a shell (see the Runner contract in landgh.go). A credential that
// exists only as a shell alias or wrapper function — the shape the 1Password
// shell plugin and similar credential injectors use — is therefore invisible
// here, even though the very same `gh` command works when typed at an
// interactive prompt. That is not a false negative: every later `gh api` call
// this package makes would fail the same way, so the probe is telling the
// truth about this invocation style. The fix is to make the credential visible
// to a plain exec — a `gh auth login`, or GH_TOKEN exported into the
// environment `sand` itself was launched from.
type Availability struct {
	// Installed is whether a gh binary resolved on PATH.
	Installed bool

	// Authenticated is whether `gh auth status` then exited zero. It is only
	// meaningful when Installed is true.
	Authenticated bool

	// ViaOnePassword is whether the probe went through the 1Password shell
	// plugin (`op plugin run -- gh`) rather than a bare gh. It changes what a
	// caller should tell the user to DO about a failed probe: `gh auth login`
	// is the wrong advice for someone whose token lives in 1Password — their
	// gh is fine and the vault is simply locked.
	ViaOnePassword bool
}

// OK reports whether host gh is usable for the one-key draft-create action.
func (a Availability) OK() bool { return a.Installed && a.Authenticated }

// Availability probes host gh for one GitHub host: present on PATH, and
// authenticated there (`gh auth status --hostname <host>` succeeds). Asking about
// one host matters: the unqualified form fails when ANY login is broken, and
// succeeds for a user signed in only somewhere else.
//
// It never touches a VM or the guest — this is a purely
// workstation-local check. Callers use it to decide whether to offer the
// one-key draft-create action or fall back to the gh-free browser URL helpers
// (CompareURL/PRURL/OpenInBrowser), and to explain which of the two it is.
func (c *Client) Availability(ctx context.Context, host string) Availability {
	bin := c.ghBinary
	if bin == "" {
		bin = "gh"
	}
	viaOp := bin == "op"
	if _, err := c.lookPath(bin); err != nil {
		return Availability{ViaOnePassword: viaOp}
	}
	ctx, cancel := context.WithTimeout(ctx, availabilityTimeout)
	defer cancel()
	// `gh auth status` writes its human output to stderr, so the exit code is
	// the entire signal here; Output discards stderr and returns a non-nil
	// error for any non-zero exit, which is exactly the bit needed.
	if _, err := c.run.Output(ctx, "auth", "status", "--hostname", host); err != nil {
		return Availability{Installed: true, ViaOnePassword: viaOp}
	}
	return Availability{Installed: true, Authenticated: true, ViaOnePassword: viaOp}
}
