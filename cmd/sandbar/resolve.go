package main

import (
	"fmt"
	"io"
	"os"

	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/registry"
)

// loadStore loads the profiles store, reporting (but not failing on) a
// quarantined-and-reseeded corrupt file — see profiles.LoadFrom's doc
// comment: the store it returns alongside an error is still safe to build
// from.
func loadStore() *profiles.Store {
	store, err := profiles.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return store
}

// resolveProfileName picks the ONE profile a headless CLI command
// (`sandbar create`, `sandbar shell`) should act on: an explicit name takes
// precedence and is a hard error if it does not name an enabled profile (no
// fallback — the user asked for THIS profile). With no explicit name, it
// falls back to the store's last-used profile, and finally to the permanent
// Local profile — the same default order every entrypoint used before this
// task (see the now-removed resolveSingle), made explicit and
// name-addressable. Unlike the explicit-name path, a stale/disabled
// last-used pointer (e.g. that profile was later removed or disabled)
// silently falls back to Local rather than erroring, since the user did not
// ask for that profile by name here.
func resolveProfileName(store *profiles.Store, name string) (profiles.Profile, error) {
	if name != "" {
		p, ok := store.GetByName(name)
		if !ok {
			return profiles.Profile{}, fmt.Errorf("unknown connection profile %q", name)
		}
		if !p.Enabled {
			return profiles.Profile{}, fmt.Errorf("profile %q is disabled", p.Name)
		}
		return p, nil
	}

	id := store.LastUsed()
	if id == "" {
		id = profiles.LocalProfileID
	}
	p, ok := store.Get(id)
	if !ok || !p.Enabled {
		p, ok = store.Get(profiles.LocalProfileID)
	}
	if !ok || !p.Enabled {
		return profiles.Profile{}, fmt.Errorf("no enabled connection profile found (not even %q)", profiles.LocalProfileID)
	}
	return p, nil
}

// providerForProfile constructs the single provider/scope pair for one
// profile — the same conversion provider.BuildFleet applies per-profile
// (fleet.go's buildBinding), reimplemented here so a one-shot CLI command
// need not build (and risk failing on) every OTHER enabled profile's remote
// just to act on this one. Only the per-type dispatch and this package's
// error wrapping are local: the FIELD MAPPING is provider.TargetConfigFor,
// the one exported source of truth every caller shares. It used to be copied
// here (and in the TUI), and the copies drifted — dropping IdentityPath, so a
// Proxmox profile that set a key built a provider with none.
//
// Construction never round-trips the network (see BuildFleet's doc comment),
// so this is cheap and safe to call for a profile that may turn out to be
// unreachable — that failure surfaces later, from Preflight.
func providerForProfile(p profiles.Profile) (provider.Provider, registry.Scope, error) {
	switch p.Type {
	case profiles.TypeRemoteSSH:
		// A hand-edited profile with an empty host is only reachable here via
		// LoadFrom, which does not validate (see profiles.LoadFrom/validate's
		// doc comments) — surface a clear error rather than letting NewRemoteLima
		// construct something that later fails with a cryptic `ssh user@`
		// (finding 9); mirrors provider.BuildFleet's buildBinding.
		if p.Host == "" {
			return nil, registry.Scope{}, fmt.Errorf("profile %q has no host", p.Name)
		}
		cfg := provider.TargetConfigFor(p)
		prov, err := provider.NewRemoteLima(cfg)
		if err != nil {
			return nil, registry.Scope{}, fmt.Errorf("profile %q: %w", p.Name, err)
		}
		return prov, cfg.Scope(), nil
	case profiles.TypeProxmox:
		// Mirrors the TypeRemoteSSH case above and provider.BuildFleet's
		// buildBinding: an empty host is only reachable via a hand-edited
		// profiles.yaml (store.Add/Update refuse it — see profiles.validate),
		// so surface it as a clear error rather than letting NewProxmox
		// construct something that fails later on a missing host.
		if p.Host == "" {
			return nil, registry.Scope{}, fmt.Errorf("profile %q has no host", p.Name)
		}
		cfg := provider.TargetConfigFor(p)
		prov, err := provider.NewProxmox(cfg)
		if err != nil {
			return nil, registry.Scope{}, fmt.Errorf("profile %q: %w", p.Name, err)
		}
		// A one-shot command has a terminal to say things on as they happen,
		// such as a VM's SSH host key being recorded on its first connection.
		provider.SetNoticeWriter(prov, os.Stderr)
		return prov, cfg.Scope(), nil
	case profiles.TypeLocal:
		prov, err := provider.NewDefault()
		if err != nil {
			return nil, registry.Scope{}, fmt.Errorf("profile %q: %w", p.Name, err)
		}
		return prov, registry.LocalScope, nil
	default:
		// An unrecognised Type (e.g. a hand-edited "remote_ssh" typo) must be a
		// hard error, not silently treated as local (finding 3) — mirrors
		// provider.BuildFleet's buildBinding.
		return nil, registry.Scope{}, fmt.Errorf("profile %q: unknown profile type %q", p.Name, p.Type)
	}
}

// scopeForProfile derives the registry.Scope a profile's managed-VM entries
// are owned by, WITHOUT constructing its provider — used by `sandbar shell`'s
// cross-profile ownership lookup, which only needs each enabled profile's
// scope to query the registry, not a live connection to every remote.
func scopeForProfile(p profiles.Profile) registry.Scope {
	if p.Type == profiles.TypeRemoteSSH || p.Type == profiles.TypeProxmox {
		return provider.TargetConfigFor(p).Scope()
	}
	return registry.LocalScope
}

// bindingForProfileName resolves name to a profile (see resolveProfileName)
// and constructs its provider/scope, returning the resolved profile too so
// the caller can record it as last-used or report it by name/ID.
func bindingForProfileName(store *profiles.Store, name string) (provider.Provider, registry.Scope, profiles.Profile, error) {
	p, err := resolveProfileName(store, name)
	if err != nil {
		return nil, registry.Scope{}, profiles.Profile{}, err
	}
	prov, scope, err := providerForProfile(p)
	if err != nil {
		return nil, registry.Scope{}, profiles.Profile{}, err
	}
	return prov, scope, p, nil
}

// warnAdvisories prints p's non-fatal advisories to w, one "warning:" line
// each. Call it right after a successful Preflight: that is what the
// advisories describe (for Lima, the limactl version Preflight already read),
// so asking costs no extra round trip. Used by the commands that run
// `limactl start` — create, reset and template snapshot.
func warnAdvisories(w io.Writer, p provider.Provider) {
	for _, a := range provider.Advisories(p) {
		fmt.Fprintln(w, "warning:", a)
	}
}

// warnSSHConfig prints the managed ssh config's warnings from a create or
// reset to stderr. They are warnings only: the VM the command acted on is
// fine, and a stale convenience entry must not turn its success into a
// reported failure.
func warnSSHConfig(warnings []string) {
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
}
