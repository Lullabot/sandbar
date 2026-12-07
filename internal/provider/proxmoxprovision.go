package provider

// proxmoxprovision.go is the Proxmox backend's whole provisioning lifecycle:
// building the sandbar base as a PVE TEMPLATE, cloning VMs from it, and the
// Create / Recreate / Reset methods the Provider seam requires. It is the one
// place this backend diverges hardest from Lima — there is no `limactl clone`,
// no Lima overlay, no host mount for the playbook — so the mechanism is rebuilt
// on PVE's own primitives (internal/pve) plus SSH to the guest (proxmox.go's
// transport), while REUSING the parts of internal/provision that are backend-
// agnostic: BuildExtraVars (the toolset selection), LocatePlaybook, the base
// version stamp, and the base advisory lock.
//
// Several behaviours here are not stylistic choices but correctness invariants
// verified against Proxmox's own source; each is called out at its site:
//
//   - `pool` is passed on BOTH the base create and the clone. Pool membership is
//     what makes every later permission check succeed under a pool-scoped token;
//     omitting it silently breaks the whole isolation model (see pve.CreateVMOptions).
//   - Clones from one template are serialized. Parallel clones contend on the
//     template's SERVER-SIDE flock (10s timeout, no token-reachable unlock), so
//     the only fix is to never contend — a reliable in-process mutex plus the
//     cross-process advisory lock (see ensureBaseAndClone).
//   - A cloud-init config write is always followed by a regenerate (or a boot):
//     a config write alone does not rebuild the cloud-init image.
//   - Only storage-backed volids are used for import; absolute filesystem paths
//     are hard-gated to root@pam and fail even for a root@pam API TOKEN.
//   - WaitTask's verdict is trusted. It already classifies "WARNINGS: n" as
//     success; a second "is it really running" status poll after it is exactly
//     where the duplicate-VM bug creeps back in, so there is none.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	sandbar "github.com/lullabot/sandbar"
	"github.com/lullabot/sandbar/internal/baseimage"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/pve"
	"github.com/lullabot/sandbar/internal/version"
	"github.com/lullabot/sandbar/internal/vm"
)

// acceptedImportExts is the extension set PVE's download-url endpoint accepts for
// content=import. `.img` is deliberately ABSENT: PVE rejects it outright, so a
// configured .img image must fail early here with a message naming this set,
// rather than as an opaque task failure minutes into a build.
var acceptedImportExts = []string{"ova", "ovf", "qcow2", "raw", "vmdk"}

// locatePlaybookFn is indirected through a package var so a test can point the
// playbook at a hermetic fixture dir instead of the real repo/embedded fileset —
// the same seam pattern internal/provision uses for its own filesystem touches.
var locatePlaybookFn = provision.LocatePlaybook

// readPublicKey returns the SSH PUBLIC key cloud-init installs for the guest
// login user, read from "<identityPath>.pub" (identityPath is the PRIVATE key the
// ssh transport authenticates with). Indirected through a var so a test need not
// materialise a real key pair on disk.
var readPublicKey = func(identityPath string) (string, error) {
	if identityPath == "" {
		return "", errors.New("no identity_path configured, so cloud-init has no public key to install for the guest login user")
	}
	data, err := os.ReadFile(identityPath + ".pub")
	if err != nil {
		return "", fmt.Errorf("reading %s.pub: %w", identityPath, err)
	}
	key := strings.TrimSpace(string(data))
	if key == "" {
		return "", fmt.Errorf("%s.pub is empty", identityPath)
	}
	return key, nil
}

// cloneSerial holds one in-process mutex per (endpoint, base template), keyed so
// two provider instances aimed at the same pool still serialize — which matches
// the reality they are contending over (one template's server-side flock). It is
// the RELIABLE half of clone serialization: unlike the advisory file lock it
// cannot fail open, so an in-process pair of clones is guaranteed never to
// overlap even on a host where the lock file cannot be written.
var cloneSerial sync.Map // key string -> *sync.Mutex

// --- lifecycle entry points -----------------------------------------------------
//
// proxmox.go's Create/Recreate/Reset delegate straight to these, keeping that
// file's edit to three one-line bodies.

// createInstance is Create: refuse an existing target FIRST (the interface
// contract, and it avoids a partial clone that would then need cleaning up), then
// build/clone/finalize.
func (p *proxmoxProvider) createInstance(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	// Existence check only: Status resolves the VM (name->VMID + status) WITHOUT
	// Get's whole-storage content listing (diskUsedIndex), whose DiskUsed we would
	// only discard here. It reports vm.ErrNotFound for an absent VM just
	// as Get does.
	if _, err := p.Status(cfg.Name); err == nil {
		return fmt.Errorf("proxmox: vm %q already exists in pool %q — delete it first, or choose a different name", cfg.Name, p.pool)
	} else if !errors.Is(err, vm.ErrNotFound) {
		// A permission error (or any non-absence failure) must not be read as
		// "safe to create": that is how a duplicate gets built on a VM the token
		// simply could not see.
		return err
	}
	return p.provisionClone(ctx, cfg, opts, out)
}

// recreateInstance is Recreate: force-delete the target, then clone — skipping
// createInstance's exists-guard, since we just removed it and re-querying could
// spuriously refuse the recreate before the delete has settled. opts carries the
// base intent, so `create --recreate --rebuild` still asks for a base rebuild.
func (p *proxmoxProvider) recreateInstance(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	if err := p.Delete(cfg.Name, true); err != nil && !errors.Is(err, vm.ErrNotFound) {
		return fmt.Errorf("proxmox: deleting %s for recreate: %w", cfg.Name, err)
	}
	return p.provisionClone(ctx, cfg, opts, out)
}

// provisionClone is the create body shared by Create and Recreate: the serialized
// base-and-clone critical section, then the unserialized finalize. A finalize
// failure deletes the partial VM (purge=1) so a failed create never leaves a
// half-built VM occupying a VMID on the cluster — unless the host asked to keep
// it for inspection (see keepFailedVM).
func (p *proxmoxProvider) provisionClone(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	var rev revisionCapture
	rev.wrap(&opts.OnSourceRevision, &opts.OnSetupRevision)
	cloneVMID, err := p.ensureBaseAndClone(ctx, cfg, opts, out)
	if err != nil {
		return err
	}
	if err := p.finalizeClone(ctx, cloneVMID, cfg, out, finalizeCapture{FreshClone: opts.TemplateSource == "", OnSetupRevision: opts.OnSetupRevision, SourceRevision: rev.source}); err != nil {
		if keepFailedVM() {
			reportKeptVM(cloneVMID, cfg.Name, out)
			return fmt.Errorf("proxmox: creating %s (kept the partial VM, VMID %d, for inspection): %w", cfg.Name, cloneVMID, err)
		}
		p.cleanupVM(ctx, cloneVMID, cfg.Name, out)
		return fmt.Errorf("proxmox: creating %s (removed the partial VM): %w", cfg.Name, err)
	}
	p.markCompleted(ctx, cfg, rev.source, rev.setup)
	progress(out, "%s is ready\n", cfg.Name)
	return nil
}

// keepFailedVM reports whether the host asked for a failed create's VM to be
// LEFT IN PLACE instead of purged (SAND_KEEP_FAILED, any non-empty value other
// than "0").
//
// It exists because the cleanup it disables destroys the only copy of the
// evidence. A provisioning failure that is not a clean Ansible task failure — an
// ssh transport drop, a guest that stopped answering — leaves its explanation in
// the guest's own journal, and by the time the user reads the error the VM
// carrying that journal has been deleted and purged. Every occurrence is then
// equally undiagnosable, no matter how many times it reproduces.
//
// Off by default, and deliberately an env var rather than a flag: the failures
// worth catching this way happen in the TUI as often as in the CLI, and this is
// reachable from both.
func keepFailedVM() bool {
	v := os.Getenv("SAND_KEEP_FAILED")
	return v != "" && v != "0"
}

// reportKeptVM tells the user what was kept, what to do with it, and what it is
// still holding — the three things that make a kept VM useful rather than
// mysterious clutter.
//
// The secret warning is not boilerplate: a finalize that got as far as the
// project role has already written the clone token into a per-org .env inside
// the guest (roles/project), so a VM kept for debugging is a VM holding a live
// credential. It is worth one line at the moment the decision is made, rather
// than being discovered later.
func reportKeptVM(vmid int, name string, out io.Writer) {
	progress(out, "Keeping the failed VM %s (VMID %d) because SAND_KEEP_FAILED is set.\n", name, vmid)
	progress(out, "  It is NOT a usable VM, and sandbar will refuse to create %s again until it is gone.\n", name)
	progress(out, "  Inspect it, then remove it with `qm destroy %d --purge` on the node.\n", vmid)
	progress(out, "  Note it may hold a clone token in the guest's per-org .env — destroy it once you are done.\n")
}

// ensureBaseAndClone is the base template's WHOLE critical section — prepare it,
// then clone from it — held under BOTH the in-process clone mutex and the
// cross-process advisory lock, mirroring the Lima provisioner's
// prepareBaseAndClone. The clone MUST be inside the lock: parallel clones from
// one template contend on its server-side flock (a 10s timeout that no client
// timeout can extend and no token identity can release), so the design never
// lets two clones of one template run at once. The expensive finalize that
// follows runs OUTSIDE the lock, so concurrent creates still overlap on the part
// concurrency was for.
func (p *proxmoxProvider) ensureBaseAndClone(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) (int, error) {
	cloneSource := cfg.BaseName
	if opts.TemplateSource != "" {
		cloneSource = opts.TemplateSource
	}

	unlock := p.lockCloneSerial(cloneSource)
	defer unlock()

	// Cross-process serialization on top of the in-process mutex: two `sand`
	// processes on the same machine must not build or clone the same template at
	// once either. Best-effort by contract (see provision.LockBase) — the mutex
	// above is the guarantee, this is the cross-process add-on.
	release, err := provision.LockBase(ctx, p.files, cloneSource, out)
	if err != nil {
		return 0, err // only a cancelled context reaches here
	}
	defer release()

	templateVMID, err := p.resolveCloneSource(ctx, cfg, opts, out)
	if err != nil {
		return 0, err
	}
	cloneVMID, err := p.cloneFromTemplate(ctx, templateVMID, cfg, out)
	if err == nil && opts.OnSourceRevision != nil {
		var revision string
		if opts.TemplateSource == "" {
			revision = p.baseRevision(ctx, templateVMID, cloneSource)
		} else {
			if marker, ok, e := p.ProvenanceOf(ctx, cloneSource); e == nil && ok {
				revision = marker.BaseRevision
			}
		}
		opts.OnSourceRevision(revision)
	}
	return cloneVMID, err
}

// baseRevision is the version the base template was built from, as recorded in
// the VM a clone starts: the template's own stamp, else this workstation's, else
// "" — unknown. It must never be filled in with the wanted version, because a
// VM whose base revision reads as current would never be offered a reset after
// the template it came from fell behind.
func (p *proxmoxProvider) baseRevision(ctx context.Context, vmid int, name string) string {
	if v, _, err := p.readServerBaseStamp(ctx, vmid); err == nil && v != "" {
		return v
	}
	return provision.ReadBaseVersion(p.files, name)
}

// resolveCloneSource makes the clone source template exist and be current, and
// returns its VMID. The caller holds the serial mutex and the base lock.
func (p *proxmoxProvider) resolveCloneSource(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) (int, error) {
	if opts.TemplateSource != "" {
		cloneSource := opts.TemplateSource
		templateVMID, exists, err := p.lookupTemplate(ctx, cloneSource)
		if err != nil {
			return 0, err
		}
		if !exists {
			return 0, fmt.Errorf("proxmox: template %q not found", cloneSource)
		}
		progress(out, "Reusing golden template %s (VMID %d)\n", cloneSource, templateVMID)
		return templateVMID, nil
	}
	return p.ensureBaseTemplate(ctx, cfg, opts, out)
}

// prepareBase is ensureBaseAndClone without the clone. A reset calls it before
// staging or deleting anything, so building or replacing the base template —
// the slow step, and the one that depends on the image download — fails while a
// failure still costs nothing. The clone that follows re-resolves the template,
// which is a lookup on a base this call just readied.
func (p *proxmoxProvider) prepareBase(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	cloneSource := cfg.BaseName
	if opts.TemplateSource != "" {
		cloneSource = opts.TemplateSource
	}
	unlock := p.lockCloneSerial(cloneSource)
	defer unlock()
	release, err := provision.LockBase(ctx, p.files, cloneSource, out)
	if err != nil {
		return err // only a cancelled context reaches here
	}
	defer release()
	_, err = p.resolveCloneSource(ctx, cfg, opts, out)
	return err
}

// lockCloneSerial takes the per-(endpoint, base) in-process mutex and returns its
// unlock. Keyed by the endpoint identity plus the base name so two providers for
// the same pool serialize against each other, since they clone from the same
// server-side template.
func (p *proxmoxProvider) lockCloneSerial(baseName string) func() {
	key := strings.Join([]string{p.host, p.node, p.pool, baseName}, "\x00")
	muAny, _ := cloneSerial.LoadOrStore(key, &sync.Mutex{})
	mu := muAny.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// --- base template --------------------------------------------------------------

// ensureBaseTemplate makes sure a current base TEMPLATE exists in the pool and
// returns its VMID. It has three outcomes: reuse the existing template (present
// and current), rebuild it from scratch (absent, or --rebuild asked, or the
// image version it was stamped with is stale), or build it for the first time.
//
// A stale template is REBUILT rather than converged in place: a PVE template
// cannot be started, so there is no equivalent of Lima's in-place re-apply. The
// staleness signal is the pinned image version plus this provider's preparation
// generation (via provision.ReadBaseVersion).
func (p *proxmoxProvider) ensureBaseTemplate(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) (int, error) {
	vmid, exists, err := p.lookupTemplate(ctx, cfg.BaseName)
	if err != nil {
		return 0, err
	}

	if exists {
		rebuild := opts.Rebuild
		switch {
		case opts.Rebuild:
			progress(out, "Rebuilding base template %s from scratch (requested)\n", cfg.BaseName)
		default:
			if stale, why := p.baseStale(ctx, vmid, cfg, out); stale {
				progress(out, "Base template %s is stale (%s); rebuilding it from scratch\n", cfg.BaseName, why)
				rebuild = true
			}
		}
		if rebuild {
			if err := p.destroyVM(ctx, vmid, out); err != nil {
				return 0, fmt.Errorf("proxmox: deleting base template %s for rebuild: %w", cfg.BaseName, err)
			}
			p.forget(cfg.BaseName)
			exists = false
		}
	}

	if exists {
		progress(out, "Reusing base template %s (VMID %d)\n", cfg.BaseName, vmid)
		return vmid, nil
	}
	return p.buildBaseTemplate(ctx, cfg, out)
}

// lookupTemplate resolves a base name to its VMID from a fresh pool listing,
// reporting exists=false (not an error) when the pool holds no such VM.
func (p *proxmoxProvider) lookupTemplate(ctx context.Context, name string) (vmid int, exists bool, err error) {
	vmid, err = p.lookupVMID(ctx, name)
	if err != nil {
		if errors.Is(err, vm.ErrNotFound) {
			return 0, false, nil
		}
		return 0, false, err
	}
	return vmid, true, nil
}

// baseStale reports whether the existing template was built from a different
// version — source image or template preparation (see templateGeneration) —
// than the one that would be used now, and a short reason.
//
// The template is shared, server-side state that every controller of the pool
// sees, so the version it was built from is read from the template itself (a
// fenced block in its description, see readServerBaseStamp), never from a file
// on this workstation alone. A local-only stamp made a second laptop, a wiped
// state directory or a CI runner read a current template as stale and destroy
// it, possibly under another controller's clone. In order:
//
//   - A server stamp is the truth: stale iff it differs from the wanted
//     version. The local file is refreshed from it and stays a cache.
//   - No server stamp but a local one (a template this workstation built with
//     an older sandbar): judged by the local stamp, and a current one is copied
//     onto the template so other controllers can see it.
//   - Neither: the version is UNKNOWN. The template is used as it is, never
//     destroyed and never stamped current, because a stamp on a template this
//     run did not build would be a false record. `--rebuild` refreshes it.
//
// A failure to read the template's config counts as NOT stale (reuse rather than
// churn), like a failure to compute the wanted version, matching the Lima flow's
// posture. The caller holds the base lock, so the read-then-act is not raced by
// another process on this workstation.
func (p *proxmoxProvider) baseStale(ctx context.Context, vmid int, cfg vm.CreateConfig, out io.Writer) (bool, string) {
	want, err := p.templateVersion(cfg)
	if err != nil {
		return false, ""
	}
	server, desc, err := p.readServerBaseStamp(ctx, vmid)
	if err != nil {
		progress(out, "Note: could not read base template %s's recorded version (%v); reusing it\n", cfg.BaseName, err)
		return false, ""
	}
	local := provision.ReadBaseVersion(p.files, cfg.BaseName)

	if server != "" {
		if local != server {
			p.cacheBaseVersion(cfg.BaseName, server, out)
		}
		if server == want {
			return false, ""
		}
		return true, "the source image or template preparation has changed since it was built"
	}

	if local != "" {
		if local != want {
			return true, "the source image or template preparation has changed since it was built"
		}
		if err := p.writeServerBaseStamp(ctx, vmid, cfg, desc, want); err != nil {
			progress(out, "Note: could not record base template %s's version on the template itself (%v); other controllers will not see it\n", cfg.BaseName, err)
		}
		return false, ""
	}

	progress(out, "Base template %s has no recorded version, so its freshness is unknown to this workstation; using it as it is. Run `sandbar create --rebuild` to refresh it.\n", cfg.BaseName)
	return false, ""
}

// cacheBaseVersion refreshes the local stamp file from a server stamp. The file
// is a cache of the template's own record, so a failed write is only noted.
func (p *proxmoxProvider) cacheBaseVersion(name, version string, out io.Writer) {
	if err := provision.WriteBaseVersion(p.files, name, version, time.Now()); err != nil {
		progress(out, "Note: could not cache base template %s's version locally (%v)\n", name, err)
	}
}

// readServerBaseStamp returns the version recorded in the template's own
// description ("" when it has none) and the whole description, so a writer can
// splice the block in without touching operator text around it.
func (p *proxmoxProvider) readServerBaseStamp(ctx context.Context, vmid int) (version, description string, err error) {
	conf, err := p.client.GetConfig(ctx, vmid)
	if err != nil {
		return "", "", err
	}
	description, _ = conf["description"].(string)
	if pv, ok := decodeProvenanceBlock(description); ok {
		version = pv.BaseRevision
	}
	return version, description, nil
}

// writeServerBaseStamp records stamp in the template's description, in the
// same fenced block golden templates use for their source revision. It writes
// the description key only, so tags and any operator text are left alone, and it
// deliberately does not add the sandbar tag: a template is a clone source and
// must not become a tile on the board. The block carries no create config, so no
// git identity lands on a template every controller can read.
func (p *proxmoxProvider) writeServerBaseStamp(ctx context.Context, vmid int, cfg vm.CreateConfig, description, stamp string) error {
	pv := Provenance{
		SchemaVersion:  MarkerSchemaVersion,
		Base:           cfg.BaseName,
		SandbarVersion: version.String(""),
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		BaseRevision:   stamp,
	}
	pv.Config.Name = cfg.BaseName
	payload, err := json.Marshal(pv)
	if err != nil {
		return err
	}
	return p.client.SetConfigSync(ctx, vmid, url.Values{"description": {spliceDescriptionBlock(description, payload)}})
}

// buildBaseTemplate creates the base VM from the baked image, boots it to
// generalize the identity, stops it, and converts it to a template. Any failure
// after creation deletes the partial base (purge=1) so a retry starts clean.
func (p *proxmoxProvider) buildBaseTemplate(ctx context.Context, cfg vm.CreateConfig, out io.Writer) (int, error) {
	progress(out, "Building base template %s — downloads the cloud image and boots once; the first run takes several minutes\n", cfg.BaseName)

	volid, err := p.ensureCloudImage(ctx, out)
	if err != nil {
		return 0, err
	}

	pubkey, err := readPublicKey(p.identityPath)
	if err != nil {
		return 0, fmt.Errorf("proxmox: the base VM needs an SSH public key for cloud-init: %w", err)
	}

	progress(out, "Creating base VM %s importing %s\n", cfg.BaseName, volid)
	vmid, upid, err := p.client.CreateVMWithNextID(ctx, pve.CreateVMOptions{
		Name:    cfg.BaseName,
		Cores:   cfg.CPUs,
		Memory:  memMiB(cfg.Memory),
		Storage: p.storage,
		Bridge:  p.bridge,
		// Pool membership on the base create is non-negotiable: it is what makes
		// every later permission check on this VM (and, once it is a template, on
		// clones of it) succeed under a pool-scoped token.
		Pool:    p.pool,
		CIUser:  p.ciUser,
		SSHKeys: []string{pubkey},
		// host CPU passthrough, never PVE's default kvm64: that generic model
		// hides SSE4.2/POPCNT/AVX2 and makes Claude Code >= 2.1.205 livelock at
		// 100% CPU during `claude install`, hanging base provisioning forever.
		// Clones inherit this from the resulting template. See the Cpu field doc
		// and anthropics/claude-code#77208.
		Cpu: "host",
		// A storage-backed import volid, never an absolute filesystem path:
		// absolute paths are hard-gated to root@pam and fail even for a root@pam
		// API token.
		ImportFrom: volid,
	})
	if err != nil {
		return 0, fmt.Errorf("proxmox: creating base VM %s: %w", cfg.BaseName, err)
	}
	if err := p.client.WaitTask(ctx, upid.Raw); err != nil {
		p.cleanupVM(ctx, vmid, cfg.BaseName, out)
		return 0, fmt.Errorf("proxmox: creating base VM %s: %w", cfg.BaseName, err)
	}
	p.setVMID(cfg.BaseName, vmid)

	if err := p.provisionBase(ctx, vmid, cfg, out); err != nil {
		p.cleanupVM(ctx, vmid, cfg.BaseName, out)
		return 0, err
	}
	return vmid, nil
}

// provisionBase carries the created base VM through resize → boot → generalize →
// stop → templatize → stamp. Every step writes a progress line so the multi-
// minute build shows movement.
func (p *proxmoxProvider) provisionBase(ctx context.Context, vmid int, cfg vm.CreateConfig, out io.Writer) error {
	// Grow the imported disk to the base floor. Clones grow FROM this floor (a
	// qcow2 cannot shrink live), so the base is deliberately built small.
	if err := p.resizeDisk(ctx, vmid, "scsi0", vm.BaseDiskFloor, out); err != nil {
		return err
	}
	// Boot and wait until the guest is actually reachable (agent up, net0
	// addressed) — start() caches the resolved address for the SSH steps below.
	if err := p.start(ctx, cfg.BaseName, out); err != nil {
		return err
	}
	// Boot repopulates the image's empty machine-id, so clear it again before
	// templating. No base playbook is needed: the published image has those tools.
	if err := p.generalizeBase(ctx, cfg.BaseName, out); err != nil {
		return err
	}
	// A template must be built from an idle disk, so stop the VM first.
	if err := p.stop(ctx, cfg.BaseName, out); err != nil {
		return err
	}
	// Record the version on the VM itself so every controller of this pool can
	// judge the template, not just this workstation. This is written BEFORE the
	// conversion, while the VM is still an ordinary one whose config PUT is known
	// to work; a build that fails after this point deletes the VM, stamp included.
	p.stampBaseOnServer(ctx, vmid, cfg, out)
	progress(out, "Converting %s to a template\n", cfg.BaseName)
	tUPID, err := p.client.ConvertToTemplate(ctx, vmid)
	if err != nil {
		return fmt.Errorf("proxmox: converting %s to a template: %w", cfg.BaseName, err)
	}
	if err := p.client.WaitTask(ctx, tUPID.Raw); err != nil {
		return fmt.Errorf("proxmox: converting %s to a template: %w", cfg.BaseName, err)
	}
	// Stamp the image version this base was built from so a later create can
	// detect drift and rebuild. Best-effort: a base without a stamp reads as
	// unknown and is reused as it is until `--rebuild`.
	p.stampBaseVersion(cfg, out)
	return nil
}

// generalizeScript strips the base VM's per-machine identity as the last
// in-guest step before it becomes a template. It empties two files, each for
// its own field failure.
//
// /etc/machine-id, because two clones of one template inherit it,
// systemd-networkd derives its DHCP client identifier from that id (RFC 4361 —
// the MAC plays no part), and a DHCP server keyed on client identity therefore
// hands EVERY clone the SAME lease. Reproduced against a real pool: two clones
// with distinct MACs both reported one address; the guests fought over it at
// the ARP layer, every ssh reached whichever guest had won most recently, and
// the board's guest probes killed each other's in-guest loops in an endless
// "lost the guest connection; retrying" cycle.
//
// Truncating (never deleting) /etc/machine-id returns the disk to the pristine
// cloud image's own state: systemd sees the empty file on a clone's first boot
// and commits a fresh id — its own DHCP identity, its own lease, its own
// address. Debian ships /var/lib/dbus/machine-id as a symlink to it, which
// follows along; the guard re-links it only on an image that ships it as a
// REGULAR file, which would otherwise resurrect the cloned identity for D-Bus.
//
// /etc/hostname, because the template's boot can leave its base name on disk,
// and a clone's very first DHCP request carries that as option 12 before
// anything has had the chance to rename the guest. The clone
// IS renamed twice afterwards (cloud-init from the PVE VM name, then the
// finalize playbook), but both happen after the lease exists, so a DHCP server
// that publishes DNS from that option answers the clone's own address with
// "sandbar-base" until the lease is re-requested. Found on a real segment as
// four distinct addresses all reverse-resolving to sandbar-base.lan, one of
// them a VM that had carried a different name for hours. Emptying the file
// leaves systemd's compiled-in fallback hostname, "localhost", which networkd
// refuses to send at all — so a clone's first lease carries no name, which is
// a gap rather than a lie, and roles/base announces the real one as soon as it
// has set it.
// generalizeBase runs generalizeScript in the base guest — the last thing the
// build does inside the VM, so nothing after it can re-commit an identity.
func (p *proxmoxProvider) generalizeBase(ctx context.Context, name string, out io.Writer) error {
	progress(out, "Resetting %s's machine identity and hostname so every clone gets its own DHCP lease and name\n", name)
	if err := p.Shell(ctx, name, nil, out, "sudo", "bash", "-c", provision.GeneralizeScript); err != nil {
		return fmt.Errorf("proxmox: resetting %s's machine identity: %w", name, err)
	}
	return nil
}

// templateGeneration versions the PROVIDER-SIDE template preparation — the
// steps buildBaseTemplate performs around the baked image (today: the
// machine-identity and hostname reset above). It is folded into the base
// version stamp (templateVersion) because staleness is judged by the stamp alone: a template
// built before the identity reset hands every clone a duplicated DHCP identity,
// and no image change would ever rebuild it away. Bump this whenever the
// preparation changes in a way existing templates must not survive.
const templateGeneration = ":template-gen4"

// templateVersion is the version stamp a base template is judged against: the
// pinned image release plus this backend's template-preparation generation.
// A custom image override uses its URL as the source identity so changing the
// override rebuilds the template. The default manifest is regenerated with
// `go generate ./internal/baseimage` when the pinned release changes.
func (p *proxmoxProvider) templateVersion(cfg vm.CreateConfig) (string, error) {
	image, err := baseimage.PinnedManifest.ForArch("amd64")
	if err != nil {
		return "", fmt.Errorf("proxmox: pinned base image: %w", err)
	}
	version := baseimage.PinnedManifest.Version
	if p.imageURL != image.URL {
		version = "custom-image:" + p.imageURL
	}
	return version + templateGeneration, nil
}

// ensureCloudImage returns the storage-backed import volid for the cloud image,
// downloading it once if absent. It fails EARLY when the configured image has an
// extension PVE's download-url rejects (notably .img), naming the accepted set,
// rather than letting the download task fail opaquely minutes later.
func (p *proxmoxProvider) ensureCloudImage(ctx context.Context, out io.Writer) (string, error) {
	if !acceptedImportExt(p.imageFile) {
		return "", fmt.Errorf("proxmox: cloud image %q has an extension PVE's download-url rejects; convert it to one of %s first", p.imageFile, strings.Join(acceptedImportExts, "|"))
	}
	// The image is downloaded onto the file-based imageStorage (content=import),
	// NOT the VM-disk storage — a block disk storage (zfspool, lvm-thin) rejects
	// content=import. buildBaseTemplate then imports the disk onto p.storage FROM
	// this volid (import-from allows a cross-storage source). See the imageStorage
	// field's doc and Preflight's import-content check.
	volid := fmt.Sprintf("%s:import/%s", p.imageStorage, p.imageFile)

	items, err := p.client.StorageContent(ctx, p.imageStorage)
	if err != nil {
		return "", fmt.Errorf("proxmox: listing image storage %q content: %w", p.imageStorage, err)
	}
	for _, it := range items {
		if it.VolID == volid {
			progress(out, "Cloud image already present (%s)\n", volid)
			return volid, nil
		}
	}

	progress(out, "Downloading cloud image %s into %s\n", p.imageURL, p.imageStorage)
	opts := pve.DownloadURLOptions{
		Content:  "import",
		Filename: p.imageFile,
		URL:      p.imageURL,
	}
	// Pin the checksum for the default image so PVE verifies the download
	// server-side (empty for a custom base_image — see NewProxmox).
	if p.baseImageSHA256 != "" {
		opts.Checksum = p.baseImageSHA256
		opts.ChecksumAlgorithm = "sha256"
	}
	dlUPID, err := p.client.DownloadURL(ctx, p.imageStorage, opts)
	if err != nil {
		return "", fmt.Errorf("proxmox: downloading cloud image into %q: %w", p.imageStorage, err)
	}
	if err := p.client.WaitTask(ctx, dlUPID.Raw); err != nil {
		return "", fmt.Errorf("proxmox: downloading cloud image into %q: %w", p.imageStorage, err)
	}
	return volid, nil
}

// stampBaseVersion records the version the base was built from — the same
// templateVersion baseStale compares against, so what is stamped is exactly
// what is judged. Best-effort, exactly like the Lima flow.
func (p *proxmoxProvider) stampBaseVersion(cfg vm.CreateConfig, out io.Writer) {
	want, err := p.templateVersion(cfg)
	if err != nil {
		progress(out, "Note: could not compute the base template's image version (%v); its version will read as unknown\n", err)
		return
	}
	if err := provision.WriteBaseVersion(p.files, cfg.BaseName, want, time.Now()); err != nil {
		progress(out, "Note: could not record the base template's image version locally (%v)\n", err)
	}
}

// stampBaseOnServer is the server-side half of stampBaseVersion: the same
// version, written into the base VM's description. Best-effort — the local file
// still covers this workstation, and other controllers read the template as
// unknown rather than stale.
func (p *proxmoxProvider) stampBaseOnServer(ctx context.Context, vmid int, cfg vm.CreateConfig, out io.Writer) {
	want, err := p.templateVersion(cfg)
	if err != nil {
		return
	}
	_, desc, err := p.readServerBaseStamp(ctx, vmid)
	if err == nil {
		err = p.writeServerBaseStamp(ctx, vmid, cfg, desc, want)
	}
	if err != nil {
		progress(out, "Note: could not record the base template's version on the template itself (%v); other controllers will see it as unknown\n", err)
	}
}

// --- clone ----------------------------------------------------------------------

// cloneFromTemplate full-clones a new VM from the template into the target pool
// and storage, waits for the clone task, and records the new VMID. A failure
// deletes whatever partial VM the clone left behind (purge=1).
func (p *proxmoxProvider) cloneFromTemplate(ctx context.Context, templateVMID int, cfg vm.CreateConfig, out io.Writer) (int, error) {
	// CloneVMWithNextID allocates the id and retries a fresh one on the "already
	// exists" collision — the clone-path equivalent of the base create's
	// CreateVMWithNextID. It must live in the client, not here, because the wrong
	// recovery (deleting the id we tried to use) would purge the VM the colliding
	// creator just put in our pool. On a NON-collision synchronous error nothing
	// was created, so there is nothing to clean up either.
	progress(out, "Cloning %s from base template %s (VMID %d)\n", cfg.Name, cfg.BaseName, templateVMID)
	newid, cUPID, err := p.client.CloneVMWithNextID(ctx, templateVMID, pve.CloneVMOptions{
		Name: cfg.Name,
		// Pool on the clone is as non-negotiable as on the base create: without
		// it the clone is not a pool member and every later token-scoped
		// permission check against it fails.
		Pool: p.pool,
		// A full (independent) clone onto the configured storage, so the VM does
		// not depend on the template's disk staying put.
		Full:    true,
		Storage: p.storage,
	})
	if err != nil {
		return 0, fmt.Errorf("proxmox: cloning %s: %w", cfg.Name, err)
	}
	p.setVMID(cfg.Name, newid)
	if err := p.client.WaitTask(ctx, cUPID.Raw); err != nil {
		// The clone TASK started under newid and then failed, so the partial VM
		// under newid is genuinely OURS to purge (unlike a synchronous collision,
		// which never reaches here).
		p.cleanupVM(ctx, newid, cfg.Name, out)
		return 0, fmt.Errorf("proxmox: cloning %s: %w", cfg.Name, err)
	}
	return newid, nil
}

// finalizeClone brings a freshly cloned VM up to a usable state: apply its
// cloud-init identity (and regenerate the drive), grow its disk to the requested
// size, boot it, and run the finalize playbook. It runs OUTSIDE the base lock, so
// concurrent creates overlap here.
type finalizeCapture struct {
	FreshClone      bool
	OnSetupRevision func(string)
	// SourceRevision is the clone source's revision, for the in-flight marker
	// the host-key pin writes when the clone has none yet.
	SourceRevision string
}

func (p *proxmoxProvider) finalizeClone(ctx context.Context, vmid int, cfg vm.CreateConfig, out io.Writer, capture ...finalizeCapture) error {
	if err := p.applyCloudInitIdentity(ctx, vmid, cfg, out); err != nil {
		return err
	}
	if err := p.resizeDisk(ctx, vmid, "scsi0", cfg.Disk, out); err != nil {
		return err
	}
	if err := p.start(ctx, cfg.Name, out); err != nil {
		return err
	}
	vars := provision.PreservationVars{}
	var sourceRevision string
	if len(capture) > 0 {
		vars.FreshClone = capture[0].FreshClone
		vars.OnSetupRevision = capture[0].OnSetupRevision
		sourceRevision = capture[0].SourceRevision
	}
	// Pinned before the first command: from here on sandbar only talks to the
	// host that holds this clone's key, wherever its agent says it is.
	if err := p.pinFreshClone(ctx, cfg, sourceRevision, out); err != nil {
		return err
	}
	return p.runPlaybookPhase(ctx, cfg.Name, cfg, "finalize", cfg.EffectiveHostname(), out, vars)
}

// applyCloudInitIdentity (re)asserts the guest login user and DHCP networking on
// the VM's cloud-init config, then REGENERATES the cloud-init image. The
// regenerate is the load-bearing second call: a config write ALONE does not
// rebuild the cloud-init drive (only a start, this call, or hotplug do, and
// cloudinit is not in the default hotplug set), so without it the write would
// never take effect.
//
// The operator's SSH public key is rewritten here on every clone rather than
// left to the template. The template carries whichever key was current when the
// base was built, and nothing in its version stamp changes when identity_path is
// rotated, so an inherited key would leave a rotated-out (possibly compromised)
// key authorized in every new VM and lock the new key out. Writing it per clone
// also keeps templates shared between workstations that use different keys from
// needing a rebuild whenever one of them changes.
//
// The same write also sizes the clone. A clone inherits cores and memory from
// its template, and the template was sized by whichever create first built the
// base, so without this every later VM silently got that first VM's size rather
// than the one it asked for. An unset or unparseable value is left out, which
// keeps the template's setting instead of sending PVE a zero.
func (p *proxmoxProvider) applyCloudInitIdentity(ctx context.Context, vmid int, cfg vm.CreateConfig, out io.Writer) error {
	progress(out, "Applying cloud-init identity to VMID %d\n", vmid)
	pubkey, err := readPublicKey(p.identityPath)
	if err != nil {
		return fmt.Errorf("proxmox: the VM needs an SSH public key for cloud-init: %w", err)
	}
	onboot := "1"
	if cfg.DisableStartAtBoot {
		onboot = "0"
	}
	form := url.Values{
		"onboot":    {onboot},
		"ciuser":    {p.ciUser},
		"ipconfig0": {"ip=dhcp"},
		// pve.EncodeSSHKeys, not a plain Set: PVE decodes this field once more
		// than the form encoding accounts for (see its doc comment).
		"sshkeys": {pve.EncodeSSHKeys([]string{pubkey})},
	}
	if cfg.CPUs > 0 {
		form.Set("cores", strconv.Itoa(cfg.CPUs))
	}
	if mib := memMiB(cfg.Memory); mib > 0 {
		form.Set("memory", strconv.Itoa(mib))
	}
	if err := p.client.SetConfigSync(ctx, vmid, form); err != nil {
		return fmt.Errorf("proxmox: writing cloud-init config for VMID %d: %w", vmid, err)
	}
	if err := p.client.RegenerateCloudInit(ctx, vmid); err != nil {
		return fmt.Errorf("proxmox: regenerating cloud-init for VMID %d: %w", vmid, err)
	}
	return nil
}

// --- guest provisioning over SSH ------------------------------------------------

// stagePlaybookScript receives the playbook tarball on stdin and unpacks it to
// /root/playbook (replacing any prior copy so a stale file cannot survive), the
// directory runPlaybookScript then runs ansible-playbook from.
const stagePlaybookScript = `set -eu -o pipefail
rm -rf /root/playbook
mkdir -p /root/playbook
tar -xzf - -C /root/playbook
`

// runPlaybookScript reads the phase extra-vars off stdin into tmpfs (never argv,
// so a finalize token never appears in a process listing or on the persistent
// disk) with a 0600 mode set BEFORE any bytes land and an EXIT-trap removal, then
// runs the playbook with --connection=local. It mirrors the in-guest hygiene of
// internal/provision's own script; the playbook and the extra-vars are reused
// verbatim (LocatePlaybook + BuildExtraVars), only the invocation harness is
// local to this backend.
//
// provision.TaskTotalPreamble is part of that reuse and NOT optional decoration:
// without it this script announces no SAND_ANSIBLE_TASK_TOTAL, the TUI's parser
// never learns a denominator, and every Proxmox build renders a build bar frozen
// at 0% with a task count like "204/0" for its entire run — the exact symptom the
// Lima path does not have, because its scripts carry the same preamble.
const runPlaybookScript = `set -eu -o pipefail
vars=/dev/shm/sand-vars.yml
trap 'rm -f "$vars"' EXIT
install -m 600 /dev/null "$vars"
cat > "$vars"
cd /root/playbook
` + provision.TaskTotalPreamble + `
ansible-playbook -i localhost, --connection=local site.yml --extra-vars @"$vars"
`

// runPlaybookPhase stages the playbook onto the guest and runs the finalize phase
// against it, streaming output to out. The extra-vars carry the tool-set
// selection, git identity and any
// project-clone token — come from provision.BuildExtraVars, reused unchanged so
// the toolset flags are never reimplemented here.
func (p *proxmoxProvider) runPlaybookPhase(ctx context.Context, name string, cfg vm.CreateConfig, phase, hostname string, out io.Writer, preservation ...provision.PreservationVars) error {
	dir, err := locatePlaybookFn()
	if err != nil {
		return fmt.Errorf("proxmox: locating the playbook: %w", err)
	}
	setupRevision := ""
	if phase == "finalize" && len(preservation) > 0 && preservation[0].OnSetupRevision != nil {
		setupRevision, _ = provision.SetupVersion(os.DirFS(dir))
	}
	tarball, err := buildPlaybookTar(dir)
	if err != nil {
		return fmt.Errorf("proxmox: packaging the playbook: %w", err)
	}
	progress(out, "Staging the playbook into %s\n", name)
	if err := p.Shell(ctx, name, tarball, out, "sudo", "bash", "-c", stagePlaybookScript); err != nil {
		return fmt.Errorf("proxmox: staging the playbook into %s: %w", name, err)
	}

	// aptUpgrade is false: the finalize phase never asks for an apt upgrade
	// (only the Lima flow's 30-day in-place refresh does, and
	// there is no in-place refresh for a template).
	vars, err := provision.BuildExtraVars(cfg, phase, hostname, provision.GuestTarget{Type: profiles.TypeProxmox, SkipDiskFlush: p.guest.SkipDiskFlush}, false, preservation...)
	if err != nil {
		return fmt.Errorf("proxmox: building extra-vars (%s phase): %w", phase, err)
	}
	progress(out, "Provisioning %s (%s phase)\n", name, phase)
	if err := p.Shell(ctx, name, bytes.NewReader(vars), out, "sudo", "bash", "-c", runPlaybookScript); err != nil {
		return fmt.Errorf("proxmox: provisioning %s (%s phase): %w", name, phase, err)
	}
	p.renewGuestLogin(ctx, name, out)
	if phase == "finalize" && len(preservation) > 0 && preservation[0].OnSetupRevision != nil {
		preservation[0].OnSetupRevision(setupRevision)
	}
	return nil
}

// buildPlaybookTar packages the playbook fileset from dir into a gzip tar for
// streaming to the guest. The fileset is the CANONICAL one — the top-level
// entries of the embedded FS, i.e. the go:embed directive's own list — so a
// checkout dir contributes only site.yml/ansible.cfg/inventory/roles/group_vars
// and never its .git, Go sources, or agent-tooling symlinks. Non-regular files
// (symlinks) are skipped, so a checkout carrying them cannot break the archive.
func buildPlaybookTar(dir string) (io.Reader, error) {
	roots, err := fs.ReadDir(sandbar.PlaybookFS, ".")
	if err != nil {
		return nil, fmt.Errorf("reading the embedded playbook fileset: %w", err)
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, root := range roots {
		srcRoot := filepath.Join(dir, root.Name())
		if _, err := os.Stat(srcRoot); err != nil {
			continue // this fileset member is absent in dir; skip it
		}
		err := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if d.IsDir() {
				return tw.WriteHeader(&tar.Header{Name: rel + "/", Mode: 0o755, Typeflag: tar.TypeDir})
			}
			if !info.Mode().IsRegular() {
				return nil // skip symlinks/specials rather than fail on them
			}
			hdr, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = rel
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(tw, f)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

// --- reset ----------------------------------------------------------------------

// resetInstance recreates a managed VM from a (possibly edited) config, optionally
// preserving the Claude login and/or the per-org project tree across the
// destroy/recreate. The preservation mechanism is guest-side file copying over
// SSH (provision.StageOut/StageIn), which is backend-agnostic and reused
// unchanged — there is no Proxmox-specific mechanism.
//
// Ordering is load-bearing and mirrors the Lima Reset: the Claude restore runs
// BEFORE finalize so the playbook layers settings on top of the restored
// credentials, as does a whole preserved home; the project tree and any
// hand-picked checkouts are restored AFTER finalize, and the finalize pass omits
// the project clone (CloneURL cleared) so the role does not clobber the restored
// tree. Those rules live in internal/provision's preserve.go, shared with the
// Lima Reset rather than restated here. Once the VM has been deleted, no later error removes the
// staging dir — its path is surfaced in the error so the user can recover the
// data; a failure while the guest is still intact drops the staged copy, since
// the original is still in the VM. That rule is provision.StageGuard's, shared
// with the Lima Reset rather than restated here.
func (p *proxmoxProvider) resetInstance(ctx context.Context, cfg vm.CreateConfig, opts provision.ResetOptions, out io.Writer) error {
	user := cfg.User
	if user == "" {
		user = p.ciUser
	}
	home := "/home/" + user

	// A nil guard means nothing was staged; every method on it is nil-safe.
	var stage *provision.StageGuard
	var plan provision.PreservePlan
	var macs map[string]string // nil on a resume: the old VM is gone, so its MACs cannot be read

	// A reset never asks for a base rebuild. A template-provenanced reset routes
	// back to that same golden template; ordinary resets retain the base path.
	cloneOpts := provision.CreateOptions{OnSourceRevision: opts.OnSourceRevision}
	if opts.TemplateSource != "" {
		cloneOpts.TemplateSource = cfg.BaseName
	}

	if opts.RestoreFrom != "" {
		// Resuming a reset that failed after the VM was deleted: the stage-out and
		// the delete already happened in a previous run, and the archives are the
		// only copy of the guest's data.
		if _, err := p.Status(cfg.Name); err == nil {
			return fmt.Errorf("proxmox: cannot restore into %s: a VM with that name already exists; delete it first (this restores into a freshly built VM, it never overwrites a live one)", cfg.Name)
		} else if !errors.Is(err, vm.ErrNotFound) {
			return err
		}
		var err error
		if stage, plan, err = provision.ResumeReset(opts.RestoreFrom, cfg.Name, out); err != nil {
			return err
		}
	} else {
		// 0. Make sure the clone source is usable BEFORE anything is staged or
		// deleted. Building or replacing the base template is the slow step and
		// the one that depends on the network; running it after the delete meant a
		// failed image download left no VM behind.
		progress(out, "Checking the base image before touching %s\n", cfg.Name)
		if err := p.prepareBase(ctx, cfg, cloneOpts, out); err != nil {
			return fmt.Errorf("prepare the base image (%s was not touched): %w", cfg.Name, err)
		}

		// 1. Stage out the selected state while the source VM is still alive.
		if opts.Any() {
			// Status is the existence check AND gives the running state in one resolve,
			// without Get's discarded whole-storage listing or the extra Status call
			// this used to make.
			st, err := p.Status(cfg.Name)
			if err != nil {
				// Nothing to preserve from a VM that is not there; fall through to a
				// clean recreate rather than fail.
				if !errors.Is(err, vm.ErrNotFound) {
					return err
				}
			} else {
				if st != "Running" {
					progress(out, "Starting %s to stage its data\n", cfg.Name)
					if err := p.start(ctx, cfg.Name, out); err != nil {
						return fmt.Errorf("proxmox: starting %s for staging: %w", cfg.Name, err)
					}
				}
				var err error
				if stage, err = provision.NewStageGuard(); err != nil {
					return fmt.Errorf("proxmox: %w", err)
				}
				// Shared with the Lima Reset rather than reimplemented: what the guest
				// ACTUALLY holds decides what is staged, the rules for reading an
				// unreachable one are subtle enough that two copies would drift, and
				// the order things go back in is the same order on both backends.
				if plan, err = provision.StagePreserve(ctx, p, cfg.Name, home, user, cfg.CloneURL, opts, stage, out); err != nil {
					return stage.Fail(err)
				}
				// Recorded while the VM is still intact, so a failure that strands the
				// archives can be resumed with `sandbar reset --from-backup`.
				if err := stage.WriteManifest(provision.NewResetManifest(cfg, plan, opts)); err != nil {
					return stage.Fail(err)
				}
			}
		}

		// 2. Remember the MACs, delete the existing VM (force), then re-clone from
		// the base. From here on the staged archives are the only copy of what the
		// guest held, so every later failure keeps them — flipped BEFORE the call,
		// since a delete that reports an error may still have taken the VM with it.
		//
		// The MAC read has to happen here, while the VM still exists, and it is the
		// last thing done before it stops existing. It cannot fail the reset: see
		// proxmoxmac.go.
		var err error
		macs, err = p.nicMACs(ctx, cfg.Name)
		if err != nil && !errors.Is(err, vm.ErrNotFound) {
			progress(out, "Warning: could not read %s's MAC address(es), so the rebuilt VM will have new ones: %v\n", cfg.Name, err)
		}

		stage.DestroyingGuest()
		if err := p.Delete(cfg.Name, true); err != nil && !errors.Is(err, vm.ErrNotFound) {
			return stage.Fail(fmt.Errorf("proxmox: deleting %s: %w", cfg.Name, err))
		}
	}

	cloneVMID, err := p.ensureBaseAndClone(ctx, cfg, cloneOpts, out)
	if err != nil {
		return stage.Fail(err)
	}
	// Marked in flight now, with the token a resume uses to recognise this VM as
	// the one it may replace — shared with the Lima reset (see
	// provision.MarkRebuildCloned).
	provision.MarkRebuildCloned(ctx, stage, opts, cfg.Name, out)

	// 3. Bring the clone up to the point just before finalize, cleaning up the
	// partial VM on any failure here (as provisionClone does for a plain create).
	//
	// The MACs go back BEFORE the first boot, not after it, for two reasons that
	// point the same way: a guest that has already DHCPed under the clone's
	// generated address has taken the lease, and been seen by everything on the
	// segment, under the wrong identity — and a netN change to a RUNNING VM lands
	// in PVE's *pending* config rather than the live one, so it would not take
	// effect until something rebooted the guest anyway.
	p.applyNICMACs(ctx, cloneVMID, macs, out)
	if err := p.applyCloudInitIdentity(ctx, cloneVMID, cfg, out); err != nil {
		p.cleanupVM(ctx, cloneVMID, cfg.Name, out)
		return stage.Fail(err)
	}
	if err := p.resizeDisk(ctx, cloneVMID, "scsi0", cfg.Disk, out); err != nil {
		p.cleanupVM(ctx, cloneVMID, cfg.Name, out)
		return stage.Fail(err)
	}
	if err := p.start(ctx, cfg.Name, out); err != nil {
		p.cleanupVM(ctx, cloneVMID, cfg.Name, out)
		return stage.Fail(err)
	}
	// The replacement's own host key, pinned before anything reaches it: the
	// home restored next was written by the old guest, and nothing it contains
	// may run before sandbar knows which machine it is talking to. The old VM's
	// pin went with it; this is a new VM with new keys.
	if err := p.pinFreshClone(ctx, cfg, "", out); err != nil {
		p.cleanupVM(ctx, cloneVMID, cfg.Name, out)
		return stage.Fail(err)
	}

	// 4. Restore what the playbook must land on top of, BEFORE finalize.
	if err := provision.RestoreBeforeFinalize(ctx, p, cfg.Name, home, user, plan, stage, out); err != nil {
		return stage.Fail(fmt.Errorf("proxmox: %w", err))
	}

	// 5. Finalize, omitting the project clone only when a tree was actually staged.
	finCfg := cfg
	if plan.Project.RestoresCheckout {
		finCfg.CloneURL = ""
	}
	if err := p.runPlaybookPhase(ctx, cfg.Name, finCfg, "finalize", cfg.EffectiveHostname(), out, provision.PreservationVars{FreshClone: opts.TemplateSource == "", Home: opts.PreserveHome || plan.WholeHome, Agents: opts.PreserveAgents || plan.Agents, OnSetupRevision: opts.OnSetupRevision}); err != nil {
		return stage.Fail(err)
	}

	// 6. Restore the working trees the playbook must not clobber, AFTER finalize,
	// then re-approve the restored .env.
	if err := provision.RestoreAfterFinalize(ctx, p, cfg.Name, home, user, plan, stage, out); err != nil {
		return stage.Fail(fmt.Errorf("proxmox: %w", err))
	}

	// 7. Full success: drop the staging dir.
	stage.Done()
	progress(out, "%s is ready\n", cfg.Name)
	return nil
}

// --- shared helpers -------------------------------------------------------------

// resizeDisk grows a VM disk to size (a Lima-style size string like "100GiB"),
// waiting on the resulting task. An empty size is a no-op, and PVE treats a
// resize to the current size as a silent success, so this is safely idempotent.
func (p *proxmoxProvider) resizeDisk(ctx context.Context, vmid int, disk, size string, out io.Writer) error {
	if strings.TrimSpace(size) == "" {
		return nil
	}
	bytesN, err := parseSizeToBytes(size)
	if err != nil {
		return fmt.Errorf("proxmox: invalid disk size %q: %w", size, err)
	}
	progress(out, "Resizing %s to %s\n", disk, size)
	upid, err := p.client.ResizeDisk(ctx, vmid, disk, bytesN)
	if err != nil {
		return fmt.Errorf("proxmox: resizing %s of VMID %d: %w", disk, vmid, err)
	}
	// ResizeDisk returns an empty UPID for a no-op (already the target size);
	// only a real task needs waiting on.
	if upid.Raw != "" {
		if err := p.client.WaitTask(ctx, upid.Raw); err != nil {
			return fmt.Errorf("proxmox: resizing %s of VMID %d: %w", disk, vmid, err)
		}
	}
	return nil
}

// destroyVM stops (if needed) and deletes a VM by id, waiting on each task. Used
// for the deliberate rebuild of a stale/`--rebuild` base — a first-class delete
// whose failure aborts the operation, unlike cleanupVM's best-effort tidy.
func (p *proxmoxProvider) destroyVM(ctx context.Context, vmid int, out io.Writer) error {
	st, err := p.client.GetStatus(ctx, vmid)
	if err != nil {
		return err
	}
	if st.Status != pveStopped {
		upid, err := p.client.StopVM(ctx, vmid)
		if err != nil {
			return err
		}
		if err := p.client.WaitTask(ctx, upid.Raw); err != nil {
			return err
		}
	}
	upid, err := p.client.DeleteVM(ctx, vmid, true)
	if err != nil {
		return err
	}
	return p.client.WaitTask(ctx, upid.Raw)
}

// cleanupVM best-effort removes a VM this run created but did not finish creating
// — mirroring internal/provision/cleanup.go's role, adapted to PVE: a partial
// clone occupies a VMID that PVE will hand to someone else, so it must not be
// left behind. It runs on an already-failing path (or a cancelled context), so it
// reports what it did and never replaces the error that brought us here.
func (p *proxmoxProvider) cleanupVM(ctx context.Context, vmid int, name string, out io.Writer) {
	progress(out, "Cleaning up the partial VM %s (VMID %d)\n", name, vmid)
	// Detach from the caller's cancellation (the most common path here is a
	// context the user just cancelled) but keep it bounded.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), powerTimeout)
	defer cancel()

	// A running VM cannot be deleted, so hard-stop first. Best-effort: an already
	// stopped VM makes this error, which is fine to ignore.
	if upid, err := p.client.StopVM(cctx, vmid); err == nil {
		_ = p.client.WaitTask(cctx, upid.Raw)
	}
	if upid, err := p.client.DeleteVM(cctx, vmid, true); err != nil {
		progress(out, "Note: could not delete VMID %d (%v); remove it by hand with `qm destroy %d --purge`\n", vmid, err, vmid)
	} else if err := p.client.WaitTask(cctx, upid.Raw); err != nil {
		progress(out, "Note: could not confirm deletion of VMID %d (%v); remove it by hand with `qm destroy %d --purge`\n", vmid, err, vmid)
	}
	p.forget(name)
	_ = os.RemoveAll(p.instanceDir(name))
}

// acceptedImportExt reports whether file's extension is one PVE's download-url
// accepts for content=import. The check is on the trailing extension only, lower-
// cased, so "Image.QCOW2" passes and "disk.img" does not.
func acceptedImportExt(file string) bool {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(file), "."))
	for _, ok := range acceptedImportExts {
		if ext == ok {
			return true
		}
	}
	return false
}

// memMiB converts a Lima-style memory string ("8GiB") to whole MiB for
// pve.CreateVMOptions, returning 0 (which the create form then omits) for an
// empty or unparseable value.
func memMiB(size string) int {
	b, err := parseSizeToBytes(size)
	if err != nil {
		return 0
	}
	return int(b / (1 << 20))
}

// parseSizeToBytes parses a size string with an optional binary unit suffix
// (KiB/MiB/GiB/TiB, or the shorthand K/M/G/T and KB/MB/GB/TB — all base 1024, to
// match Lima's GiB sizing) into bytes. A bare number is bytes. It exists because
// cfg carries sizes as Lima strings while pve wants integers.
func parseSizeToBytes(size string) (int64, error) {
	s := strings.TrimSpace(size)
	if s == "" {
		return 0, errors.New("empty size")
	}
	i := 0
	for i < len(s) && (s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	num, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number followed by an optional unit", size)
	}
	var mult float64
	switch strings.ToLower(strings.TrimSpace(s[i:])) {
	case "", "b":
		mult = 1
	case "k", "kb", "kib":
		mult = 1 << 10
	case "m", "mb", "mib":
		mult = 1 << 20
	case "g", "gb", "gib":
		mult = 1 << 30
	case "t", "tb", "tib":
		mult = 1 << 40
	default:
		return 0, fmt.Errorf("unknown size unit in %q", size)
	}
	return int64(num * mult), nil
}

// renewGuestLogin stops the shared ssh master to name's guest after a playbook
// run, so the next shell is a new login that sees the groups the playbook just
// granted. The finalize playbook adds the login to `docker` over a master
// authenticated before that grant, and every session multiplexed onto it keeps
// the old group list (see sshx.Conn.StopMasterArgv). The master outlives the
// build for as long as something keeps using it, within ControlPersist, so a
// user who opened a shell soon after the build, or kept the board's monitoring
// running, got one without `docker` until the VM restarted.
//
// Best-effort, as on Lima: the VM is provisioned either way, so a failure is
// reported and never fails the build.
func (p *proxmoxProvider) renewGuestLogin(ctx context.Context, name string, out io.Writer) {
	h, _, err := p.guestConn(ctx, name)
	if err != nil {
		progress(out, "note: could not reset the ssh connection to %s (%v); if docker reports permission denied, restart the VM\n", name, err)
		return
	}
	argv := h.StopMasterArgv()
	if argv == nil {
		return // no multiplexing, so every shell is already a new login
	}
	var stderr bytes.Buffer
	if err := p.runSSH(ctx, argv, nil, io.Discard, &stderr); err != nil {
		progress(out, "note: could not reset the ssh connection to %s (%v); if docker reports permission denied, restart the VM\n", name, foldStderr(err, stderr.Bytes()))
	}
}
