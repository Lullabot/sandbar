package ui

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lullabot/sandbar/internal/agentprefs"
	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/manage"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Form field indices. The slice order also drives tab/shift+tab focus movement.
const (
	fName = iota
	fHostname
	fUser
	fGitName
	fGitEmail
	fCPUs
	fMemory
	fDisk
	fStartAtBoot // selector, Proxmox profiles only (see fieldHidden)
	fCloneURL
	fCloneForge
	fCloneToken
	fDockerProxyHost
)

// fProfileSelector is a sentinel m.focusIdx value (never a real m.inputs
// index — every real one is >= 0) for the create form's profile selector,
// rendered on its own line above Name. It sits OUTSIDE the ordinary
// input <-> toggle ring: reached from fName by going backward (shift+tab / up)
// and returning to fName going forward (tab / down / enter), rather than
// being spliced into the ring's own wrap points. That is deliberate — the
// ring's existing wrap (last toggle -> fName, see formFocusNext) is exercised
// by TestCreateFormRebuildToggle, and a form freshly opened with 'n' (and a
// real user typing right after) must still land in — and type into — the
// Name field (teatest_test.go's golden-adjacent tests type immediately after
// 'n'), so the selector could not become the new first stop without breaking
// both. Reset mode never uses this value: a reset always targets its own VM's
// already-fixed member, so it has no selector to focus.
const fProfileSelector = -1

// fSourceSelector is a second sentinel focus value, spliced into the same
// backward detour as fProfileSelector: from fName, going backward once lands
// here (the clone-SOURCE selector — "base" or a golden template) and going
// backward again reaches fProfileSelector; going forward from either returns
// toward fName. Reset mode never uses this — a reset always targets its own
// VM's already-fixed base/template, never one the user picks fresh.
const fSourceSelector = -2

var fieldLabels = []string{
	"Name",
	"Hostname",
	"User",
	"Git name",
	"Git email",
	"CPUs",
	"Memory",
	"Disk",
	"Start at boot",
	"Repository URL",
	"Git service",
	"Clone token",
	"Docker proxy host",
}

// fieldInfo is the per-field help shown for the focused field. Forge-specific
// clone-token guidance is selected by cloneTokenHelp below.
var fieldInfo = []string{
	"Required. The VM's name, and the name you'll pass to `sandbar shell`. Letters, digits and '-'; must differ from the base image.",
	"VM hostname inside the guest. Blank → same as the instance name.",
	"Primary VM user. Blank → your host username (a matching user is created in the guest).",
	"Required. git user.name written into the VM's git config.",
	"Required. git user.email written into the VM's git config.",
	"vCPUs for the VM. Blank → half your host's cores (minimum 2).",
	"RAM for the VM, e.g. 8GiB. Blank → 8GiB, or half your host's RAM if that's less.",
	"Disk size for the VM, e.g. 100GiB. Blank → 100GiB.",
	"", // fStartAtBoot: no help; the "< value >" row speaks for itself
	"Optional. HTTPS repository to clone into the VM now. Blank to skip.",
	"Auto detects github.com, *.ghe.com and gitlab.com. For a self-hosted server, choose GitHub or GitLab with space or ←/→.",
	"Optional. Token for a private GitHub repo (blank = public / set up later).\n" +
		"Create a fine-grained token scoped to the repo at:\n" +
		"  https://github.com/settings/personal-access-tokens/new\n" +
		"Recommended permissions (PRs/Issues stay read-only so the agent can't\n" +
		"self-merge to main without human review):\n" +
		"  Actions: Read and write    Contents: Read and write\n" +
		"  Issues: Read    Pull requests: Read    Workflows: Read and write",
	"Optional. Docker registry pull-through proxy host. Blank to skip.",
}

// hostGit seeds a git-identity field from the host git config. The headless
// `sandbar create` path seeds the same way, so both share vm.HostGitConfig as the
// single source of truth (mirroring hostUser/vm.HostUser below).
func hostGit(key string) string { return vm.HostGitConfig(key) }

// hostUser defaults the primary VM user to the host username (Lima creates a
// matching guest user). The headless `sandbar create` path defaults the same way,
// so both share vm.HostUser as the single source of truth.
func hostUser() string { return vm.HostUser() }

// defaultCPUs mirrors the original bash provisioner's default_cpus(): half the
// host's logical CPUs, with a floor of 2. hostCPUs is the core count of the host
// the VM will actually run on — the REMOTE host for a remote provider (sampled
// via Provider.HostResources) — so the suggestion scales to that machine, not the
// laptop driving it. A non-positive hostCPUs (unknown, or local Lima) falls back
// to THIS machine's count.
func defaultCPUs(hostCPUs int) int {
	if hostCPUs <= 0 {
		hostCPUs = runtime.NumCPU()
	}
	if n := hostCPUs / 2; n >= 2 {
		return n
	}
	return 2
}

// memCapBytes is the RAM ceiling a VM defaults to: 8GiB, unless that would take
// more than half the host's RAM.
const memCapBytes = 8 << 30

// defaultMemory is the blank-field RAM default: 8GiB capped at half the host's
// RAM so a small host isn't over-committed (a 16GiB+ host still gets 8GiB).
// hostMem is the total RAM of the host the VM will run on — the REMOTE host for a
// remote provider — so the cap reflects that machine. A non-positive hostMem
// (unknown, or local Lima) falls back to probing THIS machine.
func defaultMemory(hostMem int64) string {
	if hostMem <= 0 {
		hostMem = hostMemBytes()
	}
	return cappedMemoryGiB(hostMem, memCapBytes)
}

// cappedMemoryGiB returns min(capBytes, half of total) rounded to the nearest
// whole GiB as a Lima size string. total <= 0 (unknown) yields the cap; the
// result is floored at 1GiB so a tiny host still gets a usable value.
func cappedMemoryGiB(total, capBytes int64) string {
	limit := capBytes
	if total > 0 {
		if half := total / 2; half < limit {
			limit = half
		}
	}
	const gib = 1 << 30
	g := (limit + gib/2) / gib // round to the nearest GiB
	if g < 1 {
		g = 1
	}
	return strconv.FormatInt(g, 10) + "GiB"
}

// limaHomeDir is where Lima keeps its instance images: $LIMA_HOME if set, else
// ~/.lima. Empty when the home directory can't be resolved.
func limaHomeDir() string {
	if h := strings.TrimSpace(os.Getenv("LIMA_HOME")); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".lima")
}

// limaStorageDir resolves the directory whose filesystem freeDiskBytes and
// totalDiskBytes probe: Lima's home, climbing to the nearest existing
// ancestor — ~/.lima may not exist yet on a fresh host, and the nearest
// existing ancestor is the same filesystem the new VM's disk will land on.
// "" when it cannot be resolved at all (no home directory), which both
// callers turn into their "unknown" zero rather than statting a wrong path.
func limaStorageDir() string {
	dir := limaHomeDir()
	if dir == "" {
		return ""
	}
	for {
		if _, err := os.Stat(dir); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir { // reached the root without an existing dir
			return ""
		}
		dir = parent
	}
}

// freeDiskBytes reports the free space on the volume backing Lima's instance
// store, best-effort (0 = unknown, so callers don't warn).
func freeDiskBytes() int64 {
	dir := limaStorageDir()
	if dir == "" {
		return 0
	}
	return hostDiskFreeBytes(dir)
}

// totalDiskBytes is freeDiskBytes' total-side companion: the TOTAL (not free)
// size of the same volume, resolved via the identical directory climb, so a
// host-disk low-capacity warning (hostwarn.go) can compute a free% for the
// local host without a second, differently-resolved path.
func totalDiskBytes() int64 {
	dir := limaStorageDir()
	if dir == "" {
		return 0
	}
	return hostDiskTotalBytes(dir)
}

// orDefault returns v when it has content, else def — the Go analogue of the
// script's `: "${VAR:=default}"`.
func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// newInputs builds the form's text inputs, seeded from DefaultCreateConfig and
// the host git identity. The clone token is masked.
// hostCPUs / hostMem describe the host the VM will run on (the remote host for a
// remote provider, 0 for local Lima or "not sampled yet"), so the CPU and memory
// suggestions scale to that machine — see defaultCPUs / defaultMemory.
func newInputs(hostCPUs int, hostMem int64, user string) []textinput.Model {
	def := vm.DefaultCreateConfig()
	seeds := []string{
		"",                                  // fName      (required; no default — user must name it)
		"",                                  // fHostname  (defaults to the instance name at submit)
		orDefault(user, hostUser()),         // fUser      (limactl host user; local fallback)
		hostGit("user.name"),                // fGitName
		hostGit("user.email"),               // fGitEmail
		strconv.Itoa(defaultCPUs(hostCPUs)), // fCPUs      (half the host cores, floor 2)
		defaultMemory(hostMem),              // fMemory    (8GiB, capped at half host RAM)
		def.Disk,                            // fDisk
		"",                                  // fStartAtBoot (selector, not text input)
		"",                                  // fCloneURL
		"",                                  // fCloneForge (selector, not text input)
		"",                                  // fCloneToken
		"",                                  // fDockerProxyHost
	}

	inputs := make([]textinput.Model, len(fieldLabels))
	for i := range inputs {
		ti := textinput.New()
		ti.CharLimit = 256
		ti.SetWidth(44)
		ti.SetValue(seeds[i])
		if i == fCloneToken {
			ti.EchoMode = textinput.EchoPassword
		}
		inputs[i] = ti
	}
	return inputs
}

// openForm initialises the create form and focuses the first field, returning
// the cursor-blink command batched with the async tool-set read (see
// kickFormToolsetLoad) — the form must render and accept keys THE INSTANT it
// opens, never stall behind either one.
func (m *model) openForm() tea.Cmd {
	// A NEW VM targets the profile selector's default pick — last-used, else
	// Local (setDefaultFormProfile). Its host sample supplies the cpu/memory/user
	// defaults; its provider seeds the toggles.
	m.setDefaultFormProfile()
	hs := m.formHostSample()
	m.inputs = newInputs(hs.cpus, hs.mem, hs.user)
	m.formCloneForge = "auto"
	m.focusIdx = 0
	m.formErr = nil
	m.hostDiskFree = freeDiskBytes()
	m.resetMode = false // a create form is never in reset mode (even after a reset)
	m.toggleFocus = -1  // openResetForm already did this; create mode now has toggles too
	// The toggles START at initial defaults and are corrected
	// asynchronously (kickFormToolsetLoad) once the shared base's recorded
	// tool-set stamp comes back, via toolsetLoadedMsg (model.go). Reading it
	// HERE, synchronously, used to be a blocking ssh round trip whenever the
	// form's target profile is remote — the whole TUI froze behind a slow or
	// dead host. One frame showing the default before the real stamp lands is a
	// fair price for a form that never blocks the keyboard.
	cfg := vm.DefaultCreateConfig()
	m.toolClaude = cfg.WithClaude
	m.toolCodex = cfg.WithCodex
	m.toolOpenCode = cfg.WithOpenCode
	m.toolPi = cfg.WithPi
	m.agentsEdited = [4]bool{}
	m.formGeneration++
	m.formStartAtBoot = vm.StartAtBootDefault
	m.toolRebuild = false
	m.resetCheckouts, m.resetCheckoutsHidden = nil, 0 // create mode has no preserve rows
	// The clone source always reopens on "base" (formTemplateName == "") — a
	// template picked in a previous form session must never silently carry
	// forward into a new one — and its rows are recomputed for whichever
	// profile setDefaultFormProfile just selected.
	m.formTemplateName = ""
	m.formSourceRows = m.computeFormSourceRows(m.formProvider(), m.formScope)
	m.view = viewForm
	return tea.Batch(m.inputs[0].Focus(), m.kickFormToolsetLoad())
}

// toolsetLoadedMsg carries the SHARED base image's recorded tool-set, read
// off the Update goroutine by formToolsetCmd because the read goes through
// the form's TARGET member's HostFiles — a blocking ssh round trip for a
// remote profile (provision.BaseToolset ultimately calls HostFiles.ReadFile).
// scope is the formScope the read was kicked FOR, so a result that arrives
// after the user has closed the form, switched to reset mode, or cycled the
// profile selector on to a different target can be told apart from one still
// relevant — and ignored (see the handler in model.go's dispatch).
type toolsetLoadedMsg struct {
	generation uint64
	agents     agentprefs.Selection
	err        error
	scope      registry.Scope
	toolset    map[string]bool
	ok         bool
}

// formToolsetCmd reads the shared base image's recorded tool-set stamp
// through hf (via provision.BaseToolset) OFF the Update goroutine. hf and
// baseName are captured by VALUE, exactly like every other tea.Cmd closure in
// this file (submitForm's run closure, refreshCmd's provider/hostFiles) — the
// closure must never read the mutable model, which the Update goroutine can
// go on mutating while this runs.
func formToolsetCmd(scope registry.Scope, hf lima.HostFiles, baseName string) tea.Cmd {
	return func() tea.Msg {
		agents, err := agentprefs.LoadOrMigrate(hf, baseName)
		base, ok := provision.BaseToolset(hf, baseName)
		return toolsetLoadedMsg{scope: scope, toolset: base, ok: ok, agents: agents, err: err}
	}
}

// kickFormToolsetLoad fires the async read of the shared base image's
// recorded tool-set stamp for the form's CURRENT target (m.formScope) — see
// formToolsetCmd. Called from openForm (the initially-selected profile) and
// again from cycleFormProfile every time the user picks a different one, so
// the toggles always converge on the newly-selected profile's own base,
// never a stale read left over from whichever profile was selected before.
// The active member can, in a degenerate fleet, be an error binding with no
// provider; there is then nothing to read, and the toggles simply keep
// whatever they already show (the initial defaults, from openForm).
func (m *model) kickFormToolsetLoad() tea.Cmd {
	m.formGeneration++
	m.agentsLoading = false
	p := m.formProvider()
	if p == nil {
		return nil
	}
	cmd := formToolsetCmd(m.formScope, p.HostFiles(), vm.DefaultCreateConfig().BaseName)
	m.agentsLoading = true
	generation := m.formGeneration
	return func() tea.Msg { msg := cmd().(toolsetLoadedMsg); msg.generation = generation; return msg }
}

// openResetForm initialises the create form in reset mode, pre-filled from the
// target VM's recorded config. The Name is locked to the VM being reset, so focus
// starts on the first editable field (Hostname); the clone token is never in the
// recorded config, so it is left blank to reuse the saved host secret.
func (m *model) openResetForm(scope registry.Scope, name string, cfg vm.CreateConfig) tea.Cmd {
	// A reset targets the VM's OWN member (scope), not the active one — its host
	// sample, provider and bookkeeping all resolve through m.formScope.
	m.formScope = scope
	hs := m.formHostSample()
	m.inputs = newInputs(hs.cpus, hs.mem, hs.user)
	m.formCloneForge = cfg.CloneForge
	m.inputs[fName].SetValue(cfg.Name)
	m.inputs[fHostname].SetValue(cfg.Hostname)
	m.inputs[fUser].SetValue(cfg.User)
	m.inputs[fGitName].SetValue(cfg.GitName)
	m.inputs[fGitEmail].SetValue(cfg.GitEmail)
	m.inputs[fCPUs].SetValue(strconv.Itoa(cfg.CPUs))
	m.inputs[fMemory].SetValue(cfg.Memory)
	m.inputs[fDisk].SetValue(cfg.Disk)
	m.inputs[fDockerProxyHost].SetValue(cfg.DockerProxyHost)
	m.inputs[fCloneURL].SetValue(cfg.CloneURL)

	// The token itself is never in the recorded config, so the field seeds blank.
	// A saved host secret can authenticate a fresh private clone.
	if m.hasStoredToken(scope, cfg.Name, cfg.CloneURL, cfg.CloneForge) {
		m.inputs[fCloneToken].Placeholder = "*** saved — leave blank to keep it"
	}

	m.hostDiskFree = freeDiskBytes()
	m.formStartAtBoot = cfg.StartAtBoot()
	m.resetMode = true
	m.resetUnrecorded = false // the caller sets it after opening, from manage.Recorded
	m.resetName = cfg.Name
	m.resetBaseName = cfg.BaseName
	m.resetCloneURL = cfg.CloneURL
	m.resetCloneForge = cfg.CloneForge
	m.resetWithClaude = cfg.WithClaude
	m.resetWithCodex = cfg.WithCodex
	m.resetWithOpenCode = cfg.WithOpenCode
	m.resetWithPi = cfg.WithPi
	m.resetWithDDEV = cfg.WithDDEV
	m.resetWithGo = cfg.WithGo
	m.resetWithJava = cfg.WithJava
	m.preserveAgents = false
	m.preserveProject = false
	m.preserveHome = false
	// The checkouts to offer come from the host-side registry the sweep fills, not
	// from the guest: the form has to open instantly, and the VM may not even be
	// running yet. See resetpreserve.go.
	m.resetCheckouts, m.resetCheckoutsHidden = resetPreserveCandidates(m.checkouts, scope, cfg.Name, cfg.User, cfg.CloneURL, time.Now())
	orgRel, ok := provision.OrgRelDir(cfg.CloneURL)
	m.projectToggleEnabled = ok // no clone, or no org segment => nothing to preserve
	m.projectToggleLabel = ""
	if ok {
		m.projectToggleLabel = "Preserve ~/" + orgRel
	}
	m.toggleFocus = -1
	m.formErr = nil
	m.view = viewForm
	m.focusIdx = fHostname
	return m.inputs[fHostname].Focus()
}

// hasStoredToken checks the selected forge's key in scopes that apply to this
// repository. GitHub retains its global token convention; GitLab uses a
// directory scope matching the repo's parent or an ancestor.
func (m model) hasStoredToken(scope registry.Scope, name, cloneURL, forge string) bool {
	return manage.SavedCloneToken(m.sec, vm.CreateConfig{Name: name, CloneURL: cloneURL, CloneForge: forge}, scope) != ""
}

// formProfiles returns the ENABLED profiles the create form's selector offers
// to choose among, in the profiles store's stable (insertion) order. A
// disabled profile is never offered here — even though its member can still
// linger in m.members (disableProfile keeps a disabled member around,
// dormant, so the header can still name it) — because it is not a place a new
// VM could ever actually be provisioned.
func (m model) formProfiles() []profiles.Profile {
	var out []profiles.Profile
	for _, p := range m.profileList() {
		if p.Enabled {
			out = append(out, p)
		}
	}
	return out
}

// indexOfProfileID returns the index of the profile with the given id in
// list, or -1 if absent (including id == "", so an unset last-used pointer
// never matches by accident).
func indexOfProfileID(list []profiles.Profile, id string) int {
	if id == "" {
		return -1
	}
	for i, p := range list {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// retargetFormScope points formScope at profile p's live member — the
// provider, host sample and job/registry bookkeeping the rest of the form
// resolves through (formProvider, formHostSample, beginJob) all follow it. A
// profile with no live member (should not happen for anything formProfiles
// offers, but guarded rather than assumed) leaves formScope untouched.
func (m *model) retargetFormScope(p profiles.Profile) {
	if mem, ok := m.memberIndexByProfileIDValue(p.ID); ok {
		m.formScope = mem.scope
	}
}

// setDefaultFormProfile picks the create form's INITIAL profile selection —
// the last-used profile (by id, from the store), falling back to Local, and
// finally to whatever is first in the enabled list — and points formScope at
// it. Called from openForm BEFORE m.inputs exists: it touches formProfileIdx
// and formScope only, never an input field (newInputs, right after, seeds
// cpu/memory/user from the resulting formHostSample — see openForm).
func (m *model) setDefaultFormProfile() {
	list := m.formProfiles()
	if len(list) == 0 {
		// Nothing enabled to select (a degenerate store) — fall back exactly as
		// sandbar did before this field existed.
		m.formProfileIdx = 0
		m.formScope = m.activeScope()
		return
	}
	wantID := ""
	if m.profileStore != nil {
		wantID = m.profileStore.LastUsed()
	}
	idx := indexOfProfileID(list, wantID)
	if idx < 0 {
		// No last-used, or it points at a profile since disabled/deleted: Local.
		idx = indexOfProfileID(list, profiles.LocalProfileID)
	}
	if idx < 0 {
		idx = 0
	}
	m.formProfileIdx = idx
	m.retargetFormScope(list[idx])
}

// cycleFormProfile moves the profile selector by delta (+/-1, wrapping) among
// the enabled profiles, retargets formScope at the newly selected one, and
// re-seeds the cpu/memory/user fields from ITS host sample — so switching
// profiles mid-form immediately shows suggestions scaled to the new host
// rather than stale ones seeded (by newInputs, at open) for the old one. A
// field the user has since typed over loses that edit; the selector is meant
// to be picked before fine-tuning these, exactly as openForm itself seeds them
// fresh every time the form opens.
//
// It also RE-KICKS the async tool-set read (kickFormToolsetLoad) for the
// newly selected profile — a stale in-flight read for whichever profile was
// selected before is ignored by scope once it lands (toolsetLoadedMsg's
// handler in model.go), so switching profiles can never let an old read
// clobber the new selection's toggles. The toggles themselves are left
// exactly as they were until that read comes back — one frame showing the
// PREVIOUS profile's tool-set is a fair price for never blocking on a remote
// read here, which is the same trade openForm itself makes.
func (m *model) cycleFormProfile(delta int) tea.Cmd {
	list := m.formProfiles()
	n := len(list)
	if n == 0 {
		return nil
	}
	m.formProfileIdx = ((m.formProfileIdx+delta)%n + n) % n
	m.retargetFormScope(list[m.formProfileIdx])
	hs := m.formHostSample()
	m.inputs[fCPUs].SetValue(strconv.Itoa(defaultCPUs(hs.cpus)))
	m.inputs[fMemory].SetValue(defaultMemory(hs.mem))
	m.inputs[fUser].SetValue(orDefault(hs.user, hostUser()))
	// The source selector's rows belong to the profile just left; a template
	// from that profile's scope may not even exist under the new one, so reset
	// to "base" and recompute for the newly targeted profile — the same
	// re-seed-on-switch treatment the cpu/memory/user fields just got above.
	m.formTemplateName = ""
	m.formSourceRows = m.computeFormSourceRows(m.formProvider(), m.formScope)
	return m.kickFormToolsetLoad()
}

// templateRow is one row of the create form's source selector: a golden
// template's user-facing name plus the fields the form shows inline — its
// disk size, how long ago it was captured, and whether it predates the
// playbook this binary carries.
type templateRow struct {
	Name      string
	SizeBytes int64
	Age       time.Duration
	Stale     bool
}

// templateNowFn is time.Now, indirected (mirroring hostMemBytesFn and this
// package's other test seams) so a golden test can pin "now" and get a
// reproducible age string (formatAgo) instead of a duration computed against
// the wall clock at the moment the test happened to run.
var templateNowFn = time.Now

// computeFormSourceRows builds the create form's template rows for scope,
// through prov (nil-safe: an error-bound member reports zero-byte sizes
// rather than panicking). Called once when the form opens or the profile
// selector cycles — never on every render — because staleness re-hashes the
// provider's desired base revision, and doing that on every keystroke while
// the form sits open would be wasteful.
func (m model) computeFormSourceRows(prov provider.Provider, scope registry.Scope) []templateRow {
	templates := m.reg.TemplatesInScope(scope)
	if len(templates) == 0 {
		return nil
	}
	rows := make([]templateRow, len(templates))
	for i, t := range templates {
		var size int64
		if prov != nil {
			size = prov.TemplateDiskBytes(vm.TemplateInstanceName(t.Name))
		}
		stale := true
		if prov != nil {
			stale = provider.CheckUpdates(context.Background(), prov, provider.Provenance{Config: t.Config, BaseRevision: t.PlaybookVersion}).Base != provider.UpdateCurrent
		}
		rows[i] = templateRow{Name: t.Name, SizeBytes: size, Age: templateNowFn().Sub(t.CreatedAt), Stale: stale}
	}
	return rows
}

// cycleFormSource moves the source selector by delta (+/-1, wrapping) among
// "base" (always first) plus the cached template rows (formSourceRows) for
// the form's current profile — mirroring cycleFormProfile's own wrap.
func (m *model) cycleFormSource(delta int) {
	names := make([]string, 0, len(m.formSourceRows)+1)
	names = append(names, "") // "" == base
	for _, r := range m.formSourceRows {
		names = append(names, r.Name)
	}
	n := len(names)
	idx := 0
	for i, name := range names {
		if name == m.formTemplateName {
			idx = i
			break
		}
	}
	m.formTemplateName = names[((idx+delta)%n+n)%n]
}

// currentFormSourceRow returns the selected template's cached row, and
// whether one is actually selected ("base" reports false).
func (m model) currentFormSourceRow() (templateRow, bool) {
	if m.formTemplateName == "" {
		return templateRow{}, false
	}
	for _, r := range m.formSourceRows {
		if r.Name == m.formTemplateName {
			return r, true
		}
	}
	return templateRow{}, false
}

// sourceSelectorRow renders the create form's clone-source selector: "base"
// plus every template in scope, with size/age/staleness inline for whichever
// is currently selected — mirroring profileSelectorRow's cycle-hint styling.
func (m model) sourceSelectorRow() string {
	value := "base"
	if row, ok := m.currentFormSourceRow(); ok {
		value = row.Name + " · " + humanizeBytes(strconv.FormatInt(row.SizeBytes, 10)) + " · " + formatAgo(row.Age)
		if row.Stale {
			value += " · [stale]"
		}
	}
	if len(m.formSourceRows) > 0 {
		value = "< " + value + " >"
	}
	ls := labelStyle
	if m.toggleFocus == -1 && m.focusIdx == fSourceSelector {
		ls = focusedLabelStyle
	}
	return ls.Render("Source:") + " " + value
}

// templateSourced reports whether baseName names a golden template's
// reserved Lima instance rather than an ordinary base image. This is the
// NAMING CONVENTION (vm.TemplateInstanceName's namespace), not a registry
// read — which is what lets Reset detect template provenance even after the
// template's own registry record has since been deleted (RemoveTemplateScoped
// is warn-and-allow: a dependent VM can outlive its template, and Reset must
// still route into the "clone from this instance" branch so a truly-missing
// instance fails with task 3's clear "template not found" error rather than
// being silently treated as an ordinary, buildable base image).
// vm.IsTemplateInstanceName owns the convention so this package does not
// duplicate the reserved prefix or its validation rules.
func templateSourced(baseName string) bool {
	return vm.IsTemplateInstanceName(baseName)
}

// confirmDeleteFormSource raises the destructive-confirmation overlay for the
// template currently highlighted in the source selector ('d' there, mirroring
// the board's own delete verb). It is a no-op when "base" is selected
// (nothing to delete) or the targeted profile has no live provider.
func (m model) confirmDeleteFormSource() (tea.Model, tea.Cmd) {
	row, ok := m.currentFormSourceRow()
	if !ok {
		return m, nil
	}
	prov := m.formProvider()
	if prov == nil {
		return m, nil
	}
	scope := m.formScope
	name := row.Name
	inst := vm.TemplateInstanceName(name)
	deps := m.reg.DependentsOfTemplate(scope, name)
	depsText := "none"
	if len(deps) > 0 {
		depsText = strings.Join(deps, ", ")
	}
	m.confirm = &confirmState{
		prompt: fmt.Sprintf("Delete template %q (%s)? %d VM(s) were cloned from it: %s",
			name, humanizeBytes(strconv.FormatInt(row.SizeBytes, 10)), len(deps), depsText),
		run:     deleteTemplateCmd(prov, scope, name, inst),
		working: "deleting template " + name + "…",
	}
	return m, nil
}

// formToggle is one checkbox in the form: a label, its per-field help, and
// get/set closures onto the model field it drives. Both form modes (create
// and reset) build their own list of these and share one focus walk and one
// space/enter handler — see toggles, formFocusNext/Prev, and updateForm's
// toggleFocus guard.
type formToggle struct {
	label string
	help  string // shown as the focused-field help; "" renders nothing (reset mode's toggles)
	get   func(*model) bool
	set   func(*model, bool)

	// locked marks a toggle whose answer is already decided by another toggle:
	// it renders CHECKED regardless of its own state, it is skipped by the focus
	// walk, and its set is never called. Today the only source is the whole-home
	// preserve option, which subsumes every option below it.
	//
	// The underlying model field is deliberately left alone rather than forced to
	// true. A user who turns the whole-home option back off must find their
	// earlier picks where they left them — the display is what changes, not the
	// choice they made.
	locked bool
}

// createToggles is create mode's toggle list: the base-image tool-set
// (default on) and the rebuild intent (default off, wired to the same path
// `sandbar create --rebuild` uses — see submitForm).
//
// "Rebuild base image" is OMITTED while a template is selected as the clone
// source (m.formTemplateName != ""): a template create skips the base image
// entirely (task 3's CreateOptions.TemplateSource branch), so rebuilding it
// would have no effect on the VM about to be created — mirroring the headless
// `sandbar create --template`/`--rebuild` mutual exclusion.
func (m model) createToggles() []formToggle {
	t := []formToggle{
		{
			label: "Install Claude Code",
			help:  "Install the current Claude Code release when this VM is created. Remembers your last submitted choices.",
			get:   func(m *model) bool { return m.toolClaude },
			set:   func(m *model, v bool) { m.toolClaude = v; m.agentsEdited[0] = true },
		},
		{
			label: "Install OpenAI Codex",
			help:  "Install the current Codex release when this VM is created. Remembers your last submitted choices.",
			get:   func(m *model) bool { return m.toolCodex },
			set:   func(m *model, v bool) { m.toolCodex = v; m.agentsEdited[1] = true },
		},
		{
			label: "Install OpenCode",
			help:  "Install the current OpenCode release when this VM is created. Remembers your last submitted choices.",
			get:   func(m *model) bool { return m.toolOpenCode },
			set:   func(m *model, v bool) { m.toolOpenCode = v; m.agentsEdited[2] = true },
		},
		{
			label: "Install Pi",
			help:  "Install the current Pi release when this VM is created. Remembers your last submitted choices.",
			get:   func(m *model) bool { return m.toolPi },
			set:   func(m *model, v bool) { m.toolPi = v; m.agentsEdited[3] = true },
		},
	}
	if m.formTemplateName == "" {
		t = append(t, formToggle{
			label: "Rebuild base image",
			help: "Delete and rebuild the base image from scratch before creating. " +
				"Re-downloads the published image even when the current one is cached.",
			get: func(m *model) bool { return m.toolRebuild },
			set: func(m *model, v bool) { m.toolRebuild = v },
		})
	}
	return t
}

// lockedToggleSuffix marks a row the form is answering on the user's behalf.
//
// It is the same word the locked Name and repo URL fields use (see
// fieldLocked), because it is the same idea, and it is TEXT rather than dimming
// alone on purpose: this UI's rule is that colour is never the only carrier of
// meaning (styles.go), so a row that cannot be operated has to say so in a
// monochrome terminal, in an ANSI-stripped golden, and to a reader who does not
// separate two greys.
//
// It replaced a per-row sentence explaining that the whole-home copy already
// carried this directory. The rows now simply read as checked and locked, which
// is the state itself rather than a paragraph about it; the reason is one row
// up, in the whole-home option's own help.
const lockedToggleSuffix = " (locked)"

// resetToggles is reset mode's toggle list: first which agents the rebuilt VM
// installs, then the preserve options in the order a reset is decided — the one
// option that keeps everything, then the individual things worth keeping (agent
// state, the cloned project when there is one: projectToggleEnabled, and one
// row per git checkout the last sweep found in this VM).
//
// The agent rows lead because that is where the create form puts the same
// four rows, and because they are independent of everything after them. The
// whole-home toggle comes next, above every row whose state it decides, so the
// change it makes to them is seen. The per-checkout rows are last because they
// are the only ones whose COUNT varies between VMs — everything at a fixed
// index stays at a fixed index.
func (m model) resetToggles() []formToggle {
	// Everything below the whole-home row is subsumed by it, so while it is on
	// those rows are shown decided — checked and locked — rather than offering a
	// choice that would change nothing. The rows stay VISIBLE: one that vanished
	// would take the focus ring's meaning with it and leave a user who turns
	// whole-home back off hunting for the picks they had already made.
	subsumed := m.preserveHome
	// Agents install per VM during finalize, so changing them here never touches
	// the shared base. They start from the VM's recorded choices (openResetForm)
	// and, unlike the create form's rows, do not update the remembered global
	// preference: resetting one VM should not change what the next new VM gets.
	t := []formToggle{
		{
			label: "Install Claude Code",
			help:  "Install the current Claude Code release in the rebuilt VM. Starts from this VM's current choice.",
			get:   func(m *model) bool { return m.resetWithClaude },
			set:   func(m *model, v bool) { m.resetWithClaude = v },
		},
		{
			label: "Install OpenAI Codex",
			help:  "Install the current Codex release in the rebuilt VM. Starts from this VM's current choice.",
			get:   func(m *model) bool { return m.resetWithCodex },
			set:   func(m *model, v bool) { m.resetWithCodex = v },
		},
		{
			label: "Install OpenCode",
			help:  "Install the current OpenCode release in the rebuilt VM. Starts from this VM's current choice.",
			get:   func(m *model) bool { return m.resetWithOpenCode },
			set:   func(m *model, v bool) { m.resetWithOpenCode = v },
		},
		{
			label: "Install Pi",
			help:  "Install the current Pi release in the rebuilt VM. Starts from this VM's current choice.",
			get:   func(m *model) bool { return m.resetWithPi },
			set:   func(m *model, v bool) { m.resetWithPi = v },
		},
		{
			label: "Preserve the entire home directory",
			help: "Copies all of ~ out of the VM to this host and back, then re-runs the playbook on top of it. " +
				"This is the option for rebuilding a VM that is working fine, just to pick up playbook changes. " +
				"It includes everything below, and it copies the most data — do NOT use it on a VM you suspect is compromised.",
			get: func(m *model) bool { return m.preserveHome },
			set: func(m *model, v bool) { m.preserveHome = v },
		},
		{
			label:  "Preserve agent settings and files",
			help:   "Keeps settings, credentials, sessions, and history for Claude Code, Codex, OpenCode, and Pi.",
			get:    func(m *model) bool { return m.preserveAgents },
			set:    func(m *model, v bool) { m.preserveAgents = v },
			locked: subsumed,
		},
	}
	if m.projectToggleEnabled {
		t = append(t, formToggle{
			label:  m.projectToggleLabel,
			help:   "Keeps this VM's own checkout, its uncommitted work, and the .env beside it — and skips the re-clone, so a private repo needs no token.",
			get:    func(m *model) bool { return m.preserveProject },
			set:    func(m *model, v bool) { m.preserveProject = v },
			locked: subsumed,
		})
	}
	for i := range m.resetCheckouts {
		t = append(t, formToggle{
			label:  m.resetCheckouts[i].label,
			help:   m.resetCheckouts[i].help,
			get:    func(m *model) bool { return m.resetCheckouts[i].selected },
			set:    func(m *model, v bool) { m.resetCheckouts[i].selected = v },
			locked: subsumed,
		})
	}
	return t
}

// preserveRequested reports whether the reset form is asking for anything at all
// to survive the rebuild — what the copy-to-host warning and the options handed
// to provision.Reset both hang off.
func (m model) preserveRequested() bool {
	if m.preserveHome || m.preserveAgents || (m.preserveProject && m.projectToggleEnabled) {
		return true
	}
	return len(m.selectedPreservePaths()) > 0
}

// selectedPreservePaths is the absolute guest paths of the ticked checkout rows,
// in the order they are listed. The stored path is used, never the displayed
// label: the label is shortened against a GUESS at the guest home, and acting on
// a guess is how a reset would preserve the wrong directory.
func (m model) selectedPreservePaths() []string {
	var out []string
	for _, c := range m.resetCheckouts {
		if c.selected {
			out = append(out, c.path)
		}
	}
	return out
}

// toggles returns the active toggle list for the current form mode.
func (m model) toggles() []formToggle {
	var t []formToggle
	if m.resetMode {
		t = m.resetToggles()
	} else {
		t = m.createToggles()
	}
	return t
}

// fieldHidden reports whether field i is left out of the form entirely: not
// drawn and never focused. Start at boot is a Proxmox setting, so the form
// shows it only when the form's profile is Proxmox; other backends ignore the
// value.
//
// It is one three-way selector rather than two checkboxes because "only if
// running" means nothing when the VM never starts at boot, and a second
// checkbox let the form offer that combination anyway.
func (m model) fieldHidden(i int) bool {
	if i != fStartAtBoot {
		return false
	}
	idx, ok := m.memberIndex(m.formScope)
	return !ok || m.members[idx].profile.Type != profiles.TypeProxmox
}

// drawnFieldsBefore counts the fields drawn above field i, which is i less any
// hidden ones. A negative i (a selector sentinel) is returned as is.
func (m model) drawnFieldsBefore(i int) int {
	n := i
	for j := 0; j < i && j < len(m.inputs); j++ {
		if m.fieldHidden(j) {
			n--
		}
	}
	return n
}

// cycleStartAtBoot steps the start-at-boot selector by step choices.
func (m *model) cycleStartAtBoot(step int) {
	m.formStartAtBoot = cycleChoice(vm.StartAtBootModes, m.formStartAtBoot, vm.StartAtBootDefault, step)
}

// startAtBootLabel is a start-at-boot mode as the form shows it.
func startAtBootLabel(mode string) string {
	switch mode {
	case vm.StartAtBootIfRunning:
		return "If running"
	case vm.StartAtBootNever:
		return "Never"
	}
	return "Always"
}

// cycleChoice steps step places from current through choices, wrapping. A
// current value not in the list (an empty field on a model built without
// openForm) is read as fallback.
func cycleChoice(choices []string, current, fallback string, step int) string {
	i := slices.Index(choices, current)
	if i < 0 {
		i = slices.Index(choices, fallback)
	}
	return choices[((i+step)%len(choices)+len(choices))%len(choices)]
}

// startAtBootKey handles a key pressed while the start-at-boot selector has
// focus, shared by the create and reset forms. Space and right step forward and
// left steps back, as on the Git service row; enter and the other navigation
// keys fall through and move focus. It reports whether it consumed the key,
// which must then reach neither navigation nor the text inputs.
func (m *model) startAtBootKey(msg tea.KeyPressMsg) bool {
	if m.toggleFocus != -1 || m.focusIdx != fStartAtBoot {
		return false
	}
	switch msg.Code {
	case tea.KeySpace, tea.KeyRight:
		m.cycleStartAtBoot(1)
		return true
	case tea.KeyLeft:
		m.cycleStartAtBoot(-1)
		return true
	}
	return false
}

// focusNext / focusPrev move the cursor between fields in create mode,
// wrapping around. Past the last text input they walk into the toggles (see
// createToggles), then wrap back to the first input — mirroring
// resetFocusNext/Prev below, which do the same for reset mode's toggles.
//
// The profile selector (fProfileSelector) is a detour off the FRONT of that
// ring, not spliced into it: going backward from fName reaches it, and going
// forward from it returns to fName. The ring's own wrap (last toggle -> fName)
// is untouched, so it still lands a form freshly opened with 'n' — and a real
// user typing right after — in the Name field. See fProfileSelector's doc.
func (m *model) focusNext() tea.Cmd {
	switch {
	case m.toggleFocus == -1 && m.focusIdx == fProfileSelector:
		m.focusIdx = fSourceSelector
		return nil
	case m.toggleFocus == -1 && m.focusIdx == fSourceSelector:
		m.focusIdx = fName
		return m.inputs[fName].Focus()
	}
	return m.formFocusNext(fName, fDockerProxyHost)
}

func (m *model) focusPrev() tea.Cmd {
	switch {
	case m.toggleFocus == -1 && m.focusIdx == fProfileSelector:
		// Already at the front of the ring; nothing further back.
		return nil
	case m.toggleFocus == -1 && m.focusIdx == fSourceSelector:
		m.focusIdx = fProfileSelector
		return nil
	case m.toggleFocus == -1 && m.focusIdx == fName:
		m.inputs[fName].Blur()
		m.focusIdx = fSourceSelector
		return nil
	default:
		return m.formFocusPrev(fName, fDockerProxyHost)
	}
}

// resetFocusNext advances focus in reset mode: through the editable inputs
// (starting at fHostname), then into the toggles, wrapping back to fHostname.
// The locked Name field is never focused, and toggles() already omits the
// project toggle when disabled (the VM cloned no repo).
func (m *model) resetFocusNext() tea.Cmd {
	return m.formFocusNext(fHostname, fDockerProxyHost)
}

// resetFocusPrev reverses resetFocusNext.
func (m *model) resetFocusPrev() tea.Cmd {
	return m.formFocusPrev(fHostname, fDockerProxyHost)
}

// fieldLocked reports whether field i is displayed but not editable in the
// current mode. Reset mode locks two:
//
//   - Name, because a reset rebuilds THIS VM; typing another name would make it
//     a create wearing a reset's clothes.
//   - The repo URL, because a reset rebuilds this VM's PROJECT. Editing it made
//     one form mean two different things: the preserve toggle is labelled with
//     the org the VM actually has ("Preserve ~/github.com/octocat") while acting
//     on whatever org the edited URL named, so a reset asked to keep a project
//     could discard the old tree, and a reset that intended to switch projects
//     had no way to say what should happen to the old one. The verb is "give me
//     this VM again"; a different repo is a different VM, and `n` makes one.
//
// Create mode locks nothing — every field there is a real choice.
func (m model) fieldLocked(i int) bool {
	return m.resetMode && (i == fName || i == fCloneURL || i == fCloneForge)
}

// nextEditable walks from index `from` in direction step (+1/-1) to the first
// unlocked input inside [firstInput, lastInput], reporting false when the walk
// runs off that range. It is what lets a locked field sit in the middle of the
// ring (the repo URL and Git service, before the token) without
// focus ever landing on it.
func (m model) nextEditable(from, step, firstInput, lastInput int) (int, bool) {
	for i := from + step; i >= firstInput && i <= lastInput; i += step {
		if !m.fieldLocked(i) && !m.fieldHidden(i) {
			return i, true
		}
	}
	return 0, false
}

// formFocusNext/Prev are the shared focus walk behind focusNext/Prev and
// resetFocusNext/Prev: text inputs from firstInput to lastInput, then the
// current mode's toggles (m.toggles(), which already excludes any hidden
// ones), wrapping back to firstInput. Create mode passes fName as firstInput
// (the Name field is editable there); reset mode passes fHostname (the Name
// is locked and never focused). Locked fields inside the range are stepped
// over — see fieldLocked — and so are locked TOGGLES, which is the same idea one
// row further down: see nextOperableToggle.
func (m *model) formFocusNext(firstInput, lastInput int) tea.Cmd {
	switch {
	case m.toggleFocus == -1:
		if next, ok := m.nextEditable(m.focusIdx, 1, firstInput, lastInput); ok {
			m.inputs[m.focusIdx].Blur()
			m.focusIdx = next
			return m.inputs[next].Focus()
		}
		// Past the last input → first operable toggle; blur all text inputs.
		if first, ok := m.nextOperableToggle(-1, 1); ok {
			m.inputs[m.focusIdx].Blur()
			m.toggleFocus = first
			return nil
		}
		// Every toggle is locked (or there are none): wrap straight back round.
		m.inputs[m.focusIdx].Blur()
		m.focusIdx = firstInput
		return m.inputs[firstInput].Focus()
	default:
		if next, ok := m.nextOperableToggle(m.toggleFocus, 1); ok {
			m.toggleFocus = next
			return nil
		}
		// Last operable toggle → wrap around to the first editable input.
		m.toggleFocus = -1
		m.focusIdx = firstInput
		return m.inputs[firstInput].Focus()
	}
}

func (m *model) formFocusPrev(firstInput, lastInput int) tea.Cmd {
	n := len(m.toggles())
	switch {
	case m.toggleFocus >= 0:
		if prev, ok := m.nextOperableToggle(m.toggleFocus, -1); ok {
			m.toggleFocus = prev
			return nil
		}
		// Back up from the first operable toggle to the last input.
		m.toggleFocus = -1
		m.focusIdx = lastInput
		return m.inputs[lastInput].Focus()
	default: // focus is in the inputs
		if prev, ok := m.nextEditable(m.focusIdx, -1, firstInput, lastInput); ok {
			m.inputs[m.focusIdx].Blur()
			m.focusIdx = prev
			return m.inputs[prev].Focus()
		}
		// At the first editable input → wrap up to the last operable toggle.
		if last, ok := m.nextOperableToggle(n, -1); ok {
			m.inputs[m.focusIdx].Blur()
			m.toggleFocus = last
			return nil
		}
		return nil
	}
}

// nextOperableToggle walks from index `from` in direction step (+1/-1) to the
// first toggle the user can actually act on, reporting false when the walk runs
// off the end of the list.
//
// A locked toggle is stepped over rather than focused-but-inert, which is the
// same call the board's command registry makes about a verb that does not apply:
// a row the ring can land on but no key will change is the "advertise it, then
// silently do nothing" pattern this UI is deliberately free of. The row is still
// RENDERED — it is part of the answer the form is giving — it just cannot be
// aimed at.
func (m model) nextOperableToggle(from, step int) (int, bool) {
	toggles := m.toggles()
	for i := from + step; i >= 0 && i < len(toggles); i += step {
		if !toggles[i].locked {
			return i, true
		}
	}
	return 0, false
}

// field returns a trimmed form value, so a field holding only whitespace counts
// as blank for defaulting.
func (m model) field(i int) string { return strings.TrimSpace(m.inputs[i].Value()) }

// buildConfig assembles a CreateConfig from the form fields. Like the original
// bash provisioner, a blank field falls back to its default rather than
// producing an empty-named VM, an empty primary user, or an empty memory/disk
// that Lima would reject. Only the git identity has no default and is required
// (enforced by Validate).
func (m model) buildConfig() (vm.CreateConfig, error) {
	cfg := vm.DefaultCreateConfig()
	cfg.Name = m.field(fName)                              // required; Validate rejects empty
	cfg.Hostname = orDefault(m.field(fHostname), cfg.Name) // hostname defaults to the name
	cfg.User = orDefault(m.field(fUser), hostUser())
	cfg.GitName = m.field(fGitName)
	cfg.GitEmail = m.field(fGitEmail)

	if cpuStr := m.field(fCPUs); cpuStr == "" {
		cfg.CPUs = defaultCPUs(m.formHostSample().cpus)
	} else {
		cpus, err := vm.ParseCPUs(cpuStr)
		if err != nil {
			return cfg, err
		}
		cfg.CPUs = cpus
	}

	cfg.Memory = orDefault(m.field(fMemory), defaultMemory(m.formHostSample().mem))
	cfg.Disk = orDefault(m.field(fDisk), cfg.Disk)
	if lang := strings.TrimSpace(os.Getenv("LANG")); lang != "" {
		cfg.Locale = lang // matches the script's LOCALE="${LANG:-en_US.UTF-8}"
	}
	// Same shape as the locale line above: a host-derived default resolved
	// HERE, at the entrypoint, rather than inside DefaultCreateConfig — which
	// stays free of filesystem I/O because the board calls it per VM. The form
	// has no timezone field, so this is never "explicit"; an undetectable host
	// leaves the Etc/UTC that DefaultCreateConfig already put there.
	if zone, detected := vm.HostTimezone(); detected {
		cfg.Timezone = zone
	}
	cfg.DockerProxyHost = m.field(fDockerProxyHost)
	cfg.CloneURL = m.field(fCloneURL)
	cfg.CloneForge = m.formCloneForge
	cfg.CloneToken = m.field(fCloneToken)
	if err := cfg.SetStartAtBoot(m.formStartAtBoot); err != nil {
		// A model that never went through openForm has no mode yet; that is
		// the default, not an error to show the user.
		_ = cfg.SetStartAtBoot(vm.StartAtBootDefault)
	}
	if m.resetMode {
		// Agents come from the reset form's own rows, which openResetForm seeded
		// from the VM's recorded selection.
		cfg.WithClaude = m.resetWithClaude
		cfg.WithCodex = m.resetWithCodex
		cfg.WithOpenCode = m.resetWithOpenCode
		cfg.WithPi = m.resetWithPi
		// The base tool-set has no rows here, so it REPLAYS the recorded
		// selection. cfg starts life as DefaultCreateConfig(), whose tools are
		// all on; leaving them there would make every reset request the full
		// tool-set, mark the SHARED base stale against its stamp, and re-converge
		// it — installing the very Go/Java the user opted out of, silently, from
		// a form that never mentions them.
		cfg.WithDDEV = m.resetWithDDEV
		cfg.WithGo = m.resetWithGo
		cfg.WithJava = m.resetWithJava
	} else {
		cfg.WithClaude = m.toolClaude
		cfg.WithCodex = m.toolCodex
		cfg.WithOpenCode = m.toolOpenCode
		cfg.WithPi = m.toolPi
		// DDEV, Go and Java ship in the published base image, so the create
		// form neither asks about them nor overrides DefaultCreateConfig's
		// all-on values.
		// A template selected as the clone source overrides BaseName to the
		// template's own reserved instance name (registry.Template's doc
		// comment): submitForm reads it back off cfg.BaseName to build
		// CreateOptions.TemplateSource, so the two can never disagree about
		// which instance this create actually clones from. Re-validated here
		// (not just trusted from formSourceRows) so a template deleted out from
		// under an already-open form fails with a clear error instead of
		// silently falling back to the base image.
		if m.formTemplateName != "" {
			t, ok := m.reg.TemplateInScope(m.formTemplateName, m.formScope)
			if !ok {
				return cfg, fmt.Errorf("template %q no longer exists", m.formTemplateName)
			}
			cfg.BaseName = t.Config.BaseName
		}
	}
	return cfg, nil
}

// parseLimaSize parses a Lima-style size string ("20GiB", "512MiB", "2TiB") into
// bytes using binary (1024) units, matching Lima's sizing. A bare number is
// treated as bytes. It returns false when the value is empty or unparseable, so
// callers can decide whether an unrecognisable size is an error.
func parseLimaSize(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	// Split the leading number (digits/decimal point) from the trailing unit.
	i := 0
	for i < len(s) && (s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	num, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || num < 0 {
		return 0, false
	}
	var mult float64
	switch strings.ToLower(strings.TrimSpace(s[i:])) {
	case "", "b":
		mult = 1
	case "k", "kib", "kb":
		mult = 1 << 10
	case "m", "mib", "mb":
		mult = 1 << 20
	case "g", "gib", "gb":
		mult = 1 << 30
	case "t", "tib", "tb":
		mult = 1 << 40
	case "p", "pib", "pb":
		mult = 1 << 50
	default:
		return 0, false
	}
	return int64(num * mult), true
}

// diskOverflowWarning returns a warning string when the disk the user asked for
// is larger than the free space sampled on the Lima volume, else "". qcow2 disks
// are sparse so this is advisory (the build still proceeds) — it flags that the
// disk can't actually grow to its requested size. Empty when free space is
// unknown (unprobed host) so we don't cry wolf.
func (m model) diskOverflowWarning() string {
	if m.hostDiskFree <= 0 {
		return ""
	}
	want, ok := parseLimaSize(m.field(fDisk))
	if !ok || want <= m.hostDiskFree {
		return ""
	}
	free := humanizeBytes(strconv.FormatInt(m.hostDiskFree, 10))
	return fmt.Sprintf("Warning: disk %s exceeds the %s free on the Lima volume; the VM may fail to grow to its full size.", m.field(fDisk), free)
}

// submitForm validates the form; on failure it keeps the form and surfaces the
// error, on success it switches to the streaming progress view and fires create
// (or, in reset mode, the reset).
func (m model) submitForm() (tea.Model, tea.Cmd) {
	cfg, err := m.buildConfig()
	if err != nil {
		m.formErr = err
		return m, nil
	}
	if m.resetMode {
		return m.submitReset(cfg)
	}
	if err := cfg.Validate(); err != nil {
		m.formErr = err
		return m, nil
	}
	// Resolve the provider NOW and capture it by value: the run closure executes
	// on beginStream's goroutine, so it must not read m.members (which the Update
	// goroutine mutates). The provider itself is immutable for the session.
	prov := m.formProvider()
	if prov == nil {
		m.formErr = fmt.Errorf("this connection profile is not available")
		return m, nil
	}
	// Ask the BACKEND about the name before anything is started, for the same
	// reason checkNotBusy sits here: this is the last moment the name is still an
	// editable field rather than a running job. A name the backend refuses used
	// to be found out at clone time — far enough in that the VM already had a
	// tile, which then stayed red for the rest of the session while the cleanup
	// delete failed in its own turn against an instance that never existed.
	// cfg.Validate cannot make this check: the rule belongs to whichever backend
	// the selected profile points at, and the backends disagree (see
	// provider.Provider.ValidateName).
	if err := prov.ValidateName(cfg.Name); err != nil {
		m.formErr = err
		return m, nil
	}
	if err := m.checkNotBusy(cfg.Name); err != nil {
		m.formErr = err
		return m, nil
	}
	if m.agentsLoading {
		m.formErr = fmt.Errorf("loading saved agent selections; submit again when ready")
		return m, nil
	}
	m.formErr = nil
	// toolRebuild carries the "Rebuild base image" toggle's intent through to
	// the same code path `sandbar create --rebuild` uses: the rebuild happens
	// under the base lock inside CreateVMWithOptions, not as a pre-lock delete
	// here (see provision.CreateOptions.Rebuild).
	opts := provision.CreateOptions{Rebuild: m.toolRebuild}
	if m.formTemplateName != "" {
		// A template create skips the base image entirely (task 3's
		// prepareBaseAndClone branch) — Rebuild has no meaning there (the
		// toggle is hidden while a template is selected; see createToggles),
		// so the request carries only the clone source. buildConfig already
		// set cfg.BaseName to this same instance name, from the same
		// TemplateInScope lookup, so the two cannot disagree about it.
		opts = provision.CreateOptions{TemplateSource: cfg.BaseName}
	}
	run := func(ctx context.Context, c vm.CreateConfig, out io.Writer) error {
		if _, err := agentprefs.LoadOrMigrate(prov.HostFiles(), c.BaseName); err != nil {
			return err
		}
		if err := agentprefs.Save(agentprefs.FromConfig(c)); err != nil {
			return err
		}
		// Concurrent builds share one hold; the reset path takes its own inside
		// manage.Reset.
		defer manage.StayAwake("Creating " + c.Name)()
		return prov.Create(ctx, c, opts, out)
	}
	cmd := m.beginProvision("Creating "+cfg.Name, run, cfg)
	return m, cmd
}

// checkNotBusy refuses a create/reset for a VM that already has a run in flight.
//
// It lives HERE, beside the form's other validation, rather than only deeper in
// beginJob, because this is the only place the user can still act on it: the name
// they typed is on screen and editable. vm.CreateConfig.Validate cannot make this
// check — it is a pure value validation and knows nothing about the job registry —
// which is exactly how typing the name of a VM that was already building used to
// sail through, whereupon beginStream refused the second run and the second form's
// config was stamped onto the FIRST one's build: wrong cpus, wrong memory, wrong
// clone URL, wrong token, recorded as managed when that build succeeded, and
// rebuilt from the wrong config by any later Reset.
func (m model) checkNotBusy(name string) error {
	if !m.jobs.isRunning(m.formScope, name) {
		return nil
	}
	return fmt.Errorf("%s already has a run in flight — wait for it to finish, or cancel it from its log (l)", name)
}

// resetConfig overrides everything a reset does not let the form decide: the
// VM's name, its base image, and its repo. All three come from the locked
// target captured in openResetForm rather than from the inputs — the name and
// URL fields are rendered but unfocusable (fieldLocked), and reading them back
// here would leave a second copy of the truth able to drift from the one the
// preserve toggle was labelled from.
func (m model) resetConfig(cfg vm.CreateConfig) vm.CreateConfig {
	cfg.Name = m.resetName
	cfg.BaseName = m.resetBaseName
	cfg.CloneURL = m.resetCloneURL
	cfg.CloneForge = m.resetCloneForge
	return cfg
}

// submitReset validates a reset-mode form and dispatches provision.Reset. The
// Name, base image and repo come from the locked targets (not the editable
// fields — see resetConfig), and the disk must be at least the base floor: the
// base image is built at BaseDiskFloor and a clone's qcow2 disk can grow but
// not shrink.
func (m model) submitReset(cfg vm.CreateConfig) (tea.Model, tea.Cmd) {
	cfg = m.resetConfig(cfg)
	cloneCfg := manage.ResolveCloneToken(m.sec, cfg, m.formScope)
	// Deliberately NOT name-checked the way submitForm is. A reset's name is the
	// locked target's, not something the form can edit (see resetConfig), so a
	// rule the name failed would be an error with no field to fix it in — and it
	// would refuse the reset of a VM the backend itself was happy to create, e.g.
	// an underscore-bearing Lima instance made before any of this existed.
	if err := cloneCfg.Validate(); err != nil {
		// Validate now enforces the base-disk floor for every entrypoint (a clone
		// cannot shrink below it), so the reset path no longer needs its own check.
		m.formErr = err
		return m, nil
	}
	// A reset of a VM a copy is still streaming into would delete the copy's target
	// out from under it; a reset of a VM that is already building is the same
	// double-run the create path refuses.
	if err := m.checkNotBusy(cfg.Name); err != nil {
		m.formErr = err
		return m, nil
	}
	m.formErr = nil
	// A whole-home preserve is sent ALONE rather than alongside the individual
	// toggles it subsumes. The staging layer would short-circuit them anyway, but
	// a request that says exactly what it means is what shows up in a log, and in
	// the next person's reading of it.
	opts := provision.ResetOptions{PreserveHome: m.preserveHome}
	if !m.preserveHome {
		opts.PreserveAgents = m.preserveAgents
		opts.PreserveProject = m.preserveProject && m.projectToggleEnabled
		opts.PreservePaths = m.selectedPreservePaths()
	}
	if err := manage.RefuseUnrecordedPreserve(cfg.Name, !m.resetUnrecorded, opts); err != nil {
		m.formErr = err
		return m, nil
	}
	// A VM whose registry entry carries golden-template provenance
	// (registry.AddScopedWithTemplate — the create form's source selector, or
	// `sandbar create --template`) must have its Reset re-clone from that
	// template, not be treated as an ordinary base image to build/converge —
	// this is what routes Reset into the same skip-base clone branch a
	// template create takes (task 3's ResetOptions.TemplateSource; Reset only
	// inspects it for emptiness, the actual clone source stays cfg.BaseName
	// either way, which is already the template's own instance name — see
	// RecreateBase/openResetForm). templateSourced is kept as a defensive
	// fallback for an entry that predates AddScopedWithTemplate (recorded
	// provenance-free by an older binary) but whose BaseName is still, by the
	// naming convention alone, unmistakably a template instance.
	if tname, ok := m.reg.TemplateSourceInScope(cfg.Name, m.formScope); (ok && tname != "") || templateSourced(cfg.BaseName) {
		opts.TemplateSource = cfg.BaseName
	}
	// Capture the provider by value (see submitForm): the run closure runs on
	// beginStream's goroutine and must not read the mutable m.members slice.
	prov := m.formProvider()
	editors, scope := m.editors, m.formScope
	// The profile goes into the backup's manifest, so that if this reset fails
	// after deleting the VM, `sandbar reset --from-backup` can find where to
	// rebuild it without being told.
	if mem, ok := m.memberByScope(m.formScope); ok {
		opts.Profile = provision.ProfileRef{ID: mem.profile.ID, Name: mem.profile.Name}
	}
	provenancer, _ := prov.(provider.Provenancer)
	run := func(ctx context.Context, c vm.CreateConfig, out io.Writer) error {
		if _, err := agentprefs.LoadOrMigrate(prov.HostFiles(), c.BaseName); err != nil {
			return err
		}
		defer editors.hold(scope, c.Name)()
		// manage.Reset, as `sandbar reset` does: a reset that loses its SSH
		// connection (a locked workstation's agent, a dropped network) waits for
		// it and finishes instead of failing with the VM already deleted.
		return manage.Reset(ctx, prov, cloneCfg, opts, out, provenancer)
	}
	// beginReset, not beginProvision: a reset DELETES its VM and clones it back, so
	// its VM legitimately vanishes from `limactl list` mid-run. The registry has to
	// know, or its disappeared-VM reaper would cancel the reset the moment it did
	// the deletion it exists to do.
	return m, m.beginReset("Resetting "+cfg.Name, run, cfg)
}

// updateForm handles keys while the create form is active.
func (m model) updateForm(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// A pending template-delete confirmation (raised from the source selector,
	// see confirmDeleteFormSource) owns the keyboard first, exactly like the
	// board and the progress screen.
	if m.confirm != nil {
		return m.updateConfirm(msg)
	}
	// Note: 'q' is a text character here, so only ctrl+c (handled globally) quits.
	// Only esc (not the shared Back binding) leaves the form: Back also matches
	// backspace, which here must edit the focused field, not navigate away.
	switch {
	case msg.Code == tea.KeyEsc:
		m.view = viewBoard
		m.resetMode = false // a later create form must not inherit reset state
		return m, nil
	case key.Matches(msg, m.keys.Submit): // ctrl+s — submit from any field
		return m.submitForm()
	}

	// Reset mode locks the Name field and adds the preserve toggles after the
	// inputs, so it navigates differently; create mode keeps its existing flow.
	if m.resetMode {
		return m.updateResetForm(msg)
	}

	// On a focused toggle, space/enter flips it rather than navigating, and the
	// key must NOT reach the text inputs below — mirrors updateResetForm.
	if m.toggleFocus >= 0 && (msg.Code == tea.KeySpace || msg.Code == tea.KeyEnter) {
		if t := m.toggles()[m.toggleFocus]; !t.locked {
			t.set(&m, !t.get(&m))
		}
		return m, nil
	}
	if m.startAtBootKey(msg) {
		return m, nil
	}

	// On the focused profile selector, left/right cycles the enabled profile
	// list rather than navigating between fields — the selector's own analogue
	// of the toggle carve-out just above. Up/Down/Tab still move focus away
	// from it as usual (handled by the switch below).
	if m.toggleFocus == -1 && m.focusIdx == fProfileSelector {
		switch msg.Code {
		case tea.KeyLeft:
			return m, m.cycleFormProfile(-1)
		case tea.KeyRight:
			return m, m.cycleFormProfile(1)
		}
	}

	// On the focused source selector, left/right cycles between "base" and
	// every template in scope (the same carve-out as the profile selector
	// above), and 'd' raises the delete-confirmation for whichever template is
	// currently highlighted — mirroring the board's own delete verb, since a
	// template has no tile of its own to hang one on.
	if m.toggleFocus == -1 && m.focusIdx == fSourceSelector {
		switch {
		case msg.Code == tea.KeyLeft:
			m.cycleFormSource(-1)
			return m, nil
		case msg.Code == tea.KeyRight:
			m.cycleFormSource(1)
			return m, nil
		case msg.Text == "d":
			return m.confirmDeleteFormSource()
		}
	}
	if m.toggleFocus == -1 && m.focusIdx == fCloneForge {
		switch msg.Code {
		case tea.KeySpace, tea.KeyRight:
			m.cycleCloneForge(1)
			return m, nil
		case tea.KeyLeft:
			m.cycleCloneForge(-1)
			return m, nil
		}
	}

	switch {
	case key.Matches(msg, m.keys.ShiftTab), key.Matches(msg, m.keys.Up):
		return m, m.focusPrev()
	// Down/Tab/enter all advance to the next field; enter no longer creates.
	case key.Matches(msg, m.keys.Down), key.Matches(msg, m.keys.Tab):
		return m, m.focusNext()
	}

	// Only forward edits while a text input is focused (toggles and the
	// profile/source, Git service and start-at-boot selectors aren't inputs).
	if m.toggleFocus != -1 || m.focusIdx == fProfileSelector || m.focusIdx == fSourceSelector || m.focusIdx == fCloneForge || m.focusIdx == fStartAtBoot {
		return m, nil
	}

	cmds := make([]tea.Cmd, len(m.inputs))
	for i := range m.inputs {
		m.inputs[i], cmds[i] = m.inputs[i].Update(msg)
	}
	return m, tea.Batch(cmds...)
}

func (m *model) cycleCloneForge(step int) {
	choices := []string{"auto", "github", "gitlab"}
	for i, choice := range choices {
		if m.formCloneForge == choice || (m.formCloneForge == "" && choice == "auto") {
			m.formCloneForge = choices[(i+step+len(choices))%len(choices)]
			return
		}
	}
	m.formCloneForge = "auto"
}

func (m model) cloneForgeDisplay() string {
	selection := m.formCloneForge
	if selection == "" {
		selection = "auto"
	}
	if selection != "auto" {
		return forgeLabel(selection)
	}
	if inferred, err := vm.ResolveCloneForge(m.inputs[fCloneURL].Value(), selection); err == nil && inferred != "" {
		return "Auto (" + forgeLabel(inferred) + ")"
	}
	return "Auto"
}

func forgeLabel(forge string) string {
	switch forge {
	case "github":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	}
	return forge
}

func (m model) cloneTokenHelp() string {
	forge, _ := vm.ResolveCloneForge(m.inputs[fCloneURL].Value(), m.formCloneForge)
	resetAdvice := ""
	if m.resetMode && m.hasStoredToken(m.formScope, m.resetName, m.resetCloneURL, m.resetCloneForge) {
		resetAdvice = "Leave blank to reuse the saved token for cloning. Enter a token to replace it after a successful reset. "
	}
	switch forge {
	case "gitlab":
		return resetAdvice + "GitLab: create a fine-grained personal access token in your profile's Access → Personal access tokens, scoped to the project/group. Grant Code Download for clone/pull; add Code Push for push. Saved as scoped GITLAB_TOKEN."
	case "github":
		// An enterprise account lives on its own host, so its tokens are created there.
		help := fieldInfo[fCloneToken]
		if u, err := url.Parse(m.inputs[fCloneURL].Value()); err == nil && u.Hostname() != "" {
			help = strings.Replace(help, "https://github.com/", "https://"+strings.ToLower(u.Hostname())+"/", 1)
		}
		return resetAdvice + help
	default:
		return resetAdvice + "Optional clone token. Auto detects github.com, *.ghe.com and gitlab.com; for a self-hosted server, select GitHub or GitLab above before entering a token."
	}
}

// updateResetForm handles keys for the reset-mode form: navigation skips the
// locked Name and extends into the preserve toggles, and space/enter on a
// focused toggle flips it instead of moving focus.
func (m model) updateResetForm(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// On a focused toggle, space/enter flips its bool rather than navigating. A
	// locked one (see formToggle.locked) is skipped by the focus walk and so is
	// not reachable here; the guard is what keeps that true if it ever becomes
	// reachable by another route.
	if m.toggleFocus >= 0 && (msg.Code == tea.KeySpace || msg.Code == tea.KeyEnter) {
		if t := m.toggles()[m.toggleFocus]; !t.locked {
			t.set(&m, !t.get(&m))
		}
		return m, nil
	}
	if m.startAtBootKey(msg) {
		return m, nil
	}

	switch {
	case key.Matches(msg, m.keys.ShiftTab), key.Matches(msg, m.keys.Up):
		return m, m.resetFocusPrev()
	case key.Matches(msg, m.keys.Down), key.Matches(msg, m.keys.Tab):
		return m, m.resetFocusNext()
	}

	// Only forward edits while a text input is focused (toggles and the
	// start-at-boot selector aren't inputs).
	if m.toggleFocus == -1 && m.focusIdx != fStartAtBoot {
		cmds := make([]tea.Cmd, len(m.inputs))
		for i := range m.inputs {
			m.inputs[i], cmds[i] = m.inputs[i].Update(msg)
		}
		return m, tea.Batch(cmds...)
	}
	return m, nil
}

// toggleRow renders one form toggle: a checkbox glyph and the label,
// highlighted when focused. It uses inline styles rather than
// labelStyle/focusedLabelStyle, whose fixed width would wrap these longer
// lines. A toggle that can never apply is not rendered at all (the project row
// on a VM that cloned nothing); locked is a different thing — the row applies,
// the answer is just already decided elsewhere.
//
// A locked row renders CHECKED whatever its own state says, because that is the
// truth of what the reset will do: the whole-home copy is taking that directory
// whether or not its row was ever ticked. It is dimmer than an ordinary row AND
// carries lockedToggleSuffix, since colour alone is never allowed to be the
// carrier (styles.go).
func toggleRow(label string, on, focused, locked bool) string {
	box := "[ ]"
	if on || locked {
		box = "[x]"
	}
	line := box + " " + label
	switch {
	case locked:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(line + lockedToggleSuffix)
	case focused:
		return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63")).Render(line)
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Render(line)
}

// profileSelectorRow renders the create form's profile selector: the
// currently selected ENABLED profile's name, bracketed with cycle hints when
// there is more than one to choose from, and highlighted like a focused label
// when the selector itself has focus. formProfiles/formProfileIdx being empty
// (a degenerate store with nothing enabled) renders an explanatory value
// rather than indexing out of range.
func (m model) profileSelectorRow() string {
	list := m.formProfiles()
	value := "(no enabled profiles)"
	if len(list) > 0 {
		i := m.formProfileIdx
		if i < 0 || i >= len(list) {
			i = 0
		}
		value = list[i].Name
		if len(list) > 1 {
			value = "< " + value + " >"
		}
	}
	ls := labelStyle
	if m.toggleFocus == -1 && m.focusIdx == fProfileSelector {
		ls = focusedLabelStyle
	}
	return ls.Render("Profile:") + " " + value
}

// lockedFieldValue renders a locked field's value, saying so in words when
// there is none — an empty line beside a label reads as "sandbar lost this", where
// a VM that simply cloned no repo has nothing to show and never will.
func lockedFieldValue(v string) string {
	if strings.TrimSpace(v) == "" {
		return "(none)"
	}
	return v
}

// formHelp returns the bindings shown in the create/reset form's help bar.
// 'q' is a text character in the form, so Quit is intentionally omitted (only
// ctrl+c quits). Up/Down/enter move between fields; ctrl+s creates.
func (m model) formHelp() []key.Binding {
	if m.confirm != nil {
		return []key.Binding{m.keys.Confirm, m.keys.Cancel}
	}
	submit := m.keys.Submit
	if m.resetMode {
		submit.SetHelp(submit.Help().Key, "reset")
	}
	return []key.Binding{m.keys.Up, m.keys.Down, submit, m.keys.Back}
}

// formView renders the labelled inputs, validation error, and help. In reset mode
// the Name is shown as a locked line and two preserve toggles follow the inputs.
func (m model) formView() string {
	cw := m.layout.ContentWidth
	var b strings.Builder
	title := "New VM"
	if m.resetMode {
		title = "Reset VM"
	}
	b.WriteString(titleStyle.Render(title))
	b.WriteString("\n\n")
	header := b.String()
	b.Reset()

	// The profile selector: which connection profile's provider/scope this
	// create targets. The source selector follows it: "base" or a golden
	// template to clone from instead. Reset mode has neither — a reset always
	// targets its own VM's already-fixed member and base/template, never a
	// place the user picks fresh.
	if !m.resetMode {
		b.WriteString(m.profileSelectorRow() + "\n")
		b.WriteString(m.sourceSelectorRow() + "\n")
	}

	for i := range m.inputs {
		if m.fieldHidden(i) {
			continue
		}
		if i == fStartAtBoot {
			label := labelStyle
			if m.toggleFocus == -1 && m.focusIdx == fStartAtBoot {
				label = focusedLabelStyle
			}
			b.WriteString(label.Render(fieldLabels[i]+":") + " < " + startAtBootLabel(m.formStartAtBoot) + " >\n")
			continue
		}
		if i == fCloneForge {
			label := labelStyle
			if m.toggleFocus == -1 && m.focusIdx == fCloneForge {
				label = focusedLabelStyle
			}
			value := m.cloneForgeDisplay()
			if m.resetMode {
				value += " (locked)"
			} else {
				value = "< " + value + " >"
			}
			b.WriteString(label.Render(fieldLabels[i]+":") + " " + value + "\n")
			continue
		}
		// A locked field (reset mode's Name and repo URL — see fieldLocked) is
		// still SHOWN, as a static dimmed line rather than an editable box: it is
		// what identifies the VM being rebuilt, and hiding it would leave the
		// preserve toggle below referring to a repo the form never names.
		if m.fieldLocked(i) {
			b.WriteString(statusStyle.Render(fieldLabels[i]+": "+lockedFieldValue(m.inputs[i].Value())+" (locked)") + "\n")
			continue
		}
		ls := labelStyle
		// A toggle being focused blurs every text input, in both modes now that
		// create mode has toggles too.
		focused := m.toggleFocus == -1 && i == m.focusIdx
		if focused {
			ls = focusedLabelStyle
		}
		b.WriteString(ls.Render(fieldLabels[i]+":") + " " + m.inputs[i].View() + "\n")
	}

	// The mode's toggles (preserve* in reset mode, tool-set + rebuild in create
	// mode) and reset mode's compromise warning.
	toggles := m.toggles()
	if len(toggles) > 0 {
		b.WriteString("\n")
		for i, t := range toggles {
			b.WriteString(toggleRow(t.label, t.get(&m), m.toggleFocus == i, t.locked) + "\n")
		}
	}
	rows := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	b.Reset()
	if m.resetMode {
		if m.resetCheckoutsHidden > 0 {
			b.WriteString("\n" + fieldInfoStyle.Width(cw-2).Render(fmt.Sprintf(
				"%d more checkout(s) in this VM are not listed. Preserve the entire home directory to keep them all.", m.resetCheckoutsHidden)) + "\n")
		}
		if m.preserveRequested() {
			b.WriteString("\n" + errStyle.Width(cw).Render("Preserving copies data — agent settings and credentials, project tokens, working trees — out of the VM to your host. Do NOT preserve if you suspect this VM is compromised.") + "\n")
		}
		b.WriteString("\n" + fieldInfoStyle.Width(cw-2).Render("Disk can only grow from the base floor (min "+vm.BaseDiskFloor+").") + "\n")
	}

	// Help for the focused field (where to get a GitHub token, what defaults
	// apply, which fields are required) or, when a toggle is focused, that
	// toggle's own help — the tool toggles' base-wide-effect warning in create
	// mode, and in reset mode what each preserve option actually copies and how
	// stale the sweep that found it is.
	switch {
	case m.toggleFocus >= 0 && m.toggleFocus < len(toggles) && toggles[m.toggleFocus].help != "":
		b.WriteString("\n" + fieldInfoStyle.Width(cw-2).Render(toggles[m.toggleFocus].help) + "\n")
	case m.toggleFocus == -1 && m.focusIdx == fProfileSelector:
		b.WriteString("\n" + fieldInfoStyle.Width(cw-2).Render("←/→ to pick which connection profile creates this VM. The CPU/memory/user suggestions below scale to that profile's host.") + "\n")
	case m.toggleFocus == -1 && m.focusIdx == fSourceSelector:
		help := "←/→ to pick a clone source: the shared base image, or a saved golden template. " +
			"Choosing a template skips the base entirely and hides the rebuild toggle below."
		if _, ok := m.currentFormSourceRow(); ok {
			help += " Press d to delete the highlighted template."
		}
		b.WriteString("\n" + fieldInfoStyle.Width(cw-2).Render(help) + "\n")
	case m.toggleFocus == -1 && m.focusIdx >= 0 && m.focusIdx < len(fieldInfo) && (fieldInfo[m.focusIdx] != "" || m.focusIdx == fCloneToken):
		// cw-2 accounts for fieldInfoStyle's left border + left padding, so the
		// wrapped help still fits inside the content column.
		info := fieldInfo[m.focusIdx]
		if m.focusIdx == fCloneToken {
			info = m.cloneTokenHelp()
		}
		b.WriteString("\n" + fieldInfoStyle.Width(cw-2).Render(info) + "\n")
	}

	footer := m.footerView(m.formHelp())
	if m.confirm != nil {
		footer = m.confirmView() + "\n" + footer
	}
	if w := m.diskOverflowWarning(); w != "" {
		footer = warnStyle.Width(cw).Render(w) + "\n" + footer
	}
	if m.formErr != nil {
		footer = errStyle.Width(cw).Render("Error: "+m.formErr.Error()) + "\n" + footer
	}
	help := strings.TrimSpace(b.String())
	helpLines := strings.Split(help, "\n")
	helpBudget := max(0, min(8, m.layout.ContentHeight-lipgloss.Height(header)-lipgloss.Height(footer)-5))
	if len(helpLines) > helpBudget {
		helpLines = helpLines[:helpBudget]
	}
	help = strings.Join(helpLines, "\n")
	budget := max(1, m.layout.ContentHeight-lipgloss.Height(header)-lipgloss.Height(footer)-lipgloss.Height(help)-2)
	if len(rows) > budget {
		// Rows are counted as drawn, so a hidden field before the focus does
		// not push the window one line too far.
		focusLine := m.drawnFieldsBefore(m.focusIdx)
		if !m.resetMode {
			focusLine += 2 // profile and source selector rows precede the inputs
		}
		if m.toggleFocus >= 0 {
			focusLine = 1 + m.drawnFieldsBefore(len(m.inputs)) + m.toggleFocus
			if !m.resetMode {
				focusLine += 2
			}
		}
		start := max(0, min(focusLine-budget/2, len(rows)-budget))
		rows = rows[start : start+budget]
	}
	return appStyle.Render(header + strings.Join(rows, "\n") + "\n" + help + "\n" + footer)
}
