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
	"text/tabwriter"

	"github.com/lullabot/sandbar/internal/checkouts"
	"github.com/lullabot/sandbar/internal/guesttext"
	"github.com/lullabot/sandbar/internal/landgh"
	"github.com/lullabot/sandbar/internal/landreview"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// ghActions is the narrow landgh surface runLand needs: gh-availability
// detection, the authoritative PR-state lookup, one-shot draft-PR creation,
// and the browser opener. *landgh.Client satisfies it directly (its methods
// match exactly); narrowing to an interface here — rather than depending on
// the concrete *landgh.Client — is what lets landPR/landWeb/listCheckouts be
// tested with a fake that records calls and returns canned PR/error values,
// with no real gh binary or browser spawned (mirroring landgh's own
// Runner/Opener injection one level up).
//
// landgh.CompareURL and landgh.PRURL are deliberately NOT part of this
// interface: they are pure, deterministic string-building functions (no I/O),
// so callers below call them directly even in tests.
type ghActions interface {
	Availability(ctx context.Context, host string) landgh.Availability
	PRState(ctx context.Context, repo landgh.Repo, branch string) (*landgh.PR, error)
	CreateDraftPR(ctx context.Context, repo landgh.Repo, branch string) (*landgh.PR, error)
	OpenInBrowser(ctx context.Context, target string) error
}

// vmRunningChecker is the narrow provider surface runLand needs to confirm
// the target VM exists and is running before doing anything else — a sweep
// (checkouts.BuildSweepCommand) needs a live guest to run against, matching
// the pane's own running-VM gating. Narrower than shell.go's vmGetter (no
// AttachArgv): land never attaches an interactive session.
type vmRunningChecker interface {
	Get(name string) (vm.VM, error)
}

// requireRunningVM looks up name and returns a clear, actionable error for an
// unknown instance or one that is not Running, mirroring shellAttachArgv's
// same two refusals (shell.go) so the two CLI entrypoints read identically
// to a user, rather than drifting into two different phrasings for the same
// fact.
func requireRunningVM(g vmRunningChecker, name string) (vm.VM, error) {
	found, err := g.Get(name)
	if err != nil {
		if errors.Is(err, vm.ErrNotFound) {
			return vm.VM{}, fmt.Errorf("sandbar land: no VM named %q (run 'sandbar' to list instances)", name)
		}
		return vm.VM{}, fmt.Errorf("sandbar land: %w", err)
	}
	if found.Status != limaRunning {
		return vm.VM{}, fmt.Errorf("sandbar land: VM %q is not running (status: %s); start it first", name, found.Status)
	}
	return found, nil
}

// isTerminal reports whether f is connected to a real terminal rather than a
// pipe, file, or /dev/null redirect. It uses the stdlib os.ModeCharDevice bit
// on f's Stat() — the standard zero-dependency isatty check — rather than
// adding a terminal library: neither an existing isatty helper nor
// golang.org/x/term is present anywhere in this repo or go.mod (grepped
// before writing this), and charmbracelet/x/term is only an INDIRECT
// dependency of Bubble Tea, not something this package already imports
// directly. A package-level var (like fleet.go's newDefault/newRemoteLima
// seam) so tests can force both the TTY and pipe branch deterministically
// without a real terminal.
var isTerminal = func(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// confirmOpenPrompt asks the user, on the real terminal, whether to open a
// compare URL in the browser right now — the interactive half of the --pr
// gh-absent TTY branch. It is the ONLY piece of that path that touches a real
// terminal, so landPR takes it as an injected func() bool rather than reading
// stdin itself, keeping the branching logic testable with a canned
// true/false (see land_test.go).
func confirmOpenPrompt() bool {
	fmt.Print("Open in browser now? [y/N] ")
	var reply string
	_, _ = fmt.Scanln(&reply)
	reply = strings.ToLower(strings.TrimSpace(reply))
	return reply == "y" || reply == "yes"
}

// landUsage writes `sandbar land`'s help text to w. It is a function taking an
// io.Writer rather than an inline closure over fs.Output() so the help can be
// asserted in a test without capturing the process's real stderr — the same
// reason landPR takes its stdout as a parameter.
func landUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: sandbar land NAME [PATH] [--pr | --web | --review [--clean] [-- DIFF-ARGS...]] [--profile <name>]

List NAME's git checkouts and their branch/push/PR state, or act on one:

  sandbar land NAME                list checkouts + branch/push/PR state
  sandbar land NAME PATH --pr      open a one-shot draft PR for PATH's pushed branch
  sandbar land NAME PATH --web     open PATH's branch (or PR) in a browser
  sandbar land NAME PATH --review  review PATH's changes in a browser, served from the VM
  sandbar land NAME PATH --review --clean
                                the same, discarding any review already saved there
  sandbar land NAME PATH --review -- HEAD~2
                                review the range you name after -- instead of the
                                default (here, the working tree against HEAD~2)

--pr uses the workstation's own 'gh' (never the guest's token). Without gh
it prints the compare URL and, on a terminal, offers to open it; piped or
scripted, it exits non-zero with the URL on stderr so automation can react.
--web never needs gh: it opens a constructed GitHub URL, which redirects to
an existing PR for the branch on its own.

--pr and --web work for checkouts from github.com, and from the GitHub
Enterprise host of the repository URL NAME was created with.

--review needs no pushed branch, no remote and no gh at all: it runs a review
server inside the VM against PATH, opens it in a browser on this machine, and
blocks until you finish the review — which writes review.xml into PATH inside
the VM, where the agent can read it. Nothing leaves the VM. The review tool is
part of every base image; a base older than the tool itself picks it up on the
next 'sandbar create'.

Everything after -- is handed to the review server as its diff arguments, so
you choose what is reviewed: 'HEAD~2...HEAD' for just the last two commits,
'--staged' for only what is staged. Without it, sandbar picks the range itself.
A saved review is still carried in, whatever range you choose.

A review.xml already in PATH is carried into the new review, so comments you
wrote earlier are there to keep, edit or drop. Nothing ever removes that file
on its own, so --clean is how you start over: it deletes the saved review and
its walkthrough sidecar first. A repository cloned during provisioning already
has the review tool's assistant skills. For a repository cloned later, run
'self-review-install-skills PATH' inside the VM; it installs the skills and
keeps them and the review files out of 'git status'.

The named VM must already exist and be running (see 'sandbar' to list
instances, or 'sandbar create' to make one). If NAME is managed under more than
one connection profile, --profile picks which one to act on.
`)
}

// runLand implements the `sandbar land NAME [PATH] [--pr|--web|--review]` subcommand,
// mirroring `create`/`shell`'s single-profile dispatch (cmd/sandbar/main.go's
// switch calls this the same way it calls runCreate/runShell).
//
// With no PATH/flags it lists NAME's checkouts and their branch/push/PR
// state. --pr PATH opens a one-shot draft PR for that checkout's pushed
// branch via host gh, falling back to the gh-free compare URL when gh is
// unavailable. --web PATH opens the checkout's branch (or, thanks to
// GitHub's own redirect for an existing PR, its PR) in a browser — gh-free by
// construction. --review PATH serves a review UI for that checkout from
// inside the VM and blocks until the review is submitted; unlike the other
// two it needs no pushed branch and no remote at all, because reviewing work
// that has not left the sandbox is the whole point of it.
//
// Detection is entirely internal/checkouts' shared code
// (BuildSweepCommand/ParseSweep): runLand runs it ONCE via a single
// `limactl shell` (ShellOut), never the long-lived loop the TUI's own sweep
// uses — a headless CLI invocation has no reason to keep a guest connection
// open past its one answer. Every gh action is internal/landgh's Client,
// unmodified.
func runLand(args []string) error {
	fs := flag.NewFlagSet("land", flag.ContinueOnError)
	profileFlag := fs.String("profile", "", "Connection profile NAME lives on (only needed when NAME exists under more than one enabled profile)")
	prFlag := fs.Bool("pr", false, "Open a one-shot draft PR for PATH's pushed branch (host gh; falls back to the compare URL without gh)")
	webFlag := fs.Bool("web", false, "Open PATH's branch (or its PR) in a browser — gh-free")
	reviewFlag := fs.Bool("review", false, "Review PATH's changes in a browser, served from inside the VM (needs no pushed branch)")
	cleanFlag := fs.Bool("clean", false, "With --review: discard any review already saved in PATH and start over")
	fs.Usage = func() { landUsage(fs.Output()) }
	// --profile/--pr/--web/--review may appear before or after the positional
	// arguments (e.g. "sandbar land NAME PATH --pr"); reorder so all flags
	// precede them, which is what flag.FlagSet.Parse requires (it stops
	// parsing flags at the first non-flag token) — mirrors shell.go's
	// reorderShellFlags.
	//
	// Everything after the first "--" is the caller's own diff arguments for
	// --review, so it is cut off BEFORE the reorder: a range like "--staged"
	// must never be mistaken for one of land's flags, nor moved ahead of the
	// positionals.
	args, diffArgs := splitLandDiffArgs(args)
	if err := fs.Parse(reorderLandFlags(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // usage was already printed; -h/--help is not a failure
		}
		return err // flag package already printed usage
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fs.Usage()
		return errors.New("sandbar land: need a VM NAME, and optionally a checkout PATH")
	}
	// The three actions are mutually exclusive: each is a different thing to
	// do with ONE checkout, so asking for two is a mistake, not a request to
	// do both.
	if countTrue(*prFlag, *webFlag, *reviewFlag) > 1 {
		return errors.New("sandbar land: --pr, --web and --review cannot be used together")
	}
	// --clean modifies --review and means nothing without it. Refused rather
	// than ignored: a user who typed it meant to discard a saved review, and
	// silently not doing that is the one outcome they would not forgive.
	if *cleanFlag && !*reviewFlag {
		return errors.New("sandbar land: --clean only applies to --review")
	}
	// Refused rather than ignored, like --clean: a range the user typed that
	// nothing reads would leave them believing a different diff was reviewed.
	if len(diffArgs) > 0 && !*reviewFlag {
		return errors.New("sandbar land: diff arguments after -- only apply to --review")
	}
	name := fs.Arg(0)
	var path string
	if fs.NArg() == 2 {
		path = fs.Arg(1)
	}
	if (*prFlag || *webFlag || *reviewFlag) && path == "" {
		return errors.New("sandbar land: --pr/--web/--review require a checkout PATH (run 'sandbar land NAME' to list them)")
	}
	if path != "" && !*prFlag && !*webFlag && !*reviewFlag {
		return errors.New("sandbar land: PATH was given but neither --pr nor --web nor --review was set")
	}

	store := loadStore()
	reg, loadErr := registry.Load()
	if reg == nil {
		reg = registry.NewEmpty()
	}
	if loadErr != nil {
		fmt.Fprintln(os.Stderr, "warning:", loadErr)
	}

	profile, err := resolveVMProfile(store, reg, name, *profileFlag)
	if err != nil {
		return fmt.Errorf("sandbar land: %w", err)
	}
	p, scope, err := providerForProfile(profile)
	if err != nil {
		return fmt.Errorf("sandbar land: %w", err)
	}
	if err := p.Preflight(); err != nil {
		return err
	}
	target, err := requireRunningVM(p, name)
	if err != nil {
		return err
	}

	// A ctrl-C during the sweep or a gh call should cancel it cleanly rather
	// than leaving an orphaned limactl/gh child, mirroring create.go's own
	// signal.NotifyContext use around its own long-running work.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	out, err := p.ShellOut(ctx, name, "sh", "-c", checkouts.BuildSweepCommand())
	if err != nil {
		return fmt.Errorf("sandbar land: sweep %q: %w", name, err)
	}
	vc := checkouts.ParseSweep(string(out))

	gh := landgh.New()
	enterpriseHost := recordedProject(ctx, reg, scope, p, name).GitHubEnterpriseHost()

	switch {
	case *prFlag:
		co, err := findCheckout(vc, path)
		if err != nil {
			return err
		}
		return landPR(ctx, os.Stdout, gh, isTerminal(os.Stdout), confirmOpenPrompt, co, enterpriseHost)
	case *webFlag:
		co, err := findCheckout(vc, path)
		if err != nil {
			return err
		}
		return landWeb(ctx, gh, co, enterpriseHost)
	case *reviewFlag:
		co, err := findCheckout(vc, path)
		if err != nil {
			return err
		}
		// ctx is the signal.NotifyContext installed above, so ctrl-C during a
		// review tears the guest server and the forwarder down through the
		// session's own teardown rather than orphaning them — the session
		// installs no handler of its own precisely so the TUI can pass a
		// Bubble Tea command's context here instead.
		return landReview(ctx, os.Stdout, &landreview.Session{
			Provider: p,
			VM:       target,
			Checkout: co,
			Open:     gh.OpenInBrowser,
			Clean:    *cleanFlag,
			DiffArgs: diffArgs,
		})
	default:
		return listCheckouts(ctx, os.Stdout, gh, vc, enterpriseHost)
	}
}

// splitLandDiffArgs cuts args at the first "--": what precedes it is land's
// own flags and positionals, what follows is passed untouched to the review's
// diff. A trailing empty "--" yields no diff args, which means the default
// review.
func splitLandDiffArgs(args []string) (before, diff []string) {
	for i, a := range args {
		if a == "--" {
			if rest := args[i+1:]; len(rest) > 0 {
				diff = rest
			}
			return args[:i], diff
		}
	}
	return args, nil
}

// reorderLandFlags moves every recognised flag token (and, for --profile,
// its value) ahead of the positional arguments, so "sandbar land NAME PATH
// --pr" parses the same as "sandbar land --pr NAME PATH" under flag.FlagSet,
// which otherwise stops parsing flags at the first non-flag token. Mirrors
// shell.go's reorderShellFlags, extended with the boolean --pr/--web/--review
// tokens.
// Anything else is left positional so an unrecognised flag still reaches
// fs.Parse and produces its normal error.
func reorderLandFlags(args []string) []string {
	var flagArgs, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help" || a == "-help":
			flagArgs = append(flagArgs, a)
		case a == "--pr" || a == "-pr" || a == "--web" || a == "-web" || a == "--review" || a == "-review",
			a == "--clean" || a == "-clean":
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

// countTrue reports how many of flags are set — the tiny helper that keeps the
// three-way action exclusion above readable as one condition instead of three
// pairwise ones that would need a fourth the moment a fifth action appears.
func countTrue(flags ...bool) int {
	n := 0
	for _, f := range flags {
		if f {
			n++
		}
	}
	return n
}

// findCheckout returns the checkout at path within vc, or a clear error
// naming the miss and pointing the user at the listing form of the command.
func findCheckout(vc checkouts.VMCheckouts, path string) (checkouts.Checkout, error) {
	for _, co := range vc.Checkouts {
		if co.Path == path {
			return co, nil
		}
	}
	return checkouts.Checkout{}, fmt.Errorf("sandbar land: no checkout at %q (run 'sandbar land NAME' to list them)", path)
}

// prLabel renders a *landgh.PR (or its absence) as the listing's PR column:
// "no PR" when pr is nil (no open PR exists for the branch), else "#N STATE"
// with a "(draft)" suffix when the PR is still a draft.
func prLabel(pr *landgh.PR) string {
	if pr == nil {
		return "no PR"
	}
	label := fmt.Sprintf("#%d %s", pr.Number, pr.State)
	if pr.Draft {
		label += " (draft)"
	}
	return label
}

// pushLabel renders a checkout's push state for the listing's PUSH column,
// including, for an unpushed branch, the count of commits that exist nowhere
// but the VM so "3 commits sitting only in the VM" reads as urgency, not just
// a bare enum value. That count is Checkout.LocalOnly rather than
// Checkout.Ahead — see its doc; Ahead measures against one possibly-stale ref
// by hash and a rebase turns it into a number nobody can act on.
func pushLabel(co checkouts.Checkout) string {
	switch co.PushState {
	case checkouts.PushStateUnpushed:
		if co.LocalOnly == 0 {
			return "diverged"
		}
		return fmt.Sprintf("unpushed (+%d)", co.LocalOnly)
	case checkouts.PushStatePushed:
		if co.Dirty > 0 {
			return "pushed (dirty)"
		}
		return "pushed"
	default:
		return "never pushed"
	}
}

// listCheckouts is the no-PATH/no-flag action: it prints a table of vc's
// checkouts (path, kind, branch, push state, PR state) to w, calling
// gh.PRState per pushed-with-a-known-remote checkout to annotate PR
// existence — the same lazy, authoritative check the TUI's Landing pane
// performs at open. A gh.PRState error for one row is reported inline
// ("? (gh error)") rather than aborting the whole listing, so one bad
// lookup (a rate limit, an unreachable network) does not hide every other
// checkout's state.
func listCheckouts(ctx context.Context, w io.Writer, gh ghActions, vc checkouts.VMCheckouts, enterpriseHost string) error {
	if len(vc.Checkouts) == 0 {
		fmt.Fprintln(w, "no git checkouts found")
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PATH\tKIND\tBRANCH\tPUSH\tPR")
	for _, co := range vc.Checkouts {
		pr := "-"
		switch {
		case co.PushState != checkouts.PushStatePushed:
			// Nothing to check: no PR can exist for a branch that is not
			// (currently) reflected on the forge.
		case co.OrgRepo == "":
			pr = "no remote"
		default:
			repo, ok := landgh.RepoFor(co.Forge, co.OrgRepo, enterpriseHost)
			if !ok {
				// Asking github.com about another host's org/repo would answer for
				// an unrelated repository, and tell github.com a private name.
				pr = "other host"
				break
			}
			state, err := gh.PRState(ctx, repo, co.Branch)
			if err != nil {
				pr = "? (gh error)"
			} else {
				pr = prLabel(state)
			}
		}

		// This table goes straight to the user's terminal, with no renderer
		// between, and every value in it is text the guest chose. The Display
		// forms escape anything a terminal would act on (an OSC 52 clipboard
		// write, a title change, a link); the raw Path stays what NAME PATH
		// matches against.
		branch := co.DisplayBranch()
		if co.Kind == checkouts.KindWorktree {
			branch = fmt.Sprintf("%s (worktree of %s)", branch, co.DisplayParent())
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", co.DisplayPath(), co.Kind, branch, pushLabel(co), pr)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if vc.Truncated {
		fmt.Fprintln(w, "(sweep truncated: the guest has more checkouts than this pass covered)")
	}
	return nil
}

// landPR implements the --pr action's full decision logic for one checkout.
// It is the pure branch runLand delegates to, taking gh (fakeable), tty (the
// isTerminal(os.Stdout) result), and confirmOpen (fakeable) as parameters
// rather than reaching for os.Stdout/global state itself, so the TTY-vs-pipe
// exit contract can be exercised without a real gh binary, terminal, or
// browser:
//
//   - co not pushed, or no recognized remote: a plain error (nothing to act
//     on).
//   - gh available: CreateDraftPR — a one-shot draft PR — and report its URL.
//   - gh unavailable, tty: print the compare URL and, if confirmOpen()
//     returns true, open it via gh.OpenInBrowser.
//   - gh unavailable, NOT a tty (a script/pipe): return an error whose
//     message IS the compare URL and nothing else. This is deliberate: it
//     lets runLand's caller — main.go's generic "print err to stderr, exit
//     1" dispatch (identical to create/shell, no special-casing needed) —
//     already satisfy the acceptance criterion ("exits non-zero with the URL
//     on stderr") with no extra plumbing.
func landPR(ctx context.Context, stdout io.Writer, gh ghActions, tty bool, confirmOpen func() bool, co checkouts.Checkout, enterpriseHost string) error {
	if co.PushState != checkouts.PushStatePushed {
		return fmt.Errorf("sandbar land: checkout %q has no pushed branch to open a PR for (state: %s)", co.Path, co.PushState)
	}
	if co.OrgRepo == "" {
		return fmt.Errorf("sandbar land: checkout %q has no recognized remote to open a PR against", co.Path)
	}
	repo, ok := landgh.RepoFor(co.Forge, co.OrgRepo, enterpriseHost)
	if !ok {
		return otherHostError(co)
	}

	if gh.Availability(ctx, repo.Host).OK() {
		pr, err := gh.CreateDraftPR(ctx, repo, co.Branch)
		if err != nil {
			return fmt.Errorf("sandbar land: %w", err)
		}
		fmt.Fprintf(stdout, "draft PR opened: %s\n", pr.URL)
		return nil
	}

	url, err := landgh.CompareURL(repo, co.Branch)
	if err != nil {
		return fmt.Errorf("sandbar land: %w", err)
	}

	if !tty {
		// Script/pipe with no gh: the returned error's message IS the URL —
		// see the doc comment above for why that satisfies the stderr/exit
		// contract with no special-casing in main.go.
		return errors.New(url)
	}

	fmt.Fprintf(stdout, "gh is not installed or not signed in to %s on this workstation; open the compare URL to create the PR:\n  %s\n", repo.Host, url)
	if confirmOpen() {
		if err := gh.OpenInBrowser(ctx, url); err != nil {
			return fmt.Errorf("sandbar land: opening browser: %w", err)
		}
	}
	return nil
}

// otherHostError refuses a checkout whose remote is neither on github.com nor on
// the VM's recorded GitHub Enterprise host. See landgh.RepoFor for why the
// remote alone is not enough.
func otherHostError(co checkouts.Checkout) error {
	return fmt.Errorf("sandbar land: checkout %q is on %s; --pr and --web work for github.com, and for the GitHub Enterprise host of the repository URL this VM was created with", co.DisplayPath(), guesttext.Name(co.Forge))
}

// landReview implements the --review action. It is deliberately thin: the
// whole orchestration — port, guest server, forwarder, readiness, browser,
// teardown — lives in internal/landreview so the TUI's Landing pane runs the
// SAME code from a Bubble Tea command instead of a second copy of it, which
// is also why the session takes its context and writer as parameters rather
// than reaching for os.Stdout.
//
// What stays here is what belongs to the CLI: the "sandbar land:" error prefix
// every other action uses, and reporting the result the way landPR reports a
// created PR's URL. Unlike --pr/--web there is no pushed-branch or known-remote
// precondition to check — reviewing uncommitted, unpushed work is the point.
func landReview(ctx context.Context, stdout io.Writer, sess *landreview.Session) error {
	written, err := sess.Run(ctx, stdout)
	if err != nil {
		return fmt.Errorf("sandbar land: %w", err)
	}
	fmt.Fprintf(stdout, "review written to %s in %s\n", written, sess.VM.Name)
	return nil
}

// landWeb implements the --web action: gh-free by construction, so it keeps
// working on a workstation with no gh at all. It never calls
// gh.Available/PRState — it only constructs the branch's compare URL
// (landgh.CompareURL) and hands it to the OS opener (gh.OpenInBrowser, which
// itself makes no gh call). This still satisfies "opens the branch's PR (or
// the branch)": GitHub's own /pull/new/<branch> route redirects to an
// existing open PR for that branch when one exists, so no local PR lookup is
// needed to get the right result.
func landWeb(ctx context.Context, gh ghActions, co checkouts.Checkout, enterpriseHost string) error {
	if co.PushState != checkouts.PushStatePushed {
		return fmt.Errorf("sandbar land: checkout %q has no pushed branch to open (state: %s)", co.Path, co.PushState)
	}
	if co.OrgRepo == "" {
		return fmt.Errorf("sandbar land: checkout %q has no recognized remote to open", co.Path)
	}
	repo, ok := landgh.RepoFor(co.Forge, co.OrgRepo, enterpriseHost)
	if !ok {
		return otherHostError(co)
	}

	url, err := landgh.CompareURL(repo, co.Branch)
	if err != nil {
		return fmt.Errorf("sandbar land: %w", err)
	}
	if err := gh.OpenInBrowser(ctx, url); err != nil {
		return fmt.Errorf("sandbar land: opening browser: %w", err)
	}
	return nil
}
