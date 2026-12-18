package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/lullabot/sandbar/internal/manage"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// resetter is the narrow backend surface doReset drives, so the gating and
// bookkeeping around a reset can be unit-tested without a real limactl.
// provider.Provider satisfies it natively. It is manage.ResetBackend because
// doReset runs the reset through manage.Reset, which needs to probe and clean
// up after a dropped connection, not only to call Reset.
type resetter = manage.ResetBackend

// runReset implements `sandbar reset NAME`: the headless spelling of the TUI's `R`,
// with the same gate (a sandbar-managed VM only), the same defaulting (every
// setting you do not restate comes from the VM's own recorded config), the same
// preserve options, and the same follow-up bookkeeping.
//
// It exists because the two entrypoints had drifted into different verbs for
// the same act. The TUI could preserve a Claude login or a project tree across a
// rebuild; the CLI's only spelling was `sandbar create --recreate`, which could
// not, so the docs told a CLI user to go and open the TUI. `sandbar create
// --recreate` is now this command under an older name (see runCreate).
//
// There is deliberately NO --clone-url. A reset rebuilds the VM it is pointed
// at, project included; a different repo is a different VM, and `sandbar create`
// makes one. Editing the URL used to mean the preserve toggle and the clone
// disagreed about which org they were talking about — see internal/ui's
// fieldLocked for the same rule on the TUI side.
func runReset(args []string) error {
	var o resetOptions
	fs := newResetFlagSet(&o)

	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // usage was already printed; -h/--help is not a failure
		}
		return err // flag package already printed usage
	}
	return resetParsed(fs, &o)
}

// resetOptions is the whole flag surface of `sandbar reset`, bound in ONE place
// (newResetFlagSet) so the command, its help text and its tests cannot disagree
// about what exists — a test asserting "there is no --clone-url here" is only
// worth something if it inspects the same set the command parses.
type resetOptions struct {
	preserveAgents  bool
	preserveProject bool
	preserveHome    bool
	preservePaths   repeatedString
	fromBackup      string
	profile         string
	cloneTokenFile  string
	values          resetFlagValues
}

// repeatedString collects every occurrence of a flag that may be passed more
// than once (`--preserve A --preserve B`). flag.FlagSet has no built-in for it,
// and the alternative — one comma-separated string — cannot express a path with
// a comma in it, which a checkout directory is perfectly entitled to have.
type repeatedString []string

func (r *repeatedString) String() string {
	if r == nil {
		return ""
	}
	return strings.Join(*r, ", ")
}

func (r *repeatedString) Set(v string) error {
	*r = append(*r, v)
	return nil
}

// newResetFlagSet defines `sandbar reset`'s flags, bound to o.
//
// The set is create's MINUS the ones a reset cannot mean: --name (the
// positional NAME is the target), --clone-url (a reset rebuilds the project the
// VM already has — see runReset), --base-name (the base comes from the VM's own
// provenance/registry record; resetting onto a different base is a create),
// --recreate (this IS the recreate), and --rebuild (that acts on the SHARED
// base image every other VM clones from, so one VM's reset must never silently
// rebuild the fleet's base — `sandbar create --rebuild` remains the way to ask).
func newResetFlagSet(o *resetOptions) *flag.FlagSet {
	fs := flag.NewFlagSet("reset", flag.ContinueOnError)
	fs.BoolVar(&o.preserveAgents, "preserve-agents", false, "Keep settings and files for Claude Code, Codex, OpenCode, and Pi across the rebuild")
	fs.BoolVar(&o.preserveProject, "preserve-project", false, "Keep the cloned project's per-org directory (checkout + .env) across the rebuild")
	fs.BoolVar(&o.preserveHome, "preserve-home", false, "Keep the ENTIRE guest home directory across the rebuild (implies the other --preserve-* flags)")
	// The backquoted PATH is not decoration: flag.PrintDefaults takes the FIRST
	// backquoted run in a usage string as the argument's display name, so a
	// stray `sandbar land NAME` in here printed "-preserve sandbar land NAME".
	fs.Var(&o.preservePaths, "preserve", "Keep one more directory `PATH` inside the guest home (repeatable); run 'sandbar land NAME' to list this VM's checkouts")
	fs.StringVar(&o.fromBackup, "from-backup", "", "Finish a reset that failed after deleting the VM: rebuild NAME and restore the backup in `DIR` (the path the failure named)")
	fs.StringVar(&o.values.startAtBoot, "start-at-boot", "", startAtBootUsage+" (default: recorded setting)")
	fs.BoolVar(&o.values.disableStartAtBoot, "no-start-at-boot", false, "Same as --start-at-boot=never; --no-start-at-boot=false means always (default: recorded setting)")
	fs.StringVar(&o.values.cpus, "cpus", "", "vCPUs (default: whatever this VM has)")
	fs.StringVar(&o.values.hostname, "hostname", "", "VM hostname (default: whatever this VM has)")
	fs.StringVar(&o.values.user, "user", "", "Primary VM user (default: whatever this VM has)")
	fs.StringVar(&o.values.gitName, "git-name", "", "git user.name written into the VM (default: whatever this VM has)")
	fs.StringVar(&o.values.gitEmail, "git-email", "", "git user.email written into the VM (default: whatever this VM has)")
	fs.StringVar(&o.values.memory, "memory", "", "RAM, e.g. 8GiB (default: whatever this VM has)")
	fs.StringVar(&o.values.disk, "disk", "", "Disk size, e.g. 100GiB (default: whatever this VM has; at least "+vm.BaseDiskFloor+". A reset rebuilds the disk, so it can be smaller than before)")
	fs.StringVar(&o.values.locale, "locale", "", "System locale (default: whatever this VM has)")
	fs.StringVar(&o.values.timezone, "timezone", "", "IANA timezone for the guest (default: whatever this VM has)")
	fs.StringVar(&o.values.domain, "domain", "", "Domain suffix (default: whatever this VM has)")
	fs.StringVar(&o.values.dockerProxy, "docker-proxy-host", "", "Docker registry pull-through proxy host (default: whatever this VM has)")
	fs.StringVar(&o.values.cloneToken, "clone-token", "", "Token for this VM's recorded repo (GitHub or GitLab); blank reuses its saved token")
	fs.StringVar(&o.cloneTokenFile, "clone-token-file", "", "Read the clone token from `PATH` (mode 0600; - reads stdin) so it stays out of this process's argv; cannot be combined with --clone-token")
	// Agents install per VM during finalize, so a reset may change them without
	// touching the shared base. Each flag defaults to the VM's recorded choice;
	// unlike create, the remembered global preference plays no part here.
	fs.BoolVar(&o.values.withClaude, "with-claude", false, "Install Claude Code in the rebuilt VM (default: whatever this VM has)")
	fs.BoolVar(&o.values.withCodex, "with-codex", false, "Install OpenAI Codex in the rebuilt VM (default: whatever this VM has)")
	fs.BoolVar(&o.values.withOpenCode, "with-opencode", false, "Install OpenCode in the rebuilt VM (default: whatever this VM has)")
	fs.BoolVar(&o.values.withPi, "with-pi", false, "Install Pi in the rebuilt VM (default: whatever this VM has)")
	fs.StringVar(&o.profile, "profile", "", "Connection profile NAME lives on (only needed when NAME exists under more than one enabled profile)")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: sandbar reset NAME [flags]

Delete a sandbar-managed VM and clone it fresh from its base image, keeping its
name, its project, and every setting it was built with. This is the headless
spelling of the TUI's R (Reset).

Everything inside the guest is lost unless you ask for it back:

  --preserve-agents    keep settings, credentials, sessions, and history for
                       Claude Code, Codex, OpenCode, and Pi
  --preserve-project   keep the cloned project's per-org directory (the checkout,
                       its uncommitted work, and the .env alongside it)
  --preserve PATH      keep one more directory inside the guest home — any git
                       checkout or worktree, whether sandbar cloned it or you did.
                       Repeatable. Run 'sandbar land NAME' to list what this VM
                       holds. Paths may be absolute (/home/you/src/app), tilde
                       (~/src/app) or home-relative (src/app).
  --preserve-home      keep the WHOLE home directory during the rebuild.
                       Sandbar replaces only unchanged tracked home configs;
                       edited or unknown files keep their content and new
                       defaults are saved separately. Implies every flag above.

All of these copy data out of the VM to this host and back in afterwards. Do NOT
preserve anything from a VM you believe is compromised.

Every other flag you omit is taken from the VM's own recorded settings, so
'sandbar reset web' means "give me this VM back". Pass one to change it:
'sandbar reset web --disk 200GiB' resizes on the way through, and
'sandbar reset web --with-codex=false' leaves Codex out of the rebuilt VM.

There is no --clone-url: a reset rebuilds the project this VM already has. To
work on a different repo, create another VM with 'sandbar create'.
A blank --clone-token reuses the saved GitHub or scoped GitLab token for cloning.
An explicit token replaces the saved token after a successful reset.
Prefer --clone-token-file PATH (or - for stdin) to --clone-token: a value on the
command line is visible to other local users in the process listing.

A reset that loses its SSH connection (a locked SSH agent, a dropped network)
waits up to two hours for it to come back, then finishes on its own.

If a reset fails after the VM was deleted, the error names a directory holding
your backup. Finish the job with:

  sandbar reset NAME --from-backup DIR

That rebuilds NAME on the connection profile and with the settings the failed
reset recorded, restores the backup in the usual order, and removes DIR once
everything is back. The half-built VM a failed reset leaves behind is replaced;
any other VM of that name is refused.

Examples:
  sandbar reset web                                  # clean rebuild, same settings
  sandbar reset web --preserve-agents                # keep coding-agent state
  sandbar reset web --preserve-agents --preserve-project
  sandbar reset web --preserve ~/src/app --preserve ~/scratch/spike
  sandbar reset web --preserve-home                  # keep everything, rebuild the OS
  sandbar reset web --cpus 8 --memory 16GiB          # rebuild bigger
  sandbar reset web --with-pi                        # add an agent

Flags:
`)
		fs.PrintDefaults()
	}
	return fs
}

// resetParsed is runReset past its flag parsing: it resolves the VM, gates on
// it being sandbar-managed, builds the config, runs the reset and settles the
// bookkeeping. Split from runReset so the parse and the act read separately —
// the parse is where the "no --clone-url" decision lives, and the act is where
// everything talks to a real backend.
func resetParsed(fs *flag.FlagSet, o *resetOptions) error {
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("sandbar reset: need exactly one VM name")
	}
	name := fs.Arg(0)

	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })

	// Before any backend is contacted, so a bad token file fails fast.
	cloneToken, err := resolveCloneToken(o.values.cloneToken, o.cloneTokenFile, explicit["clone-token"], explicit["clone-token-file"])
	if err != nil {
		return fmt.Errorf("sandbar reset: %w", err)
	}
	o.values.cloneToken = cloneToken

	store := loadStore()
	reg, loadErr := registry.Load()
	if reg == nil {
		reg = registry.NewEmpty()
	}
	if loadErr != nil {
		fmt.Fprintln(os.Stderr, "warning:", loadErr)
	}

	// WHICH profile owns NAME is resolved the same way `sandbar shell NAME` resolves
	// it (marker first, then the registry, then a live listing) rather than
	// create's "the profile you last used": a reset acts on a VM that already
	// exists, so the VM decides, not a default.
	//
	// A resume is the exception: its VM is gone, so nothing on any profile can
	// say where it lived. The backup can — the failed reset recorded its profile
	// in the manifest — and an explicit --profile still wins over it.
	target, err := resumeProfile(store, o)
	if err == nil && target.ID == "" {
		target, err = resolveVMProfile(store, reg, name, o.profile)
	}
	if err != nil {
		if o.fromBackup != "" {
			return fmt.Errorf("sandbar reset: %w (with --from-backup the VM no longer exists, so name its connection profile with --profile)", err)
		}
		return fmt.Errorf("sandbar reset: %w", err)
	}
	p, scope, err := resetProviderFor(target)
	if err != nil {
		return fmt.Errorf("sandbar reset: %w", err)
	}
	if err := p.Preflight(); err != nil {
		return err
	}
	warnAdvisories(os.Stderr, p)

	// Reconcile against the live listing first, exactly as `sandbar create` does, so
	// a VM deleted outside sandbar is not still treated as managed (and resettable).
	live, err := p.List()
	if err != nil {
		return fmt.Errorf("list existing instances: %w", err)
	}
	if _, err := manage.Reconcile(reg, live, scope); err != nil {
		fmt.Fprintln(os.Stderr, "warning: could not update managed index:", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	provenancer, _ := p.(provider.Provenancer)
	manage.AdoptOnce(ctx, reg.ManagedInScope(scope), live, scope, provenancer)

	opts := provision.ResetOptions{
		PreserveAgents:  o.preserveAgents,
		PreserveProject: o.preserveProject,
		PreserveHome:    o.preserveHome,
		PreservePaths:   o.preservePaths,
	}

	var cfg vm.CreateConfig
	if o.fromBackup != "" {
		// Finishing a failed reset: the VM is gone by definition, so the
		// managed-VM gate below cannot apply (it would refuse every such VM) and
		// the recorded config has to come from the backup's own manifest.
		//
		// The one VM that may stand under the name is the replacement the failed
		// reset was building. It is removed — but only after every other check
		// has passed, and only when its marker carries this backup's RebuildID.
		own, oerr := manage.OwnRebuild(ctx, provenancer, o.fromBackup, name)
		if oerr != nil {
			fmt.Fprintln(os.Stderr, "warning:", oerr)
		}
		var replace bool
		cfg, opts, replace, err = resumeReset(reg, name, scope, o, explicit, p.HostUser(), live, own)
		if err != nil {
			return fmt.Errorf("sandbar reset: %w", err)
		}
		if replace {
			if err := manage.RemoveOwnRebuild(p, name, os.Stdout); err != nil {
				return fmt.Errorf("sandbar reset: %w", err)
			}
		}
	} else {
		cfg, err = resetConfigFor(ctx, reg, name, scope, provenancer, opts, explicit, o.values, p.HostUser(), os.Stderr)
		if err != nil {
			return fmt.Errorf("sandbar reset: %w", err)
		}
	}

	opts.Profile = provision.ProfileRef{ID: target.ID, Name: target.Name}
	if err := doReset(ctx, reg, p, cfg, scope, opts, os.Stdout, provenancer); err != nil {
		return err
	}
	// The host secrets, applied into the rebuilt guest — the step `sandbar create
	// --recreate` never took, which left a reset VM silently without the secrets
	// the old one had until someone started it from the TUI. See settleSecrets.
	settleSecrets(ctx, p, scope, cfg, os.Stdout)
	// A completed --from-backup resume is a finished reset too, so it runs the
	// same scripts.
	runLifecycle(ctx, p, cfg, target.Name, provision.LifecycleAfterReset, os.Stdout)
	return nil
}

// resetProviderFor is providerForProfile behind a package-level var, the seam
// pattern of listForProfile and guestSecretsApplier, so a test can drive the
// whole `sandbar reset` command, flags to follow-up steps, against a fake
// backend instead of a real Lima or Proxmox host.
var resetProviderFor = providerForProfile

// resumeProfile is the connection profile a `--from-backup` resume rebuilds on
// when the user did not name one: the profile the backup's manifest recorded.
// It returns the zero Profile — "resolve it the usual way" — for anything that
// is not a resume, when --profile was passed, or for a backup that recorded no
// profile (one made before manifests carried it). A recorded profile that no
// longer exists, or is disabled, is an error naming it, since rebuilding the
// VM on some other profile would not be "give me this VM back".
func resumeProfile(store *profiles.Store, o *resetOptions) (profiles.Profile, error) {
	if o.fromBackup == "" || o.profile != "" {
		return profiles.Profile{}, nil
	}
	m, ok, err := provision.ReadResetManifest(o.fromBackup)
	if err != nil || !ok || m.ProfileID == "" {
		// An unreadable manifest is reported, with its path, by resumeReset.
		return profiles.Profile{}, nil
	}
	p, found := store.Get(m.ProfileID)
	if !found {
		return profiles.Profile{}, fmt.Errorf("the backup in %s was taken on connection profile %q, which no longer exists; pass --profile to restore it somewhere else", o.fromBackup, m.ProfileName)
	}
	if !p.Enabled {
		return profiles.Profile{}, fmt.Errorf("the backup in %s was taken on connection profile %q, which is disabled; enable it, or pass --profile to restore it somewhere else", o.fromBackup, p.Name)
	}
	return p, nil
}

// resumeReset prepares `sandbar reset NAME --from-backup DIR`: it reads the
// backup's manifest, checks the request makes sense, and returns the config and
// options to hand to Reset. Everything it refuses, it refuses before any VM is
// built — or deleted.
//
// ownRebuild says whether the instance now called name, if there is one, is
// the half-built replacement this backup's reset created (manage.OwnRebuild).
// replace reports that such an instance is in the way and must be removed
// before the rebuild; any other live instance under the name is refused.
func resumeReset(reg *registry.Registry, name string, scope registry.Scope, o *resetOptions, explicit map[string]bool, hostUser string, live []vm.VM, ownRebuild bool) (cfg vm.CreateConfig, opts provision.ResetOptions, replace bool, err error) {
	var zero vm.CreateConfig
	if o.preserveAgents || o.preserveProject || o.preserveHome || len(o.preservePaths) > 0 {
		return zero, provision.ResetOptions{}, false, errors.New("--from-backup restores what the backup recorded; drop the --preserve flags")
	}
	for _, v := range live {
		if v.Name != name {
			continue
		}
		if !ownRebuild {
			return zero, provision.ResetOptions{}, false, fmt.Errorf("%q already exists, and nothing shows it is the half-built VM the failed reset left behind; delete it first if it is (--from-backup restores into a freshly built VM and never overwrites one it cannot prove is disposable)", name)
		}
		replace = true
	}
	_, m, legacy, err := provision.ResumeStage(o.fromBackup)
	if err != nil {
		return zero, provision.ResetOptions{}, false, err
	}
	if m.Config.Name != "" && m.Config.Name != name {
		return zero, provision.ResetOptions{}, false, fmt.Errorf("%s is the backup of %q, not %q", o.fromBackup, m.Config.Name, name)
	}

	// The index may still remember the VM (a failure before the next reconcile),
	// or may not; the manifest is the authority, the index the fallback for a
	// backup from before manifests.
	rec, found := m.Config, m.Config.Name != ""
	if !found {
		rec, found = reg.ConfigInScope(name, scope)
	}
	base := rec.BaseName
	if base == "" {
		base = vm.DefaultCreateConfig().BaseName
	}
	cfg, err = resetConfigFromRecord(rec, found, name, base, explicit, o.values, hostUser)
	if err != nil {
		return zero, provision.ResetOptions{}, false, err
	}
	if legacy {
		fmt.Fprintf(os.Stderr, "sandbar: %s predates backup manifests; rebuilding %s from its recorded settings (or defaults) and restoring the archive.\n", o.fromBackup, name)
	}
	return cfg, provision.ResetOptions{RestoreFrom: o.fromBackup, TemplateSource: m.TemplateSource}, replace, nil
}

// resetFlagValues is the raw flag surface resetConfigFor applies over a VM's
// recorded config. A struct rather than fifteen parameters, and separate from
// the `explicit` set because an empty string is a legitimate value for some of
// these (clearing --docker-proxy-host) — what decides is whether the flag was
// PASSED, not whether it is empty.
type resetFlagValues struct {
	disableStartAtBoot                      bool
	startAtBoot                             string
	cpus, hostname, user, gitName, gitEmail string
	memory, disk, locale, timezone, domain  string
	dockerProxy, cloneToken                 string
	withClaude, withCodex                   bool
	withOpenCode, withPi                    bool
}

// resetConfigFor builds the config a reset rebuilds NAME from: the VM's own
// recorded settings, with any flag the user actually passed applied on top.
//
// The recorded config is the SOURCE, not a fallback, and that is the whole
// contract of the verb — the same one `sandbar create --recreate` was fixed to
// honour and the TUI's reset form has always had: `sandbar reset web` means "give
// me this VM back", never "give me a default VM with this name".
//
// It is also the managed-VM gate. The record comes from manage.Recorded, so a
// VM managed only by its provenance marker (created by another controller on a
// shared profile, or whose index entry this machine lost) resets from the
// config its marker carries, exactly as one this machine created does.
//
// A VM with no recorded config anywhere (an index entry or adopted marker from
// before configs were recorded) still resets from defaults plus this host's
// identity, with a warning on warn, because refusing would leave the one
// entrypoint that can rebuild it unable to. Asking to preserve anything from
// such a VM is refused instead: see manage.RefuseUnrecordedPreserve.
func resetConfigFor(ctx context.Context, reg *registry.Registry, name string, scope registry.Scope, prov provider.Provenancer, opts provision.ResetOptions, explicit map[string]bool, flags resetFlagValues, hostUser string, warn io.Writer) (vm.CreateConfig, error) {
	rec, ok, markerErr := manage.Recorded(ctx, reg, name, scope, prov)
	if markerErr != nil {
		// Not a fallback to the index: it may know nothing of this VM, or an
		// older config than the marker, and the VM is about to be deleted.
		return vm.CreateConfig{}, fmt.Errorf("read %s's recorded configuration: %w", name, markerErr)
	}
	if !ok {
		return vm.CreateConfig{}, fmt.Errorf("%q is not a sandbar-managed VM — refused (a reset clones from a sandbar base image and would replace whatever instance it was pointed at)", name)
	}
	if err := manage.RefuseUnrecordedPreserve(name, rec.HasConfig, opts); err != nil {
		return vm.CreateConfig{}, err
	}
	if !rec.HasConfig {
		fmt.Fprintf(warn, "warning: %s has no recorded configuration; rebuilding it from defaults, with no project clone.\n", name)
	}
	return resetConfigFromRecord(rec.Config, rec.HasConfig, name, rec.Base, explicit, flags, hostUser)
}

// resetConfigFromRecord is resetConfigFor with the recorded config supplied by
// the caller, so a resume can use the one its backup carries instead of the
// managed index (which forgets a VM the moment it stops existing).
func resetConfigFromRecord(rec vm.CreateConfig, found bool, name, base string, explicit map[string]bool, flags resetFlagValues, hostUser string) (vm.CreateConfig, error) {
	cfg := vm.DefaultCreateConfig()
	cfg.Name = name

	if found && rec.Name != "" {
		// Reuse the create path's adoption table so the two commands cannot drift
		// on what "a flag you did not pass" means. It is keyed by FLAG NAME, and
		// this flag set uses create's names for every setting it shares.
		adoptRecordedConfig(&cfg, rec, explicit)
		// The base tool-set has no flags here: it is the VM's own recorded
		// selection, replayed exactly as the TUI's reset form replays it.
		// Requesting the full default set instead would mark the SHARED base
		// stale and re-converge tools the user opted out of.
		cfg.WithDDEV, cfg.WithGo, cfg.WithJava = rec.WithDDEV, rec.WithGo, rec.WithJava
		// Agents start from the recorded selection as well, copied through
		// AgentPtrs so a newly added agent cannot be skipped: DefaultCreateConfig
		// has every agent off, so one missed here is silently dropped by the
		// reset (OpenCode and Pi once were). Explicit --with-* flags apply below.
		recAgents := rec.AgentPtrs()
		for agent, selected := range cfg.AgentPtrs() {
			*selected = *recAgents[agent]
		}
	} else {
		// No record: default the identity from this host, mirroring the TUI's
		// openResetForm fallback for a pre-snapshot index entry.
		cfg.User = hostUser
		cfg.GitName = vm.HostGitConfig("user.name")
		cfg.GitEmail = vm.HostGitConfig("user.email")
		if zone, detected := vm.HostTimezone(); detected {
			cfg.Timezone = zone
		}
	}

	// The base comes from the provenance marker (or the registry), never a flag:
	// see runReset's flag-set comment.
	cfg.BaseName = base

	flagAgents := map[string]bool{
		"claude": flags.withClaude, "codex": flags.withCodex,
		"opencode": flags.withOpenCode, "pi": flags.withPi,
	}
	for agent, selected := range cfg.AgentPtrs() {
		if explicit["with-"+agent] {
			*selected = flagAgents[agent]
		}
	}
	mode, err := startAtBootFromFlags(explicit, flags.startAtBoot, flags.disableStartAtBoot)
	if err != nil {
		return cfg, err
	}
	if mode != "" {
		_ = cfg.SetStartAtBoot(mode) // validated by startAtBootFromFlags
	}
	if explicit["cpus"] {
		n, err := vm.ParseCPUs(flags.cpus)
		if err != nil {
			return cfg, err
		}
		cfg.CPUs = n
	}
	if explicit["hostname"] {
		cfg.Hostname = flags.hostname
	}
	if explicit["user"] {
		cfg.User = flags.user
	}
	if explicit["git-name"] {
		cfg.GitName = flags.gitName
	}
	if explicit["git-email"] {
		cfg.GitEmail = flags.gitEmail
	}
	if explicit["memory"] {
		cfg.Memory = flags.memory
	}
	if explicit["disk"] {
		cfg.Disk = flags.disk
	}
	if explicit["locale"] {
		cfg.Locale = flags.locale
	}
	if explicit["timezone"] {
		// TimezoneExplicit records that a HUMAN named this zone, which is what
		// makes an unknown one fatal in the guest rather than a warning.
		cfg.Timezone, cfg.TimezoneExplicit = flags.timezone, true
	}
	if explicit["domain"] {
		cfg.Domain = flags.domain
	}
	if explicit["docker-proxy-host"] {
		cfg.DockerProxyHost = flags.dockerProxy
	}
	cfg.CloneToken = flags.cloneToken

	// Fall back to the host's git identity when neither the record nor a flag
	// supplied one — a VM recorded before those fields existed would otherwise
	// fail Validate on a reset that changed nothing.
	if cfg.GitName == "" {
		cfg.GitName = vm.HostGitConfig("user.name")
	}
	if cfg.GitEmail == "" {
		cfg.GitEmail = vm.HostGitConfig("user.email")
	}
	// Lima names the guest account after whoever runs limactl, which for a
	// remote provider is the REMOTE host's user — hence the provider's HostUser
	// first, and only then this machine's. An empty user_name would override the
	// user role's own default and break the guest's user creation.
	if cfg.User == "" {
		cfg.User = hostUser
	}
	if cfg.User == "" {
		cfg.User = vm.HostUser()
	}

	if err := cfg.Validate(); err != nil {
		// Whose value was it? A config the user restated nothing of can only have
		// failed on what the index holds — a record written by an older sandbar, or
		// hand-edited — and the way out is to pass the settings. A config with a
		// flag in it most likely failed on THAT, so the bare error is the honest
		// one; blaming the record would send the user to fix a file that is fine
		// (`sandbar reset web --disk 10GiB` reported "web's recorded config is
		// unusable", about a disk size the user had just typed).
		if found && !anyExplicitSetting(explicit) {
			return cfg, fmt.Errorf("%s's recorded config is unusable (%w); pass the settings explicitly", name, err)
		}
		return cfg, err
	}
	return cfg, nil
}

// settingFlags are the flags that change the REBUILT VM's configuration, as
// opposed to how the reset itself runs (--preserve-*, --profile) or what it
// authenticates with (--clone-token). Only these can be responsible for a
// Validate failure.
var settingFlags = []string{
	"cpus", "hostname", "user", "git-name", "git-email",
	"memory", "disk", "locale", "timezone", "domain", "docker-proxy-host",
}

// anyExplicitSetting reports whether the user restated any of the VM's settings.
func anyExplicitSetting(explicit map[string]bool) bool {
	for _, f := range settingFlags {
		if explicit[f] {
			return true
		}
	}
	return false
}

// doReset runs the reset and then performs the SAME managed-registry and
// provenance bookkeeping a successful create does (manage.RecordSuccess), so a
// VM rebuilt headlessly stays managed, resettable, and visible to any other
// controller of the same host. Split from runReset so the gate-and-bookkeeping
// half is testable with a stub backend.
func doReset(ctx context.Context, reg *registry.Registry, p resetter, cfg vm.CreateConfig, scope registry.Scope, opts provision.ResetOptions, out io.Writer, provenancer ...provider.Provenancer) error {
	cloneCfg, err := resetCloneConfig(cfg, scope)
	if err != nil {
		return err
	}
	// manage.Reset, not p.Reset: a reset that loses its SSH connection waits for
	// it and finishes, rather than leaving a half-built VM behind (see
	// manage.Reset). The TUI goes through the same function.
	if err := manage.Reset(ctx, p, cloneCfg, opts, out, firstProvenancer(provenancer)); err != nil {
		return err
	}
	if err := manage.RecordSuccess(reg, cfg, scope, provenancer...); err != nil {
		fmt.Fprintln(out, "warning: VM ready, but recording it as managed failed:", err)
	}
	return nil
}

// reorderFlags moves flag tokens (and the values of flags that take one) ahead
// of the positional arguments, so `sandbar reset web --disk 200GiB` parses the
// same as `sandbar reset --disk 200GiB web`. flag.FlagSet stops parsing at the
// first non-flag token, which would otherwise make the natural spelling —
// verb, then VM, then options — silently drop every flag after the name.
//
// Unlike shell.go's reorderShellFlags, which hard-codes its two flags, this
// asks the FlagSet itself which names it knows and which of them take a value
// (a bool flag consumes no following token), so a flag added to the set above
// needs no change here. An unrecognised flag stays where it is and reaches
// fs.Parse, which reports it exactly as it would have.
func reorderFlags(fs *flag.FlagSet, args []string) []string {
	// A bool flag consumes no following token ("--preserve-agents web" must
	// leave "web" a positional), so the two kinds have to be told apart. This is
	// the same rule flag.FlagSet applies internally, asked of the set itself
	// rather than restated as a list that would go stale.
	takesValue := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			return
		}
		takesValue[f.Name] = true
	})

	var flagArgs, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			// The end-of-flags marker: everything from here on is positional by
			// definition, in the order it was given.
			positional = append(positional, args[i:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			positional = append(positional, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		inline := false
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name, inline = name[:eq], true
		}
		if name != "h" && name != "help" && fs.Lookup(name) == nil {
			// Unknown: leave it where it is so fs.Parse reports it exactly as it
			// would have, rather than swallowing a typo into the flag block.
			positional = append(positional, a)
			continue
		}
		flagArgs = append(flagArgs, a)
		if takesValue[name] && !inline && i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	return append(flagArgs, positional...)
}

// firstProvenancer is doReset's optional trailing provenancer, or nil.
func firstProvenancer(ps []provider.Provenancer) provider.Provenancer {
	if len(ps) == 0 {
		return nil
	}
	return ps[0]
}
