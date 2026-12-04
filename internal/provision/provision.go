package provision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lullabot/sandbar/internal/baseimage"
	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/vm"
)

// inGuestScript is the bash body run inside the guest to provision one phase. It
// reproduces the original bash provisioner's run_provision: the phase vars are
// streamed in over
// stdin into tmpfs (never argv, so a finalize token never appears in a process
// listing or on the persistent disk) and removed via an EXIT trap; the playbook
// is re-synced from the still-mounted host copy first so a run always reflects
// the current working tree, then run with ansible-playbook --connection=local.
//
// The vars file gets an explicit 0600 mode (via `install -m 600`) rather than a
// restrictive global umask: a global umask would also make mode-less files the
// playbook creates — notably the apt keyrings — root-only, which breaks apt
// signature verification by the _apt sandbox user.
//
// The rsync copies only the playbook fileset, never the whole mount. In repo
// mode /mnt/playbook is the git checkout, so an unfiltered sync would drag the
// entire repository (.git, Go sources, agent tooling) into every VM — and
// readlink() on a symlink under the read-only host mount fails with EPERM, so a
// checkout containing symlinks (.claude/skills/) failed the sync outright. The
// filter list is the rsync spelling of the go:embed directives in
// playbook_embed.go: keep the two in step, and the guest gets the same tree
// whether it came from a checkout or the embedded copy. --delete-excluded makes
// /root/playbook match that set exactly, clearing junk a pre-filter base baked in.
//
// The SAND_ANSIBLE_TASK_TOTAL line exists because Ansible's default stdout
// callback prints no task count ANYWHERE in its output, so the TUI — which
// renders a progress bar on a building VM's tile — has no denominator to fill it
// with. --list-tasks supplies one, and it is exact rather than an estimate:
// Ansible announces a TASK banner even for a task it goes on to skip (a
// `when:`-gated role still announces every one of its tasks, then prints
// "skipping:"), so the static list and the live banner count agree. The +1 is
// "Gathering Facts", which every play runs and --list-tasks omits. Verified
// against a real base-phase run: 71 listed + 1 = the 72 banners it printed.
// Parsed host-side by internal/ui/ansible.go.
//
// It is best-effort by construction: if the listing fails or returns nothing
// countable, the total is 0, the tile falls back to an indeterminate bar, and
// the provision itself is untouched. A progress bar must never be able to break
// a build.
const inGuestScript = `set -eu -o pipefail
vars=/dev/shm/sand-vars.yml
trap 'rm -f "$vars"' EXIT
install -m 600 /dev/null "$vars"
cat > "$vars"
rsync -a --delete --delete-excluded \
  --include=/site.yml --include=/ansible.cfg --include=/inventory \
  --include='/roles/***' --include='/group_vars/***' --exclude='*' \
  /mnt/playbook/ /root/playbook/
cd /root/playbook
` + TaskTotalPreamble + `
ansible-playbook -i localhost, --connection=local site.yml --extra-vars @"$vars"
`

// taskTotalGuard turns the raw count from `grep -c` into the denominator the tile's
// build bar uses, and it is a const of its own so a test can execute it under a real
// /bin/sh with a stubbed $listed (see TestTaskTotalGuard) — the bug it carries is a
// shell-semantics bug and cannot be caught by reading Go.
//
// ZERO MUST BE REJECTED, not incremented. `grep -c` prints "0" and exits 1 when it
// matches nothing; the `|| true` swallows the exit status, so $listed is the STRING
// "0" — non-empty and perfectly numeric. It therefore sailed past the
// ”|*[!0-9]* guard into total=$((0 + 1)) and the guest announced a total of ONE
// task. The first `TASK [...]` banner then read 1/1 and the tile showed a filled bar
// at 100% for the whole multi-minute build: a progress bar that is pinned full and
// lying, which is strictly worse than the indeterminate 0% bar the fallback exists
// to give. A guest whose --list-tasks pass fails, or whose ansible indents its
// output differently, hits this every time.
//
// The +1 is the play's implicit gather_facts task, which --list-tasks does not list
// but which the run does execute.
const taskTotalGuard = `case "${listed:-}" in
  ''|0|*[!0-9]*) total=0 ;;
  *) total=$((listed + 1)) ;;
esac
echo "SAND_ANSIBLE_TASK_TOTAL=$total"`

// TaskTotalPreamble counts the TASK banners the ansible-playbook invocation that
// FOLLOWS it will print, and echoes them as the SAND_ANSIBLE_TASK_TOTAL marker
// internal/ui/ansible.go parses for its progress bar's denominator. It is the
// `--list-tasks` pass and taskTotalGuard as ONE unit, exported because it is not
// only this package's concern: the Proxmox backend runs the same playbook through
// its own harness (internal/provider's runPlaybookScript), and when these two
// lines lived only in this file's scripts that backend silently shipped without
// them — every Proxmox build drew a 0% bar and counted "204/0" for its whole run,
// while an identical Lima build drew a real one. Sharing the constant is what
// stops a third harness from inheriting that same gap by omission.
//
// It assumes its caller has already cd'd to the playbook directory and left the
// run's extra-vars at $vars, which every script using it sets up first.
const TaskTotalPreamble = `listed=$(ansible-playbook -i localhost, --connection=local site.yml --extra-vars @"$vars" --list-tasks 2>/dev/null | grep -cE '^ {6}[^ ]' || true)
` + taskTotalGuard

// profileGuestScript is the opt-in variant of inGuestScript, selected when the
// host has SAND_PROFILE set (see sandProfileEnabled). The profile_tasks callback
// lives in the ansible.posix collection, not ansible-core, and the default Lima
// dependency script installs only ansible-core —
// so ansible.cfg deliberately does NOT enable the callback (leaving it on
// unconditionally made every default build print a "cannot load profile_tasks"
// warning that reads to end users as a broken build). This variant installs
// ansible.posix on demand AND turns the callback on via ANSIBLE_CALLBACKS_ENABLED
// (ANSIBLE_CALLBACK_WHITELIST is the pre-2.11 spelling; setting both is harmless)
// for this run only, so timing prints; the default path (inGuestScript) does
// neither and stays collection-free and warning-free.
const profileGuestScript = `set -eu -o pipefail
vars=/dev/shm/sand-vars.yml
trap 'rm -f "$vars"' EXIT
install -m 600 /dev/null "$vars"
cat > "$vars"
rsync -a --delete --delete-excluded \
  --include=/site.yml --include=/ansible.cfg --include=/inventory \
  --include='/roles/***' --include='/group_vars/***' --exclude='*' \
  /mnt/playbook/ /root/playbook/
cd /root/playbook
ansible-galaxy collection install ansible.posix
export ANSIBLE_CALLBACKS_ENABLED=profile_tasks ANSIBLE_CALLBACK_WHITELIST=profile_tasks
` + TaskTotalPreamble + `
ansible-playbook -i localhost, --connection=local site.yml --extra-vars @"$vars"
`

// sandProfileEnabled reports whether the host opted into profiling via
// SAND_PROFILE (any non-empty value other than "0"). It gates the only place
// that ever installs an Ansible collection in the Lima flow: the default path
// stays collection-free.
func sandProfileEnabled() bool {
	v := os.Getenv("SAND_PROFILE")
	return v != "" && v != "0"
}

// Provisioner drives the base-build / clone / finalize sequence through a
// lima.Client, streaming playbook output to the caller-supplied writer.
type Provisioner struct {
	Lima *lima.Client
	// UsePublishedBase selects the baked-image path for provider creates. The
	// older convergence path remains for its separately scheduled cleanup.
	UsePublishedBase bool
	// AcquireBaseImage overrides verified image acquisition for an isolated
	// provisioner. A nil value uses the pinned release and host image store.
	AcquireBaseImage func(context.Context, lima.ImageStore, string, io.Writer) (string, error)
	// PlaybookDir is the host directory mounted into the guest at /mnt/playbook.
	// It may be left empty at construction: playbookDir() locates it lazily (and
	// caches it here) the first time a provisioning flow actually needs it. That
	// laziness is deliberate — a transport-only entrypoint like `sandbar shell`
	// constructs a Provisioner but never provisions, and must not pay for (or fail
	// on) embedded-playbook extraction just to attach to a running VM.
	PlaybookDir string
	// HostFiles is the host-access handle every base-image touch this
	// Provisioner performs (overlay read, version stamp, base lock,
	// partial-instance cleanup) reads and writes through. Left nil, it defaults
	// to the local filesystem (see hostFiles() in hostaccess.go), so a caller
	// that never sets it — every existing local-Lima construction — behaves
	// exactly as before. A remote-Lima provider sets this to its SSHHost so
	// those touches land on the host where limactl actually runs, not on this
	// one (see provider.NewRemoteLima).
	HostFiles lima.HostFiles
	// SkipDiskFlush is the owning profile's setting (profiles.Profile's field
	// of the same name), passed to every finalize and full run's extra-vars.
	SkipDiskFlush bool
}

// playbookDir returns the host playbook directory, locating it on first use when
// it was not supplied at construction. Resolving it here rather than at provider
// construction keeps `sandbar shell` from triggering playbook extraction, and keeps
// the "limactl preflight before playbook location" error ordering the CLI relies
// on (a user without limactl gets the actionable install-Lima message, not a
// playbook-extraction failure).
func (p *Provisioner) playbookDir() (string, error) {
	if p.PlaybookDir == "" {
		dir, err := LocatePlaybook()
		if err != nil {
			return "", err
		}
		p.PlaybookDir = dir
	}
	return p.PlaybookDir, nil
}

// stagedPlaybookDir locates the playbook and makes it available ON THE HOST
// WHERE LIMACTL RUNS, returning the path to mount at /mnt/playbook — for the
// base overlay (buildBase) and, pinned onto each clone, for the finalize pass
// (see lima.Client.Configure for why a clone must not keep the base's).
//
// The staging step is not optional for either caller: `limactl start`
// bind-mounts the location on its OWN host, which for remote Lima is the remote
// machine, so a local path would mount an absent directory. StagePlaybook is a
// no-op for local Lima and a refresh of the stable remote copy for remote Lima,
// stamped with the playbook's content hash so a remote that already holds this
// exact playbook is left untouched. A hash that cannot be computed is passed as
// "", which simply forces the copy — the behaviour this had before the stamp.
func (p *Provisioner) stagedPlaybookDir(ctx context.Context) (string, error) {
	dir, err := p.playbookDir()
	if err != nil {
		return "", fmt.Errorf("locate playbook: %w", err)
	}
	stamp, err := playbookContentHash(os.DirFS(dir))
	if err != nil {
		stamp = ""
	}
	mountDir, err := p.hostFiles().StagePlaybook(ctx, dir, stamp)
	if err != nil {
		return "", fmt.Errorf("stage playbook: %w", err)
	}
	return mountDir, nil
}

// step writes a phase banner to the streamed output so the user sees which
// lifecycle stage is running even before limactl/ansible prints anything — the
// slow base build and boots are otherwise long stretches of silence.
func step(out io.Writer, format string, args ...any) {
	fmt.Fprintf(out, "\n==> "+format+"\n", args...)
}

// runProvision streams one phase's extra-vars into the guest over stdin and runs
// the playbook there. Mirrors the original bash provisioner's run_provision.
//
// aptUpgrade is threaded straight through to BuildExtraVars: true only for a
// base self-refresh run (see reapplyBase), never for a cold base build and
// never for finalize.
func (p *Provisioner) runProvision(ctx context.Context, name, phase, hostname string, cfg vm.CreateConfig, aptUpgrade bool, out io.Writer, preservation ...PreservationVars) error {
	vars, err := BuildExtraVars(cfg, phase, hostname, GuestTarget{Type: p.profileType(), SkipDiskFlush: p.SkipDiskFlush}, aptUpgrade, preservation...)
	if err != nil {
		return fmt.Errorf("build extra-vars (%s): %w", phase, err)
	}
	step(out, "Provisioning %q (%s phase, Ansible)…", name, phase)
	script := inGuestScript
	if sandProfileEnabled() {
		script = profileGuestScript
	}
	setupRevision := ""
	if phase == "finalize" && len(preservation) > 0 && preservation[0].OnSetupRevision != nil {
		if dir, err := p.playbookDir(); err == nil {
			setupRevision, _ = SetupVersion(os.DirFS(dir))
		}
	}
	// Vars go over STDIN, never argv (secret hygiene).
	if err := p.Lima.Shell(ctx, name, bytes.NewReader(vars), out, "sudo", "bash", "-c", script); err != nil {
		return fmt.Errorf("provisioning (%s) failed for %q: %w", phase, name, err)
	}
	p.renewGuestLogin(ctx, name, out)
	if phase == "finalize" && len(preservation) > 0 && preservation[0].OnSetupRevision != nil {
		preservation[0].OnSetupRevision(setupRevision)
	}
	return nil
}

// renewGuestLogin stops Lima's shared ssh master for name after a playbook run,
// so the next `limactl shell` is a new guest login that sees the groups the
// playbook just granted (finalize adds the login to `docker`). Without it the
// first interactive shell rode the master opened at boot and lacked the group
// until the VM restarted. See lima.StopSSHMasterArgv.
//
// Best-effort: the VM is provisioned either way, and a failure costs only that
// group until a restart. So it never fails the build; it says what happened,
// except for a runner that cannot run host commands at all (the test fakes).
func (p *Provisioner) renewGuestLogin(ctx context.Context, name string, out io.Writer) {
	argv := lima.StopSSHMasterArgv(lima.InstanceDir(p.hostFiles(), name))
	if _, err := p.Lima.HostOutput(ctx, argv...); err != nil && !errors.Is(err, lima.ErrHostCommandsUnavailable) {
		fmt.Fprintf(out, "note: could not reset the ssh connection to %q (%v); if docker reports permission denied, restart the VM\n", name, err)
	}
}

// BuildBase creates a clone source from the verified published image.
func (p *Provisioner) BuildBase(ctx context.Context, cfg vm.CreateConfig, out io.Writer) error {
	return p.buildBase(ctx, cfg, out, newPhaseTimer(out))
}

// profileType reports which Lima-backed profile type this Provisioner serves:
// a remote-Lima provider hands it an SSHHost, and every local construction
// leaves HostFiles nil or local.
func (p *Provisioner) profileType() profiles.Type {
	if _, remote := p.HostFiles.(*lima.SSHHost); remote {
		return profiles.TypeRemoteSSH
	}
	return profiles.TypeLocal
}

func (p *Provisioner) baseImageArch(ctx context.Context) (string, error) {
	if _, remote := p.HostFiles.(*lima.SSHHost); remote {
		return baseimage.RemoteArch(ctx, p.Lima)
	}
	return baseimage.LocalArch()
}

// acquiredImage is a verified published base image on the Lima host, ready to be
// turned into a base instance.
type acquiredImage struct {
	location string
	arch     string
	entry    baseimage.ImageEntry
}

// acquirePublishedImage fetches (or finds in the host cache) the pinned base
// image and verifies it. It is its own step, separate from creating the
// instance, so a replacement can be fetched BEFORE the base it replaces is
// deleted: a failed download then leaves the old base in place instead of
// leaving the host with none.
func (p *Provisioner) acquirePublishedImage(ctx context.Context, out io.Writer) (acquiredImage, error) {
	store, ok := p.hostFiles().(lima.ImageStore)
	if !ok {
		return acquiredImage{}, fmt.Errorf("Lima host cannot store a verified base image")
	}
	arch, err := p.baseImageArch(ctx)
	if err != nil {
		return acquiredImage{}, err
	}
	entry, err := baseimage.PinnedManifest.ForArch(arch)
	if err != nil {
		return acquiredImage{}, err
	}
	acquire := p.AcquireBaseImage
	if acquire == nil {
		acquire = func(ctx context.Context, store lima.ImageStore, arch string, out io.Writer) (string, error) {
			return baseimage.Acquire(ctx, store, baseimage.PinnedManifest, arch, nil, out)
		}
	}
	location, err := acquire(ctx, store, arch, out)
	if err != nil {
		return acquiredImage{}, fmt.Errorf("acquire base image: %w", err)
	}
	return acquiredImage{location: location, arch: arch, entry: entry}, nil
}

func (p *Provisioner) buildBase(ctx context.Context, cfg vm.CreateConfig, out io.Writer, timer *phaseTimer) error {
	img, err := p.acquirePublishedImage(ctx, out)
	if err != nil {
		return err
	}
	return p.createBaseFrom(ctx, cfg, img, out, timer)
}

// createBaseFrom creates the base instance from an already-acquired image.
func (p *Provisioner) createBaseFrom(ctx context.Context, cfg vm.CreateConfig, img acquiredImage, out io.Writer, timer *phaseTimer) error {
	hf := p.hostFiles()
	location, arch, entry := img.location, img.arch, img.entry
	limaArch := "x86_64"
	if arch == "arm64" {
		limaArch = "aarch64"
	}
	mountDir, err := p.stagedPlaybookDir(ctx)
	if err != nil {
		return err
	}
	overlay, err := RenderBaseOverlay(cfg, mountDir, BaseImageSpec{Location: location, Arch: limaArch, Digest: "sha256:" + entry.SHA256})
	if err != nil {
		return fmt.Errorf("render base overlay: %w", err)
	}
	overlayPath := filepath.Join(hf.LimaHome(), "_sand", "sand-base-"+cfg.BaseName+".yaml")
	if err := hf.WriteFile(overlayPath, overlay, 0o700, 0o600); err != nil {
		return fmt.Errorf("write base overlay: %w", err)
	}
	defer func() { _ = hf.RemoveAll(overlayPath) }()
	step(out, "Creating base instance %q from verified image %s…", cfg.BaseName, baseimage.PinnedManifest.Version)
	if err := timer.time("base image creation", func() error {
		return p.Lima.CreateStreaming(ctx, cfg.BaseName, overlayPath, out)
	}); err != nil {
		p.cleanupInstance(cfg.BaseName, out)
		return fmt.Errorf("create base image %q: %w", cfg.BaseName, err)
	}
	// Booting the published image gives this Lima instance a machine ID. A
	// stopped base is copied byte-for-byte, so leaving that identity in place
	// makes every clone present the same DHCP identity. Return the disk to its
	// generalized state after Lima's first boot and before it becomes a clone
	// source; each clone then generates its own ID on first boot.
	if err := timer.time("base identity reset", func() error {
		return p.Lima.Shell(ctx, cfg.BaseName, nil, out, "sudo", "bash", "-c", GeneralizeScript)
	}); err != nil {
		return fmt.Errorf("reset base image %q machine identity: %w", cfg.BaseName, err)
	}
	step(out, "Stopping base image %q (making it idle for cloning)…", cfg.BaseName)
	if err := timer.time("base stop", func() error {
		return p.Lima.StopStreaming(ctx, cfg.BaseName, out)
	}); err != nil {
		return fmt.Errorf("stop base image %q: %w", cfg.BaseName, err)
	}
	if err := writeBaseVersionFn(hf, cfg.BaseName, baseimage.PinnedManifest.Version, time.Now()); err != nil {
		step(out, "Note: could not record the base image version (%v); it will rebuild on the next create.", err)
	}
	return nil
}

// buildLegacyBase retains the old convergence path until its separate cleanup.
func (p *Provisioner) buildLegacyBase(ctx context.Context, cfg vm.CreateConfig, out io.Writer, timer *phaseTimer) error {
	hf := p.hostFiles()
	dir, err := p.playbookDir()
	if err != nil {
		return fmt.Errorf("locate playbook: %w", err)
	}
	// Make the playbook available ON THE HOST WHERE LIMACTL RUNS and mount THAT
	// path. `limactl start` bind-mounts the overlay's `location` on its own host —
	// for remote Lima that is the remote machine, not this laptop, so a local
	// playbook path would mount an empty/absent directory. StagePlaybook is a
	// no-op for local Lima and a copy to the remote host for remote Lima.
	mountDir, err := p.stagedPlaybookDir(ctx)
	if err != nil {
		return err
	}
	overlay := renderLegacyBaseOverlay(cfg, mountDir)

	// Write the overlay where limactl will READ it — on its host, not this one.
	// os.CreateTemp would put it in this laptop's /tmp, which a remote limactl
	// cannot open ("open /tmp/sand-base-*.yaml: no such file or directory"). The
	// seam writes it beside the base's other sand state under _sand/ (local or
	// remote), and it is removed once the instance has been created from it.
	overlayPath := filepath.Join(hf.LimaHome(), "_sand", "sand-base-"+cfg.BaseName+".yaml")
	if err := hf.WriteFile(overlayPath, overlay, 0o700, 0o600); err != nil {
		return fmt.Errorf("write base overlay: %w", err)
	}
	defer func() { _ = hf.RemoveAll(overlayPath) }()

	step(out, "Building base image %q — downloads Debian and boots once; the first run takes several minutes…", cfg.BaseName)
	if err := timer.time("base image creation", func() error {
		return p.Lima.CreateStreaming(ctx, cfg.BaseName, overlayPath, out)
	}); err != nil {
		// buildBase only ever runs when the base is ABSENT or is being rebuilt from
		// scratch (the caller force-deleted it first), so the instance here is one
		// this run created — and a ^C during the Debian download leaves it
		// half-written, which makes every later `limactl list` fatal. Ours to clean
		// up. See cleanup.go.
		p.cleanupInstance(cfg.BaseName, out)
		return fmt.Errorf("create base image %q: %w", cfg.BaseName, err)
	}
	// A failure PAST this point leaves a base that booted and has a valid
	// lima.yaml: it is stale, not broken, and the next create converges or rebuilds
	// it. It is deliberately left alone — an unstamped base is already treated as
	// stale (baseversion.go), so nothing is lost by keeping it, and the apt cache it
	// has already downloaded is worth keeping.
	// Best-effort: reuse whatever a previous build harvested, so this build's
	// apt installs are CPU-bound rather than network-bound. See aptcache.go for
	// why this is a `limactl copy` round trip rather than a host mount.
	_ = timer.time("apt cache seed", func() error { return p.seedAptCache(ctx, cfg.BaseName, out) })
	if err := timer.time("base playbook", func() error {
		return p.runProvision(ctx, cfg.BaseName, "base", cfg.BaseName, cfg, false, out)
	}); err != nil {
		return err
	}
	// Best-effort: harvest whatever apt fetched this run so the NEXT rebuild can
	// reuse it. Only reached once the base playbook has actually succeeded
	// (the `return err` above exits on failure), so a failed run never harvests
	// a half-populated cache.
	_ = timer.time("apt cache harvest", func() error { return p.harvestAptCache(ctx, cfg.BaseName, out) })
	if err := timer.time("base identity reset", func() error {
		return p.Lima.Shell(ctx, cfg.BaseName, nil, out, "sudo", "bash", "-c", GeneralizeScript)
	}); err != nil {
		return fmt.Errorf("reset base image %q machine identity: %w", cfg.BaseName, err)
	}
	// Keep the base stopped: it is never used directly, only cloned — and a clone
	// needs an idle source disk.
	step(out, "Stopping base image %q (making it idle for cloning)…", cfg.BaseName)
	if err := timer.time("base stop", func() error {
		return p.Lima.StopStreaming(ctx, cfg.BaseName, out)
	}); err != nil {
		return fmt.Errorf("stop base image %q: %w", cfg.BaseName, err)
	}

	// Stamp the base with the playbook version it was built from so a later create
	// can detect drift and rebuild instead of silently cloning stale content. A
	// missing stamp (version unknown, or write failed) just forces a rebuild next
	// time, so neither branch here is fatal to the build.
	if v, err := playbookVersionFn(dir, cfg.ToolsetKey()); err != nil {
		step(out, "Note: could not record the base image's playbook version (%v); it will rebuild on the next create.", err)
	} else if err := writeBaseVersionFn(hf, cfg.BaseName, v, time.Now()); err != nil {
		step(out, "Note: could not record the base image's playbook version (%v); it will rebuild on the next create.", err)
	}
	return nil
}

// CreateOptions carries per-run INTENT — what this create is asking for — as
// distinct from vm.CreateConfig, which describes the VM being made.
//
// The distinction is load-bearing, not stylistic: a successful create records its
// vm.CreateConfig verbatim in the managed-VM registry (registry.Add), and that
// recorded config is what a later reset rebuilds the VM from. A Rebuild flag
// living on it would be persisted with the VM and would silently force a
// from-scratch base rebuild on every future reset of it.
type CreateOptions struct {
	// OnSourceRevision receives the source stamp inside the clone lock, after a
	// successful clone. Empty means the source's history cannot be proved.
	OnSourceRevision func(string)
	OnSetupRevision  func(string)
	// Rebuild destroys the base image and builds it again from the raw Debian
	// image, whatever its version stamp says. It is the escape hatch for a base
	// that the idempotent re-apply cannot fix — a hand-broken guest, or an image
	// left half-converged by something that died mid-run.
	//
	// It is an INTENT, passed down, and the destroy it asks for happens inside
	// ensureBaseStopped: under the base lock, with no clone in flight. A caller
	// that deletes the base itself before calling the provisioner deletes it
	// outside that lock — where another create may be mid-clone from the very disk
	// being removed. That is the race baselock.go exists to close, and `sand
	// create --rebuild` used to be the hole in it.
	Rebuild bool

	// OnCloned, if set, is called ONCE the clone has booted and `limactl list`
	// accepts it — i.e. at the point past which a failure no longer deletes the
	// instance — and BEFORE the long finalize/provision step. The provider uses
	// it to write an in-flight provenance marker so other controllers see the
	// VM building. It is best-effort: an error is reported to out and ignored,
	// never failing the build (a missing in-flight marker only delays
	// cross-controller visibility until completion). This package does not
	// depend on internal/provider — the callback is how the marker write is
	// injected without an import cycle.
	OnCloned func(ctx context.Context) error

	// TemplateSource is the Lima instance name of a golden template (see
	// vm.TemplateInstanceName) to clone this create from, instead of the shared
	// base image. When set, prepareBaseAndClone skips ensureBaseStopped
	// entirely — no build, no in-place re-apply, no staleness/age check — and
	// clones straight from this instance, because a template is a complete,
	// already-provisioned instance that this create is not responsible for
	// keeping current. Rebuild has no meaning in that mode.
	//
	// Left empty (the zero value, every caller before this field existed), the
	// base-image path below runs exactly as it always has.
	TemplateSource string
}

// CreateVM ensures a stopped base image exists, clones it into the target VM,
// starts it, runs the light finalize pass (hostname, git identity, optional repo
// clone), then bounces the VM so the first shell starts cleanly. Mirrors the
// original bash provisioner's launch sequence.
func (p *Provisioner) CreateVM(ctx context.Context, cfg vm.CreateConfig, out io.Writer) error {
	return p.CreateVMWithOptions(ctx, cfg, CreateOptions{}, out)
}

// CreateVMWithOptions is CreateVM with the per-run intent the TUI has no way to
// express (CreateVM's signature is the TUI's provisionFunc — see
// internal/ui/progress.go — and every job it starts is a plain create).
func (p *Provisioner) CreateVMWithOptions(ctx context.Context, cfg vm.CreateConfig, opts CreateOptions, out io.Writer) error {
	// Refuse an existing target rather than colliding on clone — the original
	// bash provisioner has the same guard. Only a definite "no such instance"
	// lets the create go on: a query that failed proves nothing, and going on
	// would end in the failed-clone cleanup deleting whatever is under that
	// name. Recreate calls createVM directly (it just deleted the target), so
	// it bypasses this check instead of racing a just-removed VM.
	exists, err := p.Lima.Exists(cfg.Name)
	if err != nil {
		return fmt.Errorf("check whether %q already exists: %w", cfg.Name, err)
	}
	if exists {
		return fmt.Errorf("instance %q already exists — delete it first, or choose a different name", cfg.Name)
	}
	return p.createVM(ctx, cfg, opts, out)
}

// createVM clones and finalizes the target, building the base image first if
// absent. It does NOT check whether the target already exists; callers that need
// that guard use CreateVM. Recreate uses createVM directly because it has just
// force-deleted the target.
func (p *Provisioner) createVM(ctx context.Context, cfg vm.CreateConfig, opts CreateOptions, out io.Writer) error {
	timer := newPhaseTimer(out)
	if err := p.prepareBaseAndClone(ctx, cfg, opts, out, timer); err != nil {
		// The clone is where this VM's directory first appears, so a ^C or a failure
		// in there can leave one half-written — and a half-written instance dir
		// (disk + cidata, no lima.yaml) makes every later `limactl list` FATAL, which
		// wedges the whole board, not just this VM. Clean up what we started. See
		// cleanup.go. Only what we started: a failure before the clone (the target
		// was taken while this create queued for the lock, or the base could not
		// be prepared) leaves nothing of ours under that name, and the instance
		// that may be there is another create's VM.
		if clonedTarget(err) {
			p.cleanupInstance(cfg.Name, out)
		}
		return err
	}
	// STAMP THE IN-FLIGHT MARKER THE MOMENT THE CLONE LANDS — not after the boot
	// below. The instance directory now exists with a valid lima.yaml, which is
	// everything the marker write and a remote reader need, and the boot plus the
	// finalize playbook that follow are the long window during which another
	// controller should already see this VM building.
	//
	// This used to run after StartStreaming, on the reasoning that a marker
	// written earlier "could be deleted by the clone-failure cleanup above". It
	// can be — and that is the DESIRED outcome, not the hazard it reads as:
	// cleanupInstance removes the whole instance directory, taking the marker
	// with it, so a failed clone leaves no claim behind. That is the same
	// lifecycle-for-free property that put the marker inside the instance dir in
	// the first place. What is genuinely unsafe is writing BEFORE the clone
	// returns, since the write would create the instance directory itself and
	// hand `limactl` a directory it did not build; that is why this sits here and
	// not earlier still.
	//
	// Best-effort: a marker that cannot be written costs other controllers their
	// tile, not this build.
	if opts.OnCloned != nil {
		if err := opts.OnCloned(ctx); err != nil {
			step(out, "Note: could not write in-flight provenance marker for %q (%v); it will appear to other clients once the build finishes.", cfg.Name, err)
		}
	}
	step(out, "Starting %q…", cfg.Name)
	if err := timer.time("clone start", func() error {
		// Size the clone before its first start: the base is built at a small
		// disk floor, so this grows the disk (and applies cpus/memory) for this
		// VM. The playbook dir goes with it so finalize rsyncs from THIS run's
		// playbook rather than whatever host directory the base was built with —
		// see lima.Client.Configure.
		pbDir, err := p.stagedPlaybookDir(ctx)
		if err != nil {
			return err
		}
		if err := p.Lima.Configure(cfg.Name, cfg.CPUs, cfg.Memory, cfg.Disk, pbDir); err != nil {
			return fmt.Errorf("configure clone %q: %w", cfg.Name, err)
		}
		if err := p.Lima.StartStreaming(ctx, cfg.Name, out); err != nil {
			return fmt.Errorf("start %q: %w", cfg.Name, err)
		}
		return nil
	}); err != nil {
		// Still "never finished being created": the clone exists but never came up,
		// so it is not a VM anyone can shell into and it does not survive. It is,
		// however, the failure with the MOST to read — a start that fails is exactly
		// when Lima has written ha.stderr.log and the serial consoles — so
		// cleanupInstance saves those off before removing the directory.
		p.cleanupInstance(cfg.Name, out)
		return err
	}
	// PAST THIS POINT THE VM IS NOT CLEANED UP. It booted, its lima.yaml is valid,
	// and `limactl list` is happy with it — so a failed or cancelled PLAYBOOK leaves
	// a VM the user can shell into and a retained log they can read, which is the
	// point of keeping a failed run. Deleting it here would throw away the evidence.
	//
	// (The in-flight provenance marker was stamped earlier, the moment the clone
	// landed — see prepareBaseAndClone's caller above.)
	if err := timer.time("finalize playbook", func() error {
		return p.runProvision(ctx, cfg.Name, "finalize", cfg.EffectiveHostname(), cfg, false, out, PreservationVars{FreshClone: opts.TemplateSource == "", OnSetupRevision: opts.OnSetupRevision})
	}); err != nil {
		return err
	}

	// The bounce used to be unconditional. Its two stated reasons are both gone:
	//   - the finalize apt upgrade, which no longer exists, and
	//   - docker-group membership. The published image has no login, so
	//     finalize adds the cloud-init login to `docker` (roles/user). That
	//     does not need a bounce, but it does need a new ssh login: Lima's
	//     shared master was opened at boot, before the grant, and every
	//     `limactl shell` riding it inherits the old groups. runProvision
	//     stops that master once the playbook succeeds (renewGuestLogin), so
	//     the first interactive shell authenticates afresh.
	//   - the hostname change was also checked (not just assumed): verified live
	//     against a running VM that `hostnamectl set-hostname` (what
	//     roles/base's "Set hostname" task uses) takes effect immediately, with
	//     no reboot — a fresh `limactl shell` right after the change already
	//     reports the new name via `hostname`, `cat /etc/hostname`, and
	//     `hostnamectl`, and /etc/hosts is rewritten by the same playbook run
	//     (a template task, not reboot-gated either). Nothing caches the old
	//     name across a fresh process.
	// What is left is a genuine reboot request from the guest itself.
	if p.needsReboot(ctx, cfg.Name) {
		step(out, "Restarting %q to apply a pending reboot…", cfg.Name)
		if err := timer.time("bounce", func() error {
			if err := p.Lima.StopStreaming(ctx, cfg.Name, out); err != nil {
				return fmt.Errorf("stop %q: %w", cfg.Name, err)
			}
			if err := p.Lima.StartStreaming(ctx, cfg.Name, out); err != nil {
				return fmt.Errorf("restart %q: %w", cfg.Name, err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	timer.summary()
	return nil
}

// needsReboot reports whether the guest itself is asking for a restart.
// /var/run/reboot-required is written by Debian's kernel/libc upgrade
// machinery (update-notifier-common's hook); a genuine miss (the file does
// not exist) and a communication failure both read as "no reboot needed" —
// the caller has no more information than "the marker was not confirmed
// present", and treating an unreachable guest as reboot-required would just
// trade one unconditional bounce for another.
func (p *Provisioner) needsReboot(ctx context.Context, name string) bool {
	var buf bytes.Buffer
	err := p.Lima.Shell(ctx, name, nil, &buf, "test", "-e", "/var/run/reboot-required")
	return err == nil
}

// hasLiveTmux reports whether the guest's persistent `main` tmux session
// (internal/guestsh) is up. `=main` is an exact-match target, matching
// guestsh's own care to never match a same-prefixed session.
func (p *Provisioner) hasLiveTmux(ctx context.Context, name string) bool {
	var buf bytes.Buffer
	err := p.Lima.Shell(ctx, name, nil, &buf, "tmux", "has-session", "-t", "=main")
	return err == nil
}

// prepareBaseAndClone is the base image's WHOLE critical section: prepare it, then
// clone from it, with the base lock (baselock.go) held across BOTH.
//
// The clone has to be inside the lock, and it was not. The lock was taken and
// released inside ensureBaseStopped, so it covered the decision to build or rebuild
// the base and then let go — while the 40-60s clone that READS that base ran
// unprotected. baselock.go's own doc lists "the stale-base path can DELETE the base
// while another create is cloning from it" among the races it closes, and it did not
// close that one: playbookVersionFn is a content hash of the playbook fileset, so
// it changes at RUNTIME whenever a playbook file is edited. Edit a playbook file
// while a create is cloning, start a second create, and that create takes the free
// lock, decides the base is stale, and force-deletes the instance the first create
// is reading its disk from.
//
// Everything that can destroy or mutate the base image is therefore reached through
// HERE and nowhere else — the from-scratch build, the in-place re-apply, and
// --rebuild's destroy (CreateOptions.Rebuild). A caller that "helpfully" deletes the
// base before calling the provisioner puts that destroy back outside the lock, which
// is precisely the bug this closed.
//
// The cost is that two concurrent creates serialize their clones. That is the right
// trade: a clone is seconds to a minute, while the Ansible run that follows it —
// which is the expensive part, and the part concurrency was for — still overlaps
// freely. The alternative (a shared/exclusive lock, readers cloning in parallel while
// a writer rebuilds) buys back that minute at the price of lock-upgrade semantics
// nobody should have to reason about while a VM's disk is being deleted underneath
// them.
//
// A failure returned before this run's clone began is wrapped in
// *notClonedError (see clonedTarget): nothing under cfg.Name is this run's, so
// the caller's failed-clone cleanup must leave that name alone.
func (p *Provisioner) prepareBaseAndClone(ctx context.Context, cfg vm.CreateConfig, opts CreateOptions, out io.Writer, timer *phaseTimer) (err error) {
	cloning := false
	defer func() {
		if err != nil && !cloning {
			err = &notClonedError{err: err}
		}
	}()

	// A template-sourced create/reset is a completely separate, much shorter
	// critical section: verify the template instance is actually there, take
	// the SAME lock (keyed on the template instance rather than the base) so a
	// concurrent snapshot/delete of that template cannot race this clone, and
	// clone straight from it. None of ensureBaseStopped's build/converge/
	// refresh machinery applies — a template is not a shared, mutable resource
	// this create maintains, it is a fixed snapshot — so this branch returns
	// before any of that code is reached, leaving the base-image path below
	// completely untouched for every non-template call.
	if opts.TemplateSource != "" {
		if err := p.requireTemplate(opts.TemplateSource); err != nil {
			return err
		}
		release, err := lockBase(ctx, p.hostFiles(), opts.TemplateSource, out)
		if err != nil {
			return err // only a cancelled context gets here
		}
		defer release()

		if err := p.requireFreeCloneTarget(cfg.Name); err != nil {
			return err
		}
		cloning = true
		step(out, "Cloning %q from template %q…", cfg.Name, opts.TemplateSource)
		if err := timer.time("clone", func() error {
			return p.Lima.CloneStreaming(ctx, opts.TemplateSource, cfg.Name, out)
		}); err != nil {
			return fmt.Errorf("clone %q -> %q: %w", opts.TemplateSource, cfg.Name, err)
		}
		if opts.OnSourceRevision != nil {
			opts.OnSourceRevision(readBaseVersionFn(p.hostFiles(), opts.TemplateSource))
		}
		return nil
	}

	release, err := lockBase(ctx, p.hostFiles(), cfg.BaseName, out)
	if err != nil {
		return err // only a cancelled context gets here
	}
	// Released on EVERY exit, including a cancelled build's. A build that dies
	// holding this lock wedges every other create on the machine behind a job that
	// is already over.
	defer release()

	// One-time rename of a base built by a pre-rename sand, under the lock and
	// before the base is inspected, so ensureBaseStopped finds the migrated base
	// already in place instead of rebuilding it.
	p.migrateLegacyBase(ctx, cfg, out)

	if err := p.ensureBaseStopped(ctx, cfg, opts, out, timer); err != nil {
		return err
	}

	if err := p.requireFreeCloneTarget(cfg.Name); err != nil {
		return err
	}
	cloning = true
	step(out, "Cloning %q from base image %q…", cfg.Name, cfg.BaseName)
	if err := timer.time("clone", func() error {
		return p.Lima.CloneStreaming(ctx, cfg.BaseName, cfg.Name, out)
	}); err != nil {
		return fmt.Errorf("clone %q -> %q: %w", cfg.BaseName, cfg.Name, err)
	}
	if opts.OnSourceRevision != nil {
		opts.OnSourceRevision(readBaseVersionFn(p.hostFiles(), cfg.BaseName))
	}
	return nil
}

// requireFreeCloneTarget refuses to clone onto a name that is already taken.
// It runs under the lock, immediately before the clone, because CreateVM's own
// "already exists" guard runs before the lock and the wait for it can last
// minutes: two creates of one name both pass that guard, and the first to get
// the lock clones the VM and starts booting it. The second must stop here. If it
// went on, `limactl clone` would refuse the existing directory, and the
// failed-clone cleanup would then find that directory and force-delete the other
// create's VM.
//
// It asks the same question `limactl clone` does: does the instance directory
// exist? A directory limactl cannot load (another clone still writing it) is
// taken too. A stat that fails for any other reason is not an answer, so it
// stops the create rather than guessing the name is free.
func (p *Provisioner) requireFreeCloneTarget(name string) error {
	hf := p.hostFiles()
	dir := instanceDir(hf, name)
	if dir == "" {
		return nil
	}
	_, err := hf.Stat(dir)
	switch {
	case err == nil:
		return fmt.Errorf("instance %q already exists — delete it first, or choose a different name", name)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return fmt.Errorf("check whether %q already exists before cloning it: %w", name, err)
	}
}

// notClonedError marks a prepareBaseAndClone failure that happened before this
// run started cloning the target. Whatever is under the target's name then
// belongs to someone else, or does not exist.
type notClonedError struct{ err error }

func (e *notClonedError) Error() string { return e.err.Error() }
func (e *notClonedError) Unwrap() error { return e.err }

// clonedTarget reports whether a prepareBaseAndClone failure came after this run
// began cloning the target, which is the only case in which a directory under
// the target's name can be this run's to clean up.
func clonedTarget(err error) bool {
	var nc *notClonedError
	return !errors.As(err, &nc)
}

// requireTemplate fails unless the named golden-template instance exists.
func (p *Provisioner) requireTemplate(name string) error {
	if _, err := p.Lima.Get(name); err != nil {
		if errors.Is(err, vm.ErrNotFound) {
			return fmt.Errorf("template %q not found: %w", name, err)
		}
		return err
	}
	return nil
}

// prepareSource does everything prepareBaseAndClone does up to the clone: it
// makes the clone source exist, current and stopped, under the same lock, and
// then lets go of it. A reset calls it BEFORE touching the VM being reset, so
// the slow, network-dependent step — building or replacing the base — happens
// while a failure still costs nothing. The clone that follows re-runs
// ensureBaseStopped, which is a cheap no-op on a base this call just readied;
// if another process changed the base in between, that re-run simply acts on
// what it finds, exactly as it did before this pre-check existed.
func (p *Provisioner) prepareSource(ctx context.Context, cfg vm.CreateConfig, opts CreateOptions, out io.Writer, timer *phaseTimer) error {
	if opts.TemplateSource != "" {
		return p.requireTemplate(opts.TemplateSource)
	}
	release, err := lockBase(ctx, p.hostFiles(), cfg.BaseName, out)
	if err != nil {
		return err // only a cancelled context gets here
	}
	defer release()
	p.migrateLegacyBase(ctx, cfg, out)
	return p.ensureBaseStopped(ctx, cfg, opts, out, timer)
}

// legacyBaseName is the base image's pre-rename name. A machine provisioned by an
// older sand carries a Lima instance under it; migrateLegacyBase renames that
// instance to the current default base so the built base is reused rather than
// rebuilt. It mirrors the registry's own rewrite (registry.renameBase).
const legacyBaseName = "claude-base"

// migrateLegacyBase renames a pre-existing base Lima instance from legacyBaseName
// to the base this create targets, so a user upgrading across the rename reuses the
// base they already built instead of paying for a from-scratch rebuild (Debian
// re-download + a full playbook run). It is one-time and entirely best-effort:
//
//   - It runs ONLY under the base lock, which its caller holds, because it clones
//     and then DELETES a base image — precisely the mutation baselock.go says may
//     never happen outside the lock.
//   - It fires only when THIS create targets the current default base (a user who
//     asked for a different --base is not affected by the default's rename) and a
//     legacy instance actually exists on disk. That existence check is a host-side
//     stat, not a limactl call, so the common path — no legacy base — adds nothing
//     to the sequence every create runs.
//   - Every failure is non-fatal and leaves the legacy base intact: it returns, and
//     ensureBaseStopped then builds the new base from scratch — the exact behaviour
//     that existed before this migration. Nothing the user built is lost.
func (p *Provisioner) migrateLegacyBase(ctx context.Context, cfg vm.CreateConfig, out io.Writer) {
	if cfg.BaseName == legacyBaseName || cfg.BaseName != vm.DefaultCreateConfig().BaseName {
		return // not the default base's rename — nothing to migrate
	}
	hf := p.hostFiles()
	// Cheap host-side gate: with no legacy instance dir there is nothing to rename,
	// and this must cost zero limactl calls on the overwhelmingly common path. The
	// stat goes through the host-access seam (not os.Stat) so a remote-Lima
	// provider checks — and renames — the base on the host that actually owns it.
	if _, err := hf.Stat(filepath.Join(hf.LimaHome(), legacyBaseName, "lima.yaml")); err != nil {
		return
	}
	// Target already present (a prior create migrated or built it) — leave both
	// alone and let ensureBaseStopped reconcile the target as usual. A query
	// that failed is not an absent target: cloning onto a base that is there
	// fails, and the cleanup after that failure would delete it.
	if exists, err := p.Lima.Exists(cfg.BaseName); err != nil || exists {
		return
	}
	oldStatus, err := p.Lima.Status(legacyBaseName)
	if err != nil || oldStatus == "" {
		return // limactl disagrees with the dir stat (mid-delete/corrupt) — do not touch it
	}

	step(out, "Renaming base image %q to %q (one-time; reuses the built base, no rebuild)…", legacyBaseName, cfg.BaseName)

	// Clone is Lima's only copy primitive, and a consistent clone needs a stopped
	// source — which a base normally already is, but make sure.
	if oldStatus != "Stopped" {
		if err := p.Lima.StopStreaming(ctx, legacyBaseName, out); err != nil {
			step(out, "Note: could not stop %q to migrate it (%v); it will be rebuilt under the new name instead.", legacyBaseName, err)
			return
		}
	}
	if err := p.Lima.CloneStreaming(ctx, legacyBaseName, cfg.BaseName, out); err != nil {
		// A half-written clone dir (disk, no lima.yaml) makes every later `limactl
		// list` fatal, so clear it — the same guard buildBase takes on a failed create.
		p.cleanupInstance(cfg.BaseName, out)
		step(out, "Note: could not migrate the base image (%v); it will be rebuilt under the new name instead.", err)
		return
	}
	// Carry the version stamp (with its BuiltAt) so the migrated base is seen as
	// current, not re-applied on the spot. Read+write+remove through the
	// host-access seam rather than os.Rename so it operates on the host where the
	// base actually lives (the remote host for remote Lima, where os.Rename would
	// silently no-op on a non-existent local path). A miss here just costs one
	// re-apply.
	if data, rerr := hf.ReadFile(baseVersionPath(hf, legacyBaseName)); rerr == nil {
		if werr := hf.WriteFile(baseVersionPath(hf, cfg.BaseName), data, 0o700, 0o600); werr != nil {
			step(out, "Note: could not carry the base version stamp across the rename (%v); the base will be re-applied once.", werr)
		} else {
			_ = hf.RemoveAll(baseVersionPath(hf, legacyBaseName))
		}
	}
	// Reclaim the old instance and its lock. Non-fatal: a lingering legacy base is
	// wasted disk and an unmanaged tile, not a broken create.
	if err := p.Lima.Delete(legacyBaseName, true); err != nil {
		step(out, "Note: migrated the base but could not delete the old %q (%v); remove it with `limactl delete %s`.", legacyBaseName, err, legacyBaseName)
	}
	_ = hf.RemoveAll(baseLockPath(hf, legacyBaseName))
}

// baseStatus reads the base image's status for the decision ensureBaseStopped
// and ensurePublishedBaseStopped make on it. Only limactl's definite "no such
// instance" means the base is absent and may be built. A query that failed (a
// dropped ssh connection to a remote Lima host, a limactl that died) is returned
// as an error: read as "absent", it started a build over the healthy base, the
// build's `limactl start --name` refused the existing instance, and the
// failed-build cleanup force-deleted the shared base every VM is cloned from.
func (p *Provisioner) baseStatus(name string) (status string, exists bool, err error) {
	status, err = p.Lima.Status(name)
	switch {
	case errors.Is(err, vm.ErrNotFound):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("check base image %q (it was left untouched): %w", name, err)
	}
	return status, status != "", nil
}

// ensureBaseStopped makes sure the base image exists, is current, and is stopped —
// a clone needs an idle source disk carrying the playbook this create was asked
// for. It has four outcomes: build the base from scratch (it is absent, or
// --rebuild asked for a fresh one), converge it in place (it exists but its
// playbook version is stale), refresh it in place (it exists, its version is
// current, but it has gone past baseMaxAge without an apt upgrade), or leave it
// alone (it is current and fresh), stopping it if something left it running.
//
// EVERY READ HERE HAPPENS AFTER THE LOCK. The caller (prepareBaseAndClone) holds
// the exclusive base lock around this whole function and the clone that follows
// it, and the status, the version stamp, AND the build timestamp are read INSIDE
// it, never cached outside and carried in. That is not a formality: a create that
// blocked for minutes behind someone else's rebuild or refresh must see what that
// work left behind. A staleness or age verdict formed before the wait is a
// verdict about a base that no longer exists in that state — act on it and this
// create redoes work that finished while it queued.
func (p *Provisioner) ensureBaseStopped(ctx context.Context, cfg vm.CreateConfig, opts CreateOptions, out io.Writer, timer *phaseTimer) error {
	if p.UsePublishedBase {
		return p.ensurePublishedBaseStopped(ctx, cfg, opts, out, timer)
	}
	status, exists, err := p.baseStatus(cfg.BaseName)
	if err != nil {
		return err
	}

	// --rebuild: destroy the base and build it again from the raw Debian image.
	// THIS is where that destroy belongs — under the lock, with no clone in flight
	// (see CreateOptions.Rebuild).
	if exists && opts.Rebuild {
		step(out, "Rebuilding base image %q from scratch…", cfg.BaseName)
		if err := p.Lima.Delete(cfg.BaseName, true); err != nil {
			return fmt.Errorf("delete base image %q for rebuild: %w", cfg.BaseName, err)
		}
		exists = false
	}

	// A base built from an older playbook would clone stale content into every new
	// VM, so bring it up to date when the current playbook differs from what it was
	// stamped with. The check is host-side (a content hash and a stamp file), adding
	// no limactl calls to the common up-to-date path.
	if exists {
		// Report retained tools regardless of which branch below runs. The base is
		// shared and a converge-in-place cannot uninstall (see mergeToolsetVersion),
		// so a de-selected tool stays on the base — and therefore in this clone —
		// whether or not anything else about the base is stale. Warning only on the
		// converge branch would mean the plain `--with-go=false` case, where nothing
		// else changed and nothing is re-applied, said nothing at all.
		if lost := shrunkTools(readBaseVersionFn(p.hostFiles(), cfg.BaseName), cfg.ToolsetKey()); len(lost) > 0 {
			step(out, "Note: %s were de-selected but remain installed on the base image.\n    Ansible cannot uninstall them. Rebuild the base to remove them\n    (sandbar create --rebuild, or the \"Rebuild base image\" toggle in the form).", strings.Join(lost, ", "))
		}
		if want, stale := p.baseStale(cfg, out); stale {
			// Ansible is idempotent, so a playbook edit only needs its DELTA applied:
			// converge the existing base in place instead of paying for a Debian
			// re-download and a from-scratch run of every task in the play.
			//
			// But ONLY a base that was created from the same overlay this create would
			// use — same playbook mount, same bootstrap script. A base created from a
			// different one either runs a playbook that is not ours (and gets stamped
			// as if it were) or runs ours without the prerequisites it is allowed to
			// assume. baseoverlay.go is entirely about why. When it cannot be
			// converged, rebuild it: that re-creates it under the current overlay,
			// which is the behaviour that existed before the re-apply did.
			convergeable, why := p.baseConvergeable(cfg)
			if convergeable {
				return p.reapplyBase(ctx, cfg, want, status, out, timer, false)
			}
			step(out, "Base image %q cannot be updated in place (%s); rebuilding it from scratch…", cfg.BaseName, why)
			if err := p.Lima.Delete(cfg.BaseName, true); err != nil {
				return fmt.Errorf("delete stale base image %q: %w", cfg.BaseName, err)
			}
			exists = false
		} else if want != "" && p.baseNeedsRefresh(cfg, out) {
			// The base's CONTENT is current (want came back non-empty: the version
			// comparison actually succeeded and matched), but its PACKAGES have gone
			// stale: apt upgrades have landed upstream since it was last built or
			// refreshed. Bring it up to date with ONE in-place apt upgrade here, so
			// every clone taken from it afterwards skips the upgrade entirely — instead
			// of every clone re-paying for it in the finalize phase, which is what this
			// task removes.
			//
			// want=="" means baseStale could not even determine the current playbook
			// version (a genuine lookup error) and is already reusing the base as-is;
			// piling an age-driven mutation on top of a base we cannot positively
			// confirm is current would be acting on a guess, not a fact.
			convergeable, why := p.baseConvergeable(cfg)
			if convergeable {
				return p.reapplyBase(ctx, cfg, want, status, out, timer, true)
			}
			// Un-convergeable (baseoverlay.go: different playbook mount or bootstrap
			// script) — the same fallback the version-staleness branch above takes.
			// Rebuilding from scratch both fixes the overlay mismatch and leaves the
			// base freshly stamped, so this is not a wedge.
			step(out, "Base image %q cannot be refreshed in place (%s); rebuilding it from scratch…", cfg.BaseName, why)
			if err := p.Lima.Delete(cfg.BaseName, true); err != nil {
				return fmt.Errorf("delete base image %q for refresh: %w", cfg.BaseName, err)
			}
			exists = false
		}
	}

	switch {
	case !exists:
		if err := p.buildLegacyBase(ctx, cfg, out, timer); err != nil {
			return err
		}
	case status != "Stopped":
		step(out, "Stopping base image %q (making it idle for cloning)…", cfg.BaseName)
		if err := p.Lima.StopStreaming(ctx, cfg.BaseName, out); err != nil {
			return fmt.Errorf("stop base image %q: %w", cfg.BaseName, err)
		}
	}
	return nil
}

// ensurePublishedBaseStopped compares the existing base with the pinned image
// release under the same lock as the clone. An older base is replaced from
// verified bytes; in-guest playbook convergence and apt refresh do not run.
func (p *Provisioner) ensurePublishedBaseStopped(ctx context.Context, cfg vm.CreateConfig, opts CreateOptions, out io.Writer, timer *phaseTimer) error {
	status, exists, err := p.baseStatus(cfg.BaseName)
	if err != nil {
		return err
	}
	if exists {
		have := readBaseVersionFn(p.hostFiles(), cfg.BaseName)
		if opts.Rebuild || have != baseimage.PinnedManifest.Version {
			step(out, "Replacing base image %q with published image %s…", cfg.BaseName, baseimage.PinnedManifest.Version)
			// Fetch the replacement BEFORE deleting what it replaces. The download
			// is the step that fails (offline, release asset moved, disk full), and
			// doing it second left the host with no base at all: every later create
			// or reset then had to win that download before it could do anything.
			img, err := p.acquirePublishedImage(ctx, out)
			if err != nil {
				return fmt.Errorf("%w (the existing base image %q was left in place)", err, cfg.BaseName)
			}
			if err := p.Lima.Delete(cfg.BaseName, true); err != nil {
				return fmt.Errorf("delete base image %q: %w", cfg.BaseName, err)
			}
			return p.createBaseFrom(ctx, cfg, img, out, timer)
		}
	}
	if !exists {
		return p.buildBase(ctx, cfg, out, timer)
	}
	if status != "Stopped" {
		step(out, "Stopping base image %q (making it idle for cloning)…", cfg.BaseName)
		if err := p.Lima.StopStreaming(ctx, cfg.BaseName, out); err != nil {
			return fmt.Errorf("stop base image %q: %w", cfg.BaseName, err)
		}
	}
	return nil
}

// reapplyBase converges an existing base image IN PLACE: start it, re-run the
// base-phase playbook against it, re-stamp it, and stop it again, ready to be
// cloned. It is the whole point of the playbook-development inner loop — an edit
// to one role costs the delta Ansible actually has to apply, not a Debian download
// and a from-scratch run of every task in the play. ensureBaseStopped's 30-day
// self-refresh reuses this SAME machinery (start -> converge -> stamp -> stop)
// rather than duplicating it, with aptUpgrade=true as the only difference.
//
// It runs under the base lock, held by prepareBaseAndClone across this AND the
// clone that follows: the base is RUNNING for the duration of the playbook, and a
// clone taken from a running base copies a disk that is being written to.
//
// version is the stamp to record on success — read (under the lock) BEFORE the
// run, not recomputed after it. The playbook directory is a live working tree; if
// it is edited while the run is in flight, a recomputed stamp would swear the base
// carries content it never saw. A stamp that is older than the base is harmless
// (the next create converges the difference); a stamp that is NEWER than the base
// is a lie that no later create can detect.
//
// aptUpgrade is passed straight to runProvision/BuildExtraVars: true only for the
// 30-day self-refresh (ensureBaseStopped's baseNeedsRefresh), which emits
// base_apt_upgrade so roles/base/tasks/main.yml runs its "Upgrade all apt
// packages" task; false for a playbook-version re-apply, which must not pay for
// an upgrade it did not ask for.
//
// THE STAMP IS WRITTEN ONLY ON A FULL, SUCCESSFUL RUN. On any failure — a broken
// task, a cancelled context, a killed limactl — the old stamp stays exactly where
// it is, so the base remains unambiguously stale/aged and the next create retries
// it. A fresh stamp on a half-converged base is the worst outcome available here:
// it is undetectable, and every clone taken from that base afterwards inherits it.
func (p *Provisioner) reapplyBase(ctx context.Context, cfg vm.CreateConfig, version, status string, out io.Writer, timer *phaseTimer, aptUpgrade bool) error {
	step(out, "Re-applying the playbook to base image %q (Ansible is idempotent: only the changes are applied)…", cfg.BaseName)

	// The base is normally Stopped (that is how it is kept, for cloning). Anything
	// else means a previous run left it up — including a re-apply that was
	// interrupted between its playbook and its stop — and starting a running
	// instance is a no-op worth skipping rather than relying on.
	if status != "Running" {
		if err := timer.time("base start", func() error {
			return p.Lima.StartStreaming(ctx, cfg.BaseName, out)
		}); err != nil {
			return fmt.Errorf("start base image %q for re-apply: %w", cfg.BaseName, err)
		}
	}

	// Best-effort, same as buildBase: reuse whatever a previous build harvested.
	_ = timer.time("apt cache seed", func() error { return p.seedAptCache(ctx, cfg.BaseName, out) })

	// The same in-guest script as the build: the phase vars over stdin (never
	// argv), the same rsync of the playbook fileset out of /mnt/playbook, and its
	// own SAND_ANSIBLE_TASK_TOTAL marker — this is a THIRD Ansible run down the
	// same pipe, and without its own denominator the TUI's progress bar would keep
	// counting its task banners against the previous run's total
	// (internal/ui/ansible.go).
	if err := timer.time("base playbook", func() error {
		return p.runProvision(ctx, cfg.BaseName, "base", cfg.BaseName, cfg, aptUpgrade, out)
	}); err != nil {
		return err // NO STAMP: leave the base unambiguously stale (see above).
	}

	// Best-effort, same as buildBase: harvest for the next rebuild. Only reached
	// once the base playbook above has actually succeeded.
	_ = timer.time("apt cache harvest", func() error { return p.harvestAptCache(ctx, cfg.BaseName, out) })
	if err := timer.time("base identity reset", func() error {
		return p.Lima.Shell(ctx, cfg.BaseName, nil, out, "sudo", "bash", "-c", GeneralizeScript)
	}); err != nil {
		return fmt.Errorf("reset base image %q machine identity: %w", cfg.BaseName, err)
	}

	// Converged. Stamp it before the stop: the stamp describes the base's CONTENT,
	// which is now correct whatever the stop does next. A write failure is not fatal
	// to the create — an unstamped base simply reads as stale and is converged again
	// next time, the same posture buildBase takes.
	//
	// The stamp's timestamp is the apt-age clock (baseNeedsRefresh), NOT "when did
	// we last touch the base". A content-only re-apply upgrades no packages, so it
	// carries the prior build time forward: stamping "now" here would restart the
	// 30-day clock on every playbook edit, and a base edited more often than that
	// would never be upgraded at all — which, with finalize's apt upgrade gone, means
	// no VM would ever get a security update. Only the aptUpgrade run resets it.
	builtAt := time.Now()
	if !aptUpgrade {
		if prior, ok := readBaseBuiltAtFn(p.hostFiles(), cfg.BaseName); ok {
			builtAt = prior
		}
	}
	if err := writeBaseVersionFn(p.hostFiles(), cfg.BaseName, version, builtAt); err != nil {
		step(out, "Note: could not record the base image's playbook version (%v); it will be re-applied again on the next create.", err)
	}

	step(out, "Stopping base image %q (making it idle for cloning)…", cfg.BaseName)
	if err := timer.time("base stop", func() error {
		return p.Lima.StopStreaming(ctx, cfg.BaseName, out)
	}); err != nil {
		return fmt.Errorf("stop base image %q: %w", cfg.BaseName, err)
	}
	return nil
}

// baseStale reports whether an existing base image was built from a different
// playbook version than the one that would be mounted now — and, when it was, the
// version the base has to be brought up to (which its caller records only once the
// base actually carries it). It streams the reason whenever it says yes.
//
// A missing/unreadable stamp counts as stale, so a base built before version
// stamping is converged once. So does a stamp written by the old git-HEAD scheme
// (no "v2:" prefix): an upgrading user converges onto the content-hash scheme once
// rather than trusting a stamp a different versioning scheme vouched for. A
// version-lookup error (a genuine filesystem problem — the content-hash scheme
// cannot fail merely for "not a git checkout" the way the old scheme did) is
// treated as NOT stale: better to reuse the base than to churn it on every create.
func (p *Provisioner) baseStale(cfg vm.CreateConfig, out io.Writer) (version string, stale bool) {
	baseName := cfg.BaseName
	dir, err := p.playbookDir()
	if err != nil {
		step(out, "Note: could not locate the playbook (%v); reusing the existing base image %q.", err, baseName)
		return "", false
	}
	want, err := playbookVersionFn(dir, cfg.ToolsetKey())
	if err != nil {
		step(out, "Note: could not determine the current playbook version (%v); reusing the existing base image %q.", err, baseName)
		return "", false
	}
	have := readBaseVersionFn(p.hostFiles(), baseName)

	// Compare against what the base will actually CONTAIN once converged — the
	// current playbook hash plus the union of its existing and requested tools —
	// not against the requested selection alone. A converge-in-place only adds, so
	// a bare de-selection changes nothing on the base and must not read as stale;
	// treating it as stale is what made alternating selections re-converge the one
	// shared base forever (mergeToolsetVersion explains the ping-pong in full).
	want = mergeToolsetVersion(want, have)
	if have == want {
		return want, false
	}
	switch {
	case have == "":
		step(out, "Base image %q has no recorded playbook version; bringing it up to date with the current playbook (%s)…", baseName, shortVersion(want))
	case !strings.HasPrefix(have, playbookVersionPrefix):
		step(out, "Base image %q was built by an older version scheme; bringing it up to date with the current playbook (%s)…", baseName, shortVersion(want))
	default:
		step(out, "Base image %q was built from playbook %s but the current playbook is %s; bringing it up to date…", baseName, shortVersion(have), shortVersion(want))
	}
	return want, true
}

// baseMaxAge is how long a base image may run without a full `apt upgrade`
// before a create refreshes it once, in place, under the base lock, instead of
// every future clone paying for the upgrade itself in the finalize phase.
const baseMaxAge = 30 * 24 * time.Hour

// baseNeedsRefresh reports whether an already-current (non-stale) base has gone
// past baseMaxAge since it was last built or refreshed, and streams the reason
// when it has. It is called only after baseStale has said "not stale" for cfg —
// staleness (a playbook edit) and age (apt drift) are independent dimensions,
// and a base can be current in content while still needing an apt upgrade.
//
// A missing or unparseable BuiltAt — a base built before this task, or a
// corrupt stamp — is read as "cannot prove this base is fresh" and refreshes it
// once, the same "never guess" posture baseStale takes for an
// unparseable/missing version. After that one refresh the stamp carries a real
// timestamp and this reads normally from then on.
func (p *Provisioner) baseNeedsRefresh(cfg vm.CreateConfig, out io.Writer) bool {
	baseName := cfg.BaseName
	builtAt, ok := readBaseBuiltAtFn(p.hostFiles(), baseName)
	if !ok {
		step(out, "Base image %q has no recorded build time; refreshing it once now (other creates will queue behind this)…", baseName)
		return true
	}
	age := time.Since(builtAt)
	if age <= baseMaxAge {
		return false
	}
	step(out, "Base image %q is older than %d days; refreshing it once now (other creates will queue behind this)…", baseName, int(baseMaxAge/(24*time.Hour)))
	return true
}

// ResetOptions selects which of a VM's local state survives a reset. The zero
// value rebuilds the VM cleanly from the base image, keeping nothing.
type ResetOptions struct {
	// OnSourceRevision is used by providers to record the actual clone source.
	OnSourceRevision func(string)
	OnSetupRevision  func(string)
	PreserveAgents   bool // keep all supported coding-agent settings and files
	PreserveProject  bool // keep the per-org checkout + restored .env

	// PreserveHome keeps the ENTIRE guest home directory, and is the option for
	// the common reason to rebuild a VM that is working fine: picking up playbook
	// changes. It subsumes every other option here — the home archive already
	// contains the Claude login, the project tree and every checkout — so
	// StagePreserve short-circuits the rest rather than copying anything twice.
	//
	// It is not the safe default and must not become one. Preserving a home means
	// a full copy of it crosses onto the host and back, which is exactly what a
	// user resetting a VM they suspect has been fed a prompt injection is trying
	// to get away from, and it is the slowest and largest thing a reset can do.
	PreserveHome bool

	// PreservePaths are individual directories inside the guest home to carry
	// across — the git checkouts and linked worktrees a user picks by hand, which
	// the host-side checkout registry (internal/checkouts) discovered on the last
	// sweep. Accepted as absolute guest paths, "~/"-relative paths, or plain
	// home-relative ones; anything outside the home is refused before the VM is
	// touched (see preservePathRel).
	//
	// This is what makes a reset able to keep work that the VM's own recorded
	// clone URL knows nothing about: a second repo cloned by hand, or the
	// worktree an agent created three levels down inside the first one.
	PreservePaths []string

	// TemplateSource, when non-empty, marks this reset as template-provenanced:
	// the caller (which reads the VM's registry entry) sets it whenever that
	// entry's TemplateSource provenance field is non-empty. Reset never
	// inspects the string itself — only its emptiness — because the actual
	// clone source is cfg.BaseName, which task 1's create-from-template path
	// already records as the template's own Lima instance name
	// (vm.TemplateInstanceName). Setting this field makes Reset build the
	// internal CreateOptions{TemplateSource: cfg.BaseName} that routes
	// prepareBaseAndClone into the same skip-base branch a template create
	// takes, instead of treating cfg.BaseName as a base image to build/
	// converge.
	TemplateSource string

	// RestoreFrom, when non-empty, names a staging directory left behind by a
	// reset that failed after deleting the guest. The reset then skips the
	// stage-out and the delete — they already happened — and rebuilds the VM,
	// restoring that directory's archives in the usual order. The instance must
	// not exist: this finishes a reset, it never overwrites a live VM. The other
	// preserve options are ignored, since the directory's own manifest says what
	// was staged.
	RestoreFrom string

	// Profile is the connection profile the VM lives on, recorded in the reset
	// manifest so a resume finds it without --profile (see
	// ResetManifest.ProfileID). The zero value records nothing.
	Profile ProfileRef

	// OnCloned is called once the replacement VM exists, with the RebuildID to
	// stamp into its in-flight provenance marker ("" when nothing was staged).
	// The provider wires it; see MarkRebuildCloned for what it is for. Like
	// CreateOptions.OnCloned it is a callback because this package does not
	// import internal/provider.
	OnCloned func(ctx context.Context, rebuildID string) error
}

// ProfileRef identifies a connection profile without importing
// internal/profiles, which knows nothing about resets.
type ProfileRef struct {
	ID   string
	Name string
}

// Any reports whether the options ask for anything at all to survive the
// rebuild — the gate on starting the source VM and creating a staging
// directory. TemplateSource selects a clone source; it does not preserve data.
func (o ResetOptions) Any() bool {
	return o.PreserveAgents || o.PreserveProject || o.PreserveHome || len(o.PreservePaths) > 0
}

// Reset recreates a managed VM from a (possibly edited) config, optionally
// preserving some or all of the guest's own state across the destroy/recreate by
// staging it on the host and restoring it in the right order relative to the
// finalize playbook.
//
// Ordering is load-bearing, and it is StagePreserve/RestoreBeforeFinalize/
// RestoreAfterFinalize that own it (see preserve.go): anything the playbook
// should get the last word over — agent state, a whole home — goes back
// BEFORE finalize, and anything it must not touch — the project tree, the user's
// hand-picked checkouts — goes back AFTER, with the finalize pass omitting
// project_clone_url (CloneURL cleared) so the project role's clone step does not
// clobber a restored checkout.
//
// Once the VM has been deleted, no later error removes the staging dir — the
// error is wrapped with its path so the user can recover their data manually. A
// failure BEFORE that point drops the staged copy, because the original is
// still sitting in the untouched guest; StageGuard owns that whole rule (see
// staging.go), and both this reset and the Proxmox provider's share it.
func (p *Provisioner) Reset(ctx context.Context, cfg vm.CreateConfig, opts ResetOptions, out io.Writer) error {
	// stage is only created once staging actually runs; a nil guard means there
	// is nothing on the host to preserve or clean up, and every method on it is
	// nil-safe for exactly that case.
	var stage *StageGuard
	var home string
	var plan PreservePlan

	cloneOpts := CreateOptions{OnSourceRevision: opts.OnSourceRevision}
	if opts.TemplateSource != "" {
		cloneOpts.TemplateSource = cfg.BaseName
	}

	if opts.RestoreFrom != "" {
		// Resuming a reset that failed after the guest was deleted: steps 1 and 2
		// already happened, in a previous run. The archives are the only copy of
		// the guest's data, which is why ResumeStage hands back a guard that keeps
		// them on every failure.
		//
		// Only a definite "no such instance" lets the rebuild proceed. A lookup
		// that failed for any other reason (a dropped connection to a remote host)
		// proves nothing, and the clone-failure cleanup below assumes the name was
		// free — it would otherwise remove an instance this resume never created.
		exists, err := p.Lima.Exists(cfg.Name)
		if err != nil {
			return fmt.Errorf("check whether %q exists before restoring into it: %w", cfg.Name, err)
		}
		if exists {
			return fmt.Errorf("cannot restore into %q: an instance with that name already exists; delete it first (this restores into a freshly built VM, it never overwrites a live one)", cfg.Name)
		}
		if stage, plan, err = ResumeReset(opts.RestoreFrom, cfg.Name, out); err != nil {
			return err
		}
	} else {
		// 0. Make sure the clone source is usable BEFORE anything is staged or
		// deleted. Building or replacing the base is the slow step and the one that
		// depends on the network; running it after the delete meant a failed
		// download left no VM and, for a stale base, no base either.
		step(out, "Checking the base image before touching %q…", cfg.Name)
		if err := p.prepareSource(ctx, cfg, cloneOpts, out, newPhaseTimer(out)); err != nil {
			return fmt.Errorf("prepare the base image (%q was not touched): %w", cfg.Name, err)
		}

		// 1. Stage out the selected state while the source VM is still alive. WHAT
		// is staged, and in what order it comes back, is StagePreserve's and the two
		// Restore* helpers' — shared with the Proxmox provider's reset so the two
		// backends cannot drift on the ordering rules.
		if opts.Any() {
			// Ensure the source VM is running so tar can read from it.
			if status, _ := p.Lima.Status(cfg.Name); status != "Running" {
				step(out, "Starting %q to stage its data…", cfg.Name)
				if err := p.Lima.StartStreaming(ctx, cfg.Name, out); err != nil {
					return fmt.Errorf("start %q for staging: %w", cfg.Name, err)
				}
			}
			var err error
			if home, err = guestHome(ctx, p.Lima, cfg.Name, cfg.User); err != nil {
				return fmt.Errorf("resolve home for %q: %w", cfg.Name, err)
			}
			if stage, err = NewStageGuard(); err != nil {
				return err
			}
			if plan, err = StagePreserve(ctx, p.Lima, cfg.Name, home, cfg.User, cfg.CloneURL, opts, stage, out); err != nil {
				return stage.Fail(err)
			}
			// Recorded while the guest is still intact, so a failure that strands
			// the archives can be resumed with `sandbar reset --from-backup`.
			if err := stage.WriteManifest(NewResetManifest(cfg, plan, opts)); err != nil {
				return stage.Fail(err)
			}
		}

		// 2. Delete the existing VM. From here on the staged archives are the only
		// copy of what was in the guest, so every later failure keeps them — flipped
		// BEFORE the call, since a delete that reports an error may still have taken
		// the instance with it.
		//
		// An instance that is already gone is not a failure: it is what a rerun of
		// a reset that failed after this point finds (the half-built replacement is
		// cleaned up below when its clone or first boot fails), and it is how the
		// Proxmox reset has always treated a missing VM. Only a definite "no such
		// instance" skips the delete; a lookup error still reaches it, so a
		// transport failure surfaces from the delete as before.
		stage.DestroyingGuest()
		if exists, err := p.Lima.Exists(cfg.Name); err == nil && !exists {
			step(out, "%q no longer exists; building it fresh.", cfg.Name)
		} else if err := p.Lima.Delete(cfg.Name, true); err != nil {
			return stage.Fail(fmt.Errorf("delete %q: %w", cfg.Name, err))
		}
	}

	// 3. Recreate sized from the base image — or, when this VM's provenance is a
	// golden template, from that template instance instead (see
	// ResetOptions.TemplateSource). A plain reset never asks for a base rebuild
	// (CreateOptions zero value), it just takes the base as the base lock finds
	// it. Reset does not surface a per-phase timing summary (only "sandbar create"
	// does; see phaseTimer's doc comment) — prepareBaseAndClone still needs a
	// timer to share its signature with createVM, so give it one whose readings
	// are simply discarded here.
	//
	// Until the clone has booted it holds nothing of the user's — the archives
	// have not gone back yet — so a failure up to that point removes it, exactly
	// as createVM does: a half-written instance directory makes every later
	// `limactl list` fail, and a leftover replacement is one more thing a resume
	// would have to get past. The name is known to be free here (deleted above,
	// or proved absent by a resume), so anything under it is this run's.
	if err := p.prepareBaseAndClone(ctx, cfg, cloneOpts, out, newPhaseTimer(out)); err != nil {
		// A failure before the clone leaves nothing of this run's under the name;
		// anything there was made by someone else after the delete above.
		if clonedTarget(err) {
			p.cleanupInstance(cfg.Name, out)
		}
		return stage.Fail(err)
	}
	MarkRebuildCloned(ctx, stage, opts, cfg.Name, out)
	pbDir, err := p.stagedPlaybookDir(ctx)
	if err != nil {
		p.cleanupInstance(cfg.Name, out)
		return stage.Fail(err)
	}
	if err := p.Lima.Configure(cfg.Name, cfg.CPUs, cfg.Memory, cfg.Disk, pbDir); err != nil {
		p.cleanupInstance(cfg.Name, out)
		return stage.Fail(fmt.Errorf("configure clone %q: %w", cfg.Name, err))
	}
	step(out, "Starting %q…", cfg.Name)
	if err := p.Lima.StartStreaming(ctx, cfg.Name, out); err != nil {
		p.cleanupInstance(cfg.Name, out)
		return stage.Fail(fmt.Errorf("start %q: %w", cfg.Name, err))
	}

	if opts.RestoreFrom != "" {
		// A resume never saw the old guest, so the home is read from the rebuilt one.
		var err error
		if home, err = guestHome(ctx, p.Lima, cfg.Name, cfg.User); err != nil {
			return stage.Fail(fmt.Errorf("resolve home for %q: %w", cfg.Name, err))
		}
	}

	// 4. Restore what the playbook must land on top of, BEFORE finalize.
	if err := RestoreBeforeFinalize(ctx, p.Lima, cfg.Name, home, cfg.User, plan, stage, out); err != nil {
		return stage.Fail(err)
	}

	// 5. Finalize, skipping the project clone only when the restore in step 6 will
	// put the checkout back. Anything else — no org component in the URL, no
	// directory to stage, or an org directory that no longer holds the checkout —
	// falls back to the role's normal clone, because a reset that neither restores
	// a project nor clones one leaves the user with neither.
	finCfg := cfg
	if plan.Project.RestoresCheckout {
		finCfg.CloneURL = "" // omit project_clone_url so the role skips its clone
	}
	// What was restored, not only what was asked for, tells finalize a home or
	// agent state came back: a resume (RestoreFrom) carries no preserve options —
	// the backup's plan says what is in it — and without the plan here its
	// finalize treated a restored home as a fresh one.
	if err := p.runProvision(ctx, cfg.Name, "finalize", cfg.EffectiveHostname(), finCfg, false, out, PreservationVars{FreshClone: opts.TemplateSource == "", Home: opts.PreserveHome || plan.WholeHome, Agents: opts.PreserveAgents || plan.Agents, OnSetupRevision: opts.OnSetupRevision}); err != nil {
		return stage.Fail(err)
	}

	// 6. Restore the working trees the playbook must not clobber, AFTER finalize,
	// then re-approve the restored .env.
	if err := RestoreAfterFinalize(ctx, p.Lima, cfg.Name, home, cfg.User, plan, stage, out); err != nil {
		return stage.Fail(err)
	}

	// 7. Bounce only when the guest actually asked for one (mirror createVM's
	// conditional bounce; see its comment for why the old unconditional reasons
	// are gone).
	//
	// Unlike createVM's clone, this VM is the one this VERY call just finalized —
	// nothing has had a chance to attach to it yet, so hasLiveTmux should read
	// false in the overwhelmingly common case. It is checked anyway, on
	// principle: `sandbar reset` also runs against a VM whose name/identity a
	// caller could reuse for an already-attached session in edge cases we do not
	// fully control from here (e.g. a script driving Reset directly rather than
	// through the CLI/TUI paths that always operate on a freshly (re)created
	// name). A stop+start of a RUNNING VM destroys the guest's persistent `main`
	// tmux session and everything running in it — the precise disaster
	// internal/guestsh's lingering session exists to prevent — so a live
	// session is never bounced through silently.
	//
	// We warn and proceed rather than refuse: refusing would leave Reset's own
	// preceding work (delete + reclone + restore + finalize, all already
	// committed) in a state the caller cannot easily walk back from, for the
	// sake of a bounce that is itself already a rare case (reboot-required is
	// the exception, not the rule). Silence was the actual defect; a loud
	// warning that still finishes the reset is the least surprising fix.
	//
	// Counter-consideration: "never bounce" is not automatically safe either. A
	// long-lived tmux server freezes its supplementary groups and environment
	// at the moment each pane is forked. If a future re-apply against a
	// RUNNING VM ever changed group membership (finalize only does so on a
	// fresh clone, before any tmux server exists — see createVM's comment,
	// and renewGuestLogin for the ssh side), existing panes would not observe that change
	// without a restart. That is a real cost of skipping the bounce, not a
	// reason to make it unconditional again; it means any code that starts
	// changing groups on a live VM must reckon with tmux explicitly, the same
	// way this one does.
	if p.needsReboot(ctx, cfg.Name) {
		if p.hasLiveTmux(ctx, cfg.Name) {
			step(out, "WARNING: %q has a live tmux session; restarting it now to apply a pending reboot will destroy that session and everything running in it.", cfg.Name)
		}
		step(out, "Restarting %q to apply a pending reboot…", cfg.Name)
		if err := p.Lima.StopStreaming(ctx, cfg.Name, out); err != nil {
			return stage.Fail(fmt.Errorf("stop %q: %w", cfg.Name, err))
		}
		if err := p.Lima.StartStreaming(ctx, cfg.Name, out); err != nil {
			return stage.Fail(fmt.Errorf("restart %q: %w", cfg.Name, err))
		}
	}

	// 8. Full success: drop the host staging dir.
	stage.Done()
	return nil
}

// Recreate deletes the named instance (force) and re-clones it from the base
// image — a fast way to reset one VM. Mirrors the original bash provisioner's
// --recreate path.
func (p *Provisioner) Recreate(ctx context.Context, cfg vm.CreateConfig, out io.Writer) error {
	return p.RecreateWithOptions(ctx, cfg, CreateOptions{}, out)
}

// RecreateWithOptions is Recreate with the per-run intent (CreateOptions). The
// two flags are independent — --recreate targets the CLONE, --rebuild the BASE —
// and `sandbar create --recreate --rebuild` asks for both, so the recreate path has
// to carry the base intent down as well.
//
// The delete here is of the TARGET VM, not the base image, so it needs no base
// lock: nothing clones from a target.
func (p *Provisioner) RecreateWithOptions(ctx context.Context, cfg vm.CreateConfig, opts CreateOptions, out io.Writer) error {
	if err := p.Lima.Delete(cfg.Name, true); err != nil {
		return fmt.Errorf("delete %q: %w", cfg.Name, err)
	}
	// Skip CreateVM's exists-guard: we just deleted the target, and re-querying it
	// could spuriously refuse the recreate if the delete hasn't fully settled.
	return p.createVM(ctx, cfg, opts, out)
}
