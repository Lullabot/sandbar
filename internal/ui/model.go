// Package ui holds the Bubble Tea model, views, and commands for the sandbar
// TUI. It is a thin interactive surface over the provider.Provider (VM
// lifecycle, guest transport, and create/reset — the local Lima backend by
// default), registry.Registry (which VMs are ours), and secrets.Store (per-VM
// host-side secrets) packages.
//
// Screens divide by responsibility: the BOARD (board.go) is the home surface and
// the only roster — a grid of tiles, one per managed clone, with a focus ring and
// the single-key verbs that act on the tile under it; the VM screen zooms one
// tile to full screen and owns the same verbs there. All blocking I/O happens in
// tea.Cmds so Update never stalls, and the long-running provisioner streams its
// output into a scrollable progress pane.
package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lullabot/sandbar/internal/browse"
	"github.com/lullabot/sandbar/internal/checkouts"
	"github.com/lullabot/sandbar/internal/guesttext"
	"github.com/lullabot/sandbar/internal/landgh"
	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/manage"
	"github.com/lullabot/sandbar/internal/paste"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/releasecheck"
	"github.com/lullabot/sandbar/internal/secrets"
	"github.com/lullabot/sandbar/internal/vm"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// maxFooterHelpLines is the number of rows the layout RESERVES for the wrapped help
// bar. It is a constant on purpose, and that is the whole point: this budget sets
// GridHeight, which sizes the tile grid, the progress viewport, the file browser and
// the secrets editor. Deriving it from the verbs that happen to be eligible right now
// made the layout a function of the FOCUS RING — a stopped VM offers fewer verbs than
// a running one, and the ghost fewer still — so the grid's row count changed as the
// user merely arrowed between tiles, and the panes went on rendering at a height from
// a budget that no longer existed.
//
// Two, because two is what the board's real footer needs at the narrowest supported
// terminal: at 80 columns a running VM's verbs wrap to exactly two rows and all of
// them are visible. Budgeting for the union of every verb instead would reserve three
// (it counts `s start` AND `x stop`, which can never both apply) and cost the board a
// whole tile row at the minimum supported size, 80x24. A footer that needs more
// rows than this is cut, and the cut is marked — see footerView.
const maxFooterHelpLines = 2

// listRaceLimit is how many consecutive refreshes may fail as an apparent clone
// window before sandbar stops believing it. A clone of a large base takes 40-60s and
// the refresh ticks every refreshInterval, so this is generously past any real one:
// beyond it, the instance directory is broken rather than busy, and saying so is the
// only thing that can help the user. See the vmsLoadedMsg handler.
const listRaceLimit = 24

// confirmState is a pending destructive action awaiting the user's `y`. It is
// screen-agnostic: the board raises it for stop-all and for a quit that would
// abandon a run, and the VM screen raises it for delete — neither screen needs to
// know what the other confirms. A nil *confirmState on the model means no
// confirmation is pending.
type confirmState struct {
	prompt  string  // e.g. `Delete "web"?`
	run     tea.Cmd // dispatched (via beginAction) when the user presses Confirm
	working string  // status shown (with the live spinner) while run is in flight; "" leaves the status line untouched

	// details are extra rows under the prompt, for a question the user cannot
	// answer from one clipped line (the license links, editor.go). At most two
	// fit the footer band, and only the board draws them. Unlike prompt they
	// are drawn as given, so they may hold links but never guest text.
	details []string

	// checking marks a confirmation whose prompt is still being refined by an
	// in-flight read — today only the delete guard's freshness check
	// (deleteguard.go). Confirm is REFUSED while it is set, so a user cannot
	// answer "yes" against a picture that is about to change under them; the
	// refresh is hard-bounded (sweepOnceTimeout) so this can never wedge the
	// overlay. Cancel is always accepted, checking or not.
	checking bool

	// quits marks the confirmation whose run ENDS THE PROGRAM (today only the
	// quit-with-work-in-flight guard, board.go). A tea.Cmd cannot be inspected,
	// so the fact travels beside it: updateConfirm reads this to set
	// model.quitting on the way out, which is what stops the confirming
	// keypress from reopening every guest connection a moment before exit.
	quits bool

	// scope/vmName identify the VM this confirmation is about, so a refresh
	// result that arrives after the user cancelled — or moved on and raised a
	// DIFFERENT confirmation — is recognized as stale and dropped rather than
	// rewriting the wrong prompt. Same epoch-style guard the sweep and
	// Landing panes use.
	scope  registry.Scope
	vmName string
}

// view is the active screen the model renders and routes keys to. viewBoard is
// the default and the only roster: the table-backed list it replaced is gone,
// with no toggle back to it.
type view int

const (
	viewBoard view = iota
	viewForm
	viewProgress
	viewBrowse
	viewDest
	viewSecrets
	// viewLanding is the Landing pane (landing.go): a per-VM pull-request
	// cockpit opened for a focused, running VM, following the same view-enum
	// + sub-model pattern as viewSecrets above.
	viewLanding
	// viewProfiles and viewProfileForm are the profile management screen
	// (profilesview.go): a list of every connection profile, and a
	// sub-form over one profile's fields (create/edit), following the same
	// view-enum + sub-model pattern as viewForm/viewSecrets above.
	viewProfiles
	viewProfileForm
	// viewProfileTypePicker is the CREATE path's pre-form step
	// (profilesview.go): a small menu of the creatable profile types
	// (creatableProfileTypes) that `n` opens on the profile management
	// screen, before viewProfileForm's fields ever appear. The edit path
	// never shows it — openProfileEditForm goes straight to viewProfileForm
	// with the existing profile's own type.
	viewProfileTypePicker
	// viewSnapshotPrompt is the one-field "name this template" prompt the
	// snapshot verb opens (snapshot.go) — the same small-prompt pattern as
	// viewDest, ahead of the tracked job it starts on submit.
	viewSnapshotPrompt
	viewHelp
	viewOnboarding
)

// model is the root Bubble Tea model. It is passed by value through Update, so
// every field must be safe to copy — no strings.Builder, and nothing mutable that
// has to outlive one Update call. State that does (a running job's log, its
// cancel func, its parsed progress) lives behind the jobs POINTER below, in the
// one registry every model copy shares. That is the whole reason the registry is
// a pointer: a copied model must not fork the work it is watching.
type model struct {
	// members is the FLEET: one sub-state per ENABLED connection profile
	// (provider.BuildFleet → New), each with its own provider, scope,
	// host-access seam, last-known VM list, host sample, connection status,
	// last error and self-heal backoff (see fleetMember, fleet.go). It replaces
	// the single `p`/`scope` the model used to hold — deliberately, so any path
	// that still assumed one provider fails to compile. The board roster is the
	// UNION of every member's managed VMs (boardVMs); each member lists,
	// reconciles, heartbeats and self-heals independently, so a slow or
	// unreachable remote never blocks the UI. It is value state, updated by
	// returning copies from Update handlers exactly like m.vms was.
	members []fleetMember
	// active is the index of the member the single-band header reports and a NEW
	// create targets (the header is per-profile once the fleet has bands, and
	// the create form lets the user pick). Pinned by New to the Local member,
	// or the first.
	active int

	reg  *registry.Registry
	keys keyMap
	help help.Model
	// Release metadata is cache-seeded before the first frame and refreshed by
	// an independent startup command. The result is application-wide state.
	releaseChecker releaseChecker
	release        releasecheck.Release

	view   view
	width  int
	height int
	layout layoutMode // budgets derived from width/height by classify (see layout.go); set by applySize

	// messages is the session-only, bounded activity log (messages.go) that
	// replaced the single overwritten status string this field used to be:
	// logMsg appends, lastMessage/recentMessages read. It is a plain slice,
	// not a pointer, because — unlike jobs/heartbeats — nothing outside the
	// Update goroutine ever writes to it.
	messages []message

	// focusVM is the VM under the board's focus ring: AN IDENTITY, NEVER A SLOT
	// INDEX. A refresh, an insertion, a deletion or a filter keystroke reorders the
	// grid; the ring stays on the same VM, because a ring that tracked the index
	// would silently slide onto a different VM and hand the next destructive key to
	// it. It is a vmHandle (scope + name), not a bare name, so the ring's identity
	// can never be mistaken for "whatever VM has this name" once more than one
	// scope is in play — renamed from focusName for exactly that reason.
	// scrollRow is the first tile ROW the grid viewport shows, and only
	// ensureFocusVisible moves it — so the viewport cannot drift away from the ring.
	focusVM   vmHandle
	scrollRow int
	// ghostAutoFocus records that syncBoard put the ring on the ghost because
	// the board was empty, not because the user chose it. Such a ring yields to
	// the first VM the moment one appears: at startup the fleet is "ready" as
	// soon as one member connects, before its listing (or another member's)
	// lands, so without this sandbar opened with the empty slot selected and,
	// once the board outgrew the viewport, scrolled to the bottom to show it.
	// A ghost the user arrowed onto clears it and stays sticky.
	ghostAutoFocus bool
	// boardSort is the tile order the O key toggles (board.go). It lives for the
	// session only; every launch starts alphabetical.
	boardSort boardSort

	// helpScroll is the `?` screen's scroll offset (help.go).
	helpScroll int
	// onboardingFromHelp sends Back/Continue to the help screen without changing
	// the durable first-run acknowledgement.
	onboardingFromHelp bool
	onboardingScroll   int

	// jobs is the job registry (jobs.go), keyed by VM AND KIND: every provision and
	// transfer in flight, plus the last run of each kind a VM retained — a failed
	// build and a later file copy are two runs, and the copy may not evict the
	// build. It is a POINTER because the model is passed by value — a registry
	// embedded here would fork on the first copy —
	// It gates Delete while a VM builds, and the reopen-log verb on a VM having a run
	// to show (see commandreg.go). A nil
	// registry is safe to call and reports "no jobs", so a model built by hand
	// behaves exactly as it did before this existed.
	jobs *jobRegistry
	// logWrap tracks whether the progress screen's viewport is behind the log, so
	// a streamed chunk marks it stale instead of rebuilding it. A pointer for the
	// same reason jobs is: the model is copied by value.
	logWrap *logView

	// heartbeats is the VM-keyed guest heartbeat registry (heartbeat.go): one live
	// `limactl shell` per RUNNING VM, streaming real cpu and memory out of the guest.
	// A POINTER for the same reason jobs is, and nil-safe for the same reason.
	heartbeats *heartbeatRegistry

	// checkouts is the per-VM git checkout registry (internal/checkouts): the
	// host-persisted spine the "land" feature reads — the sweep (sweeps below,
	// sweepshell.go) is its single writer, applied via a message in Update
	// exactly like heartbeat samples; the unlanded-work badge, the delete guard
	// and the Landing pane are pure readers. A POINTER for the same reason
	// reg/jobs are (the model is copied by value), and nil-safe: a model built
	// by hand reports "no checkouts".
	checkouts *checkouts.Registry

	// sweeps is the VM-keyed checkout-sweep registry (sweepshell.go): one live
	// `limactl shell` per RUNNING VM, a SIBLING of heartbeats above (its own
	// connection, goroutine, and ~60s cadence) that discovers git checkouts and
	// feeds them into checkouts via a sweepResultMsg. A POINTER for the same
	// reason heartbeats is, and nil-safe for the same reason.
	sweeps *sweepRegistry

	// ghActions is the Landing pane's seam (landing.go) over internal/landgh's
	// host-side gh/browser actions: Available, PRState, CreateDraftPR,
	// OpenInBrowser. Defaulted to landgh.New() in New(); tests fake it so no
	// test spawns a real gh binary or launches a real browser. A plain
	// interface value (not a pointer to shared state), so a value-passed model
	// copy carries it for free exactly like every other seam here.
	ghActions ghActions

	// drupalOrgActions is the Landing pane's seam (landing.go) over
	// internal/drupalorg's PAT check and network calls: TokenAvailable,
	// ResolveFork, Publish. Defaulted to newDrupalOrgActions() in New(); tests
	// fake it so no test reads a real PAT file or contacts
	// git.drupalcode.org. A plain interface value, for the same reason
	// ghActions is.
	drupalOrgActions drupalOrgActions
	// reviewRun is the Landing pane's seam (landing.go) over internal/landreview's
	// orchestration (task 5's Session.Run) that the review key runs. Defaulted to
	// defaultReviewRun in New(); tests fake it so no test picks a real workstation
	// port, probes a real HTTP server, or spawns a real ssh/limactl forwarder
	// child. A plain func value, mirroring ghActions immediately above.
	reviewRun reviewRunFunc

	// review is the in-flight Landing-pane review session's identity and
	// teardown state, or the zero value when none is running. It lives here,
	// beside reviewRun, rather than on landing below, because a review session
	// outlives the landingPane value that started it — see activeReview's doc
	// in landing.go for the orphaned guest processes that placement prevents.
	review activeReview

	// editors holds the live VS Code sessions (editor.go), and editorRun is the
	// seam over running one. A POINTER for the reason jobs is; it is shared with
	// the sessions' and lifecycle commands' goroutines, and locks for them.
	editors   *editorRegistry
	editorRun editorRunFunc

	// landing is the Landing pane's own state (landing.go): the focused VM
	// identity it was opened for, its grouped/flattened rows, the resolved
	// per-checkout PR results, and which gh mode it is in. Plain value state —
	// nothing here outlives one Update call the way a job's log does — so,
	// unlike jobs/heartbeats/checkouts/sweeps above, this is not a pointer.
	landing landingPane

	// landingPublishEpoch is the drupal.org publish flow's staleness guard
	// (landing.go's landingRemoteInfoMsg/landingCollectMsg/landingForkMsg):
	// bumped once every time startLandingPublish opens a new flow, and
	// carried by every async result message the flow's three sequential
	// steps produce, so a result from a flow the user has since cancelled or
	// superseded is recognized as stale and dropped — the same discipline
	// heartbeat.go's connection epoch and sweepshell.go's sweep epoch apply.
	//
	// Deliberately a field on model, NOT on landing (landingPane): the pane
	// is replaced WHOLESALE by openLandingPane every time it opens —
	// including reopening the same VM — so a counter living inside it would
	// reset to zero right when a flow it just abandoned might still have a
	// result in flight, letting that stale result collide with a
	// same-numbered NEW flow's epoch. Living on model instead, it only ever
	// increases for the life of the process.
	landingPublishEpoch uint64

	// lastInput controls monitoring cadence. Idle sessions retain SSH connections;
	// a key or terminal focus resumes frequent work over the existing streams.
	// Judge its age only with idleAt (wall clock), never time.Since: see
	// probeRequests.
	lastInput time.Time

	// quitting marks the Update that is on its way out, and it exists because the
	// KEY THAT QUITS IS JUST ANOTHER MESSAGE. It refreshes lastInput (any key does
	// — that is what wakes an idle session), and Update then reconciles the
	// heartbeats, the sweeps and the refresh loop against a gate it has just
	// reopened. On a session that was idle, or that has been anywhere but the
	// board, that reconcile OPENS a fresh connection per running VM — two, counting
	// the sweep — synchronously, inside the very Update that returns tea.Quit.
	//
	// Both probes are sshx.WithoutMux, so none of those connections can ride the
	// control master: each is a full handshake and, for anyone whose agent asks
	// (1Password, a hardware key), its own approval prompt. Worse, the process
	// exits moments later while they are still handshaking — nothing kills them,
	// their contexts are rooted at context.Background() — so they are orphaned
	// mid-authentication and the prompts outlive sandbar itself. Reported from the
	// field as "several 1Password prompts after quitting".
	//
	// WHY A FLAG AND NOT A CHOKEPOINT, precisely — because the obvious objection
	// is that Bubble Tea offers one. It does: tea.WithFilter runs at tea.go:757,
	// BEFORE the `case QuitMsg` that returns from the event loop at tea.go:765,
	// and it is handed the model. A filter could therefore reach these registries
	// (they are pointer fields, so a value copy still finds them) and stop
	// everything on the way out.
	//
	// What it cannot do is stop them being STARTED, and that is the ordering that
	// decides this. Update calls syncHeartbeats directly (see below), and start()
	// execs its shell from a goroutine it launches then and there — all of it
	// before Update has returned tea.Quit, let alone before that Cmd has been run
	// on another goroutine and its QuitMsg has made it back round to the filter.
	// By then the handshakes are in flight and the agent has already asked. A
	// filter can tear down; only the Update itself can decline to build. So the
	// decision "this is the last Update" has to be made inside the Update that
	// makes it — hence a flag, set at every site that returns tea.Quit (all of
	// them via quit(), board.go) and read by shouldTick.
	//
	// THE FLAG COVERS EVERY QUIT THE USER TYPES, WHICH IS NOT EVERY WAY SAND ENDS.
	// Bubble Tea's own signal handler pushes InterruptMsg on SIGINT and QuitMsg on
	// SIGTERM (tea.go:671-673), and the loop returns on either without calling
	// Update — so `kill <pid>`, or a supervisor stopping sandbar, exits with this
	// never set and no stopAll. That is not a regression (in raw mode ctrl+c
	// arrives as a KeyPressMsg, which IS covered, and it is the same state every
	// quit used to leave behind); it is the residue. Closing it is exactly what a
	// WithFilter teardown in cmd/sandbar/main.go is good for — it catches both signal
	// messages — and it would make forgetting the flag cost only the burst rather
	// than the burst AND the orphans.
	quitting bool

	// Incremental name search. When searching is true, typed keys edit
	// searchQuery instead of firing actions; searchQuery is a case-insensitive
	// name substring filter over the board's tiles (visibleVMs, board.go). It
	// narrows what is SHOWN and nothing else: 'X' still stops every managed VM.
	searching   bool
	searchQuery string

	// ccHintShown records that this RUN has already logged the tmux control-mode
	// tip (controlmodehint.go), so a user who shells into six VMs reads it once
	// rather than six times. Session-only on purpose — see that file's header.
	ccHintShown bool

	// acting is true while a quick provider action (start/stop/restart/delete or
	// memory reclaim) is in flight. It drives the spinner beside the status line
	// so these blocking calls show live feedback, and is cleared by the matching
	// actionDoneMsg.
	acting bool

	// Pending destructive-action confirmation (nil = inactive). Raised by
	// whichever screen dispatches the action; routed and rendered from the board,
	// the VM screen and a finished progress screen via updateConfirm/confirmView
	// below.
	confirm *confirmState

	// publishSync holds, per dispatched drupal.org publish job, what its
	// COMPLETION needs in order to reconcile the guest checkout with the
	// commits the publish created on the fork (see publishSyncTarget). The
	// publish flow itself is gone by then — confirmLandingPublish clears it
	// when it dispatches — so the facts have to outlive it here. Entries are
	// consumed exactly once, on provisionDoneMsg, whatever the outcome.
	publishSync map[jobKey]publishSyncTarget

	// Create form.
	inputs   []textinput.Model
	focusIdx int
	formErr  error
	// formScope is the member a create/reset targets: the ACTIVE member for a
	// new VM, or the focused VM's own member for a reset. The form's provider,
	// host-derived defaults (cpus/memory/user), managed-index bookkeeping and
	// GH_TOKEN secret all resolve through it, so a create can never land on the
	// wrong profile. Defaulted to the active scope in New, so a hand-built model
	// (tests) that never opens a form still keys begin*/checkNotBusy correctly.
	formScope    registry.Scope
	hostDiskFree int64 // free bytes on the Lima volume, sampled when the form opens (0 = unknown)
	// formProfileIdx indexes the create form's profile selector into
	// formProfiles() (the ENABLED profiles, store order): the create-time half
	// of profile selection. setDefaultFormProfile picks it (last-used, else Local)
	// when the form opens; cycleFormProfile moves it (and formScope with it) as
	// the user picks a different destination. Reset mode never touches it — a
	// reset always targets its own VM's already-fixed member.
	formProfileIdx int

	// formTemplateName is the selected clone source. Empty means the shared
	// base image; a value names a golden template in formScope.
	formTemplateName string
	// formSourceRows caches template metadata for the selected profile.
	formSourceRows []templateRow

	// Reset mode reuses the create form to reset a managed VM: the Name and the
	// repo URL are locked to the target (see fieldLocked) and two preserve
	// toggles follow the inputs.
	resetMode     bool
	resetName     string // locked Name when in reset mode
	resetBaseName string // base image the reset clones from
	// resetCloneURL is the target VM's RECORDED repo, and the reset's clone URL
	// full stop: a reset rebuilds the project this VM already has. It is also
	// what projectToggleLabel/projectToggleEnabled below are derived from, so the
	// toggle and the clone can never name two different orgs.
	resetCloneURL   string
	resetCloneForge string
	// resetUnrecorded is set when neither the target's marker nor the index
	// held a config, so the form was pre-filled from defaults. submitReset then
	// refuses every preserve option (manage.RefuseUnrecordedPreserve).
	resetUnrecorded bool
	formCloneForge  string
	// The reset target's RECORDED tool-set, captured in openResetForm. The reset
	// form shows no tool toggles, so without carrying these the rebuilt config
	// would fall back to DefaultCreateConfig()'s all-on selection and a reset
	// would silently re-converge the SHARED base back to the full tool-set —
	// installing a Go toolchain and a JDK the user had explicitly opted out of.
	resetWithClaude      bool
	resetWithCodex       bool
	resetWithOpenCode    bool
	resetWithPi          bool
	resetWithDDEV        bool
	resetWithGo          bool
	resetWithJava        bool
	preserveAgents       bool
	preserveProject      bool
	projectToggleEnabled bool   // false when OrgRelDir(cfg.CloneURL) has no org segment (nothing to preserve)
	projectToggleLabel   string // "Preserve ~/<org-rel-dir>", computed once in openResetForm
	// preserveHome is reset mode's whole-home toggle. It subsumes every other
	// preserve toggle on the form (the rest say so while it is on), and it is the
	// answer to "rebuild this VM to pick up playbook changes" — the reason to
	// reset a VM that has nothing wrong with it.
	preserveHome bool
	// resetCheckouts are the git checkouts and worktrees the last sweep found in
	// the VM being reset, offered as one toggle each — including the ones sandbar
	// never cloned. Built in openResetForm from the host-side checkout registry,
	// which means NO guest contact when the form opens (resetpreserve.go).
	// resetCheckoutsHidden is how many the row cap left out.
	resetCheckouts       []resetCheckout
	resetCheckoutsHidden int
	formStartAtBoot      string // a vm.StartAtBoot* mode; Proxmox forms only
	toggleFocus          int    // -1 = focus is in the text inputs; index into m.toggles() otherwise

	// Agent choices belong to individual VMs; DDEV/Go/Java configure the base.
	// toolRebuild carries the same intent as `sandbar create --rebuild`.
	// preserveAgents above instead controls keeping all agents' user state.
	toolClaude     bool
	toolCodex      bool
	toolOpenCode   bool
	toolPi         bool
	agentsEdited   [4]bool
	agentsLoading  bool
	formGeneration uint64
	toolRebuild    bool

	// Progress / streaming. Everything that used to be a single job's state on the
	// model — its title, back view, output buffer, running flag, error, reader,
	// config and cancel func — now lives on that job in the registry above. What is
	// left here is which job the progress SCREEN is showing, which is a property of
	// the screen, not of the work: the job goes on whether or not anyone is looking.
	viewport viewport.Model
	spinner  spinner.Model

	// progressJob is the RUN the progress screen displays — a VM plus which of its
	// runs, because a VM can have both a build and a file copy in flight (jobs.go).
	// A zero-value vm name means none.
	progressJob jobKey

	// Snapshot-to-template prompt (snapshot.go). snapshotSrcVM/Scope identify the
	// VM being captured (fixed when the prompt opens); snapshotInput is the
	// template-name field; snapshotErr is the last validation/collision error.
	snapshotSrcVM    string
	snapshotSrcScope registry.Scope
	snapshotInput    textinput.Model
	snapshotErr      error
	// pendingSnapshots carries a kindSnapshot job's template metadata between
	// launchSnapshot (which starts it) and the provisionDoneMsg that ends it
	// (finishSnapshot, snapshot.go). A plain map, not a pointer-guarded registry
	// like jobs/heartbeats: every touch happens on the Update goroutine alone
	// (set in launchSnapshot, a key handler; read and deleted in
	// finishSnapshot, the provisionDoneMsg handler) — see pendingSnapshot's own
	// doc comment for the one exception (outcome) and why it is still race-free.
	pendingSnapshots map[jobKey]pendingSnapshot

	// spinning is true while exactly one spinner.Tick loop is in flight. Jobs and
	// quick actions can now overlap (they could not while the old model-wide
	// running flag froze the keyboard), and each one kicking its own tick would
	// stack loops and spin the animation at double speed. tickSpinner owns this
	// flag.
	spinning bool

	// File transfer (Upload/Download). The browser and dest prompt are copy-safe
	// (only a list.Model / textinput.Model plus small scalars), matching the
	// value-passed model. destination is always a directory; the source is placed
	// inside it, so the result is identical across the rsync/scp copy backends.
	browser           browse.Browser
	dest              browse.DestInput
	transferVM        string         // VM the transfer targets
	transferScope     registry.Scope // the owning member's scope, captured when the transfer opens
	transferUpload    bool           // true = upload (host→guest); false = download (guest→host)
	transferSrc       string         // chosen source (absolute; a host path, or a guest path without the "vm:" prefix)
	transferRecursive bool           // the source is a directory (copied with -r)

	// Secrets editor. sec is the host-side store (a pointer, so the value-passed
	// model stays cheap to copy). secretsArea holds the KEY=VALUE buffer and
	// secretsVM the VM it belongs to.
	sec          *secrets.Store
	secretsArea  textarea.Model
	secretsVM    string
	secretsScope registry.Scope // the owning member's scope, captured when the editor opens
	secretsErr   error

	// profileStore is the persisted connection-profiles store (profiles.Store),
	// loaded exactly like reg/sec above (see New). The profile management
	// screen (profilesview.go) creates/edits/enables/disables/deletes
	// profiles through it and applies the change LIVE, without a restart: a
	// pointer, like reg/sec, so a mutation persists across the value-passed
	// model.
	profileStore *profiles.Store

	// Profile management screen (profilesview.go). profileCursor indexes
	// profileStore.List() (its stable insertion order) for the list's ring.
	// profileMsg is the last management action's result — a validation
	// error, or an idle-gate refusal naming the blocking job — shown at the
	// top of the screen until the next action replaces or clears it.
	profileCursor int
	profileMsg    string
	// profileTypeCursor indexes creatableProfileTypes (profilesview.go) for
	// the pre-form type picker's own tiny ring — a SEPARATE cursor from
	// profileCursor above, since the picker and the profile list are never
	// showing at the same time but do coexist in model state between one
	// screen and the next.
	profileTypeCursor int
	// profileConfirmDeleteID is the id of a profile pending a delete
	// confirmation ("" = none pending). Deleting a profile is a synchronous
	// local store write, not an asynchronous VM lifecycle action, so it uses
	// its own tiny confirm flag rather than the board's confirmState/
	// beginAction (built for batching a spinner with a tea.Cmd).
	profileConfirmDeleteID string

	// Profile create/edit form (profilesview.go). profileFormID is "" while
	// creating a new RemoteSSH profile, else the id of the profile being
	// edited (the Local profile's rename-only form, or a RemoteSSH
	// profile's full connection-field set).
	profileFormID    string
	profileFormType  profiles.Type
	profileInputs    []textinput.Model
	profileFormFocus int
	profileFormErr   error
	// profileInsecure is the Proxmox form's "skip cert validation" checkbox
	// value — the one form field that is not a textinput.Model, so unlike
	// every other field it cannot live inside profileInputs. Meaningless
	// (and left false) for a Local/RemoteSSH form; profileFormSlots
	// (profilesview.go) is the single place that decides which field, if
	// any, is this checkbox.
	profileInsecure bool
}

// New wires the dependencies into a ready-to-run tea.Model over a FLEET: one
// per-profile sub-state per binding in fleet (provider.BuildFleet — one enabled
// profile each). The board is the union of every member's managed VMs; each
// member connects, lists, reconciles and self-heals on its own tea.Cmd (Init),
// so a slow or unreachable remote never blocks the UI. A binding whose provider
// failed to construct (Binding.Err set, Prov nil) becomes a dormant error member
// rather than aborting the whole fleet.
//
// For the zero-config store — a single enabled Local profile — the fleet has
// exactly one member and every path resolves to registry.LocalScope, so the
// board, header and create form render bit-identically to the pre-fleet
// single-provider model.
func New(fleet provider.Fleet) tea.Model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot

	// Load the managed-VM index. LoadFrom always returns a usable (non-nil)
	// registry; a corrupt/unreadable file surfaces as a warning rather than
	// silently demoting every managed VM.
	reg, loadErr := registry.Load()
	if reg == nil {
		reg = registry.NewEmpty()
	}

	// The secrets store gets the same tolerant posture as the registry: a
	// corrupt file surfaces as a warning rather than crashing or silently
	// discarding the VM's secrets.
	sec, secErr := secrets.Load()
	if sec == nil {
		sec = secrets.NewEmpty()
	}

	// The checkout registry (land feature) gets the same tolerant posture: a
	// corrupt/unreadable file surfaces as a warning rather than crashing, and the
	// badge/guard/pane simply see no checkouts until the next sweep repopulates it.
	checkoutReg, checkoutErr := checkouts.Load()
	if checkoutReg == nil {
		checkoutReg = checkouts.NewEmpty()
	}

	// The profiles store gets the same tolerant posture: a corrupt file is
	// quarantined and reseeded (profiles.LoadFrom's doc comment) rather than
	// failing New outright. This is a SEPARATE load from whatever main.go
	// already did to build fleet (mirroring how reg/sec above are loaded
	// fresh here rather than threaded in as constructor args) — both reads
	// see the same on-disk profiles.yaml, and main.go's own copy is never
	// touched again after BuildFleet runs, so there is nothing to drift out
	// of sync. This is what the profile management screen (profilesview.go)
	// persists every create/edit/enable/disable/delete through.
	profileStore, profErr := profiles.Load()

	members := make([]fleetMember, 0, len(fleet))
	active := 0
	for i, b := range fleet {
		mem := fleetMember{
			profile: b.Profile,
			prov:    b.Prov,
			scope:   b.Scope,
			state:   connConnecting,
			lastErr: b.Err,
		}
		// An error binding starts errored (nothing to construct a seam from);
		// a real member carries its own host-access seam and, if it is a local
		// backend, a seeded host sample so the header renders sensible numbers
		// before its first list lands. hostMemBytes reads /proc/meminfo and
		// freeDiskBytes statfs's the Lima volume; a header that fell back to
		// probing every frame would block on a stale mount, and FOREVER on a
		// host where the probe legitimately returns 0 (a zero sentinel is never
		// replaced by another zero) — so it is sampled ONCE here.
		if b.Prov != nil {
			mem.hostFiles = b.Prov.HostFiles()
			if b.Scope.RemoteTarget == "" {
				mem.host.mem = hostMemBytesFn()
				mem.host.diskFree = hostDiskFreeFn()
			}
		} else {
			mem.state = connErrored
			mem.hostFiles = lima.LocalFiles()
		}
		members = append(members, mem)
		// The single-band header and a new create target the Local member when
		// the fleet has one; otherwise the first member. The create form lets
		// the user pick another, and the header goes per-profile once the
		// fleet has more than one member.
		if b.Scope == registry.LocalScope {
			active = i
		}
	}

	checker := releaseCheckerFactory()
	m := model{
		members:          members,
		active:           active,
		reg:              reg,
		sec:              sec,
		profileStore:     profileStore,
		jobs:             newJobRegistry(),
		logWrap:          &logView{},
		pendingSnapshots: make(map[jobKey]pendingSnapshot),
		heartbeats:       newHeartbeatsResolver(fleetShellResolver(members)),
		checkouts:        checkoutReg,
		sweeps:           newSweepsResolver(fleetShellResolver(members)),
		ghActions:        landgh.New(),
		drupalOrgActions: newDrupalOrgActions(),
		reviewRun:        defaultReviewRun,
		editors:          newEditorRegistry(),
		editorRun:        defaultEditorRun,
		keys:             newKeyMap(),
		help:             help.New(),
		releaseChecker:   checker,
		view:             viewBoard,
		viewport:         viewport.New(),
		spinner:          sp,
		// The session starts freshly used; anything else and the idle
		// gate would be shut before the first frame.
		lastInput: time.Now(),
	}
	if checker != nil {
		m.release = checker.Cached()
	}
	acknowledged, onboardingErr := loadOnboardingAcknowledged()
	if !acknowledged {
		m.view = viewOnboarding
	}
	// A create/reset dispatched before any form opens (tests) still keys its
	// job/registry work correctly: default the form target to the active member.
	m.formScope = m.activeScope()
	// Announce each REMOTE connection attempt in the session log. The local
	// member is deliberately silent here: it is the machine sandbar runs on, not a
	// connection — logging "connecting to local" at every startup would be
	// noise, and would break the zero-config board's bit-parity with the
	// pre-profiles TUI. (Deliberate user actions like disable still log for
	// every profile — see disableProfile.)
	for i := range m.members {
		if isRemoteProfile(m.members[i].profile) && m.members[i].prov != nil {
			m.logMsg("connecting to " + m.members[i].profile.Name + "…")
		}
	}
	// Seed a sane pre-resize default (mirrors the terminal's classic 80x24) so
	// the model renders sensibly before the first real WindowSizeMsg arrives.
	m.applySize(80, 24)
	// No one load failure may silently shadow another.
	var warnings []string
	for _, err := range []error{loadErr, secErr, profErr, checkoutErr, onboardingErr} {
		if err != nil {
			warnings = append(warnings, err.Error())
		}
	}
	if len(warnings) > 0 {
		m.logWarn(strings.Join(warnings, "; "))
	}
	return m
}

// fleetShellResolver maps a VM's scope to the guestShell that reaches its guest —
// the owning member's provider. The heartbeat registry keys every live shell by
// the full (scope, name) handle, so it holds connections into VMs across
// profiles at once; this resolver is what makes a remote VM's heartbeat shell
// into the remote host and a local VM's into local Lima. A same-named VM under
// two profiles reaches two different guests, never one. The members snapshot is
// captured at New (the fleet is fixed for this task's lifetime); a member with
// no provider (error binding) resolves to nil, so no heartbeat opens for it.
func fleetShellResolver(members []fleetMember) shellFor {
	snapshot := append([]fleetMember(nil), members...)
	return func(sc registry.Scope) guestShell {
		for i := range snapshot {
			if snapshot[i].scope == sc {
				if snapshot[i].prov == nil {
					return nil
				}
				return snapshot[i].prov
			}
		}
		return nil
	}
}

// Init kicks off every member's connect: a preflight + first list, each on its
// OWN tea.Cmd, so startup never blocks on a remote handshake. A member whose
// preflight blocks or times out marks itself an error member (its refreshCmd
// returns a failing vmsLoadedMsg) without holding up the board or any other
// member. An error binding (nil provider) has nothing to connect.
func (m model) Init() tea.Cmd {
	var cmds []tea.Cmd
	cmds = append(cmds, releaseCheckCmd(m.releaseChecker))
	for i := range m.members {
		cmds = append(cmds, m.requestRefresh(i, true, true))
	}
	return tea.Batch(cmds...)
}

// applySize recomputes the layout mode for a new terminal size and pushes its
// budgets onto every sub-component the active (or potentially active) view
// owns. This is the single place classify is invoked — nothing else may call
// it, so every pane's size traces back to one decision. Called both from New
// (to seed a pre-resize default) and the WindowSizeMsg handler.
func (m *model) applySize(w, h int) {
	m.width, m.height = w, h
	// Two passes, because the footer's height depends on the content width and the
	// grid's height depends on the footer's. The first pass settles the width (which
	// depends on w alone); the second buys the help bar exactly the rows it needs.
	// TWO PASSES. The first settles the content WIDTH (which depends on w alone); the
	// second buys the help bar the rows it needs at that width.
	//
	// The budget is taken from the WIDEST the footer could ever be — every verb the
	// board can offer — not from the verbs eligible right now. That is what keeps the
	// layout a pure function of the terminal size, and it has to be: this budget sets
	// GridHeight, which sizes the viewport, the file browser and the secrets editor
	// below. Re-budgeting per message (which is what it did) meant the grid's row
	// count changed as the focus ring merely MOVED — a stopped VM offers fewer verbs
	// than a running one, so tiles jumped as the user arrowed between them — and the
	// panes went on rendering at a height from a footer budget that no longer existed.
	// A row of slack in the band is a cheap price for a layout that holds still.
	// Header bands are threaded through exactly like the help bar's
	// line count: desiredHeaderBands reads the CURRENT fleet state (members is
	// always populated before applySize runs, both at New and at every resize),
	// so classifyWithHeaderBands can budget the right number of extra header
	// rows for the fleet as it stands right now, not just the terminal size.
	m.layout = classifyWithHeaderBands(w, h, maxFooterHelpLines, m.desiredHeaderBands())

	// The help bar's OWN width-based truncation is disabled (0): bubbles'
	// ShortHelpView only stops adding items when it ALSO has room left for its
	// own ellipsis — lacking that room, it silently renders one more item
	// unclipped instead of stopping, which is what let the VM screen's longest
	// footer overflow the terminal by ~2 cells. Rather than fight that logic
	// with a width budget, ShortHelpView is left to render its full,
	// UNCLIPPED list, and footerView (model.go) does the actual, honest clip
	// itself with an ANSI-aware truncation to ContentWidth.
	m.help.SetWidth(0)
	// The log viewport is rendered INSIDE boxStyle (progressView), whose border and
	// padding are drawn around it — so the viewport gets the pane's budget MINUS
	// that chrome. Sized to the full budget it fit nowhere: the box came out
	// ContentWidth+4 wide, the terminal clipped the overrun, and the box lost its
	// right-hand border (and, vertically, its bottom one) to the clip.
	m.viewport.SetWidth(clamp(m.layout.ContentWidth-boxChromeH, minBudget))
	m.viewport.SetHeight(clamp(m.layout.GridHeight-boxChromeV, minBudget))

	// A resize changes the grid's columns and its visible rows, so the focused tile
	// can land outside the viewport without the ring moving at all. Re-park the
	// scroll on it.
	m.ensureFocusVisible()

	// Resize an active file browser too (its inner list is only initialized
	// while a transfer is in flight, so guard on the view to avoid touching a
	// zero-value browser).
	if m.view == viewBrowse {
		m.browser.SetSize(m.layout.ContentWidth, m.layout.GridHeight)
	}
	// Keep an open secrets editor sized to the terminal (its height budget
	// must match openSecrets, or the editor plus its footer would overflow and
	// scroll the title off the top).
	if m.view == viewSecrets {
		w, h := secretsEditorSize(m.layout)
		m.secretsArea.SetWidth(w)
		m.secretsArea.SetHeight(h)
	}
	// Reflow the shown job's streamed output to the new width so it stays wrapped.
	// Only while the log is ON SCREEN: progressJob is never cleared, and this runs
	// on every member refresh as well as on resize, so keying on it alone re-wrapped
	// the whole log every few seconds for the rest of the session once any run had
	// been viewed. focusJob wraps afresh whenever the screen is entered.
	if m.view == viewProgress && m.progressJob.vm != "" {
		m.setOutput()
	}
}

// tickSpinner starts the spinner's tick loop, and returns nil if one is already
// in flight. Exactly one loop may exist: jobs and quick lifecycle actions can now
// overlap — two builds, or a build plus a start — and a tick loop per caller
// would animate the spinner at two, three, N times its speed. The loop ends
// itself (clearing m.spinning) when the last of them finishes; see the
// spinner.TickMsg handler in Update.
func (m *model) tickSpinner() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return m.spinner.Tick
}

// footerView renders bindings through the shared help.Model and then clips the
// result HONESTLY to ContentWidth with an ANSI-aware truncation of its own — see
// the note on applySize above for why it may not lean on help.Model's own width
// truncation (SetWidth(0) deliberately turns that off, because it renders one item
// PAST the budget rather than stopping).
//
// EVERY footer goes through here. Four of the five screens used to call
// m.help.ShortHelpView directly, which — with the internal truncation disabled —
// meant they were rendering completely unclipped help bars: the overflow this
// function exists to prevent, still live on the form, the secrets editor, the
// destination prompt and the progress screen. A footer that is not clipped here is
// not clipped at all.
func (m model) footerView(bindings []key.Binding) string {
	lines := m.footerLines(bindings)
	// The cap is enforced HERE, for every screen, not in the board's band. Only the
	// board obeyed it, so the form, the secrets editor, the destination prompt and the
	// progress screen could each render more help rows than the layout had budgeted —
	// and a band that renders more rows than the layout counted is what pushed the help
	// bar off the bottom of an 80x24 terminal in the first place.
	if n := m.layout.HelpLines; n > 0 && len(lines) > n {
		lines = lines[:n]
		lines[n-1] = m.clipLine(lines[n-1] + " …")
	}
	return strings.Join(lines, "\n")
}

// footerLines packs the help bar into as many lines as it needs, WRAPPING rather
// than truncating.
//
// It used to be one clipped line, so a board with eight eligible verbs simply ended
// in "…" and the rest were unfindable: the whole point of deriving the footer from
// the command registry is that a user can see what they can do, and a verb the
// footer had no room to print may as well not exist. The rows the extra lines cost
// come out of the grid (see classify), which has them to spare — the board targets
// 1-3 VMs.
//
// Items are packed greedily at their own boundaries, never mid-item: a wrapped
// "u upl / oad" would be worse than the truncation it replaced. Each item is
// rendered through the shared help.Model, so the styling is bubbles' own.
func (m model) footerLines(bindings []key.Binding) []string {
	width := m.layout.ContentWidth
	if width < 1 {
		width = 1
	}
	sep := m.help.Styles.ShortSeparator.Render(m.help.ShortSeparator)

	var lines []string
	cur := ""
	for _, b := range bindings {
		if !b.Enabled() {
			continue
		}
		item := m.help.ShortHelpView([]key.Binding{b})
		switch {
		case cur == "":
			cur = item
		case ansi.StringWidth(cur)+ansi.StringWidth(sep)+ansi.StringWidth(item) <= width:
			cur += sep + item
		default:
			lines = append(lines, cur)
			cur = item
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	if len(lines) == 0 {
		return []string{""}
	}
	// A single item wider than the terminal still has to be cut somewhere.
	for i, l := range lines {
		lines[i] = m.clipLine(l)
	}
	return lines
}

// clipLine truncates one rendered line to ContentWidth, ANSI-aware. Every line a
// screen spends goes through here (or through a pane that already does it): a
// board whose height fits but whose status line runs off the right edge is the
// same clipping bug with the axes swapped.
func (m model) clipLine(s string) string {
	return ansi.Truncate(s, m.layout.ContentWidth, "…")
}

// vmHandle is a VM's full identity: which connection scope it lives under,
// plus its name. It is the composite key every per-VM in-memory store
// (heartbeatRegistry, jobRegistry via jobKey, and the board's focus ring)
// keys on, in place of a bare name.
//
// Why this exists: a bare name is not a VM's identity, it is a VM's LABEL —
// and two profiles in a fleet can label two entirely different VMs
// "web". Keying (or pruning) by name alone means a reconcile or delete
// running against one profile can silently act on another profile's VM that
// happens to share the name: stop its heartbeat, evict its retained job, or —
// the HIGH-severity case — delete its host secrets. registry.Scope is a small
// comparable struct (Provider + RemoteTarget), so vmHandle is itself a valid
// map key.
//
// With a fleet, a model holds one scope PER MEMBER, so a running board
// genuinely carries vmHandles under several scopes at once — which is exactly
// what makes these composite keys load-bearing rather than a type-safety
// harness: a reconcile, a heartbeat teardown, or a delete for one profile's
// "web" keys on (its scope, "web") and cannot reach another profile's.
type vmHandle struct {
	Scope registry.Scope
	Name  string
}

// present indexes a freshly loaded VM list by name, for jobRegistry.reconcile.
func present(vms []vm.VM) map[string]bool {
	set := make(map[string]bool, len(vms))
	for _, v := range vms {
		set[v.Name] = true
	}
	return set
}

// Update dispatches the message, then reconciles two things against whatever
// state that left behind: the board's focus ring, and the guest heartbeats.
//
// Both reconcile after EVERY message rather than at the few places that obviously
// matter, and that is deliberate.
//
// The heartbeat's gate (shouldTick) turns on the active view, the terminal's
// focus, and how long ago the user last typed — three things that change under a
// dozen different messages, in five different files. A gate re-checked at "the
// places that change it" is a gate that is one forgotten `m.view = …` away from
// holding an SSH connection open into every guest on the machine, forever, with
// nobody watching.
//
// The board's roster changes under exactly as many messages: a refresh, a delete,
// a build starting on a VM Lima has never heard of, a filter keystroke. syncBoard
// is what guarantees the ring is always on a VM that is actually on the board —
// and a ring pointing anywhere else is a destructive key pointed at the wrong VM.
// Both cost a map walk over at most a handful of VMs, and neither can be forgotten.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.dispatch(msg)
	nm, ok := next.(model)
	if !ok {
		return next, cmd
	}
	nm.syncBoard()
	nm.heartbeats.activity(nm.lastInput)
	nm.sweeps.activity(nm.lastInput)
	// A refresh result closes its member's in-flight slot here, centrally,
	// rather than at each of the vmsLoadedMsg handler's many early returns —
	// one forgotten return would leave the member's board frozen behind a
	// refresh that had long since landed. It may start a queued refresh.
	var landed tea.Cmd
	if loaded, ok := msg.(vmsLoadedMsg); ok {
		landed = nm.refreshLanded(loaded.scope, loaded.seq)
	}
	// The batch is built into a LOCAL before nm is returned. tickRefresh takes a
	// POINTER receiver and arms the members' tickGen; Go orders the function calls in
	// a return statement but not the copy of the plain `nm` operand sitting beside
	// them, so a compiler free to copy nm first would return a model with
	// no loop armed while a tea.Tick was already scheduled — and every later message
	// would arm another, stacking refresh loops until the list call rate ran away.
	// gc happens to copy last today. This is the same hazard updateBoard already
	// hoists around (see the note under Quit there); not leaning on it is free.
	cmds := tea.Batch(cmd, landed, nm.syncHeartbeats(), nm.syncSweeps(), nm.tickRefresh())
	return nm, cmds
}

// dispatch is the single message-handling point. Key messages route by active view;
// all other messages (async results, ticks, blinks) are handled or forwarded to the
// active sub-component.
func (m model) dispatch(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case onboardingBrowserMsg:
		if msg.err != nil {
			m.logWarn("could not open browser: " + msg.err.Error() + " (" + msg.target + ")")
		} else {
			m.logMsg("opened " + msg.target + " in your browser")
		}
		return m, nil
	case releaseCheckedMsg:
		// A failed check returns the last valid cached release. Keep the model's
		// already-rendered value if the cache is unavailable in the meantime.
		if msg.release.Tag != "" {
			m.release = msg.release
		}
		return m, nil

	case tea.WindowSizeMsg:
		m.applySize(msg.Width, msg.Height)
		return m, nil

	case tea.FocusMsg:
		// Returning to the foreground wakes monitoring over the existing SSH
		// streams without waiting for a keypress.
		//
		// There is no BlurMsg case. Blur used to close the gate, on the theory that a
		// blurred terminal is a backgrounded one — but a terminal beside an editor is
		// blurred and fully visible, so every alt-tab blanked the gauges of a user who
		// was still watching them. See shouldTick.
		m.lastInput = time.Now()
		return m, nil

	case heartbeatSampleMsg:
		// The channel closed: this VM's stream ended. Against a real VM that is what a
		// `limactl stop` looks like from here (the shell dies within ~300ms with `exit
		// status 255`), so it is the ordinary path for a VM going down, not an
		// exceptional one. ended() drops the reading, so the gauge goes with the VM
		// instead of freezing at whatever it last said.
		if !msg.ok {
			// A LIVE heartbeat ending is worth a line in the log. Until now the
			// only trace of it was the gauges quietly emptying, which reads as
			// "the VM is idle" rather than "sandbar lost the connection" — and a
			// transport that flaps every few minutes (a control master dying and
			// taking every session with it) was therefore invisible unless the
			// user happened to be running with SAND_SSH_DEBUG. ended() reports
			// false for a heartbeat already stopped deliberately AND for one that
			// never produced a reading, so leaving the board, stopping a VM, and
			// a guest whose sshd is still coming up all stay silent.
			if lost, wait := m.heartbeats.ended(msg.scope, msg.vm, msg.epoch); lost {
				m.logWarn(fmt.Sprintf("lost the guest connection to %s; retrying in %s",
					msg.vm, wait.Round(time.Second)))
			}
			return m, nil
		}
		// fold returns nil for a sample from a connection that has since been replaced,
		// which ends that stale read loop rather than letting it double up on the live
		// one. Routed by the sample's own scope, so a fleet's same-named VMs never
		// cross streams.
		return m, tea.Batch(
			heartbeatReadCmd(msg.scope, msg.vm, msg.epoch, m.heartbeats.fold(msg.scope, msg.vm, msg.epoch, msg.sample)),
			heartbeatHostMemoryCmd(m.provFor(msg.scope), msg.scope, msg.vm, msg.epoch),
		)

	case heartbeatHostMemoryMsg:
		// A delayed provider response belongs only to the heartbeat epoch that
		// requested it. foldHost rejects a result from a stream that reclaim (or
		// any other lifecycle change) has since replaced.
		m.heartbeats.foldHost(msg.scope, msg.vm, msg.epoch, msg.used, msg.ok)
		return m, nil

	case sweepResultMsg:
		// The channel closed: this VM's sweep stream ended — most commonly a
		// `limactl stop` underneath it, exactly like a heartbeat's stream
		// ending (see heartbeatSampleMsg above). ended() drops the connection
		// and starts a cooldown so a VM sandbar cannot shell into does not get a
		// fresh `limactl shell` thrown at it by every single message.
		if !msg.ok {
			// Not logged, unlike the heartbeat's: the two connections die
			// together (they share a guest, and usually a cause), and saying it
			// twice per event would make the log read like two failures. The
			// heartbeat's line is the one the user needs.
			m.sweeps.ended(msg.scope, msg.vm, msg.epoch)
			return m, nil
		}
		// This is the ONLY place the checkout registry is written — a
		// completed pass arrives as a message and is recorded here, under
		// checkouts.Registry's own mutex, never by a direct write from the
		// sweeping goroutine. Mirrors the heartbeat's sample-recording
		// contract exactly.
		if m.checkouts != nil {
			if err := m.checkouts.Set(msg.scope, msg.vm, msg.result); err != nil {
				m.logWarn("checkout registry: " + err.Error())
			}
		}
		// fold returns nil for a pass from a connection that has since been
		// replaced, which ends that stale read loop rather than letting it
		// double up on the live one.
		return m, sweepReadCmd(msg.scope, msg.vm, msg.epoch, m.sweeps.fold(msg.scope, msg.vm, msg.epoch))

	case deleteGuardRefreshMsg:
		// The delete guard's freshness re-read landed (deleteguard.go). It
		// rewrites the pending confirmation's prompt and releases the Confirm
		// key, which was held while the check was in flight.
		m.handleDeleteGuardRefresh(msg)
		return m, nil

	case landCommitPushDoneMsg:
		// The interactive commit/push finished and the TUI is back; re-read the
		// checkout it just changed (landing.go).
		return m, m.handleLandCommitPushDone(msg)

	case landRefreshMsg:
		// May itself fire PR-state lookups for checkouts the rescan surfaced.
		return m, m.handleLandRefresh(msg)

	case landingAvailableMsg:
		// The Landing pane's lazy host-gh-availability check (landing.go),
		// fired once when the pane opens. Folding it in may itself fire the
		// per-checkout PRState lookups (only once gh is known usable).
		return m, m.handleLandingAvailable(msg)

	case landingPRStateMsg:
		// One checkout's AUTHORITATIVE gh PR-state result (landing.go). Purely
		// a model-state fold — nothing further to dispatch.
		m.handleLandingPRState(msg)
		return m, nil

	case landingRemoteInfoMsg:
		// The drupal.org publish flow's guest remote/upstream resolution
		// landed (landing.go). May itself fire the change-set collection.
		return m, m.handleLandingRemoteInfo(msg)

	case landingCollectMsg:
		// The drupal.org publish flow's guest change-set collection landed
		// (landing.go). May itself fire the anonymous fork resolution.
		return m, m.handleLandingCollect(msg)

	case landingForkMsg:
		// The drupal.org publish flow's anonymous fork resolution landed
		// (landing.go). Folding it in advances the flow to its confirmation —
		// nothing further to dispatch.
		return m, m.handleLandingFork(msg)

	case editorEventMsg:
		return m, m.handleEditorEvent(msg)

	case editorLicensedMsg:
		return m, m.handleEditorLicensed(msg)

	case landReviewURLMsg:
		// The review UI's URL, reported while the session is still running
		// (landing.go's runLandingReview). Purely a model-state fold plus a
		// session-log entry — nothing further to dispatch.
		m.handleLandReviewURL(msg)
		return m, nil

	case landReviewCleanMsg:
		return m, m.handleLandReviewClean(msg)
	case landReviewDoneMsg:
		// A Landing-pane review session finished, failed, or was cancelled
		// (landing.go's runLandingReview). Purely a model-state fold plus a
		// session-log entry — nothing further to dispatch.
		m.handleLandReviewDone(msg)
		return m, nil

	case refreshTickMsg:
		// This member's loop iteration is done; tickRefresh (called centrally after
		// every message — see Update) re-arms the next one at THIS member's cadence
		// iff shouldTick still allows it, which is what makes each member's loop stop
		// on its own once the board is no longer the active, recently-used screen.
		i, ok := m.routeIndex(msg.scope)
		if !ok {
			return m, nil
		}
		// A tick from a loop this member has since replaced — armed before a
		// trip off the board, firing after the return — is dropped WITHOUT
		// touching tickGen: the member's current loop is the one still pending,
		// and letting this one through would run two loops for good.
		if msg.gen != 0 && msg.gen != m.members[i].tickGen {
			return m, nil
		}
		m.members[i].tickGen = 0
		if !m.shouldTick() {
			return m, nil
		}
		mem := m.members[i]
		if mem.prov == nil {
			return m, nil
		}
		// Re-preflight only while this member is NOT already connected — its
		// errored-self-heal retry re-runs the handshake, a healthy member just
		// re-lists (the pre-fleet local behaviour). A tick that finds the last
		// refresh still running skips its turn (requestRefresh).
		return m, m.requestRefresh(i, mem.state != connConnected, false)

	case spinner.TickMsg:
		// Show whatever the log gained since the last tick. Chunks only mark the
		// screen stale (noteLogGrew); the tick is what repaints it, so a flood costs
		// one viewport rebuild per tick instead of one per chunk. Before the running
		// check: the tick that finds the last job finished must still flush.
		m.flushLog()
		// The spinner animates for any job in flight (on any VM, whether or not its
		// screen is showing) and for a quick lifecycle action; when neither is
		// happening, the loop ends and spinning goes false so the next action can
		// start a fresh one.
		if !m.acting && !m.jobs.anyRunning() {
			m.spinning = false
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case vmsLoadedMsg:
		// Route the result to the member that produced it (a fleet lists every
		// member on its own tea.Cmd). A zero-scope message — a hand-built test —
		// routes to the active member.
		mi, ok := m.routeIndex(msg.scope)
		if !ok {
			return m, nil
		}
		mem := &m.members[mi]
		sc := mem.scope

		// A member the user just DISABLED (live profile mutation, profilesview.go) has no live
		// binding any more — its provider is nil'd out precisely so nothing new
		// gets kicked, but a refresh that was ALREADY in flight when the disable
		// landed can still deliver its result afterward. That stale result — success
		// or failure alike — must not resurrect the member: every branch below
		// would otherwise flip it back to connConnected/connErrored the instant it
		// arrives, silently undoing the disable the user just asked for.
		if mem.state == connDisabled {
			return m, nil
		}

		// The host capacity is sampled whether or not the LISTING succeeded, so
		// adopt it before the error branches. It used to be adopted only on
		// success — so during a clone window (lima#5236), which is exactly when a
		// 20GiB base image is being copied onto the disk, the header's "free disk"
		// figure froze at its startup value and told the user nothing was consumed.
		if msg.hostMem > 0 {
			mem.host.mem = msg.hostMem
		}
		if msg.hostDiskFree > 0 {
			mem.host.diskFree = msg.hostDiskFree
		}
		if msg.hostCPUs > 0 {
			mem.host.cpus = msg.hostCPUs
		}
		if msg.hostUser != "" {
			mem.host.user = msg.hostUser
		}
		if msg.hostMemAvail > 0 {
			mem.host.memAvail = msg.hostMemAvail
		}
		if msg.hostDiskTotal > 0 {
			mem.host.diskTotal = msg.hostDiskTotal
		}
		// Backend advisories arrive with the refresh that ran Preflight, which
		// succeeded even if the listing below did not. Said once per member.
		if len(msg.advisories) > 0 && !mem.advisoriesWarned {
			mem.advisoriesWarned = true
			for _, a := range msg.advisories {
				if isRemoteProfile(mem.profile) {
					a = mem.profile.Name + ": " + a
				}
				m.logWarn(a)
			}
		}
		for _, n := range msg.notices {
			if isRemoteProfile(mem.profile) {
				n = mem.profile.Name + ": " + n
			}
			m.logMsg(n)
		}
		if msg.err != nil {
			// A list that failed ONLY because another instance is being cloned or
			// deleted is not a failure — it is lima-vm/lima#5236, and it is the normal
			// state of the world for most of a create or a reset.
			//
			// `limactl clone` creates the instance directory before writing its
			// lima.yaml, and `limactl list` aborts on the first instance it cannot load
			// instead of skipping it, so EVERY listing fails for the 40–60s the clone
			// takes. (`limactl delete` opens the same window, briefly.) Reporting that
			// ten times over would bury the build the user is actually watching under
			// errors about a VM that is coming up exactly as intended.
			//
			// The listing sandbar already has stays on screen — the other VMs have not
			// changed, and the building VM's own tile comes from the job registry, not
			// from Lima — and the condition is stated ONCE, when it starts. The clone
			// window is per MEMBER: a clone in flight on one profile must not suppress
			// another's errors, so the counter lives on the member.
			// …but the suppression is BOUNDED, and it has to be. The signature is an
			// error string, and it cannot tell a clone in flight from an instance
			// directory that is permanently broken — a clone that was killed leaves
			// exactly the same half-written directory, and `limactl list` then fails
			// FOREVER. A clone window is 40-60s; anything still failing after
			// listRaceLimit is not a window, and the real error is surfaced instead.
			//
			// A clone window does NOT flip the member to errored (it is the normal
			// state of a create, and its last-known list is still valid): the member
			// keeps its current state and cadence.
			if errors.Is(msg.err, lima.ErrListRacedInstanceDir) {
				mem.listRace++
				switch {
				case mem.listRace == 1:
					m.logMsg("VM list paused while another instance is cloned or deleted (lima#5236)")
				case mem.listRace == listRaceLimit:
					m.logMsg("VM list STILL failing — this is no longer a clone window. " +
						"An instance directory is broken; remove it and sandbar will recover: " + msg.err.Error())
				}
				return m, nil
			}
			// A REAL failure: mark the member errored and advance its backoff so the
			// next refresh tick retries at a longer interval (self-heal). Its
			// last-known VM list stays DORMANT — rendered, but not reconciled or
			// pruned, since a failed list is no evidence a VM was deleted.
			// An INTERRUPTION (a member that was connected going dark) logs
			// "reconnecting" — the backoff loop below is already doing exactly
			// that. A first-connect failure is not a REconnect and stays with
			// the plain "list failed" line.
			if mem.state == connConnected && isRemoteProfile(mem.profile) {
				m.logMsg("reconnecting to " + mem.profile.Name + "…")
			}
			mem.listRace = 0
			mem.state = connErrored
			mem.lastErr = msg.err
			mem.backoff++
			m.logMsg("list failed: " + msg.err.Error())
			// A member turning errored can change how many header bands the fleet
			// wants — re-run the same budgeting a resize would, at the
			// terminal's CURRENT size, so the errored banner gets a row without
			// waiting for the user to resize the terminal.
			m.applySize(m.width, m.height)
			return m, nil
		}
		// SUCCESS: the member is connected; reset its self-heal cadence and adopt
		// the fresh list. Log the TRANSITION into connected (never the steady
		// state — this handler runs every refresh): a first connect says
		// "connected", a recovery from an interruption says "reconnected",
		// matching the "reconnecting" line the failure path logged. The local
		// member stays silent (see New).
		if mem.state != connConnected && isRemoteProfile(mem.profile) {
			if mem.state == connErrored {
				m.logMsg("reconnected to " + mem.profile.Name)
			} else {
				m.logMsg("connected to " + mem.profile.Name)
			}
		}
		mem.listRace = 0
		mem.state = connConnected
		mem.lastErr = nil
		mem.backoff = 0
		mem.vms = msg.vms // DiskUsed / UpSince / LastUsed sampled in refreshCmd, off the Update goroutine
		// The provenance map travels with vms, from the SAME refreshCmd batched
		// read (commands.go) — never fetched here on the Update goroutine.
		mem.provenance = msg.provenance
		mem.updates = msg.updates
		// A batched provenance read that failed does NOT fail the refresh: every
		// VM falls back to the legacy per-controller registry and the board stays
		// usable. But it must not do that in silence — a controller quietly
		// showing only the VMs it created itself looks exactly like a healthy
		// board, which is what made this class of bug so hard to see. Say it
		// ONCE per failure streak (this handler runs every refresh), and re-arm
		// on recovery so a later regression is reported again.
		if msg.provenanceErr != nil {
			if !mem.provenanceWarned {
				mem.provenanceWarned = true
				m.logMsg("provenance read failed on " + mem.profile.Name +
					" — VMs will show per-controller (legacy) until this clears: " + msg.provenanceErr.Error())
			}
		} else {
			mem.provenanceWarned = false
		}
		// everListed latches on the FIRST success and never clears — see its
		// doc comment (fleet.go) and boardReady.
		mem.everListed = true

		// Rules 1+2 of the low-capacity-warning feature: a CONNECTED member (which
		// this now is) whose host memory or disk has crossed below 5% free gets
		// ONE warning in the session's Messages log, edge-triggered so this
		// running on every refresh cannot spam it — see hostwarn.go.
		m.checkHostCapacityWarn(mem)

		// ORDER MATTERS, and it is enforced by the data, not by this comment.
		//
		// The job registry goes FIRST. It knows which absences are legitimate — a
		// build whose clone has not landed, a reset that deleted its own VM — and it
		// hands those names back as `protected`. Everything downstream then treats
		// them as present. All of it is SCOPED to this member (sc): a listing for one
		// profile has no opinion about another profile's same-named VM, and reconcile
		// feeds straight into a host-secrets deletion below — so a cross-scope prune
		// here would delete the wrong VM's GH_TOKEN.
		listed := present(msg.vms)
		reaped, protected := m.jobs.reconcile(sc, listed)
		if len(reaped) > 0 {
			m.logMsg("canceled the run for " + strings.Join(reaped, ", ") + ": the VM disappeared")
			// Nothing left to show for the run the user was watching.
			if m.view == viewProgress && !m.jobs.exists(m.progressJob) {
				m.view = viewBoard
			}
		}

		// Reconcile this member's managed index against reality so a VM deleted
		// outside the TUI stops being flagged managed (and recreate-able) — but a VM
		// the registry just vouched for counts as present. Shared with the headless
		// `sandbar create` path (internal/manage) so the two entrypoints cannot drift.
		live := msg.vms
		for _, name := range protected {
			live = append(live, vm.VM{Name: name})
		}
		dropped, err := manage.Reconcile(m.reg, live, sc)
		if err != nil {
			m.logWarn("could not update managed index: " + err.Error())
		}
		// A VM that vanished outside the TUI (and so got dropped above) also loses
		// its host-stored secrets — there is no guest left to apply them to, and
		// keeping them around risks silently reattaching stale secrets to an
		// unrelated VM that later reuses the name. Best-effort. Scoped to sc — this
		// reconcile only reasoned about VMs in this member's scope, so the secret it
		// prunes must be scoped identically, never a bare name matching another
		// profile's same-named VM.
		for _, name := range dropped {
			_ = m.sec.Remove(name, sc)
		}
		// One-time (per process, per scope) provenance-adoption migration: stamp
		// markers onto VMs the registry already recorded as managed under sc but
		// that have not picked one up yet (e.g. created by a pre-provenance
		// sandbar). This is the "first board load" trigger AdoptOnce's own doc
		// comment calls for — it is a cheap map lookup after the first
		// successful run for this scope. `live` already includes protected
		// mid-build names, matching the Reconcile call above.
		//
		// Dispatched as a BACKGROUND command, never run inline here:
		// AdoptOnce -> registry.Adopt -> Provenancer.ProvenanceOf/MarkManaged is a
		// blocking ssh round trip for a remote member, and this branch runs on the
		// Update goroutine (the batched provenance fetch lives off it in refreshCmd
		// for exactly this reason). The once-per-scope guard keeps later ticks cheap.
		var adoptCmd tea.Cmd
		if pv, ok := m.provFor(sc).(provider.Provenancer); ok {
			// Snapshot the registry's managed set HERE, on the Update goroutine,
			// so the background command below touches no *Registry state (which
			// this same loop mutates via Reconcile/AddScoped) — only the detached
			// snapshot, the live slice, and the provider's ssh-backed marker I/O.
			entries := m.reg.ManagedInScope(sc)
			adoptCmd = func() tea.Msg {
				manage.AdoptOnce(context.Background(), entries, live, sc, pv)
				return nil
			}
		}
		// The board's tiles come straight off the members' vms + the registry + the
		// job registry, so there is nothing to rebuild — only the focus ring has to
		// be re-pinned against a fleet that may have gained or lost VMs, which Update
		// does centrally (syncBoard) after this returns.
		//
		// A member turning connected can also change how many header bands the
		// fleet wants (the per-profile stats bands) — re-run the same
		// budgeting a resize would, so the fleet's FIRST successful list already
		// gets its band without waiting on a resize.
		m.applySize(m.width, m.height)
		// Repair any ABANDONED in-flight marker this member just reported: a VM
		// left flagged "building" by a run that never finished reporting, which
		// pins a healthy VM's tile to Building on every controller forever (see
		// markerheal.go). Dispatched as background commands for the same reason
		// adoptCmd is — each is a marker write over this member's transport — and
		// gated on the local job registry inside, so a build THIS controller is
		// running is never healed out from under itself.
		//
		// Sequenced onto its own line, NOT inlined into the return: this call logs
		// (so it mutates m), and a `return m, ...expr calling it...` leaves the
		// order in which the returned copy of m is taken relative to that mutation
		// unspecified — the Go spec orders the CALLS in an expression, not a plain
		// operand against them. Inlined, the repair's Messages-log line could be
		// dropped depending on the compiler.
		heals := m.healAbandonedMarkers(mem, time.Now())
		return m, tea.Batch(append(heals, adoptCmd)...)

	case markerHealedMsg:
		m.applyMarkerHealed(msg)
		return m, nil

	case actionDoneMsg:
		m.acting = false // the action finished; stop the list spinner
		// The action carries the OWNING member's scope, so a delete prunes — and the
		// follow-up refresh re-lists — the right profile. Only a ZERO-VALUE scope (a
		// hand-built test action, which never tags one) falls back to the active
		// member — mirroring routeIndex's own hardening (fleet.go) for vmsLoadedMsg.
		//
		// A genuinely-tagged scope that no longer matches any CURRENT member (the
		// profile was deleted, or connection-edited and rebuilt, while this action —
		// a lifecycle action, not a job, so the idle gate never blocked it — was
		// still in flight) must be used AS-IS for every prune below, never
		// substituted for the active member's scope: falling back here would prune
		// (RemoveScoped / secrets.Remove) whatever profile happens to be active right
		// now, which is a different VM's registry entry and host secrets than the one
		// this action actually acted on. refreshMemberCmd already reports "nothing to
		// refresh" for such an orphaned scope via routeIndex, so no extra guard is
		// needed there.
		sc := msg.scope
		if sc == (registry.Scope{}) {
			sc = m.activeScope()
		}
		// Reclaim needs a reading taken after the cache drop, not whichever guest
		// sample happened to be latest when it finished. Stopping is deliberate:
		// Update's final syncHeartbeats immediately opens a new stream for this
		// still-running VM, and the start path samples host memory alongside
		// it. Do this even on an error because the provider operation may have
		// partially completed before returning one.
		if msg.refreshMetrics {
			m.heartbeats.stop(sc, msg.name)
		}
		label := msg.action + " " + msg.name
		var text string // built below, then logged ONCE at the end (see the warn append)
		switch {
		case msg.err != nil:
			text = label + " failed: " + msg.err.Error()
		case msg.action == "shell":
			// returned from the interactive shell; nothing to report — logMsg("")
			// below is a deliberate no-op, not a clear (a log has nothing to clear).
		case msg.action == "delete":
			// Nothing to navigate away from: the board is the only screen a delete can
			// be fired from, and syncBoard hands the ring to a neighbour once the
			// refresh drops the tile.
			//
			// The user acted on this VM in the most final way there is, so its
			// retained run goes with it: a failed build's sticky Failed status exists
			// to be acted on, and deleting the VM is acting on it. (A run still in
			// flight is cancelled by remove — Delete is gated on !vmBuilding, so that
			// only happens if the VM was deleted from outside sand.)
			m.jobs.remove(sc, msg.name)
			// A deleted VM is no longer managed, and its host-stored secrets no
			// longer have a guest to apply to; drop it from both indexes. Neither
			// failure may silently shadow the other. Scoped to sc (the deleted VM's
			// own member) — an unscoped Remove would target LocalScope and leave a
			// remote VM's real entry dangling in the index.
			regErr := m.reg.RemoveScoped(sc, msg.name)
			// Scoped to the deleted VM's own member: never a bare name that could
			// match a same-named VM under a different profile.
			secErr := m.sec.Remove(msg.name, sc)
			switch {
			case regErr != nil && secErr != nil:
				text = label + " ok (warning: managed index not updated: " + regErr.Error() + "; secrets not pruned: " + secErr.Error() + ")"
			case regErr != nil:
				text = label + " ok (warning: managed index not updated: " + regErr.Error() + ")"
			case secErr != nil:
				text = label + " ok (warning: secrets not pruned: " + secErr.Error() + ")"
			default:
				text = label + " ok"
			}
		case msg.action == "delete template":
			// The registry record goes only once the instance itself is actually
			// gone (msg.err == nil, already excluded by the first case above) —
			// mirroring the VM-delete case, this is where the mutation happens,
			// never inside deleteTemplateCmd's own goroutine.
			m.reg.RemoveTemplateScoped(sc, msg.name)
			// The create form may be open on this exact profile with the
			// just-deleted template highlighted (confirmDeleteFormSource can only
			// raise this confirmation from there): recompute its cached rows so a
			// stale row never lingers on screen, and fall back to "base" if that
			// was the selection.
			if m.view == viewForm && !m.resetMode && m.formScope == sc {
				m.formSourceRows = m.computeFormSourceRows(m.provFor(sc), sc)
				if m.formTemplateName == msg.name {
					m.formTemplateName = ""
				}
			}
			text = label + " ok"
		default:
			text = label + " ok"
		}
		// A non-fatal ApplySecrets failure (start/restart/apply-secrets) is
		// appended to whatever success text the switch above built; it must never
		// run on the failure branch, which already carries its own error message.
		if msg.err == nil && msg.warn != "" {
			text += " (warning: " + msg.warn + ")"
		}
		m.logMsg(text)
		return m, m.refreshMemberCmd(sc) // refresh the acted member after every action

	case pasteResultMsg:
		// A plain status-line result: no spinner to clear (pasteCmd never
		// goes through beginAction — see its doc comment), no view change, no
		// refresh — a clipboard write changes nothing the board's tiles render.
		switch {
		case msg.err != nil:
			m.logMsg(msg.err.Error())
		case msg.result.Status == paste.Staged:
			m.logMsg("staged image on " + msg.name + " — press S then Ctrl-V")
		default: // paste.NoImage
			m.logMsg("no image on clipboard")
		}
		return m, nil

	case provisionOutputMsg:
		// The chunk is keyed by RUN — the VM and which of its runs — so N jobs can
		// stream at once without their output crossing streams, including a VM's
		// build and a copy against that same VM. addOutput reports false for a job
		// that was reaped mid-flight: its late chunks are dropped and its reader is
		// not re-issued, which is what ends that job's read loop.
		if !m.jobs.addOutput(msg.job, msg.chunk) {
			return m, nil
		}
		if m.view == viewProgress && m.progressJob == msg.job {
			m.noteLogGrew()
		}
		// If this chunk moved the build into a new phase/role, republish its
		// position to the VM's provenance marker so OTHER controllers' tiles get a
		// bar that moves. Throttled to role boundaries by the registry (see
		// progressToPublish) — a per-task write would be an ssh round trip per
		// Ansible task on a remote build.
		next := readNextCmd(msg.job, m.jobs.reader(msg.job))
		if cfg, prog, due := m.jobs.progressToPublish(msg.job); due {
			if pub := publishProgressCmd(provenancerFor(m, msg.job.scope), msg.job, cfg, prog); pub != nil {
				return m, tea.Batch(next, pub)
			}
		}
		return m, next

	case publishProgressMsg:
		// A republish that failed costs other controllers a moving bar, nothing
		// more — the build is unaffected and the marker still says Building. Say it
		// ONCE per build (the registry latches it) so a broken transport is
		// visible without a line per role.
		// ErrNoInstance is not a failure here, it is EXPECTED: republishing begins
		// at the build's first phase banner, which is minutes before the clone
		// creates the instance to hang a marker on. Those early attempts write
		// nothing (the provider refuses to conjure an instance directory — see
		// MarkManaged) and say nothing; once the clone lands, they start landing.
		if msg.err != nil && !errors.Is(msg.err, provider.ErrNoInstance) && m.jobs.noteProgressWriteFailed(msg.job) {
			m.logMsg("could not publish build progress for " + msg.job.vm +
				" — other clients will show it building without a progress bar: " + msg.err.Error())
		}
		return m, nil

	case provisionDoneMsg:
		// finish retains the job — with its log — whether it succeeded or failed:
		// that is what makes the tile's Failed status sticky and its log
		// reopenable. It reports false only for a job already reaped, whose done
		// message is stale.
		job, ok := m.jobs.finish(msg.job, msg.err)
		if !ok {
			return m, nil
		}
		// Taken before any of the early returns below, so a cancelled or
		// failed publish drops its entry rather than leaving it to be
		// mistaken for a later job's on the same key.
		syncTarget, wantsSync := m.publishSync[msg.job]
		if wantsSync {
			delete(m.publishSync, msg.job)
		}
		if m.view == viewProgress && m.progressJob == msg.job {
			m.setOutput()
		}
		// A kindSnapshot job's completion is handled entirely here — cleaning up
		// its pending template metadata regardless of outcome, and recording the
		// registry.Template only on a real success — because it is a template
		// capture, not a VM build: none of the provision-only bookkeeping below
		// (managed-index recording, last-used-profile, GH_TOKEN seeding) applies
		// to it, and it does not own a VM's lifecycle the way kindProvision does.
		if msg.job.kind == kindSnapshot {
			m.finishSnapshot(msg.job, job.Canceled, msg.err)
			return m, m.refreshMemberCmd(msg.job.scope)
		}
		// A user-canceled run leaves partial state behind; don't record it as
		// managed and don't surface its (kill-induced) error as a failure. Refresh
		// the OWNING member (the build's scope), not the active one.
		if job.Canceled {
			return m, m.refreshMemberCmd(msg.job.scope)
		}
		// A non-canceled failure is otherwise surfaced only on the full-screen
		// progress/log view and the tile's Failed badge — someone watching the
		// board (not that screen) never sees WHY it failed. Echo it into the
		// session Messages log too, matching the CLI, which prints the same error
		// to stderr. (Canceled runs returned just above, so this is a real failure.)
		if msg.err != nil {
			detail := msg.err.Error()
			if msg.job.kind == kindProvision {
				if cloneReason := cloneFailureReason(job.Output); cloneReason != "" {
					detail = cloneReason + " Open the VM log with l."
				}
			}
			m.logWarn(jobFailedLabel(msg.job, job) + " failed: " + detail)
		}
		// A successful create/recreate yields a sand-managed VM; record it
		// (with its config, for a faithful future recreate) so the list marks it
		// and recreate stays available for it. Shared with the headless
		// `sandbar create` path (internal/manage) so the two entrypoints cannot drift.
		//
		// A COPY IS NOT A BUILD, and the KIND is what says so — not the presence of a
		// config, which is a property of the VM's build and outlives it. A copy
		// finishing against a VM that also holds a retained build would otherwise
		// re-record that build's config (and re-seed its GH_TOKEN) as if the copy had
		// produced it.
		cfg, isProvision := m.jobs.config(msg.job.scope, msg.job.vm)
		var applyCmd tea.Cmd
		if msg.err == nil && msg.job.kind == kindProvision && isProvision && cfg.Name != "" {
			// A CREATE cloned from a golden template (the form's source selector;
			// see buildConfig/submitForm) records the template's user-facing name
			// as provenance, not just cfg.BaseName — that provenance is what a
			// later Reset detects (submitReset, form.go) and what
			// registry.DependentsOfTemplate warns a template delete with.
			// Reversing cfg.BaseName (the backend-reserved template instance name)
			// recovers the normalized user-facing name without requiring the
			// template's registry entry to survive for the duration of the build.
			//
			// Either way this passes the scope's Provenancer, so a TUI-created VM
			// gets its authoritative host-side provenance marker written, not just
			// the local registry cache entry. Without this, TUI builds were
			// invisible to any OTHER controller of the same host (the marker is
			// what a second controller reads — the registry is per-controller).
			// nil for a backend with no Provenancer; RecordSuccess treats that as
			// registry-only, unchanged.
			tname, _ := vm.TemplateNameFromInstance(cfg.BaseName)
			if err := manage.RecordSuccessWithTemplate(m.reg, cfg, msg.job.scope, tname, provenancerFor(m, msg.job.scope)); err != nil {
				m.logMsg("VM ready, but recording it as managed failed: " + err.Error())
			}
			// A successful CREATE (never a Reset — job.Recreates is what
			// tells the two apart; a reset targets its VM's own already-fixed
			// member, not a profile the user picked from the create form's
			// selector) persists the profile it targeted as last-used, so the
			// create form defaults to it next time it opens.
			if !job.Recreates && m.profileStore != nil {
				if mem, ok := m.memberByScope(msg.job.scope); ok {
					if err := m.profileStore.SetLastUsed(mem.profile.ID); err != nil {
						m.logMsg("VM ready, but could not record its profile as last-used: " + err.Error())
					}
				}
			}
			// The create form's token becomes the VM's forge-specific secret, so it can
			// be edited later without a rebuild. It never enters the managed
			// registry, which strips CloneToken by design (registry.Add). Seeding
			// it here — in the TUI, on provisionDoneMsg — rather than inside
			// internal/provision keeps the host secrets store a TUI concern and
			// needs no new provision→secrets import; the headless `sandbar create`
			// path has no store to seed from, so doing this in the provisioner
			// would silently diverge the two entrypoints (Option A, rejected).
			// m.sec.Get already returns a defensive copy, so mutating pairs here
			// cannot corrupt the store ahead of Set validating it.
			if cfg.CloneToken != "" {
				key := vm.CloneTokenKey(cfg.CloneURL, cfg.CloneForge)
				var err error
				switch key {
				case "GH_TOKEN":
					pairs := m.sec.Get(cfg.Name, msg.job.scope)
					pairs[key] = cfg.CloneToken
					err = m.sec.Set(cfg.Name, msg.job.scope, pairs)
				case "GITLAB_TOKEN", "GH_ENTERPRISE_TOKEN":
					all := m.sec.GetAll(cfg.Name, msg.job.scope)
					dir, _ := provision.OrgRelDir(cfg.CloneURL)
					if all[dir] == nil {
						all[dir] = map[string]string{}
					}
					all[dir][key] = cfg.CloneToken
					err = m.sec.SetAll(cfg.Name, msg.job.scope, all)
				}
				if err != nil {
					m.logMsg("VM ready, but the token could not be saved as a secret: " + err.Error())
				}
			}
			// createVM/Reset each end with their own StartStreaming, which runs
			// BEFORE this handler and before GH_TOKEN lands in the store above —
			// so the guest would have no secrets.env until the VM's *next* start.
			// Dispatch the apply now (batched with the list refresh) so a user who
			// creates a VM and immediately shells in finds its token already set.
			user, scopes := m.secretsFor(msg.job.scope, cfg.Name)
			applyCmd = applySecretsCmd(m.provFor(msg.job.scope), msg.job.scope, cfg.Name, user, scopes)
		}
		refresh := m.refreshMemberCmd(msg.job.scope) // refresh the build's own member
		// A successful publish leaves the checkout holding commits that are
		// now public under DIFFERENT SHAs — the content API replays rather
		// than pushes. Fetch so the checkout can at least see what landed;
		// handleLandingSync decides whether to offer adopting it.
		var syncCmd tea.Cmd
		if wantsSync && msg.err == nil {
			syncCmd = landingSyncCmd(m.provFor(syncTarget.scope), syncTarget)
		}
		if applyCmd != nil || syncCmd != nil {
			return m, tea.Batch(refresh, applyCmd, syncCmd)
		}
		return m, refresh

	case landingSyncMsg:
		return m, m.handleLandingSync(msg)

	case landingAdoptedMsg:
		if msg.err != nil {
			m.logWarn("could not adopt the published commits in " + guesttext.Name(msg.path) + ": " + guesttext.Err(msg.err))
			return m, nil
		}
		m.logMsg("adopted the published commits in " + guesttext.Name(msg.path))
		return m, nil

	case toolsetLoadedMsg:
		// The read was kicked (openForm/cycleFormProfile, form.go) for the scope
		// the form was targeting AT THE TIME — never the Update goroutine, since
		// resolving it reads a remote profile's HostFiles over SSH (see
		// formToolsetCmd). By the time it comes back the user may have closed the
		// form, switched to reset mode (which has no tool toggles of its own), or
		// cycled the selector on to a DIFFERENT profile — any of which makes this
		// result stale. Applying it anyway would clobber the CURRENTLY selected
		// profile's toggles with a read that belongs to a profile the user has
		// since left.
		if m.view != viewForm || m.resetMode || m.formScope != msg.scope || (msg.generation != 0 && msg.generation != m.formGeneration) {
			return m, nil
		}
		m.agentsLoading = false
		if msg.err != nil {
			m.formErr = msg.err
			return m, nil
		}
		if !m.agentsEdited[0] {
			m.toolClaude = msg.agents.Claude
		}
		if !m.agentsEdited[1] {
			m.toolCodex = msg.agents.Codex
		}
		if !m.agentsEdited[2] {
			m.toolOpenCode = msg.agents.OpenCode
		}
		if !m.agentsEdited[3] {
			m.toolPi = msg.agents.Pi
		}
		return m, nil

	case tea.KeyPressMsg:
		// Any key resumes frequent monitoring over the existing SSH streams.
		m.lastInput = time.Now()

		if msg.String() == "ctrl+c" {
			// On the progress screen, ctrl+c cancels the job being SHOWN — and only
			// that one, killing the limactl subprocess it is blocked on — rather than
			// quitting the whole TUI and orphaning a half-built VM. Cancellation is
			// per-job now: with several builds in flight, the one on screen is the one
			// the user is aiming at. Everywhere else — including a finished progress
			// screen — ctrl+c quits.
			if m.view == viewProgress && m.jobs.cancelJob(m.progressJob) {
				m.setOutput()
				return m, nil
			}
			// Through quit(), like every other exit: the escape hatch must close the
			// idle gate exactly as 'q' does. It matters most here — ctrl+c is what a
			// user reaches for on a wedged remote, which is the worst moment to add N
			// connections nobody will ever answer for.
			return m, m.quit()
		}
		switch m.view {
		case viewOnboarding:
			return m.updateOnboarding(msg)
		case viewBoard:
			return m.updateBoard(msg)
		case viewForm:
			return m.updateForm(msg)
		case viewProgress:
			return m.updateProgress(msg)
		case viewBrowse:
			return m.updateBrowse(msg)
		case viewDest:
			return m.updateDest(msg)
		case viewSecrets:
			return m.updateSecrets(msg)
		case viewLanding:
			return m.updateLanding(msg)
		case viewProfiles:
			return m.updateProfiles(msg)
		case viewProfileForm:
			return m.updateProfileForm(msg)
		case viewProfileTypePicker:
			return m.updateProfileTypePicker(msg)
		case viewSnapshotPrompt:
			return m.updateSnapshotPrompt(msg)
		case viewHelp:
			return m.updateHelp(msg)
		}
	}

	return m.forward(msg)
}

// noteLogGrew records that the log on the progress screen has new output. The
// viewport is rebuilt from the whole wrapped log (it re-measures every line to
// find the widest), so doing that for each 32 KiB chunk made a fast stream cost
// more in the viewport than in everything else; the spinner tick flushes instead.
// A model with no wrap cache (one built by hand) repaints at once.
func (m *model) noteLogGrew() {
	if m.logWrap == nil {
		m.setOutput()
		return
	}
	m.logWrap.stale = true
}

// flushLog repaints the progress screen if output arrived since it last painted.
func (m *model) flushLog() {
	if m.logWrap != nil && m.logWrap.stale && m.view == viewProgress {
		m.setOutput()
	}
}

// setOutput wraps the SHOWN job's accumulated output to the viewport width and
// pins the view to the bottom. The buffer comes from the job registry, not from
// the model, which is what lets the user leave a build and come back to a log
// that kept filling while they were away. The bubbles viewport truncates lines
// wider than its width; wrapping first keeps long lines — notably Ansible error
// paths — fully readable as the user scrolls. ansi.Wrap breaks over-long
// unbreakable tokens (e.g. file paths) and preserves the output's ANSI colour
// codes.
//
// Security note (terminal escape injection): job.Output is untrusted guest
// output stored verbatim (see jobRegistry.addOutput) — the guest runs untrusted
// code, so this buffer can contain arbitrary terminal control sequences, and
// ansi.Wrap preserves them rather than stripping them.
//
// The cell-diffing compositor Bubble Tea v2 renders through (ultraviolet) is
// NOT a sanitizer, and an earlier version of this note said it was. Measured
// against a real program's output (guestescape_test.go), it does discard the
// 7-bit forms of cursor movement, OSC 52 (clipboard write) and window-title.
// It does NOT discard: SGR, including conceal and colours that hide or recolour
// neighbouring text; OSC 8 hyperlinks; 8-bit C1 controls (U+0080–U+009F), which
// it writes out as UTF-8 and a terminal such as xterm executes as CSI or OSC;
// bidi overrides; or CR, which it performs inside its own buffer so a line can
// overwrite the text before it.
//
// This log is still drawn verbatim, because Ansible's own colour output is its
// legitimate content. Every other place the TUI draws text the guest chose
// (checkout paths and branches, file names, errors that wrap guest output) goes
// through internal/guesttext. Do not write this buffer to the terminal any
// other way (tea.Println, a debug dump) without stripping it first.
func (m *model) setOutput() {
	w := m.viewport.Width()
	if w < 1 {
		w = 80
	}
	out := ""
	if job, ok := m.shownJob(); ok {
		out = job.Output
	}
	m.viewport.SetContent(wrapLog(out, w, ""))
	if m.logWrap != nil {
		m.logWrap.stale = false
	}
	m.viewport.GotoBottom()
}

// forward delegates non-key, non-handled messages (blinks, internal ticks) to
// whichever sub-component the active view owns. The board owns none: its tiles are
// rendered from model state on every frame, not by a stateful sub-component with
// its own message loop — which is exactly what the table it replaced was.
func (m model) forward(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m.view {
	case viewForm:
		cmds := make([]tea.Cmd, len(m.inputs))
		for i := range m.inputs {
			m.inputs[i], cmds[i] = m.inputs[i].Update(msg)
		}
		return m, tea.Batch(cmds...)
	case viewProgress:
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd
	case viewBrowse:
		// Pasted sources are checked asynchronously; their result must follow
		// the same selection/transition path as a keyboard selection.
		return m.updateBrowse(msg)
	case viewDest:
		m.dest, cmd = m.dest.Update(msg)
		return m, cmd
	case viewSecrets:
		m.secretsArea, cmd = m.secretsArea.Update(msg)
		return m, cmd
	case viewProfileForm:
		cmds := make([]tea.Cmd, len(m.profileInputs))
		for i := range m.profileInputs {
			m.profileInputs[i], cmds[i] = m.profileInputs[i].Update(msg)
		}
		return m, tea.Batch(cmds...)
	case viewLanding:
		// The Landing pane owns a stateful sub-component only while the
		// drupal.org publish flow is parked on its issue-number prompt, so
		// that is the only case forwarded — the row list underneath is
		// rendered from model state on every frame, exactly like the board's
		// tiles, and has nothing to deliver to.
		//
		// This is not merely about cursor blink. Pasted text arrives as
		// tea.PasteMsg, NOT as a KeyPressMsg (Bubble Tea v2 enables bracketed
		// paste by default and reports the paste as one message), and
		// bubbles' textinput handles that message itself — but only if it is
		// ever handed one. Until the Landing pane joined this switch, every
		// paste into the issue field was silently dropped on the floor here,
		// while the same paste worked in every other text field in sandbar
		// purely because those views were already listed above.
		if p := m.landing.publish; p != nil && p.stage == publishAskIssue {
			p.issueInput, cmd = p.issueInput.Update(msg)
			return m, cmd
		}
		// The review-range prompt is the pane's other text field, and a range
		// pasted from a terminal's scrollback arrives the same way.
		if ri := m.landing.rangeInput; ri != nil {
			*ri, cmd = ri.Update(msg)
			return m, cmd
		}
		return m, nil
	case viewSnapshotPrompt:
		m.snapshotInput, cmd = m.snapshotInput.Update(msg)
		return m, cmd
	default:
		return m, nil
	}
}

// updateConfirm routes keys while a destructive-action confirmation is
// pending. updateBoard, updateDetail and updateProgress each hand off to it first
// whenever m.confirm != nil, so no view carries its own overlay key-handling.
// Only the bound Confirm key ('y') dispatches the pending run; every other
// key — including a stray repeat of whatever key raised the overlay — is
// swallowed, so an accidental double-tap can never fire the action twice.
func (m model) updateConfirm(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Confirm): // y
		if m.confirm.checking {
			// A freshness check is still in flight (today: the delete guard's
			// re-read). Answering now would be answering a question that is
			// about to change, so the key is swallowed rather than acted on.
			// Bounded by sweepOnceTimeout, so this is never a long wait, and
			// Cancel below stays available throughout.
			return m, nil
		}
		run := m.confirm.run
		// Log the in-flight label so the spinner (raised by beginAction) has a
		// message to sit beside — otherwise a confirmed stop-all/delete would spin
		// against an empty or stale status line.
		if m.confirm.working != "" {
			m.logMsg(m.confirm.working)
		}
		if m.confirm.quits {
			// Routed through quit() like every other exit, rather than setting the
			// flag by hand: the 'y' that ends the program is still a keypress, and
			// would otherwise reopen the idle gate and rebuild every guest connection
			// on its way out. quit() RETURNS tea.Quit, which is exactly the run this
			// confirmation was built with (board.go), so this replaces run with an
			// identical Cmd and picks up the flag on the way. See model.quitting.
			run = m.quit()
		}
		m.confirm = nil
		return m, m.beginAction(run)
	case key.Matches(msg, m.keys.Cancel): // n / esc
		m.confirm = nil
		return m, nil
	}
	return m, nil
}

// confirmView renders the pending confirmation prompt. Shared by boardView,
// progressView and landingView so no screen formats its own overlay text — and
// clipped to ContentWidth like every other line, since a prompt that wrapped
// would cost the screen a row it never budgeted.
func (m model) confirmView() string {
	// A prompt can splice in a checkout path or a branch, which the guest
	// chose. guesttext.Line makes it safe to draw whichever site built it, so a
	// guest cannot author, hide or recolour what a y/n question says.
	prompt := guesttext.Line(m.confirm.prompt)
	if m.confirm.checking {
		// Confirm is held while a freshness check runs, so the overlay must
		// say why rather than looking like a dead key. Cancel still works.
		return m.clipLine(errStyle.Render(prompt + "  checking for recent changes…   [n] cancel"))
	}
	return m.clipLine(errStyle.Render(prompt + "  [y] yes   [n] cancel"))
}

// View renders the active screen. v2 moved the alt-screen toggle from a
// program option (tea.WithAltScreen(), the v1 entrypoint) into this View
// field, so it is set here instead of in cmd/sandbar/main.go.
func (m model) View() tea.View {
	var content string
	switch m.view {
	case viewForm:
		content = m.formView()
	case viewProgress:
		content = m.progressView()
	case viewBrowse:
		content = m.browser.View()
	case viewDest:
		content = m.destView()
	case viewSecrets:
		content = m.secretsView()
	case viewLanding:
		content = m.landingView()
	case viewProfiles:
		content = m.profilesView()
	case viewProfileForm:
		content = m.profileFormView()
	case viewProfileTypePicker:
		content = m.profileTypePickerView()
	case viewSnapshotPrompt:
		content = m.snapshotPromptView()
	case viewHelp:
		content = m.helpView()
	case viewOnboarding:
		content = m.onboardingView()
	default:
		content = m.boardView()
	}
	v := tea.NewView(content)
	v.AltScreen = true
	// Ask the terminal to report focus. The FocusMsg it delivers is what lets a user
	// returning to a long-idle window see live gauges again without pressing a key
	// (see shouldTick — blur is NOT part of the gate). A terminal that does not
	// support focus reporting simply never sends one, and nothing depends on it: the
	// gate is then driven by keypresses alone.
	v.ReportFocus = true
	return v
}
