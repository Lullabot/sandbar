package ui

// landing.go is the Landing pane: a per-VM pull-request cockpit opened for a
// focused, RUNNING VM. It reads the checkout registry's cached rows
// (populated by the sweep, internal/checkouts), groups worktrees under their
// parent repo, and — lazily, on open — reconciles each pushed GitHub branch's
// row against the AUTHORITATIVE host-side gh check (internal/landgh's
// PRState), since the sweep's own push-state is a cheap local heuristic (see
// checkouts.PushState's doc). Exactly one action is offered per row,
// mirroring vmCommands' enabledFor idiom (commandreg.go): "Open draft PR" for
// a pushed branch with no PR (gh, or the compare-URL browser fallback when
// host gh is absent/unauthed), "Open in browser" for a branch that already
// has one, "Publish to drupal.org" for a branch pushed to a drupal.org remote
// with a workstation PAT on file (see startLandingPublish), and no action at
// all for an at-risk (unpushed/dirty), local-only, nothing-to-land,
// drupal.org-with-no-PAT, or other-non-GitHub-forge row.
//
// Every action — including "Open draft PR" and "Publish to drupal.org" —
// runs through the SAME job registry every other sandbar action does
// (jobs.go/progress.go): it streams into the viewport and is retained as a
// reopenable ledger entry ('L' reopens it — see commandreg.go; the retention
// mechanism itself is job-registry native and needs no change here). Most of
// these actions touch no guest at all — a workstation-local gh call or an OS
// browser-open — with two exceptions, both narrowly scoped: the
// commit-and-push action runs entirely inside the VM (it is the only one that
// does), and the drupal.org publish flow READS the guest twice — its origin
// remote/upstream branch, then its already-committed change set (via
// internal/drupalorg's guest collector) — before ever contacting drupal.org.
// Neither guest read writes anything or authenticates from the guest. The
// sweep itself remains the only thing that touches a guest merely to
// populate the registry this pane reads.
//
// Wiring the 'l' key to open this pane (with the shell/u/g running-VM gating
// idiom) is commandreg.go's land verb's job; this file exposes
// openLandingPane so that verb — and this file's own tests — can drive the
// pane directly.

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lullabot/sandbar/internal/checkouts"
	"github.com/lullabot/sandbar/internal/drupalorg"
	"github.com/lullabot/sandbar/internal/guesttext"
	"github.com/lullabot/sandbar/internal/landgh"
	"github.com/lullabot/sandbar/internal/landreview"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// ghActions is the seam over internal/landgh's Client that the Landing pane
// (and its tests) act through, so a test can fake every host-side gh/browser
// call rather than spawning a real gh binary or launching a real browser.
// landgh.New() (a *landgh.Client) implements it; model.New wires that in as
// the model's default (m.ghActions).
type ghActions interface {
	Availability(ctx context.Context, host string) landgh.Availability
	PRState(ctx context.Context, repo landgh.Repo, branch string) (*landgh.PR, error)
	CreateDraftPR(ctx context.Context, repo landgh.Repo, branch string) (*landgh.PR, error)
	OpenInBrowser(ctx context.Context, target string) error
}

// reviewRunFunc is the seam over internal/landreview's orchestration
// (task 5's Session.Run) that the review key dispatches through, injected on
// the model exactly like ghActions above (model.New defaults it to
// defaultReviewRun). A test replaces it to fake a whole review session's
// outcome — instant success, instant failure, or one that blocks until its
// context is cancelled — without picking a real workstation port, probing a
// real HTTP server, or spawning a real ssh/limactl forwarder child, which is
// what a real Session.Run would do (see runLandingReview's tests).
type reviewRunFunc func(ctx context.Context, sess *landreview.Session, w io.Writer) (string, error)

// defaultReviewRun is reviewRunFunc's production body: task 5's own
// Session.Run, called unmodified. This indirection — and not a reimplemented
// port-pick/launch/forward/readiness/teardown sequence here — is what the
// task requires: internal/landreview already owns all of that (see its
// package doc), and this pane's only job is to build the Session and hand it
// off.
func defaultReviewRun(ctx context.Context, sess *landreview.Session, w io.Writer) (string, error) {
	return sess.Run(ctx, w)
}

// landRowKind is the row-state half of the pane's state/action table: the
// classification a checkout falls into, which in turn decides the one
// landAction (below) its row offers.
type landRowKind int

const (
	landRowLocalOnly landRowKind = iota
	landRowAtRisk
	landRowPushedNoPR
	landRowPushedHasPR
	landRowOtherForge
	// landRowNothingToLand is a checkout sitting on its repo's default branch
	// with nothing of its own to land — every pristine clone, and any checkout
	// whose work has already gone straight to the trunk. It is a state, not a
	// warning: it renders in the pane's ordinary dim chrome and offers no
	// action. See checkouts.Checkout.NothingToLand.
	landRowNothingToLand
	// landRowDrupalOrgPublish is a checkout pushed to a drupal.org remote with
	// a workstation drupal.org PAT on file: the row offers to publish its
	// unlanded commits to drupal.org (landActionPublish). See
	// startLandingPublish.
	landRowDrupalOrgPublish
	// landRowDrupalOrgNoToken is the same checkout with NO PAT on file: state
	// is shown, no action is offered, and the label says why — the AC5
	// requirement that an absent PAT disable the action with a visible reason
	// rather than offer it and fail later.
	landRowDrupalOrgNoToken
)

// landAction is the action-key half of the table: the ONE action a row's
// enabledFor idiom exposes, or none.
type landAction int

const (
	landActionNone landAction = iota
	landActionOpenDraftPR
	landActionOpenInBrowser
	// landActionCommitAndPush is the at-risk row's action: commit whatever is
	// uncommitted (opening the user's editor, in the guest, on their real
	// terminal) and push the branch. It is the ONE landing action that
	// SUSPENDS THE TTY — unlike every other action here (publish included),
	// it runs entirely inside the VM, on the user's own terminal, because
	// `git commit` needs one.
	landActionCommitAndPush
	// landActionPublish starts the drupal.org publish flow (startLandingPublish):
	// an issue-number prompt, then resolving the checkout's change set (a
	// read-only guest collection) and its drupal.org fork (an anonymous
	// network read) into a rendered confirmation the user must explicitly
	// accept before anything is published. Nothing is written to the guest or
	// to drupal.org until that confirmation is accepted.
	landActionPublish
)

// landRow is one rendered/actionable line of the pane: a single checkout
// (repo or worktree) plus its resolved state and action.
type landRow struct {
	Checkout   checkouts.Checkout
	Repo       landgh.Repo // zero unless the checkout is on GitHub
	Indent     bool        // true for a worktree nested under its parent repo
	PR         *landgh.PR
	PRResolved bool
	Kind       landRowKind
	Action     landAction
	Label      string
}

// prCheck is the state of one checkout's authoritative `gh pr list` lookup.
//
// It replaced a plain "resolved bool", which could only say yes-or-no and so
// forced every not-yet-answered row to render as "(checking…)". That was a lie
// in two of the three ways a row can lack an answer: when host gh is unusable
// no lookup is ever fired, and when a lookup FAILS its result is dropped. Both
// left a row claiming to be checking, forever, with nothing checking. A row
// that cannot know must say it does not know.
type prCheck int

const (
	// prCheckPending: a lookup is genuinely in flight. This is the ONLY state
	// that may render "(checking…)".
	prCheckPending prCheck = iota
	// prCheckDone: gh answered authoritatively. A nil PR here means a
	// confirmed "there is no PR", not "not known yet".
	prCheckDone
	// prCheckSkipped: no usable host gh, so nothing will ever check.
	prCheckSkipped
	// prCheckFailed: a lookup ran and errored.
	prCheckFailed
)

// resolvedPR is one checkout's gh PRState outcome, keyed by Checkout.Path in
// landingPane.resolved.
type resolvedPR struct {
	pr    *landgh.PR
	state prCheck
}

// hasRemote reports whether a checkout has any remote configured at all — the
// one condition under which no landing action can do anything. The sweep only
// records a Forge/OrgRepo when `git remote get-url` returned something, so a
// non-empty either way means a remote exists. Forge is checked as well as
// OrgRepo because a remote whose URL does not parse into an org/repo slug is
// still perfectly pushable: `git push` names the REMOTE, not the parsed URL.
func hasRemote(c checkouts.Checkout) bool {
	return c.OrgRepo != "" || c.Forge != ""
}

// isDrupalOrgForge reports whether forge is drupal.org's, the one non-GitHub
// forge the Landing pane offers a one-key action for: publish, gated on a
// workstation PAT (see classifyLandRow's arm 4).
//
// The answer is drupalorg.IsGitHost's rather than a comparison of its own,
// because drupal.org serves git on TWO hosts — git.drupalcode.org over
// HTTPS, git.drupal.org over SSH — and this pane must recognize exactly the
// set internal/drupalorg will go on to accept. A row classified as
// publishable here and rejected there would offer an action that fails after
// the user commits to it; a row NOT classified here falls through to arm 3's
// commit-and-push, which a guest holding no drupal.org credential cannot
// complete. Both failures were reachable while this compared one host.
func isDrupalOrgForge(forge string) bool {
	return drupalorg.IsGitHost(forge)
}

// classifyLandRow is the PURE row-state -> action mapping (plan Component
// 4's table), the single place that decides what a checkout's row says and
// does. pr/resolved carry the AUTHORITATIVE PRState result once it has
// landed (see handleLandingPRState); until then resolved is false and a
// pushed GitHub checkout is shown provisionally as "pushed - no PR", per the
// plan's "treat the sweep's push-state as a hint" note. tokenAvailable is the
// only other I/O-derived fact this function consumes, and — exactly like
// check — it arrives as already-resolved STATE: whether a workstation
// drupal.org PAT exists (landingPane.tokenAvailable, checked once when the
// pane opens; see openLandingPane), never resolved here. Nothing in this
// function reads a file, opens a network connection, or touches a guest.
//
// Priority order matters and is deliberate:
//
//  1. No remote at all: nothing any action here could target. This is the
//     ONLY meaning of "local only" — it used to also swallow a branch that
//     simply had not been pushed yet, which hid the single case the pane is
//     most useful for behind a label saying there was nothing to do.
//
//  2. A drupal.org forge — EITHER of its git hosts, see isDrupalOrgForge:
//     offers to publish the checkout's unlanded commits to drupal.org
//     (landActionPublish, see startLandingPublish) when a workstation PAT is
//     on file, or states that publish is disabled and why when it is not —
//     an absent PAT must disable the action with a visible reason, never
//     offer it and fail later.
//
//     This one arm deliberately outranks at-risk, inverting the order every
//     other forge follows, and the arm's own comment explains why: a guest
//     holds no drupal.org credential by design, so the commit-and-push that
//     at-risk offers cannot succeed there, and the unpushed-commits state it
//     claims is the very state publication exists to serve. Below at-risk,
//     this arm was reachable only when there was nothing left to publish.
//
//  3. At-risk — uncommitted changes, unpushed commits, or a branch with no
//     remote-tracking ref at all — wins over every PR arm below, REGARDLESS
//     of whether an earlier, already-pushed commit on the same branch has a
//     PR: local state the forge does not yet reflect must be resolved before
//     anything points the user at a PR that misrepresents it.
//
//  4. On the default branch with nothing of its own: no PR to open.
//
//  5. Any OTHER non-GitHub forge: state shown, no one-key action (deferred:
//     glab).
//
//  6. Pushed on GitHub: "no PR" (offer Open draft PR) or "PR #N" (offer Open
//     in browser), depending on the authoritative check.
//
// "On GitHub" means github.com or enterpriseHost, the host-side record of where
// this VM's project lives; landgh.RepoFor decides, and explains why the remote
// alone must not. landgh's URLs are GitHub-specific by construction, so any
// other forge gets no action rather than a guessed-at, wrong URL.
func classifyLandRow(c checkouts.Checkout, pr *landgh.PR, check prCheck, tokenAvailable bool, enterpriseHost string) landRow {
	row := landRow{Checkout: c, PR: pr, PRResolved: check == prCheckDone}
	repo, onGitHub := landgh.RepoFor(c.Forge, c.OrgRepo, enterpriseHost)
	row.Repo = repo

	switch {
	case !hasRemote(c):
		row.Kind = landRowLocalOnly
		row.Action = landActionNone
		// No remote means no action is possible — but the row must still say
		// what is at stake. A checkout with uncommitted or unpushed work and
		// nowhere to send it is the MOST fragile thing in the VM, so "local
		// only" alone would understate it precisely where it matters most.
		row.Label = "local only"
		if c.Dirty > 0 || c.PushState == checkouts.PushStateUnpushed {
			row.Label += " · " + atRiskLabel(c)
		}
	case isDrupalOrgForge(c.Forge):
		// This arm sits AHEAD of the at-risk arm, which is the one place the
		// pane's usual priority order is deliberately inverted, so the reason
		// belongs here rather than in a commit message.
		//
		// A sandbar guest holds NO drupal.org credential — that is the whole
		// point of host-side publication, not an oversight — so the "commit
		// and push" the at-risk arm would otherwise offer CANNOT succeed
		// against drupal.org. Worse, the local-commits state that arm claims
		// is exactly the state publication exists to serve: clone a canonical
		// project you have no push access to, commit locally, and publish
		// from the workstation. With the at-risk arm ahead of this one, the
		// publish action was reachable only once there was nothing left to
		// publish, and the row a contributor actually has offered them an
		// action guaranteed to fail.
		//
		// Uncommitted work is still named, because publication carries
		// COMMITTED commits only — a dirty tree means some work stays behind,
		// and the row must not imply otherwise.
		if !tokenAvailable {
			row.Kind = landRowDrupalOrgNoToken
			row.Action = landActionNone
			row.Label = "on drupal.org · no PAT on file, publish disabled"
		} else {
			row.Kind = landRowDrupalOrgPublish
			row.Action = landActionPublish
			row.Label = "publish to drupal.org"
		}
		if c.Dirty > 0 {
			row.Label += " · " + atRiskLabel(c)
		}
	case c.PushState == checkouts.PushStateUnpushed ||
		c.PushState == checkouts.PushStateNever ||
		c.Dirty > 0:
		// Work that exists only in this VM is exactly what the pane should be
		// able to rescue, so this row offers to commit and push it rather than
		// only naming the problem.
		//
		// PushStateNever belongs here and not under "local only": a branch
		// created in the VM and committed to but never pushed is the CENTRAL
		// case this feature exists for, and it has a remote to push to (the
		// arm above already took the checkouts that do not). Leaving it out
		// also made the pane self-contradictory — the same never-pushed branch
		// was offered a rescue when it happened to be dirty and nothing at all
		// when it was clean.
		row.Kind = landRowAtRisk
		row.Action = landActionCommitAndPush
		row.Label = atRiskLabel(c)
	case c.NothingToLand():
		// On the repo's default branch with nothing of its own: a pristine
		// clone, or work that already went straight to the trunk. Offering
		// "Open draft PR" here proposed a main -> main PR, which GitHub
		// rejects outright — so this arm sits ahead of every PR arm below and
		// exposes no action at all.
		row.Kind = landRowNothingToLand
		row.Action = landActionNone
		row.Label = "nothing to land"
	case !onGitHub:
		row.Kind = landRowOtherForge
		row.Action = landActionNone
		row.Label = fmt.Sprintf("pushed on %s (no landing action)", guesttext.Name(c.Forge))
	case check == prCheckDone && pr != nil:
		row.Kind = landRowPushedHasPR
		row.Action = landActionOpenInBrowser
		row.Label = prLabel(pr)
	default:
		// No PR to open in a browser — whether that is confirmed or merely
		// unknown, the offered action is the same, and "Open draft PR" is safe
		// either way (gh itself refuses a genuine duplicate far more cheaply
		// than this pane could re-derive it). What DIFFERS is how confidently
		// the row may state it.
		row.Kind = landRowPushedNoPR
		row.Action = landActionOpenDraftPR
		switch check {
		case prCheckDone:
			row.Label = "pushed · no PR"
		case prCheckPending:
			row.Label = "pushed · no PR (checking…)"
		case prCheckFailed:
			row.Label = "pushed · PR state unknown (check failed)"
		default: // prCheckSkipped
			row.Label = "pushed · PR state unknown (no usable gh)"
		}
	}
	return row
}

// atRiskLabel formats the at-risk row's label: unpushed commits, uncommitted
// changes, or both.
func atRiskLabel(c checkouts.Checkout) string {
	// A never-pushed branch has no honest ahead count to show (there is no
	// tracking ref to count against — Checkout.LocalOnly is 0 for it), so
	// it is named in words rather than with a fabricated "↑0". It gets its own
	// arms rather than falling through to the dirty-only default, which used
	// to render a clean never-pushed branch as "0 uncommitted" — a label that
	// managed to be both wrong and reassuring.
	switch {
	case c.PushState == checkouts.PushStateNever && c.Dirty > 0:
		return fmt.Sprintf("never pushed + %d uncommitted", c.Dirty)
	case c.PushState == checkouts.PushStateNever:
		return "never pushed"
	// An unpushed branch holding nothing that is only local — every commit
	// reachable on some other remote-tracking ref, which is what a rebase
	// onto a moved trunk leaves behind — has no at-risk count to show. It
	// gets its own arms rather than rendering "↑0 unpushed", a label that
	// would be both wrong and alarming.
	case c.PushState == checkouts.PushStateUnpushed && c.LocalOnly == 0 && c.Dirty > 0:
		return fmt.Sprintf("diverged from its pushed copy + %d uncommitted", c.Dirty)
	case c.PushState == checkouts.PushStateUnpushed && c.LocalOnly == 0:
		return "diverged from its pushed copy"
	case c.PushState == checkouts.PushStateUnpushed && c.Dirty > 0:
		return fmt.Sprintf("↑%d unpushed + %d uncommitted", c.LocalOnly, c.Dirty)
	case c.PushState == checkouts.PushStateUnpushed:
		return fmt.Sprintf("↑%d unpushed", c.LocalOnly)
	default:
		return fmt.Sprintf("%d uncommitted", c.Dirty)
	}
}

// prLabel formats an existing PR's row label. Callers only pass a non-nil pr.
func prLabel(pr *landgh.PR) string {
	state := strings.ToLower(pr.State)
	if pr.Draft {
		return fmt.Sprintf("PR #%d (%s, draft)", pr.Number, state)
	}
	return fmt.Sprintf("PR #%d (%s)", pr.Number, state)
}

// landGroup is one repo checkout plus the worktrees the sweep found linked to
// it (checkouts.Checkout's Kind/Parent), or — for an orphaned worktree whose
// parent wasn't itself in the swept list (e.g. cut by the sweep's cap) — a
// standalone group holding just that worktree.
type landGroup struct {
	Repo      checkouts.Checkout
	HasRepo   bool
	Worktrees []checkouts.Checkout
}

// groupCheckouts nests every KindWorktree row under its KindRepo parent,
// preserving the sweep's own relative ordering for repos and for worktrees
// within their group. This is what the pane's acceptance criterion
// ("worktree rows grouped under their parent repo") reduces to: a pure
// reshaping of the registry's flat Checkouts slice, with no I/O of its own.
func groupCheckouts(cs []checkouts.Checkout) []landGroup {
	var groups []landGroup
	index := make(map[string]int, len(cs))
	for _, c := range cs {
		if c.Kind == checkouts.KindWorktree {
			continue
		}
		index[c.Path] = len(groups)
		groups = append(groups, landGroup{Repo: c, HasRepo: true})
	}

	var orphans []checkouts.Checkout
	for _, c := range cs {
		if c.Kind != checkouts.KindWorktree {
			continue
		}
		if i, ok := index[c.Parent]; ok {
			groups[i].Worktrees = append(groups[i].Worktrees, c)
			continue
		}
		// The sweep's own cap (or a race with a not-yet-recorded parent) can
		// leave a worktree whose Parent path isn't itself in cs. Still show
		// it — never silently drop a discovered checkout — as its own
		// standalone group rather than nesting it under nothing.
		orphans = append(orphans, c)
	}
	for _, o := range orphans {
		groups = append(groups, landGroup{Worktrees: []checkouts.Checkout{o}})
	}
	return groups
}

// buildLandRows flattens groups into the pane's display/cursor order — each
// repo row followed immediately by its worktrees — resolving every
// checkout's row state against resolved (keyed by Checkout.Path).
// dflt gives the state a checkout with no recorded outcome takes, by GitHub host
// — prCheckPending while the pane still expects lookups to fire, prCheckSkipped
// once gh is known to be unusable for that host and none ever will.
// tokenAvailable and enterpriseHost are passed straight through to
// classifyLandRow — see its doc comment.
func buildLandRows(groups []landGroup, resolved map[string]resolvedPR, dflt func(host string) prCheck, tokenAvailable bool, enterpriseHost string) []landRow {
	at := func(c checkouts.Checkout) resolvedPR {
		if rp, ok := resolved[c.Path]; ok {
			return rp
		}
		repo, _ := landgh.RepoFor(c.Forge, c.OrgRepo, enterpriseHost)
		return resolvedPR{state: dflt(repo.Host)}
	}
	var rows []landRow
	for _, g := range groups {
		if g.HasRepo {
			rp := at(g.Repo)
			rows = append(rows, classifyLandRow(g.Repo, rp.pr, rp.state, tokenAvailable, enterpriseHost))
		}
		for _, wt := range g.Worktrees {
			rp := at(wt)
			r := classifyLandRow(wt, rp.pr, rp.state, tokenAvailable, enterpriseHost)
			r.Indent = true
			rows = append(rows, r)
		}
	}
	return rows
}

// landingPane is the model's Landing-pane state (a single field on model —
// see model.go's `landing landingPane`). Plain value state, safe to copy
// with the rest of the model: nothing here outlives one Update call the way
// a job's log or a heartbeat sample does.
type landingPane struct {
	scope registry.Scope
	// vm is the VM record the pane was opened for, retained because the
	// commit-and-push action needs it to build a guest argv (Provider.RunArgv)
	// long after the board handed it over. vmName stays as the identity every
	// message is keyed by.
	vm       vm.VM
	vmName   string
	groups   []landGroup
	rows     []landRow
	cursor   int
	resolved map[string]resolvedPR

	// gh holds the lazy host-gh probe's result per GitHub host: gh can be signed
	// in to an enterprise host and not to github.com, or the reverse. A host is
	// absent until its result lands, so the header can say "checking…" rather
	// than guessing a mode before it knows one. The full Availability (not just
	// its OK bit) is retained so the header can name WHICH failure it hit —
	// installed-but-unauthenticated is a different fix from not-installed, and
	// the pane is where the user reads about it.
	gh map[string]landgh.Availability

	// enterpriseHost is the GitHub Enterprise host of the clone URL recorded for
	// this VM, or "". It is the only host besides github.com that the pane may
	// point gh at (landgh.RepoFor), and is never taken from a checkout.
	enterpriseHost string

	// sweptAt is when the data on screen was collected, carried from the
	// registry entry the pane was built from, and shown in the header — the
	// rows are a CACHE refreshed roughly every 60s, and a pane that looked
	// equally confident whether its data was 3 seconds or 3 minutes old
	// invited the user to act on a picture the VM had already moved past.
	sweptAt time.Time

	// scanning is true while an on-demand rescan (the `r` key) is in flight,
	// so the header can say so and a second press cannot race the first.
	scanning bool

	// tokenAvailable is whether a workstation drupal.org PAT was on file the
	// last time it was checked (openLandingPane, and again on every rescan —
	// see handleLandRefresh). It is a LOCAL FILE READ (drupalorg.LoadToken),
	// not a network call, so — unlike the host-gh probe above — it is checked
	// synchronously rather than through its own lazy-probe message; this is
	// the STATE classifyLandRow's tokenAvailable parameter is built from, and
	// classifyLandRow itself never reads the file.
	tokenAvailable bool

	// publish is the in-flight drupal.org publish flow for one row, nil
	// except while it is active (startLandingPublish). Its staleness guard
	// (model.landingPublishEpoch) is deliberately NOT a field here: this
	// struct is replaced wholesale by openLandingPane every time the pane
	// opens (including reopening the SAME VM), so a counter stored here
	// would reset to zero on every reopen — exactly the collision
	// model.landingPublishEpoch's doc comment describes avoiding.
	publish *landingPublish

	// rangeInput is the review-range prompt's field, nil except while the
	// prompt is open (the R key). It lives on the pane, not the model, so that
	// reopening the pane — which replaces this struct — always starts with the
	// prompt closed.
	rangeInput *textinput.Model

	// A review started from this pane is NOT tracked here: its teardown state
	// lives on the model as model.review (activeReview), because a review
	// session outlives the pane struct that started it. See activeReview's
	// doc for the orphaned guest servers that taught us this.
}

// activeReview is the single in-flight review session's identity and teardown
// state. It lives on the MODEL rather than on landingPane, and that placement
// is the whole point of the type.
//
// A review session routinely outlives the landingPane value that started it.
// landingPane is replaced wholesale — not mutated — every time openLandingPane
// runs, which happens whenever the Landing pane is reopened for any VM; and
// leaving the pane (Back) does not end the session synchronously, because
// Session.Run still has up to landreview's guestStopTimeout of guest-side
// teardown to do after its context is cancelled. Holding the cancel func and
// the done channel on the pane therefore meant a perfectly ordinary sequence —
// review a checkout, press enter on another row (which switches to the
// progress view), come back, reopen Landing — silently dropped both handles
// with no cancel ever called. The quit path then read nil for both and let `sandbar`
// exit immediately, leaving the guest `node` server listening inside the VM
// and, on the remote-Lima and Proxmox backends, an `ssh -N -L` child still
// holding the workstation port. That is precisely the orphan the CLI path's
// lima-e2e assertion checks for and the TUI path had no equivalent guard
// against.
//
// Only one review may be in flight at a time (runLandingReview's guard), so
// one value suffices; path == "" means none.
type activeReview struct {
	// scope and vm identify the pane the review was started from, so a
	// completion message can be matched against the review that is actually
	// running rather than against whatever pane happens to be open now.
	scope registry.Scope
	vm    string
	// path is the checkout under review, and doubles as the "a review is in
	// flight" flag. It is part of the identity a landReviewDoneMsg is matched
	// on: without it, an older review's completion clears the handles of a
	// newer, still-running one.
	path string
	// url is the review UI's workstation URL once Session.Run has reported it,
	// or "" before that. Kept so the row can show it and the session log can
	// carry it — the browser-open is best-effort and fails outright on a
	// headless workstation, where this is the only way to reach the session.
	url string
	// cancel cancels the in-flight review's context. It MUST be called before
	// this value is cleared — leaving the pane (Back), or quitting (quit) —
	// or Session.Run's own deferred teardown (which kills the guest server and
	// its forwarder child; see internal/landreview's package doc) never runs,
	// orphaning both. nil whenever path is "".
	cancel context.CancelFunc
	// done is closed by the in-flight review's own goroutine once m.reviewRun
	// has actually RETURNED — i.e. after Session.Run's deferred teardown has
	// finished killing the guest server and its forwarder child, not merely
	// after cancel has been called.
	//
	// This is load-bearing, proven wrong the naive way first: on a real Lima
	// VM, calling cancel() from the quit path and then immediately returning
	// tea.Quit() let the whole `sandbar` PROCESS exit (main() returns right after
	// Run() does) while the goroutine doing the actual guest-side kill was
	// still mid-flight, orphaning the guest `node` server. Cancelling a
	// context only asks a goroutine to stop; it is not a wait. That Cmd blocks
	// on this channel (with its own bound) so the program does not exit until
	// teardown has actually happened, or has been given a fair chance to. nil
	// whenever path is "".
	done chan struct{}
}

// isFor reports whether the in-flight review (if any) was started from the
// pane identified by scope/vm — the guard every pane-local use of the review
// state needs, now that the state outlives any one pane.
func (a activeReview) isFor(scope registry.Scope, vm string) bool {
	return a.path != "" && a.scope == scope && a.vm == vm
}

// landingAvailableMsg carries the result of the lazy host-gh-availability
// check fired when the Landing pane opens (openLandingPane).
type landingAvailableMsg struct {
	scope        registry.Scope
	vm           string
	host         string
	availability landgh.Availability
}

// landingPRStateMsg carries one checkout's AUTHORITATIVE PRState result.
// Scoped by (scope, vm, path) so a result that lands after the pane has
// moved to a different VM (or closed and reopened) is recognized as stale
// and dropped, rather than silently promoting a row that no longer belongs
// to the pane the user is looking at.
type landingPRStateMsg struct {
	scope registry.Scope
	vm    string
	path  string
	pr    *landgh.PR
	err   error
}

// landingRemoteInfoMsg carries the drupal.org publish flow's guest
// remote/upstream resolution result (resolveRemoteInfoCmd) — the checkout's
// origin remote URL (for module derivation) and its local upstream
// tracking ref (the change-set collection's base ref). Scoped by epoch
// ONLY — see the doc comment on model.landingPublishEpoch for why that
// alone is a sufficient staleness guard, unlike landingPRStateMsg's
// (scope, vm, path) scoping: several PRState lookups can be in flight at
// once, keyed apart by path, but this flow's three async steps
// (remote/upstream -> collect -> fork) run one at a time, so at most ONE is
// ever in flight, and epoch alone already distinguishes it from every other
// flow that has ever existed in this process.
type landingRemoteInfoMsg struct {
	epoch     uint64
	remoteURL string
	upstream  string
	err       error
}

// landingCollectMsg carries the drupal.org publish flow's guest change-set
// collection result (collectCmd). Scoped by epoch only — see
// landingRemoteInfoMsg's doc comment.
type landingCollectMsg struct {
	epoch uint64
	cs    drupalorg.ChangeSet
	err   error
}

// landingForkMsg carries the drupal.org publish flow's anonymous fork
// resolution result (resolveForkCmd). Scoped by epoch only — see
// landingRemoteInfoMsg's doc comment.
type landingForkMsg struct {
	epoch    uint64
	forkPath string
	fork     *drupalorg.ProjectInfo
	// mrTitle is the merge-request title the issue warrants, or "" when
	// drupal.org could not vouch for one. Empty is not a failure — it means
	// the destination keeps its branch-name default; see
	// drupalorg.LookupIssueTitle.
	mrTitle string
	// baseTip is the canonical parent project's base-branch tip, resolved in
	// the same stage as the fork itself (see resolveForkCmd). The collection
	// that follows excludes against it, so an error resolving it fails the
	// stage rather than being carried as an empty string: unlike mrTitle, a
	// missing value here is not a cosmetic loss but the difference between
	// publishing this contributor's commits and publishing the base branch's.
	baseTip string
	err     error
}

// openLandingPane opens the Landing pane for v: a snapshot of the checkout
// registry's cached rows for v, grouped (worktrees under their parent repo),
// followed by the lazy authoritative gh check. PR-state resolution for each
// pushed GitHub branch is deferred until THAT check comes back (see
// handleLandingAvailable) — firing N `gh pr list` calls before even knowing
// gh is usable would be pointless work on every gh-absent open.
//
// Gating this to a focused, RUNNING VM (matching shell/u/g's enabledFor
// idiom) is the CALLER's job — commandreg.go's land verb — not this method's:
// it opens the pane for whatever v it is given, so tests (and, later, that
// verb) can drive it directly.
func (m *model) openLandingPane(v boardVM) tea.Cmd {
	vc, _ := m.checkouts.Get(v.scope, v.Name)
	groups := groupCheckouts(vc.Checkouts)
	m.landing = landingPane{
		scope:    v.scope,
		vm:       v.VM,
		vmName:   v.Name,
		sweptAt:  vc.SweptAt,
		groups:   groups,
		resolved: map[string]resolvedPR{},
		// A local file read (drupalorg.LoadToken, via TokenAvailable), never a
		// network call — cheap enough to check synchronously here rather than
		// through its own lazy-probe message, unlike the host-gh check below.
		tokenAvailable: m.drupalOrgActions.TokenAvailable(),
	}
	m.landing.enterpriseHost = m.landingRecordedProject().GitHubEnterpriseHost()
	// Pending: the availability probes are about to fire, and will fire lookups
	// if gh turns out to be usable. handleLandingAvailable downgrades these to
	// prCheckSkipped if it is not.
	m.landing.rebuildRows()
	m.view = viewLanding
	return m.checkLandingAvailableCmd()
}

// rebuildRows re-derives the pane's rows from everything it currently knows.
func (p *landingPane) rebuildRows() {
	p.rows = buildLandRows(p.groups, p.resolved, p.defaultPRCheck, p.tokenAvailable, p.enterpriseHost)
}

// ghHosts lists the GitHub hosts the pane's checkouts live on, github.com first.
// With no GitHub checkout it is github.com alone, so the header always has a gh
// state to report.
func (p landingPane) ghHosts() []string {
	var public, enterprise bool
	for _, row := range p.rows {
		switch row.Repo.Host {
		case "":
		case landgh.GitHubHost:
			public = true
		default:
			enterprise = true
		}
	}
	var hosts []string
	if public || !enterprise {
		hosts = append(hosts, landgh.GitHubHost)
	}
	if enterprise {
		hosts = append(hosts, p.enterpriseHost)
	}
	return hosts
}

// checkLandingAvailableCmd fires the lazy host-gh-availability check for every
// host the pane needs and has no answer for.
func (m *model) checkLandingAvailableCmd() tea.Cmd {
	gh, scope, name := m.ghActions, m.landing.scope, m.landing.vmName
	var cmds []tea.Cmd
	for _, host := range m.landing.ghHosts() {
		if _, known := m.landing.gh[host]; known {
			continue
		}
		cmds = append(cmds, func() tea.Msg {
			return landingAvailableMsg{scope: scope, vm: name, host: host, availability: gh.Availability(context.Background(), host)}
		})
	}
	return tea.Batch(cmds...)
}

// handleLandingAvailable folds the lazy Available() result into the pane
// and, only once gh is known to be usable, fires the authoritative PRState
// lookup for every pushed checkout the pane is showing on that host — see
// checkLandingAvailableCmd's doc for why that ordering matters.
func (m *model) handleLandingAvailable(msg landingAvailableMsg) tea.Cmd {
	if msg.scope != m.landing.scope || msg.vm != m.landing.vmName {
		return nil // stale: the pane has since moved on
	}
	if m.landing.gh == nil {
		m.landing.gh = map[string]landgh.Availability{}
	}
	m.landing.gh[msg.host] = msg.availability
	if !msg.availability.OK() {
		// Graceful degradation: with no usable host gh there is nothing
		// authoritative to check, and — the part that used to be wrong —
		// nothing ever WILL be. Rebuild the rows as skipped so they say the PR
		// state is unknown, rather than sitting on "(checking…)" forever with
		// no lookup in flight. "Open draft PR" still works, falling back to
		// the compare URL (landDraftPRRun).
		m.landing.rebuildRows()
		return nil
	}

	cmds := m.prStateCmdsFor(msg.scope, msg.vm, msg.host)
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// defaultPRCheck is the state a checkout with no recorded outcome should take,
// given what the pane currently knows about gh on the checkout's host. Before the
// availability probe answers, a lookup may still be coming; once gh is known
// unusable there, none ever will.
func (p landingPane) defaultPRCheck(host string) prCheck {
	if a, checked := p.gh[host]; checked && !a.OK() {
		return prCheckSkipped
	}
	return prCheckPending
}

// prStateCmdsFor returns a lookup command for every row that still needs an
// authoritative answer and whose host gh can give one for, skipping the ones already resolved and the ones with
// no branch-vs-trunk PR to look for. A non-empty host limits it to that host, so
// one host's probe landing does not repeat another's lookups in flight. It is shared by the pane's initial
// availability handler and its post-rescan refresh: a rescan can surface a
// checkout that did not exist when the pane opened, and without this that row
// would sit on "(checking…)" with no lookup ever dispatched for it.
func (m *model) prStateCmdsFor(scope registry.Scope, name, host string) []tea.Cmd {
	var cmds []tea.Cmd
	for _, row := range m.landing.rows {
		c := row.Checkout
		// NothingToLand rows are skipped alongside the never-pushed and
		// non-GitHub ones: a checkout parked on its default branch has no
		// branch-vs-trunk PR to look up, so querying gh for one would spend a
		// network round trip per pristine clone to answer a question that is
		// already settled.
		if c.PushState != checkouts.PushStatePushed || c.OrgRepo == "" ||
			!m.landing.gh[row.Repo.Host].OK() || c.NothingToLand() ||
			(host != "" && row.Repo.Host != host) {
			continue
		}
		if _, done := m.landing.resolved[c.Path]; done {
			continue
		}
		cmds = append(cmds, prStateCmd(m.ghActions, scope, name, c.Path, row.Repo, c.Branch))
	}
	return cmds
}

// prStateCmd fires one checkout's authoritative gh PRState lookup.
func prStateCmd(gh ghActions, scope registry.Scope, vmName, path string, repo landgh.Repo, branch string) tea.Cmd {
	return func() tea.Msg {
		pr, err := gh.PRState(context.Background(), repo, branch)
		return landingPRStateMsg{scope: scope, vm: vmName, path: path, pr: pr, err: err}
	}
}

// handleLandingPRState folds one checkout's authoritative PR result into the
// pane and rebuilds its rows. An error (network hiccup, a `gh` rate limit) is
// deliberately NOT recorded as a resolution: the row is left on the sweep's
// provisional hint (classifyLandRow's default branch) rather than promoted
// or demoted on bad information.
func (m *model) handleLandingPRState(msg landingPRStateMsg) {
	if msg.scope != m.landing.scope || msg.vm != m.landing.vmName {
		return // stale: the pane has since moved on
	}
	if m.landing.resolved == nil {
		m.landing.resolved = map[string]resolvedPR{}
	}
	if msg.err != nil {
		// RECORDED, not dropped. A dropped failure left the row on
		// "(checking…)" permanently, which reads as "any moment now" for a
		// lookup that already finished and lost.
		m.landing.resolved[msg.path] = resolvedPR{state: prCheckFailed}
	} else {
		m.landing.resolved[msg.path] = resolvedPR{pr: msg.pr, state: prCheckDone}
	}
	m.landing.rebuildRows()
}

// landDraftPRRun builds the streamFunc for "Open draft PR": CreateDraftPR
// when host gh is available, or — the graceful-degradation fallback — opening
// the compare URL in the browser when it is not, so the action is never
// simply dead without gh. Both branches are gh-token-scoped,
// workstation-local calls; neither touches a guest or writes repository code
// to the host (only the returned PR's metadata/URL).
func landDraftPRRun(gh ghActions, available bool, repo landgh.Repo, branch string) streamFunc {
	return func(ctx context.Context, out io.Writer) error {
		if !available {
			url, err := landgh.CompareURL(repo, branch)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "host gh unavailable — opening the compare URL in your browser instead:\n%s\n", url)
			return gh.OpenInBrowser(ctx, url)
		}
		pr, err := gh.CreateDraftPR(ctx, repo, branch)
		if err != nil {
			return fmt.Errorf("create draft PR: %w", err)
		}
		fmt.Fprintf(out, "draft PR #%d created: %s\n", pr.Number, pr.URL)
		return nil
	}
}

// landOpenBrowserRun builds the streamFunc for "Open in browser": always
// gh-free, targeting the PR's own URL (falling back to PRURL if gh's
// response happened not to carry one).
func landOpenBrowserRun(gh ghActions, repo landgh.Repo, pr *landgh.PR) streamFunc {
	return func(ctx context.Context, out io.Writer) error {
		if pr == nil {
			return fmt.Errorf("landing: no PR to open")
		}
		url := pr.URL
		if url == "" {
			u, err := landgh.PRURL(repo, pr.Number)
			if err != nil {
				return err
			}
			url = u
		}
		fmt.Fprintf(out, "opening %s in your browser\n", url)
		return gh.OpenInBrowser(ctx, url)
	}
}

// runLandingAction dispatches whichever ONE action the row under the pane's
// cursor exposes (classifyLandRow's Action), as a JOB (jobs.go/progress.go) —
// exactly like every other sandbar action — so its output streams into the
// viewport and is retained as a reopenable ledger entry. A row with no
// action (at-risk, local-only, other-forge, drupal.org-with-no-PAT) does
// nothing.
func (m *model) runLandingAction() tea.Cmd {
	if m.landing.cursor < 0 || m.landing.cursor >= len(m.landing.rows) {
		return nil
	}
	row := m.landing.rows[m.landing.cursor]
	c := row.Checkout

	var title string
	var run streamFunc
	switch row.Action {
	case landActionOpenDraftPR:
		title = "Open draft PR: " + c.OrgRepo + "#" + c.DisplayBranch()
		run = landDraftPRRun(m.ghActions, m.landing.gh[row.Repo.Host].OK(), row.Repo, c.Branch)
	case landActionOpenInBrowser:
		title = "Open in browser: " + c.OrgRepo + "#" + c.DisplayBranch()
		run = landOpenBrowserRun(m.ghActions, row.Repo, row.PR)
	case landActionCommitAndPush:
		// Not a streamFunc: this one suspends the TUI and hands the terminal
		// to the guest so `git commit` can open an editor. It therefore
		// returns directly rather than joining the job registry below.
		return landCommitPushCmd(m.provFor(m.landing.scope), m.landing.scope, m.landing.vm, c.Path)
	case landActionPublish:
		// Not a job yet either: this opens the publish flow's issue-number
		// prompt (startLandingPublish). The flow only reaches the job
		// registry below once the user has confirmed what it resolved — see
		// confirmLandingPublish.
		return m.startLandingPublish(c)
	default:
		return nil
	}

	jk := landKey(m.landing.scope, m.landing.vmName)
	cmd, started := m.beginStream(jk, title, run)
	if started {
		m.focusJob(jk)
	}
	return cmd
}

// landingActKey triggers the row under the cursor's one action, mirroring
// vmCommands' enabledFor idiom one level down (one key, one action, per
// row).
var landingActKey = key.NewBinding(key.WithKeys("enter", "o"), key.WithHelp("enter", "act"))

// landingRefreshKey re-sweeps the VM on demand. The pane's rows come from a
// cache the background sweep refreshes about every 60s, so after committing or
// pushing inside the VM's own shell there is a window where the pane is
// confidently out of date. This is the way to close it without waiting.
var landingRefreshKey = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "rescan"))

// landingReviewKey opens the selected checkout's diff in a browser-based
// review UI served from inside the VM (internal/landreview), reaching this
// pane parity with `sandbar land NAME PATH --review`. It has NO precondition on
// the row's Kind/Action the way the act key does — reviewing uncommitted or
// unpushed work, with no remote at all, is the primary use case (see the
// plan's Component 4 note) — so runLandingReview fires for any selected row.
//
// 'v' ("view"/"review") is free on this pane: the act key owns enter/o, the
// refresh key owns r, and the cursor owns up/down. It collides with the
// BOARD's own 'v' ("paste image", commandreg.go) — deliberately left as is,
// since the two screens are disjoint key namespaces already: this pane's own
// 'r' ("rescan") collides with the board's 'r' ("restart") the same way.
var landingReviewKey = key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "review"))

// landingCleanReviewKey starts the selected checkout's review OVER: it
// removes any review.xml sitting there (and its walkthrough sidecar) and
// opens a review that carries nothing in.
//
// It is the shift-pair of the review key because it is the same verb with one
// thing changed, and because the plain key's new behaviour makes it
// necessary: 'v' now resumes from a review already in the checkout, and
// upstream has no notion of a review being finished with — no "done" state,
// no cleanup, nothing that ever removes the file. Without this, the only way
// to stop resuming a review you had moved on from was to delete review.xml by
// hand in a guest shell.
//
// It raises a confirmation, because the file it removes is the only copy of
// comments the user wrote: they live in the browser page until submitted, and
// nothing else in the system has them.
var landingCleanReviewKey = key.NewBinding(key.WithKeys("V"), key.WithHelp("V", "clean review"))

// landingReviewRangeKey reviews a slice of the checkout rather than the whole
// local branch: it opens a one-line prompt for git diff arguments (HEAD~2,
// HEAD~2...HEAD, --staged) that are handed to the review server unchanged, the
// way `sandbar land NAME PATH --review -- <args>` does. After a round of review
// feedback the last commit or two are what needs reading, and the default base
// otherwise re-presents everything not yet on a remote.
//
// Capital R rather than r because r is this pane's rescan key; nothing else on
// the pane binds R. The help is two words on purpose: the pane's longest
// footer already sits within a few columns of an 80-column terminal, and this
// entry is what makes it wrap onto the second help row the layout reserves.
var landingReviewRangeKey = key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "range"))

// landingRangeSubmitKey and landingRangeCancelKey are the only keys the range
// prompt answers to besides text, and so the only ones its footer names.
// esc cancels rather than m.keys.Back, which also binds backspace: backspace
// must keep editing the field, the same conflict the issue prompt resolves the
// same way.
var (
	landingRangeSubmitKey = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "review"))
	landingRangeCancelKey = key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel"))
)

// landingRangePlaceholder and landingRangeHelp are the prompt's text. They are
// constants so a rendered pane never carries anything from the environment.
// The help says the text is split on spaces because users will reasonably
// expect shell quoting, and there is none: git revisions and flags need none.
const (
	landingRangePlaceholder = "Blank → whole branch"
	landingRangeHelp        = "git diff arguments, split on spaces (no quoting) — e.g. HEAD~2, HEAD~2...HEAD, --staged"
)

// landingMoveKey describes the pane's row cursor in the footer. It is a
// pane-local binding rather than the shared form keys (m.keys.Up/Down) for two
// reasons: those are labelled "prev field"/"next field", which is the wrong
// vocabulary for a list of checkouts, and m.keys.Down BINDS ENTER — so the
// footer claimed enter moved the cursor down while enter actually runs the
// row's action (see updateLanding, which dispatches on msg.Code before it ever
// reaches the act key).
var landingMoveKey = key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑↓", "move"))

// actionVerb names what the act key would actually DO to the row under the
// cursor, for the footer to show instead of a generic "act".
//
// The pane already decided one action per row (classifyLandRow); the footer
// was the last place still describing that as an abstraction. "enter act" made
// the user select a row to find out what would happen — and the actions differ
// enough (one opens an editor and pushes, one creates a PR, one opens a
// browser) that the difference is worth knowing BEFORE pressing the key.
//
// The commit-and-push verb further splits on whether there is anything to
// commit, because "commit + push" on a checkout with a clean tree would
// promise an editor that never opens.
func actionVerb(row landRow) string {
	switch row.Action {
	case landActionCommitAndPush:
		if row.Checkout.Dirty > 0 {
			return "commit + push"
		}
		return "push"
	case landActionOpenDraftPR:
		return "open draft PR"
	case landActionOpenInBrowser:
		return "open in browser"
	case landActionPublish:
		// "publish", not "publish to drupal.org": the ROW one line above
		// already says where it publishes to, and the footer is a key legend
		// rather than a sentence. The long form cost 14 columns that an
		// 80-column terminal does not have — with it, the footer wrapped to a
		// second line, taking a row the pane never budgeted for and pushing
		// content off the bottom.
		return "publish"
	default:
		return ""
	}
}

// landingActBinding is landingActKey relabelled with the focused row's actual
// verb, or disabled entirely when that row has no action — so the footer never
// advertises a key that would do nothing.
func (p landingPane) landingActBinding() key.Binding {
	if p.cursor < 0 || p.cursor >= len(p.rows) {
		return landingActKey
	}
	verb := actionVerb(p.rows[p.cursor])
	if verb == "" {
		b := key.NewBinding(key.WithKeys("enter", "o"), key.WithHelp("enter", "act"))
		b.SetEnabled(false)
		return b
	}
	return key.NewBinding(key.WithKeys("enter", "o"), key.WithHelp("enter", verb))
}

// updateLanding handles keys on the Landing pane: up/down move the row
// cursor, the act key runs the row's action (if any), and Back returns to
// the board without disturbing anything in flight (a dispatched action
// keeps running in the job registry exactly like a file transfer would).
//
// A pending drupal.org publish flow (m.landing.publish != nil) is checked
// FIRST and takes over every key, exactly the way m.confirm takes over the
// board and progress screens (updateConfirm) — the row list underneath is
// frozen until the flow is cancelled or completes.
//
// m.confirm is checked SECOND, and the order between those two is a safety
// property rather than a style choice. The publish flow owns a text input
// (its issue-number prompt), so letting a confirmation that arrived while the
// user was mid-keystroke jump the queue would route their typing into a
// destructive action — a "y" meant for an issue number answering a `git reset
// --hard` prompt they never saw. The confirmation is state, not an event: it
// simply waits, and lands the moment the flow closes.
//
// Everything below this point was previously unreachable while a confirmation
// was pending — see landingView for the other half of that bug.
func (m model) updateLanding(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.landing.publish != nil {
		return m.updateLandingPublish(msg)
	}
	// Ahead of m.confirm for the same reason the publish flow is: the range
	// prompt is a text field, and a confirmation that arrived mid-keystroke
	// must not take the user's typing as its answer.
	if m.landing.rangeInput != nil {
		return m.updateLandingRange(msg)
	}
	if m.confirm != nil {
		return m.updateConfirm(msg)
	}
	switch msg.Code {
	case tea.KeyUp:
		if m.landing.cursor > 0 {
			m.landing.cursor--
		}
		return m, nil
	case tea.KeyDown:
		if m.landing.cursor < len(m.landing.rows)-1 {
			m.landing.cursor++
		}
		return m, nil
	}
	switch {
	case key.Matches(msg, m.keys.Back):
		// Leaving the pane deliberately does NOT cancel the review.
		//
		// This used to cancel, and the cost was found the way these things
		// are: a reviewer reading a diff wanted a shell in the guest to go
		// look at something, and `S` lives on the BOARD — so the only route
		// to it was esc, which silently killed the review they were in the
		// middle of. Stepping away from a pane is not a decision to throw
		// away work; a review runs for as long as a human takes to read, and
		// wanting to look at something else during it is the normal case.
		//
		// Nothing is orphaned by staying alive. activeReview lives on the
		// MODEL rather than on this pane precisely so its cancel func and
		// done channel outlive the pane value (see its doc), quit still tears
		// the session down through teardownQuitCmd, and requestQuit now
		// treats a live review as work in flight so quitting asks first.
		// Cancelling is now something the user does on purpose, with the
		// review key on the row being reviewed.
		m.landing.rangeInput = nil
		m.view = viewBoard
		return m, nil
	case key.Matches(msg, landingActKey):
		cmd := m.runLandingAction()
		return m, cmd
	case key.Matches(msg, landingRefreshKey):
		if m.landing.scanning {
			return m, nil // one in flight already; a second would race it
		}
		m.landing.scanning = true
		return m, landRefreshCmd(m.sweeps, m.landing.scope, m.landing.vmName)
	case key.Matches(msg, landingReviewKey):
		// The same key both starts and stops, decided by whether the row
		// under the cursor is the one being reviewed — which is the row that
		// says "reviewing…", so the footer and the row agree about what v
		// will do.
		if m.cancelFocusedReview() {
			return m, nil
		}
		cmd := m.runLandingReview()
		return m, cmd
	case key.Matches(msg, landingCleanReviewKey):
		m.confirmCleanReview()
		return m, nil
	case key.Matches(msg, landingReviewRangeKey):
		cmd := m.openLandingRange()
		return m, cmd
	}
	return m, nil
}

// openLandingRange opens the review-range prompt for the row under the
// cursor. It refuses up front, rather than at submit, when a review is already
// in flight: a prompt that accepted a range only to report that nothing could
// start would waste the typing.
func (m *model) openLandingRange() tea.Cmd {
	if m.landing.cursor < 0 || m.landing.cursor >= len(m.landing.rows) {
		return nil // empty sweep: nothing under the cursor to review
	}
	if m.reviewInFlight() {
		return nil
	}
	ti := newRangeInput()
	m.landing.rangeInput = &ti
	return textinput.Blink
}

// updateLandingRange routes keys while the range prompt is open: every key
// but enter and esc is text, so a q, v or r typed into a range edits it rather
// than running the verb it names elsewhere.
func (m model) updateLandingRange(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, landingRangeCancelKey):
		m.landing.rangeInput = nil
		return m, nil
	case key.Matches(msg, landingRangeSubmitKey):
		// strings.Fields and nothing more: the arguments reach the review
		// server as argv elements, never through a shell, so quoting would be
		// a promise with nothing behind it. A blank entry yields no arguments,
		// which is exactly the review v starts.
		args := strings.Fields(m.landing.rangeInput.Value())
		m.landing.rangeInput = nil
		cmd := m.startLandingReview(false, args)
		return m, cmd
	}
	var cmd tea.Cmd
	*m.landing.rangeInput, cmd = m.landing.rangeInput.Update(msg)
	return m, cmd
}

// newRangeInput builds the review-range prompt's text input, sized like the
// issue input for the reason newIssueInput documents: without a width the
// placeholder renders as its first character alone.
func newRangeInput() textinput.Model {
	ti := textinput.New()
	ti.Placeholder = landingRangePlaceholder
	ti.CharLimit = 256
	ti.SetWidth(44)
	ti.Focus()
	return ti
}

// landingHelp is the Landing pane's footer. The act key carries the focused
// row's REAL verb (see landingActBinding), so the footer answers "what happens
// if I press enter" without the user having to press it.
func (m model) landingHelp() []key.Binding {
	// The range prompt owns every key while it is open (updateLanding checks it
	// ahead of m.confirm), so it owns the footer ahead of the confirmation too.
	if m.landing.rangeInput != nil {
		return []key.Binding{landingRangeSubmitKey, landingRangeCancelKey}
	}
	// A pending confirmation owns the keys (updateLanding), so it owns the help
	// bar too — offering "move/act/refresh" beside a prompt that answers none of
	// them is how a live overlay comes to look like a dead one. Mirrors
	// progressHelp.
	if m.confirm != nil {
		return []key.Binding{m.keys.Confirm, m.keys.Cancel}
	}
	return []key.Binding{
		landingMoveKey,
		m.landing.landingActBinding(),
		landingRefreshKey,
		m.landingReviewBinding(),
		m.landingReviewRangeBinding(),
		m.landingCleanReviewBinding(),
		m.keys.Back,
	}
}

// scanLabel is the pane header's freshness line: how old the rows on screen
// are, and how to replace them.
//
// The pane reads a cache the background sweep refreshes about every 60s. With
// no age shown, three-second-old and three-minute-old data looked identical —
// which matters most right after the user has committed or pushed inside the
// VM's own shell, exactly when they are most likely to be looking at the pane
// and least likely to be seeing the truth.
func (p landingPane) scanLabel(now time.Time) string {
	if p.scanning {
		return "rescanning…"
	}
	if p.sweptAt.IsZero() {
		// No sweep has ever completed for this VM: say so rather than
		// rendering a nonsense age off a zero time.
		return "not scanned yet · r to scan"
	}
	return "scanned " + formatAgo(now.Sub(p.sweptAt)) + " · r to rescan"
}

// ghModeLabel is the pane header's gh-mode line: graceful degradation is only
// honest if the pane surfaces which mode it is actually in, so this line
// always says so rather than letting a degraded pane look like a full one.
//
// The two degraded modes are named SEPARATELY and each carries its own fix.
// They used to share one "gh: unavailable" line, which read as "you don't have
// gh" to someone who demonstrably did: gh is exec'd directly, argv-only, so a
// credential that lives in a shell alias or wrapper (the 1Password shell
// plugin, and other credential injectors) is invisible to it even though the
// same command works when typed at a prompt. Saying "not authenticated" and
// naming `gh auth login` points at the actual gap instead of denying the
// binary exists.
//
// With checkouts on two GitHub hosts the line is about the first one gh cannot
// serve, since that is the one with something to fix.
func (p landingPane) ghModeLabel() string {
	var host string
	var a landgh.Availability
	for _, h := range p.ghHosts() {
		got, checked := p.gh[h]
		if !checked {
			return "checking host gh…"
		}
		host, a = h, got
		if !a.OK() {
			break
		}
	}
	switch {
	case a.OK():
		return "gh: available — Open draft PR creates it directly"
	case !a.Installed:
		return "gh: not installed — Open draft PR opens the compare URL in your browser"
	case host != landgh.GitHubHost:
		return fmt.Sprintf("gh: not signed in to %s (run `gh auth login --hostname %s`) — ", host, host) +
			"Open draft PR opens the compare URL in your browser"
	case a.ViaOnePassword:
		// Their gh is fine and their token is in 1Password — telling them to
		// run `gh auth login` would send them to fix the wrong thing.
		return "gh: 1Password did not authorize (unlock 1Password, or export GH_TOKEN) — " +
			"Open draft PR opens the compare URL in your browser"
	default:
		return "gh: not authenticated (run `gh auth login`, or export GH_TOKEN) — " +
			"Open draft PR opens the compare URL in your browser"
	}
}

// styleForLandRow picks a row's colour by its Kind: amber for the actionable
// "pushed, no PR" and "publish to drupal.org" rows (the same warn vocabulary
// the tile badge uses), green for an existing PR, red/at-risk styling for
// unpushed/dirty, and the plain dim status colour for everything else
// (local-only, other-forge, drupal.org-with-no-PAT, and nothing-to-land —
// all states, not warnings).
func styleForLandRow(k landRowKind) lipgloss.Style {
	switch k {
	case landRowPushedNoPR, landRowDrupalOrgPublish:
		return warnStyle
	case landRowPushedHasPR:
		return okStyle
	case landRowAtRisk:
		return errStyle
	default:
		return statusStyle
	}
}

// landingView renders the pane: a title naming the VM, the gh-mode line, and
// one line per row (a worktree indented under its parent repo), the cursor
// marked, styled by state, and the footer.
//
// A pending drupal.org publish flow takes over the WHOLE pane rather than
// overlaying one line on top of the row list (contrast m.confirm's overlay,
// confirmView): the confirmation it must show — every commit, its files, and
// its destination — is fundamentally multi-line, and clipping it to fit
// beside the row list would defeat the reason it exists.
//
// m.confirm gets that one-line overlay here, above the footer, exactly as the
// board renders it. Without it this pane was the one screen that could RAISE a
// confirmation it could not show: handleLandingSync sets m.confirm after a
// publish, and a user who had navigated back to this pane while the job
// finished saw nothing at all — the post-publish offer to adopt the published
// commits was set in the model, invisible, and unanswerable until they
// happened to return to the board.
func (m model) landingView() string {
	if m.landing.publish != nil {
		return m.landingPublishView()
	}
	cw := m.layout.ContentWidth
	var b strings.Builder
	b.WriteString(titleStyle.Render("Landing: " + m.landing.vmName))
	b.WriteString("\n\n")
	b.WriteString(hintStyle.Width(cw).Render(m.landing.ghModeLabel()))
	b.WriteString("\n")
	b.WriteString(hintStyle.Width(cw).Render(m.landing.scanLabel(time.Now())))
	b.WriteString("\n\n")

	if len(m.landing.rows) == 0 {
		b.WriteString(statusStyle.Render("No git checkouts discovered yet — the sweep runs about every 60s."))
		b.WriteString("\n")
	}
	for i, row := range m.landing.rows {
		cursor := "  "
		if i == m.landing.cursor {
			cursor = "> "
		}
		prefix := ""
		if row.Indent {
			prefix = "  └─ "
		}
		branch := row.Checkout.DisplayBranch()
		if branch == "" {
			branch = "(detached)"
		}
		label := row.Label
		if row.Checkout.Path != "" && row.Checkout.Path == m.review.path &&
			m.review.isFor(m.landing.scope, m.landing.vmName) {
			// Overlaid at RENDER time rather than folded into classifyLandRow:
			// review-in-progress is session state (see activeReview's doc), not
			// a property of the checkout classifyLandRow's pure mapping reasons
			// about, and every row kind can be under review — even one
			// classifyLandRow would otherwise label "nothing to land".
			//
			// The URL is shown once known rather than claiming "browser open":
			// Session.Run's browser-open is best-effort and simply fails on a
			// headless workstation, so promising a browser that never appeared
			// — with no URL anywhere — left the session unreachable.
			if m.review.url != "" {
				// The visible URL may be clipped at narrow widths, but an OSC 8
				// target must retain the complete session key. reviewURLWriter
				// accepts only the session's locally validated loopback URL.
				label = "reviewing… " + osc8Link(m.review.url, m.review.url)
			} else {
				label = "reviewing…"
			}
		}
		line := fmt.Sprintf("%s%s%s (%s) — %s", cursor, prefix, row.Checkout.DisplayPath(), branch, label)
		b.WriteString(m.clipLine(styleForLandRow(row.Kind).Render(line)))
		b.WriteString("\n")
	}

	switch {
	case m.landing.rangeInput != nil:
		// Drawn where the confirmation overlay goes, and in its place: the
		// prompt owns the keys, so a confirmation raised meanwhile waits
		// unseen rather than showing beside a field that would swallow its
		// answer.
		b.WriteString("\n")
		b.WriteString(hintStyle.Width(cw).Render(landingRangeHelp))
		b.WriteString("\n")
		b.WriteString(m.landing.rangeInput.View())
		b.WriteString("\n")
	case m.confirm != nil:
		b.WriteString("\n" + m.confirmView())
	}
	b.WriteString("\n" + m.footerView(m.landingHelp()))
	return appStyle.Render(b.String())
}

// --- drupal.org publish: an issue-number prompt, a resolve step, and task 4's
// confirmation — all delegated to internal/drupalorg, never re-derived here. -

// drupalOrgActions is the seam over internal/drupalorg's PAT check and
// network calls that the Landing pane's publish flow acts through, mirroring
// ghActions one layer down: a test fakes every drupal.org round trip rather
// than reading a real token file or contacting git.drupalcode.org.
// newDrupalOrgActions (below) is model.New's default (m.drupalOrgActions).
type drupalOrgActions interface {
	// TokenAvailable reports whether a workstation drupal.org PAT is on file
	// (drupalorg.LoadToken, recognizing drupalorg.ErrNoToken) — without ever
	// handing the token itself back to this package. See landingPane.tokenAvailable.
	TokenAvailable() bool
	// ResolveFork looks up the drupal.org issue fork at forkPath, anonymously.
	ResolveFork(ctx context.Context, forkPath string) (*drupalorg.ProjectInfo, error)
	// BaseTip returns the tip commit of branch on the CANONICAL parent
	// project at path, anonymously — what the change-set collection excludes
	// against, alongside the fork branch itself. Deliberately the parent's
	// copy of that branch and not the issue fork's: a fork's base branch is
	// not auto-synced and in practice never synced by hand, so excluding
	// against it would leave every base-branch commit since the fork was
	// created looking like this contributor's unpublished work. See
	// drupalorg.Client.BranchTip.
	BaseTip(ctx context.Context, path, branch string) (string, error)
	// IssueTitle returns the merge-request title issue nid warrants for
	// module, or "" when drupal.org cannot vouch for one. It returns no
	// error by design — see drupalorg.LookupIssueTitle: a title is a
	// convenience, and no failure of it may fail a publish.
	IssueTitle(ctx context.Context, module string, nid int) string
	// Publish replays cs onto dest and opens or reuses its merge request.
	Publish(ctx context.Context, dest drupalorg.Destination, cs drupalorg.ChangeSet) (drupalorg.Result, error)
}

// drupalOrgClient is the production drupalOrgActions, built once in New()
// exactly the way landgh.New() backs ghActions.
type drupalOrgClient struct {
	client *drupalorg.Client
	pub    *drupalorg.Publisher
}

// newDrupalOrgActions builds the production drupalOrgActions.
func newDrupalOrgActions() drupalOrgActions {
	// Config{} carries no BaseURL override, so this parses the package's own
	// fixed default (drupalorg's defaultBaseURL) and cannot fail.
	c, _ := drupalorg.New(drupalorg.Config{})
	return &drupalOrgClient{client: c, pub: drupalorg.NewPublisher(c)}
}

func (d *drupalOrgClient) TokenAvailable() bool {
	_, err := drupalorg.LoadToken()
	return err == nil
}

func (d *drupalOrgClient) ResolveFork(ctx context.Context, forkPath string) (*drupalorg.ProjectInfo, error) {
	return d.client.Project(ctx, forkPath)
}

func (d *drupalOrgClient) BaseTip(ctx context.Context, path, branch string) (string, error) {
	return d.client.BranchTip(ctx, path, branch)
}

func (d *drupalOrgClient) IssueTitle(ctx context.Context, module string, nid int) string {
	return drupalorg.LookupIssueTitle(ctx, d.client, module, nid)
}

func (d *drupalOrgClient) Publish(ctx context.Context, dest drupalorg.Destination, cs drupalorg.ChangeSet) (drupalorg.Result, error) {
	return d.pub.Publish(ctx, dest, cs)
}

// landingPublishStage sequences the drupal.org publish flow: entering the
// issue number, then resolving — in order — the checkout's origin remote and
// upstream branch (guest), its drupal.org fork and that fork's canonical
// parent base-branch tip (anonymous network reads) into a Destination, and
// finally its change set (guest) into a rendered confirmation, before
// awaiting the user's explicit yes/no on that confirmation. Nothing is
// published until the LAST stage's 'y' — see confirmLandingPublish. All
// three resolve steps share ONE publishResolving stage; only their own async
// messages (landingRemoteInfoMsg, landingForkMsg, landingCollectMsg)
// distinguish where the flow actually is.
//
// The fork step precedes collection rather than following it, which is the
// reverse of how this flow first shipped: collection excludes the canonical
// project's base branch as well as the fork branch, and neither is known
// until the fork has resolved. See handleLandingFork.
type landingPublishStage int

const (
	publishAskIssue landingPublishStage = iota
	publishResolving
	publishConfirm
)

// landingPublish is the Landing pane's in-flight publish flow for one row —
// nil except while it is active (landingPane.publish). It never itself
// resolves a fork, collects a change set, guards a destination, or calls
// drupal.org: every one of those is delegated to internal/drupalorg (through
// drupalOrgActions) and internal/provider (for the read-only guest
// collection); this struct only sequences their results.
type landingPublish struct {
	checkout   checkouts.Checkout
	stage      landingPublishStage
	issueInput textinput.Model
	// err is set on a resolve failure and shown back on the issue-number
	// prompt, which is also where the flow returns to on failure — the user
	// can retry, or press esc to give up, without losing the checkout it was
	// about.
	err string

	// cancel aborts the resolve step currently in flight. Every step runs
	// under its own bounded context (stepContext), so a guest that never
	// answers fails in finite time instead of pinning the flow on
	// "resolving…" forever, and esc at that stage kills the guest command
	// (exec.CommandContext) rather than abandoning it to run on — the flow's
	// two guest reads are subprocesses, and dropping the pointer to a
	// subprocess does not stop it.
	//
	// It is only ever set and called from the Bubble Tea update loop (never
	// from the tea.Cmd goroutines, which just consume the context), so no
	// synchronisation is needed here.
	cancel context.CancelFunc

	module string
	issue  int
	// upstream is the checkout's upstream tracking ref, resolved by the
	// flow's FIRST step and held here because the issue prompt now sits
	// AFTER that step rather than before it: when the remote turns out to be
	// a canonical project, the prompt is shown and its submission must
	// continue straight to the change-set collection instead of re-reading
	// the guest for a fact already in hand. Empty means "not resolved yet"
	// — which is also how the retry path recognises that a failed first step
	// has to be run again rather than resumed (see submitLandingIssue).
	upstream string
	dest     drupalorg.Destination
	cs       drupalorg.ChangeSet
	// text is drupalorg.RenderConfirmation's output verbatim — the plan
	// requires that neither surface build the confirmation twice in two
	// idioms, so the CONTENT comes from internal/drupalorg and only this
	// view's framing (the title, the footer) is the pane's own.
	text string
}

// The publish flow's two guest reads — the checkout's remote URL and
// upstream ref, then its change set — go through internal/drupalorg's
// BuildRemoteInfoCommand/ParseRemoteInfo and BuildCollectCommand/ParseCollect,
// executed by provider.RunCaptured. All three used to be private copies here,
// duplicating cmd/sandbar/publish.go's, and the two copies had already drifted in
// their error text; the plan requires resolution logic to live once so the two
// surfaces cannot derive a destination differently. drupalorg builds and parses
// but never execs, which is what keeps that package free of process plumbing.

// landingPublishStepTimeout bounds each of the publish flow's three resolve
// steps. Generous — a change-set collection reads every touched blob out of
// a guest over ssh — but finite: without it a wedged guest or a hung API
// call leaves the pane on "resolving…" with no result ever arriving.
const landingPublishStepTimeout = 5 * time.Minute

// stepContext starts the next resolve step's bounded context, cancelling any
// previous one. Called only from the update loop — see landingPublish.cancel.
func (p *landingPublish) stepContext() context.Context {
	p.stopStep()
	ctx, cancel := context.WithTimeout(context.Background(), landingPublishStepTimeout)
	p.cancel = cancel
	return ctx
}

// stopStep cancels the resolve step in flight, if any, killing the guest
// command it is blocked on. Idempotent, so every path that leaves a resolve
// stage — a failure, a success, or the user's esc — can call it.
func (p *landingPublish) stopStep() {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
}

// startLandingPublish opens the drupal.org publish flow for c by resolving
// the checkout's own origin remote FIRST, before asking the user anything.
// A developer working an issue clones that issue's fork, so their remote is
// "issue/<module>-<nid>" and already names the issue being published to;
// drupalorg.TargetFromRemoteURL reads it back out, and the issue prompt is
// shown only for the case the remote genuinely cannot answer — a checkout
// cloned from the canonical "project/<module>" repository. See
// handleLandingRemoteInfo, which is where that branch is taken.
//
// Nothing is resolved beyond that read, and nothing is published, until the
// flow reaches publishConfirm and the user presses 'y' — see
// updateLandingPublish. Deriving the issue removes a question, never a
// confirmation: the destination it derives is still rendered in full and
// still has to be accepted.
func (m *model) startLandingPublish(c checkouts.Checkout) tea.Cmd {
	m.landingPublishEpoch++
	p := &landingPublish{checkout: c, stage: publishResolving, issueInput: newIssueInput()}
	m.landing.publish = p
	return resolveRemoteInfoCmd(p.stepContext(), m.provFor(m.landing.scope), m.landing.vm, c.Path, m.landingPublishEpoch)
}

// newIssueInput builds the issue-number prompt's text input.
//
// SetWidth is not cosmetic here and must not be dropped: bubbles' textinput
// sizes its placeholder buffer to Width()+1 runes, so an input left at the
// zero width renders a 23-character placeholder as its first character alone
// — the prompt read "> d", the first letter of "drupal.org issue number",
// which looks for all the world like a stray keystroke sitting in the field.
// Every other text input in sandbar (form.go, profilesview.go) sets a width for
// this reason; this one is no different.
func newIssueInput() textinput.Model {
	ti := textinput.New()
	ti.Placeholder = "drupal.org issue number"
	// Room for a pasted issue URL, not just the seven digits of a node ID —
	// parseIssueRef accepts one, and a CharLimit that truncated it would
	// silently turn the paste into a wrong number rather than a rejected one.
	ti.CharLimit = 128
	ti.SetWidth(44)
	ti.Focus()
	return ti
}

// issueRefRe matches what someone can reasonably put in the issue prompt: a
// bare node ID, a "#"-prefixed one, or a drupal.org issue URL — whose node
// ID is always its last path segment
// ("https://www.drupal.org/project/<module>/issues/<nid>"). Pasting the URL
// straight from the browser is the natural gesture once paste works at all,
// and re-typing seven digits out of a URL already on the clipboard is
// exactly the busywork this flow is trying to remove.
//
// It is anchored at BOTH ends deliberately. A pattern that merely found
// digits somewhere in the input would happily read an issue number out of a
// string that is not an issue reference at all, and the cost of guessing
// wrong here is a public write to the wrong issue's fork.
var issueRefRe = regexp.MustCompile(`^(?:#|https?://\S+/)?([0-9]+)/?$`)

// parseIssueRef reads a drupal.org issue node ID out of what the user
// entered. It VALIDATES rather than sanitises, in the same spirit as
// drupalorg.ForkPath: anything that is not one of the accepted shapes is
// refused outright rather than scavenged for digits.
func parseIssueRef(raw string) (int, bool) {
	m := issueRefRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// backToIssuePrompt returns the flow to the issue-number prompt with reason
// shown, from wherever it failed. Every resolve step's failure path goes
// through here so they cannot drift apart in what they leave behind.
//
// The already-known issue is written back into the field rather than the
// field being left blank: when the issue was DERIVED from the remote the
// user never typed it, so a blank prompt after (say) "no issue fork at
// issue/foo-123" would ask them to supply a number without showing them the
// one that just failed. Seeding it also makes the prompt the flow's override
// for a derived issue — the only way to aim at a different one from the TUI.
func (p *landingPublish) backToIssuePrompt(reason string) tea.Cmd {
	p.err = reason
	p.stage = publishAskIssue
	if p.issue > 0 {
		p.issueInput.SetValue(strconv.Itoa(p.issue))
	}
	return tea.Batch(p.issueInput.Focus(), textinput.Blink)
}

// updateLandingPublish routes keys while the drupal.org publish flow is
// active, taking over from updateLanding exactly the way updateConfirm takes
// over the board and progress screens: checked FIRST, and every stage but
// the last (publishConfirm) can only advance or cancel — nothing is
// published before the user has seen and accepted the rendered confirmation.
func (m model) updateLandingPublish(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := m.landing.publish
	switch p.stage {
	case publishAskIssue:
		// esc (not m.keys.Back, which also binds backspace) cancels: backspace
		// must keep editing the field, exactly like updateDest's destination
		// prompt (transfer.go) faces the same conflict for the same reason.
		if msg.Code == tea.KeyEsc {
			p.stopStep()
			m.landing.publish = nil
			return m, nil
		}
		if key.Matches(msg, m.keys.Submit) {
			return m.submitLandingIssue()
		}
		var cmd tea.Cmd
		p.issueInput, cmd = p.issueInput.Update(msg)
		return m, cmd
	case publishResolving:
		if msg.Code == tea.KeyEsc {
			// Cancels the resolve in flight — which kills the guest command
			// it is blocked on rather than leaving it running — and if its
			// result still lands, the nil-flow check in
			// handleLandingRemoteInfo/handleLandingCollect/handleLandingFork
			// drops it.
			p.stopStep()
			m.landing.publish = nil
		}
		return m, nil
	case publishConfirm:
		switch {
		case key.Matches(msg, m.keys.Confirm): // 'y'
			return m.confirmLandingPublish()
		case key.Matches(msg, m.keys.Cancel): // 'n' / esc
			p.stopStep()
			m.landing.publish = nil
			return m, nil
		}
		return m, nil
	}
	return m, nil
}

// submitLandingIssue validates the entered issue number and, if it checks
// out, advances the flow to resolving: resolving the checkout's origin
// remote and upstream branch from the guest (resolveRemoteInfoCmd), which in
// turn drives the change-set collection and the module derivation. No
// destination, guard, or payload logic lives here — only sequencing.
func (m model) submitLandingIssue() (tea.Model, tea.Cmd) {
	p := m.landing.publish
	n, ok := parseIssueRef(p.issueInput.Value())
	if !ok {
		p.err = "enter a drupal.org issue number, or paste its issue URL"
		return m, nil
	}
	p.issue = n
	p.err = ""
	p.stage = publishResolving
	if p.upstream == "" {
		// The first step never completed (it failed, and the prompt is where
		// the flow parks a failure), so there is no remote or upstream in
		// hand to resume from: run it again. The re-run's own result decides
		// the module, and leaves the issue just entered alone unless the
		// remote turns out to name a fork of its own.
		return m, resolveRemoteInfoCmd(p.stepContext(), m.provFor(m.landing.scope), m.landing.vm, p.checkout.Path, m.landingPublishEpoch)
	}
	return m, m.startForkResolution(p)
}

// startForkResolution begins the resolve chain's drupal.org half, from a
// module and issue the flow has already settled. Both entry points into that
// half — the issue prompt's submission and the remote-info step that skipped
// the prompt — go through here so neither can derive a fork path the other
// way, the same "resolution logic lives once" rule the CLI and the TUI
// already share at the package boundary.
//
// It is the step collection now WAITS on rather than the step that follows
// collection; see handleLandingFork for why that order is load-bearing.
func (m *model) startForkResolution(p *landingPublish) tea.Cmd {
	forkPath, err := drupalorg.ForkPath(p.module, p.issue)
	if err != nil {
		return p.backToIssuePrompt(err.Error())
	}
	return resolveForkCmd(p.stepContext(), m.drupalOrgActions, p.module, p.issue, forkPath, m.landingPublishEpoch)
}

// resolveRemoteInfoCmd runs originAndUpstreamExpr in the guest and reports
// the result as a landingRemoteInfoMsg.
func resolveRemoteInfoCmd(ctx context.Context, prov provider.Provider, v vm.VM, path string, epoch uint64) tea.Cmd {
	return func() tea.Msg {
		out, err := provider.RunCaptured(ctx, prov, v, path, drupalorg.BuildRemoteInfoCommand())
		if err != nil {
			return landingRemoteInfoMsg{epoch: epoch, err: fmt.Errorf("resolve remote and upstream branch: %w", err)}
		}
		remoteURL, upstream, err := drupalorg.ParseRemoteInfo(out)
		if err != nil {
			return landingRemoteInfoMsg{epoch: epoch, err: err}
		}
		return landingRemoteInfoMsg{epoch: epoch, remoteURL: remoteURL, upstream: upstream}
	}
}

// handleLandingRemoteInfo folds the guest remote/upstream resolution into
// the flow. This is the step that decides whether the user is asked anything
// at all: drupalorg.TargetFromRemoteURL reads the module out of the remote
// and, when that remote is an issue fork, the issue number with it. With an
// issue in hand the flow goes straight on to the change-set collection
// (collectCmd) against the resolved upstream ref; without one — a checkout
// cloned from the canonical "project/<module>" repository, which names no
// issue — it stops at the prompt and asks.
//
// A number the user typed already (the retry path, where the prompt was
// reached by an earlier failure) is kept unless the remote names a fork of
// its own, in which case the fork's issue wins: it is the repository the
// commits would actually be replayed onto, so it is the more authoritative
// of the two.
//
// On failure it returns to the issue prompt with the reason shown, so the
// user can fix it (or rescan and retry) without starting over.
func (m *model) handleLandingRemoteInfo(msg landingRemoteInfoMsg) tea.Cmd {
	p := m.landing.publish
	if p == nil || msg.epoch != m.landingPublishEpoch {
		return nil // stale: cancelled, or superseded by a later flow
	}
	// This step's result is in hand, so its bounded context has done its job
	// and is released here — every path below either ends the flow's resolve
	// phase or starts the next step's own context.
	p.stopStep()
	if msg.err != nil {
		return p.backToIssuePrompt(msg.err.Error())
	}
	target, err := drupalorg.TargetFromRemoteURL(msg.remoteURL)
	if err != nil {
		return p.backToIssuePrompt(err.Error())
	}
	p.module = target.Module
	p.upstream = msg.upstream
	if target.Issue > 0 {
		p.issue = target.Issue
	}
	if p.issue <= 0 {
		p.err = ""
		p.stage = publishAskIssue
		return tea.Batch(p.issueInput.Focus(), textinput.Blink)
	}
	return m.startForkResolution(p)
}

// collectCmd builds and runs the guest change-set collection
// (drupalorg.BuildCollectCommand/ParseCollect) for path against both bases —
// forkBase, the checkout's upstream tracking ref, and projectBase, the
// canonical project's base-branch tip — and reports the parsed ChangeSet (or
// the failure, including a *drupalorg.MergeCommitsError) as a
// landingCollectMsg.
func collectCmd(ctx context.Context, prov provider.Provider, v vm.VM, path, forkBase, projectBase string, epoch uint64) tea.Cmd {
	return func() tea.Msg {
		script, err := drupalorg.BuildCollectCommand(forkBase, projectBase)
		if err != nil {
			return landingCollectMsg{epoch: epoch, err: err}
		}
		out, err := provider.RunCaptured(ctx, prov, v, path, script)
		if err != nil {
			return landingCollectMsg{epoch: epoch, err: fmt.Errorf("collect change set: %w", err)}
		}
		cs, err := drupalorg.ParseCollect(string(out))
		if err != nil {
			return landingCollectMsg{epoch: epoch, err: err}
		}
		return landingCollectMsg{epoch: epoch, cs: cs}
	}
}

// handleLandingCollect folds a guest collection result into the flow — now
// the LAST resolve step rather than the first, since collection needs the
// canonical base branch the fork resolution before it supplied. On success
// it renders the confirmation against the Destination already built and
// advances to publishConfirm; on failure — including "no commits to
// publish" and a range containing merge commits — it returns the flow to the
// issue prompt with the reason shown, so the user can fix it and retry
// without starting over.
func (m *model) handleLandingCollect(msg landingCollectMsg) tea.Cmd {
	p := m.landing.publish
	if p == nil || msg.epoch != m.landingPublishEpoch {
		return nil // stale: cancelled, or superseded by a later flow
	}
	p.stopStep()
	if msg.err != nil {
		return p.backToIssuePrompt(msg.err.Error())
	}
	if len(msg.cs.Commits) == 0 {
		return p.backToIssuePrompt(fmt.Sprintf(
			"nothing to publish: no commits beyond what %s already holds and what %s's %s branch already carries",
			p.dest.ForkPath, p.dest.ParentPath, p.dest.ParentBranch))
	}
	p.cs = msg.cs
	p.text = drupalorg.RenderConfirmation(p.cs, p.dest)
	p.stage = publishConfirm
	return nil
}

// resolveForkCmd looks up the drupal.org issue fork at forkPath and, in the
// same step, the issue's own title to name the merge request with — both
// anonymous reads against drupal.org, so they belong to one stage of the
// flow rather than two.
//
// The title lookup runs only once the fork has resolved, and its result is
// carried even when empty: an empty title is not a failure but "no better
// title than the branch name is available" (see drupalorg.LookupIssueTitle),
// which handleLandingFork applies as exactly that.
func resolveForkCmd(ctx context.Context, actions drupalOrgActions, module string, issue int, forkPath string, epoch uint64) tea.Cmd {
	return func() tea.Msg {
		fork, err := actions.ResolveFork(ctx, forkPath)
		if err != nil {
			return landingForkMsg{epoch: epoch, forkPath: forkPath, err: err}
		}
		// The parent is read straight off the fork's own forked_from_project
		// rather than waiting for NewDestination to derive it, because the
		// base tip must be in hand before the collection this stage leads
		// into. NewDestination still validates the same fields immediately
		// afterwards (handleLandingFork) and remains the only thing that
		// decides a destination — this reads two of its inputs early, it
		// does not decide anything with them.
		var parent *drupalorg.ForkedFromProject
		if fork != nil {
			parent = fork.ForkedFromProject
		}
		if parent == nil || parent.PathWithNamespace == "" || parent.DefaultBranch == "" {
			return landingForkMsg{epoch: epoch, forkPath: forkPath, err: fmt.Errorf(
				"%s names no canonical parent project with a default branch, so there is no base branch to collect against; "+
					"publication cannot tell your commits apart from the base branch's own", forkPath)}
		}
		baseTip, err := actions.BaseTip(ctx, parent.PathWithNamespace, parent.DefaultBranch)
		if err != nil {
			return landingForkMsg{epoch: epoch, forkPath: forkPath, err: fmt.Errorf(
				"read %s's %s branch: %w", parent.PathWithNamespace, parent.DefaultBranch, err)}
		}
		return landingForkMsg{
			epoch:    epoch,
			forkPath: forkPath,
			fork:     fork,
			baseTip:  baseTip,
			mrTitle:  actions.IssueTitle(ctx, module, issue),
		}
	}
}

// handleLandingFork folds the fork resolution into the flow: on success it
// builds the Destination (drupalorg.NewDestination — never allowing a
// destination outside the issue/ namespace from the TUI, unlike the CLI's
// power-user override) and then fires the change-set collection against it.
// On failure it returns to the issue prompt with the reason shown.
//
// This runs BEFORE collection, where it used to run after. The order is
// load-bearing rather than incidental: collection excludes the canonical
// project's base branch as well as the fork branch, and neither the parent
// project nor its base-branch tip is known until this step has run. The
// visible cost is that a checkout with nothing to publish now pays for an
// anonymous drupal.org read before it is told so.
func (m *model) handleLandingFork(msg landingForkMsg) tea.Cmd {
	p := m.landing.publish
	if p == nil || msg.epoch != m.landingPublishEpoch {
		return nil
	}
	p.stopStep()
	if msg.err != nil {
		return p.backToIssuePrompt(msg.err.Error())
	}
	dest, err := drupalorg.NewDestination(p.module, p.issue, msg.forkPath, msg.fork, false)
	if err != nil {
		return p.backToIssuePrompt(err.Error())
	}
	p.dest = dest.WithMergeRequestTitle(msg.mrTitle).WithRecordedCloneURL(m.landingRecordedCloneURL())
	return collectCmd(p.stepContext(), m.provFor(m.landing.scope), m.landing.vm, p.checkout.Path, p.upstream, msg.baseTip, m.landingPublishEpoch)
}

// landingRecordedCloneURL is the clone URL the host recorded for the pane's VM
// when it was created — the managed index, else the provenance marker the
// member's last refresh already fetched — or "". It feeds only the
// confirmation's module-mismatch warning, the same one `sandbar publish`
// prints (cmd/sandbar's recordedCloneURL), and it reads no guest and makes no
// call: this runs on the update loop.
func (m *model) landingRecordedCloneURL() string {
	return m.landingRecordedProject().CloneURL
}

// landingRecordedProject is the recorded config that names the pane's VM's clone
// URL, from the same two host-side sources, or the zero value.
func (m *model) landingRecordedProject() vm.CreateConfig {
	if m.reg != nil {
		if cfg, ok := m.reg.ConfigInScope(m.landing.vmName, m.landing.scope); ok && cfg.CloneURL != "" {
			return cfg
		}
	}
	if mem, ok := m.memberByScope(m.landing.scope); ok {
		if marker, ok := mem.provenance[m.landing.vmName]; ok {
			return marker.Config
		}
	}
	return vm.CreateConfig{}
}

// publishSyncTarget is what a dispatched publish job leaves behind so that
// its COMPLETION can close the loop the replay opened.
//
// Publication creates new commits on the fork rather than pushing the local
// ones, so the moment the job succeeds the guest checkout's remote-tracking
// ref is stale and its history has no commit in common with what is now
// public (see internal/drupalorg/sync.go). Everything needed to fix that —
// which VM, which checkout, which branch — is known when the job is
// dispatched and gone from the flow by the time it finishes, since
// confirmLandingPublish clears m.landing.publish on its way out. So it is
// recorded here, keyed by the job, and consumed once on provisionDoneMsg.
type publishSyncTarget struct {
	scope  registry.Scope
	vm     vm.VM
	path   string
	branch string
}

// landingSyncMsg carries the post-publish comparison back to the update loop.
type landingSyncMsg struct {
	target publishSyncTarget
	status drupalorg.SyncStatus
	err    error
}

// landingAdoptedMsg reports the result of adopting the published commits.
type landingAdoptedMsg struct {
	path string
	err  error
}

// landingSyncCmd fetches the fork branch in the guest and reports the
// comparison. It runs AFTER the publish job rather than inside it, which is
// what keeps the two independent: a fetch that fails, times out, or finds
// something surprising cannot retroactively mark a successful, unrevocable
// publish as failed.
//
// It writes nothing in the guest — see drupalorg.BuildFetchCommand — so it
// needs no confirmation of its own and is run after every successful publish.
func landingSyncCmd(prov provider.Provider, t publishSyncTarget) tea.Cmd {
	return func() tea.Msg {
		script, err := drupalorg.BuildFetchCommand(t.branch)
		if err != nil {
			return landingSyncMsg{target: t, err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), landingPublishStepTimeout)
		defer cancel()
		out, err := provider.RunCaptured(ctx, prov, t.vm, t.path, script)
		if err != nil {
			return landingSyncMsg{target: t, err: err}
		}
		status, err := drupalorg.ParseSyncStatus(out)
		return landingSyncMsg{target: t, status: status, err: err}
	}
}

// landingAdoptCmd resets the checkout onto the fork's published commits. It
// is reached ONLY from the confirmation overlay handleLandingSync raises, and
// the script it runs re-checks in the guest that the tree is still clean and
// the content still matches before it moves anything — see
// drupalorg.BuildResetCommand for why that second check is not redundant.
func landingAdoptCmd(prov provider.Provider, t publishSyncTarget) tea.Cmd {
	return func() tea.Msg {
		script, err := drupalorg.BuildResetCommand(t.branch)
		if err != nil {
			return landingAdoptedMsg{path: t.path, err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), landingPublishStepTimeout)
		defer cancel()
		_, err = provider.RunCaptured(ctx, prov, t.vm, t.path, script)
		return landingAdoptedMsg{path: t.path, err: err}
	}
}

// handleLandingSync reports where the checkout stands after a publish and,
// when adopting the published commits is safe, raises the app's ordinary
// confirmation overlay for it.
//
// The overlay is the right shape for this and a new bespoke prompt would be
// the wrong one: this is a destructive, VM-scoped action needing one yes,
// which is exactly what m.confirm is for everywhere else in sand. It is answerable
// from every screen the finished publish can leave the user on: the progress
// screen it opened (updateProgress), the board that screen's esc returns to
// (updateBoard), and the Landing pane they may have navigated back to
// (updateLanding). All three hand off to updateConfirm and render confirmView,
// so the offer lands where they already are rather than waiting somewhere
// they are not.
//
// A failure is logged, never raised: the publish it followed has already
// succeeded, and a stale ref is not worth a scary dialog.
func (m *model) handleLandingSync(msg landingSyncMsg) tea.Cmd {
	if msg.err != nil {
		m.logWarn("published, but could not refresh " + guesttext.Name(msg.target.path) + " against the fork: " + guesttext.Err(msg.err))
		return nil
	}
	m.logMsg("published: " + msg.status.Summary())
	if !msg.status.CanAdopt() {
		// Named rather than left as silence, matching the CLI's syncCheckout.
		// The summary above says what the checkout looks like; without this
		// line nothing says that the state SUPPRESSED an offer, so a user who
		// expected the prompt is left unable to tell "not offered" from "not
		// implemented" — which is exactly how this was first reported.
		m.logMsg("not offering to adopt the published commits — see the message above")
		return nil
	}
	t := msg.target
	m.confirm = &confirmState{
		prompt:  "Reset " + guesttext.Name(t.path) + " onto the published commits?",
		run:     landingAdoptCmd(m.provFor(t.scope), t),
		working: "adopting the published commits in " + guesttext.Name(t.path) + "…",
		scope:   t.scope,
		vmName:  t.vm.Name,
	}
	return nil
}

// confirmLandingPublish dispatches the resolved publish as a job, exactly
// like every other landing action (runLandingAction) — the only difference is
// that its Destination/ChangeSet were resolved ahead of time, by this flow,
// rather than read straight off the row. Reached ONLY from the 'y' key on
// publishConfirm: cancelling (or never reaching this stage) publishes
// nothing.
func (m model) confirmLandingPublish() (tea.Model, tea.Cmd) {
	p := m.landing.publish
	c, dest, cs := p.checkout, p.dest, p.cs
	p.stopStep()
	m.landing.publish = nil

	jk := landKey(m.landing.scope, m.landing.vmName)
	title := "Publish to drupal.org: " + c.OrgRepo + " -> " + dest.ForkPath
	cmd, started := m.beginStream(jk, title, landPublishRun(m.drupalOrgActions, dest, cs))
	if started {
		m.focusJob(jk)
		// Recorded only for a job that actually started: a refused dispatch
		// publishes nothing, so there is nothing for its completion to sync.
		if m.publishSync == nil {
			m.publishSync = make(map[jobKey]publishSyncTarget)
		}
		m.publishSync[jk] = publishSyncTarget{
			scope:  m.landing.scope,
			vm:     m.landing.vm,
			path:   c.Path,
			branch: dest.Branch,
		}
	}
	return m, cmd
}

// landPublishRun is the publish flow's streamFunc: it calls
// drupalOrgActions.Publish (internal/drupalorg's Publisher, doing every
// authenticated write) and writes its Result out in full, whether or not it
// also returns an error — a partial run (some commits landed, one failed,
// the rest never attempted) must never render as a plain success or a plain
// failure, only as its own precise report. See writePublishResult.
func landPublishRun(actions drupalOrgActions, dest drupalorg.Destination, cs drupalorg.ChangeSet) streamFunc {
	return func(ctx context.Context, out io.Writer) error {
		fmt.Fprintf(out, "publishing %d commit(s) to %s (branch %q)…\n", len(cs.Commits), dest.ForkPath, dest.Branch)
		res, err := actions.Publish(ctx, dest, cs)
		writePublishResult(out, res)
		return err
	}
}

// writePublishResult writes one line per commit result — landed (with its
// SHA), already present, failed, or never attempted — plus any warnings and
// the merge request outcome. This is what makes a partial failure legible
// rather than a bare "error": every commit's fate is named, in order.
func writePublishResult(out io.Writer, res drupalorg.Result) {
	for _, c := range res.Commits {
		switch c.Status {
		case drupalorg.CommitLanded:
			fmt.Fprintf(out, "  [%d/%d] landed as %s: %s\n", c.Index+1, len(res.Commits), c.SHA, c.Subject)
		case drupalorg.CommitAlreadyPresent:
			fmt.Fprintf(out, "  [%d/%d] already present (%s): %s\n", c.Index+1, len(res.Commits), c.SHA, c.Subject)
		case drupalorg.CommitFailed:
			fmt.Fprintf(out, "  [%d/%d] FAILED: %s: %v\n", c.Index+1, len(res.Commits), c.Subject, c.Err)
		case drupalorg.CommitNotAttempted:
			fmt.Fprintf(out, "  [%d/%d] not attempted: %s\n", c.Index+1, len(res.Commits), c.Subject)
		}
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(out, "warning: %s\n", w)
	}
	if res.MergeRequest != nil {
		verb := "already open"
		if res.MergeRequestOpened {
			verb = "opened"
		}
		fmt.Fprintf(out, "merge request %s: %s\n", verb, res.MergeRequest.WebURL)
	}
}

// landingPublishHelp returns the footer bindings for the publish flow's
// current stage — the SAME app-wide Submit/Back and Confirm/Cancel bindings
// every other prompt and confirmation in sandbar uses (transfer.go's
// destination prompt, m.confirm's overlay), so the publish flow's idiom is
// never a bespoke one.
func (m model) landingPublishHelp() []key.Binding {
	switch m.landing.publish.stage {
	case publishAskIssue:
		return []key.Binding{m.keys.Submit, m.keys.Back}
	case publishResolving:
		// The resolve stage is where the flow now OPENS — the checkout's
		// remote is read before the user is asked anything — so it is the
		// first screen shown rather than one passed through after a
		// submission. A footer with nothing in it would leave that screen
		// looking like it had no way out, and esc is the way out (it also
		// kills the guest command in flight; see updateLandingPublish).
		return []key.Binding{m.keys.Back}
	case publishConfirm:
		return []key.Binding{m.keys.Confirm, m.keys.Cancel}
	default:
		return nil
	}
}

// clipPublishText fits the confirmation text to the pane: every line is
// truncated to the content width, and the block as a whole to the rows left
// over once the title, the y/n prompt, and the footer have taken theirs,
// with a marked count of what did not fit.
//
// It exists because RenderConfirmation renders a file's content IN FULL (up
// to 2000 lines per action, of unbounded width) and this view has no
// viewport to scroll it in: unclipped, a confirmation of any real size
// pushes its own "[y] yes [n] cancel" line and the footer off the bottom of
// the screen, so the human is asked to approve a permanent public write by a
// screen that no longer shows the question. Marking the elision — and
// pointing at the CLI, which prints the whole thing — is the honest version
// of "shows everything" the pane can actually deliver.
func (m model) clipPublishText(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	// Rows this view spends on anything but the text: the title, the blank
	// line under it, the blank line and the prompt below the text, and the
	// blank line and the footer below that.
	const chrome = 6
	avail := max(m.layout.ContentHeight-chrome, 1)
	elided := 0
	if len(lines) > avail {
		// The marker itself costs one of the available rows.
		elided = len(lines) - (avail - 1)
		lines = lines[:avail-1]
	}
	for i, l := range lines {
		lines[i] = m.clipLine(l)
	}
	if elided > 0 {
		lines = append(lines, statusStyle.Render(fmt.Sprintf("… %d more line(s) not shown — run `sandbar publish` to review the full confirmation", elided)))
	}
	return strings.Join(lines, "\n")
}

// landingPublishView renders the drupal.org publish flow: the issue-number
// prompt, a "resolving…" placeholder while the guest and drupal.org round
// trips are in flight, or task 4's confirmation text — clipped only by what
// the terminal can actually show, and never summarised (see
// clipPublishText) — with the pane's confirm/cancel idiom.
func (m model) landingPublishView() string {
	p := m.landing.publish
	var b strings.Builder
	b.WriteString(titleStyle.Render("Publish to drupal.org: " + p.checkout.DisplayPath()))
	b.WriteString("\n\n")

	switch p.stage {
	case publishAskIssue:
		b.WriteString(statusStyle.Render("Which drupal.org issue does this checkout's work belong to?"))
		b.WriteString("\n")
		// Said only here, on the prompt, because this is the one place the
		// question is being asked at all: a checkout cloned from its issue
		// fork never reaches this stage (handleLandingRemoteInfo reads the
		// number out of the remote), so a developer who lands here is being
		// asked precisely because their remote could not answer.
		b.WriteString(hintStyle.Render("this checkout's remote names no issue, so it cannot be derived — a number or an issue URL both work"))
		b.WriteString("\n\n")
		b.WriteString(p.issueInput.View())
		b.WriteString("\n")
		if p.err != "" {
			// WRAPPED, not clipped. Every other long string this pane shows
			// is a change set it can honestly truncate, because the full
			// text is one `sandbar publish` away. A resolve failure is the
			// opposite: it is the only account the user gets of why nothing
			// happened, and the actionable half is at the END of it — the
			// merge-commit refusal spends its first line naming SHAs and its
			// last telling you to rebase. Clipping to the terminal width
			// showed the SHAs and ate the instruction.
			b.WriteString("\n")
			for _, l := range wrapText(guesttext.Line(p.err), m.layout.ContentWidth) {
				b.WriteString(errStyle.Render(l) + "\n")
			}
		}
	case publishResolving:
		b.WriteString(statusStyle.Render("resolving the change set and the drupal.org fork…"))
	case publishConfirm:
		b.WriteString(m.clipPublishText(p.text))
		b.WriteString("\n" + errStyle.Render("Publish the above?  [y] yes   [n] cancel"))
	}
	b.WriteString("\n\n" + m.footerView(m.landingPublishHelp()))
	return appStyle.Render(b.String())
}

// commitAndPushExpr is the guest-side script the commit-and-push action runs.
//
// It is a FIXED, LITERAL string, and must stay one. The checkout it acts on is
// selected entirely by the working directory Provider.RunArgv sets
// (`--workdir <path>`, its own argv element), never by interpolating anything
// into this text — the path, branch, and remote all come from a sweep of the
// GUEST, and splicing any of them into a script the guest's `bash -c` parses
// would hand that sweep output a shell. Everything the script needs about the
// checkout it therefore works out for itself, in the guest, at run time.
//
// Behaviour, in order:
//   - Commit only if there is actually something uncommitted, so a row that is
//     merely unpushed goes straight to the push. `git commit` (no -m) opens the
//     user's editor, which is the whole reason this action needs a real TTY.
//   - Resolve the remote the same way the sweep does: the branch's configured
//     remote, falling back to the first configured one — never assuming
//     "origin".
//   - Push with -u so a never-pushed branch gets its upstream set, and by HEAD
//     so the branch name never has to be spelled.
//
// `set -e` means an aborted commit (the user quits their editor without saving
// a message, so git exits non-zero) stops before the push. That is the correct
// reading of "I changed my mind": nothing is pushed.
const commitAndPushExpr = `set -e
if [ -n "$(git status --porcelain)" ]; then
  git commit -a
fi
b=$(git symbolic-ref --short HEAD)
r=$(git config --get "branch.$b.remote") || true
[ -n "$r" ] || r=$(git remote | head -n 1)
if [ -z "$r" ]; then
  echo "sandbar: this checkout has no remote configured — nothing to push to" >&2
  exit 1
fi
git push -u "$r" HEAD`

// landCommitPushCmd suspends the TUI and runs commitAndPushExpr inside the
// guest, against the user's real terminal.
//
// It is tea.ExecProcess for the same reason shellCmd's suspending branch is:
// `git commit` opens an editor, and an editor needs a TTY, not the captured
// pipe every other landing action is happy with. The TUI restores itself when
// the command exits.
//
// This is also the one landing action that touches the guest at all — and it
// does so WITHOUT moving any code to the host, which is the invariant that
// matters: the commit and the push both happen inside the VM, using the
// guest's own least-privilege push token. The host never sees a diff, a patch,
// or a working tree. See AGENTS.md's Landing invariants.
func landCommitPushCmd(p provider.Provider, scope registry.Scope, v vm.VM, path string) tea.Cmd {
	argv := p.RunArgv(v, path, commitAndPushExpr)
	if len(argv) == 0 {
		return nil
	}
	c := exec.Command(argv[0], argv[1:]...)
	return tea.ExecProcess(c, func(err error) tea.Msg {
		return landCommitPushDoneMsg{scope: scope, vm: v.Name, path: path, err: err}
	})
}

// landCommitPushDoneMsg reports the interactive commit-and-push finishing, so
// the pane can re-read the checkout it just changed rather than showing the
// state that prompted the action.
type landCommitPushDoneMsg struct {
	scope registry.Scope
	vm    string
	path  string
	err   error
}

// handleLandCommitPushDone folds the finished commit-and-push back in. The
// checkout's state has almost certainly changed, so it re-sweeps rather than
// leaving the pane advertising the work it just landed. A non-zero exit is
// reported but NOT treated as a reason to skip the re-read: an aborted commit
// leaves the checkout exactly as it was, and a push that failed halfway may
// still have committed.
func (m *model) handleLandCommitPushDone(msg landCommitPushDoneMsg) tea.Cmd {
	if msg.err != nil {
		m.logMsg("commit/push on " + guesttext.Name(msg.path) + " did not complete")
	}
	if m.landing.scope != msg.scope || m.landing.vmName != msg.vm {
		return nil
	}
	// The checkout just changed, so any PR answer recorded for it is stale —
	// a push that created the branch may now have a PR to find.
	delete(m.landing.resolved, msg.path)
	m.landing.scanning = true
	return landRefreshCmd(m.sweeps, msg.scope, msg.vm)
}

// runLandingReview dispatches the review key for the row under the cursor:
// nil when there is no row (an empty sweep) or a review is already in flight
// from this pane, otherwise a tea.Cmd that runs task 5's orchestration
// (internal/landreview.Session.Run, via m.reviewRun) in the background and
// reports back with landReviewDoneMsg.
//
// It is a tea.Cmd rather than inline work for the reason every asynchronous
// action on this pane is: Session.Run BLOCKS for as long as the human is
// reviewing — potentially many minutes — and Update must never block the
// board's event loop waiting for it.
func (m *model) runLandingReview() tea.Cmd {
	return m.startLandingReview(false, nil)
}

// cancelFocusedReview cancels the in-flight review when the cursor sits on
// the checkout being reviewed, reporting whether it did anything.
//
// The review state is deliberately NOT cleared here. The landReviewDoneMsg
// the cancellation produces is what clears it, and only once the session's
// own teardown has actually finished — so a quit in the interval still finds
// the handles it needs to wait on (teardownQuitCmd).
func (m *model) cancelFocusedReview() bool {
	if m.landing.cursor < 0 || m.landing.cursor >= len(m.landing.rows) {
		return false
	}
	co := m.landing.rows[m.landing.cursor].Checkout
	if !m.reviewingRow(co.Path) || m.review.cancel == nil {
		return false
	}
	m.logMsg("cancelling the review of " + co.DisplayPath())
	m.review.cancel()
	return true
}

// reviewingRow reports whether the in-flight review is this pane's, for this
// checkout. Both halves matter: a review of another VM is still "in flight"
// and must not be cancelled by a key pressed here.
func (m model) reviewingRow(path string) bool {
	return m.review.isFor(m.landing.scope, m.landing.vmName) && m.review.path == path
}

// focusedRowUnderReview reports whether the row under the cursor is the one
// being reviewed — what both review bindings' help text turns on.
func (m model) focusedRowUnderReview() bool {
	if m.landing.cursor < 0 || m.landing.cursor >= len(m.landing.rows) {
		return false
	}
	return m.reviewingRow(m.landing.rows[m.landing.cursor].Checkout.Path)
}

// landingReviewBinding is the review key's help, which changes with the row:
// on the checkout being reviewed, v stops the review rather than starting one.
// A static "v review" there would name the opposite of what the key does.
func (m model) landingReviewBinding() key.Binding {
	if m.focusedRowUnderReview() {
		return key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "cancel review"))
	}
	return landingReviewKey
}

// landingCleanReviewBinding disables the clean-review verb on a row whose review is
// already running: there is nothing to start over until the current one ends,
// and the footer must not offer a key that would only report a refusal. It
// also buys back the columns "v cancel review" spends.
func (m model) landingCleanReviewBinding() key.Binding {
	if m.focusedRowUnderReview() {
		b := landingCleanReviewKey
		b.SetEnabled(false)
		return b
	}
	return landingCleanReviewKey
}

// landingReviewRangeBinding hides the range verb on a row whose review is
// already running, for the reason landingCleanReviewBinding hides V: nothing
// can start there until the current review ends.
func (m model) landingReviewRangeBinding() key.Binding {
	b := landingReviewRangeKey
	b.SetEnabled(!m.focusedRowUnderReview())
	return b
}

// reviewInFlight reports whether a review is already running, saying so in the
// session log when it is. Only one review runs at a time; a second would leak
// the first one's cancel func. It is said out loud rather than dropped because
// the state outlives the pane (see activeReview) — a review cancelled a moment
// ago is still tearing down, and its row may no longer be on screen to explain
// why a review key now does nothing at all.
func (m *model) reviewInFlight() bool {
	if m.review.path == "" {
		return false
	}
	m.logMsg("a review of " + guesttext.Name(m.review.path) + " is still in flight; only one runs at a time")
	return true
}

// confirmCleanReview raises the confirmation behind the clean-review verb.
//
// It confirms whether or not a review.xml is actually there, which is a
// deliberate choice over checking first. Knowing would cost a guest round
// trip on a keypress, and the prompt has to be truthful in both cases anyway
// — so it states what the action does rather than what it found. The cost of
// a needless "y" is one keystroke; the cost of a missing prompt is somebody's
// review comments.
func (m *model) confirmCleanReview() {
	if m.landing.cursor < 0 || m.landing.cursor >= len(m.landing.rows) {
		return // empty sweep: nothing under the cursor to review
	}
	if m.reviewInFlight() {
		return
	}
	co := m.landing.rows[m.landing.cursor].Checkout
	scope, vmName := m.landing.scope, m.landing.vmName
	m.confirm = &confirmState{
		prompt:  "Start a fresh review of " + co.DisplayPath() + "? Any review already saved there is discarded.",
		scope:   scope,
		vmName:  vmName,
		working: "starting a fresh review of " + co.DisplayPath(),
		// A message rather than the review command itself: starting a review
		// MUTATES the model (m.review holds the session's cancel func and its
		// done channel), and a confirmState.run is a bare tea.Cmd with no
		// model to mutate. Update owns the mutation, as it does for every
		// other asynchronous action on this pane.
		run: func() tea.Msg {
			return landReviewCleanMsg{scope: scope, vm: vmName, path: co.Path}
		},
	}
}

// landReviewCleanMsg asks Update to start an clean review, once the user has
// confirmed discarding whatever was already saved. It carries the identity
// the confirmation was raised for, so a confirmation answered after the pane
// moved on cannot start a review of the wrong checkout.
type landReviewCleanMsg struct {
	scope registry.Scope
	vm    string
	path  string
}

// handleLandReviewClean starts the confirmed clean review, having first
// checked that the pane is still showing what the user answered about.
func (m *model) handleLandReviewClean(msg landReviewCleanMsg) tea.Cmd {
	if m.landing.scope != msg.scope || m.landing.vmName != msg.vm {
		return nil // the pane moved on between the prompt and the answer
	}
	if m.landing.cursor < 0 || m.landing.cursor >= len(m.landing.rows) ||
		m.landing.rows[m.landing.cursor].Checkout.Path != msg.path {
		return nil // the cursor moved between the prompt and the answer
	}
	return m.startLandingReview(true, nil)
}

// startLandingReview is the body every review verb shares. fresh discards any
// review already saved in the checkout and carries nothing in; see
// landreview.Session.Clean. diffArgs, when non-empty, replace the resolved
// review base with the caller's own git diff arguments; see
// landreview.Session.DiffArgs.
func (m *model) startLandingReview(fresh bool, diffArgs []string) tea.Cmd {
	if m.landing.cursor < 0 || m.landing.cursor >= len(m.landing.rows) {
		return nil // empty sweep: nothing under the cursor to review
	}
	if m.reviewInFlight() {
		return nil
	}
	p := m.provFor(m.landing.scope)
	if p == nil {
		return nil // the pane's VM has no live member/provider to run the guest command through
	}
	co := m.landing.rows[m.landing.cursor].Checkout

	// A context this session OWNS, not context.Background() handed to the
	// Session bare: the cancel func is retained on m.review precisely so
	// leaving this pane or quitting the whole program can reach in and
	// cancel it, driving Session.Run's own deferred teardown (killing the
	// guest server and its forwarder child) instead of orphaning them. This
	// is "how the pane's existing async actions obtain their context" one
	// level up from beginStream's per-job context.WithCancel(Background()) —
	// beginStream's cancel lives on the job registry and is reachable via
	// ctrl+c on the progress screen; this one lives on the model because a
	// review is not run through the job registry at all (see activeReview).
	ctx, cancel := context.WithCancel(context.Background())
	// done is closed only once run() below has actually RETURNED — see
	// activeReview.done's doc for why this, and not the cancel func alone, is
	// what the quit path needs to avoid orphaning the guest server.
	done := make(chan struct{})
	scope, vmName := m.landing.scope, m.landing.vmName
	m.review = activeReview{
		scope:  scope,
		vm:     vmName,
		path:   co.Path,
		cancel: cancel,
		done:   done,
	}

	sess := &landreview.Session{
		Provider: p,
		VM:       m.landing.vm,
		Checkout: co,
		Open:     m.ghActions.OpenInBrowser,
		Clean:    fresh,
		DiffArgs: diffArgs,
	}
	run := m.reviewRun
	// urls carries the review UI's URL out of Session.Run's writer and back
	// into the pane. Run prints it, then prints a "could not open a browser
	// automatically" line if Open failed — and Open DOES fail on a headless
	// ssh session or a locked-down desktop, which is exactly when knowing the
	// URL matters, because the port was picked at random and cannot be
	// guessed. Discarding the writer (as this did) left such a user with a row
	// claiming "browser open" and no way to reach the session but to cancel
	// it. Buffered so the writer never blocks the session on a UI that is not
	// reading yet.
	urls := make(chan string, 1)
	runCmd := func() tea.Msg {
		defer close(done)
		defer close(urls)
		written, err := run(ctx, sess, &reviewURLWriter{urls: urls})
		return landReviewDoneMsg{scope: scope, vm: vmName, path: co.Path, written: written, err: err}
	}
	// Two commands, not one: the URL arrives while Run is still blocking on
	// the human, so it cannot ride home on the completion message.
	return tea.Batch(runCmd, awaitReviewURLCmd(scope, vmName, co.Path, urls))
}

// reviewURLWriter is the io.Writer handed to Session.Run: it scans the
// session's progress output for the review UI's URL and publishes the first
// one it sees, discarding everything else. A writer rather than a dedicated
// seam on Session because the URL is already written there for the CLI's
// benefit, and a second reporting path would be one more thing to keep in
// step with it.
type reviewURLWriter struct {
	urls chan<- string
	once sync.Once
}

// reviewURLPattern matches the URL Session.Run reports ("review UI ready at
// http://127.0.0.1:<port>/#cap=<key>" on 2.x guests). Match the session's
// readiness line, keeping the fragment needed to reopen the authenticated UI.
var reviewURLPattern = regexp.MustCompile(`review UI ready at (http://127\.0\.0\.1:\d+(?:/#cap=[A-Za-z0-9_-]+)?)\n`)

func (w *reviewURLWriter) Write(p []byte) (int, error) {
	if u := reviewURLPattern.FindSubmatch(p); u != nil {
		// Once: Run prints the URL once, but a short write or a retry must
		// never send twice — the channel holds exactly one.
		w.once.Do(func() { w.urls <- string(u[1]) })
	}
	return len(p), nil
}

// awaitReviewURLCmd waits for the review UI's URL and folds it back into the
// pane. Returns nil (no message) if the session ends before reporting one,
// which is what closing the channel signals — a failed session has nothing to
// show and its error arrives on landReviewDoneMsg instead.
func awaitReviewURLCmd(scope registry.Scope, vm, path string, urls <-chan string) tea.Cmd {
	return func() tea.Msg {
		u, ok := <-urls
		if !ok {
			return nil
		}
		return landReviewURLMsg{scope: scope, vm: vm, path: path, url: u}
	}
}

// landReviewURLMsg carries the review UI's URL back to the pane once the
// session has reported it.
type landReviewURLMsg struct {
	scope registry.Scope
	vm    string
	path  string
	url   string
}

// handleLandReviewURL records the URL and logs it. Logging it unconditionally
// (not only when the browser failed to open) is deliberate: Session.Run's
// browser-open is best-effort and its failure message goes to the same writer
// this pane cannot display, so the pane cannot tell the two cases apart — and
// a URL in the session log is harmless when the browser did open.
func (m *model) handleLandReviewURL(msg landReviewURLMsg) {
	if msg.scope != m.review.scope || msg.vm != m.review.vm || msg.path != m.review.path {
		return // stale: this URL belongs to a review that is no longer the live one
	}
	m.review.url = msg.url
	m.logMsg("review of " + guesttext.Name(msg.path) + " open at " + msg.url)
}

// landReviewDoneMsg carries a review session's completion — success, failure,
// or cancellation — back to the Landing pane. Scoped by (scope, vm) so a
// result that lands after the pane has moved on (closed, reopened for this
// VM or another) is recognized as stale, the same discipline every other
// async completion message on this pane follows (landCommitPushDoneMsg,
// landingPRStateMsg, landRefreshMsg).
type landReviewDoneMsg struct {
	scope   registry.Scope
	vm      string
	path    string
	written string
	err     error
}

// handleLandReviewDone folds a finished (or failed, or cancelled) review back
// into the pane: clears the in-progress marker so the row stops rendering
// "reviewing…", and surfaces an error in the pane's session log rather than
// dropping it — a review is the one landing action whose only other visible
// trace is a browser tab that may already be closed, so a failure that is
// silently swallowed here would simply vanish.
func (m *model) handleLandReviewDone(msg landReviewDoneMsg) {
	// Matched against the LIVE review, not against the open pane. Comparing
	// only (scope, vm) — as this did — let a previous review's completion
	// clear the teardown handles of a newer, still-running one started for the
	// same VM, after which quitting cancelled nothing and the guest server and
	// its forwarder child both outlived `sandbar`. path is what distinguishes
	// them, so it is part of the identity.
	if msg.scope != m.review.scope || msg.vm != m.review.vm || msg.path != m.review.path {
		return // stale: an older review's result, or none is running
	}
	m.review = activeReview{}
	if msg.err != nil {
		m.logMsg("review of " + guesttext.Name(msg.path) + " did not complete: " + guesttext.Err(msg.err))
		return
	}
	m.logMsg("review of " + guesttext.Name(msg.path) + " finished — written to " + guesttext.Name(msg.written))
}

// quitTeardownTimeout bounds how long the quit path will hold the program open
// waiting for an in-flight review's guest-side teardown. It is set above
// landreview's own guestStopTimeout (10s): that is the budget Session.Run
// gives ITSELF to reach into the guest and kill the server, so waiting any
// less here would routinely cut that attempt off before it could even report
// back. Past this, it gives up and lets the program exit anyway — a
// user holding ctrl-c down must eventually get their terminal back, even if
// the guest is somehow wedged past all reasonable expectation.
//
// It also covers a VS Code session, whose own teardown takes up to about 12
// seconds against an unresponsive guest, both here and before a lifecycle
// action (editorRegistry.hold).
//
// A var, not a const: a test shrinks it to prove the give-up path fires
// without a real 15-second sleep.
var quitTeardownTimeout = 15 * time.Second

// teardownQuitCmd wraps tea.Quit so that quitting the whole program also tears
// down every VS Code session (editor.go) and any review the Landing pane left
// running, rather than orphaning its guest
// server and forwarder child. It is called by board.go's quit(), which is the
// ONE exit path this package has — the unconditional ctrl+c quit, 'q' with
// nothing else in flight, and the confirmed "abandon work in flight" quit all
// route through quit(), so all three tear them down. quit() sets
// model.quitting; this func must not, and does not, duplicate that. It does NOT touch m.jobs: a build or transfer left
// running past quit is the pre-existing, accepted "abandon work in flight"
// behaviour (see requestQuit's doc); only the review and the editors, whose
// teardown the job registry does not own, need this extra step.
//
// Cancelling the context is NOT enough by itself, and that is measured, not
// assumed: on a real Lima VM, calling m.review.cancel and returning tea.Quit()
// immediately let the whole `sandbar` process exit — main() returns the instant
// tea.Program.Run() does — while the goroutine actually killing the guest
// server was still mid-flight (waiting on a `limactl shell` round trip),
// orphaning it every time. So this BLOCKS on m.review.done and every
// editor's done (all within one quitTeardownTimeout) before returning the
// QuitMsg, which is safe to do
// here specifically: this func runs as its own tea.Cmd goroutine, off the
// Update goroutine that renders the board, so holding it does not freeze the
// UI — it only delays the moment the program actually exits, which is
// exactly the tradeoff "do not orphan a guest process" requires.
func (m *model) teardownQuitCmd() tea.Cmd {
	review, editors := m.review, m.editors
	return func() tea.Msg {
		// Everything is cancelled before anything is waited for, so the
		// teardowns overlap.
		waits := editors.cancelAll()
		if review.cancel != nil {
			review.cancel()
		}
		if review.done != nil {
			waits = append(waits, review.done)
		}
		waitClosed(waits, quitTeardownTimeout)
		return tea.Quit()
	}
}

// landRefreshCmd re-sweeps the VM the pane is showing. Same one-shot read the
// delete guard uses (sweepRegistry.sweepOnce), against a VM the pane already
// required to be running.
func landRefreshCmd(sweeps *sweepRegistry, scope registry.Scope, name string) tea.Cmd {
	return func() tea.Msg {
		vc, err := sweeps.sweepOnce(context.Background(), scope, name)
		return landRefreshMsg{scope: scope, vm: name, vc: vc, err: err}
	}
}

// landRefreshMsg carries a post-action re-sweep back to the pane.
type landRefreshMsg struct {
	scope registry.Scope
	vm    string
	vc    checkouts.VMCheckouts
	err   error
}

// handleLandRefresh rebuilds the pane's rows from a fresh sweep, keeping the
// cursor where the user left it (clamped, since the row count can change).
func (m *model) handleLandRefresh(msg landRefreshMsg) tea.Cmd {
	if m.landing.scope != msg.scope || m.landing.vmName != msg.vm {
		return nil // stale: the pane has moved on
	}
	// Cleared on BOTH paths: a failed rescan must not leave the header saying
	// "rescanning…" forever, or the key appears dead from then on.
	m.landing.scanning = false
	if msg.err != nil {
		m.logMsg("rescan of " + msg.vm + " did not complete")
		return nil
	}
	_ = m.checkouts.Set(msg.scope, msg.vm, msg.vc)
	m.landing.sweptAt = msg.vc.SweptAt
	m.landing.groups = groupCheckouts(msg.vc.Checkouts)
	// Re-checked on every rescan (unlike gh's availability, which stays lazy and
	// once-only per host) — a token file is cheap to stat, and a user who just dropped
	// one in mid-session should not have to close and reopen the pane to see
	// publish become available.
	m.landing.tokenAvailable = m.drupalOrgActions.TokenAvailable()
	m.landing.rebuildRows()
	if m.landing.cursor >= len(m.landing.rows) {
		m.landing.cursor = len(m.landing.rows) - 1
	}
	if m.landing.cursor < 0 {
		m.landing.cursor = 0
	}
	// A rescan can surface a checkout that did not exist when the pane opened
	// — the user just created a branch, or cloned another repo. Those rows
	// have no recorded outcome and no lookup in flight, so without this they
	// would sit on "(checking…)" with nothing ever checking them. The new
	// checkout may also be the first on its GitHub host, which still needs its
	// own probe.
	return tea.Batch(append(m.prStateCmdsFor(msg.scope, msg.vm, ""), m.checkLandingAvailableCmd())...)
}
