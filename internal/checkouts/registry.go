// Package checkouts is the host-persisted "what git work lives inside this
// VM" spine for the land feature: a per-VM registry of every git checkout
// (and worktree) a slow-cadence guest sweep discovers, recording each one's
// branch, forge, push state, and dirty state. It is the single source of
// truth every land consumer reads: the unlanded-work tile badge, the
// zero-guest-contact delete guard, the Landing pane, and the headless
// `sandbar land` CLI.
//
// This package is a pure data layer. It knows nothing about Bubble Tea, the
// TUI model, or how a sweep talks to a guest (limactl shell, git plumbing) —
// it only stores and serves rows a caller hands it. That separation is
// deliberate: the concurrency contract below, and the on-disk format, must
// be stable and testable in isolation from the sweep that populates it and
// the TUI that reads it.
//
// # Connection scoping
//
// Like internal/registry and internal/secrets, every VM is identified by a
// (registry.Scope, name) pair, not a bare name: a VM called "web" on one
// connection profile and a same-named "web" on another (or on a remote host)
// must never collide or overwrite each other's checkout rows. This package
// reuses registry.Scope directly — the exact type internal/ui's vmHandle and
// internal/secrets' connection-scoped store already key on — rather than
// inventing a parallel identity.
//
// # The concurrency contract
//
// This mirrors the heartbeat's sample-state pattern (internal/ui/heartbeat.go):
// Bubble Tea passes its model BY VALUE, so any mutable state that must
// outlive one Update cannot live directly on it. A *Registry is therefore a
// POINTER a model holds (by field), guarding all mutation with a mutex, so
// every model copy shares the one registry. Set is the only path that writes
// (called from a single goroutine/message path — the sweep result handler);
// Get always hands back a value copy — a fresh slice, not an alias into the
// stored one — so a reader (the tile renderer, the delete guard) can never
// mutate shared state by accident, and never needs its own locking.
//
// # Persistence
//
// A single JSON file, ${XDG_DATA_HOME:-$HOME/.local/share}/sandbar/
// checkout-registry.json, sibling to managed-vms.json and secrets.json,
// written mode 0600 via atomic rewrite (unique temp file in the same
// directory, then os.Rename) — the same shape registry.go and secrets.go
// use. Load-on-start tolerates a missing, empty, or corrupt file: it never
// panics and always returns a usable, non-nil, empty registry. A corrupt
// file is moved aside to "<path>.corrupt" (mirroring registry.go/secrets.go)
// so a later save cannot silently clobber bytes a human might still want to
// recover, and the error is returned for the caller to surface.
package checkouts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/lullabot/sandbar/internal/guesttext"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/statelock"
)

// Kind distinguishes a checkout that is a repository's own working tree from
// one that is a linked worktree (a `.git` FILE pointing at a parent repo's
// `.git` dir, per `git worktree add`) of another checkout in the registry.
type Kind string

const (
	// KindRepo is an ordinary repository checkout: `.git` is a directory.
	KindRepo Kind = "repo"

	// KindWorktree is a linked worktree: `.git` is a file, and Parent records
	// the path of the repo checkout it was created from.
	KindWorktree Kind = "worktree"
)

// PushState summarizes whether a checkout's current branch has reached
// GitHub, derived from the local remote-tracking ref
// (refs/remotes/<remote>/<branch>) rather than the configured upstream — a
// push without `-u` updates the former but never sets the latter. See the
// plan's push-state note: this is a cheap local heuristic; a host `gh pr
// list --head` check at Landing-pane-open is authoritative and corrects a
// stale ref.
type PushState string

const (
	// PushStatePushed means the local branch has a remote-tracking ref: some
	// version of it has reached the forge. Ahead/Behind then say how the
	// local branch relates to that ref.
	PushStatePushed PushState = "pushed"

	// PushStateUnpushed means the branch has commits that are not (yet, or
	// not any longer) reflected by any remote-tracking ref — including a
	// branch that once had one but was force-pushed over, or rebased locally
	// past it.
	PushStateUnpushed PushState = "unpushed"

	// PushStateNever means the branch has no remote-tracking ref at all: it
	// has never been pushed.
	PushStateNever PushState = "never"
)

// Checkout is one row: a single git checkout or worktree discovered under a
// VM's guest home, and everything the land feature needs to know about it
// without touching the guest again.
type Checkout struct {
	// Path is the checkout's absolute path inside the guest.
	Path string

	// Kind distinguishes an ordinary repo checkout from a linked worktree.
	Kind Kind

	// Parent is the parent repo's Path when Kind is KindWorktree, and "" for
	// a KindRepo row — a linked worktree is grouped under the checkout it was
	// created from.
	Parent string

	// Branch is the checked-out branch name (empty for a detached HEAD).
	Branch string

	// Forge is the remote's host, e.g. "github.com" or "gitlab.com" — empty
	// if the checkout has no remote configured.
	Forge string

	// OrgRepo is the remote's "org/repo" slug, empty if there is no remote.
	OrgRepo string

	// PushState summarizes whether Branch has reached the forge. See
	// PushState's doc.
	PushState PushState

	// Ahead is how many local commits on Branch are not in its
	// remote-tracking ref (0 if PushState is PushStateNever).
	Ahead int

	// Behind is how many commits the remote-tracking ref has that the local
	// branch does not (0 if PushState is PushStateNever).
	Behind int

	// LocalOnly is how many commits reachable from HEAD are reachable from NO
	// remote-tracking ref: work that exists nowhere but this VM.
	//
	// This — not Ahead — is the count every at-risk surface shows, and the
	// distinction is not academic. Ahead compares HEAD against ONE ref, the
	// branch's own refs/remotes/<remote>/<branch>, by commit identity, so a
	// rebase inflates it without anything becoming at risk: rebasing a
	// 5-commit branch onto a trunk that had advanced 4,404 commits reports
	// 4,409 "unpushed" commits, 4,404 of which are the project's own
	// published history. LocalOnly answers "what would I lose if this VM went
	// away" and says 5. See sweep.go's "Two commit counts" section.
	//
	// It is 0 when the checkout has no remote-tracking refs at all, because
	// "every commit is local" is not a useful number — that case is already
	// named in words ("never pushed") by every consumer.
	LocalOnly int

	// Dirty is the count of uncommitted changes (tracked modifications plus
	// untracked files) `git status --porcelain` reports for the checkout.
	Dirty int

	// DefaultBranch is the remote's own default branch, read from the
	// checkout's `refs/remotes/<remote>/HEAD` — "main" for most clones. It is
	// empty when there is no remote, or when that ref is absent (a clone made
	// with `--no-checkout`, or one whose origin/HEAD was never set); see
	// NothingToLand for what that absence falls back to.
	DefaultBranch string

	// LastSeen is when the sweep last observed this checkout.
	LastSeen time.Time
}

// fallbackDefaultBranches are the branch names treated as a repo's trunk when
// the sweep could not read an authoritative `refs/remotes/<remote>/HEAD`. It
// exists only so a clone with no origin/HEAD still suppresses the badge; a
// repo whose real default branch is something else entirely just falls back to
// the pre-existing behaviour of showing it, which is the safe direction to
// err (a spurious "you have work here" beats silently hiding real work).
var fallbackDefaultBranches = map[string]bool{"main": true, "master": true}

// NothingToLand reports whether this checkout holds no work worth landing: it
// sits on the repo's default branch with nothing of its own to turn into a PR.
//
// This is the discriminator the raw PushState cannot make on its own.
// PushStatePushed means only "HEAD is reachable on the forge", which is
// trivially true of a PRISTINE CLONE — a fresh `git clone` puts HEAD exactly
// at origin/main with a tracking ref, so it classified as "pushed" and lit the
// amber "⚠ actionable" badge on a VM where nobody had done any work at all.
// The pane, reading the same state, offered to open a draft PR for main — a
// request GitHub would reject outright, since head and base would be the same
// branch.
//
// Being level with upstream is NOT on its own enough to say "nothing to land":
// a feature branch that has been fully pushed is level with its tracking ref
// too, and that is precisely the case the whole land feature exists to serve.
// The distinction is the BRANCH, not the commit count — so a checkout is only
// dismissed here when it is on the default branch. Someone who commits and
// pushes directly to main also lands here, correctly: there is no PR to open
// for work that is already on the trunk.
//
// A dirty or unpushed default-branch checkout is deliberately NOT covered:
// that work exists nowhere but the VM, so the at-risk half of the badge (and
// the delete guard) must still see it. This answers only the actionable
// half — "is there something here to turn into a PR".
func (c Checkout) NothingToLand() bool {
	if c.PushState != PushStatePushed || c.Branch == "" {
		return false
	}
	if c.DefaultBranch != "" {
		return c.Branch == c.DefaultBranch
	}
	return fallbackDefaultBranches[c.Branch]
}

// DisplayPath, DisplayBranch and DisplayParent return the guest-chosen value
// made safe to draw in a terminal: any control, C1 or bidi character shown as
// a visible escape instead of sent to the terminal (see internal/guesttext).
//
// They are the ONLY safe way to put these fields on screen, and they are for
// display alone. Path, Branch and Parent stay exactly what the guest reported
// because they are also handed back to the guest: Path is a working directory,
// a tar path and a copy source, Branch a PR head. Escaping them at ingest
// would turn an unusual but real name into a path that does not exist, and a
// reset would then silently skip preserving a checkout the user ticked.
func (c Checkout) DisplayPath() string   { return guesttext.Name(c.Path) }
func (c Checkout) DisplayBranch() string { return guesttext.Name(c.Branch) }
func (c Checkout) DisplayParent() string { return guesttext.Name(c.Parent) }

// VMCheckouts is one VM's full set of discovered checkouts, as recorded by
// its most recent sweep.
type VMCheckouts struct {
	// Checkouts is every git checkout/worktree the sweep found, up to its cap.
	Checkouts []Checkout

	// Truncated is true when the sweep hit a cap (depth, checkout count, or a
	// per-repo timeout) and stopped before it could be exhaustive — so a
	// consumer (the badge, the delete guard) can flag that the picture may be
	// incomplete rather than silently presenting a partial list as the whole
	// truth.
	Truncated bool

	// SweptAt is when this VM's sweep that produced Checkouts ran.
	SweptAt time.Time
}

// vmHandle is a VM's full identity for this registry's purposes: which
// connection scope it lives under, plus its name. It mirrors
// internal/ui's vmHandle exactly (registry.Scope + Name) — the same
// composite key every other per-VM in-memory store in sand uses — so a VM
// named "web" on one connection profile and a same-named "web" on another
// can never collide here either. Deliberately unexported and redefined here
// (rather than imported from internal/ui) to keep this package free of any
// dependency on the TUI package, which is itself the point of this package
// being a pure data layer.
type vmHandle struct {
	scope registry.Scope
	name  string
}

// Registry is the pointer-held, mutex-guarded per-VM checkout store. A model
// holds a *Registry by field; every copy of that model shares the same
// registry, mirroring the heartbeat's concurrency contract (see the package
// doc). The zero value is not useful — construct with NewEmpty, Load, or
// LoadFrom.
type Registry struct {
	mu   sync.Mutex
	path string // "" disables persistence (used by NewEmpty and tests)
	vms  map[vmHandle]VMCheckouts
}

// NewEmpty returns an in-memory registry with no backing file: Set never
// touches disk, which is what every test — and any caller that wants a
// scratch registry — uses instead of pointing LoadFrom at a real path.
func NewEmpty() *Registry {
	return &Registry{vms: map[vmHandle]VMCheckouts{}}
}

// defaultPath mirrors internal/registry's and internal/secrets' XDG
// derivation: ${XDG_DATA_HOME:-$HOME/.local/share}/sandbar/checkout-registry.json.
func defaultPath() string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			home = "."
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "sandbar", "checkout-registry.json")
}

// Load reads the registry from the default path.
func Load() (*Registry, error) {
	return LoadFrom(defaultPath())
}

// currentVersion is the schema version this build writes.
//
// v2 added Checkout.LocalOnly. A v1 file is migrated on read rather than
// refused — see migrateLocalOnly for why the missing value must not be left
// at its zero.
const currentVersion = 2

// diskEntry is one VM's on-disk record: a JSON array element that
// self-describes its own connection scope and name (an array, rather than a
// map keyed by some serialized scope+name string, keeps Provider/RemoteTarget
// individually readable — the same reasoning as registry.go's diskEntry and
// secrets.go's scopeGroup).
type diskEntry struct {
	Provider     string     `json:"provider"`
	RemoteTarget string     `json:"remote_target,omitempty"`
	Name         string     `json:"name"`
	Checkouts    []Checkout `json:"checkouts"`
	Truncated    bool       `json:"truncated"`
	SweptAt      time.Time  `json:"swept_at"`
}

// fileSchema is the on-disk JSON shape:
// {"version":1,"vms":[{"provider":"...","name":"...","checkouts":[...],...}]}.
type fileSchema struct {
	Version int         `json:"version"`
	VMs     []diskEntry `json:"vms"`
}

// versionProbe reads just the version field, mirroring registry.go/secrets.go:
// it lets LoadFrom reject a file from a future, not-yet-understood schema
// before attempting a full decode.
type versionProbe struct {
	Version int `json:"version"`
}

// LoadFrom reads the registry from an explicit path. A missing or empty file
// yields an empty, usable registry — not an error. A corrupt file (bytes that
// don't even parse as JSON) is moved aside to "<path>.corrupt", so a later
// Set cannot silently clobber recoverable bytes, and the error is returned
// for the caller to surface; the returned registry is always non-nil and
// usable either way. A file stamped with a schema version newer than this
// build understands is refused (empty registry, error returned) rather than
// misparsed and silently narrowed.
func LoadFrom(path string) (*Registry, error) {
	r := &Registry{path: path, vms: map[vmHandle]VMCheckouts{}}
	vms, err := readFile(path)
	if err != nil {
		var ce *corruptError
		if errors.As(err, &ce) {
			_ = os.Rename(path, path+".corrupt")
			return r, fmt.Errorf("checkout registry at %s was unreadable (moved to %s.corrupt): %w", path, path, ce.err)
		}
		return r, err
	}
	r.vms = vms
	return r, nil
}

// corruptError marks a file whose bytes do not parse, as distinct from one
// that could not be read or is from a newer schema. Only LoadFrom moves such a
// file aside; mutate's re-read must not rename anything under the lock.
type corruptError struct{ err error }

func (e *corruptError) Error() string { return e.err.Error() }

// errNewerSchema is returned by readFile for a file stamped with a schema
// version this build does not understand.
var errNewerSchema = errors.New("checkout registry has a newer schema")

// readFile decodes the registry at path. A missing or empty file is an empty
// map, not an error. It never modifies the file.
func readFile(path string) (map[vmHandle]VMCheckouts, error) {
	vms := map[vmHandle]VMCheckouts{}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return vms, nil
		}
		return nil, err
	}
	if len(data) == 0 {
		return vms, nil
	}

	var probe versionProbe
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, &corruptError{err}
	}
	if probe.Version > currentVersion {
		return nil, fmt.Errorf(
			"%w: %s has schema version %d, but this sandbar only understands %d; upgrade sandbar",
			errNewerSchema, path, probe.Version, currentVersion)
	}

	var parsed fileSchema
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, &corruptError{err}
	}
	for _, de := range parsed.VMs {
		scope := registry.Scope{Provider: de.Provider, RemoteTarget: de.RemoteTarget}
		cs := cloneCheckouts(de.Checkouts)
		if probe.Version < 2 {
			migrateLocalOnly(cs)
		}
		vms[vmHandle{scope: scope, name: de.Name}] = VMCheckouts{
			Checkouts: cs,
			Truncated: de.Truncated,
			SweptAt:   de.SweptAt,
		}
	}
	return vms, nil
}

// migrateLocalOnly fills the v2 LocalOnly field on rows a v1 build wrote,
// which never recorded it.
//
// Leaving it at zero is the one thing this must not do. A pre-upgrade row
// would then report NO work at risk until that VM's next sweep, and the
// delete guard reads exactly this field — a user who upgraded sand and
// immediately deleted a stopped VM (which never re-sweeps; see the guard's
// no-guest-contact rule) would be told there was nothing to lose. Seeding
// from Ahead reproduces the over-counting answer the v1 build itself would
// have given, so the first sweep after upgrade corrects it DOWNWARD. Erring
// toward "you have work here" is the safe direction; erring toward silence
// is not.
func migrateLocalOnly(cs []Checkout) {
	for i := range cs {
		cs[i].LocalOnly = cs[i].Ahead
	}
}

// cloneCheckouts returns a fresh copy of in's backing slice. Checkout has no
// slice/map/pointer fields of its own, so copying the slice header and
// backing array IS a deep copy — there is nothing nested left for a caller
// to alias into.
func cloneCheckouts(in []Checkout) []Checkout {
	if in == nil {
		return nil
	}
	out := make([]Checkout, len(in))
	copy(out, in)
	return out
}

// Get returns a deep copy of scope's vm's most recently recorded checkouts,
// and whether an entry exists at all. The copy means a caller can freely
// mutate the returned VMCheckouts (append to its Checkouts, edit a row) with
// no effect on the registry's own state and no data race with a concurrent
// Set — the whole point of the by-value-read half of the concurrency
// contract (see the package doc).
func (r *Registry) Get(scope registry.Scope, vm string) (VMCheckouts, bool) {
	if r == nil {
		return VMCheckouts{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	vc, ok := r.vms[vmHandle{scope: scope, name: vm}]
	if !ok {
		return VMCheckouts{}, false
	}
	return VMCheckouts{
		Checkouts: cloneCheckouts(vc.Checkouts),
		Truncated: vc.Truncated,
		SweptAt:   vc.SweptAt,
	}, true
}

// Set records c as scope's vm's checkouts and persists the change. c is
// deep-copied into the store before the lock is released, so a caller that
// goes on to mutate the VMCheckouts (or its Checkouts slice) it just passed
// in cannot reach back into the registry's own state — the by-value-write
// half of the concurrency contract mirrors Get's by-value-read half.
func (r *Registry) Set(scope registry.Scope, vm string, c VMCheckouts) error {
	if r == nil {
		return errors.New("checkouts: Set called on a nil Registry")
	}
	stored := VMCheckouts{
		Checkouts: cloneCheckouts(c.Checkouts),
		Truncated: c.Truncated,
		SweptAt:   c.SweptAt,
	}
	return r.mutate(func(vms map[vmHandle]VMCheckouts) {
		vms[vmHandle{scope: scope, name: vm}] = stored
	})
}

// mutate is the registry's only write path: under r.mu and the state file's
// lock it re-reads the file, applies the change, and saves. The file is
// rewritten whole, so saving this process's map without the re-read would
// erase every VM another sandbar process recorded since this one loaded —
// and the delete guard reads exactly those records to warn about unpushed
// work. A file from a newer schema, or one that is present but unreadable,
// is refused rather than overwritten; one whose bytes do not parse is moved
// aside to "<path>.corrupt" first. This matches internal/registry.
func (r *Registry) mutate(apply func(vms map[vmHandle]VMCheckouts)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.path == "" {
		apply(r.vms)
		return nil
	}
	// The lock file lives beside the state file, so its directory must exist
	// before the first write, or that write would run unserialized.
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return err
	}
	release := statelock.Acquire(r.path)
	defer release()

	vms, err := readFile(r.path)
	var ce *corruptError
	switch {
	case err == nil:
		r.vms = vms
	case errors.As(err, &ce):
		// Move unparseable bytes aside, as LoadFrom does, so saving this
		// process's map replaces nothing recoverable.
		_ = os.Rename(r.path, r.path+".corrupt")
	case errors.Is(err, errNewerSchema):
		return err
	default:
		// The file is in place but cannot be read right now. This process's
		// map may be the empty one LoadFrom returned for that same file, and
		// saving it would erase every VM's records. Refuse; the file is
		// untouched.
		if _, statErr := os.Lstat(r.path); statErr == nil {
			return fmt.Errorf("not saving the checkout registry: %w", err)
		}
	}
	apply(r.vms)
	return r.save()
}

// save writes the registry atomically (unique temp file + rename), mirroring
// registry.go/secrets.go. It is called only by mutate, which holds r.mu and
// the state file's lock. An empty path is a no-op, so
// NewEmpty's in-memory registry never touches disk. Entries are written in a
// stable (Provider, RemoteTarget, Name) sort order so two saves of the same
// logical state produce byte-identical output, rather than flapping with Go's
// randomized map iteration order.
func (r *Registry) save() error {
	if r.path == "" {
		return nil
	}
	dir := filepath.Dir(r.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	keys := make([]vmHandle, 0, len(r.vms))
	for k := range r.vms {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.scope.Provider != b.scope.Provider {
			return a.scope.Provider < b.scope.Provider
		}
		if a.scope.RemoteTarget != b.scope.RemoteTarget {
			return a.scope.RemoteTarget < b.scope.RemoteTarget
		}
		return a.name < b.name
	})

	vms := make([]diskEntry, 0, len(keys))
	for _, k := range keys {
		vc := r.vms[k]
		vms = append(vms, diskEntry{
			Provider:     k.scope.Provider,
			RemoteTarget: k.scope.RemoteTarget,
			Name:         k.name,
			Checkouts:    vc.Checkouts,
			Truncated:    vc.Truncated,
			SweptAt:      vc.SweptAt,
		})
	}

	data, err := json.MarshalIndent(fileSchema{Version: currentVersion, VMs: vms}, "", "  ")
	if err != nil {
		return err
	}

	// os.CreateTemp opens at mode 0600, matching secrets.json/managed-vms.json.
	tmp, err := os.CreateTemp(dir, ".checkout-registry-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, r.path)
}
