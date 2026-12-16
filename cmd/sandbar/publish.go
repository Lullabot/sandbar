package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/lullabot/sandbar/internal/drupalorg"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// collector is the narrow surface runPublish needs to gather a change set
// off a targeted guest checkout: what the checkout's own origin remote
// identifies (drupalorg.TargetFromRemoteURL — always the module, plus the
// issue when that remote is an issue fork) and the commits not yet on the
// fork, parsed into task 1's payload type. Narrow and consumer-declared,
// mirroring land.go's ghActions/vmRunningChecker, so doPublish's decision
// logic (decline, non-TTY refusal, reporting) is testable with a fake that
// returns canned values — no VM, no guest, no network. providerCollector
// (below) is the only production implementation.
type collector interface {
	// ResolveTarget reads what the checkout's own origin remote identifies
	// and which ref its branch tracks. It is split from Collect because the
	// change set can no longer be gathered without first knowing the
	// canonical parent project: collection excludes that project's base
	// branch as well as the fork branch (see drupalorg.BuildCollectCommand),
	// and the parent is only known once this target has been resolved to a
	// Destination. The two guest reads therefore now bracket an anonymous
	// drupal.org read rather than running back to back.
	ResolveTarget(ctx context.Context, v vm.VM, path string) (target drupalorg.RemoteTarget, forkBase string, err error)
	// Collect gathers the commits to publish: those reachable from the
	// checkout's HEAD but from neither forkBase (what the fork branch
	// already holds) nor projectBase (the canonical project's base-branch
	// tip). It refuses the whole change set — with *drupalorg.MergeCommitsError
	// — when that range contains a merge commit.
	Collect(ctx context.Context, v vm.VM, path, forkBase, projectBase string) (drupalorg.ChangeSet, error)
	// Fetch refreshes the checkout's view of the fork branch just published
	// to and reports how the two compare. It writes nothing in the guest —
	// no branch moves, no file changes — which is what makes it safe to run
	// after every publish without asking.
	Fetch(ctx context.Context, v vm.VM, path, branch string) (drupalorg.SyncStatus, error)
	// Adopt resets the checkout's branch onto the fork's published commits.
	// This is the one guest WRITE publication performs, and doPublish offers
	// it only on an explicit yes to a SyncStatus that reported CanAdopt.
	Adopt(ctx context.Context, v vm.VM, path, branch string) error
}

// destPublisher is the narrow internal/drupalorg surface runPublish needs on
// the drupal.org side: resolving where a change set lands (an anonymous
// read plus task 4's issue/-namespace guard) and then publishing it there
// (the one call that ever attaches the account PAT). Narrow and
// consumer-declared for the same reason collector is — see its doc comment
// — so a test can exercise the decline path, the non-TTY refusal, and the
// partial-failure report without a real git.drupalcode.org call or a real
// PAT. liveDestPublisher (below), wrapping a *drupalorg.Client and a
// *drupalorg.Publisher, is the only production implementation.
//
// This file holds no publication logic of its own: every method here is a
// thin call into internal/drupalorg (task 3's Client, task 4's Destination
// guard, task 5's Publisher) — resolution, the guard, the payload, the
// client, and result formatting all live there, exactly as the plan
// requires.
type destPublisher interface {
	// ResolveDestination derives ForkPath(module, issue), fetches it
	// anonymously, and runs task 4's guard (drupalorg.NewDestination).
	// allowOutsideIssueNS is threaded straight through to it — see
	// NewDestination's doc comment for exactly what it permits.
	ResolveDestination(ctx context.Context, module string, issue int, allowOutsideIssueNS bool) (drupalorg.Destination, error)
	// ResolveBaseTip reads the tip of dest's canonical parent project's base
	// branch (drupalorg.Client.BranchTip), anonymously. It is what collection
	// excludes against, so that a branch which has that base branch in its
	// ancestry — back-merged or rebased — does not offer up the base
	// branch's own commits as this contributor's unpublished work.
	ResolveBaseTip(ctx context.Context, dest drupalorg.Destination) (string, error)
	// Publish replays cs onto dest — see drupalorg.Publisher.Publish.
	Publish(ctx context.Context, dest drupalorg.Destination, cs drupalorg.ChangeSet) (drupalorg.Result, error)
}

// runPublish implements the `sandbar publish NAME PATH [ISSUE]` subcommand: the
// headless entry point that resolves a destination, collects the change set
// from a guest checkout, shows the confirmation, requires an explicit human
// yes, publishes, and prints the result.
//
// ISSUE is optional because a checkout cloned from its issue fork already
// names the issue in its own origin remote ("issue/<module>-<nid>"), which
// doPublish reads back through drupalorg.TargetFromRemoteURL. Given
// explicitly it wins, which is the escape hatch for the checkout whose remote
// is the canonical project — or the one whose fork is not the issue the work
// belongs to.
//
// Mirrors runLand's shape closely: flag parsing and reordering, the store/
// registry/provider resolution dance, requireRunningVM for the same clear
// refusal on an unknown or non-running VM (land.go's phrasing, reused
// verbatim rather than invented a second time for the same fact), and a
// signal.NotifyContext so a ctrl-C cancels a sweep or an API call cleanly
// instead of leaving an orphaned child.
func runPublish(args []string) error {
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	profileFlag := fs.String("profile", "", "Connection profile NAME lives on (only needed when NAME exists under more than one enabled profile)")
	yesFlag := fs.Bool("yes", false, "Confirm publication non-interactively — the non-interactive form of the human confirmation this command otherwise asks for on a terminal. Pass it only after you have reviewed the printed confirmation yourself; it is never read from an environment variable, and it requires an explicit ISSUE.")
	allowOutsideNSFlag := fs.Bool("allow-outside-issue-namespace", false, "Allow the commit destination to fall outside the issue/<module>-<issue> fork namespace — the only way past the destination guard, and the only way to publish straight to a canonical drupal.org project")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: sandbar publish NAME PATH [ISSUE] [--yes] [--allow-outside-issue-namespace] [--profile <name>]

Publish PATH's local commits (inside the VM named NAME) to the drupal.org
issue fork for issue ISSUE, using the workstation's own drupal.org token —
never a credential inside the VM. Prints the destination and every commit
and file that will change, then asks for confirmation before writing
anything; declining publishes nothing.

ISSUE may be omitted when PATH was cloned from its issue fork: such a
checkout's origin remote is "issue/<module>-<ISSUE>", which already names
the issue, so it is read from there. Give ISSUE explicitly to override that,
or when the checkout's remote is the canonical "project/<module>" repository
and so names no issue at all.

--yes requires ISSUE. Without it, the module and the issue would both come
from the checkout's remote, which anything in the VM can change, and nobody
would see the destination before the write.

The module always comes from the checkout's remote. When it differs from the
drupal.org project the VM was created for, the confirmation says so.

The named VM must already exist and be running (see 'sandbar' to list
instances, or 'sandbar create' to make one). If NAME is managed under more than
one connection profile, --profile picks which one to act on.
`)
	}
	if err := fs.Parse(reorderPublishFlags(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // usage was already printed; -h/--help is not a failure
		}
		return err // flag package already printed usage
	}
	if fs.NArg() < 2 || fs.NArg() > 3 {
		fs.Usage()
		return errors.New("sandbar publish: need a VM NAME and a checkout PATH, and optionally an ISSUE number")
	}
	name := fs.Arg(0)
	path := fs.Arg(1)
	// 0 means "not given": doPublish reads the issue out of the checkout's
	// own remote in that case, and refuses only if that cannot answer either.
	// A supplied ISSUE is still validated here, at the argv boundary, so a
	// typo is refused before a VM is resolved or a guest is touched.
	issue := 0
	if fs.NArg() == 3 {
		n, convErr := strconv.Atoi(fs.Arg(2))
		if convErr != nil || n <= 0 {
			return fmt.Errorf("sandbar publish: invalid ISSUE %q: must be a positive integer", fs.Arg(2))
		}
		issue = n
	}
	// Refused here, at the argv boundary, before a VM is resolved or a guest
	// is read: doPublish applies the same rule, but there is no reason to
	// touch anything first.
	if err := requireIssueForYes(issue, *yesFlag); err != nil {
		return err
	}

	// Publication cannot complete without explicit human confirmation, and
	// that gate is meaningless if a PAT never existed to publish with. So
	// the very first thing this command does — before touching the VM, the
	// guest checkout, or drupal.org at all — is check for one, and report
	// "publication is unavailable" up front rather than letting an absent
	// PAT surface as a confusing failure in the middle of a collection run
	// or, worse, mid-replay after some commits already landed.
	if _, err := drupalorg.LoadToken(); err != nil {
		if errors.Is(err, drupalorg.ErrNoToken) {
			return fmt.Errorf("sandbar publish: publication is unavailable: %w", err)
		}
		return fmt.Errorf("sandbar publish: %w", err)
	}

	store := loadStore()
	reg, loadErr := registry.Load()
	if reg == nil {
		reg = registry.NewEmpty()
	}
	if loadErr != nil {
		fmt.Fprintln(os.Stderr, "warning:", loadErr)
	}

	target, err := resolveVMProfile(store, reg, name, *profileFlag)
	if err != nil {
		return fmt.Errorf("sandbar publish: %w", err)
	}
	p, scope, err := providerForProfile(target)
	if err != nil {
		return fmt.Errorf("sandbar publish: %w", err)
	}
	if err := p.Preflight(); err != nil {
		return err
	}
	v, err := requireRunningVM(p, name)
	if err != nil {
		return rewordRequireRunningVMError(err)
	}

	// A ctrl-C during collection or a drupal.org call should cancel it
	// cleanly rather than leaving an orphaned guest process or an
	// in-flight HTTP request, mirroring land.go/create.go's own
	// signal.NotifyContext use around their long-running work.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dp, err := newLiveDestPublisher()
	if err != nil {
		return fmt.Errorf("sandbar publish: %w", err)
	}

	recorded := recordedCloneURL(ctx, reg, scope, p, name)
	return doPublish(ctx, os.Stdout, os.Stdin, isTerminal(os.Stdin), providerCollector{p: p}, dp, v, path, issue, recorded, *yesFlag, *allowOutsideNSFlag)
}

// requireIssueForYes refuses --yes when ISSUE was not given. Without ISSUE,
// both the module and the issue come from the checkout's origin remote,
// which is read inside the guest and which anything running there can
// rewrite; --yes would then let the guest alone choose where the host writes
// with the account-wide token, with nobody looking at the confirmation. A
// typed ISSUE is a host-side fact: the fork it names is issue/<module>-<ISSUE>,
// so a rewritten remote can no longer point the write at an arbitrary fork.
func requireIssueForYes(issue int, yes bool) error {
	if yes && issue <= 0 {
		return errors.New("sandbar publish: refusing --yes without an ISSUE: the destination would be read entirely from the checkout's remote, which the guest can change, and nobody would see it before publishing; pass the ISSUE number explicitly (sandbar publish NAME PATH ISSUE --yes), or run without --yes and review the confirmation")
	}
	return nil
}

// recordedCloneURL is the clone URL the host recorded for name when it
// created it: the managed index first, then the provenance marker (which a VM
// created by another controller carries without an index entry here). It is
// used only for the confirmation's module-mismatch warning, so any failure to
// read it means "nothing recorded" — no warning — rather than an error.
func recordedCloneURL(ctx context.Context, reg *registry.Registry, scope registry.Scope, p provider.Provider, name string) string {
	return recordedProject(ctx, reg, scope, p, name).CloneURL
}

// recordedProject is the recorded config that names a clone URL for the VM, from
// the same two host-side sources, or the zero value. `sandbar land` reads the
// project's GitHub Enterprise host from it.
func recordedProject(ctx context.Context, reg *registry.Registry, scope registry.Scope, p provider.Provider, name string) vm.CreateConfig {
	if cfg, ok := reg.ConfigInScope(name, scope); ok && cfg.CloneURL != "" {
		return cfg
	}
	if pv, ok := p.(provider.Provenancer); ok {
		if marker, found, err := pv.ProvenanceOf(ctx, name); err == nil && found {
			return marker.Config
		}
	}
	return vm.CreateConfig{}
}

// rewordRequireRunningVMError re-prefixes a requireRunningVM error (land.go)
// for this command. requireRunningVM's DECISIONS (unknown vs. not-running)
// and their wording are reused verbatim rather than invented a second time
// for the same fact — see runPublish's doc comment — but its error text is
// hardcoded with land.go's own "sandbar land:" prefix (it is land.go's
// helper, after all), which would otherwise misreport this command's own
// name. Only that prefix is swapped, via CutPrefix rather than a bare
// TrimPrefix, so a future edit to land.go's wording that drops the prefix
// is not silently double-prefixed here — it fails loudly (falls back to
// wrapping the whole original message) instead of guessing.
func rewordRequireRunningVMError(err error) error {
	rest, ok := strings.CutPrefix(err.Error(), "sandbar land: ")
	if !ok {
		return fmt.Errorf("sandbar publish: %w", err)
	}
	return fmt.Errorf("sandbar publish: %s", rest)
}

// reorderPublishFlags moves every recognised flag token (and, for --profile,
// its value) ahead of the positional arguments, so "sandbar publish NAME PATH
// ISSUE --yes" parses the same as "sandbar publish --yes NAME PATH ISSUE" under
// flag.FlagSet, which otherwise stops parsing flags at the first non-flag
// token. Mirrors land.go's reorderLandFlags, extended with this command's
// own boolean flags. Anything else is left positional so an unrecognised
// flag still reaches fs.Parse and produces its normal error.
func reorderPublishFlags(args []string) []string {
	var flagArgs, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help" || a == "-help":
			flagArgs = append(flagArgs, a)
		case a == "--yes" || a == "-yes":
			flagArgs = append(flagArgs, a)
		case a == "--allow-outside-issue-namespace" || a == "-allow-outside-issue-namespace":
			flagArgs = append(flagArgs, a)
		case a == "--profile" || a == "-profile":
			flagArgs = append(flagArgs, a)
			if i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		case strings.HasPrefix(a, "--profile=") || strings.HasPrefix(a, "-profile="):
			flagArgs = append(flagArgs, a)
		default:
			positional = append(positional, a)
		}
	}
	return append(flagArgs, positional...)
}

// doPublish is runPublish's testable core: given already-resolved
// collaborators (coll, dp) and a running VM, it collects the change set,
// resolves the destination, prints the confirmation, gates on an explicit
// human act, publishes, and reports the result — in that order, and no
// step is skipped or reordered by a flag. Everything above this in
// runPublish (flag parsing, VM resolution, drupal.org client construction)
// needs a real VM or a real PAT and so cannot be unit-tested; every
// interesting decision is pulled down into this function instead, driven
// entirely by fakes in publish_test.go — mirroring land.go's
// landPR/landWeb/listCheckouts split.
// issue is the number given on the command line, or 0 when it was omitted;
// in that case it is read from the checkout's own origin remote, which names
// the issue whenever the checkout was cloned from that issue's fork. An
// explicit ISSUE always wins over the derived one — the remote is a good
// default, not an override of what the operator actually asked for — and the
// derived value is announced when it is used, because a destination nobody
// typed must still be a destination they can see before the confirmation
// asks them to accept it.
//
// recordedCloneURL is the clone URL the host recorded for v at creation, or
// "". It never chooses the destination; it only lets the confirmation warn
// when the destination's module differs from it (see
// drupalorg.Destination.WithRecordedCloneURL).
func doPublish(ctx context.Context, stdout io.Writer, stdin io.Reader, tty bool, coll collector, dp destPublisher, v vm.VM, path string, issue int, recordedCloneURL string, yes, allowOutsideNS bool) error {
	// First, before the guest is read or drupal.org is asked anything.
	// runPublish has already refused this at the argv boundary; this keeps
	// the rule with the function every caller goes through.
	if err := requireIssueForYes(issue, yes); err != nil {
		return err
	}

	// Resolution now runs BEFORE collection, which is a reordering rather
	// than a reshuffle: collection excludes the canonical project's base
	// branch as well as the fork branch, and the canonical project is only
	// known once the fork has been resolved. The cost is that the cheap
	// local "is there anything to publish at all" answer no longer comes
	// first, so a checkout with nothing to publish now pays for one
	// anonymous drupal.org read before being told so. That is the right way
	// round: the alternative is collecting against the only base available
	// this early — the fork branch alone — which is precisely the range
	// that sweeps other contributors' commits in.
	target, forkBase, err := coll.ResolveTarget(ctx, v, path)
	if err != nil {
		return err
	}

	if issue <= 0 {
		if target.Issue <= 0 {
			return fmt.Errorf("sandbar publish: checkout %q's remote names the canonical project rather than an issue fork, so it cannot say which issue this work belongs to — pass the ISSUE number explicitly", path)
		}
		issue = target.Issue
		fmt.Fprintf(stdout, "sandbar publish: issue %d, read from this checkout's remote\n", issue)
	}

	dest, err := dp.ResolveDestination(ctx, target.Module, issue, allowOutsideNS)
	if err != nil {
		return err
	}
	dest = dest.WithRecordedCloneURL(recordedCloneURL)

	projectBase, err := dp.ResolveBaseTip(ctx, dest)
	if err != nil {
		return err
	}

	cs, err := coll.Collect(ctx, v, path, forkBase, projectBase)
	if err != nil {
		return err
	}
	if len(cs.Commits) == 0 {
		fmt.Fprintf(stdout, "sandbar publish: nothing to publish — no local commits beyond what %s already holds and what %s's %s branch already carries\n",
			dest.ForkPath, dest.ParentPath, dest.ParentBranch)
		return nil
	}

	// ONE buffered reader for every prompt this command asks, built here and
	// passed down. Two would silently break the second question: bufio reads
	// ahead, so a reader created for the publish prompt takes the adopt
	// prompt's answer into its buffer with it, and a second reader over the
	// same stdin then sees EOF and reads a "no" nobody typed.
	in := bufio.NewReader(stdin)

	// The confirmation is the one control standing between an agent's
	// output and a public, permanent write — see drupalorg.RenderConfirmation
	// and the package doc comment on internal/drupalorg/confirm.go. It is
	// printed here, never re-rendered or summarised: this file holds no
	// publication logic, and that includes not deciding for itself what is
	// safe to omit from what the human is asked to approve.
	fmt.Fprint(stdout, drupalorg.RenderConfirmation(cs, dest))

	confirmed, err := confirmPublish(stdout, in, tty, yes)
	if err != nil {
		return err
	}
	if !confirmed {
		// A decline publishes nothing and is not an error: see the plan's
		// "Destination selection and confirmation" section and this
		// command's own acceptance criteria.
		fmt.Fprintln(stdout, "sandbar publish: declined — nothing was published")
		return nil
	}

	res, pubErr := dp.Publish(ctx, dest, cs)
	// Reported whether or not Publish returned an error: a partial run
	// (some commits landed, one failed, the rest never attempted) is a
	// first-class outcome per Result's own doc comment in publish.go, not
	// an error path that forfeits the report.
	reportResult(stdout, res)
	if pubErr != nil {
		return fmt.Errorf("sandbar publish: %w", pubErr)
	}

	syncCheckout(ctx, stdout, in, tty, coll, v, path, dest.Branch)
	return nil
}

// syncCheckout closes the loop a replay opens. Publication creates NEW
// commits on the fork rather than pushing the local ones, so the moment it
// succeeds the checkout's remote-tracking ref is stale and its history has
// no commit in common with what is now public. It fetches so the developer
// can see and diff what actually landed, and — when the two hold identical
// content and nothing is uncommitted — offers to adopt the published
// commits.
//
// EVERY failure here is reported and swallowed. The publish has already
// succeeded and is unrevocable by the time this runs; turning a fetch
// timeout into a non-zero exit would report a successful publish as a failed
// command, which is worse than a stale ref. For the same reason it is called
// for its effects and returns nothing.
//
// The offer is never taken by --yes. That flag confirms the PUBLISH — the
// thing the printed confirmation described — and a `git reset --hard` in a
// working tree is not that. Without a terminal to ask, this reports the
// divergence and the command to run, and changes nothing.
func syncCheckout(ctx context.Context, stdout io.Writer, stdin *bufio.Reader, tty bool, coll collector, v vm.VM, path, branch string) {
	status, err := coll.Fetch(ctx, v, path, branch)
	if err != nil {
		fmt.Fprintf(stdout, "warning: could not refresh %q against the fork: %v\n", path, err)
		return
	}

	fmt.Fprintf(stdout, "\n%s\n", status.Summary())
	if !status.Diverged() {
		return
	}
	fmt.Fprintf(stdout, "  published: %s\n  local:     %s\n", status.Fork, status.Local)

	if !status.CanAdopt() {
		// Named explicitly rather than left as silence: the reason the offer
		// is absent is the actionable part, and it differs (real local
		// changes vs. uncommitted work) in ways that need different fixes.
		fmt.Fprintln(stdout, "not offering to adopt the published commits — see the message above.")
		return
	}
	if !tty {
		fmt.Fprintf(stdout, "to adopt the published commits in the guest: git fetch && git reset --hard %s\n", status.Fork)
		return
	}

	fmt.Fprint(stdout, "Reset this checkout onto the published commits? [y/N] ")
	line, _ := stdin.ReadString('\n')
	if answer := strings.ToLower(strings.TrimSpace(line)); answer != "y" && answer != "yes" {
		fmt.Fprintln(stdout, "left as is — the checkout keeps its own commits.")
		return
	}
	if err := coll.Adopt(ctx, v, path, branch); err != nil {
		fmt.Fprintf(stdout, "warning: could not adopt the published commits: %v\n", err)
		return
	}
	fmt.Fprintf(stdout, "adopted: %s is now at %s\n", path, status.Fork)
}

// confirmPublish decides whether to proceed, and is the ONLY piece of
// doPublish that reads a real terminal — taking stdin/tty/yes as parameters
// (rather than reaching for os.Stdin and isTerminal itself) is what makes
// the decline path and the non-TTY refusal testable with a canned
// io.Reader, mirroring land.go's confirmOpenPrompt/isTerminal split.
//
// yes is the ONLY sanctioned non-interactive route: someone typing --yes is
// a deliberate human act, unlike a bare pipe. It is never satisfied by an
// environment variable — the flag is the whole contract. Without it, a
// non-TTY stdin refuses outright rather than publishing silently: a pipe is
// not a human, and this command must never default to publishing.
func confirmPublish(stdout io.Writer, stdin *bufio.Reader, tty, yes bool) (bool, error) {
	if yes {
		return true, nil
	}
	if !tty {
		return false, errors.New("sandbar publish: refusing to publish: stdin is not a terminal, so there is no human to confirm this; re-run with --yes after reviewing the confirmation above, or run this from an interactive terminal")
	}
	fmt.Fprint(stdout, "Publish the above to drupal.org? [y/N] ")
	line, _ := stdin.ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes", nil
}

// reportResult prints res.Commits in change-set order — one line per
// commit, naming its status and, when it has one, its SHA on the fork — and
// then the merge request and any warnings. It formats fields Publish
// already computed; nothing here re-derives a commit's status or recomputes
// which one failed (that is res.FirstFailure(), read directly), matching
// the acceptance criterion that the report is "printed from task 5's Result
// rather than re-derived".
//
// Publish (internal/drupalorg/publish.go) has no incremental progress
// callback — it is one blocking call that returns a complete Result — so
// there is no way to print a commit's line as it actually lands without
// adding one to that package, which is out of this file's scope (no
// publication logic here). This is therefore the closest a CLI-only change
// can get to "progress streamed per commit": one line per commit, printed
// in order, immediately after the call returns, rather than a single
// collapsed summary.
func reportResult(w io.Writer, res drupalorg.Result) {
	if len(res.Commits) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "COMMIT\tSTATUS\tSHA")
	for _, c := range res.Commits {
		sha := c.SHA
		if sha == "" {
			sha = "-"
		}
		fmt.Fprintf(tw, "%d/%d %s\t%s\t%s\n", c.Index+1, len(res.Commits), c.Subject, c.Status, sha)
	}
	_ = tw.Flush()

	if first := res.FirstFailure(); first != nil {
		fmt.Fprintf(w, "first failure: commit %d/%d (%s): %v\n", first.Index+1, len(res.Commits), first.Subject, first.Err)
	}
	if res.MergeRequest != nil {
		verb := "already open"
		if res.MergeRequestOpened {
			verb = "opened"
		}
		fmt.Fprintf(w, "merge request %s: %s\n", verb, res.MergeRequest.WebURL)
	}
	for _, warn := range res.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
}

// liveDestPublisher is destPublisher's only production implementation: it
// wraps a credential-free *drupalorg.Client for the anonymous fork lookup
// task 4's guard needs, and a *drupalorg.Publisher for the one call that
// ever attaches the account PAT. Those stay two different fields (rather
// than one type) because that split is NewPublisher's own contract — see
// its doc comment in publish.go — and this type does not second-guess it.
type liveDestPublisher struct {
	client *drupalorg.Client
	pub    *drupalorg.Publisher
}

// newLiveDestPublisher builds the real destPublisher: a Client pointed at
// git.drupalcode.org's default API root, and a Publisher over it. No PAT is
// read here — NewPublisher loads it lazily, at the moment of the first
// authenticated call (see its doc comment) — and no network call is made
// either; Config{} only decides which base URL to parse.
func newLiveDestPublisher() (*liveDestPublisher, error) {
	client, err := drupalorg.New(drupalorg.Config{})
	if err != nil {
		return nil, err
	}
	return &liveDestPublisher{client: client, pub: drupalorg.NewPublisher(client)}, nil
}

// ResolveDestination derives the canonical issue-fork path for module and
// issue, fetches it anonymously, and hands both to drupalorg.NewDestination
// — task 4's guard — which is the only place a Destination is ever built.
// allowOutsideIssueNS passes straight through to it.
//
// It then looks up the issue's own drupal.org title to name the merge
// request with. That read is anonymous, separately bounded, and allowed to
// come back empty — see drupalorg.LookupIssueTitle — so a publish is never
// failed or delayed for want of a better title than the branch name.
func (l *liveDestPublisher) ResolveDestination(ctx context.Context, module string, issue int, allowOutsideIssueNS bool) (drupalorg.Destination, error) {
	forkPath, err := drupalorg.ForkPath(module, issue)
	if err != nil {
		return drupalorg.Destination{}, fmt.Errorf("sandbar publish: %w", err)
	}
	fork, err := l.client.Project(ctx, forkPath)
	if err != nil {
		if drupalorg.IsNotFound(err) {
			return drupalorg.Destination{}, fmt.Errorf("sandbar publish: no issue fork at %q — create one from the issue page on drupal.org first: %w", forkPath, err)
		}
		return drupalorg.Destination{}, fmt.Errorf("sandbar publish: resolving fork %q: %w", forkPath, err)
	}
	dest, err := drupalorg.NewDestination(module, issue, forkPath, fork, allowOutsideIssueNS)
	if err != nil {
		return drupalorg.Destination{}, fmt.Errorf("sandbar publish: %w", err)
	}
	return dest.WithMergeRequestTitle(drupalorg.LookupIssueTitle(ctx, l.client, module, issue)), nil
}

// ResolveBaseTip reads the canonical parent's base-branch tip anonymously,
// through the same credential-free Client the fork lookup uses.
//
// An absent ParentBranch is refused rather than worked around. It is the one
// Destination field NewDestination deliberately does not require — a replay
// onto the fork does not need a merge request to exist — but collection now
// does need it, and the two plausible fallbacks are both worse than
// stopping: excluding nothing republishes other contributors' commits, and
// excluding the FORK's copy of the base branch trusts a snapshot nothing
// syncs. Refusing names the gap instead of guessing past it.
func (l *liveDestPublisher) ResolveBaseTip(ctx context.Context, dest drupalorg.Destination) (string, error) {
	if dest.ParentBranch == "" {
		return "", fmt.Errorf("sandbar publish: %s reports no default branch, so there is no canonical base branch to collect against; publication cannot tell your commits apart from the base branch's own", dest.ParentPath)
	}
	tip, err := l.client.BranchTip(ctx, dest.ParentPath, dest.ParentBranch)
	if err != nil {
		return "", fmt.Errorf("sandbar publish: reading %s's %s branch: %w", dest.ParentPath, dest.ParentBranch, err)
	}
	return tip, nil
}

// Publish delegates to the wrapped *drupalorg.Publisher — see its doc
// comment in publish.go. No logic of its own.
func (l *liveDestPublisher) Publish(ctx context.Context, dest drupalorg.Destination, cs drupalorg.ChangeSet) (drupalorg.Result, error) {
	return l.pub.Publish(ctx, dest, cs)
}

// The two guest reads this command performs — the checkout's remote URL and
// upstream ref, then its change set — come from internal/drupalorg's
// BuildRemoteInfoCommand/ParseRemoteInfo and BuildCollectCommand/ParseCollect,
// and what the remote URL then MEANS is decided by that package's
// TargetFromRemoteURL, shared with the TUI for the same reason,
// executed by provider.RunCaptured. They lived as private copies here and in
// internal/ui/landing.go until the two had already drifted in their error
// text; the plan requires resolution logic to live once, so the two surfaces
// cannot derive a destination differently.

type providerCollector struct {
	p provider.Provider
}

// Collect resolves what path's origin remote identifies (its module, and its
// issue when that remote is an issue fork) along with the upstream ref, then
// runs and parses drupalorg.BuildCollectCommand/ParseCollect against that ref
// — the guest-side collector and host-side parser task 6 already built. No
// logic beyond wiring those two calls to path's actual origin and upstream
// lives here; deciding whether the derived issue is the one actually used is
// doPublish's, not this collector's.
func (c providerCollector) ResolveTarget(ctx context.Context, v vm.VM, path string) (drupalorg.RemoteTarget, string, error) {
	out, err := provider.RunCaptured(ctx, c.p, v, path, drupalorg.BuildRemoteInfoCommand())
	if err != nil {
		return drupalorg.RemoteTarget{}, "", fmt.Errorf("sandbar publish: resolving %q's remote and upstream branch: %w", path, err)
	}
	remoteURL, upstream, err := drupalorg.ParseRemoteInfo(out)
	if err != nil {
		return drupalorg.RemoteTarget{}, "", err
	}

	target, err := drupalorg.TargetFromRemoteURL(remoteURL)
	if err != nil {
		return drupalorg.RemoteTarget{}, "", fmt.Errorf("sandbar publish: checkout %q: %w", path, err)
	}
	return target, upstream, nil
}

func (c providerCollector) Collect(ctx context.Context, v vm.VM, path, forkBase, projectBase string) (drupalorg.ChangeSet, error) {
	script, err := drupalorg.BuildCollectCommand(forkBase, projectBase)
	if err != nil {
		return drupalorg.ChangeSet{}, fmt.Errorf("sandbar publish: %w", err)
	}
	collected, err := provider.RunCaptured(ctx, c.p, v, path, script)
	if err != nil {
		return drupalorg.ChangeSet{}, fmt.Errorf("sandbar publish: collecting changes from %q: %w", path, err)
	}
	cs, err := drupalorg.ParseCollect(string(collected))
	if err != nil {
		return drupalorg.ChangeSet{}, fmt.Errorf("sandbar publish: %w", err)
	}
	return cs, nil
}

// Fetch refreshes path's view of the fork branch and parses the comparison.
// Like Collect it only wires drupalorg's builder and parser to the provider's
// exec path; the comparison itself is decided in drupalorg, once, so both
// surfaces read the same state the same way.
func (c providerCollector) Fetch(ctx context.Context, v vm.VM, path, branch string) (drupalorg.SyncStatus, error) {
	script, err := drupalorg.BuildFetchCommand(branch)
	if err != nil {
		return drupalorg.SyncStatus{}, err
	}
	out, err := provider.RunCaptured(ctx, c.p, v, path, script)
	if err != nil {
		return drupalorg.SyncStatus{}, fmt.Errorf("fetching %q in %q: %w", branch, path, err)
	}
	return drupalorg.ParseSyncStatus(out)
}

// Adopt resets path's branch onto the fork's published commits. The script it
// runs re-checks in the guest that the tree is clean and the content still
// matches before it touches anything — see BuildResetCommand.
func (c providerCollector) Adopt(ctx context.Context, v vm.VM, path, branch string) error {
	script, err := drupalorg.BuildResetCommand(branch)
	if err != nil {
		return err
	}
	if _, err := provider.RunCaptured(ctx, c.p, v, path, script); err != nil {
		return fmt.Errorf("adopting %q in %q: %w", branch, path, err)
	}
	return nil
}

// run executes expr against path inside v via Provider.RunArgv, capturing
// stdout. Unlike internal/ui/landing.go's use of RunArgv (tea.ExecProcess,
// the caller's real TTY attached, for a `git commit` that opens an editor),
// neither guest script this collector runs needs one — both only read git
// objects and print — so a plain exec.CommandContext with stdout captured
// is enough, and it is what makes the output parseable at all.
