package ui

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lullabot/sandbar/internal/checkouts"
	"github.com/lullabot/sandbar/internal/drupalorg"
	"github.com/lullabot/sandbar/internal/landgh"
	"github.com/lullabot/sandbar/internal/landreview"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/vm"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// --- fakeGhActions: the ghActions seam's test double ------------------------

// fakeGhActions records every call it receives and returns canned results, so
// a test can exercise the Landing pane's dispatch logic without spawning a
// real gh binary or opening a real browser — mirroring landgh's own
// fakeRunner/fakeOpener test doubles (internal/landgh/fakes_test.go).
type fakeGhActions struct {
	availability landgh.Availability
	byHost       map[string]landgh.Availability // overrides availability

	prStateCalls []struct{ host, orgRepo, branch string }
	prState      *landgh.PR
	prStateErr   error

	createCalls []struct{ host, orgRepo, branch string }
	createPR    *landgh.PR
	createErr   error

	opened  []string
	openErr error
}

func (f *fakeGhActions) Availability(_ context.Context, host string) landgh.Availability {
	if a, ok := f.byHost[host]; ok {
		return a
	}
	return f.availability
}

// ghUp is the "host gh is installed and authenticated" fixture, named because
// most tests only care that the one-key path is open. Its zero-value opposite
// (a bare landgh.Availability{}) is gh missing from PATH entirely.
func ghUp() landgh.Availability {
	return landgh.Availability{Installed: true, Authenticated: true}
}

// ghOnGitHub is the pane's probe results when only github.com has been probed.
func ghOnGitHub(a landgh.Availability) map[string]landgh.Availability {
	return map[string]landgh.Availability{landgh.GitHubHost: a}
}

func (f *fakeGhActions) PRState(_ context.Context, repo landgh.Repo, branch string) (*landgh.PR, error) {
	f.prStateCalls = append(f.prStateCalls, struct{ host, orgRepo, branch string }{repo.Host, repo.OrgRepo, branch})
	return f.prState, f.prStateErr
}

func (f *fakeGhActions) CreateDraftPR(_ context.Context, repo landgh.Repo, branch string) (*landgh.PR, error) {
	f.createCalls = append(f.createCalls, struct{ host, orgRepo, branch string }{repo.Host, repo.OrgRepo, branch})
	return f.createPR, f.createErr
}

func (f *fakeGhActions) OpenInBrowser(_ context.Context, target string) error {
	f.opened = append(f.opened, target)
	return f.openErr
}

// --- fakeDrupalOrgActions: the drupalOrgActions seam's test double ---------

// fakeDrupalOrgActions records every call it receives and returns canned
// results, so a test can exercise the Landing pane's publish flow without
// reading a real token file or contacting git.drupalcode.org — mirroring
// fakeGhActions above, one layer down.
type fakeDrupalOrgActions struct {
	tokenAvailable bool

	resolveForkCalls []string
	fork             *drupalorg.ProjectInfo
	forkErr          error

	// issueTitle is what the fake's IssueTitle returns; issueTitleCalls
	// records the (module, nid) pairs it was asked for. The zero value —
	// an empty title — is the "drupal.org could not vouch for one" case,
	// which is what most of these tests want and what the real lookup
	// returns on any failure.
	issueTitle      string
	issueTitleCalls []struct {
		module string
		nid    int
	}

	// baseTip is what the fake's BaseTip returns; baseTipCalls records the
	// (path, branch) pairs it was asked for, which is how a test observes
	// that collection excludes against the CANONICAL parent's base branch
	// rather than the issue fork's unsynced copy of it.
	//
	// Unlike issueTitle, an empty value is not a meaningful answer here:
	// BuildCollectCommand refuses anything that is not a full 40-character
	// SHA, so the zero value would fail every flow that reaches collection
	// for a reason no test is about. The fake therefore substitutes
	// fakeBaseTip when neither a tip nor an error is set — a real BaseTip
	// either returns a SHA or fails, never both empty.
	baseTip      string
	baseTipErr   error
	baseTipCalls []struct {
		path   string
		branch string
	}

	publishCalls []struct {
		dest drupalorg.Destination
		cs   drupalorg.ChangeSet
	}
	publishResult drupalorg.Result
	publishErr    error
}

func (f *fakeDrupalOrgActions) TokenAvailable() bool { return f.tokenAvailable }

// fakeBaseTip is the canonical-project base-branch tip the fake reports when
// a test does not care which commit it is — a full 40-character SHA, the
// only shape BuildCollectCommand accepts.
const fakeBaseTip = "0123456789abcdef0123456789abcdef01234567"

func (f *fakeDrupalOrgActions) BaseTip(_ context.Context, path, branch string) (string, error) {
	f.baseTipCalls = append(f.baseTipCalls, struct {
		path   string
		branch string
	}{path, branch})
	if f.baseTip == "" && f.baseTipErr == nil {
		return fakeBaseTip, nil
	}
	return f.baseTip, f.baseTipErr
}

func (f *fakeDrupalOrgActions) ResolveFork(_ context.Context, forkPath string) (*drupalorg.ProjectInfo, error) {
	f.resolveForkCalls = append(f.resolveForkCalls, forkPath)
	return f.fork, f.forkErr
}

func (f *fakeDrupalOrgActions) IssueTitle(_ context.Context, module string, nid int) string {
	f.issueTitleCalls = append(f.issueTitleCalls, struct {
		module string
		nid    int
	}{module, nid})
	return f.issueTitle
}

func (f *fakeDrupalOrgActions) Publish(_ context.Context, dest drupalorg.Destination, cs drupalorg.ChangeSet) (drupalorg.Result, error) {
	f.publishCalls = append(f.publishCalls, struct {
		dest drupalorg.Destination
		cs   drupalorg.ChangeSet
	}{dest, cs})
	return f.publishResult, f.publishErr
}

// landingPublishFixture builds a real drupalorg.ChangeSet/Destination pair
// (one commit, one file) and RenderConfirmation's real text for it — used by
// both the cancel-path and the confirmation-view tests below, so the text
// asserted against is exactly what production code would render, not a
// hand-typed stand-in for it.
func landingPublishFixture(t *testing.T) (drupalorg.ChangeSet, drupalorg.Destination, string) {
	t.Helper()
	cs := drupalorg.ChangeSet{Commits: []drupalorg.Commit{{
		Message:     "Fix the thing",
		AuthorName:  "Dev Eloper",
		AuthorEmail: "dev@example.com",
		Actions: []drupalorg.FileAction{{
			Kind: drupalorg.ActionCreate, Path: "foo.txt",
			Content: "hello\n", Encoding: drupalorg.EncodingText,
		}},
	}}}
	dest := drupalorg.Destination{
		ForkPath: "issue/module-1234", Branch: "module-1234",
		ParentID: 42, ParentPath: "project/module", ParentBranch: "1.0.x",
	}
	return cs, dest, drupalorg.RenderConfirmation(cs, dest)
}

// --- classifyLandRow: the pure row-state -> action mapping, every table case

func TestClassifyLandRowPushedNoPRNotYetResolved(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com", Branch: "feature"}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowPushedNoPR {
		t.Fatalf("Kind = %v, want landRowPushedNoPR", row.Kind)
	}
	if row.Action != landActionOpenDraftPR {
		t.Fatalf("Action = %v, want landActionOpenDraftPR", row.Action)
	}
	if !strings.Contains(row.Label, "checking") {
		t.Fatalf("Label = %q, want it to say the PR check is still provisional", row.Label)
	}
}

func TestClassifyLandRowPushedNoPRResolved(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com", Branch: "feature"}
	row := classifyLandRow(c, nil, prCheckDone, false, "")
	if row.Kind != landRowPushedNoPR {
		t.Fatalf("Kind = %v, want landRowPushedNoPR", row.Kind)
	}
	if row.Action != landActionOpenDraftPR {
		t.Fatalf("Action = %v, want landActionOpenDraftPR", row.Action)
	}
	if strings.Contains(row.Label, "checking") {
		t.Fatalf("Label = %q, an AUTHORITATIVELY resolved no-PR row must not say it is still checking", row.Label)
	}
}

func TestClassifyLandRowPushedHasPR(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com", Branch: "feature"}
	pr := &landgh.PR{Number: 42, URL: "https://github.com/acme/repo/pull/42", State: "OPEN", Draft: true}
	row := classifyLandRow(c, pr, prCheckDone, false, "")
	if row.Kind != landRowPushedHasPR {
		t.Fatalf("Kind = %v, want landRowPushedHasPR", row.Kind)
	}
	if row.Action != landActionOpenInBrowser {
		t.Fatalf("Action = %v, want landActionOpenInBrowser", row.Action)
	}
	if !strings.Contains(row.Label, "#42") || !strings.Contains(row.Label, "draft") {
		t.Fatalf("Label = %q, want it to name the PR number and its draft state", row.Label)
	}
}

func TestClassifyLandRowUnpushed(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStateUnpushed, Ahead: 3, LocalOnly: 3, OrgRepo: "acme/repo", Forge: "github.com"}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowAtRisk {
		t.Fatalf("Kind = %v, want landRowAtRisk", row.Kind)
	}
	// Work that exists only in the VM is what the pane should be able to
	// rescue, so an at-risk row offers to commit and push it.
	if row.Action != landActionCommitAndPush {
		t.Fatalf("Action = %v, want landActionCommitAndPush", row.Action)
	}
	if !strings.Contains(row.Label, "3") {
		t.Fatalf("Label = %q, want the ahead count", row.Label)
	}
}

func TestClassifyLandRowDirtyOverridesAnAlreadyPushedPR(t *testing.T) {
	// Pushed AND already has an open PR, but there are uncommitted changes:
	// the row is still at-risk, and the action it offers must be the one that
	// RESOLVES that (commit + push) — never "open in browser", which would
	// send the user to a PR that does not reflect the local state.
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, Dirty: 2, OrgRepo: "acme/repo", Forge: "github.com"}
	pr := &landgh.PR{Number: 1, URL: "https://github.com/acme/repo/pull/1"}
	row := classifyLandRow(c, pr, prCheckDone, false, "")
	if row.Kind != landRowAtRisk {
		t.Fatalf("Kind = %v, want landRowAtRisk (dirty overrides an existing PR)", row.Kind)
	}
	if row.Action != landActionCommitAndPush {
		t.Fatalf("Action = %v, want landActionCommitAndPush", row.Action)
	}
}

// TestClassifyLandRowNoRemoteStillNamesTheRisk covers the one at-risk case
// with no action available: a checkout with nowhere to push to. It must still
// say what is at stake — a checkout holding uncommitted work with no remote is
// the most fragile thing in the VM, so a bare "local only" would understate it
// exactly where it matters most.
func TestClassifyLandRowNoRemoteStillNamesTheRisk(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStateUnpushed, Ahead: 1, LocalOnly: 1, Dirty: 2}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowLocalOnly {
		t.Fatalf("Kind = %v, want landRowLocalOnly — there is no remote at all", row.Kind)
	}
	if row.Action != landActionNone {
		t.Fatalf("Action = %v, want landActionNone — there is no remote to push to", row.Action)
	}
	if !strings.Contains(row.Label, "local only") {
		t.Fatalf("Label = %q, want it to say the checkout is local only", row.Label)
	}
	if !strings.Contains(row.Label, "1") || !strings.Contains(row.Label, "2") {
		t.Fatalf("Label = %q, want it to still name the unpushed and uncommitted work", row.Label)
	}

	// A CLEAN local-only checkout has nothing at stake, so it stays terse.
	clean := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStateNever}
	if got := classifyLandRow(clean, nil, prCheckPending, false, ""); got.Label != "local only" {
		t.Fatalf("Label = %q, want a bare %q for a clean local-only checkout", got.Label, "local only")
	}
}

// TestCommitAndPushExprIsLiteral is the injection guard for the one landing
// action that runs a script in the guest. The checkout is selected by
// Provider.RunArgv's --workdir argument, so this script must never carry a
// path, branch, or remote spliced in from the host — every one of those values
// originates in a sweep of the guest, and this text is parsed by the guest's
// `bash -c`.
func TestCommitAndPushExprIsLiteral(t *testing.T) {
	// No format verbs and no concatenation seams: if someone later builds this
	// with Sprintf, this is what should stop them.
	for _, verb := range []string{"%s", "%q", "%v", "%d"} {
		if strings.Contains(commitAndPushExpr, verb) {
			t.Fatalf("commitAndPushExpr contains the format verb %q — it must stay a literal", verb)
		}
	}
	// It must work the checkout out for itself rather than being told.
	for _, want := range []string{"git symbolic-ref --short HEAD", "git remote", "git push -u", "git commit -a"} {
		if !strings.Contains(commitAndPushExpr, want) {
			t.Fatalf("commitAndPushExpr is missing %q", want)
		}
	}
	// set -e, so an aborted commit stops before the push.
	if !strings.HasPrefix(commitAndPushExpr, "set -e") {
		t.Fatalf("commitAndPushExpr must start with `set -e` so an aborted commit does not push")
	}
}

func TestClassifyLandRowUnpushedAndDirtyCombinedLabel(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStateUnpushed, Ahead: 2, LocalOnly: 2, Dirty: 1, OrgRepo: "acme/repo", Forge: "github.com"}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowAtRisk {
		t.Fatalf("Kind = %v, want landRowAtRisk", row.Kind)
	}
	if !strings.Contains(row.Label, "2") || !strings.Contains(row.Label, "1") {
		t.Fatalf("Label = %q, want both the ahead count and the dirty count", row.Label)
	}
}

// TestClassifyLandRowNeverPushed covers a branch created in the VM and
// committed to but never pushed — the CENTRAL case this feature exists for.
//
// It used to be swallowed by the "local only" arm, alongside checkouts with no
// remote at all, and offered no action: the pane told the user there was
// nothing to do about the one thing it was best placed to help with. Worse, it
// was self-contradictory — the same never-pushed branch DID get a rescue
// offered when it happened to be dirty (the Dirty > 0 arm caught it) and
// nothing at all when it was clean.
func TestClassifyLandRowNeverPushed(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", Branch: "feature", PushState: checkouts.PushStateNever, OrgRepo: "acme/repo", Forge: "github.com"}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowAtRisk {
		t.Fatalf("Kind = %v, want landRowAtRisk — it exists nowhere but this VM", row.Kind)
	}
	if row.Action != landActionCommitAndPush {
		t.Fatalf("Action = %v, want landActionCommitAndPush", row.Action)
	}
	// The label must not fabricate an ahead count: there is no tracking ref to
	// count against, so Checkout.Ahead is 0 and "↑0 unpushed" would be a lie.
	if row.Label != "never pushed" {
		t.Fatalf("Label = %q, want %q", row.Label, "never pushed")
	}

	// Clean and dirty must agree about the ACTION — the inconsistency above is
	// the regression this pins.
	dirty := c
	dirty.Dirty = 2
	got := classifyLandRow(dirty, nil, prCheckPending, false, "")
	if got.Action != row.Action {
		t.Fatalf("a dirty never-pushed branch got action %v but a clean one got %v — they must agree", got.Action, row.Action)
	}
	// ...and the dirty label must still say the branch has never been pushed,
	// rather than reporting the uncommitted count alone.
	if got.Label != "never pushed + 2 uncommitted" {
		t.Fatalf("Label = %q, want it to name BOTH the never-pushed branch and the uncommitted work", got.Label)
	}
}

// TestClassifyLandRowLocalOnlyIsOnlyForNoRemote pins the narrowed meaning of
// "local only": it is now exactly "there is no remote to target", and nothing
// else. A checkout with a remote always reaches an arm that can act.
func TestClassifyLandRowLocalOnlyIsOnlyForNoRemote(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", Branch: "feature", PushState: checkouts.PushStateNever}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowLocalOnly {
		t.Fatalf("Kind = %v, want landRowLocalOnly", row.Kind)
	}
	if row.Action != landActionNone {
		t.Fatalf("Action = %v, want landActionNone — there is nowhere to push", row.Action)
	}
	if row.Label != "local only" {
		t.Fatalf("Label = %q, want %q", row.Label, "local only")
	}

	// A remote whose URL did not parse into an org/repo slug is still
	// pushable: `git push` names the REMOTE, not the parsed URL. So a Forge
	// alone is enough to keep it out of "local only".
	withForge := c
	withForge.Forge = "git.example.com"
	if got := classifyLandRow(withForge, nil, prCheckPending, false, ""); got.Kind == landRowLocalOnly {
		t.Fatalf("a checkout with a remote was classified local-only: %+v", got)
	}
}

func TestClassifyLandRowNoRemoteAtAll(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, OrgRepo: ""}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowLocalOnly {
		t.Fatalf("Kind = %v, want landRowLocalOnly (no remote configured at all)", row.Kind)
	}
	if row.Action != landActionNone {
		t.Fatalf("Action = %v, want landActionNone", row.Action)
	}
}

// TestClassifyLandRowGitLabForgeNoOneKeyAction pins that a GitLab checkout's
// classification is UNCHANGED by the drupal.org arm this test file's other
// forge tests exercise: it is as important that gitlab.com (a non-GitHub,
// non-drupal.org forge) keeps exactly its old behaviour as it is that
// drupal.org gets its new one — including when a workstation PAT happens to
// be on file, which must have no effect on a forge the publish action does
// not target at all.
func TestClassifyLandRowGitLabForgeNoOneKeyAction(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, OrgRepo: "group/repo", Forge: "gitlab.com", Branch: "feature"}
	for _, tokenAvailable := range []bool{false, true} {
		// Even if somehow "resolved" with a PR-shaped result (never actually
		// produced for a non-GitHub forge — handleLandingAvailable only fires
		// PRState for github.com checkouts), gh scope is GitHub-only: no
		// one-key action for GitLab.
		row := classifyLandRow(c, &landgh.PR{Number: 1}, prCheckDone, tokenAvailable, "")
		if row.Kind != landRowOtherForge {
			t.Fatalf("tokenAvailable=%v: Kind = %v, want landRowOtherForge", tokenAvailable, row.Kind)
		}
		if row.Action != landActionNone {
			t.Fatalf("tokenAvailable=%v: Action = %v, want landActionNone — no one-key MR action for GitLab (deferred)", tokenAvailable, row.Action)
		}
		if !strings.Contains(row.Label, "gitlab.com") {
			t.Fatalf("tokenAvailable=%v: Label = %q, want it to name the forge", tokenAvailable, row.Label)
		}
	}
}

// TestClassifyLandRowDrupalOrgForgeOffersPublishWithToken pins the arm this
// task fills: a git.drupalcode.org checkout with a workstation PAT on file
// gets its own row kind and a publish action — the dead end this checkout
// used to fall into (landRowOtherForge/landActionNone) is gone for this
// forge specifically.
func TestClassifyLandRowDrupalOrgForgeOffersPublishWithToken(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, OrgRepo: "project/module", Forge: "git.drupalcode.org", Branch: "1.0.x"}
	row := classifyLandRow(c, nil, prCheckPending, true, "")
	if row.Kind != landRowDrupalOrgPublish {
		t.Fatalf("Kind = %v, want landRowDrupalOrgPublish", row.Kind)
	}
	if row.Action != landActionPublish {
		t.Fatalf("Action = %v, want landActionPublish", row.Action)
	}
	if !strings.Contains(row.Label, "drupal.org") {
		t.Fatalf("Label = %q, want it to state what publication would do", row.Label)
	}
}

// TestClassifyLandRowDrupalOrgUnpushedStillOffersPublish pins the arm's
// PRIORITY, which is the whole reason the feature is reachable at all.
//
// The canonical drupal.org contribution starts by cloning a canonical
// project the contributor has NO push access to and committing locally, so
// the checkout is unpushed (or dirty, or both). With the drupal.org arm
// sitting below at-risk — as it first did — every such row was classified
// landRowAtRisk and offered "commit and push", an action that cannot succeed
// because this design deliberately puts no drupal.org credential in the
// guest. Publish was then reachable only once there was nothing left to
// publish.
//
// Both states must therefore reach the publish arm, and a dirty tree must
// still SAY it is dirty, because publication carries committed commits only.
func TestClassifyLandRowDrupalOrgUnpushedStillOffersPublish(t *testing.T) {
	for _, tc := range []struct {
		name      string
		checkout  checkouts.Checkout
		wantDirty bool
	}{
		{
			name:     "unpushed commits",
			checkout: checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStateUnpushed, Ahead: 3, LocalOnly: 3, OrgRepo: "project/module", Forge: "git.drupalcode.org", Branch: "1.0.x"},
		},
		{
			name:     "never pushed",
			checkout: checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStateNever, OrgRepo: "project/module", Forge: "git.drupalcode.org", Branch: "1.0.x"},
		},
		{
			name:      "dirty working tree",
			checkout:  checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, Dirty: 2, OrgRepo: "project/module", Forge: "git.drupalcode.org", Branch: "1.0.x"},
			wantDirty: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := classifyLandRow(tc.checkout, nil, prCheckPending, true, "")
			if row.Kind != landRowDrupalOrgPublish {
				t.Fatalf("Kind = %v, want landRowDrupalOrgPublish — a drupal.org checkout with local work is exactly what publication exists for, not an at-risk row offered a push that cannot succeed", row.Kind)
			}
			if row.Action != landActionPublish {
				t.Fatalf("Action = %v, want landActionPublish", row.Action)
			}
			if tc.wantDirty && !strings.Contains(row.Label, "uncommitted") {
				t.Fatalf("Label = %q, want it to name the uncommitted work that publication will NOT carry", row.Label)
			}
		})
	}
}

// TestClassifyLandRowDrupalOrgSSHHostIsRecognized pins the OTHER half of "is
// this drupal.org" — the host — which the test above takes for granted.
//
// drupal.org serves the same repositories on two hosts, split by protocol:
// git.drupalcode.org over HTTPS and git.drupal.org over SSH (see
// drupalorg.IsGitHost). A contributor who adds a remote the way drupal.org's
// own issue-fork "Show commands" panel tells them to gets the SSH one:
//
//	git remote add dubbot-3622063 git@git.drupal.org:issue/dubbot-3622063.git
//
// While this arm compared one host, such a checkout was not merely
// unpublishable — it was unrecognizable. It fell past this arm into at-risk
// and was offered exactly the commit-and-push the test above exists to
// prevent, which then died in the guest with "Permission denied
// (publickey)": the remote required a key, and no drupal.org credential is
// ever put in a guest. Both the enabled and the PAT-less arms are pinned,
// because a host this pane does not know silently skips both.
func TestClassifyLandRowDrupalOrgSSHHostIsRecognized(t *testing.T) {
	c := checkouts.Checkout{
		Path:      "/home/user/drupal.org/dubbot",
		PushState: checkouts.PushStateUnpushed,
		Ahead:     2,
		LocalOnly: 2,
		OrgRepo:   "issue/dubbot-3622063",
		Forge:     "git.drupal.org",
		Branch:    "3622063-allow-sites-to",
	}

	row := classifyLandRow(c, nil, prCheckPending, true, "")
	if row.Kind != landRowDrupalOrgPublish {
		t.Fatalf("Kind = %v, want landRowDrupalOrgPublish — git.drupal.org is drupal.org's SSH host, and a row that does not recognize it is offered a guest push that cannot authenticate", row.Kind)
	}
	if row.Action != landActionPublish {
		t.Fatalf("Action = %v, want landActionPublish", row.Action)
	}

	row = classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowDrupalOrgNoToken {
		t.Fatalf("Kind = %v, want landRowDrupalOrgNoToken — without a PAT the row must say why publish is disabled, not fall through to a push", row.Kind)
	}
	if row.Action != landActionNone {
		t.Fatalf("Action = %v, want landActionNone", row.Action)
	}
}

// TestClassifyLandRowDrupalOrgForgeNoTokenDisablesPublish pins AC5: an absent
// PAT disables the action with a VISIBLE REASON, rather than offering it and
// failing on it later.
func TestClassifyLandRowDrupalOrgForgeNoTokenDisablesPublish(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", PushState: checkouts.PushStatePushed, OrgRepo: "project/module", Forge: "git.drupalcode.org", Branch: "1.0.x"}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowDrupalOrgNoToken {
		t.Fatalf("Kind = %v, want landRowDrupalOrgNoToken", row.Kind)
	}
	if row.Action != landActionNone {
		t.Fatalf("Action = %v, want landActionNone — no PAT means no action to offer", row.Action)
	}
	if !strings.Contains(row.Label, "PAT") {
		t.Fatalf("Label = %q, want it to say WHY publish is unavailable", row.Label)
	}
}

// --- groupCheckouts: worktrees nested under their parent repo ---------------

func TestGroupCheckoutsWorktreeUnderParent(t *testing.T) {
	cs := []checkouts.Checkout{
		{Path: "/home/user/repo", Kind: checkouts.KindRepo},
		{Path: "/home/user/repo-wt", Kind: checkouts.KindWorktree, Parent: "/home/user/repo"},
	}
	groups := groupCheckouts(cs)
	if len(groups) != 1 {
		t.Fatalf("len(groups) = %d, want 1 (the worktree must nest, not stand alone)", len(groups))
	}
	if !groups[0].HasRepo || groups[0].Repo.Path != "/home/user/repo" {
		t.Fatalf("groups[0].Repo = %+v, want the repo row", groups[0].Repo)
	}
	if len(groups[0].Worktrees) != 1 || groups[0].Worktrees[0].Path != "/home/user/repo-wt" {
		t.Fatalf("groups[0].Worktrees = %+v, want the one worktree", groups[0].Worktrees)
	}
}

func TestGroupCheckoutsMultipleReposPreserveOrder(t *testing.T) {
	cs := []checkouts.Checkout{
		{Path: "/home/user/a", Kind: checkouts.KindRepo},
		{Path: "/home/user/b", Kind: checkouts.KindRepo},
		{Path: "/home/user/a-wt", Kind: checkouts.KindWorktree, Parent: "/home/user/a"},
		{Path: "/home/user/b-wt", Kind: checkouts.KindWorktree, Parent: "/home/user/b"},
	}
	groups := groupCheckouts(cs)
	if len(groups) != 2 {
		t.Fatalf("len(groups) = %d, want 2", len(groups))
	}
	if groups[0].Repo.Path != "/home/user/a" || groups[1].Repo.Path != "/home/user/b" {
		t.Fatalf("groups out of order: %+v", groups)
	}
	if len(groups[0].Worktrees) != 1 || groups[0].Worktrees[0].Path != "/home/user/a-wt" {
		t.Fatalf("groups[0] worktrees = %+v, want a's own worktree only", groups[0].Worktrees)
	}
	if len(groups[1].Worktrees) != 1 || groups[1].Worktrees[0].Path != "/home/user/b-wt" {
		t.Fatalf("groups[1] worktrees = %+v, want b's own worktree only", groups[1].Worktrees)
	}
}

func TestGroupCheckoutsOrphanWorktreeStillRendered(t *testing.T) {
	// The worktree's parent was cut by the sweep's own cap (or otherwise never
	// recorded) — it must still show up, standing alone, rather than vanish.
	cs := []checkouts.Checkout{
		{Path: "/home/user/repo", Kind: checkouts.KindRepo},
		{Path: "/home/user/orphan-wt", Kind: checkouts.KindWorktree, Parent: "/home/user/never-swept"},
	}
	groups := groupCheckouts(cs)
	if len(groups) != 2 {
		t.Fatalf("len(groups) = %d, want 2 (the repo, plus the orphan standing alone)", len(groups))
	}
	orphan := groups[1]
	if orphan.HasRepo {
		t.Fatalf("orphan group HasRepo = true, want false")
	}
	if len(orphan.Worktrees) != 1 || orphan.Worktrees[0].Path != "/home/user/orphan-wt" {
		t.Fatalf("orphan group worktrees = %+v, want the orphan", orphan.Worktrees)
	}
}

// --- buildLandRows: grouping + resolution folded into the flat row list ----

func TestBuildLandRowsIndentsWorktreesUnderParent(t *testing.T) {
	groups := groupCheckouts([]checkouts.Checkout{
		{Path: "/home/user/repo", Kind: checkouts.KindRepo, PushState: checkouts.PushStateNever},
		{Path: "/home/user/repo-wt", Kind: checkouts.KindWorktree, Parent: "/home/user/repo", PushState: checkouts.PushStateNever},
	})
	rows := buildLandRows(groups, map[string]resolvedPR{}, func(string) prCheck { return prCheckPending }, false, "")
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(rows))
	}
	if rows[0].Indent {
		t.Fatalf("rows[0] (the repo) is indented, want top-level")
	}
	if !rows[1].Indent {
		t.Fatalf("rows[1] (the worktree) is not indented, want it nested under its parent")
	}
}

func TestBuildLandRowsUsesResolvedPRPerPath(t *testing.T) {
	c := checkouts.Checkout{Path: "/home/user/repo", Kind: checkouts.KindRepo, PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com", Branch: "feature"}
	groups := groupCheckouts([]checkouts.Checkout{c})
	pr := &landgh.PR{Number: 9, URL: "https://github.com/acme/repo/pull/9"}
	rows := buildLandRows(groups, map[string]resolvedPR{"/home/user/repo": {pr: pr, state: prCheckDone}}, func(string) prCheck { return prCheckPending }, false, "")
	if rows[0].Kind != landRowPushedHasPR {
		t.Fatalf("rows[0].Kind = %v, want landRowPushedHasPR", rows[0].Kind)
	}
	if rows[0].PR != pr {
		t.Fatalf("rows[0].PR = %+v, want the resolved PR", rows[0].PR)
	}
}

// --- landDraftPRRun / landOpenBrowserRun: the dispatched action bodies -----

func TestLandDraftPRRunCreatesWhenGhAvailable(t *testing.T) {
	fake := &fakeGhActions{createPR: &landgh.PR{Number: 7, URL: "https://github.com/acme/repo/pull/7"}}
	run := landDraftPRRun(fake, true, landgh.Repo{Host: landgh.GitHubHost, OrgRepo: "acme/repo"}, "feature")
	var out strings.Builder
	if err := run(context.Background(), &out); err != nil {
		t.Fatalf("run() = %v, want nil", err)
	}
	if len(fake.createCalls) != 1 || fake.createCalls[0].orgRepo != "acme/repo" || fake.createCalls[0].branch != "feature" {
		t.Fatalf("CreateDraftPR calls = %+v, want exactly one call for acme/repo#feature", fake.createCalls)
	}
	if len(fake.opened) != 0 {
		t.Fatalf("OpenInBrowser calls = %v, want none — gh was available, so no browser fallback", fake.opened)
	}
	if !strings.Contains(out.String(), "#7") {
		t.Fatalf("output = %q, want it to name the created PR", out.String())
	}
}

// TestLandDraftPRRunOpensCompareURLWhenGhUnavailable is the acceptance
// criterion's graceful-degradation case: with host gh absent/unauthed
// (available == false), "Open draft PR" must NEVER call CreateDraftPR — it
// falls back to opening the gh-free compare URL in the browser instead, so
// the action is never simply dead without gh.
func TestLandDraftPRRunOpensCompareURLWhenGhUnavailable(t *testing.T) {
	fake := &fakeGhActions{availability: landgh.Availability{}}
	run := landDraftPRRun(fake, false, landgh.Repo{Host: landgh.GitHubHost, OrgRepo: "acme/repo"}, "feature")
	var out strings.Builder
	if err := run(context.Background(), &out); err != nil {
		t.Fatalf("run() = %v, want nil", err)
	}
	if len(fake.createCalls) != 0 {
		t.Fatalf("CreateDraftPR calls = %+v, want none — gh is unavailable", fake.createCalls)
	}
	wantURL := "https://github.com/acme/repo/pull/new/feature"
	if len(fake.opened) != 1 || fake.opened[0] != wantURL {
		t.Fatalf("OpenInBrowser calls = %v, want exactly one call opening %q", fake.opened, wantURL)
	}
	if !strings.Contains(out.String(), wantURL) {
		t.Fatalf("output = %q, want it to name the compare URL it opened", out.String())
	}
}

func TestLandOpenBrowserRunOpensThePRURL(t *testing.T) {
	fake := &fakeGhActions{}
	pr := &landgh.PR{Number: 5, URL: "https://github.com/acme/repo/pull/5"}
	run := landOpenBrowserRun(fake, landgh.Repo{Host: landgh.GitHubHost, OrgRepo: "acme/repo"}, pr)
	var out strings.Builder
	if err := run(context.Background(), &out); err != nil {
		t.Fatalf("run() = %v, want nil", err)
	}
	if len(fake.opened) != 1 || fake.opened[0] != pr.URL {
		t.Fatalf("OpenInBrowser calls = %v, want exactly one call opening %q", fake.opened, pr.URL)
	}
}

func TestLandOpenBrowserRunFallsBackToConstructedURL(t *testing.T) {
	// gh's response happened not to carry a URL: PRURL must fill the gap.
	fake := &fakeGhActions{}
	pr := &landgh.PR{Number: 5}
	run := landOpenBrowserRun(fake, landgh.Repo{Host: landgh.GitHubHost, OrgRepo: "acme/repo"}, pr)
	var out strings.Builder
	if err := run(context.Background(), &out); err != nil {
		t.Fatalf("run() = %v, want nil", err)
	}
	want := "https://github.com/acme/repo/pull/5"
	if len(fake.opened) != 1 || fake.opened[0] != want {
		t.Fatalf("OpenInBrowser calls = %v, want exactly one call opening %q", fake.opened, want)
	}
}

// --- The pane wired into the model: open, navigate, act --------------------

func landingTestVM(t *testing.T, name string) (model, boardVM) {
	t.Helper()
	m := newTestModel(t)
	m = resized(m, 100, 40)
	m = putOnBoard(t, m, vm.VM{Name: name, Status: limaRunning, CPUs: 2})
	v, ok := m.focusedVM()
	if !ok {
		t.Fatalf("putOnBoard did not focus %s", name)
	}
	return m, v
}

func TestOpenLandingPaneGroupsAndSwitchesView(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/repo", Kind: checkouts.KindRepo, Branch: "main", PushState: checkouts.PushStateNever},
			{Path: "/home/user/repo-wt", Kind: checkouts.KindWorktree, Parent: "/home/user/repo", Branch: "feature", PushState: checkouts.PushStateNever},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{availability: landgh.Availability{}}

	cmd := m.openLandingPane(v)
	if m.view != viewLanding {
		t.Fatalf("view = %v, want viewLanding", m.view)
	}
	if len(m.landing.rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2 (grouped repo + worktree)", len(m.landing.rows))
	}
	if m.landing.rows[1].Indent != true {
		t.Fatalf("rows[1].Indent = false, want the worktree indented under its parent")
	}
	if cmd == nil {
		t.Fatal("openLandingPane returned a nil cmd — the availability check must always fire")
	}
}

// TestLandingAvailableFiresPRStateOnlyForPushedGitHubRows drives the full
// open -> availability-check -> per-row PRState sequence through the real
// teaLoop harness (jobs_test.go), asserting that ONLY the pushed GitHub
// checkout gets an authoritative lookup: the GitLab row (gh scope is
// GitHub-only) and the never-pushed row (nothing to check) must not.
func TestLandingAvailableFiresPRStateOnlyForPushedGitHubRows(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/gh-repo", Kind: checkouts.KindRepo, Branch: "feature", OrgRepo: "acme/repo", Forge: "github.com", PushState: checkouts.PushStatePushed},
			{Path: "/home/user/gitlab-repo", Kind: checkouts.KindRepo, Branch: "feature", OrgRepo: "group/repo", Forge: "gitlab.com", PushState: checkouts.PushStatePushed},
			{Path: "/home/user/local-repo", Kind: checkouts.KindRepo, Branch: "wip", PushState: checkouts.PushStateNever},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	fake := &fakeGhActions{availability: ghUp(), prState: &landgh.PR{Number: 11, URL: "https://github.com/acme/repo/pull/11"}}
	m.ghActions = fake
	cmd := m.openLandingPane(v)

	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("PR state resolved for the github.com row", func(m model) bool {
		row := m.landing.rows[0]
		return row.PRResolved && row.Kind == landRowPushedHasPR
	})

	if len(fake.prStateCalls) != 1 {
		t.Fatalf("PRState calls = %+v, want exactly one (the github.com row only)", fake.prStateCalls)
	}
	if fake.prStateCalls[0].orgRepo != "acme/repo" || fake.prStateCalls[0].branch != "feature" {
		t.Fatalf("PRState call = %+v, want acme/repo#feature", fake.prStateCalls[0])
	}
	// The GitLab and never-pushed rows stay exactly as classifyLandRow put
	// them without any resolution ever landing for them.
	if l.m.landing.rows[1].PRResolved {
		t.Fatal("the GitLab row must never receive an authoritative PRState resolution (gh scope is GitHub-only)")
	}
	if l.m.landing.rows[2].PRResolved {
		t.Fatal("the never-pushed row must never receive a PRState resolution")
	}
}

// TestHandleLandingAvailableDropsStaleResult proves a result for a VM the
// pane has since moved on from (closed and reopened on a different VM) is
// recognized as stale and ignored, rather than corrupting the CURRENT pane's
// state.
func TestHandleLandingAvailableDropsStaleResult(t *testing.T) {
	m, v := landingTestVM(t, "web")
	m.ghActions = &fakeGhActions{availability: ghUp()}
	m.openLandingPane(v)

	// A result for a DIFFERENT vm name — as if the pane had moved on.
	cmd := m.handleLandingAvailable(landingAvailableMsg{host: landgh.GitHubHost, scope: v.scope, vm: "some-other-vm", availability: ghUp()})
	if cmd != nil {
		t.Fatal("a stale availability result must not fire any further commands")
	}
	if len(m.landing.gh) != 0 {
		t.Fatal("a stale availability result must not be folded into the pane's current state")
	}
}

// TestHandleLandingPRStateDropsStaleResult mirrors the above for a stale
// PRState result.
func TestHandleLandingPRStateDropsStaleResult(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/repo", Kind: checkouts.KindRepo, Branch: "feature", OrgRepo: "acme/repo", Forge: "github.com", PushState: checkouts.PushStatePushed},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)

	pr := &landgh.PR{Number: 3}
	m.handleLandingPRState(landingPRStateMsg{scope: v.scope, vm: "some-other-vm", path: "/home/user/repo", pr: pr})
	if m.landing.rows[0].PRResolved {
		t.Fatal("a stale PRState result must not be folded into the pane's current rows")
	}
}

// TestHandleLandingPRStateIgnoresErrors: a failed authoritative check must
// leave the row on its provisional hint rather than being folded in as a
// (bogus) resolution.
func TestHandleLandingPRStateIgnoresErrors(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/repo", Kind: checkouts.KindRepo, Branch: "feature", OrgRepo: "acme/repo", Forge: "github.com", PushState: checkouts.PushStatePushed},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)

	m.handleLandingPRState(landingPRStateMsg{scope: v.scope, vm: v.Name, path: "/home/user/repo", err: errors.New("boom")})
	if m.landing.rows[0].PRResolved {
		t.Fatal("an error result must not mark the row resolved")
	}
}

// --- Navigation and dispatch, driven through real key presses --------------

func TestUpdateLandingCursorMovesWithinBounds(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/a", Kind: checkouts.KindRepo, PushState: checkouts.PushStateNever},
			{Path: "/home/user/b", Kind: checkouts.KindRepo, PushState: checkouts.PushStateNever},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)

	if m.landing.cursor != 0 {
		t.Fatalf("initial cursor = %d, want 0", m.landing.cursor)
	}
	next, _ := m.updateLanding(tea.KeyPressMsg{Code: tea.KeyUp})
	m = next.(model)
	if m.landing.cursor != 0 {
		t.Fatalf("cursor after Up at the top = %d, want 0 (clamped)", m.landing.cursor)
	}
	next, _ = m.updateLanding(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(model)
	if m.landing.cursor != 1 {
		t.Fatalf("cursor after Down = %d, want 1", m.landing.cursor)
	}
	next, _ = m.updateLanding(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(model)
	if m.landing.cursor != 1 {
		t.Fatalf("cursor after Down past the end = %d, want 1 (clamped)", m.landing.cursor)
	}
}

func TestUpdateLandingBackReturnsToBoard(t *testing.T) {
	m, v := landingTestVM(t, "web")
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)

	next, _ := m.updateLanding(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(model)
	if m.view != viewBoard {
		t.Fatalf("view after Back = %v, want viewBoard", m.view)
	}
}

func TestUpdateLandingActKeyRunsTheRowsActionAsAJob(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/repo", Kind: checkouts.KindRepo, Branch: "feature", OrgRepo: "acme/repo", Forge: "github.com", PushState: checkouts.PushStatePushed},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	fake := &fakeGhActions{availability: ghUp(), createPR: &landgh.PR{Number: 21, URL: "https://github.com/acme/repo/pull/21"}}
	m.ghActions = fake
	m.openLandingPane(v)
	// simulate the availability check having already resolved
	m.landing.gh = ghOnGitHub(ghUp())

	next, cmd := m.updateLanding(tea.KeyPressMsg{Code: 'o', Text: "o"})
	m = next.(model)
	if cmd == nil {
		t.Fatal("the act key produced no command — the row's action must dispatch as a job")
	}
	if m.view != viewProgress {
		t.Fatalf("view after dispatching the action = %v, want viewProgress (the job/log plumbing)", m.view)
	}
	jk := landKey(v.scope, v.Name)
	snap, ok := m.jobs.snapshot(jk)
	if !ok {
		t.Fatal("no job was registered under the land key — the action must reuse jobs.go's registry")
	}
	if !strings.Contains(snap.Title, "Open draft PR") {
		t.Fatalf("job title = %q, want it to name the draft-PR action", snap.Title)
	}

	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the land job to finish", func(m model) bool {
		s, ok := m.jobs.snapshot(jk)
		return ok && !s.Running()
	})
	final, _ := l.m.jobs.snapshot(jk)
	if final.Failed() {
		t.Fatalf("job failed: %v", final.Err)
	}
	if !strings.Contains(final.Output, "#21") {
		t.Fatalf("job output = %q, want it to name the created PR", final.Output)
	}
	if len(fake.createCalls) != 1 {
		t.Fatalf("CreateDraftPR calls = %+v, want exactly one", fake.createCalls)
	}
}

// --- Rendering: grouping is visible in the pane's own view ------------------

func TestLandingViewShowsWorktreeIndentedAfterItsRepo(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/repo", Kind: checkouts.KindRepo, Branch: "main", PushState: checkouts.PushStateNever},
			{Path: "/home/user/repo-wt", Kind: checkouts.KindWorktree, Parent: "/home/user/repo", Branch: "feature", PushState: checkouts.PushStateNever},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{availability: landgh.Availability{}}
	m.openLandingPane(v)
	m.landing.gh = ghOnGitHub(landgh.Availability{})

	rendered := ansi.Strip(m.landingView())
	repoIdx := strings.Index(rendered, "/home/user/repo ")
	wtIdx := strings.Index(rendered, "/home/user/repo-wt")
	if repoIdx < 0 || wtIdx < 0 {
		t.Fatalf("rendered view is missing a row:\n%s", rendered)
	}
	if wtIdx < repoIdx {
		t.Fatalf("the worktree row must render AFTER its parent repo row:\n%s", rendered)
	}
	if !strings.Contains(rendered, "└─") {
		t.Fatalf("rendered view has no indentation marker for the nested worktree:\n%s", rendered)
	}
	if !strings.Contains(rendered, "gh: not installed") {
		t.Fatalf("rendered view = %q, want it to surface the gh-not-installed mode", rendered)
	}
}

func TestLandingViewNoCheckoutsYet(t *testing.T) {
	m, v := landingTestVM(t, "web")
	m.ghActions = &fakeGhActions{availability: ghUp()}
	m.openLandingPane(v)
	m.landing.gh = ghOnGitHub(ghUp())

	rendered := ansi.Strip(m.landingView())
	if !strings.Contains(rendered, "No git checkouts discovered yet") {
		t.Fatalf("rendered view = %q, want the empty-registry hint", rendered)
	}
	if !strings.Contains(rendered, "gh: available") {
		t.Fatalf("rendered view = %q, want it to surface the gh-available mode", rendered)
	}
}

func TestLandingViewDetachedHeadLabel(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/repo", Kind: checkouts.KindRepo, Branch: "", PushState: checkouts.PushStateNever},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)

	rendered := ansi.Strip(m.landingView())
	if !strings.Contains(rendered, "(detached)") {
		t.Fatalf("rendered view = %q, want a detached-HEAD label for an empty branch", rendered)
	}
}

func TestGhModeLabelAllModes(t *testing.T) {
	checking := landingPane{}
	if got := checking.ghModeLabel(); !strings.Contains(got, "checking") {
		t.Fatalf("ghModeLabel(unchecked) = %q, want it to say it is still checking", got)
	}
	available := landingPane{gh: ghOnGitHub(ghUp())}
	if got := available.ghModeLabel(); !strings.Contains(got, "available") {
		t.Fatalf("ghModeLabel(available) = %q, want it to say gh is available", got)
	}
	// The two degraded modes are named separately and must NOT be
	// interchangeable: telling someone with gh installed that it is "not
	// installed" sends them to fix the wrong thing. The unauthenticated case is
	// the one a shell-alias credential injector (e.g. the 1Password gh plugin)
	// produces, since gh is exec'd argv-only and never through a shell.
	notInstalled := landingPane{gh: ghOnGitHub(landgh.Availability{})}
	if got := notInstalled.ghModeLabel(); !strings.Contains(got, "not installed") {
		t.Fatalf("ghModeLabel(not installed) = %q, want it to say gh is not installed", got)
	}
	notAuthed := landingPane{gh: ghOnGitHub(landgh.Availability{Installed: true})}
	got := notAuthed.ghModeLabel()
	if !strings.Contains(got, "not authenticated") {
		t.Fatalf("ghModeLabel(not authenticated) = %q, want it to say gh is not authenticated", got)
	}
	if strings.Contains(got, "not installed") {
		t.Fatalf("ghModeLabel(not authenticated) = %q, must not claim gh is missing when it is present", got)
	}
	if !strings.Contains(got, "gh auth login") {
		t.Fatalf("ghModeLabel(not authenticated) = %q, want it to name the fix", got)
	}
	// Every degraded mode must still say what happens instead.
	for name, p := range map[string]landingPane{"not installed": notInstalled, "not authenticated": notAuthed} {
		if !strings.Contains(p.ghModeLabel(), "compare URL") {
			t.Fatalf("ghModeLabel(%s) = %q, want it to name the browser fallback", name, p.ghModeLabel())
		}
	}
}

func TestStyleForLandRowEveryKind(t *testing.T) {
	kinds := []landRowKind{
		landRowLocalOnly, landRowAtRisk, landRowPushedNoPR, landRowPushedHasPR,
		landRowOtherForge, landRowNothingToLand, landRowDrupalOrgPublish, landRowDrupalOrgNoToken,
	}
	for _, k := range kinds {
		if got := styleForLandRow(k).Render("x"); ansi.Strip(got) != "x" {
			t.Fatalf("styleForLandRow(%v).Render(\"x\") stripped = %q, want \"x\"", k, ansi.Strip(got))
		}
	}
}

// TestClassifyLandRowNothingToLand pins the pane's half of the pristine-clone
// fix: a checkout parked on its repo's default branch offers NO action. The
// previous behaviour offered "Open draft PR", which would have asked GitHub to
// open a main -> main PR — a request it rejects outright.
func TestClassifyLandRowNothingToLand(t *testing.T) {
	c := checkouts.Checkout{
		Path: "/home/u/repo", Branch: "main", DefaultBranch: "main",
		PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com",
	}
	row := classifyLandRow(c, nil, prCheckPending, false, "")
	if row.Kind != landRowNothingToLand {
		t.Fatalf("Kind = %v, want landRowNothingToLand", row.Kind)
	}
	if row.Action != landActionNone {
		t.Fatalf("Action = %v, want landActionNone", row.Action)
	}
	// Exact equality, which also pins that the row never picks up the
	// "(checking…)" suffix: it needs no gh lookup, so it must not claim to be
	// waiting on one.
	if row.Label != "nothing to land" {
		t.Fatalf("Label = %q, want %q", row.Label, "nothing to land")
	}

	// A feature branch in the same repo is unaffected.
	c.Branch = "feature"
	if got := classifyLandRow(c, nil, prCheckDone, false, ""); got.Kind != landRowPushedNoPR || got.Action != landActionOpenDraftPR {
		t.Fatalf("feature branch classified as %v/%v, want landRowPushedNoPR/landActionOpenDraftPR", got.Kind, got.Action)
	}
}

// TestNothingToLandRowsSkipTheGhLookup pins that a default-branch checkout
// costs no gh round trip: the pane already knows there is no branch-vs-trunk
// PR to find, so querying for one would spend a network call per clone.
func TestNothingToLandRowsSkipTheGhLookup(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/u/clone", Branch: "main", DefaultBranch: "main", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com"},
			{Path: "/home/u/work", Branch: "feature", DefaultBranch: "main", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com"},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	fake := &fakeGhActions{availability: ghUp()}
	m.ghActions = fake
	m.openLandingPane(v)

	cmd := m.handleLandingAvailable(landingAvailableMsg{
		host:  landgh.GitHubHost,
		scope: v.scope, vm: v.Name,
		availability: ghUp(),
	})
	if cmd != nil {
		cmd() // drain the batch so the fake records its calls
	}
	for _, call := range fake.prStateCalls {
		if call.branch == "main" {
			t.Fatalf("a default-branch checkout triggered a gh PR lookup: %+v", fake.prStateCalls)
		}
	}
}

// TestGhModeLabelOnePasswordPath pins that a 1Password-plugin user gets advice
// that fits their setup: their gh works and their token is in the vault, so
// "run gh auth login" would send them to fix the wrong thing.
func TestGhModeLabelOnePasswordPath(t *testing.T) {
	p := landingPane{gh: ghOnGitHub(landgh.Availability{Installed: true, ViaOnePassword: true})}
	got := p.ghModeLabel()
	if !strings.Contains(got, "1Password") {
		t.Fatalf("ghModeLabel = %q, want it to name 1Password", got)
	}
	if strings.Contains(got, "gh auth login") {
		t.Fatalf("ghModeLabel = %q, must not tell a 1Password user to re-auth gh itself", got)
	}
	if !strings.Contains(got, "compare URL") {
		t.Fatalf("ghModeLabel = %q, want it to name the browser fallback", got)
	}
}

// TestLandingActLabelNamesTheRealAction pins that the footer says what the act
// key would DO to the focused row, rather than a generic "act" that made the
// user press the key to find out. The actions differ enough — one opens an
// editor and pushes, one creates a PR, one opens a browser — that the
// difference is worth knowing beforehand.
func TestLandingActLabelNamesTheRealAction(t *testing.T) {
	cases := []struct {
		name string
		c    checkouts.Checkout
		want string
	}{
		{"dirty", checkouts.Checkout{Path: "/a", Branch: "f", PushState: checkouts.PushStateNever, Dirty: 2, OrgRepo: "acme/repo", Forge: "github.com"}, "commit + push"},
		// Clean but unpushed: promising an editor that never opens would be
		// worse than saying nothing.
		{"unpushed, clean", checkouts.Checkout{Path: "/a", Branch: "f", PushState: checkouts.PushStateUnpushed, Ahead: 2, LocalOnly: 2, OrgRepo: "acme/repo", Forge: "github.com"}, "push"},
		{"never pushed, clean", checkouts.Checkout{Path: "/a", Branch: "f", PushState: checkouts.PushStateNever, OrgRepo: "acme/repo", Forge: "github.com"}, "push"},
		{"pushed, no PR", checkouts.Checkout{Path: "/a", Branch: "f", DefaultBranch: "main", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com"}, "open draft PR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := landingPane{rows: []landRow{classifyLandRow(tc.c, nil, prCheckDone, false, "")}}
			if got := p.landingActBinding().Help().Desc; got != tc.want {
				t.Fatalf("act label = %q, want %q", got, tc.want)
			}
		})
	}

	// An existing PR is the browser case.
	withPR := checkouts.Checkout{Path: "/a", Branch: "f", DefaultBranch: "main", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com"}
	p := landingPane{rows: []landRow{classifyLandRow(withPR, &landgh.PR{Number: 7}, prCheckDone, false, "")}}
	if got := p.landingActBinding().Help().Desc; got != "open in browser" {
		t.Fatalf("act label = %q, want %q", got, "open in browser")
	}
}

// TestLandingActKeyHiddenWhenTheRowHasNoAction pins that the footer never
// advertises a key that would do nothing — a "nothing to land" row has no
// action, so the binding is disabled and drops out of the help bar.
func TestLandingActKeyHiddenWhenTheRowHasNoAction(t *testing.T) {
	clone := checkouts.Checkout{Path: "/a", Branch: "main", DefaultBranch: "main", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com"}
	p := landingPane{rows: []landRow{classifyLandRow(clone, nil, prCheckDone, false, "")}}
	if p.landingActBinding().Enabled() {
		t.Fatal("the act key must be disabled on a row with no action")
	}
}

// TestLandingFooterDoesNotClaimEnterMoves pins a footer bug worth not
// reintroducing: the pane used to borrow the FORM's cursor keys, whose help
// reads "next field" and whose binding includes ENTER — so the footer claimed
// enter moved the cursor down while enter actually ran the row's action.
func TestLandingFooterDoesNotClaimEnterMoves(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/a", Branch: "f", PushState: checkouts.PushStateUnpushed, Ahead: 1, LocalOnly: 1, OrgRepo: "acme/repo", Forge: "github.com"},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)

	for _, b := range m.landingHelp() {
		if !b.Enabled() {
			continue
		}
		if strings.Contains(b.Help().Desc, "field") {
			t.Fatalf("footer describes a checkout row as a form field: %q", b.Help().Desc)
		}
		if b.Help().Desc == "move" && strings.Contains(b.Help().Key, "enter") {
			t.Fatalf("footer claims enter moves the cursor, but enter runs the row action: %q", b.Help().Key)
		}
	}

	// And enter really does act rather than move.
	m.landing.cursor = 0
	next, cmd := m.updateLanding(tea.KeyPressMsg{Code: tea.KeyEnter})
	if next.(model).landing.cursor != 0 {
		t.Fatal("enter moved the cursor; it should have run the row's action")
	}
	if cmd == nil {
		t.Fatal("enter should have dispatched the row's action")
	}
}

// TestLandingScanLabel pins the freshness line: the pane reads a cache the
// background sweep refreshes about every 60s, and without an age on screen
// three-second-old and three-minute-old data looked identical — worst right
// after the user has committed inside the VM's own shell.
func TestLandingScanLabel(t *testing.T) {
	now := time.Now()

	fresh := landingPane{sweptAt: now.Add(-90 * time.Second)}
	got := fresh.scanLabel(now)
	if !strings.Contains(got, "1m ago") {
		t.Fatalf("scanLabel = %q, want it to name the age", got)
	}
	if strings.Contains(got, "ago ago") {
		t.Fatalf("scanLabel = %q: formatAgo already carries \"ago\"", got)
	}
	if !strings.Contains(got, "r to rescan") {
		t.Fatalf("scanLabel = %q, want it to name the refresh key", got)
	}

	// Never swept: say so rather than render an age off a zero time.
	never := landingPane{}
	if got := never.scanLabel(now); strings.Contains(got, "1970") || strings.Contains(got, "ago") {
		t.Fatalf("scanLabel(never swept) = %q, want no fabricated age", got)
	}

	if got := (landingPane{scanning: true}).scanLabel(now); !strings.Contains(got, "rescanning") {
		t.Fatalf("scanLabel(scanning) = %q, want it to say a rescan is in flight", got)
	}
}

// TestLandingRescanKey drives the `r` key: it fires a rescan, refuses to start
// a second while one is in flight, and — crucially — clears the in-flight flag
// even when the rescan FAILS, or the header would say "rescanning…" forever
// and the key would look dead from then on.
func TestLandingRescanKey(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{{Path: "/a", Branch: "f", PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com"}},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)

	next, cmd := m.updateLanding(runeKey('r'))
	m = next.(model)
	if cmd == nil {
		t.Fatal("'r' should dispatch a rescan")
	}
	if !m.landing.scanning {
		t.Fatal("'r' should mark the pane as scanning")
	}

	// A second press while one is in flight must not race it.
	if _, cmd2 := m.updateLanding(runeKey('r')); cmd2 != nil {
		t.Fatal("a second 'r' while scanning must not dispatch another rescan")
	}

	// A FAILED rescan still clears the flag.
	_ = m.handleLandRefresh(landRefreshMsg{scope: v.scope, vm: v.Name, err: errors.New("guest went away")})
	if m.landing.scanning {
		t.Fatal("a failed rescan must clear the scanning flag, or the key looks dead forever")
	}

	// A successful one folds fresh rows in and records the new age.
	swept := time.Now()
	m.landing.scanning = true
	_ = m.handleLandRefresh(landRefreshMsg{scope: v.scope, vm: v.Name, vc: checkouts.VMCheckouts{
		SweptAt:   swept,
		Checkouts: []checkouts.Checkout{{Path: "/a", Branch: "f", PushState: checkouts.PushStateUnpushed, Ahead: 4, LocalOnly: 4, OrgRepo: "acme/repo", Forge: "github.com"}},
	}})
	_ = swept
	if m.landing.scanning {
		t.Fatal("a completed rescan must clear the scanning flag")
	}
	if !m.landing.sweptAt.Equal(swept) {
		t.Fatalf("sweptAt = %v, want the fresh sweep's timestamp %v", m.landing.sweptAt, swept)
	}
	if len(m.landing.rows) != 1 || m.landing.rows[0].Checkout.Ahead != 4 {
		t.Fatalf("rows were not rebuilt from the fresh sweep: %+v", m.landing.rows)
	}
}

// TestPRCheckStatesReadHonestly pins that "(checking…)" appears ONLY while a
// lookup is genuinely in flight.
//
// The pane used to carry a plain "resolved bool", so every row without an
// answer rendered as "(checking…)" — including the two cases where no answer
// was ever coming. With host gh unusable, handleLandingAvailable fired no
// lookups at all; when a lookup FAILED, its result was dropped without being
// recorded. Both left a row claiming to be checking, forever, with nothing
// checking. A row that cannot know must say it does not know.
func TestPRCheckStatesReadHonestly(t *testing.T) {
	c := checkouts.Checkout{
		Path: "/home/u/repo", Branch: "feature", DefaultBranch: "main",
		PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com",
	}
	cases := []struct {
		name  string
		check prCheck
		want  string
	}{
		{"in flight", prCheckPending, "pushed · no PR (checking…)"},
		{"answered: no PR", prCheckDone, "pushed · no PR"},
		{"no usable gh", prCheckSkipped, "pushed · PR state unknown (no usable gh)"},
		{"lookup failed", prCheckFailed, "pushed · PR state unknown (check failed)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyLandRow(c, nil, tc.check, false, "").Label
			if got != tc.want {
				t.Fatalf("Label = %q, want %q", got, tc.want)
			}
			if tc.check != prCheckPending && strings.Contains(got, "checking") {
				t.Fatalf("Label = %q claims to be checking, but nothing is", got)
			}
		})
	}
}

// TestNoUsableGhStopsClaimingToCheck drives the real path for the case a user
// actually hit: the header says gh is unusable, and the rows underneath must
// not sit on "(checking…)" for a lookup that will never fire.
func TestNoUsableGhStopsClaimingToCheck(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{{
			Path: "/home/u/repo", Branch: "feature", DefaultBranch: "main",
			PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com",
		}},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	fake := &fakeGhActions{}
	m.ghActions = fake
	m.openLandingPane(v)

	// Before the probe answers, "checking…" is honest: a lookup may still come.
	if !strings.Contains(m.landing.rows[0].Label, "checking") {
		t.Fatalf("before the probe answers, want a checking label, got %q", m.landing.rows[0].Label)
	}

	cmd := m.handleLandingAvailable(landingAvailableMsg{
		host:  landgh.GitHubHost,
		scope: v.scope, vm: v.Name,
		availability: landgh.Availability{Installed: true}, // installed, not authed
	})
	if cmd != nil {
		t.Fatal("no lookups should be dispatched when gh is unusable")
	}
	if len(fake.prStateCalls) != 0 {
		t.Fatalf("gh was queried despite being unusable: %+v", fake.prStateCalls)
	}
	got := m.landing.rows[0].Label
	if strings.Contains(got, "checking") {
		t.Fatalf("row = %q: nothing is checking, and nothing will", got)
	}
	if !strings.Contains(got, "unknown") {
		t.Fatalf("row = %q, want it to admit the PR state is unknown", got)
	}
	// The action is still offered — it falls back to the compare URL.
	if m.landing.rows[0].Action != landActionOpenDraftPR {
		t.Fatalf("Action = %v, want the draft-PR action to remain available", m.landing.rows[0].Action)
	}
}

// TestRescanChecksNewlySurfacedCheckouts pins the third way a row could get
// stuck: a rescan can surface a checkout that did not exist when the pane
// opened (the user just made a branch), and nothing was dispatching a lookup
// for it.
func TestRescanChecksNewlySurfacedCheckouts(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	fake := &fakeGhActions{availability: ghUp()}
	m.ghActions = fake
	m.openLandingPane(v)
	m.landing.gh = ghOnGitHub(ghUp())

	cmd := m.handleLandRefresh(landRefreshMsg{scope: v.scope, vm: v.Name, vc: checkouts.VMCheckouts{
		SweptAt: time.Now(),
		Checkouts: []checkouts.Checkout{{
			Path: "/home/u/new", Branch: "brand-new", DefaultBranch: "main",
			PushState: checkouts.PushStatePushed, OrgRepo: "acme/repo", Forge: "github.com",
		}},
	}})
	if cmd == nil {
		t.Fatal("a rescan that surfaced a new pushed checkout should dispatch a PR lookup for it")
	}
	cmd() // drain the batch
	var sawBranch bool
	for _, call := range fake.prStateCalls {
		if call.branch == "brand-new" {
			sawBranch = true
		}
	}
	if !sawBranch {
		t.Fatalf("no lookup fired for the newly surfaced checkout: %+v", fake.prStateCalls)
	}
}

// --- drupal.org publish flow: confirmation, cancel, and the full round trip

// TestLandingPublishCancelPublishesNothing pins the AC3/AC7 requirement that
// cancelling the confirmation publishes nothing: pressing 'n' at
// publishConfirm must clear the flow WITHOUT ever calling
// drupalOrgActions.Publish.
func TestLandingPublishCancelPublishesNothing(t *testing.T) {
	m := newTestModel(t)
	cs, dest, text := landingPublishFixture(t)
	fake := &fakeDrupalOrgActions{tokenAvailable: true}
	m.drupalOrgActions = fake
	m.landing.publish = &landingPublish{
		checkout: checkouts.Checkout{Path: "/home/u/repo"},
		stage:    publishConfirm,
		dest:     dest,
		cs:       cs,
		text:     text,
	}

	next, cmd := m.updateLanding(runeKey('n'))
	m = next.(model)
	if cmd != nil {
		t.Fatal("cancel must not return a command")
	}
	if m.landing.publish != nil {
		t.Fatal("cancel must clear the pending publish flow")
	}
	if len(fake.publishCalls) != 0 {
		t.Fatalf("Publish was called %d time(s) after cancel, want 0", len(fake.publishCalls))
	}

	// esc is the same cancel, per the pane's confirm/cancel idiom (m.keys.Cancel).
	m.landing.publish = &landingPublish{stage: publishConfirm, dest: dest, cs: cs, text: text}
	next, _ = m.updateLanding(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(model)
	if m.landing.publish != nil {
		t.Fatal("esc must also clear the pending publish flow")
	}
	if len(fake.publishCalls) != 0 {
		t.Fatalf("Publish was called %d time(s) after esc-cancel, want 0", len(fake.publishCalls))
	}
}

// TestLandingPublishConfirmationViewShowsDestinationAndFiles pins AC3/AC7:
// the confirmation view renders task 4's confirmation text — the destination
// and the file list — not a summary.
func TestLandingPublishConfirmationViewShowsDestinationAndFiles(t *testing.T) {
	m := newTestModel(t)
	m = resized(m, 100, 40)
	cs, dest, text := landingPublishFixture(t)
	m.landing.publish = &landingPublish{
		checkout: checkouts.Checkout{Path: "/home/u/repo"},
		stage:    publishConfirm,
		dest:     dest,
		cs:       cs,
		text:     text,
	}

	rendered := ansi.Strip(m.landingView())
	if !strings.Contains(rendered, dest.ForkPath) {
		t.Fatalf("rendered view = %q, want it to contain the destination %q", rendered, dest.ForkPath)
	}
	if !strings.Contains(rendered, "foo.txt") {
		t.Fatalf("rendered view = %q, want it to contain the changed file's path", rendered)
	}
	if !strings.Contains(rendered, "hello") {
		t.Fatalf("rendered view = %q, want it to contain the file's resulting content", rendered)
	}
	if !strings.Contains(rendered, "[y] yes") || !strings.Contains(rendered, "[n] cancel") {
		t.Fatalf("rendered view = %q, want the pane's confirm/cancel idiom", rendered)
	}
}

// collectFixtureRaw builds one guest change-set collection stream — the wire
// format drupalorg.ParseCollect decodes (internal/drupalorg/collect.go) — for
// a single commit with a single created file, for a fake ShellOut to return.
// The delimiter literals mirror collect.go's own unexported
// collectFileDelim/collectCommitDelim constants; this is an integration test
// of the UI's wiring, not of ParseCollect itself (covered by drupalorg's own
// tests), so canning the wire text directly is the point.
func collectFixtureRaw() string {
	enc := base64.StdEncoding.EncodeToString
	var b strings.Builder
	b.WriteString("name=" + enc([]byte("Dev Eloper")) + "\n")
	b.WriteString("email=" + enc([]byte("dev@example.com")) + "\n")
	b.WriteString("msg=" + enc([]byte("Fix the thing")) + "\n")
	b.WriteString("kind=A\n")
	b.WriteString("path=" + enc([]byte("foo.txt")) + "\n")
	b.WriteString("content=" + enc([]byte("hello\n")) + "\n")
	b.WriteString("---sand-collect-file---\n")
	b.WriteString("---sand-collect-commit---\n")
	return b.String()
}

// TestLandingPublishFlowEndToEnd drives the full publish flow through real
// key presses: the guest remote read -> the issue prompt (reached because
// THIS checkout's remote is the canonical project, which names no issue) ->
// guest collection -> anonymous fork resolution -> confirmation -> 'y' -> the
// job registry, asserting the dispatched job's output carries the per-commit
// result and the merge request drupalOrgActions reports, exactly like every
// other landing job.
//
// TestLandingPublishDerivesIssueFromForkRemote below is its counterpart for
// the case that skips the prompt entirely.
func TestLandingPublishFlowEndToEnd(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{
				Path: "/home/u/mod", Kind: checkouts.KindRepo, Branch: "1234-fix", DefaultBranch: "1.0.x",
				OrgRepo: "project/mod", Forge: "git.drupalcode.org", PushState: checkouts.PushStatePushed,
			},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{availability: ghUp()}
	fakeDO := &fakeDrupalOrgActions{
		tokenAvailable: true,
		fork: &drupalorg.ProjectInfo{ID: 99, DefaultBranch: "1.0.x", ForkedFromProject: &drupalorg.ForkedFromProject{
			ID: 42, PathWithNamespace: "project/mod", DefaultBranch: "1.0.x",
		}},
		publishResult: drupalorg.Result{
			Commits: []drupalorg.CommitResult{
				{Index: 0, Subject: "Fix the thing", Status: drupalorg.CommitLanded, SHA: "abc123"},
			},
			MergeRequest:       &drupalorg.MergeRequest{IID: 7, WebURL: "https://git.drupalcode.org/mr/7"},
			MergeRequestOpened: true,
		},
	}
	m.drupalOrgActions = fakeDO

	// The publish flow runs two guest scripts through Provider.RunArgv,
	// captured via a real exec.CommandContext (runGuestScript) — never
	// Provider.ShellOut (see task 6's acceptance criteria, cited on
	// provider.RunCaptured's doc comment). RunArgvFunc below returns a real,
	// harmless argv ("cat" of a canned fixture file) for each of the two
	// scripts, routed by comparing expr against the known literal
	// shared remote-info script — exactly what a real exec.CommandContext call
	// would run, just against fixture text instead of a real guest.
	remoteInfoFile := filepath.Join(t.TempDir(), "remoteinfo")
	if err := os.WriteFile(remoteInfoFile, []byte("https://git.drupalcode.org/project/mod.git\norigin/1.0.x\n"), 0o600); err != nil {
		t.Fatalf("write remote-info fixture: %v", err)
	}
	collectFile := filepath.Join(t.TempDir(), "collect")
	if err := os.WriteFile(collectFile, []byte(collectFixtureRaw()), 0o600); err != nil {
		t.Fatalf("write collect fixture: %v", err)
	}
	m.members[0].prov = &providerfake.Provider{RunArgvFunc: func(_ vm.VM, _, expr string) []string {
		if expr == drupalorg.BuildRemoteInfoCommand() {
			return []string{"cat", remoteInfoFile}
		}
		return []string{"cat", collectFile}
	}}

	m.openLandingPane(v)

	next, cmd := m.updateLanding(runeKey('o'))
	m = next.(model)
	if cmd == nil {
		t.Fatal("starting the publish flow should fire the guest remote read")
	}
	if m.landing.publish == nil || m.landing.publish.stage != publishResolving {
		t.Fatalf("publish state = %+v, want stage publishResolving", m.landing.publish)
	}

	// The remote read runs FIRST now. This fixture's remote is
	// "project/mod.git" — the canonical project, which names no issue — so
	// the flow must stop at the prompt and ask, having already worked out
	// the module for itself.
	l0 := newTeaLoop(t, m)
	l0.exec(cmd)
	l0.pump("the publish flow to reach the issue prompt", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishAskIssue
	})
	m = l0.m
	if got := m.landing.publish.module; got != "mod" {
		t.Fatalf("module = %q, want %q derived from the checkout's remote", got, "mod")
	}
	if got := m.landing.publish.issue; got != 0 {
		t.Fatalf("issue = %d, want 0: a canonical remote names no issue", got)
	}

	for _, r := range "1234" {
		next, _ = m.updateLanding(runeKey(r))
		m = next.(model)
	}
	next, cmd = m.updateLanding(ctrlKey('s'))
	m = next.(model)
	if cmd == nil {
		t.Fatal("submitting the issue number should fire the collect command")
	}
	// The upstream ref resolved by the first step is reused rather than the
	// guest being read a second time for a fact already in hand.
	if got := m.landing.publish.upstream; got != "origin/1.0.x" {
		t.Fatalf("upstream = %q, want the ref the first step already resolved", got)
	}
	if m.landing.publish == nil || m.landing.publish.stage != publishResolving {
		t.Fatalf("publish state = %+v, want stage publishResolving", m.landing.publish)
	}

	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the publish flow to reach confirmation", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishConfirm
	})
	m = l.m

	if len(fakeDO.resolveForkCalls) != 1 || fakeDO.resolveForkCalls[0] != "issue/mod-1234" {
		t.Fatalf("resolveForkCalls = %+v, want exactly one for issue/mod-1234", fakeDO.resolveForkCalls)
	}
	if !strings.Contains(m.landing.publish.text, "issue/mod-1234") {
		t.Fatalf("confirmation text = %q, want it to name the destination", m.landing.publish.text)
	}

	next, cmd = m.updateLanding(runeKey('y'))
	m = next.(model)
	if cmd == nil {
		t.Fatal("confirming should dispatch the publish job")
	}
	if m.view != viewProgress {
		t.Fatalf("view = %v, want viewProgress", m.view)
	}

	jk := landKey(v.scope, v.Name)
	l2 := newTeaLoop(t, m)
	l2.exec(cmd)
	l2.pump("the publish job to finish", func(m model) bool {
		s, ok := m.jobs.snapshot(jk)
		return ok && !s.Running()
	})
	final, _ := l2.m.jobs.snapshot(jk)
	if final.Failed() {
		t.Fatalf("job failed: %v", final.Err)
	}
	if !strings.Contains(final.Output, "abc123") {
		t.Fatalf("job output = %q, want it to name the landed commit's SHA", final.Output)
	}
	if !strings.Contains(final.Output, "mr/7") {
		t.Fatalf("job output = %q, want it to name the merge request", final.Output)
	}
	if len(fakeDO.publishCalls) != 1 {
		t.Fatalf("Publish calls = %d, want 1", len(fakeDO.publishCalls))
	}
}

// TestLandingPublishEpochSurvivesPaneReopen pins the fix for a real bug a
// code-review pass caught: landingPane (and everything on it) is replaced
// WHOLESALE by openLandingPane every time the pane opens, including
// reopening the SAME VM. A staleness counter stored ON landingPane would
// therefore reset to zero on every reopen — so a flow abandoned before its
// async result landed, followed by opening a SECOND flow (which would also
// start at epoch 0/1), could see the first flow's late result pass an
// epoch check that no longer meant anything. model.landingPublishEpoch lives
// OUTSIDE landingPane specifically so a reopen cannot rewind it, and this
// test proves a stale result computed under the FIRST flow's epoch is
// dropped rather than corrupting the second, unrelated flow's state.
func TestLandingPublishEpochSurvivesPaneReopen(t *testing.T) {
	m, v := landingTestVM(t, "web")
	m.drupalOrgActions = &fakeDrupalOrgActions{tokenAvailable: true}

	// Flow #1: start it, capture its epoch, then abandon it (esc) without an
	// answer ever landing.
	cmd := m.startLandingPublish(checkouts.Checkout{Path: "/a", OrgRepo: "project/a", Forge: "git.drupalcode.org"})
	if cmd == nil {
		t.Fatal("startLandingPublish should return the focus/blink command")
	}
	firstEpoch := m.landingPublishEpoch
	m.landing.publish = nil // abandoned: esc during publishResolving does exactly this

	// Reopening the pane for the SAME VM replaces landingPane wholesale.
	m.openLandingPane(v)

	// Flow #2: a different checkout entirely.
	cmd = m.startLandingPublish(checkouts.Checkout{Path: "/b", OrgRepo: "project/b", Forge: "git.drupalcode.org"})
	if cmd == nil {
		t.Fatal("startLandingPublish should return the focus/blink command")
	}
	secondEpoch := m.landingPublishEpoch
	if secondEpoch == firstEpoch {
		t.Fatalf("second flow's epoch (%d) collided with the first's (%d) — the reopen reset the counter", secondEpoch, firstEpoch)
	}
	m.landing.publish.module = "b"
	m.landing.publish.issue = 2

	// Flow #1's collection lands late, carrying its OWN epoch. It must be
	// dropped — the module must NOT flip to "a".
	m.handleLandingCollect(landingCollectMsg{epoch: firstEpoch, cs: drupalorg.ChangeSet{Commits: []drupalorg.Commit{{Message: "from flow 1"}}}})
	if m.landing.publish == nil {
		t.Fatal("the stale result must not have cleared the active flow")
	}
	if m.landing.publish.module != "b" || len(m.landing.publish.cs.Commits) != 0 {
		t.Fatalf("stale flow-#1 result was applied to flow #2: %+v", m.landing.publish)
	}

	// Flow #2's own result, carrying the CURRENT epoch, must apply normally.
	m.handleLandingCollect(landingCollectMsg{epoch: secondEpoch, cs: drupalorg.ChangeSet{Commits: []drupalorg.Commit{{Message: "from flow 2"}}}})
	if len(m.landing.publish.cs.Commits) != 1 || m.landing.publish.cs.Commits[0].Message != "from flow 2" {
		t.Fatalf("the current flow's own result was not applied: %+v", m.landing.publish)
	}
}

// TestLandingPublishDerivesIssueFromForkRemote covers the case a developer
// working a drupal.org issue is actually in: the checkout was cloned from
// that issue's fork, so its remote is "issue/<module>-<nid>" and already
// names the issue. The flow must read it from there and go straight to the
// confirmation — never stopping to ask for a number the checkout itself has
// been carrying all along.
//
// Refusing that remote is also what used to make this flow fail outright,
// with "cannot derive module from remote path \"issue/…\"" — an error that
// named nothing the developer could act on, about the one remote that was
// already correct.
func TestLandingPublishDerivesIssueFromForkRemote(t *testing.T) {
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{
				Path: "/home/u/mod", Kind: checkouts.KindRepo, Branch: "1234-fix", DefaultBranch: "1.0.x",
				OrgRepo: "issue/mod-1234", Forge: "git.drupalcode.org", PushState: checkouts.PushStatePushed,
			},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{availability: ghUp()}
	fakeDO := &fakeDrupalOrgActions{
		tokenAvailable: true,
		fork: &drupalorg.ProjectInfo{ID: 99, DefaultBranch: "1.0.x", ForkedFromProject: &drupalorg.ForkedFromProject{
			ID: 42, PathWithNamespace: "project/mod", DefaultBranch: "1.0.x",
		}},
	}
	m.drupalOrgActions = fakeDO

	remoteInfoFile := filepath.Join(t.TempDir(), "remoteinfo")
	if err := os.WriteFile(remoteInfoFile, []byte("git@git.drupalcode.org:issue/mod-1234.git\norigin/1234-fix\n"), 0o600); err != nil {
		t.Fatalf("write remote-info fixture: %v", err)
	}
	collectFile := filepath.Join(t.TempDir(), "collect")
	if err := os.WriteFile(collectFile, []byte(collectFixtureRaw()), 0o600); err != nil {
		t.Fatalf("write collect fixture: %v", err)
	}
	m.members[0].prov = &providerfake.Provider{RunArgvFunc: func(_ vm.VM, _, expr string) []string {
		if expr == drupalorg.BuildRemoteInfoCommand() {
			return []string{"cat", remoteInfoFile}
		}
		return []string{"cat", collectFile}
	}}

	m.openLandingPane(v)

	next, cmd := m.updateLanding(runeKey('o'))
	m = next.(model)
	if cmd == nil {
		t.Fatal("starting the publish flow should fire the guest remote read")
	}

	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the publish flow to reach confirmation", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishConfirm
	})
	m = l.m

	// Not one keystroke was spent on the issue number, and the destination
	// is nonetheless the right one.
	if got := m.landing.publish.issue; got != 1234 {
		t.Fatalf("issue = %d, want 1234 read from the checkout's fork remote", got)
	}
	if got := m.landing.publish.module; got != "mod" {
		t.Fatalf("module = %q, want %q", got, "mod")
	}
	if len(fakeDO.resolveForkCalls) != 1 || fakeDO.resolveForkCalls[0] != "issue/mod-1234" {
		t.Fatalf("resolveForkCalls = %+v, want exactly one for issue/mod-1234", fakeDO.resolveForkCalls)
	}
	if !strings.Contains(m.landing.publish.text, "issue/mod-1234") {
		t.Fatalf("confirmation text = %q, want it to name the destination", m.landing.publish.text)
	}
}

// TestLandingPublishTitlesTheMergeRequestAfterTheIssue pins the title path
// end to end through the pane: the issue's own drupal.org title is looked up
// for the module being published, lands on the Destination, is shown in the
// confirmation the human accepts, and is what the publish job is dispatched
// with. A merge request titled "mod-1234" tells a reviewer nothing.
func TestLandingPublishTitlesTheMergeRequestAfterTheIssue(t *testing.T) {
	m, v, fakeDO := landingPublishForkFixture(t)
	fakeDO.issueTitle = "Issue #1234: Fix very slow Overview page loads"

	m.openLandingPane(v)
	next, cmd := m.updateLanding(runeKey('o'))
	m = next.(model)

	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the publish flow to reach confirmation", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishConfirm
	})
	m = l.m

	// Looked up for the module actually being published, at the issue
	// actually being published to — not for whatever the VM was created from.
	if len(fakeDO.issueTitleCalls) != 1 {
		t.Fatalf("IssueTitle calls = %+v, want exactly one", fakeDO.issueTitleCalls)
	}
	if got := fakeDO.issueTitleCalls[0]; got.module != "mod" || got.nid != 1234 {
		t.Errorf("IssueTitle called for (%q, %d), want (%q, %d)", got.module, got.nid, "mod", 1234)
	}
	if got := m.landing.publish.dest.MergeRequestTitle; got != fakeDO.issueTitle {
		t.Errorf("destination title = %q, want %q", got, fakeDO.issueTitle)
	}
	if !strings.Contains(m.landing.publish.text, fakeDO.issueTitle) {
		t.Errorf("confirmation text = %q, want it to show the merge request title", m.landing.publish.text)
	}

	next, cmd = m.updateLanding(runeKey('y'))
	m = next.(model)
	l2 := newTeaLoop(t, m)
	l2.exec(cmd)
	jk := landKey(v.scope, v.Name)
	l2.pump("the publish job to finish", func(m model) bool {
		s, ok := m.jobs.snapshot(jk)
		return ok && !s.Running()
	})
	if len(fakeDO.publishCalls) != 1 {
		t.Fatalf("Publish calls = %d, want 1", len(fakeDO.publishCalls))
	}
	if got := fakeDO.publishCalls[0].dest.MergeRequestTitle; got != fakeDO.issueTitle {
		t.Errorf("published destination title = %q, want %q", got, fakeDO.issueTitle)
	}
}

// A title lookup that comes back empty — drupal.org down, an issue filed
// against another project, any of LookupIssueTitle's silent failures — must
// leave the branch-name default in place and publish anyway. The title is a
// convenience; nothing about it may block a publish.
func TestLandingPublishFallsBackToBranchTitle(t *testing.T) {
	m, v, fakeDO := landingPublishForkFixture(t)
	fakeDO.issueTitle = "" // the lookup could not vouch for one

	m.openLandingPane(v)
	next, cmd := m.updateLanding(runeKey('o'))
	m = next.(model)

	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the publish flow to reach confirmation", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishConfirm
	})
	m = l.m

	if got := m.landing.publish.dest.MergeRequestTitle; got != "mod-1234" {
		t.Errorf("destination title = %q, want the branch-name fallback %q", got, "mod-1234")
	}
	if !strings.Contains(m.landing.publish.text, "Merge request title: mod-1234") {
		t.Errorf("confirmation text = %q, want the fallback title shown", m.landing.publish.text)
	}
}

// TestLandingPublishWarnsWhenModuleDiffersFromRecordedProject pins the
// pane's half of the module-mismatch warning `sandbar publish` also prints:
// the destination's module ("mod", from the checkout's remote) is compared
// with the drupal.org project the host recorded for the VM — from the managed
// index, else the member's cached provenance marker — and only a recorded
// drupal.org project that differs produces the warning.
func TestLandingPublishWarnsWhenModuleDiffersFromRecordedProject(t *testing.T) {
	const warning = "Warning: this VM was created for project/other_mod, but this destination's module, mod, comes from the checkout's remote."
	for _, tc := range []struct {
		name       string
		registry   string // recorded CloneURL in the managed index, "" for none
		marker     string // recorded CloneURL on the provenance marker, "" for none
		wantWarned bool
	}{
		{name: "index names another module", registry: "https://git.drupalcode.org/project/other_mod.git", wantWarned: true},
		{name: "marker names another module", marker: "https://git.drupalcode.org/project/other_mod.git", wantWarned: true},
		{name: "index names the same module", registry: "https://git.drupalcode.org/project/mod.git"},
		{name: "index names an issue fork of the same module", registry: "https://git.drupalcode.org/issue/mod-1234.git"},
		{name: "recorded project is not on drupal.org", registry: "https://github.com/example/site.git"},
		{name: "nothing recorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, v, _ := landingPublishForkFixture(t)
			if tc.registry != "" {
				if err := m.reg.AddScoped(vm.CreateConfig{Name: v.Name, CloneURL: tc.registry}, v.scope); err != nil {
					t.Fatalf("record config: %v", err)
				}
			}
			if tc.marker != "" {
				m.members[0].provenance = map[string]provider.Provenance{
					v.Name: {Config: vm.CreateConfig{Name: v.Name, CloneURL: tc.marker}},
				}
			}

			m.openLandingPane(v)
			next, cmd := m.updateLanding(runeKey('o'))
			m = next.(model)
			l := newTeaLoop(t, m)
			l.exec(cmd)
			l.pump("the publish flow to reach confirmation", func(m model) bool {
				return m.landing.publish != nil && m.landing.publish.stage == publishConfirm
			})
			m = l.m

			text := m.landing.publish.text
			if got := strings.Contains(text, warning); got != tc.wantWarned {
				t.Errorf("warning shown = %v, want %v; confirmation:\n%s", got, tc.wantWarned, text)
			}
			if !tc.wantWarned && strings.Contains(text, "Warning:") {
				t.Errorf("unexpected warning line:\n%s", text)
			}
		})
	}
}

// landingPublishForkFixture builds the model, VM, and drupal.org double the
// title tests share: one pushed checkout whose remote is its ISSUE FORK, so
// the flow derives issue 1234 for module "mod" and runs to confirmation
// without a keystroke spent on the number.
func landingPublishForkFixture(t *testing.T) (model, boardVM, *fakeDrupalOrgActions) {
	t.Helper()
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{
				Path: "/home/u/mod", Kind: checkouts.KindRepo, Branch: "1234-fix", DefaultBranch: "1.0.x",
				OrgRepo: "issue/mod-1234", Forge: "git.drupalcode.org", PushState: checkouts.PushStatePushed,
			},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{availability: ghUp()}
	fakeDO := &fakeDrupalOrgActions{
		tokenAvailable: true,
		fork: &drupalorg.ProjectInfo{ID: 99, DefaultBranch: "1.0.x", ForkedFromProject: &drupalorg.ForkedFromProject{
			ID: 42, PathWithNamespace: "project/mod", DefaultBranch: "1.0.x",
		}},
		publishResult: drupalorg.Result{
			Commits:            []drupalorg.CommitResult{{Index: 0, Subject: "Fix the thing", Status: drupalorg.CommitLanded, SHA: "abc123"}},
			MergeRequest:       &drupalorg.MergeRequest{IID: 7, WebURL: "https://git.drupalcode.org/mr/7"},
			MergeRequestOpened: true,
		},
	}
	m.drupalOrgActions = fakeDO

	remoteInfoFile := filepath.Join(t.TempDir(), "remoteinfo")
	if err := os.WriteFile(remoteInfoFile, []byte("git@git.drupalcode.org:issue/mod-1234.git\norigin/1234-fix\n"), 0o600); err != nil {
		t.Fatalf("write remote-info fixture: %v", err)
	}
	collectFile := filepath.Join(t.TempDir(), "collect")
	if err := os.WriteFile(collectFile, []byte(collectFixtureRaw()), 0o600); err != nil {
		t.Fatalf("write collect fixture: %v", err)
	}
	m.members[0].prov = &providerfake.Provider{RunArgvFunc: func(_ vm.VM, _, expr string) []string {
		if expr == drupalorg.BuildRemoteInfoCommand() {
			return []string{"cat", remoteInfoFile}
		}
		return []string{"cat", collectFile}
	}}
	return m, v, fakeDO
}

// TestLandingPublishCollectsAgainstTheCanonicalBaseBranch is the pane's half
// of the regression guard for the wrong-commit publish: the change set must
// be collected against the CANONICAL project's base branch as well as the
// fork branch.
//
// Excluding only the fork branch answers "what has not reached the fork",
// and the moment the base branch enters the checkout's ancestry — a
// back-merge of the destination branch, or a rebase onto a newer base — that
// range carries other contributors' already-public commits, which the replay
// then lands on the merge request under the publishing account's name. The
// fork's OWN copy of the base branch is not the right exclusion either:
// nothing syncs it, so it names whatever commit the branch sat at when the
// fork was created.
//
// It also pins the ordering the fix depends on — the fork resolves before
// collection, because the base tip is not known until it has.
func TestLandingPublishCollectsAgainstTheCanonicalBaseBranch(t *testing.T) {
	m, v, fakeDO := landingPublishForkFixture(t)
	fakeDO.baseTip = "abc0123456789abcdef0123456789abcdef01234"

	// Capture the script the collection step actually asks the guest to run,
	// which is where both exclusions have to show up.
	var collectExpr string
	collectFile := filepath.Join(t.TempDir(), "collect")
	if err := os.WriteFile(collectFile, []byte(collectFixtureRaw()), 0o600); err != nil {
		t.Fatalf("write collect fixture: %v", err)
	}
	remoteInfoFile := filepath.Join(t.TempDir(), "remoteinfo")
	if err := os.WriteFile(remoteInfoFile, []byte("git@git.drupalcode.org:issue/mod-1234.git\norigin/1234-fix\n"), 0o600); err != nil {
		t.Fatalf("write remote-info fixture: %v", err)
	}
	m.members[0].prov = &providerfake.Provider{RunArgvFunc: func(_ vm.VM, _, expr string) []string {
		if expr == drupalorg.BuildRemoteInfoCommand() {
			return []string{"cat", remoteInfoFile}
		}
		collectExpr = expr
		return []string{"cat", collectFile}
	}}

	m.openLandingPane(v)
	next, cmd := m.updateLanding(runeKey('o'))
	m = next.(model)
	if cmd == nil {
		t.Fatal("starting the publish flow should fire the guest remote read")
	}
	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the publish flow to reach confirmation", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishConfirm
	})

	// The tip was read off the canonical parent, never the issue fork.
	if len(fakeDO.baseTipCalls) != 1 {
		t.Fatalf("baseTipCalls = %+v, want exactly one", fakeDO.baseTipCalls)
	}
	if got := fakeDO.baseTipCalls[0]; got.path != "project/mod" || got.branch != "1.0.x" {
		t.Errorf("BaseTip asked about (%q, %q), want the canonical parent (%q, %q)",
			got.path, got.branch, "project/mod", "1.0.x")
	}
	// And both exclusions reached the guest.
	for _, want := range []string{`"origin/1234-fix"`, `"` + fakeDO.baseTip + `"`} {
		if !strings.Contains(collectExpr, want) {
			t.Errorf("collection script does not exclude %s:\n%s", want, collectExpr)
		}
	}
}

// TestLandingPublishErrorWraps pins that a resolve failure is WRAPPED to the
// pane rather than running off the right edge.
//
// It matters most for the refusal this branch adds: the merge-commit message
// opens by naming SHAs and closes with the instruction to rebase, so a
// single unwrapped line showed the part the user can do nothing about and
// lost the part they can. Nothing else in this pane has that shape — a
// clipped change set is one `sandbar publish` away from being read in full,
// while this text is the only account of why nothing happened.
func TestLandingPublishErrorWraps(t *testing.T) {
	m, v, fakeDO := landingPublishForkFixture(t)
	longErr := "drupalorg: the range to publish contains 1 merge commit(s) " +
		"(36c84f849059d55300a7f1ae082df37b02bd4218), which sandbar cannot publish. " +
		"Rebase this branch on the upstream branch instead of merging, and then try publishing again"
	fakeDO.baseTipErr = errors.New(longErr)

	m.openLandingPane(v)
	next, cmd := m.updateLanding(runeKey('o'))
	m = next.(model)
	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the publish flow to park at the issue prompt", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishAskIssue && m.landing.publish.err != ""
	})
	m = l.m

	view := m.landingPublishView()

	// The error must not be what sets the pane's width. Asserted against the
	// error's own length rather than against ContentWidth, because
	// appStyle's padding means even a correctly wrapped pane is a few cells
	// wider than the content budget — and the regression being pinned is an
	// error hundreds of cells long, not a handful.
	var widest int
	for _, line := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(line); w > widest {
			widest = w
		}
	}
	if widest >= len(longErr) {
		t.Errorf("widest rendered line is %d cells: the %d-cell error was not wrapped", widest, len(longErr))
	}

	// Wrapped, not truncated: the closing instruction must survive, and the
	// error must occupy more than the one line it used to.
	flat := strings.Join(strings.Fields(ansi.Strip(view)), " ")
	if !strings.Contains(flat, "try publishing again") {
		t.Errorf("the error's closing instruction was lost; view:\n%s", view)
	}
	// And it really is spread over extra rows rather than merely fitting:
	// the same pane showing a one-word error is shorter by more than one
	// line. Comparing two renders avoids guessing at how appStyle's padding
	// and the footer contribute to an absolute line count.
	m.landing.publish.err = "nope"
	short := m.landingPublishView()
	longLines := strings.Count(view, "\n")
	shortLines := strings.Count(short, "\n")
	if longLines <= shortLines {
		t.Errorf("pane is %d lines with the long error and %d with a short one: the error is not wrapping onto extra rows",
			longLines, shortLines)
	}
}

// TestLandingPublishStopsWhenTheBaseTipCannotBeResolved pins the "refuse,
// don't guess" half in the pane: without the canonical base branch there is
// no way to tell this contributor's commits from the base branch's own, so
// the flow returns to the issue prompt with the reason rather than
// collecting against the fork branch alone.
func TestLandingPublishStopsWhenTheBaseTipCannotBeResolved(t *testing.T) {
	m, v, fakeDO := landingPublishForkFixture(t)
	fakeDO.baseTipErr = errors.New("drupal.org said no")

	m.openLandingPane(v)
	next, cmd := m.updateLanding(runeKey('o'))
	m = next.(model)
	if cmd == nil {
		t.Fatal("starting the publish flow should fire the guest remote read")
	}
	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the publish flow to park at the issue prompt", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishAskIssue && m.landing.publish.err != ""
	})
	m = l.m

	if !strings.Contains(m.landing.publish.err, "drupal.org said no") {
		t.Errorf("publish error = %q, want it to carry the base-tip failure", m.landing.publish.err)
	}
	if len(fakeDO.publishCalls) != 0 {
		t.Errorf("Publish called %d time(s), want none", len(fakeDO.publishCalls))
	}
}

// TestLandingPublishIssuePromptAcceptsPaste pins the routing fix for a real
// bug: pasted text arrives as tea.PasteMsg, not as a KeyPressMsg, so it
// reaches a text input only through model.forward — and the Landing pane was
// not in forward's switch at all. Every paste into the issue field was
// dropped on the floor, in the one field where the value being typed is a
// seven-digit number nobody wants to retype.
//
// It goes through model.Update rather than calling forward directly, because
// the missing case was in the ROUTING, and a test that skipped the routing
// would have passed against the bug.
func TestLandingPublishIssuePromptAcceptsPaste(t *testing.T) {
	m, v := landingTestVM(t, "web")
	m.drupalOrgActions = &fakeDrupalOrgActions{tokenAvailable: true}
	m.openLandingPane(v)
	m.view = viewLanding
	m.landing.publish = &landingPublish{stage: publishAskIssue, issueInput: newIssueInput(), upstream: "origin/1.0.x", module: "mod"}

	next, _ := m.Update(tea.PasteMsg{Content: "3619578"})
	m = next.(model)

	if got := m.landing.publish.issueInput.Value(); got != "3619578" {
		t.Fatalf("issue field = %q after a paste, want %q", got, "3619578")
	}
}

// TestParseIssueRef covers what someone can reasonably put in the prompt once
// pasting into it works — and, just as importantly, what must be refused
// rather than scavenged for digits: the cost of reading a number out of the
// wrong string here is a public write to the wrong issue's fork.
func TestParseIssueRef(t *testing.T) {
	cases := []struct {
		raw  string
		want int
		ok   bool
	}{
		{raw: "3619578", want: 3619578, ok: true},
		{raw: "  3619578\n", want: 3619578, ok: true},
		{raw: "#3619578", want: 3619578, ok: true},
		{raw: "https://www.drupal.org/project/dubbot/issues/3619578", want: 3619578, ok: true},
		{raw: "https://www.drupal.org/project/dubbot/issues/3619578/", want: 3619578, ok: true},
		{raw: "http://www.drupal.org/node/3619578", want: 3619578, ok: true},
		{raw: ""},
		{raw: "abc"},
		{raw: "0"},
		{raw: "-5"},
		{raw: "12 34"},
		{raw: "issue 3619578"},
		{raw: "3619578 and more"},
	}
	for _, tc := range cases {
		got, ok := parseIssueRef(tc.raw)
		if ok != tc.ok {
			t.Errorf("parseIssueRef(%q) ok = %v, want %v", tc.raw, ok, tc.ok)
			continue
		}
		if ok && got != tc.want {
			t.Errorf("parseIssueRef(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}
}

// TestLandingPublishIssueInputHasWidth pins the fix for the "> d" prompt.
// bubbles' textinput sizes its placeholder buffer to Width()+1 runes, so an
// input left at the zero width renders "drupal.org issue number" as its first
// character alone — which reads as a stray keystroke sitting in an empty
// field, not as a placeholder.
func TestLandingPublishIssueInputHasWidth(t *testing.T) {
	ti := newIssueInput()
	if ti.Width() < len(ti.Placeholder) {
		t.Fatalf("issue input width = %d, want at least the placeholder's %d so it is not clipped to its first character", ti.Width(), len(ti.Placeholder))
	}
	// Stripped of styling: the first placeholder rune is drawn as the
	// virtual cursor and so carries its own SGR run, which is exactly why
	// the truncation this pins was invisible in the raw string.
	if got := ansi.Strip(ti.View()); !strings.Contains(got, ti.Placeholder) {
		t.Errorf("issue input view = %q, want the whole placeholder %q", got, ti.Placeholder)
	}
}

// --- post-publish reconciliation ------------------------------------------

// A dispatched publish records what its completion will need to reconcile
// the checkout, because the flow that knows those facts is cleared the
// moment the job starts. Without this the job finishes with nothing left to
// say which VM, checkout, or branch it was about.
func TestLandingPublishRecordsItsSyncTarget(t *testing.T) {
	m, v, _ := landingPublishForkFixture(t)

	m.openLandingPane(v)
	next, cmd := m.updateLanding(runeKey('o'))
	m = next.(model)

	l := newTeaLoop(t, m)
	l.exec(cmd)
	l.pump("the publish flow to reach confirmation", func(m model) bool {
		return m.landing.publish != nil && m.landing.publish.stage == publishConfirm
	})
	m = l.m

	next, _ = m.updateLanding(runeKey('y'))
	m = next.(model)

	jk := landKey(v.scope, v.Name)
	target, ok := m.publishSync[jk]
	if !ok {
		t.Fatalf("publishSync = %+v, want an entry for the dispatched job", m.publishSync)
	}
	if target.path != "/home/u/mod" {
		t.Errorf("sync target path = %q, want %q", target.path, "/home/u/mod")
	}
	// The FORK's branch, not the guest's local branch name ("1234-fix"):
	// the fetch has to name the ref publication actually wrote.
	if target.branch != "mod-1234" {
		t.Errorf("sync target branch = %q, want the fork branch %q", target.branch, "mod-1234")
	}
}

// A replay leaves the checkout holding the same content under different
// commits. That is the state adopting is FOR, so it must raise the ordinary
// confirmation overlay rather than acting on its own.
func TestLandingSyncOffersToAdoptOnAcleanDivergence(t *testing.T) {
	m := newTestModel(t)
	target := publishSyncTarget{path: "/home/u/mod", branch: "mod-1234", vm: vm.VM{Name: "web"}}

	cmd := m.handleLandingSync(landingSyncMsg{
		target: target,
		status: drupalorg.SyncStatus{Local: "aaa", Fork: "bbb", Ahead: 3, Behind: 3, SameContent: true},
	})
	if cmd != nil {
		t.Errorf("handleLandingSync returned a command; the offer is an overlay, not an action")
	}
	if m.confirm == nil {
		t.Fatal("no confirmation raised for an adoptable divergence")
	}
	if !strings.Contains(m.confirm.prompt, "/home/u/mod") {
		t.Errorf("confirm prompt = %q, want it to name the checkout", m.confirm.prompt)
	}
}

// Every state that is not safe to adopt must raise nothing at all: an
// overlay offering to destroy uncommitted work, or to discard real local
// changes, is worse than no offer.
func TestLandingSyncStaysSilentWhenAdoptingIsUnsafe(t *testing.T) {
	cases := map[string]drupalorg.SyncStatus{
		"uncommitted work": {Local: "aaa", Fork: "bbb", SameContent: true, Dirty: 2},
		"content differs":  {Local: "aaa", Fork: "bbb", SameContent: false},
		"already in sync":  {Local: "aaa", Fork: "aaa", SameContent: true},
		"no fork commit":   {Local: "aaa", SameContent: true},
	}
	for name, status := range cases {
		t.Run(name, func(t *testing.T) {
			m := newTestModel(t)
			m.handleLandingSync(landingSyncMsg{
				target: publishSyncTarget{path: "/home/u/mod", branch: "mod-1234"},
				status: status,
			})
			if m.confirm != nil {
				t.Errorf("raised a confirmation for %s: %q", name, m.confirm.prompt)
			}
		})
	}
}

// The publish this follows has already succeeded and cannot be rolled back,
// so a fetch failure is logged and dropped — never turned into a dialog that
// implies something went wrong with the publish itself.
func TestLandingSyncFailureIsOnlyLogged(t *testing.T) {
	m := newTestModel(t)
	m.handleLandingSync(landingSyncMsg{
		target: publishSyncTarget{path: "/home/u/mod", branch: "mod-1234"},
		err:    errors.New("network unreachable"),
	})
	if m.confirm != nil {
		t.Errorf("raised a confirmation after a failed fetch: %q", m.confirm.prompt)
	}
}

// Untracked files are the normal state of a checkout an agent has been
// working in, and the reset provably cannot touch them (SameContent means the
// fork's tree equals HEAD's, and an untracked file is in neither). Counting
// them as uncommitted work withheld this offer essentially always, and said
// so only in a single log line.
func TestLandingSyncOffersDespiteUntrackedFiles(t *testing.T) {
	m := newTestModel(t)
	m.handleLandingSync(landingSyncMsg{
		target: publishSyncTarget{path: "/home/u/mod", branch: "mod-1234"},
		status: drupalorg.SyncStatus{
			Local: "aaa", Fork: "bbb", Ahead: 1, Behind: 1, SameContent: true, Untracked: 4,
		},
	})
	if m.confirm == nil {
		t.Fatal("untracked files withheld the offer to adopt the published commits")
	}
}

// THE OTHER HALF OF THE SAME BUG. handleLandingSync raises the confirmation
// wherever the user happens to be, so the Landing pane has to be able to SHOW
// it and ANSWER it. Until it could, a publish that finished while the user had
// navigated back to this pane set m.confirm invisibly: the offer was never
// drawn, never answerable, and waited for a trip to the board where it arrived
// with no context at all.
//
// The rendering and the routing are asserted together deliberately — either
// one alone still leaves the user with a prompt they cannot act on.
func TestLandingPaneShowsAndAnswersTheAdoptConfirmation(t *testing.T) {
	m, v := landingTestVM(t, "web")
	m.openLandingPane(v)
	m.view = viewLanding

	m.handleLandingSync(landingSyncMsg{
		target: publishSyncTarget{path: "/home/u/mod", branch: "mod-1234", vm: vm.VM{Name: "web"}},
		status: drupalorg.SyncStatus{Local: "aaa", Fork: "bbb", Ahead: 3, Behind: 3, SameContent: true},
	})
	if m.confirm == nil {
		t.Fatal("no confirmation raised for an adoptable divergence")
	}

	rendered := ansi.Strip(m.landingView())
	if !strings.Contains(rendered, "/home/u/mod") {
		t.Errorf("the Landing pane does not render the pending confirmation:\n%s", rendered)
	}
	if !strings.Contains(rendered, "[y] yes") {
		t.Errorf("the rendered confirmation does not say how to answer it:\n%s", rendered)
	}

	next, _ := m.updateLanding(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if next.(model).confirm != nil {
		t.Error(`"y" on the Landing pane did not answer the confirmation`)
	}
}

// "n" must reach it too, and must leave the pane usable rather than also
// treating the key as the pane's own Back.
func TestLandingPaneCancelsTheAdoptConfirmation(t *testing.T) {
	m, v := landingTestVM(t, "web")
	m.openLandingPane(v)
	m.view = viewLanding
	m.confirm = &confirmState{prompt: "Reset /home/u/mod onto the published commits?"}

	next, _ := m.updateLanding(tea.KeyPressMsg{Code: 'n', Text: "n"})
	after := next.(model)
	if after.confirm != nil {
		t.Error(`"n" did not cancel the confirmation`)
	}
	if after.view != viewLanding {
		t.Errorf("view = %v after cancelling, want the pane to stay open", after.view)
	}
}

// Ordering between the two overlays is a SAFETY property, not a style choice.
// The publish flow owns a text input, so a confirmation arriving mid-keystroke
// must not jump the queue and turn the user's typing into a hard reset they
// never saw. The confirmation is state: it waits.
func TestLandingPublishFlowOutranksAPendingConfirmation(t *testing.T) {
	m, v := landingTestVM(t, "web")
	m.drupalOrgActions = &fakeDrupalOrgActions{tokenAvailable: true}
	m.openLandingPane(v)
	m.view = viewLanding
	m.landing.publish = &landingPublish{
		stage: publishAskIssue, issueInput: newIssueInput(), upstream: "origin/1.0.x", module: "mod",
	}
	m.confirm = &confirmState{prompt: "Reset /home/u/mod onto the published commits?"}

	next, _ := m.updateLanding(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if next.(model).confirm == nil {
		t.Error("a keystroke meant for the issue prompt answered the reset confirmation")
	}
}

// TestAtRiskLabelUsesLocalOnly pins the Landing pane's at-risk row against the
// rebase case, and against the row it must NOT render: "↑0 unpushed", which
// would be alarming and false at once.
func TestAtRiskLabelUsesLocalOnly(t *testing.T) {
	cases := []struct {
		name string
		c    checkouts.Checkout
		want string
	}{
		{
			name: "a rebased branch names its own work, not the trunk it landed on",
			c:    checkouts.Checkout{PushState: checkouts.PushStateUnpushed, Ahead: 4409, LocalOnly: 5},
			want: "↑5 unpushed",
		},
		{
			name: "with uncommitted work alongside",
			c:    checkouts.Checkout{PushState: checkouts.PushStateUnpushed, Ahead: 4409, LocalOnly: 5, Dirty: 2},
			want: "↑5 unpushed + 2 uncommitted",
		},
		{
			name: "nothing local: named as divergence, never as ↑0",
			c:    checkouts.Checkout{PushState: checkouts.PushStateUnpushed, Ahead: 12, LocalOnly: 0},
			want: "diverged from its pushed copy",
		},
		{
			name: "nothing local but a dirty tree",
			c:    checkouts.Checkout{PushState: checkouts.PushStateUnpushed, Ahead: 12, LocalOnly: 0, Dirty: 3},
			want: "diverged from its pushed copy + 3 uncommitted",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := atRiskLabel(tc.c); got != tc.want {
				t.Errorf("atRiskLabel = %q, want %q", got, tc.want)
			}
		})
	}
}

// --- the clean review verb ---

// landingWithOneCheckout seeds a pane holding a single reviewable checkout,
// which is all the clean-review verb's tests need.
func landingWithOneCheckout(t *testing.T) (model, boardVM) {
	t.Helper()
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{Path: "/home/user/repo", Kind: checkouts.KindRepo, Branch: "feature", PushState: checkouts.PushStateNever},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)
	m.landing.gh = ghOnGitHub(landgh.Availability{})
	m.landing.cursor = 0
	return m, v
}

// TestLandingFooterOffersCleanReviewAndStillFits guards the two ways a new
// footer entry goes wrong. It must be OFFERED — a verb the footer never names
// is a verb nobody finds — and the footer must still fit the 80x24 terminal
// this project budgets for: within the help rows the layout reserves
// (maxFooterHelpLines), because a footer that wraps beyond them is cut short
// with an ellipsis and whatever wrapped last is simply gone.
func TestLandingFooterOffersCleanReviewAndStillFits(t *testing.T) {
	m, _ := landingWithOneCheckout(t)

	var found bool
	for _, b := range m.landingHelp() {
		if b.Enabled() && b.Help().Key == "V" {
			found = true
			if b.Help().Desc == "" {
				t.Error("the clean-review verb is in the footer with no description")
			}
		}
	}
	if !found {
		t.Fatal("the footer does not offer V; a verb it never names is one nobody finds")
	}

	// At 80 columns, against the LONGEST footer this pane can produce. The
	// act binding's help is the row's own verb, so the worst case is the
	// longest of those ("publish to drupal.org", 17 columns more than
	// "push"). With the range verb in it that footer no longer fits one
	// 80-column line and wraps onto the second reserved row; past that row it
	// would be truncated, and truncation does not announce itself — it
	// silently drops whatever sits at the end, which is exactly where a newly
	// added verb goes.
	for _, tc := range []struct {
		name string
		seed func(*testing.T) (model, boardVM)
	}{
		{name: "an ordinary push row", seed: landingWithActionableCheckout},
		{name: "the longest verb there is", seed: landingWithPublishCheckout},
		// While a review runs, v's help grows to "cancel review" — paid for
		// by V dropping out, since there is nothing to start over yet.
		{name: "while that row is being reviewed", seed: landingWithPublishCheckoutUnderReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wide, _ := tc.seed(t)
			sized, _ := wide.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m80 := sized.(model)

			rendered := ansi.Strip(m80.landingView())
			lines := landingFooterLines(rendered)
			if len(lines) == 0 {
				t.Fatal("no footer line found in the rendered pane")
			}
			if len(lines) > maxFooterHelpLines {
				t.Errorf("the footer takes %d rows, more than the %d the layout reserves:\n%q", len(lines), maxFooterHelpLines, lines)
			}
			for _, l := range lines {
				if w := len([]rune(l)); w > 80 {
					t.Errorf("a footer row is %d columns at an 80-column terminal:\n%q", w, l)
				}
			}
			if h := strings.Count(rendered, "\n") + 1; h > 24 {
				t.Errorf("the pane is %d rows at a 24-row terminal", h)
			}
			footer := strings.Join(lines, " ")
			// The review key is there either way; which verb it names is
			// the subject of TestLandingReviewKeyHelpSaysCancelWhileReviewing.
			for _, want := range []string{"v ", "esc back"} {
				if !strings.Contains(footer, want) {
					t.Errorf("the footer lost %q at 80 columns — it was cut off the end:\n%q", want, footer)
				}
			}
			if strings.Contains(footer, "…") {
				t.Errorf("the footer was truncated at 80 columns:\n%q", footer)
			}
		})
	}
}

// landingWithPublishCheckout seeds the row whose act verb is the longest the
// pane has ("publish to drupal.org"), which is the footer's worst case.
func landingWithPublishCheckout(t *testing.T) (model, boardVM) {
	t.Helper()
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{
				Path: "/home/user/mod", Kind: checkouts.KindRepo, Branch: "1.0.x",
				PushState: checkouts.PushStateUnpushed, Ahead: 3, LocalOnly: 3,
				OrgRepo: "project/module", Forge: "git.drupalcode.org",
			},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.drupalOrgActions = &fakeDrupalOrgActions{tokenAvailable: true}
	m.openLandingPane(v)
	m.landing.gh = ghOnGitHub(landgh.Availability{})
	m.landing.cursor = 0
	return m, v
}

// landingWithActionableCheckout seeds a pane whose row carries a real action,
// so the act binding contributes its longest help text to the footer.
func landingWithActionableCheckout(t *testing.T) (model, boardVM) {
	t.Helper()
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.VMCheckouts{
		Checkouts: []checkouts.Checkout{
			{
				Path: "/home/user/repo", Kind: checkouts.KindRepo, Branch: "feature",
				PushState: checkouts.PushStateUnpushed, Ahead: 2, LocalOnly: 2,
				OrgRepo: "acme/repo", Forge: "github.com",
			},
		},
	}); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{}
	m.openLandingPane(v)
	m.landing.gh = ghOnGitHub(landgh.Availability{})
	m.landing.cursor = 0
	return m, v
}

// landingFooterLines picks the footer out of a rendered pane: every non-blank
// row from the one naming the move key, which every footer on this pane starts
// with, to the end.
//
// It deliberately anchors on the FIRST key rather than the last. A footer too
// wide for the terminal wraps, and the wrapped remainder still ends in "esc
// back" — so a helper that searched for the end would find only the second row
// and report a comfortable width for a footer that had just taken another row
// of the pane.
func landingFooterLines(rendered string) []string {
	var out []string
	for _, line := range strings.Split(rendered, "\n") {
		line = strings.TrimRight(line, " ")
		if out == nil && !strings.Contains(line, "move") {
			continue
		}
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// TestLandingCleanReviewConfirmsBeforeDiscarding pins the guard. review.xml is the
// ONLY copy of comments the user wrote — they live in the browser page until
// submitted and nothing else in the system holds them — so the key must not
// destroy it on a single press.
func TestLandingCleanReviewConfirmsBeforeDiscarding(t *testing.T) {
	m, _ := landingWithOneCheckout(t)

	next, cmd := m.updateLanding(tea.KeyPressMsg{Code: 'V', Text: "V"})
	got := next.(model)
	if got.confirm == nil {
		t.Fatal("V discarded a saved review with no confirmation")
	}
	if !strings.Contains(got.confirm.prompt, "/home/user/repo") {
		t.Errorf("prompt = %q, want it to name the checkout being started over", got.confirm.prompt)
	}
	if !strings.Contains(got.confirm.prompt, "discarded") {
		t.Errorf("prompt = %q, want it to say the saved review is discarded", got.confirm.prompt)
	}
	if cmd != nil {
		t.Error("V started work before the confirmation was answered")
	}

	// Cancelling leaves nothing running and nothing removed.
	next, _ = got.updateConfirm(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if cancelled := next.(model); cancelled.confirm != nil || cancelled.review.path != "" {
		t.Error("cancelling the clean-review prompt still started a review")
	}
}

// TestLandingCleanReviewStartsACleanSession is the assertion that reaches past the
// model: confirming must produce a session with Clean set, because that flag
// is the only thing that removes the old review — the pane deliberately does
// not remove it separately (see landreview.Session.Clean).
func TestLandingCleanReviewStartsACleanSession(t *testing.T) {
	m, _ := landingWithOneCheckout(t)

	var gotClean, ran bool
	m.reviewRun = func(ctx context.Context, sess *landreview.Session, w io.Writer) (string, error) {
		ran = true
		gotClean = sess.Clean
		return "", nil
	}

	next, cmd := m.updateLanding(tea.KeyPressMsg{Code: 'V', Text: "V"})
	m = next.(model)
	next, cmd = m.updateConfirm(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(model)
	if cmd == nil {
		t.Fatal("confirming the clean-review prompt produced no command")
	}
	// The confirmation dispatches a message; Update turns that into the run.
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			msg = c()
			break
		}
	}
	fresh, ok := msg.(landReviewCleanMsg)
	if !ok {
		t.Fatalf("confirming produced %T, want landReviewCleanMsg", msg)
	}
	runCmd := m.handleLandReviewClean(fresh)
	if runCmd == nil {
		t.Fatal("handleLandReviewClean produced no command for the pane it was raised on")
	}
	drainCmd(runCmd)

	if !ran {
		t.Fatal("no review session was started")
	}
	if !gotClean {
		t.Error("the session was started with Clean unset, so the old review would have been resumed")
	}
}

// TestLandingCleanReviewIgnoresAnAnswerForAnotherRow covers the stale-answer case
// the message carries identity for: a confirmation answered after the cursor
// moved must not start a review of whatever happens to be under it now.
func TestLandingCleanReviewIgnoresAnAnswerForAnotherRow(t *testing.T) {
	m, v := landingWithOneCheckout(t)
	if got := m.handleLandReviewClean(landReviewCleanMsg{
		scope: v.scope, vm: v.Name, path: "/some/other/checkout",
	}); got != nil {
		t.Error("an answer about a different checkout started a review anyway")
	}
}

// drainCmd runs a tea.Cmd and any batch it produces, so a test can reach the
// work a command was going to do.
func drainCmd(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				c()
			}
		}
	}
}

// landingWithPublishCheckoutUnderReview is the worst-case footer row with a
// review of it already in flight, which is when v's help is at its longest.
func landingWithPublishCheckoutUnderReview(t *testing.T) (model, boardVM) {
	t.Helper()
	m, v := landingWithPublishCheckout(t)
	m.review = activeReview{scope: v.scope, vm: v.Name, path: m.landing.rows[0].Checkout.Path}
	return m, v
}

// --- GitHub Enterprise: the recorded clone URL decides, not the checkout ---

// openEnterprisePane records cloneURL for a VM holding one pushed checkout per
// forge, opens its Landing pane and runs every lookup that follows.
func openEnterprisePane(t *testing.T, cloneURL string, fake *fakeGhActions, forges ...string) *teaLoop {
	t.Helper()
	m, v := landingTestVM(t, "web")
	if err := m.reg.AddScoped(vm.CreateConfig{Name: v.Name, CloneURL: cloneURL}, v.scope); err != nil {
		t.Fatal(err)
	}
	var vc checkouts.VMCheckouts
	for _, forge := range forges {
		vc.Checkouts = append(vc.Checkouts, checkouts.Checkout{Path: "/home/user/" + forge, Kind: checkouts.KindRepo, Branch: "feature", OrgRepo: "acme/repo", Forge: forge, PushState: checkouts.PushStatePushed})
	}
	if err := m.checkouts.Set(v.scope, v.Name, vc); err != nil {
		t.Fatal(err)
	}
	m.ghActions = fake
	cmd := m.openLandingPane(v)
	l := newTeaLoop(t, m)
	l.exec(cmd)
	return l
}

func TestLandingEnterpriseCheckoutUsesRecordedHost(t *testing.T) {
	fake := &fakeGhActions{
		byHost:   map[string]landgh.Availability{"acme.ghe.com": ghUp()},
		createPR: &landgh.PR{Number: 3, URL: "https://acme.ghe.com/acme/repo/pull/3"},
	}
	l := openEnterprisePane(t, "https://acme.ghe.com/acme/repo.git", fake, "acme.ghe.com")
	l.pump("enterprise PR lookup", func(m model) bool { return m.landing.rows[0].PRResolved })
	if len(fake.prStateCalls) != 1 || fake.prStateCalls[0].host != "acme.ghe.com" {
		t.Fatalf("PRState calls = %+v, want one on acme.ghe.com", fake.prStateCalls)
	}
	if got := l.m.landing.ghModeLabel(); !strings.Contains(got, "available") {
		t.Errorf("header = %q; gh is signed in to the only host in use", got)
	}
	if row := l.m.landing.rows[0]; row.Action != landActionOpenDraftPR {
		t.Fatalf("row action = %v, want open draft PR", row.Action)
	}
	l.exec(l.m.runLandingAction())
	l.pump("draft PR created", func(m model) bool { return !m.jobs.running(landKey(m.landing.scope, m.landing.vmName)) })
	if len(fake.createCalls) != 1 {
		t.Fatalf("CreateDraftPR calls = %+v, want one", fake.createCalls)
	}
	if got := fake.createCalls[0]; got.host != "acme.ghe.com" || got.orgRepo != "acme/repo" {
		t.Errorf("CreateDraftPR call = %+v", got)
	}
}

// A guest that rewrites a checkout's remote must not be able to point the
// workstation's gh, and with it the workstation's token, at a host of its choosing.
func TestLandingNeverPointsGhAtAGuestChosenHost(t *testing.T) {
	fake := &fakeGhActions{availability: ghUp()}
	l := openEnterprisePane(t, "https://acme.ghe.com/acme/repo.git", fake, "evil.example", "other.ghe.com", "acme.ghe.com")
	l.pump("enterprise PR lookup", func(m model) bool { return m.landing.rows[2].PRResolved })
	for i, row := range l.m.landing.rows[:2] {
		if row.Kind != landRowOtherForge || row.Action != landActionNone || row.Repo != (landgh.Repo{}) {
			t.Errorf("row %d = %+v, want no landing action", i, row)
		}
	}
	for _, call := range fake.prStateCalls {
		if call.host != "acme.ghe.com" {
			t.Errorf("gh was pointed at %q", call.host)
		}
	}
}

// gh can be signed in to one host and not the other. Each row follows its own
// host, each lookup runs once, and the header names the host to fix.
func TestLandingTracksGhPerHost(t *testing.T) {
	fake := &fakeGhActions{byHost: map[string]landgh.Availability{
		"github.com":   ghUp(),
		"acme.ghe.com": {Installed: true},
	}}
	l := openEnterprisePane(t, "https://acme.ghe.com/acme/repo.git", fake, "github.com", "acme.ghe.com")
	l.pump("both hosts probed and github.com resolved", func(m model) bool {
		return len(m.landing.gh) == 2 && m.landing.rows[0].PRResolved
	})
	if len(fake.prStateCalls) != 1 || fake.prStateCalls[0].host != "github.com" {
		t.Errorf("PRState calls = %+v, want one on github.com", fake.prStateCalls)
	}
	if got := l.m.landing.rows[1].Label; !strings.Contains(got, "no usable gh") {
		t.Errorf("enterprise row = %q, want it to say gh cannot check it", got)
	}
	if got := l.m.landing.ghModeLabel(); !strings.Contains(got, "gh auth login --hostname acme.ghe.com") {
		t.Errorf("header = %q, want the enterprise sign-in command", got)
	}
	l.m.landing.cursor = 1
	l.exec(l.m.runLandingAction())
	l.pump("compare page opened", func(m model) bool { return !m.jobs.running(landKey(m.landing.scope, m.landing.vmName)) })
	if want := "https://acme.ghe.com/acme/repo/pull/new/feature"; len(fake.opened) != 1 || fake.opened[0] != want {
		t.Errorf("opened %q, want only %q", fake.opened, want)
	}
}
