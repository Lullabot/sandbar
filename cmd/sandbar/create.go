package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/lullabot/sandbar/internal/agentprefs"
	"github.com/lullabot/sandbar/internal/manage"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// headlessProvisioner is the narrow provisioning surface runCreate drives. An
// interface so doHeadlessCreate's bookkeeping can be unit-tested with a stub
// that "succeeds" without a real limactl/ansible run.
//
// It is the option-taking pair of methods, not the plain create/recreate the
// TUI uses, because --rebuild is an intent this layer must hand DOWN rather than
// act on: the base image may only be destroyed under the base lock, which lives
// inside the provisioner (internal/provision/baselock.go).
//
// Its method names (CreateVMWithOptions/RecreateWithOptions) predate the
// provider refactor and are kept exactly as they were — a real
// *provision.Provisioner already satisfies them natively (see the real-Lima
// e2e tests in create_e2e_test.go, which hand one in directly) — so runCreate
// bridges its provider.Provider through the small providerProvisioner adapter
// below instead of renaming this seam.
type headlessProvisioner interface {
	CreateVMWithOptions(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error
	RecreateWithOptions(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error
}

// providerProvisioner adapts a provider.Provider's Create/Recreate methods to
// the headlessProvisioner seam's (older, provisioner-native) method names, so
// runCreate can hand doHeadlessCreate the same centrally-constructed provider
// every other entrypoint uses without disturbing that seam's existing tests.
type providerProvisioner struct{ p provider.Provider }

// Both hold the workstation awake for the build, as the TUI's create does (see
// manage.StayAwake).
func (a providerProvisioner) CreateVMWithOptions(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	defer manage.StayAwake("Creating " + cfg.Name)()
	return a.p.Create(ctx, cfg, opts, out)
}

func (a providerProvisioner) RecreateWithOptions(ctx context.Context, cfg vm.CreateConfig, opts provision.CreateOptions, out io.Writer) error {
	defer manage.StayAwake("Recreating " + cfg.Name)()
	return a.p.Recreate(ctx, cfg, opts, out)
}

// runCreate implements the headless `sandbar create` subcommand: it parses a
// flag surface mirroring the original bash provisioner's (minus --ref — the
// playbook is embedded in the sandbar binary, so there is no ref left to pin),
// builds and validates a vm.CreateConfig, and drives the provisioner +
// managed-registry bookkeeping shared with the TUI. It never prompts; missing
// required fields are a validation error.
func runCreate(args []string) error {
	return runCreateWithBinding(args, bindingForProfileName)
}

type createBinder func(*profiles.Store, string) (provider.Provider, registry.Scope, profiles.Profile, error)

func runCreateWithBinding(args []string, bind createBinder) error {
	cfg := vm.DefaultCreateConfig()

	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: sandbar create [flags]

Headlessly provision a development VM for coding agents: no TUI, no prompts. Every
flag has a default: --git-name/--git-email fall back to the host's git config
(user.name/user.email), so on a machine with git configured `+"`sandbar create`"+`
needs no flags. If neither the flags nor the host git config supply an
identity, sandbar errors rather than fabricate a commit author. Flags mirror the
original bash provisioner's, minus --ref (the playbook is embedded in this
binary, so there is no ref to pin).

Examples:
  sandbar create                                                   # host git identity
  sandbar create --git-name "Your Name" --git-email you@example.com
  sandbar create --profile work                                    # create on the "work" connection profile

Flags:
`)
		fs.PrintDefaults()
	}

	cpusFlag := fs.String("cpus", fmt.Sprint(cfg.CPUs), "vCPUs")
	fs.StringVar(&cfg.Name, "name", cfg.Name, "VM name")
	fs.StringVar(&cfg.BaseName, "base-name", cfg.BaseName, "Base image instance name")
	fs.StringVar(&cfg.Hostname, "hostname", cfg.Hostname, "VM hostname (default: same as --name)")
	fs.StringVar(&cfg.User, "user", cfg.User, "Primary VM user")
	fs.StringVar(&cfg.GitName, "git-name", cfg.GitName, "git user.name (default: host `git config user.name`)")
	fs.StringVar(&cfg.GitEmail, "git-email", cfg.GitEmail, "git user.email (default: host `git config user.email`)")
	fs.StringVar(&cfg.Memory, "memory", cfg.Memory, "RAM, e.g. 8GiB")
	fs.StringVar(&cfg.Disk, "disk", cfg.Disk, "Disk size, e.g. 100GiB")
	fs.StringVar(&cfg.Locale, "locale", cfg.Locale, "System locale")
	// Registered with an EMPTY default and applied after Parse, rather than
	// bound straight to cfg.Timezone like --locale above. cfg.Timezone already
	// holds this host's zone (vm.HostTimezone, via DefaultCreateConfig), and
	// binding it directly would make the flag package print that value as the
	// default — so `sandbar create --help` would read "(default
	// "America/Toronto")" on one machine and "(default "Europe/Berlin")" on the
	// next, and the copy of that help text in docs/reference/cli.md
	// would be wrong for almost every reader. Same reason --git-name describes
	// its host-derived default in prose instead of showing one.
	timezoneFlag := fs.String("timezone", "", "IANA timezone for the guest, e.g. America/Toronto (default: the timezone this host is in)")
	fs.StringVar(&cfg.Domain, "domain", cfg.Domain, "Domain suffix")
	fs.StringVar(&cfg.DockerProxyHost, "docker-proxy-host", cfg.DockerProxyHost, "Docker registry pull-through proxy host (optional)")
	fs.StringVar(&cfg.CloneURL, "clone-url", cfg.CloneURL, "HTTPS repo to clone into the VM (optional)")
	fs.StringVar(&cfg.CloneForge, "clone-forge", "auto", "Git service: auto detects github.com, *.ghe.com and gitlab.com; choose gitlab or github for a self-hosted server")
	fs.StringVar(&cfg.CloneToken, "clone-token", cfg.CloneToken, "Token for github.com, *.ghe.com or gitlab.com (self-hosted server: --clone-forge gitlab or github); visible to other local users in the process list, so prefer --clone-token-file")
	cloneTokenFile := fs.String("clone-token-file", "", "Read the clone token from `PATH` (mode 0600; - reads stdin) so it stays out of this process's argv; cannot be combined with --clone-token")
	// DDEV, Go and Java ship in the published base image, so there is nothing to
	// choose. The flags are still accepted (and ignored) so existing scripts and
	// CI invocations keep working rather than failing on an unknown flag.
	for _, name := range []string{"with-ddev", "with-go", "with-java"} {
		fs.Bool(name, true, "Deprecated and ignored: this tool is always part of the base image")
	}
	// Agents belong to individual VMs; omitted flags adopt the remembered selection.
	fs.BoolVar(&cfg.WithClaude, "with-claude", cfg.WithClaude, "Install Claude Code when creating this VM (default: last submitted selection)")
	fs.BoolVar(&cfg.WithCodex, "with-codex", cfg.WithCodex, "Install OpenAI Codex when creating this VM (default: last submitted selection)")
	fs.BoolVar(&cfg.WithOpenCode, "with-opencode", cfg.WithOpenCode, "Install OpenCode when creating this VM (default: last submitted selection)")
	fs.BoolVar(&cfg.WithPi, "with-pi", cfg.WithPi, "Install Pi when creating this VM (default: last submitted selection)")
	recreate := fs.Bool("recreate", false, "Delete and re-clone the named instance if it is sandbar-managed. The older spelling of 'sandbar reset NAME', which does the same thing and can also preserve agent settings, the project, selected paths, or the whole home directory")
	startAtBoot := fs.String("start-at-boot", vm.StartAtBootDefault, startAtBootUsage)
	noStartAtBoot := fs.Bool("no-start-at-boot", false, "Same as --start-at-boot=never")
	rebuild := fs.Bool("rebuild", false, "Destroy the base image and rebuild it from scratch before creating (a stale base is otherwise converged in place)")
	templateFlag := fs.String("template", "", "Clone from a named golden template (see 'sandbar template list') instead of the shared base image; mutually exclusive with --rebuild/--base-name/--recreate")
	profileFlag := fs.String("profile", "", "Connection profile to create on (default: the last-used profile, else \"local\")")
	// NOTE: --ref is deliberately NOT a flag here. The original bash provisioner's
	// --ref pinned the git ref of a checked-out playbook in standalone mode;
	// sandbar's playbook is
	// embedded in the binary at build time (see playbook_embed.go), so there is
	// no ref left to pin at create time. This is deliberate, not a gap.

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // usage was already printed; -h/--help is not a failure
		}
		return err // flag package already printed usage
	}
	if *recreate && *templateFlag != "" {
		return fmt.Errorf("sandbar create: --template cannot be combined with --recreate; recreate uses the VM's recorded clone source")
	}

	// Which flags the user ACTUALLY passed. It decides two things: the refusal
	// just below, and (further down) that an omitted flag means "whatever this
	// VM already was" rather than this flag set's default.
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })

	cloneToken, err := resolveCloneToken(cfg.CloneToken, *cloneTokenFile, explicit["clone-token"], explicit["clone-token-file"])
	if err != nil {
		return fmt.Errorf("sandbar create: %w", err)
	}
	cfg.CloneToken = cloneToken

	// A recreate is a reset, and a reset never changes which project the VM has.
	// The two settings mean opposite things — "rebuild this VM" and "make it a
	// different VM" — and the combination silently threw the existing checkout
	// away for the new URL's sake. Say so instead, before anything touches a
	// backend. (The TUI's reset form locks the same field — internal/ui's
	// fieldLocked.)
	if err := refuseRecreateWithCloneURL(*recreate, explicit, cfg.Name); err != nil {
		return err
	}
	if mode, err := startAtBootFromFlags(explicit, *startAtBoot, *noStartAtBoot); err != nil {
		return fmt.Errorf("sandbar create: %w", err)
	} else {
		if mode == "" {
			// A new VM's default. A --recreate replaces it with the VM's
			// recorded mode (adoptRecordedConfig), so it never changes an
			// existing VM.
			mode = vm.StartAtBootDefault
		}
		_ = cfg.SetStartAtBoot(mode) // validated by startAtBootFromFlags
	}

	n, err := vm.ParseCPUs(*cpusFlag)
	if err != nil {
		return err
	}
	cfg.CPUs = n

	// An explicitly passed --timezone wins; otherwise detect the host's, which
	// DefaultCreateConfig deliberately does not do (it is a hot, pure accessor —
	// see the comment there). TimezoneExplicit rides along so the guest knows
	// whether an unknown zone is worth failing the run over: a name the USER
	// named is, a name sandbar guessed is not.
	//
	// Validate rejects a malformed value before any of it reaches the playbook;
	// whether the zone actually EXISTS is a question only the guest can answer,
	// and roles/base answers it there.
	if *timezoneFlag != "" {
		cfg.Timezone, cfg.TimezoneExplicit = *timezoneFlag, true
	} else if zone, detected := vm.HostTimezone(); detected {
		cfg.Timezone = zone
	} else {
		// Say so rather than quietly handing over a UTC VM: the documented
		// promise is that the guest matches this host, and on a machine that
		// will not reveal its zone sandbar cannot keep it. Without this line the
		// only symptom is a VM with the wrong clock and nothing to explain it.
		fmt.Fprintf(os.Stderr, "sandbar: could not determine this host's timezone; using %s. Pass --timezone to set it explicitly.\n", cfg.Timezone)
	}

	// Resolve the backend before anything that reads or defaults host-derived
	// state: the existing base's tool-set stamp lives on whichever host limactl
	// actually runs (provision.BaseToolset needs the resolved provider's
	// host-access handle below), and Lima names the guest account after whoever
	// runs limactl — for a remote provider that is the REMOTE host's user, not
	// this machine's, so cfg.User must not be defaulted before this either.
	// Preflight runs here too, so a missing/old limactl fails before any config
	// work. --profile selects which ONE connection profile this create acts on
	// (default: the store's last-used profile, else "local"); only that
	// profile is built and preflighted — see bindingForProfileName.
	store := loadStore()
	p, scope, profile, err := bind(store, *profileFlag)
	if err != nil {
		return fmt.Errorf("sandbar create: %w", err)
	}
	if err := p.Preflight(); err != nil {
		return err
	}
	warnAdvisories(os.Stderr, p)

	// Default the VM user to the provider's host user (the remote host for remote
	// Lima, this machine for local), falling back to the local user if the host
	// could not be queried. An empty user_name would override the user role's
	// default and break the base phase's in-guest user creation.
	if cfg.User == "" {
		if u := p.HostUser(); u != "" {
			cfg.User = u
		} else {
			cfg.User = vm.HostUser()
		}
	}

	// Git identity falls back to the host's git config when the flags are
	// omitted, mirroring how the TUI form seeds those fields. If the host has no
	// identity either, Validate below errors — sandbar never fabricates an author.
	if cfg.GitName == "" {
		cfg.GitName = vm.HostGitConfig("user.name")
	}
	if cfg.GitEmail == "" {
		cfg.GitEmail = vm.HostGitConfig("user.email")
	}

	// The registry is loaded here — before Validate, not after — because
	// --template's resolution (below) must set cfg.BaseName to the template's
	// instance name BEFORE Validate runs its Name != BaseName check.
	reg, loadErr := registry.Load()
	if reg == nil {
		reg = registry.NewEmpty()
	}
	if loadErr != nil {
		fmt.Fprintln(os.Stderr, "warning:", loadErr)
	}

	// --template resolves to the template's reserved Lima instance name (see
	// resolveTemplateCreate), which becomes both cfg.BaseName (so a later
	// --recreate re-clones from the same template — see doHeadlessCreate) and
	// provision.CreateOptions.TemplateSource (so THIS create clones from it
	// instead of the shared base image).
	templateInstance, err := resolveTemplateCreate(reg, scope, *templateFlag, *rebuild, explicit["base-name"])
	if err != nil {
		return fmt.Errorf("sandbar create: %w", err)
	}
	if templateInstance != "" {
		cfg.BaseName = templateInstance
	}

	// A recreate's --clone-token belongs to the recorded URL adopted below.
	// Validate the other fields now, then validate the complete config after
	// adoption, before the provider receives it.
	preAdoption := cfg
	if *recreate {
		preAdoption.CloneToken = ""
	}
	if err := preAdoption.Validate(); err != nil {
		return fmt.Errorf("sandbar create: %w", err)
	}
	if err := checkBackendName(p, cfg.Name, *recreate); err != nil {
		return fmt.Errorf("sandbar create: %w", err)
	}
	if err := checkBackendBaseName(p, cfg.BaseName, explicit["base-name"]); err != nil {
		return fmt.Errorf("sandbar create: %w", err)
	}

	// Reconcile against the live instance list before acting, exactly like the
	// TUI does on every list load — so a VM deleted outside sandbar isn't wrongly
	// treated as managed (and gated recreate-able). scope confines this to the
	// resolved provider's own entries, so it can never prune (or be confused
	// with) another provider's VMs — see resolveSingle and registry.Scope.
	live, err := p.List()
	if err != nil {
		return fmt.Errorf("list existing instances: %w", err)
	}
	if _, err := manage.Reconcile(reg, live, scope); err != nil {
		fmt.Fprintln(os.Stderr, "warning: could not update managed index:", err)
	}

	// --recreate rebuilds a VM sandbar ALREADY KNOWS, so every setting the user did
	// not restate on the command line comes from that VM's own recorded config
	// rather than from this flag set's defaults. Without this, `sandbar create
	// --recreate --name mybox` — the obvious spelling of "give me this VM back" —
	// silently returned a DIFFERENT VM: memory and disk reset to the flag
	// defaults, and the clone URL dropped entirely, so the project checkout the
	// VM existed for was simply not there. The recreate then recorded those
	// defaults, making the loss permanent for the next recreate too.
	//
	// It is the same rule the tool-set flags above already follow, applied to the
	// rest of the config: fs.Visit reports only what was actually passed, so an
	// explicit flag still wins and `--recreate --disk 200GiB` remains the way to
	// resize. This is also what makes the CLI agree with the TUI's Reset, which
	// has always pre-filled its form from the recorded config.
	//
	// The tool-set is deliberately NOT adopted from the record: those flags
	// configure the SHARED base image, and the block below adopts them from what
	// the base was actually built with — a better source than one VM's recorded
	// wish. Which is also why that block runs AFTER this one: --base-name is
	// adopted here, and the tool-set has to be read off the base this VM is
	// really cloned from.
	//
	// The record is manage.Recorded's, the same one `sandbar reset` and the
	// TUI's reset form read: the provenance marker first, then this machine's
	// index. Reading the index alone rebuilt a VM another controller created
	// (or one whose index entry was lost) from the flag defaults, project
	// included, and then wrote that loss into its marker.
	//
	// A cancellable context lets ctrl+c abort the run mid-flight, killing the
	// limactl subprocess it is currently blocked on — matching the TUI's cancel.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// p satisfies provider.Provenancer for every backend that has one today
	// (local and remote Lima — see internal/provider/limaprovenance.go); the
	// type assertion degrades to a nil Provenancer, not a panic, for a future
	// backend that does not, in which case doHeadlessCreate's RecordSuccess
	// call falls back to the registry-only behavior.
	provenancer, _ := p.(provider.Provenancer)

	var recorded manage.RecordedVM
	if *recreate {
		var markerErr error
		recorded, _, markerErr = manage.Recorded(ctx, reg, cfg.Name, scope, provenancer)
		if markerErr != nil {
			return fmt.Errorf("read VM configuration: %w", markerErr)
		}
		if rec := recorded.Config; recorded.HasConfig {
			adoptRecordedConfig(&cfg, rec, explicit)
			// The record was valid when it was written, but it is a file on disk
			// and this is the last point anything checks it.
			if err := cfg.Validate(); err != nil {
				return fmt.Errorf("sandbar create: %s's recorded config is unusable (%w); pass the settings explicitly", cfg.Name, err)
			}
		}
	}
	if *recreate {
		if err := cfg.Validate(); err != nil {
			return fmt.Errorf("sandbar create: %w", err)
		}
	}

	// Preserve the recorded agent choices on recreate (manage.Recorded puts
	// the marker ahead of the host cache), with explicit flags still winning.
	previous, hasPrevious := recorded.Config, recorded.HasConfig
	migrationBase := cfg.BaseName
	if *recreate && hasPrevious && previous.BaseName != "" {
		migrationBase = previous.BaseName
	}
	selection, err := agentprefs.LoadOrMigrate(p.HostFiles(), migrationBase)
	if err != nil {
		return fmt.Errorf("load agent preferences: %w", err)
	}
	defaults := vm.DefaultCreateConfig()
	selection.Apply(&defaults)
	if *recreate && hasPrevious {
		defaults = previous
	}
	for agent, selected := range cfg.AgentPtrs() {
		if !explicit["with-"+agent] {
			*selected = *defaults.AgentPtrs()[agent]
		}
	}
	if !*recreate {
		if err := agentprefs.Save(agentprefs.FromConfig(cfg)); err != nil {
			return fmt.Errorf("save agent preferences: %w", err)
		}
	}

	// One-time (per process, per target) migration: stamp provenance markers
	// onto VMs this registry already recorded as managed but that predate
	// provenance — see manage.AdoptOnce. `live` is the same listing Reconcile
	// just used above, so this costs no extra round trip. A no-op after the
	// first successful run for this scope (or if the backend has no
	// Provenancer).
	manage.AdoptOnce(ctx, reg.ManagedInScope(scope), live, scope, provenancer)

	cloneCfg := cfg
	if *recreate {
		cloneCfg, err = resetCloneConfig(cfg, scope)
		if err != nil {
			return err
		}
	}
	if err := doHeadlessCreate(ctx, reg, providerProvisioner{p}, cloneCfg, scope, *recreate, *rebuild, *templateFlag, os.Stdout, provenancer); err != nil {
		return err
	}

	// Seed --clone-token as the VM's GH_TOKEN secret and write its stored
	// secrets into the guest — the same follow-up the TUI performs on a
	// successful build. Without it a headless create's token was usable for
	// exactly one clone and then unrecorded (nothing to rotate later from the
	// secrets editor), and a --recreate came back with none of the secrets the
	// VM had before. See settleSecrets.
	settleSecrets(ctx, p, scope, cfg, os.Stdout)

	// Then the user's own lifecycle scripts, after the secrets so a script can
	// use them. A --recreate rebuilds a VM that already existed, so it runs
	// the post-reset scripts, as the TUI does for a recreating build.
	lifecycle := provision.LifecyclePostCreate
	if *recreate {
		lifecycle = provision.LifecyclePostReset
	}
	runLifecycle(ctx, p, cfg, profile.Name, lifecycle, os.Stdout)

	// Record the profile as last-used only on a successful create — by ID, so
	// a later rename of the profile does not lose the pointer (see
	// Store.SetLastUsed). Best-effort: a failure to persist it must not turn a
	// successful create into a reported failure.
	if err := store.SetLastUsed(profile.ID); err != nil {
		fmt.Fprintln(os.Stdout, "warning: could not record last-used profile:", err)
	}
	return nil
}

// refuseRecreateWithCloneURL rejects `sandbar create --recreate --clone-url ...`.
//
// --recreate rebuilds the VM it names; --clone-url says which project a VM is
// for. Together they asked for a rebuild that is a different VM, and what
// happened was the quiet worst case: the old org directory was left behind (or,
// with --preserve-project's TUI equivalent, discarded to protect a tree that had
// never been staged) and the new repo cloned beside it. The error names both
// ways out rather than picking one.
//
// It runs on the parsed flags alone, before any provider or registry work, so a
// contradictory command line costs nothing and fails the same way on a machine
// with no limactl at all.
func refuseRecreateWithCloneURL(recreate bool, explicit map[string]bool, name string) error {
	if !recreate || !explicit["clone-url"] {
		return nil
	}
	return fmt.Errorf("sandbar create: --recreate cannot change --clone-url — a rebuild keeps the VM's project. "+
		"Run 'sandbar reset %s' to rebuild it as it is, or 'sandbar create --name <new-name> --clone-url ...' for the other repo", name)
}

// adoptRecordedConfig copies rec's settings into cfg for every field whose flag
// the user did not pass, leaving explicitly-passed flags untouched. It is the
// --recreate half of the "an omitted flag means 'whatever this already was'"
// rule (see its call site); explicit is the set fs.Visit reported.
//
// Each field is listed by hand rather than reflected over, because the mapping
// from field to flag name is exactly what a reader needs to check and the
// omissions are deliberate: CloneToken is never recorded (registry.Add strips
// it), and the tool-set flags adopt from the base image instead.
func adoptRecordedConfig(cfg *vm.CreateConfig, rec vm.CreateConfig, explicit map[string]bool) {
	// The base image this VM was cloned from is part of "whatever this already
	// was" too: recreating a VM built on `--base-name work-base` against the
	// DEFAULT base would clone a different image — and, if no default base
	// exists yet, silently build a whole second one.
	if !explicit["base-name"] && rec.BaseName != "" {
		cfg.BaseName = rec.BaseName
	}
	if !explicit["hostname"] && rec.Hostname != "" {
		cfg.Hostname = rec.Hostname
	}
	if !explicit["user"] && rec.User != "" {
		cfg.User = rec.User
	}
	if !explicit["git-name"] && rec.GitName != "" {
		cfg.GitName = rec.GitName
	}
	if !explicit["git-email"] && rec.GitEmail != "" {
		cfg.GitEmail = rec.GitEmail
	}
	if !explicit["cpus"] && rec.CPUs > 0 {
		cfg.CPUs = rec.CPUs
	}
	if !explicit["memory"] && rec.Memory != "" {
		cfg.Memory = rec.Memory
	}
	if !explicit["disk"] && rec.Disk != "" {
		cfg.Disk = rec.Disk
	}
	if !explicit["locale"] && rec.Locale != "" {
		cfg.Locale = rec.Locale
	}
	if !explicit["domain"] && rec.Domain != "" {
		cfg.Domain = rec.Domain
	}
	// Both start-at-boot fields adopt together: they are one setting, and
	// adopting half of it could combine a passed mode with a recorded one.
	if !startAtBootExplicit(explicit) {
		cfg.DisableStartAtBoot = rec.DisableStartAtBoot
		cfg.BootFollowsPower = rec.BootFollowsPower
	}
	if !explicit["docker-proxy-host"] {
		cfg.DockerProxyHost = rec.DockerProxyHost
	}
	// The clone URL adopts even when the record is empty: "this VM cloned
	// nothing" is an answer, and the flag default says the same thing anyway.
	if !explicit["clone-url"] {
		cfg.CloneURL = rec.CloneURL
	}
	if !explicit["clone-forge"] {
		cfg.CloneForge = rec.CloneForge
	}
	// TimezoneExplicit rides along with the zone it describes — it records
	// whether a HUMAN named that zone, which decides whether the guest treats an
	// unknown one as fatal, and it would be a lie carried over on its own.
	if !explicit["timezone"] && rec.Timezone != "" {
		cfg.Timezone, cfg.TimezoneExplicit = rec.Timezone, rec.TimezoneExplicit
	}
}

// checkBackendName asks the backend whether it will accept name for a NEW VM,
// before anything is built. Proxmox rejects a name that is not DNS-shaped and
// Lima one that is not a valid identifier; without this the rejection arrives
// from inside the clone, minutes in, after sandbar has already announced the VM —
// and is then followed by a cleanup delete that fails in its own right, because
// the instance the failure is about was never created. See
// provider.Provider.ValidateName.
//
// recreate is exempt, and that is the whole reason this is a function rather
// than an inline call: --recreate targets a VM that ALREADY EXISTS, whose name
// the backend accepted when it was made. Applying a naming rule to it would
// leave any VM that predates the rule (or was made by some other tool) with no
// way to be rebuilt — a check that strands what it is meant to protect. The
// TUI's Reset skips it for the same reason; see submitReset.
func checkBackendName(p provider.Provider, name string, recreate bool) error {
	if recreate {
		return nil
	}
	return p.ValidateName(name)
}

// checkBackendBaseName applies the same backend rule to a --base-name the user
// typed. The base name becomes an instance name too, and a path under the Lima
// home: unchecked, `--base-name ..` reached a failed base build whose cleanup
// removed the Lima home's parent, the user's home directory.
//
// Only a name given on the command line is checked, --recreate included: that
// is a name the user is choosing now. A base name sandbar supplies (the
// default, a template's instance, or the one recorded for a VM being
// recreated) is left alone, for the reason checkBackendName exempts recreate:
// a base that already exists was accepted by its backend when it was made.
func checkBackendBaseName(p provider.Provider, base string, explicit bool) error {
	if !explicit {
		return nil
	}
	if err := p.ValidateName(base); err != nil {
		return fmt.Errorf("base image name: %w", err)
	}
	return nil
}

// doHeadlessCreate drives the create/recreate/rebuild flow and then performs
// the SAME managed-registry bookkeeping the TUI performs on a successful
// provision (recording cfg as managed — see internal/manage and
// internal/ui/model.go's provisionDoneMsg handling), so a headless-created VM
// is flagged managed and stays recreate-able exactly like one made through
// the TUI.
//
// --rebuild force-rebuilds the base image regardless of staleness detection,
// independent of --recreate (which targets the clone, not the base); both may
// be combined. --recreate is gated on the target already being a sandbar-managed
// VM — recreate clones from the shared base image and would replace ANY
// instance it is pointed at, so it must never be offered for a VM sandbar did
// not create.
//
// IT DOES NOT DELETE THE BASE IMAGE. It used to: --rebuild force-deleted the base
// here, before the provisioner was ever called — and therefore before the base
// lock was ever taken. Another create, holding that lock, could be forty seconds
// into cloning the very disk this line removed. baselock.go's own doc comment
// names that race as one the lock exists to close, and --rebuild was the hole in
// it. The intent goes down to the provisioner instead, which destroys the base
// inside ensureBaseStopped with the lock held and no clone in flight; this
// function no longer has a lima client to delete anything with.
// provenancer is an OPTIONAL trailing argument (Go variadic — see
// manage.RecordSuccess) so every existing 9-arg call site (the unit/e2e
// tests in this package, which construct doHeadlessCreate directly with a
// stub provisioner and no real provider) keeps compiling unchanged; only
// runCreate, which has a real provider.Provider in hand, passes one. It is
// threaded into BOTH the RecreateBase gate below (a marker-only VM — created
// on another controller, so absent from this machine's registry — can still
// be reset here) and the RecordSuccess call (the provenance write proper);
// omitted (nil), both fall back to their pre-provenance, registry-only
// behavior exactly as before.
// templateName is the user-facing golden-template name (see
// internal/vm/template.go) this create should clone from instead of the
// shared base image, or "" for an ordinary create. It is ignored when
// recreate is true: a --recreate's clone source is instead driven by whatever
// provenance is ALREADY recorded on the VM being recreated (see below) —
// combining --recreate with --template on the same invocation is not a
// supported combination.
func doHeadlessCreate(ctx context.Context, reg *registry.Registry, prov headlessProvisioner, cfg vm.CreateConfig, scope registry.Scope, recreate, rebuild bool, templateName string, out io.Writer, provenancer ...provider.Provenancer) error {
	if recreate && templateName != "" {
		return errors.New("--template cannot be combined with --recreate; recreate uses the VM's recorded clone source")
	}
	opts := provision.CreateOptions{Rebuild: rebuild}
	if templateName != "" && !recreate {
		// cfg.BaseName was already set to the template's own instance name by
		// runCreate's resolveTemplateCreate call — reuse it here so the two
		// never have a chance to disagree.
		opts.TemplateSource = cfg.BaseName
	}

	if recreate {
		base, ok := manage.RecreateBase(reg, cfg.Name, scope, provenancer...)
		if !ok {
			return fmt.Errorf("%q is not a sandbar-managed VM — recreate refused (create it with 'sandbar create' first, or delete it manually and retry without --recreate)", cfg.Name)
		}
		cfg.BaseName = base
		// If the VM being recreated was itself cloned from a golden template
		// (recorded provenance, not this invocation's --template flag), re-clone
		// from that SAME template instead of silently falling back to the base
		// image — otherwise --recreate would quietly discard everything the
		// template provisioned beyond the base.
		if ts, ok := reg.TemplateSourceInScope(cfg.Name, scope); (ok && ts != "") || vm.IsTemplateInstanceName(base) {
			opts.TemplateSource = base
		}
		if err := prov.RecreateWithOptions(ctx, cfg, opts, out); err != nil {
			return err
		}
	} else {
		if err := prov.CreateVMWithOptions(ctx, cfg, opts, out); err != nil {
			return err
		}
	}

	// Writes the registry cache AND (when provenancer is non-nil) the
	// authoritative provenance marker — see manage.RecordSuccess's doc
	// comment. A failure here (either write) is reported but does not fail
	// the command: the VM itself is already up either way.
	//
	// A template-cloned VM (templateName set, not a recreate) records the
	// template as its provenance so a later --recreate re-clones from it; both
	// paths write the same marker, hence the one call.
	templateSource := ""
	if templateName != "" && !recreate {
		templateSource = templateName
	} else if recreate {
		templateSource, _ = vm.TemplateNameFromInstance(cfg.BaseName)
	}
	if err := manage.RecordSuccessWithTemplate(reg, cfg, scope, templateSource, provenancer...); err != nil {
		fmt.Fprintln(out, "warning: VM ready, but recording it as managed failed:", err)
	}
	return nil
}
