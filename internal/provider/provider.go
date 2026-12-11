// Package provider is sand's backend-agnostic seam: a single Provider interface
// that owns the whole VM lifecycle (discovery, power, provisioning), the guest
// transport (exec and copy), and the interactive attach argv, so every consumer
// depends on one thing that can be satisfied by more than one backend.
//
// The default implementation is the local Lima provider (NewLocalLima), which
// composes the seam-backed lima core and the existing provision.Provisioner —
// its behaviour is identical to sand's earlier direct use of *lima.Client. The
// remote-Lima-over-SSH provider (remote.go) satisfies the SAME interface by
// running limactl on another host; the future proxmox / DigitalOcean / Linode
// backends plug in the same way. The interface is a faithful ENVELOPE of what
// sand already does — every method maps to a current *lima.Client method, a
// free provision function, or a lima helper, and nothing speculative is added.
//
// Deliberately NOT on this interface: the base-image machinery internals
// (limactl clone / edit / the streaming create-and-clone) that only the
// provisioner drives. Those stay behind the Lima core and are reached by the
// local provider's provisioner field, never by a consumer, so the interface
// does not leak base-build concerns that a non-Lima backend would not share.
package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/sshx"
	"github.com/lullabot/sandbar/internal/vm"
)

// Provider is the whole backend seam a consumer depends on. Method groups:
// discovery, power, provisioning lifecycle, guest transport, interactive attach
// + guest paths, and preflight. No method exposes a Lima-only type — the surface
// is expressed in vm.VM, provision intent structs, strings, and io types — so a
// non-Lima backend can implement it without inheriting Lima's vocabulary. The
// one carried-over Lima detail is vm.VM.Dir, which is treated as a provider-
// OPAQUE instance-directory handle: a consumer passes the vm.VM it is acting on
// and the provider reaches into Dir itself (for local Lima it is a ~/.lima path;
// for remote Lima a path on the remote host), so no consumer ever builds a
// Lima-shaped path or command by hand.
type Provider interface {
	// --- Discovery ---

	// List returns every instance the backend knows about. A listing that failed
	// only because another instance was mid-clone/-delete comes back as
	// lima.ErrListRacedInstanceDir (see that error) — callers keep the fleet they
	// already have rather than treating a routine clone as a failure.
	List() ([]vm.VM, error)
	// Get looks up ONE instance by name, returning vm.ErrNotFound when the
	// backend knows no such instance. It is not a convenience over List: scanning a
	// full listing to find one VM is broken for the 40-60s any OTHER instance is
	// mid-clone (lima#5236), so a single-VM lookup must ask about that VM alone.
	Get(name string) (vm.VM, error)
	// Status reports a single instance's status (e.g. "Running", "Stopped").
	Status(name string) (string, error)

	// --- Power ---

	// Start boots a stopped instance (buffered; for fire-and-forget actions).
	Start(name string) error
	// Stop shuts down a running instance (buffered).
	Stop(name string) error
	// Delete removes an instance; force skips limactl's prompts.
	Delete(name string, force bool) error
	// StartStreaming boots a stopped instance, streaming its boot output to out and
	// honouring ctx (a cancelled ctx kills the running command).
	StartStreaming(ctx context.Context, name string, out io.Writer) error
	// StopStreaming shuts a running instance down, streaming progress to out.
	StopStreaming(ctx context.Context, name string, out io.Writer) error

	// --- Provisioning lifecycle ---

	// Create ensures a base image exists, clones it into cfg.Name, sizes and boots
	// it, and runs the finalize pass — the full create. It refuses an existing
	// target. opts carries per-run intent (e.g. Rebuild the base). Streams progress
	// to out and honours ctx.
	Create(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error
	// Recreate force-deletes cfg.Name and re-clones it from the base — a fast reset
	// of one VM that skips Create's exists-guard. opts carries the base intent so
	// create --recreate --rebuild can ask for both.
	Recreate(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error
	// Reset recreates a managed VM from a (possibly edited) config, optionally
	// preserving the Claude login and/or the per-org project tree across the
	// destroy/recreate (opts). Streams progress to out.
	Reset(ctx context.Context, cfg vm.CreateConfig, opts provision.ResetOptions, out io.Writer) error

	// --- Golden VM templates ---

	// SnapshotTemplate captures source (a managed VM) into templateInstance (the
	// reserved Lima instance name a golden template is stored under — see
	// vm.TemplateInstanceName), preserving source's power state exactly (a
	// running source ends running, an already-stopped source stays stopped,
	// even if the clone itself fails). Streams progress to out and honours ctx.
	// The returned SnapshotResult carries what the caller needs to build the
	// registry.Template record.
	SnapshotTemplate(ctx context.Context, source, templateInstance string, out io.Writer) (provision.SnapshotResult, error)
	// DeleteTemplate removes a template's Lima instance (force). Streams
	// progress to out and honours ctx.
	DeleteTemplate(ctx context.Context, templateInstance string, out io.Writer) error
	// TemplateDiskBytes returns the allocated on-disk size of a template's qcow2
	// image, or -1 when it cannot be measured.
	TemplateDiskBytes(templateInstance string) int64

	// --- Guest transport ---

	// Shell runs argv (or an interactive shell when argv is empty) inside an
	// instance, streaming stdin in and stdout+stderr MERGED to out for live display.
	Shell(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error
	// ShellStreamOut runs argv inside an instance, streaming its stdout ONLY to out
	// and keeping stderr separate (folded into the error). The right call when out
	// receives a binary/parseable payload (e.g. a `tar -czf -` stream) that a merged
	// stderr warning would corrupt.
	ShellStreamOut(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error
	// ShellOut runs argv inside an instance and returns its stdout ONLY, with stderr
	// kept separate (folded into the error). The right call whenever the caller
	// PARSES the output (limactl injects a `cd <host-cwd>` warning on stderr that
	// would otherwise corrupt a parse).
	ShellOut(ctx context.Context, name string, argv ...string) ([]byte, error)
	// Copy transfers src to dst (one of which is a guest endpoint from GuestPath),
	// streaming progress to out; recursive is set for directory sources. The
	// caller's contract is that dst is a DIRECTORY and src is placed inside it. A
	// cancelled ctx kills the transfer.
	Copy(ctx context.Context, out io.Writer, recursive bool, src, dst string) error

	// --- Interactive attach & guest paths ---

	// AttachArgv returns the full argv that attaches a caller to v's persistent
	// guest shell session, resolving the guest home from v itself so the caller
	// never hand-builds it. The caller execs it against a real TTY. For local Lima
	// this is a `limactl shell …` form; a remote provider returns an `ssh -t …`
	// wrapper of the same guest expression.
	AttachArgv(v vm.VM) []string
	// AttachArgvControl is AttachArgv's control-mode twin: the same guest tmux
	// session, joined by a `tmux -CC` client so a terminal that speaks the
	// protocol (iTerm2 is the reference implementation; see guestsh.AttachControl)
	// renders each guest window as a native tab. It backs `sandbar shell --cc`
	// and nothing else.
	//
	// It is deliberately NOT reachable from the TUI. The board owns its
	// terminal, so a control-mode attach it launched would either suspend the
	// board (defeating the point) or run inside a host tmux pane, which strips
	// the handshake outright — see guestsh.AttachControl for the measurement.
	// The board instead points the user at this flag; see internal/ui's
	// controlModeHint.
	AttachArgvControl(v vm.VM) []string
	// RunArgv returns the full argv that runs ONE interactive guest command in
	// workdir with the caller's real TTY attached — the Landing pane's
	// commit-and-push action, where `git commit` must be able to open the
	// user's editor. expr MUST be a fixed, literal command: workdir travels as
	// its own argv element precisely so a sweep-discovered checkout path never
	// reaches the guest shell as text. See lima.RunArgv.
	RunArgv(v vm.VM, workdir, expr string) []string
	// ForwardArgv returns the argv of a long-running process that makes the
	// guest's 127.0.0.1:guestPort reachable at 127.0.0.1:hostPort on the
	// WORKSTATION, or nil when the backend already does so on its own — the
	// nil-means-already-reachable contract. The caller execs a non-nil argv as
	// a child and kills it when the forward is no longer needed; a nil argv
	// means there is nothing to start.
	//
	// Local Lima returns nil: Lima auto-forwards a guest loopback port to the
	// SAME port on ITS OWN host's loopback, and for local Lima that host IS the
	// workstation, so the port is already there. Remote Lima and Proxmox both
	// return an `ssh -N -L hostPort:127.0.0.1:guestPort …` argv — remote Lima
	// against the configured SSHHost (bridging the workstation to the REMOTE
	// host's loopback, where Lima's own auto-forward already landed the guest
	// port), Proxmox straight to the guest address (there is no Lima involved
	// at all). Follows the AttachArgv/RunArgv idiom: pure, no I/O, so each
	// backend's behavior is asserted as an exact argv with no real ssh, network
	// or VM.
	ForwardArgv(v vm.VM, hostPort, guestPort int) []string
	// GuestHome returns v's guest login-user home directory, read from the backend's
	// instance files (for local Lima, Lima's generated cloud-config.yaml). Returns
	// "" when it cannot be determined so the caller can fall back.
	GuestHome(v vm.VM) string
	// GuestUser returns v's guest login user, read from the backend's instance files
	// (for local Lima, Lima's generated ssh.config). Returns "" when it cannot be
	// determined.
	GuestUser(v vm.VM) string
	// GuestPath forms a guest transport endpoint for Copy/Shell against the named
	// instance ("<instance>:<path>" for Lima). Host endpoints are plain paths passed
	// through unchanged.
	GuestPath(name, path string) string

	// --- Host identity & capacity ---

	// HostUser is the login user of the host limactl runs on — the user Lima
	// creates a matching guest account for, and therefore the account `limactl
	// shell` logs into. A new VM's user must DEFAULT to this so the playbook
	// provisions (git identity, home defaults, secrets) the same user the shell
	// lands in. For local Lima it is this machine's user; a remote provider
	// returns the REMOTE host's user — NOT the laptop's, which would leave the
	// guest login user unprovisioned (no git identity or secrets, and none of the
	// home defaults). "" when it cannot be determined, so the caller falls
	// back to the local default.
	HostUser() string

	// HostResources reports the limactl HOST's own capacity — CPU count, total
	// memory, and free disk on the Lima store — for the board header's "how much of
	// my machine are the sandboxes eating" denominators. For local Lima that host is
	// this machine, and the provider returns the ZERO value so the UI keeps sampling
	// it directly (the platform probes live in the ui package); a remote provider
	// samples the REMOTE host over ssh, since that is where the VMs actually run.
	// Any field the backend cannot determine is left 0 ("unknown") and the header
	// drops that clause.
	HostResources() HostResources

	// --- Preflight ---

	// Preflight verifies the backend is usable before any lifecycle op (for Lima:
	// limactl is installed and new enough to support `limactl clone`).
	Preflight() error

	// ValidateName reports whether this backend will accept name for a new VM,
	// without contacting it. Lima and Proxmox disagree about this in both
	// directions — Lima takes `a_b` and refuses `a--b`, Proxmox the reverse — so
	// there is no single rule sand could apply on their behalf, and guessing one
	// would either admit a name the backend rejects (the failure this exists to
	// prevent) or refuse a name it would have taken, which for Lima would mean
	// VMs that already exist could no longer be reset or recreated.
	//
	// It is called at the point a name is TYPED — the create form, `sandbar create`
	// — so the answer arrives while the user can still edit it. A name that gets
	// past the backend's own check is out of scope here; this is the cheap gate,
	// not a second implementation of the backend's parser.
	ValidateName(name string) error

	// --- Host access ---

	// HostFiles returns the host-access handle this provider's base-image
	// operations (overlay read, version stamp, base lock, partial-instance
	// cleanup — see internal/provision) read and write through: the local
	// filesystem for local Lima, or a remote provider's SSHHost, pointing every
	// one of those touches at the host where limactl actually runs. Callers that
	// need to sample the SAME host outside the provisioner (e.g. the TUI's
	// per-VM disk-usage tile sampling) pass this along explicitly rather than
	// reaching for a process-global.
	HostFiles() lima.HostFiles
}

// MemoryReclaimer is the optional capability for a backend whose guest cache
// drop is known to release memory from the host or hypervisor. Consumers detect
// support with a type assertion; guest shell access alone is not sufficient.
// In particular, Lima guests can drop Linux caches without reducing the VM's
// macOS-side footprint, so the Lima providers deliberately do not implement it.
type MemoryReclaimer interface {
	ReclaimMemory(ctx context.Context, name string) error
}

// VMHostMemoryProvider is the optional source of one VM's host or hypervisor
// resident-memory reading. Proxmox reports its VM status metric; Lima samples
// the host process backing a VM (an RSS approximation). It is deliberately
// separate from guest utilization:
// a guest's MemAvailable arithmetic does not say how much physical host memory
// its VM currently occupies. A zero reading means unknown.
type VMHostMemoryProvider interface {
	VMHostMemory(ctx context.Context, name string) (int64, error)
}

// SSHEndpointer is the optional capability for a backend that can say how an
// ssh run on the workstation reaches one VM, for sandbar's managed ssh config
// file. Callers detect support with a type assertion, like
// VMHostMemoryProvider, or through SSHEndpointOf. ok=false means "no entry
// for this VM right now" (stopped, not yet reachable, or a backend whose
// guest the workstation cannot reach directly) and is not an error. The
// returned Endpoint leaves ProfileID and ProfileName blank: the provider does
// not know which connection profile it is bound to, so the caller fills them
// in.
type SSHEndpointer interface {
	SSHEndpoint(ctx context.Context, v vm.VM) (sshconfig.Endpoint, bool, error)
}

// SSHEndpointOf asks p for v's workstation ssh endpoint, reporting ok=false
// for a provider without the SSHEndpointer capability.
func SSHEndpointOf(ctx context.Context, p Provider, v vm.VM) (sshconfig.Endpoint, bool, error) {
	e, ok := p.(SSHEndpointer)
	if !ok {
		return sshconfig.Endpoint{}, false, nil
	}
	return e.SSHEndpoint(ctx, v)
}

// Advisor is the optional capability for a backend that can warn about itself
// without failing: a known-affected Lima release, for instance (see
// lima.Client.Advisories). Advisories reports what the last successful Preflight
// observed and performs NO I/O, so the TUI and the CLI can ask after Preflight
// without another round trip to a remote host. Nil means nothing to report.
type Advisor interface {
	Advisories() []string
}

// Advisories returns p's advisories, or nil when p does not implement Advisor.
func Advisories(p Provider) []string {
	if a, ok := p.(Advisor); ok {
		return a.Advisories()
	}
	return nil
}

// Noticer is the optional capability for a backend with one-time events to
// tell the user about that are neither errors nor advisories: the Proxmox
// backend recording a VM's SSH host key on its first connection, for one.
// They happen inside guest connections, which have no output of their own to
// report through, so the backend holds them until asked (the TUI collects them
// on each refresh) or, once given a writer, prints each as it happens (the
// CLI's stderr).
type Noticer interface {
	Notices() []string
	SetNoticeWriter(w io.Writer)
}

// Notices returns and clears p's pending notices, or nil when p does not
// implement Noticer.
func Notices(p Provider) []string {
	if n, ok := p.(Noticer); ok {
		return n.Notices()
	}
	return nil
}

// SetNoticeWriter makes p print its notices to w as they happen, when p
// implements Noticer.
func SetNoticeWriter(p Provider, w io.Writer) {
	if n, ok := p.(Noticer); ok {
		n.SetNoticeWriter(w)
	}
}

// HostResources is the limactl host's own capacity, used for the board
// header's denominators AND (DiskTotalBytes) the low-capacity warning feature's
// free% arithmetic (see Provider.HostResources). A zero field means "unknown"
// — the header drops the corresponding clause, and a warning check that needs
// it refuses to compute a percentage rather than guessing one.
type HostResources struct {
	CPUs          int
	MemBytes      int64
	DiskFreeBytes int64
	// DiskTotalBytes is the total size (not free) of the volume backing
	// DiskFreeBytes — the denominator a "less than 5% disk free" warning needs
	// alongside the free reading that already existed for the header.
	DiskTotalBytes int64
}

// RunCaptured runs one read-only guest command through p.RunArgv and returns
// its stdout, folding any stderr into the error. It exists because the two
// host-side surfaces that read a guest non-interactively — `sandbar publish` and
// the Landing pane's drupal.org publish flow — each grew their own identical
// copy of this, and the pair had already drifted apart before either shipped.
//
// It is deliberately NOT ShellOut and NOT tea.ExecProcess. ShellOut's
// signature carries no working directory (it is ShellOut(ctx, name, argv...)),
// which a per-checkout read needs; tea.ExecProcess hands the command the
// caller's real TTY, which is right for a `git commit` that opens an editor
// and wrong here, where the whole point is to capture stdout and parse it.
//
// It lives here rather than beside the scripts it runs because
// internal/drupalorg is deliberately exec-free: that package builds command
// strings and parses their output, and never executes anything. Keeping the
// process plumbing on this side of the seam is what lets the security-relevant
// package stay pure stdlib and testable with no VM.
func RunCaptured(ctx context.Context, p Provider, v vm.VM, workdir, expr string) ([]byte, error) {
	if p == nil {
		return nil, errors.New("no provider for this VM")
	}
	argv := p.RunArgv(v, workdir, expr)
	if len(argv) == 0 {
		return nil, errors.New("no guest command available for this provider")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// The argv is limactl or ssh, and both can leave a descendant holding our
	// pipes: an ssh orphaned by a cancel, or the ControlPersist master the first
	// mux connection forks. WaitDelay bounds the wait on it, and a held pipe
	// after a clean exit is still a success. See sshx.SuccessDespiteHeldPipes.
	cmd.WaitDelay = sshx.WaitDelay
	if err := sshx.SuccessDespiteHeldPipes(cmd.Run()); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}
