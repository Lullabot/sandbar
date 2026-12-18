// Package providerfake is a backend-agnostic test double for provider.Provider:
// one struct with a function field per interface method, so a consumer test
// (internal/ui, internal/browse, cmd/sandbar — anything that depends on
// provider.Provider rather than a concrete backend) drives exactly the
// behaviour it cares about without composing a real lima.Client over a fake
// lima.Runner (the heavier route internal/ui's testProvider/newTestModelWithCli
// still take when a test genuinely needs limactl-shaped plumbing underneath)
// and without embedding a nil Provider and overriding one method — a pattern
// that compiles but panics with a nil-pointer dereference the moment a test
// forgets to override a method it ends up calling.
//
// Every field defaults to nil. An unset field returns the same "nothing here"
// zero value a real backend would report for an empty/absent result (a nil
// slice, an empty string, a nil error) rather than panicking, so a test that
// only cares about one method can construct a bare &Fake{SomeFunc: ...} and
// trust every other call to be an inert no-op instead of a crash.
package providerfake

import (
	"context"
	"io"

	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

// Provider is the function-field double. See the package doc for the defaulting
// contract.
type Provider struct {
	ListFunc   func() ([]vm.VM, error)
	GetFunc    func(name string) (vm.VM, error)
	StatusFunc func(name string) (string, error)

	StartFunc          func(name string) error
	StopFunc           func(name string) error
	DeleteFunc         func(name string, force bool) error
	StartStreamingFunc func(ctx context.Context, name string, out io.Writer) error
	StopStreamingFunc  func(ctx context.Context, name string, out io.Writer) error

	CreateFunc   func(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error
	RecreateFunc func(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error
	ResetFunc    func(ctx context.Context, cfg vm.CreateConfig, opts provision.ResetOptions, out io.Writer) error

	SnapshotTemplateFunc  func(ctx context.Context, source, templateInstance string, out io.Writer) (provision.SnapshotResult, error)
	DeleteTemplateFunc    func(ctx context.Context, templateInstance string, out io.Writer) error
	TemplateDiskBytesFunc func(templateInstance string) int64

	ShellFunc          func(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error
	ShellStreamOutFunc func(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error
	ShellOutFunc       func(ctx context.Context, name string, argv ...string) ([]byte, error)
	CopyFunc           func(ctx context.Context, out io.Writer, recursive bool, src, dst string) error

	AttachArgvFunc        func(v vm.VM) []string
	AttachArgvControlFunc func(v vm.VM) []string
	RunArgvFunc           func(v vm.VM, workdir, expr string) []string
	ForwardArgvFunc       func(v vm.VM, hostPort, guestPort int) []string
	GuestHomeFunc         func(v vm.VM) string
	GuestUserFunc         func(v vm.VM) string
	GuestPathFunc         func(name, path string) string

	PreflightFunc     func() error
	AdvisoriesFunc    func() []string
	NoticesFunc       func() []string
	ValidateNameFunc  func(name string) error
	HostResourcesFunc func() provider.HostResources
	HostUserFunc      func() string
	HostFilesFunc     func() lima.HostFiles
}

// Compile-time proof the fake satisfies the whole seam.
var _ provider.Provider = (*Provider)(nil)

// --- Discovery ---

func (f *Provider) List() ([]vm.VM, error) {
	if f.ListFunc != nil {
		return f.ListFunc()
	}
	return nil, nil
}

func (f *Provider) Get(name string) (vm.VM, error) {
	if f.GetFunc != nil {
		return f.GetFunc(name)
	}
	return vm.VM{}, nil
}

func (f *Provider) Status(name string) (string, error) {
	if f.StatusFunc != nil {
		return f.StatusFunc(name)
	}
	return "", nil
}

// --- Power ---

func (f *Provider) Start(name string) error {
	if f.StartFunc != nil {
		return f.StartFunc(name)
	}
	return nil
}

func (f *Provider) Stop(name string) error {
	if f.StopFunc != nil {
		return f.StopFunc(name)
	}
	return nil
}

func (f *Provider) Delete(name string, force bool) error {
	if f.DeleteFunc != nil {
		return f.DeleteFunc(name, force)
	}
	return nil
}

func (f *Provider) StartStreaming(ctx context.Context, name string, out io.Writer) error {
	if f.StartStreamingFunc != nil {
		return f.StartStreamingFunc(ctx, name, out)
	}
	return nil
}

func (f *Provider) StopStreaming(ctx context.Context, name string, out io.Writer) error {
	if f.StopStreamingFunc != nil {
		return f.StopStreamingFunc(ctx, name, out)
	}
	return nil
}

// --- Provisioning lifecycle ---

func (f *Provider) Create(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	if f.CreateFunc != nil {
		return f.CreateFunc(ctx, cfg, opts, out)
	}
	return nil
}

func (f *Provider) Recreate(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	if f.RecreateFunc != nil {
		return f.RecreateFunc(ctx, cfg, opts, out)
	}
	return nil
}

func (f *Provider) Reset(ctx context.Context, cfg vm.CreateConfig, opts provision.ResetOptions, out io.Writer) error {
	if f.ResetFunc != nil {
		return f.ResetFunc(ctx, cfg, opts, out)
	}
	return nil
}

// --- Golden VM templates ---

func (f *Provider) SnapshotTemplate(ctx context.Context, source, templateInstance string, out io.Writer) (provision.SnapshotResult, error) {
	if f.SnapshotTemplateFunc != nil {
		return f.SnapshotTemplateFunc(ctx, source, templateInstance, out)
	}
	return provision.SnapshotResult{}, nil
}

func (f *Provider) DeleteTemplate(ctx context.Context, templateInstance string, out io.Writer) error {
	if f.DeleteTemplateFunc != nil {
		return f.DeleteTemplateFunc(ctx, templateInstance, out)
	}
	return nil
}

func (f *Provider) TemplateDiskBytes(templateInstance string) int64 {
	if f.TemplateDiskBytesFunc != nil {
		return f.TemplateDiskBytesFunc(templateInstance)
	}
	return 0
}

// --- Guest transport ---

func (f *Provider) Shell(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error {
	if f.ShellFunc != nil {
		return f.ShellFunc(ctx, name, stdin, out, argv...)
	}
	return nil
}

func (f *Provider) ShellStreamOut(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error {
	if f.ShellStreamOutFunc != nil {
		return f.ShellStreamOutFunc(ctx, name, stdin, out, argv...)
	}
	return nil
}

func (f *Provider) ShellOut(ctx context.Context, name string, argv ...string) ([]byte, error) {
	if f.ShellOutFunc != nil {
		return f.ShellOutFunc(ctx, name, argv...)
	}
	return nil, nil
}

func (f *Provider) Copy(ctx context.Context, out io.Writer, recursive bool, src, dst string) error {
	if f.CopyFunc != nil {
		return f.CopyFunc(ctx, out, recursive, src, dst)
	}
	return nil
}

// --- Interactive attach & guest paths ---

func (f *Provider) RunArgv(v vm.VM, workdir, expr string) []string {
	if f.RunArgvFunc != nil {
		return f.RunArgvFunc(v, workdir, expr)
	}
	return []string{"true"}
}

func (f *Provider) AttachArgv(v vm.VM) []string {
	if f.AttachArgvFunc != nil {
		return f.AttachArgvFunc(v)
	}
	return nil
}

func (f *Provider) AttachArgvControl(v vm.VM) []string {
	if f.AttachArgvControlFunc != nil {
		return f.AttachArgvControlFunc(v)
	}
	return nil
}

// ForwardArgv defaults to nil — the same "already reachable" zero value the
// local Lima provider returns unconditionally, and the least surprising
// default for a test that never sets ForwardArgvFunc and does not care about
// forwarding.
func (f *Provider) ForwardArgv(v vm.VM, hostPort, guestPort int) []string {
	if f.ForwardArgvFunc != nil {
		return f.ForwardArgvFunc(v, hostPort, guestPort)
	}
	return nil
}

func (f *Provider) GuestHome(v vm.VM) string {
	if f.GuestHomeFunc != nil {
		return f.GuestHomeFunc(v)
	}
	return ""
}

func (f *Provider) GuestUser(v vm.VM) string {
	if f.GuestUserFunc != nil {
		return f.GuestUserFunc(v)
	}
	return ""
}

func (f *Provider) GuestPath(name, path string) string {
	if f.GuestPathFunc != nil {
		return f.GuestPathFunc(name, path)
	}
	return name + ":" + path
}

// --- Preflight ---

func (f *Provider) Preflight() error {
	if f.PreflightFunc != nil {
		return f.PreflightFunc()
	}
	return nil
}

// Advisories implements the optional provider.Advisor; it defaults to none.
func (f *Provider) Advisories() []string {
	if f.AdvisoriesFunc != nil {
		return f.AdvisoriesFunc()
	}
	return nil
}

// Notices implements the optional provider.Noticer; it defaults to none.
func (f *Provider) Notices() []string {
	if f.NoticesFunc != nil {
		return f.NoticesFunc()
	}
	return nil
}

// SetNoticeWriter implements the optional provider.Noticer. The double has no
// notices of its own to print, so it records nothing.
func (f *Provider) SetNoticeWriter(io.Writer) {}

// ValidateName defaults to accepting every name: a consumer test that is not
// about naming rules should never have its VM refused by the double, and the
// backends themselves disagree about the rule anyway (see
// provider.Provider.ValidateName), so there is no default a fake could borrow.
func (f *Provider) ValidateName(name string) error {
	if f.ValidateNameFunc != nil {
		return f.ValidateNameFunc(name)
	}
	return nil
}

func (f *Provider) HostResources() provider.HostResources {
	if f.HostResourcesFunc != nil {
		return f.HostResourcesFunc()
	}
	return provider.HostResources{}
}

func (f *Provider) HostUser() string {
	if f.HostUserFunc != nil {
		return f.HostUserFunc()
	}
	return ""
}

// --- Host access ---

// HostFiles defaults to the local filesystem — the same default a real
// local-Lima provider carries — so a test that never sets HostFilesFunc still
// gets a usable, non-nil handle rather than a nil-interface panic the moment a
// consumer (e.g. provision.BaseToolset) calls a method on it.
func (f *Provider) HostFiles() lima.HostFiles {
	if f.HostFilesFunc != nil {
		return f.HostFilesFunc()
	}
	return lima.LocalFiles()
}

// WithSSHEndpoint is a Provider that also satisfies the optional
// provider.SSHEndpointer. It is a separate type, not a field on Provider,
// because that capability is detected by type assertion: a plain Provider
// must keep answering "not supported", so a consumer test that is not about
// the managed ssh config never writes one. An unset SSHEndpointFunc reports
// no endpoint (ok=false), as a backend does for a stopped VM.
type WithSSHEndpoint struct {
	*Provider
	SSHEndpointFunc func(ctx context.Context, v vm.VM) (sshconfig.Endpoint, bool, error)
}

var _ provider.SSHEndpointer = (*WithSSHEndpoint)(nil)

func (f *WithSSHEndpoint) SSHEndpoint(ctx context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
	if f.SSHEndpointFunc != nil {
		return f.SSHEndpointFunc(ctx, v)
	}
	return sshconfig.Endpoint{}, false, nil
}
