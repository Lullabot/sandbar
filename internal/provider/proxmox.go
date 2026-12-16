package provider

// proxmox.go is the third backend behind the Provider seam, and the first one
// that is not Lima at all. Where the remote provider swaps only WHERE limactl
// runs, this one replaces the whole mechanism: PVE's REST API for the lifecycle,
// direct SSH to the VM for the guest transport, and PVE's own metadata for
// everything Lima kept in an instance directory. Three consequences shape the
// file and are worth reading before changing anything in it:
//
//   - PVE addresses VMs by a numeric VMID; sand addresses them by NAME. There is
//     no lookup-by-name endpoint, so this provider keeps a name->VMID index
//     (populated by List, the call the board already makes every refresh) and
//     verifies it on use. Verification is not defensive tidiness: PVE hands out
//     the LOWEST free VMID, so a deleted VM's id is promptly reused by an
//     unrelated one, and a trusted stale entry would let `delete web` destroy a
//     stranger's VM.
//   - The guest is reached over ssh at an address only the qemu-guest-agent
//     knows. That address is discovered by MATCHING net0's MAC (see guestIP —
//     the single most failure-prone piece here), cached, and dropped on every
//     power transition, which is exactly when a DHCP lease can change hands.
//     The agent runs inside the guest, so that address proves nothing: every
//     connection is pinned to the host key recorded in the VM's marker
//     (proxmoxhostkey.go), which is what keeps a guest from pointing sandbar
//     at another machine.
//   - A permission failure is PERMANENT. Every retry loop in this file aborts on
//     one immediately, because the canonical failure in comparable tools was a
//     readiness predicate swallowing a 403 as "not ready yet" and hanging
//     forever instead of reporting a privilege the operator could have granted
//     in one command.
//
// Provisioning (Create/Recreate/Reset) is deliberately absent: those three are
// stubbed at the bottom of this file.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lullabot/sandbar/internal/baseimage"
	"github.com/lullabot/sandbar/internal/guestsh"
	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/pve"
	"github.com/lullabot/sandbar/internal/sshx"
	"github.com/lullabot/sandbar/internal/vm"
)

// PVE's own status vocabulary for a qemu guest, distinct from the "Running" /
// "Stopped" strings sand's UI and provisioner branch on (see limaStatus).
const (
	pveRunning = "running"
	pveStopped = "stopped"
)

// The oldest Proxmox VE this provider supports. 9.0 is the floor because the
// minimum-privilege role the setup guide grants is expressed in PVE 9's
// privilege vocabulary: the VM.GuestAgent.* privileges it relies on were
// introduced in PVE 9, and VM.Monitor (which older guides used) was removed in
// PVE 9. On an 8.x host that role cannot even be created, so the token would
// fail later with an opaque 403 rather than anything an operator can act on —
// which is exactly what Preflight exists to prevent by naming the version here.
const (
	minPVEMajor = 9
	minPVEMinor = 0
)

// defaultImageStorage is the storage a Proxmox profile's cloud-image download
// falls back to when image_storage is unset — "local", the directory storage
// PVE creates by default on every node. It is file-based, so it can hold the
// content=import download that block storages (zfspool, lvm-thin) reject. A node
// whose "local" does not enable "import" content, or that wants a different
// file-based storage, sets image_storage explicitly (Preflight checks it).
const defaultImageStorage = "local"

// Timings. All are vars, not consts, so tests can shrink them and keep the suite
// fast rather than waiting on real minutes.
var (
	// agentPollInterval / agentWaitTimeout bound the guest-agent readiness wait:
	// a cloud image answers within a few seconds of boot, and a VM that has not
	// answered in three minutes is not booting.
	agentPollInterval = 2 * time.Second
	agentWaitTimeout  = 3 * time.Minute

	// apiTimeout bounds one API-backed call on a Provider method that takes no
	// context of its own (List, Get, Status, Preflight). Without it those would
	// inherit context.Background and a wedged endpoint would block the caller —
	// for the TUI, a board refresh — indefinitely.
	apiTimeout = 30 * time.Second

	// powerTimeout bounds a whole power operation, which is a PVE task plus (for
	// a start) the readiness wait, so it must comfortably exceed agentWaitTimeout.
	powerTimeout = 15 * time.Minute

	// attachResolveTimeout bounds the address lookup AttachArgv may have to do.
	// It is short on purpose: that method has no error return and is called on
	// the TUI's own update goroutine, so it trades completeness for not freezing
	// the board (the remote provider's AttachArgv makes an ssh round trip on the
	// same goroutine, so a bounded API call here is no new hazard).
	attachResolveTimeout = 10 * time.Second
)

// proxmoxProvider drives one POOL on one PVE node. The pool is the isolation
// boundary the whole design rests on — the API token is scoped to /pool/{pool},
// so a VM outside it is structurally unreachable rather than merely unlisted —
// and every field below is either that identity or a cache of what PVE told us
// about it.
type proxmoxProvider struct {
	provenanceMu sync.Mutex
	client       *pve.Client
	// host/node/pool/storage/bridge mirror the client's own configuration
	// because error messages must name them: a preflight failure that does not
	// say WHICH pool or storage it was looking for is a support ticket.
	host, node, pool, storage, bridge string

	// imageStorage is the FILE-BASED storage the one-time cloud-image download
	// lands on (content=import). It is deliberately SEPARATE from storage: the
	// download-url endpoint only accepts content=import on file-based storages
	// (dir/NFS/CIFS), which block storages like zfspool and lvm-thin reject — yet
	// those block storages are exactly what a VM's disks want. So the image is
	// downloaded here and the disk is imported onto `storage` from it (PVE's
	// import-from allows a source on a different storage than the target disk).
	// Empty in the config defaults to defaultImageStorage; see NewProxmox.
	imageStorage string

	// imageURL is the cloud image the base template is built from, and
	// imageFile is the filename derived from it (the "<imageStorage>:import/
	// <imageFile>" volid the download lands on). Both come from the profile's
	// base_image when set, or the built-in Debian default otherwise — see
	// NewProxmox. Kept as fields so one endpoint's custom
	// image cannot leak into another's build.
	imageURL, imageFile string
	// baseImageSHA256 is the expected checksum for the DEFAULT image, passed to
	// PVE's download-url so it verifies the download server-side. Empty for a
	// custom base_image (a user URL carries no pinned checksum here).
	baseImageSHA256 string

	// ciUser is the guest login user: the cloud-init ciuser this provider
	// configures at create time, and therefore the account every ssh, every scp,
	// and every guest home resolves against. It is the answer to HostUser (see
	// that method) and MUST stay the single source for both, or a VM would be
	// provisioned for one account and shelled into as another.
	ciUser string
	// identityPath is the private key file matching the public key cloud-init
	// installs for ciUser. Never key material.
	identityPath string

	// files is the local, per-endpoint state directory standing in for "the host
	// where limactl runs" (proxmoxfiles.go).
	files proxmoxFiles

	// runSSH executes a fully-built ssh/scp argv. It is a field, not a direct
	// exec call, so a test can assert the exact argv without a real ssh binary or
	// a real VM — the same rule internal/lima keeps for limactl.
	runSSH func(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) error

	// mu guards the caches below. They are read on the TUI's refresh path and
	// written by every lifecycle call, so a plain mutex is the honest tool.
	mu sync.Mutex
	// vmids is the name->VMID index (see the file header for why it exists and
	// why every use of it is verified).
	vmids map[string]int
	// ips is name->reachable guest address, invalidated on every power
	// transition.
	ips map[string]string
	// pins is name->what the marker says about the guest's SSH host key,
	// read in the same config fetch as the address and dropped with it
	// (proxmoxhostkey.go).
	pins map[string]guestPin
	// pinMu serializes recording host keys, so concurrent first connections to
	// one VM record it once.
	pinMu sync.Mutex
	// notices and noticeOut hold the one-time messages Noticer delivers.
	notices   []string
	noticeOut io.Writer
	// arch is the node's architecture ("x86_64"), cached because it cannot
	// change under a running node and every VM on the board wants it. Empty
	// means NOT YET KNOWN (or a token without Sys.Audit on the node), which the
	// tile renders as an absence rather than a guess — see nodeArch.
	arch string
	// lastUsed caches each stopped VM's last-used time by VMID; see
	// lastUsedAt in proxmoxtimes.go.
	lastUsed map[int]time.Time

	// cache holds the polled facts (the cluster listing, disk allocation, host
	// capacity, provenance markers, guest-agent backoff) that keep the board's
	// polling to a bounded number of requests — see proxmoxcache.go. Its zero
	// value is ready to use.
	cache proxmoxCache
}

var _ Provider = (*proxmoxProvider)(nil)
var _ MemoryReclaimer = (*proxmoxProvider)(nil)
var _ VMHostMemoryProvider = (*proxmoxProvider)(nil)

// NewProxmox builds the Proxmox provider for cfg. It performs NO network round
// trip: BuildFleet constructs one provider per enabled profile on the TUI's
// startup path, so a handshake here would make launching sand as slow as the
// least reachable endpoint. Everything that needs the API to answer lives in
// Preflight.
//
// Reading the token file is the one thing construction does touch, and
// deliberately: a missing or world-readable token file becomes a clear error
// binding at build time (profiles.LoadToken refuses one readable by group or
// other) instead of a confusing failure on first use. The token stops here — it
// is never stored on TargetConfig, whose fields Scope() folds into an identity
// the registry persists.
func NewProxmox(cfg TargetConfig) (Provider, error) {
	switch {
	case cfg.Host == "":
		return nil, errors.New("proxmox: profile has no host (the address the PVE API answers on)")
	case cfg.Node == "":
		return nil, errors.New("proxmox: profile has no node (PVE's own name for the node, e.g. \"pve\" — not the hostname you connect to)")
	case cfg.Pool == "":
		return nil, errors.New("proxmox: profile has no pool (the resource pool that scopes both the token and every VM sandbar creates)")
	case cfg.TokenFile == "":
		return nil, errors.New("proxmox: profile has no token_file (a path to a 0600 file holding the API token; the token itself is never stored in the profile)")
	}

	token, err := profiles.LoadToken(cfg.TokenFile)
	if err != nil {
		return nil, err // already phrased in terms of the token file
	}

	client, err := pve.New(pve.Config{
		Host:               cfg.Host,
		Node:               cfg.Node,
		TokenID:            token,
		InsecureSkipVerify: cfg.Insecure,
		CAFile:             cfg.CAFile,
	})
	if err != nil {
		return nil, err
	}

	// The guest login user defaults to this machine's user, matching what the
	// other providers do — but for a different and better reason: here sand
	// CREATES the account (cloud-init ciuser), so the default is a choice rather
	// than an observation of someone else's machine. See HostUser.
	ciUser := cfg.User
	if ciUser == "" {
		ciUser = vm.HostUser()
	}

	// The image-download storage is separate from the VM-disk storage (see the
	// imageStorage field's doc). An unset image_storage falls back to
	// defaultImageStorage — "local", the dir storage present on essentially every
	// PVE node — so a block-storage disk target (the common case) still has a
	// file-based place to stage the cloud-image import without extra config.
	imageStorage := cfg.ImageStorage
	if imageStorage == "" {
		imageStorage = defaultImageStorage
	}

	// Expand a leading ~ in identity_path exactly as LoadToken does for the token
	// file. This one value is used three ways — read as "<path>.pub" for cloud-init
	// and passed as ssh -i for the transport — none of which goes through a shell,
	// so a literal "~/.ssh/id_ed25519" would never resolve. Empty stays empty;
	// Preflight and readPublicKey report a missing key.
	identityPath, err := profiles.ExpandHome(cfg.IdentityPath)
	if err != nil {
		return nil, fmt.Errorf("proxmox: identity_path: %w", err)
	}

	// base_image lets a profile point at a golden image (e.g. one with
	// qemu-guest-agent baked in); "" uses the built-in Debian default. The
	// filename PVE stores the import under is derived from the URL, stripping any
	// query/fragment so "…/img.qcow2?sig=…" still names "img.qcow2".
	image, err := baseimage.PinnedManifest.ForArch("amd64") // PVE QEMU hosts are x86_64.
	if err != nil {
		return nil, fmt.Errorf("proxmox: pinned base image: %w", err)
	}
	baseURL, baseFile, baseSHA := image.URL, image.Filename, image.SHA256
	// PVE's import storage is a cache keyed only by filename. Release assets
	// deliberately keep a stable basename, so using it directly would make a
	// newer pinned release silently reuse an older qcow2 already on the node.
	// Keep the public URL unchanged, but make the node-local cache key immutable
	// with the manifest version.
	ext := path.Ext(baseFile)
	baseFile = strings.TrimSuffix(baseFile, ext) + "-" + baseimage.PinnedManifest.Version + ext
	if cfg.BaseImage != "" {
		baseURL = cfg.BaseImage
		name := baseURL
		if i := strings.IndexAny(name, "?#"); i >= 0 {
			name = name[:i]
		}
		baseFile = path.Base(name)
		baseSHA = "" // a custom image carries no pinned checksum
	}

	return &proxmoxProvider{
		client:          client,
		host:            cfg.Host,
		node:            cfg.Node,
		pool:            cfg.Pool,
		storage:         cfg.Storage,
		imageStorage:    imageStorage,
		imageURL:        baseURL,
		imageFile:       baseFile,
		baseImageSHA256: baseSHA,
		bridge:          cfg.Bridge,
		ciUser:          ciUser,
		identityPath:    identityPath,
		files:           newProxmoxFiles(proxmoxStateRoot(cfg)),
		runSSH:          execSSH,
		vmids:           map[string]int{},
		ips:             map[string]string{},
		pins:            map[string]guestPin{},
	}, nil
}

// --- name/VMID index and address cache ------------------------------------------

func (p *proxmoxProvider) cachedVMID(name string) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	id, ok := p.vmids[name]
	return id, ok
}

func (p *proxmoxProvider) setVMID(name string, vmid int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.vmids[name] = vmid
}

func (p *proxmoxProvider) cachedGuestIP(name string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ip, ok := p.ips[name]
	return ip, ok
}

func (p *proxmoxProvider) setGuestIP(name, ip string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ips[name] = ip
}

// cachedGuest returns name's cached address together with what its marker
// said about its host-key pin, read under one lock. Reading them separately
// would let a concurrent invalidation drop the pin between the two reads, and
// the address alone would then be connected to without one.
func (p *proxmoxProvider) cachedGuest(name string) (string, guestPin, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ip, ok := p.ips[name]
	return ip, p.pins[name], ok
}

// setGuest caches an address and its pin together, for the reason
// cachedGuest reads them together.
func (p *proxmoxProvider) setGuest(name, ip string, pin guestPin) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ips[name] = ip
	p.pins[name] = pin
}

// invalidateGuest drops a cached address. Every power transition calls it: a VM
// that stops and starts can come back on a different DHCP lease, and a cached
// address that outlives the boot sends every guest command to whoever holds that
// lease now.
func (p *proxmoxProvider) invalidateGuest(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.ips, name)
	delete(p.pins, name)
}

// forget drops everything cached about a name, for use after a delete: the VMID
// is immediately available for PVE to hand to someone else's VM. The polled
// caches go too — the listing still names the VM, and its disk allocation is
// about to be someone else's free space.
func (p *proxmoxProvider) forget(name string) {
	p.mu.Lock()
	delete(p.vmids, name)
	delete(p.ips, name)
	delete(p.pins, name)
	p.mu.Unlock()
	p.invalidateFleet()
	p.clearAgentFailure(name)
}

// setIndex replaces the whole name->VMID index from a fresh listing, and drops
// cached addresses for names the listing no longer contains. Replacing rather
// than merging is what keeps a deleted VM from lingering in the index.
func (p *proxmoxProvider) setIndex(index map[string]int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Keep the listing snapshot private to its caller: setVMID mutates the
	// shared cache while lookupVMID and List still read their snapshot.
	p.vmids = make(map[string]int, len(index))
	for name, id := range index {
		p.vmids[name] = id
	}
	for name := range p.ips {
		if _, ok := index[name]; !ok {
			delete(p.ips, name)
			delete(p.pins, name)
		}
	}
}

// --- discovery ------------------------------------------------------------------

// List returns every VM in the configured pool that this provider can actually
// act on. Two filters beyond the pool are applied, both deliberate:
//
//   - qemu only, which pve.ListVMs already does (the same query also returns LXC
//     containers, which sand does not manage).
//   - THIS node only. The client is bound to one node (every per-VM endpoint is
//     /nodes/{node}/qemu/{vmid}/…), so a pool member living on another node
//     would produce a tile whose every verb 404s. Hiding it is the lesser
//     surprise, and it re-appears the moment it is migrated back.
//
// A nameless VM is skipped for the same reason: sand's whole surface is
// name-keyed, and an unnamed tile has no verb that could address it.
func (p *proxmoxProvider) List() ([]vm.VM, error) {
	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()

	// The shared listing (proxmoxcache.go): the same fetch serves the
	// refresh's Provenance call and the heartbeats' memory readings.
	resources, err := p.listing(ctx, listingMaxAge)
	if err != nil {
		return nil, fmt.Errorf("proxmox: listing pool %q on node %s: %w", p.pool, p.node, err)
	}

	index := p.indexOf(resources)
	p.setIndex(index)

	// One index for the whole listing (see diskUsedByVMID), and cached
	// (diskUsedTTL), so a refresh does not pay for it at all most of the time.
	diskUsed := p.diskUsedIndex(ctx)
	arch := p.nodeArch(ctx)
	p.refreshLastUsedCache(resources, index)
	now := time.Now()
	lookups := lastUsedLookupsPerCall

	out := make([]vm.VM, 0, len(index))
	for _, r := range resources {
		// Emit exactly the resource the index chose for each name, so a listing
		// and a later Get can never disagree about which VM a name means.
		if id, ok := index[r.Name]; !ok || id != r.VMID {
			continue
		}
		v := p.resourceVM(r, diskUsed, arch, now)
		// Only a stopped VM has a last-used time. Get does not fill it: tiles
		// come from List, and Get's callers want live power state, not history.
		if r.Status == pveStopped {
			v.LastUsed, v.LastUsedUnknown = p.lastUsedAt(ctx, r.VMID, &lookups)
		}
		out = append(out, v)
	}
	return out, nil
}

// indexOf builds the name->VMID index from a listing. PVE permits two VMs to
// share a name; the LOWEST id wins, so repeated calls resolve an ambiguous name
// the same way every time rather than flipping between two VMs depending on the
// order the API happened to return them in.
func (p *proxmoxProvider) indexOf(resources []pve.VMResource) map[string]int {
	index := make(map[string]int, len(resources))
	for _, r := range resources {
		if r.Name == "" || r.Node != p.node {
			continue
		}
		if cur, ok := index[r.Name]; !ok || r.VMID < cur {
			index[r.Name] = r.VMID
		}
	}
	return index
}

// Get looks up ONE instance, and is emphatically not a scan of List: it resolves
// the name to a VMID and then reads that VM's own status endpoint. The interface
// documents why scanning is wrong, and the reasoning survives the change of
// backend — a listing describes the whole pool at one instant, while a caller
// asking about one VM wants that VM's live state, not a snapshot that another
// VM's in-flight clone can perturb.
//
// The name->VMID index is the one place a listing is legitimately involved,
// because PVE offers no lookup-by-name endpoint at all. It is consulted from
// cache, refreshed only when the cache cannot answer, and always verified
// against the VM's own reported name (see resolve).
func (p *proxmoxProvider) Get(name string) (vm.VM, error) {
	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()

	_, st, err := p.resolve(ctx, name)
	if err != nil {
		return vm.VM{}, err
	}
	return p.statusVM(name, st, p.diskUsedIndex(ctx), p.nodeArch(ctx), time.Now()), nil
}

// Status reports one instance's status in the vocabulary the UI and provisioner
// branch on.
func (p *proxmoxProvider) Status(name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()

	_, st, err := p.resolve(ctx, name)
	if err != nil {
		return "", err
	}
	return limaStatus(st.Status), nil
}

// resolve maps a name to its VMID and that VM's current status, returning
// vm.ErrNotFound when the pool holds no such VM — the sentinel every
// consumer already branches on, reused here on purpose: it is the interface's
// shared vocabulary, not a Lima implementation detail.
//
// The cached id is VERIFIED against the name the VM reports before it is
// returned. That check is the whole reason caching an id is safe: PVE allocates
// the lowest free VMID, so an id freed by a delete is reused within minutes, and
// an unverified cache would eventually address someone else's VM with power and
// delete calls. A mismatch (or a 404) drops the entry and re-resolves once from
// a fresh listing.
func (p *proxmoxProvider) resolve(ctx context.Context, name string) (int, pve.VMStatus, error) {
	if vmid, ok := p.cachedVMID(name); ok {
		st, err := p.client.GetStatus(ctx, vmid)
		switch {
		case err == nil && st.Name == name:
			return vmid, st, nil
		case err == nil, pve.IsNotFound(err):
			// The id no longer means this name: recycled, renamed, or deleted.
			p.forget(name)
		default:
			// Anything else (notably a 403) is the caller's to see verbatim; a
			// permission problem must never be reported as a missing VM.
			return 0, pve.VMStatus{}, fmt.Errorf("proxmox: reading %s (VMID %d): %w", name, vmid, err)
		}
	}

	vmid, err := p.lookupVMID(ctx, name)
	if err != nil {
		return 0, pve.VMStatus{}, err
	}
	st, err := p.client.GetStatus(ctx, vmid)
	if err != nil {
		if pve.IsNotFound(err) {
			return 0, pve.VMStatus{}, fmt.Errorf("%w: %s", vm.ErrNotFound, name)
		}
		return 0, pve.VMStatus{}, fmt.Errorf("proxmox: reading %s (VMID %d): %w", name, vmid, err)
	}
	if st.Name != name {
		// The listing raced a rename or a delete-and-recreate. Report absence
		// rather than acting on a VM the caller did not ask for.
		return 0, pve.VMStatus{}, fmt.Errorf("%w: %s", vm.ErrNotFound, name)
	}
	p.setVMID(name, vmid)
	return vmid, st, nil
}

// VMHostMemory returns PVE's host-side current-memory accounting for name,
// intentionally kept distinct from the guest's /proc/meminfo reading: they
// answer different questions and may be sampled at different times.
//
// It reads the `mem` the cluster listing already carries for every guest,
// NOT the VM's own status/current. The heartbeat asks this for every running
// VM every couple of seconds; a per-VM status read made that one request per
// VM per sample, the single largest load this provider put on a node. The
// shared listing (hostMemMaxAge) turns it into zero extra requests in steady
// state. Read-only, so it needs no VMID verification: the listing names each
// entry itself.
func (p *proxmoxProvider) VMHostMemory(ctx context.Context, name string) (int64, error) {
	resources, err := p.listing(ctx, hostMemMaxAge)
	if err != nil {
		return 0, err
	}
	// One pass applying indexOf's rule (this node, lowest VMID wins a shared
	// name) to the one name asked about. The heartbeat calls this per running
	// VM per sample, so building the whole fleet's index here would be
	// quadratic in the fleet on the polling path.
	var match *pve.VMResource
	for i := range resources {
		r := &resources[i]
		if r.Name == name && r.Node == p.node && (match == nil || r.VMID < match.VMID) {
			match = r
		}
	}
	if match == nil {
		return 0, fmt.Errorf("%w: %s", vm.ErrNotFound, name)
	}
	return max(match.Mem, 0), nil
}

// lookupVMID refreshes the index from the pool listing and returns name's id.
//
// It always fetches a LIVE listing rather than the polled one: it runs on a
// lifecycle path's cache miss — typically right after a clone, asking about
// the VM that clone just made — and a listing taken a second earlier does not
// contain it yet. It is not polled, so it costs the node nothing in steady
// state. It goes through the shared listing (invalidated first, so neither a
// cached listing nor a fetch already in flight can answer), which leaves the
// fresh listing cached for the next refresh instead of discarding it.
func (p *proxmoxProvider) lookupVMID(ctx context.Context, name string) (int, error) {
	p.invalidateListing()
	resources, err := p.listing(ctx, 0)
	if err != nil {
		return 0, fmt.Errorf("proxmox: looking up %q in pool %q: %w", name, p.pool, err)
	}
	index := p.indexOf(resources)
	p.setIndex(index)
	vmid, ok := index[name]
	if !ok {
		return 0, fmt.Errorf("%w: %s", vm.ErrNotFound, name)
	}
	return vmid, nil
}

// nodeArch returns the node's architecture, fetching it once and caching it.
//
// It is a NODE property, not a per-VM one, and that is not a shortcut: PVE's
// per-guest `arch` config key exists only for containers, and a QEMU guest runs
// the architecture of the node hosting it. So one reading answers for every VM
// in the pool, which is why this is worth caching rather than asking per VM (the
// alternative — the guest agent's guest-get-osinfo — costs a round trip per VM
// per refresh and cannot answer for a stopped one at all).
//
// A failed fetch returns "" and caches NOTHING, so the next List tries again.
// That is deliberate: "" means unknown, the board renders unknown as an absence,
// and a token that cannot Sys.Audit the node must not turn a missing reading
// into a permanent wrong one.
func (p *proxmoxProvider) nodeArch(ctx context.Context) string {
	p.mu.Lock()
	cached := p.arch
	p.mu.Unlock()
	if cached != "" {
		return cached
	}
	ns, err := p.client.NodeStatus(ctx)
	if err != nil {
		return ""
	}
	return p.setArch(ns.CurrentKernel.Machine)
}

// setArch records a node architecture read from any NodeStatus this provider
// already had to fetch — Preflight's and HostResources' — so the first List
// usually finds it cached rather than paying its own round trip. Returns the
// value for the caller's convenience.
func (p *proxmoxProvider) setArch(machine string) string {
	if machine == "" {
		return ""
	}
	p.mu.Lock()
	p.arch = machine
	p.mu.Unlock()
	return machine
}

// resourceVM converts a cluster-listing entry into sand's VM record. diskUsed
// is this call's storage-content index (see diskUsedIndex); a VM absent from
// it (the fetch failed, or it simply owns no volume yet) gets DiskUsed=="",
// the same "unknown" byteString already uses for Memory/Disk.
func (p *proxmoxProvider) resourceVM(r pve.VMResource, diskUsed map[int]int64, arch string, now time.Time) vm.VM {
	return vm.VM{
		Name:     r.Name,
		Status:   limaStatus(r.Status),
		CPUs:     int(r.CPUs),
		Memory:   byteString(r.MaxMem),
		Disk:     byteString(r.MaxDisk),
		DiskUsed: byteString(diskUsed[r.VMID]),
		// PVE gives a PROVISIONED size, never a usage — see vm.VM's field.
		DiskUsedIsAllocation: true,
		Arch:                 arch,
		Dir:                  p.instanceDir(r.Name),
		UpSince:              upSinceFromUptime(r.Uptime, now),
	}
}

// statusVM converts a single-VM status reading into sand's VM record.
// diskUsed is this call's storage-content index (see diskUsedIndex).
func (p *proxmoxProvider) statusVM(name string, st pve.VMStatus, diskUsed map[int]int64, arch string, now time.Time) vm.VM {
	return vm.VM{
		Name:                 name,
		Status:               limaStatus(st.Status),
		CPUs:                 int(st.CPUs),
		Memory:               byteString(st.MaxMem),
		Disk:                 byteString(st.MaxDisk),
		DiskUsed:             byteString(diskUsed[st.VMID]),
		DiskUsedIsAllocation: true, // provisioned, not used — see resourceVM
		Arch:                 arch,
		Dir:                  p.instanceDir(name),
		UpSince:              upSinceFromUptime(st.Uptime, now),
	}
}

// diskUsedIndex fetches this provider's configured storage's content listing
// ONCE and reduces it to each owning VM's disk usage (diskUsedByVMID). PVE
// hardcodes a running QEMU guest's own `disk` field to 0 in status/current —
// upstream literally writes `$d->{disk} = 0; # no info available` — and
// `maxdisk` is the boot disk's configured size, not actual allocation, so this
// listing is the only honest source. A failed fetch (storage down, a token
// without Datastore.Audit) degrades to the last good index, or a nil map
// before there is one — every VM's DiskUsed then falls back to byteString's ""
// ("unknown") — rather than failing the whole List/Get over a reading the UI
// already treats as optional; nothing new is cached on failure. A good index is
// cached for diskUsedTTL (proxmoxcache.go).
func (p *proxmoxProvider) diskUsedIndex(ctx context.Context) map[int]int64 {
	if p.storage == "" {
		return nil
	}
	c := &p.cache
	c.mu.Lock()
	prev, gen, fresh := c.disk.v, c.disk.gen, c.disk.fresh(diskUsedTTL)
	c.mu.Unlock()
	if fresh {
		return prev
	}

	items, err := p.client.StorageContent(ctx, p.storage)
	if err != nil {
		return prev
	}
	d := diskUsedByVMID(items)
	c.mu.Lock()
	c.disk.install(d, gen)
	c.mu.Unlock()
	return d
}

// diskUsedByVMID sums each owning VMID's "images"-content volumes (the boot
// disk and, where present, the cloud-init drive — both classified "images" by
// PVE) into a per-VM total allocated size. ISO/vztmpl/backup content and any
// volume with no owning VMID (a shared, unattached resource) are excluded.
//
// Indexed by owning VMID — which StorageContentItem reports directly — rather
// than by matching each volume's volid string: the volid's own shape
// ("vm-<vmid>-disk-N" for LVM-thin, "<vmid>/vm-<vmid>-disk-N.qcow2" for a
// dir-backed store, …) varies by storage plugin, so parsing it would be
// strictly more fragile than the field PVE already hands over.
func diskUsedByVMID(items []pve.StorageContentItem) map[int]int64 {
	out := make(map[int]int64, len(items))
	for _, it := range items {
		if it.VMID == 0 || it.Content != "images" {
			continue
		}
		out[it.VMID] += it.Size
	}
	return out
}

// instanceDir is the per-VM state directory, and it is the whole of what
// vm.VM.Dir means for this backend: a provider-OPAQUE handle, never a path a
// consumer may build on. A Proxmox VM keeps nothing on this machine, so the
// directory holds only sand's own state about it — which is precisely what every
// consumer of Dir (the disk sampler, the up-since probe) is reaching for anyway.
// The VMID lives in the index, not here, so nothing outside this file can grow a
// dependency on PVE's addressing.
func (p *proxmoxProvider) instanceDir(name string) string {
	return filepath.Join(p.files.LimaHome(), name)
}

// limaStatus maps PVE's status vocabulary onto the exact strings sand already
// branches on — the UI's status bands and the provisioner's guards compare
// against "Running" and "Stopped" literally, so a lower-case passthrough would
// silently colour every tile as unknown. Anything PVE reports that is not one of
// the two is capitalised and passed through rather than forced into one of them:
// an unfamiliar state should read as unfamiliar, not as a comfortable lie.
func limaStatus(status string) string {
	switch status {
	case pveRunning:
		return "Running"
	case pveStopped:
		return "Stopped"
	case "":
		return ""
	default:
		return strings.ToUpper(status[:1]) + status[1:]
	}
}

// byteString renders a byte count the way vm.VM.Memory and vm.VM.Disk carry it —
// a decimal string the UI parses and humanizes. Zero becomes "" (unknown) rather
// than "0", so a figure PVE did not report renders as an absence instead of as a
// VM with no memory.
func byteString(n int64) string {
	if n <= 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

// --- power ----------------------------------------------------------------------

// The exported power verbs are the user's: the board's start and stop keys,
// stop-all and the CLI reach them. They, and only they, carry the power state
// into start-at-boot (followPower). The internal start/stop calls made while
// building a base or a clone are not the user choosing a power state, and a
// clone's flag is written by applyCloudInitIdentity anyway.

func (p *proxmoxProvider) Start(name string) error {
	return p.StartStreaming(context.Background(), name, nil)
}

func (p *proxmoxProvider) StartStreaming(ctx context.Context, name string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, powerTimeout)
	defer cancel()
	if err := p.start(ctx, name, out); err != nil {
		return err
	}
	p.followPower(ctx, name, true, out)
	return nil
}

func (p *proxmoxProvider) Stop(name string) error {
	return p.StopStreaming(context.Background(), name, nil)
}

func (p *proxmoxProvider) StopStreaming(ctx context.Context, name string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, powerTimeout)
	defer cancel()
	if err := p.stop(ctx, name, out); err != nil {
		return err
	}
	p.followPower(ctx, name, false, out)
	return nil
}

// followPower sets a VM's onboot flag to match the power state sandbar just put
// it in, when the VM's recorded config asks for that (BootFollowsPower, with
// start-at-boot not disabled). After a Proxmox host reboot, the VMs that were
// running come back and the ones the user stopped stay down.
//
// It runs only after a successful start or stop. A start whose readiness wait
// failed may still have powered the VM on; its flag is left alone, and the
// next successful start or stop corrects it.
//
// The config is read once and written only when the flag differs, so a VM
// without the setting costs one extra GET per power verb and never a write.
// This is a lifecycle verb, not the polling path.
//
// A failure is reported to out and otherwise swallowed. The power change the
// user asked for has already happened; failing the verb would report a VM that
// did start (or stop) as one that did not. The cost of a missed write is a
// stale boot flag, which the next start or stop corrects.
func (p *proxmoxProvider) followPower(ctx context.Context, name string, running bool, out io.Writer) {
	// start and stop have just verified and cached this VMID.
	vmid, ok := p.cachedVMID(name)
	if !ok {
		return
	}
	cfg, err := p.client.GetConfig(ctx, vmid)
	if err != nil {
		progress(out, "warning: could not read %s's config to update start at boot: %v\n", name, err)
		return
	}
	// Checked again against the config itself, so a VMID recycled since the
	// power call can never have its boot flag changed on our behalf.
	if got, _ := cfg["name"].(string); got != name {
		return
	}
	desc, _ := cfg["description"].(string)
	pv, ok := decodeProvenanceBlock(desc)
	if !ok || !pv.Config.BootFollowsPower || pv.Config.DisableStartAtBoot {
		return
	}
	want := "0"
	if running {
		want = "1"
	}
	if onbootValue(cfg["onboot"]) == want {
		return
	}
	if err := p.client.SetConfigSync(ctx, vmid, url.Values{"onboot": {want}}); err != nil {
		progress(out, "warning: could not update %s's start at boot: %v\n", name, err)
		return
	}
	if running {
		progress(out, "%s will start when the Proxmox host boots\n", name)
	} else {
		progress(out, "%s will stay stopped when the Proxmox host boots\n", name)
	}
}

// onbootValue normalises PVE's onboot config value to "0" or "1". PVE returns
// it as a JSON number; a string is accepted too. An absent key is PVE's
// default, off.
func onbootValue(v any) string {
	switch v := v.(type) {
	case float64:
		if v != 0 {
			return "1"
		}
	case string:
		if v != "" && v != "0" {
			return "1"
		}
	}
	return "0"
}

// start boots a VM and does not return until sand can actually USE it: the PVE
// task has finished, the guest agent answers, and net0 has an address. That is
// the same contract `limactl start` keeps (it returns when the instance is
// ssh-ready), and it is what lets a caller shell in on the next line. Returning
// at "the task finished" would hand back a VM whose address is not yet knowable.
//
// The buffered and streaming forms share this one implementation so the two can
// never drift; out is nil for the buffered form.
func (p *proxmoxProvider) start(ctx context.Context, name string, out io.Writer) error {
	vmid, st, err := p.resolve(ctx, name)
	if err != nil {
		return err
	}
	// Drop any cached address BEFORE the boot, not after: the VM may come back
	// on a different lease, and a reader racing the boot must not see the old one.
	p.invalidateGuest(name)
	// A fresh boot gets a fresh chance at its guest agent, and the listing the
	// board draws from must show the new power state on the very next refresh.
	p.clearAgentFailure(name)
	defer p.invalidateListing()

	if st.Status != pveRunning {
		progress(out, "Starting %s (VMID %d) on node %s\n", name, vmid, p.node)
		upid, err := p.client.StartVM(ctx, vmid)
		if err != nil {
			return fmt.Errorf("proxmox: starting %s: %w", name, err)
		}
		if err := p.client.WaitTask(ctx, upid.Raw); err != nil {
			return fmt.Errorf("proxmox: starting %s: %w", name, err)
		}
	} else {
		// Already running: PVE rejects a start against a running VM, and
		// `limactl start` on a running instance is a no-op, so confirm
		// readiness instead of issuing a call that can only fail.
		progress(out, "%s is already running\n", name)
	}

	progress(out, "Waiting for %s's guest agent\n", name)
	if err := p.waitAgent(ctx, vmid, name, out); err != nil {
		// Remembered, so the board's own address lookups (heartbeat, sweep)
		// do not go straight back to asking an agent that just failed.
		if isAgentFailure(err) {
			p.noteAgentFailure(name, err)
		}
		return err
	}
	progress(out, "Resolving %s's address\n", name)
	ip, pin, err := p.waitGuestIP(ctx, vmid, name)
	if err != nil {
		return err
	}
	p.setGuest(name, ip, pin)
	progress(out, "%s is up at %s\n", name, ip)
	return nil
}

// stop shuts a VM down gracefully — PVE's "shutdown", which asks the guest via
// ACPI/the agent, rather than "stop", which is the equivalent of pulling the
// power. Delete's force path is the one place the hard stop is used, because
// there the disk is about to be destroyed anyway.
func (p *proxmoxProvider) stop(ctx context.Context, name string, out io.Writer) error {
	vmid, st, err := p.resolve(ctx, name)
	if err != nil {
		return err
	}
	p.invalidateGuest(name)
	defer p.invalidateListing()

	if st.Status == pveStopped {
		progress(out, "%s is already stopped\n", name)
		return nil
	}
	progress(out, "Shutting down %s (VMID %d)\n", name, vmid)
	upid, err := p.client.ShutdownVM(ctx, vmid)
	if err != nil {
		return fmt.Errorf("proxmox: shutting down %s: %w", name, err)
	}
	if err := p.client.WaitTask(ctx, upid.Raw); err != nil {
		return fmt.Errorf("proxmox: shutting down %s: %w", name, err)
	}
	progress(out, "%s is stopped\n", name)
	return nil
}

// Delete destroys a VM and everything attached to it (purge=1 also removes it
// from backup jobs and HA resources, so no orphaned reference is left behind
// pointing at a VMID PVE is about to reuse).
//
// A running VM is refused unless force is set, mirroring limactl. With force it
// is hard-stopped first: PVE will not delete a running VM, and a graceful
// shutdown that the guest ignores would leave the caller waiting on a VM it has
// already asked to destroy.
func (p *proxmoxProvider) Delete(name string, force bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), powerTimeout)
	defer cancel()

	vmid, st, err := p.resolve(ctx, name)
	if err != nil {
		return err
	}
	if st.Status != pveStopped {
		if !force {
			return fmt.Errorf("proxmox: %s is %s; stop it before deleting it", name, limaStatus(st.Status))
		}
		upid, err := p.client.StopVM(ctx, vmid)
		if err != nil {
			return fmt.Errorf("proxmox: stopping %s before delete: %w", name, err)
		}
		if err := p.client.WaitTask(ctx, upid.Raw); err != nil {
			return fmt.Errorf("proxmox: stopping %s before delete: %w", name, err)
		}
	}

	upid, err := p.client.DeleteVM(ctx, vmid, true)
	if err != nil {
		return fmt.Errorf("proxmox: deleting %s: %w", name, err)
	}
	if err := p.client.WaitTask(ctx, upid.Raw); err != nil {
		return fmt.Errorf("proxmox: deleting %s: %w", name, err)
	}

	p.forget(name)
	// Best-effort: the local state directory describes a VM that no longer
	// exists. Failing the delete over it would be reporting failure for an
	// operation that succeeded on the only host that matters.
	_ = os.RemoveAll(p.instanceDir(name))
	return nil
}

// --- readiness ------------------------------------------------------------------

// permanentError marks a failure a poll loop must not retry. It exists because
// the two loops below face errors that look transient (an HTTP 500, a refusal)
// but never resolve: a 403 will still be a 403 in three minutes, and a VM with
// no guest agent configured will never grow one.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

func permanentFailure(err error) error { return permanentError{err: err} }

func isPermanentFailure(err error) bool {
	var pe permanentError
	return errors.As(err, &pe)
}

// pollUntil calls fn until it succeeds, the deadline passes, or fn reports a
// permanent failure — in which case it returns IMMEDIATELY. On timeout it
// returns fn's last error, so the report says what it was still waiting for
// rather than "timed out".
func pollUntil(ctx context.Context, timeout time.Duration, fn func(context.Context) error) error {
	deadline := time.Now().Add(timeout)
	for {
		err := fn(ctx)
		if err == nil {
			return nil
		}
		if isPermanentFailure(err) {
			return err
		}
		if !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(agentPollInterval):
		}
	}
}

// waitAgent blocks until vmid's qemu-guest-agent answers a ping.
//
// The classification is the whole point, and one arm of it is the reason this
// function is not three lines of retry:
//
//   - A PERMISSION error (401/403) aborts immediately. This is the canonical
//     failure mode in comparable tools — the readiness predicate treated a 403 as
//     "not ready yet" and the operation hung until the user killed it, instead of
//     naming a privilege that takes one command to grant. PVE puts a bare 403's
//     only detail in the HTTP reason phrase, which pve.APIError carries, so the
//     wrapped error still says "Forbidden".
//   - "not-configured" aborts immediately: a VM with no agent will never answer,
//     and sand cannot discover its address without one.
//   - "vm-stopped", "agent-down" and "timeout" are exactly what a VM that is
//     still booting reports, and are retried.
func (p *proxmoxProvider) waitAgent(ctx context.Context, vmid int, name string, out io.Writer) error {
	return pollUntil(ctx, agentWaitTimeout, func(ctx context.Context) error {
		err := p.client.AgentPing(ctx, vmid)
		if err == nil {
			return nil
		}
		if pve.IsPermission(err) {
			return permanentFailure(fmt.Errorf("proxmox: %s: the API token does not have permission to reach the guest agent — grant it VM.GuestAgent.Audit on /pool/%s: %w", name, p.pool, err))
		}
		if pve.AgentUnavailableReason(err) == "not-configured" {
			return permanentFailure(fmt.Errorf("proxmox: %s has no qemu guest agent configured, so its address can never be discovered — set agent=1 on the VM and install qemu-guest-agent in the image: %w", name, err))
		}
		return fmt.Errorf("proxmox: waiting for %s's guest agent: %w", name, err)
	})
}

// waitGuestIP blocks until net0 has a routable address. It is a separate wait
// from waitAgent on purpose: the agent answers as soon as it starts, which is
// routinely BEFORE DHCP has handed the guest a lease, so treating a ping as
// "ready" would return a VM whose address is still unknowable a moment later.
// A permission failure aborts immediately here for the same reason it does there.
func (p *proxmoxProvider) waitGuestIP(ctx context.Context, vmid int, name string) (string, guestPin, error) {
	var ip string
	var pin guestPin
	err := pollUntil(ctx, agentWaitTimeout, func(ctx context.Context) error {
		var err error
		ip, pin, err = p.resolveGuestIP(ctx, vmid, name)
		if err != nil && pve.IsPermission(err) {
			return permanentFailure(err)
		}
		return err
	})
	return ip, pin, err
}

// --- guest address discovery ----------------------------------------------------

// guestIP resolves name's reachable address, from cache when possible — and
// refuses to hand out an address another VM in the pool is ALSO claiming
// (guardSharedAddress).
//
// A background poll (AsPoll: the heartbeat and the checkout sweep) is not let
// through to a VM whose guest agent just failed until its backoff expires
// (agentBackoff, proxmoxcache.go); without that an agent-less VM would cost a
// status read, a config read and a failing agent call every time either one
// retried its connection. Everything else — a shell, paste, copy or port
// forward the user asked for — ignores the backoff: a VM started from outside
// this process (the PVE web UI, another controller) keeps the backoff the
// polling ran up while it booted, so honouring it there would refuse the
// user's shell for up to agentBackoffMax after the agent had come up. Every
// lookup's result still feeds the backoff.
func (p *proxmoxProvider) guestIP(ctx context.Context, name string) (string, error) {
	ip, _, err := p.guestAddr(ctx, name)
	return ip, err
}

// guestAddr is guestIP with the VM's host-key pin, resolved and cached
// together with the address (see cachedGuest).
func (p *proxmoxProvider) guestAddr(ctx context.Context, name string) (string, guestPin, error) {
	ip, pin, ok := p.cachedGuest(name)
	if !ok {
		if isPoll(ctx) {
			if err := p.agentBackoffErr(name); err != nil {
				return "", guestPin{}, err
			}
		}
		vmid, _, err := p.resolve(ctx, name)
		if err != nil {
			return "", guestPin{}, err
		}
		if ip, pin, err = p.resolveGuestIP(ctx, vmid, name); err != nil {
			if isAgentFailure(err) {
				p.noteAgentFailure(name, err)
			}
			return "", guestPin{}, err
		}
		p.clearAgentFailure(name)
		p.setGuest(name, ip, pin)
	}
	if err := p.guardSharedAddress(ctx, name, ip); err != nil {
		return "", guestPin{}, err
	}
	return ip, pin, nil
}

// guardSharedAddress refuses to use an address that two VMs are BOTH claiming,
// because a connection to it is a coin flip: ssh reaches whichever guest most
// recently won the ARP fight, the ephemeral host-key posture (sshHost) means
// nothing detects the swap, and sand would happily stream one VM's provisioning
// — secrets included — into the other. Observed for real: two clones of a
// template that still carried its build's /etc/machine-id presented the same
// systemd-networkd DHCP client identity, the DHCP server handed BOTH the same
// lease, and every guest probe flapped between them. buildBaseTemplate now
// strips that identity (generalizeScript), but templates built before it — and
// any future identity collision — must fail loudly here, naming both VMs, not
// as an endless silent reconnect loop.
//
// A cached claimant is re-resolved before being believed: its entry may simply
// be stale (a lease that moved without a power transition, the one case
// invalidateGuest cannot see). A claimant whose fresh resolution fails is
// dropped rather than condemned — a stopped or unreachable guest is not
// answering on this address.
func (p *proxmoxProvider) guardSharedAddress(ctx context.Context, name, ip string) error {
	other := p.otherClaimant(name, ip)
	if other == "" {
		return nil
	}
	vmid, ok := p.cachedVMID(other)
	if !ok {
		p.invalidateGuest(other)
		return nil
	}
	fresh, pin, err := p.resolveGuestIP(ctx, vmid, other)
	if err != nil {
		p.invalidateGuest(other)
		return nil
	}
	p.setGuest(other, fresh, pin)
	if fresh != ip {
		return nil
	}
	return fmt.Errorf("proxmox: %s and %s both report the guest address %s, so a connection to it could reach either VM and sandbar refuses to use it. "+
		"Their DHCP server handed one lease to both because they share a DHCP client identity — an /etc/machine-id inherited from the template they were cloned from. "+
		"Recreate them from a rebuilt base (which now resets that identity), or run `truncate -s 0 /etc/machine-id` in each guest and reboot it", name, other, ip)
}

// otherClaimant returns another cached name currently mapped to ip, or "".
func (p *proxmoxProvider) otherClaimant(name, ip string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for n, cached := range p.ips {
		if n != name && cached == ip {
			return n
		}
	}
	return ""
}

// resolveGuestIP asks the guest agent for the VM's address, matching the
// interface by its MAC against net0 rather than by name. Every clause of that
// sentence is load-bearing, and each one is a way a name-based or first-match
// implementation silently picks the wrong address:
//
//   - Interface naming is not stable across images (eth0, ens18, enp6s18), so
//     there is no name to match on.
//   - `lo` is ALWAYS present and always carries an address.
//   - IPv6 link-local (fe80::/10) is always present on an up interface and is
//     never routable from the machine running sand.
//   - An interface that is up but unaddressed omits the ip-addresses key
//     ENTIRELY rather than returning an empty array, so a nil slice is normal
//     input, not a malformed response.
//   - A VM may legitimately have more interfaces than net0 (a second NIC, a
//     docker bridge, a VPN), each with a perfectly plausible global address that
//     sand cannot reach.
//
// The MAC comes from the VM's own config, and the comparison is
// case-insensitive: PVE renders it upper case in net0 while the guest agent
// reports it lower case.
//
// None of this authenticates the address. The guest agent answers from inside
// the guest, which can put its own MAC beside any address it likes, so the
// result is only where to try: the host key pinned in the VM's marker, which
// the same config read returns, is what decides whether the machine there is
// the guest (proxmoxhostkey.go).
func (p *proxmoxProvider) resolveGuestIP(ctx context.Context, vmid int, name string) (string, guestPin, error) {
	cfg, err := p.client.GetConfig(ctx, vmid)
	if err != nil {
		return "", guestPin{}, fmt.Errorf("proxmox: reading %s's network configuration: %w", name, err)
	}
	net0, _ := cfg["net0"].(string)
	mac := net0MAC(net0)
	if mac == "" {
		return "", guestPin{}, fmt.Errorf("proxmox: %s has no MAC address on net0 (net0=%q), so its guest interface cannot be identified", name, net0)
	}
	var pin guestPin
	desc, _ := cfg["description"].(string)
	if pv, ok := decodeProvenanceBlock(desc); ok {
		pin = guestPin{managed: true, keys: pv.HostKeys}
	}

	ifaces, err := p.client.AgentNetworkGetInterfaces(ctx, vmid)
	if err != nil {
		return "", guestPin{}, fmt.Errorf("proxmox: asking %s's guest agent for its network interfaces: %w", name, err)
	}
	for _, ifc := range ifaces {
		if !strings.EqualFold(ifc.HardwareAddress, mac) {
			continue
		}
		if ip := firstRoutable(ifc.IPAddresses); ip != "" {
			return ip, pin, nil
		}
		return "", guestPin{}, fmt.Errorf("proxmox: %s's net0 interface (%s) has no routable address yet", name, mac)
	}
	return "", guestPin{}, fmt.Errorf("proxmox: %s's guest agent reports no interface with net0's MAC (%s)", name, mac)
}

// isMACAddress reports whether s is a colon-separated 48-bit MAC
// ("BC:24:11:AA:BB:CC"). Hand-rolled rather than a regexp because it runs on
// every field of every net0 parse and the shape is fixed: six hex pairs, five
// colons, seventeen characters.
func isMACAddress(s string) bool {
	if len(s) != 17 {
		return false
	}
	for i, r := range s {
		if i%3 == 2 {
			if r != ':' {
				return false
			}
			continue
		}
		if !isHexDigit(r) {
			return false
		}
	}
	return true
}

func isHexDigit(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

// net0MAC extracts the MAC from a PVE net0 config value, lower-cased for
// comparison. The value is a comma-separated key=value list whose FIRST key is
// usually the NIC model — "virtio=BC:24:11:AA:BB:CC,bridge=vmbr0" — but may
// instead spell the model separately and carry "macaddr=…". Rather than
// enumerate every model PVE supports (and silently return nothing the day it
// adds one), any value shaped like a MAC is taken as the MAC.
func net0MAC(net0 string) string {
	for _, field := range strings.Split(net0, ",") {
		_, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		if isMACAddress(value) {
			return strings.ToLower(value)
		}
	}
	return ""
}

// firstRoutable picks the address sand can actually reach from a guest
// interface's list, preferring IPv4.
//
// The filter is netip's own classification rather than a string prefix test:
// IsGlobalUnicast excludes loopback, multicast, the unspecified address, AND
// link-local unicast — both fe80::/10 and 169.254.0.0/16, the latter being the
// address a guest gives itself when DHCP has NOT answered (reachable-looking and
// useless). IPv4 is preferred because that is what a typical VM subnet routes;
// an IPv6-only guest still works via the fallback.
func firstRoutable(addrs []pve.IPAddress) string {
	var v6 string
	for _, a := range addrs {
		ip, err := netip.ParseAddr(a.IPAddress)
		if err != nil {
			continue
		}
		ip = ip.Unmap() // a 4-in-6 address is an IPv4 address
		if !ip.IsGlobalUnicast() {
			continue
		}
		if ip.Is4() {
			return ip.String()
		}
		if v6 == "" {
			v6 = ip.String()
		}
	}
	return v6
}

// --- guest transport ------------------------------------------------------------

// sshHost builds the ssh connection identity for one guest address. It is
// constructed per call rather than cached because the host varies per VM (and
// can change across a boot); that costs nothing meaningful, and OpenSSH
// connection multiplexing still shares one authenticated channel per target
// because the control socket is keyed by ssh's own hash of the target (and,
// for a pinned guest, by the pin).
//
// keys is the guest's pinned host key (Provenance.HostKeys). With one, ssh
// checks the host strictly against it and nothing else; see proxmoxhostkey.go.
// Without one (the base VM while its template is built, or a VM with no
// marker) the throwaway-guest posture below applies, as it always did.
//
// The port is deliberately not configurable: the guest's sshd is the one
// cloud-init provisions, on 22. TargetConfig.Port belongs to the remote-Lima
// provider's hop, which has no counterpart here.
func (p *proxmoxProvider) sshHost(name, host, keys string) (*sshx.Conn, error) {
	var knownHosts, alias string
	if keys != "" {
		var err error
		if knownHosts, err = p.knownHostsFile(name, keys); err != nil {
			return nil, err
		}
		alias = hostKeyAlias(name)
	}
	return sshx.New(sshx.Config{
		Host:         host,
		User:         p.ciUser,
		IdentityPath: p.identityPath,
		// The guest trusts EXACTLY ONE key: the identity_path public half sand had
		// cloud-init install for the login user. Every other key the ssh agent or
		// ssh_config would volunteer is certain to be refused, and offering them is
		// not merely wasteful — the guest's sshd disconnects at MaxAuthTries (6 by
		// default), so a locked agent key turns a clean "Permission denied" into
		// "Too many authentication failures", and an agent holding six or more keys
		// can burn the whole budget before ssh ever offers the right one, failing a
		// correctly-provisioned guest. See IdentitiesOnly.
		IdentitiesOnly: true,
		// A guest is a VM sand just created, reached at whatever IP the DHCP lease
		// handed out — an address a prior, now-deleted VM likely used, presenting a
		// different host key. Without this the FIRST provisioning ssh blocks on
		// OpenSSH's interactive host-key prompt (which the TUI cannot answer, so it
		// hangs and then fails "Host key verification failed"), and a rebuilt VM on
		// a recycled IP would trip the changed-key hard stop. See EphemeralHostKeys.
		// A pinned guest ignores it: its key is checked by name, not address.
		EphemeralHostKeys: true,
		// The guest runs a coding agent, and the operator's ssh_config may say
		// `ForwardAgent yes`; the guest's ~/.ssh/rc and tmux config would then hand
		// that agent to every pane. See DenyForwarding.
		DenyForwarding: true,
		KnownHostsFile: knownHosts,
		HostKeyAlias:   alias,
	}), nil
}

// guestArgv builds the ssh argv that runs argv inside name's guest, and returns
// the connection it was built for, and its address, alongside it. The caller
// needs those to explain an ssh-level failure (see guestError): whether ssh
// refused the host key, and whether a transport log was being written and where.
func (p *proxmoxProvider) guestArgv(ctx context.Context, name string, tty bool, argv ...string) ([]string, *sshx.Conn, string, error) {
	h, ip, err := p.guestConn(ctx, name)
	if err != nil {
		return nil, nil, "", err
	}
	// SSHArgvCtx, not SSHArgv: a caller that marked its context WithoutMux (the
	// board's long-lived heartbeat and sweep) must get its own connection rather
	// than share the control master every other guest command rides.
	return h.SSHArgvCtx(ctx, tty, argv...), h, ip, nil
}

// transportError annotates ssh's own 255 so a transport failure stops reading as
// a guest failure.
//
// Without this, a create that lost its connection during a long silent task
// surfaces as a bare "exit status 255" attached to whatever phase was running —
// which invites debugging the Ansible task that happened to be on screen, when
// the task never reported anything at all. The annotation says which layer
// failed, and names the two env vars that make the NEXT occurrence
// self-diagnosing instead of leaving the same two-line trace.
func transportError(err error, h *sshx.Conn) error {
	if !sshx.IsTransportFailure(err) {
		return err
	}
	detail := "the ssh transport failed, not the guest command: the connection to the guest dropped, or the remote command was killed by a signal. " +
		"Nothing the guest printed is missing — it never reported a failure"
	if h != nil {
		if path := h.DebugLogPath(); path != "" {
			return fmt.Errorf("%w: %s. The ssh debug log for this connection is at %s", err, detail, path)
		}
	}
	return fmt.Errorf("%w: %s. Re-run with SAND_SSH_DEBUG=1 for an ssh protocol log, and SAND_KEEP_FAILED=1 to keep the VM for inspection", err, detail)
}

// Shell runs argv in the guest with stdout and stderr MERGED into out for live
// display.
//
// No PTY is requested even when argv is empty: out is a pipe here, not a
// terminal, and a remote PTY would fold stderr into stdout at the kernel and
// translate newlines into CRLF, corrupting exactly the output the caller is
// reading. The one path that genuinely needs a terminal is the interactive
// attach, which the caller execs against its own TTY (see AttachArgv).
func (p *proxmoxProvider) Shell(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error {
	full, h, ip, err := p.guestArgv(ctx, name, false, argv...)
	if err != nil {
		return err
	}
	stderr := &stderrWatch{w: out}
	if err := p.runSSH(ctx, full, stdin, out, stderr); err != nil {
		return p.guestError(err, h, name, ip, stderr.buf.Bytes())
	}
	return nil
}

// ShellStreamOut streams the guest command's stdout ONLY to out, keeping stderr
// out of the payload (it is folded into the error) so a binary stream — a
// `tar -czf -` piped into an archive — cannot be corrupted by a warning.
func (p *proxmoxProvider) ShellStreamOut(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error {
	full, h, ip, err := p.guestArgv(ctx, name, false, argv...)
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	if err := p.runSSH(ctx, full, stdin, out, &stderr); err != nil {
		return foldStderr(p.guestError(err, h, name, ip, stderr.Bytes()), stderr.Bytes())
	}
	return nil
}

// ShellOut returns the guest command's stdout, with stderr kept separate for the
// same reason ShellStreamOut does: every caller of this parses what it gets back.
func (p *proxmoxProvider) ShellOut(ctx context.Context, name string, argv ...string) ([]byte, error) {
	full, h, ip, err := p.guestArgv(ctx, name, false, argv...)
	if err != nil {
		return nil, err
	}
	var stdout, stderr bytes.Buffer
	if err := p.runSSH(ctx, full, nil, &stdout, &stderr); err != nil {
		return stdout.Bytes(), foldStderr(p.guestError(err, h, name, ip, stderr.Bytes()), stderr.Bytes())
	}
	return stdout.Bytes(), nil
}

const reclaimMemoryScript = "sync && echo 3 > /proc/sys/vm/drop_caches"

// ReclaimMemory asks the guest kernel to flush dirty data and discard its
// reclaimable caches. Proxmox is the only backend that implements this optional
// capability because this guest operation is known to reduce its host-side VM
// footprint. It uses the same direct guest SSH and sudo pattern as other
// privileged Proxmox guest operations; no PVE API or VM configuration changes
// are involved.
func (p *proxmoxProvider) ReclaimMemory(ctx context.Context, name string) error {
	if err := p.Shell(ctx, name, nil, io.Discard, "sudo", "bash", "-c", reclaimMemoryScript); err != nil {
		return fmt.Errorf("proxmox: reclaim memory for %s: %w", name, err)
	}
	return nil
}

// Copy transfers between the host and a guest with scp. Either endpoint may be
// one this provider's GuestPath produced, in either of its two forms (see
// GuestPath), and a plain host path passes through untouched.
func (p *proxmoxProvider) Copy(ctx context.Context, out io.Writer, recursive bool, src, dst string) error {
	src, srcGuest, err := p.resolveEndpoint(ctx, src)
	if err != nil {
		return err
	}
	dst, dstGuest, err := p.resolveEndpoint(ctx, dst)
	if err != nil {
		return err
	}
	guest := srcGuest
	if guest.h == nil {
		guest = dstGuest
	}
	// scp's endpoints carry their own targets, so this connection identity
	// contributes only the flags (identity file, host-key pin, multiplexing).
	// An endpoint that arrived already resolved names no VM, so it gets the
	// unpinned flags; this provider's own GuestPath never produces one.
	h := guest.h
	if h == nil {
		if h, err = p.sshHost("", "", ""); err != nil {
			return err
		}
	}
	stderr := &stderrWatch{w: out}
	if err := p.runSSH(ctx, h.SCPArgv(recursive, src, dst), nil, out, stderr); err != nil {
		return p.guestError(err, h, guest.name, guest.ip, stderr.buf.Bytes())
	}
	return nil
}

// copyGuest is the guest a Copy endpoint named, with the connection resolved
// for it. A zero value means the endpoint was a host path or already resolved.
type copyGuest struct {
	name, ip string
	h        *sshx.Conn
}

// GuestPath forms a transport endpoint for Copy: always the DEFERRED
// `<name>:<path>` form, which Copy resolves.
//
// Deferring keeps the VM's identity attached to the endpoint. Copy needs the
// name, not just an address, to check the guest's pinned host key; an endpoint
// already rendered as scp's `user@host:path` would have lost it. It also keeps
// the lookup off this method, which has no error return and no context and is
// called on the TUI's update goroutine, where an API round trip would freeze
// the board. The deferred form is also what the user sees in the transfer log,
// and `web:/home/dev` reads exactly as it does for local Lima.
func (p *proxmoxProvider) GuestPath(name, path string) string {
	return name + ":" + path
}

// resolveEndpoint turns whichever endpoint form Copy was handed into one scp
// understands, and reports the guest it resolved (zero when the endpoint was a
// host path or was already resolved).
//
// The three cases are distinguished exactly as Lima's copy endpoints are: a
// colon whose left side contains no slash is a guest endpoint, so an absolute
// host path can never be mistaken for one. An '@' on that left side means the
// endpoint already names a user and host.
func (p *proxmoxProvider) resolveEndpoint(ctx context.Context, endpoint string) (string, copyGuest, error) {
	i := strings.IndexByte(endpoint, ':')
	if i <= 0 || strings.ContainsAny(endpoint[:i], "/@") {
		return endpoint, copyGuest{}, nil
	}
	name, path := endpoint[:i], endpoint[i+1:]
	h, ip, err := p.guestConn(ctx, name)
	if err != nil {
		return "", copyGuest{}, err
	}
	return guestEndpoint(p.ciUser, ip, path), copyGuest{name: name, ip: ip, h: h}, nil
}

// guestEndpoint renders scp's `user@host:path`, bracketing an IPv6 literal.
// Without the brackets scp reads the address's own colons as the host/path
// separator and fails on a perfectly valid address.
func guestEndpoint(user, ip, path string) string {
	if addr, err := netip.ParseAddr(ip); err == nil && addr.Is6() && !addr.Is4In6() {
		return user + "@[" + ip + "]:" + path
	}
	return user + "@" + ip + ":" + path
}

// foldStderr appends a command's stderr to its error, so the caller sees the
// guest's own explanation rather than a bare exit status.
func foldStderr(err error, stderr []byte) error {
	if msg := strings.TrimSpace(string(stderr)); msg != "" {
		return fmt.Errorf("%w: %s", err, msg)
	}
	return err
}

// execSSH is the production ssh/scp executor. cmd.WaitDelay reaps the orphaned
// ssh child of a cancelled guest command — the same multi-generation orphan
// hazard sshx.WaitDelay documents, one process shallower here because
// there is no limactl in between.
func execSSH(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = sshx.WaitDelay
	// A held-pipe success is a SUCCESS: the first mux ssh to a guest forks the
	// ControlPersist master, which on some OpenSSH builds inherits (and keeps)
	// the stderr pipe — and without this mapping, the base build's first, and
	// longest, guest command succeeded and was then reported "Failed: … exec:
	// WaitDelay expired before I/O complete". See sshx.SuccessDespiteHeldPipes.
	return sshx.SuccessDespiteHeldPipes(cmd.Run())
}

// --- interactive attach & guest identity ----------------------------------------

// AttachArgv wraps the SAME guest tmux expression the Lima providers use in an
// `ssh -t` to the VM, so `sandbar shell` and the TUI's S verb behave identically on
// every backend. The expression comes from guestsh.AttachArgv rather than
// being retyped here — see internal/guestsh for why a
// second copy of it is the most destructive drift in the codebase.
//
// Unlike the Lima providers there is no --workdir to pass: `limactl shell`
// injects a `cd <host-cwd>` that the flag exists to override, while sshd starts
// the login shell in the guest user's own home already.
//
// The address lookup is bounded (attachResolveTimeout) because this method
// cannot report an error and runs on the TUI's update goroutine. When it fails,
// the returned argv is a command that FAILS LOUDLY. That is deliberate on two
// counts: returning nil would panic the caller (which indexes argv[0]), and
// returning an ssh to the bare instance name could connect to an unrelated
// machine that happens to answer to it on the local network.
func (p *proxmoxProvider) AttachArgv(v vm.VM) []string {
	return p.attachArgvMode(v, guestsh.AttachFullScreen)
}

// AttachArgvControl is AttachArgv in tmux control mode. See Provider.AttachArgvControl.
func (p *proxmoxProvider) AttachArgvControl(v vm.VM) []string {
	return p.attachArgvMode(v, guestsh.AttachControl)
}

// attachArgvMode is the body both attach entrypoints share, including the
// bounded address lookup and the fail-loudly argv described above — so the
// control-mode path cannot drift into resolving the guest differently, or into
// falling back to a bare instance name that could reach an unrelated machine.
func (p *proxmoxProvider) attachArgvMode(v vm.VM, mode guestsh.AttachMode) []string {
	ctx, cancel := context.WithTimeout(context.Background(), attachResolveTimeout)
	defer cancel()

	h, _, err := p.guestConn(ctx, v.Name)
	if err != nil {
		return failArgv(fmt.Sprintf("sandbar: cannot attach to %q: %v", v.Name, err))
	}
	return h.SSHArgv(true, guestsh.AttachArgvMode(os.Getenv("COLORTERM"), mode)...)
}

// RunArgv returns the full argv that runs ONE interactive guest command (expr)
// with a real TTY, in workdir — the Landing pane's commit-and-push action needs
// it because `git commit` opens the user's editor, which requires a terminal
// rather than the captured-output transport every other path uses. The Lima
// providers reach this through `limactl shell --workdir`; this one ssh -t's
// straight to the guest, since a Proxmox VM has no limactl in front of it.
//
// SAFETY: workdir is the lowest-trust string in the system — a checkout path
// DISCOVERED BY SWEEPING THE GUEST — so, exactly as the Lima RunArgv keeps it
// out of expr by passing it as its own `--workdir` element, this passes workdir
// (and COLORTERM) to the guest bash as POSITIONAL DATA PARAMETERS ($1/$2),
// never spliced into the script text. `cd "$1"` therefore treats a hostile path
// as a directory name, never as shell to interpret; expr stays a fixed literal
// that must compute anything it needs about the checkout from the cwd it lands
// in, never receive it by host-side interpolation.
//
// The shell must be a LOGIN shell, as `limactl shell` gives the Lima providers.
// A global GH_TOKEN reaches the guest only through ~/.profile and ~/.bashrc, and
// Debian's ~/.bashrc returns early when not interactive, so a plain `bash -c`
// has no token and `git push` asks for a username.
func (p *proxmoxProvider) RunArgv(v vm.VM, workdir, expr string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), attachResolveTimeout)
	defer cancel()

	h, _, err := p.guestConn(ctx, v.Name)
	if err != nil {
		return failArgv(fmt.Sprintf("sandbar: cannot run in %q: %v", v.Name, err))
	}
	// $1 = workdir, $2 = COLORTERM (either may be empty); both are data, so a
	// path or terminal value containing shell metacharacters cannot execute.
	// `shift 2` then clears them so expr sees no leftover positional parameters.
	script := `cd "$1" || exit 1
[ -n "$2" ] && export COLORTERM="$2"
shift 2
` + expr
	return h.SSHArgv(true, "bash", "-lc", script, "sand-run", workdir, os.Getenv("COLORTERM"))
}

// ForwardArgv returns the ssh -N -L argv that bridges hostPort on the
// workstation DIRECTLY to guestPort on 127.0.0.1 inside the VM. There is no
// Lima auto-forward to ride here at all — Proxmox has no Lima in front of the
// guest — so the guest's own sshd is the far end, exactly as AttachArgv and
// RunArgv already reach it, over the SAME connection identity (sshHost),
// never a second hand-rolled one.
//
// The address lookup is bounded by attachResolveTimeout for the same reason
// AttachArgv's is: this method has no error return and runs on the TUI's
// update goroutine, so it trades completeness for not freezing the board. A
// resolution failure returns failArgv rather than nil or a bare "ssh
// <name>": nil would panic a caller that indexes argv[0] the way the AttachArgv
// contract already documents, and an unresolved name could reach an unrelated
// host that happens to answer to it on the local network.
func (p *proxmoxProvider) ForwardArgv(v vm.VM, hostPort, guestPort int) []string {
	ctx, cancel := context.WithTimeout(context.Background(), attachResolveTimeout)
	defer cancel()

	h, _, err := p.guestConn(ctx, v.Name)
	if err != nil {
		return failArgv(fmt.Sprintf("sandbar: cannot forward to %q: %v", v.Name, err))
	}
	return h.ForwardArgv(hostPort, guestPort)
}

// failArgv is a real, runnable command that prints msg and exits non-zero — the
// only honest answer for an argv-returning method that has just failed. The
// message travels as $0 rather than being spliced into the script, so nothing in
// it can be interpreted by the shell.
func failArgv(msg string) []string {
	return []string{"sh", "-c", `printf '%s\n' "$0" >&2; exit 1`, msg}
}

// GuestUser is the cloud-init ciuser this provider configures — read from
// configuration rather than from the guest, because sand chose it.
func (p *proxmoxProvider) GuestUser(vm.VM) string { return p.ciUser }

// GuestHome is the guest login user's home. cloud-init creates it at
// /home/<ciuser> — with none of Lima's ".guest" suffix, which is why the Lima
// providers must read it out of a generated file and this one need not.
func (p *proxmoxProvider) GuestHome(vm.VM) string {
	if p.ciUser == "" {
		return ""
	}
	return "/home/" + p.ciUser
}

// HostUser is the GUEST login user, not this machine's.
//
// The interface's contract is that a new VM's user must default to whatever
// account the shell will land in, or the playbook provisions one account (git
// identity, home defaults, secrets) while the user logs into another. For local
// Lima that account happens to mirror the host user, and for remote Lima it is
// the remote host's — but for Proxmox there is no "host limactl runs on" at all:
// sandbar creates the account itself as the cloud-init ciuser. Returning that same
// value here is what keeps the account sand provisions and the account sand logs
// into the same account.
func (p *proxmoxProvider) HostUser() string { return p.ciUser }

// HostResources reports node capacity from the Proxmox API: CPU count and
// total memory from GET /nodes/{node}/status, and disk free/total from the
// CONFIGURED VM STORAGE's own status — the meaningful denominator for "how
// much room is left for sandboxes" — never the node's own rootfs.
//
// Every field the API does not supply is left 0 ("unknown"): the board header
// treats 0 as a missing clause and drops it, and the low-capacity warning
// refuses to compute a percentage from it. A fabricated real-looking zero
// would instead read as "0 bytes free" and fire a false low-disk warning —
// this is the single most important correctness property of this method.
//
// The interface has no error return, so a failed sample (a node this token
// cannot Sys.Audit, an unreachable storage) degrades to zeros rather than
// propagating. This runs on the TUI's refresh timer, so it does not log on
// every call — and it is served from cache for hostResourcesTTL, since node
// capacity is static and free disk moves slowly; refetching both every refresh
// was two requests per tick for numbers that had not changed. Only a reading
// with real numbers is cached, so a failed sample is retried on the next
// refresh rather than pinned as zeros.
func (p *proxmoxProvider) HostResources() HostResources {
	c := &p.cache
	c.mu.Lock()
	cached, gen, fresh := c.host.v, c.host.gen, c.host.fresh(hostResourcesTTL)
	c.mu.Unlock()
	if fresh {
		return cached
	}

	hr := p.fetchHostResources()
	if hr.CPUs > 0 || hr.MemBytes > 0 || hr.DiskTotalBytes > 0 {
		c.mu.Lock()
		c.host.install(hr, gen)
		c.mu.Unlock()
	}
	return hr
}

func (p *proxmoxProvider) fetchHostResources() HostResources {
	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()

	var hr HostResources
	if ns, err := p.client.NodeStatus(ctx); err == nil {
		hr.CPUs = ns.CPUInfo.CPUs
		hr.MemBytes = ns.Memory.Total
		// Free: this status already carries the node's architecture, so
		// recording it here spares List a round trip of its own (nodeArch).
		p.setArch(ns.CurrentKernel.Machine)
	}
	// Do NOT compute headroom as total-used: PVE defines
	// memused = memtotal - memavailable, so used+free != total. Memory
	// headroom is deliberately not surfaced here at all (see ns.Memory.
	// Available if a future caller wants it) — HostResources only ever
	// carries the total.
	if p.storage != "" {
		if ss, err := p.client.StorageStatus(ctx, p.storage); err == nil && ss.HasSizeReading() {
			hr.DiskFreeBytes = ss.Avail
			hr.DiskTotalBytes = ss.Total
		}
	}
	return hr
}

// HostFiles returns the local, per-endpoint state directory that stands in for
// "the host where limactl runs" — see proxmoxfiles.go, which explains why that
// is the honest answer for a backend with no such host.
func (p *proxmoxProvider) HostFiles() lima.HostFiles { return p.files }

// --- preflight ------------------------------------------------------------------

// ValidateName applies PVE's `dns-name` rule, the format its API declares for a
// VM's name parameter. It is the same instinct as Preflight's local key read: the
// cheapest check first, so a typo does not surface as a clone task failing on the
// far side of the API. See Provider.ValidateName.
//
// Returned unwrapped, unlike Preflight's errors: this one is rendered under the
// create form's Name field, where it has to fit, and pve's message already names
// Proxmox as the party with the rule. A "proxmox: " prefix in front of "Proxmox
// requires a DNS name" would cost a line of a budgeted help area to say it twice.
func (p *proxmoxProvider) ValidateName(name string) error {
	return pve.ValidateVMName(name)
}

// Preflight verifies everything a lifecycle operation will need, and names the
// specific cause of each failure — the whole point being that an operator gets
// "the token lacks Pool.Audit on /pool/sandbar" instead of a 403 surfacing
// mid-create as a task that failed for no stated reason.
//
// It checks, in order: that the API answers, that the token is accepted, that
// the node exists, that the version is supported, that the pool exists, and that
// the storage exists and can hold VM images.
func (p *proxmoxProvider) Preflight() error {
	// Fail fast on a missing/unreadable SSH key BEFORE any network call: sand
	// installs <identity_path>.pub into the guest via cloud-init and then
	// authenticates the ssh transport with the private key, so a Proxmox profile
	// without a readable identity_path can never yield a reachable VM. Catching it
	// here — the cheapest check, a local file read — beats failing minutes into
	// the first base build, which is exactly where it used to surface.
	if _, err := readPublicKey(p.identityPath); err != nil {
		return fmt.Errorf("proxmox: %w; set identity_path in the profile to an SSH private key whose .pub sits beside it (e.g. ~/.ssh/id_ed25519, with ~/.ssh/id_ed25519.pub present)", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()

	status, err := p.client.NodeStatus(ctx)
	if err != nil {
		switch {
		case pve.IsPermission(err):
			return fmt.Errorf("proxmox: %s rejected the API token — check the token id and secret in the token file, and that the token has Sys.Audit on /nodes/%s: %w", p.host, p.node, err)
		case pve.IsNotFound(err):
			return fmt.Errorf("proxmox: %s has no node named %q — this is PVE's own node name (e.g. \"pve\"), not the hostname you connect to: %w", p.host, p.node, err)
		default:
			return fmt.Errorf("proxmox: cannot reach the Proxmox VE API at %s: %w", p.host, err)
		}
	}

	// A version this code cannot parse is NOT treated as too old: PVE has
	// changed the format of this field before, and refusing to run against a
	// perfectly good host over a cosmetic change would be worse than skipping a
	// check whose failure mode (an opaque 403 later) the checks below mostly
	// cover anyway.
	if atLeast, parsed := pveVersionAtLeast(status.PVEVersion, minPVEMajor, minPVEMinor); parsed && !atLeast {
		return fmt.Errorf("proxmox: node %s runs %s; sandbar requires Proxmox VE %d.%d or newer", p.node, status.PVEVersion, minPVEMajor, minPVEMinor)
	}

	pools, err := p.client.Pools(ctx)
	if err != nil {
		return fmt.Errorf("proxmox: cannot list resource pools on %s: %w", p.host, err)
	}
	if !slices.ContainsFunc(pools, func(pool pve.Pool) bool { return pool.PoolID == p.pool }) {
		// PVE filters this listing by permission, so the two causes are
		// indistinguishable from here and BOTH must be named — asserting the
		// pool does not exist would send an operator hunting for one that is
		// sitting right there, unauditable.
		return fmt.Errorf("proxmox: pool %q does not exist on %s, or this token cannot see it (it needs Pool.Audit on /pool/%s)", p.pool, p.host, p.pool)
	}

	if p.storage == "" {
		return errors.New("proxmox: profile has no storage (the PVE storage that will hold VM disks and cloud-init drives)")
	}
	storage, err := p.client.StorageStatus(ctx, p.storage)
	if err != nil {
		return fmt.Errorf("proxmox: storage %q is not usable on node %s: %w", p.storage, p.node, err)
	}
	if !storage.SupportsContent("images") {
		return fmt.Errorf("proxmox: storage %q on node %s does not accept \"images\" content (it accepts %q), so VM disks and cloud-init drives cannot be created there", p.storage, p.node, storage.Content)
	}

	// The cloud image is downloaded once with content=import, which PVE's
	// download-url endpoint accepts ONLY on file-based storages (dir/NFS/CIFS) —
	// a block storage like zfspool or lvm-thin rejects it with a 500 far into the
	// first build. Catch it here, on the image storage (which may be p.storage or
	// the "local" default), and say exactly how to fix it. Skip the second lookup
	// when the image storage IS the disk storage and already passed above.
	if p.imageStorage == p.storage {
		if !storage.SupportsContent("import") {
			return fmt.Errorf("proxmox: storage %q on node %s does not accept \"import\" content (it accepts %q) — the cloud image is downloaded there with content=import, which block storages like zfspool and lvm-thin reject; set image_storage to a file-based (dir/NFS/CIFS) storage, or enable it with `pvesm set %s --content %s,import`", p.storage, p.node, storage.Content, p.storage, storage.Content)
		}
		return nil
	}
	imgStore, err := p.client.StorageStatus(ctx, p.imageStorage)
	if err != nil {
		return fmt.Errorf("proxmox: image storage %q is not usable on node %s: %w (set image_storage to a file-based storage that exists, or leave it unset to use %q)", p.imageStorage, p.node, err, defaultImageStorage)
	}
	if !imgStore.SupportsContent("import") {
		return fmt.Errorf("proxmox: image storage %q on node %s does not accept \"import\" content (it accepts %q) — the cloud image is downloaded there with content=import, which block storages like zfspool and lvm-thin reject; set image_storage to a file-based (dir/NFS/CIFS) storage, or enable it with `pvesm set %s --content %s,import`", p.imageStorage, p.node, imgStore.Content, p.imageStorage, imgStore.Content)
	}
	return nil
}

// pveVersionAtLeast reports whether a PVE version string is at least
// major.minor, and — separately — whether it could be parsed at all. The two
// answers are distinct on purpose: "older than 9.0" and "unreadable" call for
// opposite responses, and collapsing them would let a format change lock every
// user out (see Preflight).
//
// It accepts both shapes the API produces: the full "pve-manager/8.2.4/abcdef"
// and a bare "8.2.4".
func pveVersionAtLeast(version string, major, minor int) (atLeast, parsed bool) {
	s := version
	if _, rest, ok := strings.Cut(s, "/"); ok {
		s = rest // drop the "pve-manager/" prefix
	}
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i] // drop the trailing build hash
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false, false
	}
	gotMajor, err1 := strconv.Atoi(parts[0])
	gotMinor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false, false
	}
	if gotMajor != major {
		return gotMajor > major, true
	}
	return gotMinor >= minor, true
}

// --- provisioning lifecycle -----------------------------------------------------
//
// The implementations live in proxmoxprovision.go — building the base as a PVE
// template, cloning from it, and the partial-failure cleanup — so these three
// methods stay one-line delegations and this file keeps its discovery/power/
// transport focus.

func (p *proxmoxProvider) Create(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	return p.createInstance(ctx, cfg, opts, out)
}

func (p *proxmoxProvider) Recreate(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	return p.recreateInstance(ctx, cfg, opts, out)
}

func (p *proxmoxProvider) Reset(ctx context.Context, cfg vm.CreateConfig, opts provision.ResetOptions, out io.Writer) error {
	var rev revisionCapture
	rev.wrap(&opts.OnSourceRevision, &opts.OnSetupRevision)
	if opts.OnCloned == nil {
		opts.OnCloned = resetInFlightMarker(p, cfg, &rev)
	}
	if err := p.resetInstance(ctx, cfg, opts, out); err != nil {
		return err
	}
	p.markCompleted(ctx, cfg, rev.source, rev.setup)
	return nil
}

// --- progress -------------------------------------------------------------------

// progress writes one line of narration for the streaming lifecycle calls,
// tolerating the nil writer the buffered forms pass. The TUI shows these while a
// multi-minute boot runs, so a silent operation reads as a hung one.
func progress(out io.Writer, format string, args ...any) {
	if out == nil {
		return
	}
	fmt.Fprintf(out, format, args...)
}
