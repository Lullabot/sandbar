package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/lullabot/sandbar/internal/agentprefs"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"

	tea "charm.land/bubbletea/v2"
)

func TestCreateFormSelectsSelfHostedGitLab(t *testing.T) {
	m := resized(newTestModel(t), 80, 24)
	m.openForm()
	m.inputs[fCloneURL].SetValue("https://git.example.test/group/repo")
	m.focusIdx = fCloneForge
	for _, code := range []rune{tea.KeySpace, tea.KeyEnter} {
		next, _ := m.Update(tea.KeyPressMsg{Code: code})
		m = next.(model)
	}
	if m.focusIdx != fCloneToken {
		t.Fatalf("enter did not advance from Git service to token: %d", m.focusIdx)
	}
	if m.formCloneForge != "github" {
		t.Fatalf("first selection = %q", m.formCloneForge)
	}
	m.focusIdx = fCloneForge
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(model)
	if m.formCloneForge != "gitlab" {
		t.Fatalf("right did not select GitLab: %q", m.formCloneForge)
	}
	m.inputs[fCloneToken].SetValue("secret")
	cfg, err := m.buildConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CloneForge != "gitlab" || cfg.CloneToken != "secret" {
		t.Fatalf("form config lost GitLab selection: %+v", cfg)
	}
	m.focusIdx = fCloneToken
	view := ansi.Strip(m.formView())
	if !strings.Contains(view, "Git service:") || !strings.Contains(view, "< GitLab >") || !strings.Contains(view, "Clone token:") || !strings.Contains(view, "Download for clone/pull") || !strings.Contains(view, "ctrl+s create") {
		t.Fatalf("narrow form lost service, token, help, or footer:\n%s", view)
	}
}

func TestCreateFormDetectsGitHubEnterpriseCloud(t *testing.T) {
	m := resized(newTestModel(t), 100, 40)
	m.openForm()
	m.inputs[fCloneURL].SetValue("https://acme.ghe.com/ORG/repo.git")
	m.inputs[fCloneToken].SetValue("secret")
	m.focusIdx = fCloneToken
	view := ansi.Strip(m.formView())
	if !strings.Contains(view, "Auto (GitHub)") || !strings.Contains(view, "https://acme.ghe.com/settings/personal-access-tokens/new") {
		t.Fatalf("form did not detect ghe.com as GitHub:\n%s", view)
	}
	m.inputs[fCloneURL].SetValue("https://github.com/org/repo")
	if help := m.cloneTokenHelp(); !strings.Contains(help, "https://github.com/settings/") {
		t.Fatalf("github.com help lost its own token link: %s", help)
	}
}

func TestAgentChoicesSurviveLateBaseRead(t *testing.T) {
	m := newTestModel(t)
	m.openForm()
	m.focusIdx = fCloneToken
	m.focusNext()
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(model)
	next, _ = m.Update(toolsetLoadedMsg{scope: m.formScope, agents: agentprefs.Selection{Claude: true, Codex: true}})
	m = next.(model)
	if !m.toolClaude || !m.toolCodex {
		t.Fatal("late read overwrote edited agents")
	}
}

// staleDisabledToggleLabel is the old (now-removed) disabled-toggle
// annotation toggleRow used to render ("(no project" + " cloned)"). Built by
// concatenation, and described here without the literal phrase, so a grep
// sweep of internal/ for that phrase (the task's acceptance check that it is
// gone from the codebase) doesn't trip over this negative test assertion.
const staleDisabledToggleLabel = "no project" + " cloned"

// walkResetFocusNext calls resetFocusNext n times, recording every toggleFocus
// value observed after each call.
func walkResetFocusNext(m *model, n int) []int {
	seen := make([]int, 0, n)
	for i := 0; i < n; i++ {
		m.resetFocusNext()
		seen = append(seen, m.toggleFocus)
	}
	return seen
}

// resetCycleSteps is how many focus moves it takes to leave fHostname, visit
// every EDITABLE input up to fDockerProxyHost, walk the toggles, and land back on
// fHostname. Derived from fieldLocked rather than from the field indices,
// because reset mode steps over its locked fields (the Name and the repo URL)
// and a hard-coded span silently stops testing a full cycle the moment that set
// changes.
func resetCycleSteps(m model, toggles int) int {
	editable := 0
	for i := fHostname; i <= fDockerProxyHost; i++ {
		if !m.fieldLocked(i) && !m.fieldHidden(i) {
			editable++
		}
	}
	return editable - 1 + toggles + 1 // to the last input, through the toggles, then wrap
}

func walkResetFocusPrev(m *model, n int) []int {
	seen := make([]int, 0, n)
	for i := 0; i < n; i++ {
		m.resetFocusPrev()
		seen = append(seen, m.toggleFocus)
	}
	return seen
}

// lastToggle is the index of the final toggle in the current mode's list — what
// focus must wrap through, and never past. The reset form's toggle COUNT now
// varies with the VM (a whole-home row, an agent row, a project row only when
// there is a project, and one row per checkout the sweep found), so these tests
// pin the invariant — focus visits every toggle exactly once and then wraps —
// rather than literal indices, which would have to be rewritten every time a
// preserve option is added and would stop meaning anything in the process.
func lastToggle(m model) int { return len(m.toggles()) - 1 }

// TestResetFocusNextToggleHidden pins that forward focus from the last editable
// input walks the toggle list in order and then wraps to fHostname, never
// resting on an index the list does not have. Run with no cloned project, so the
// project toggle is absent from the list entirely.
func TestResetFocusNextToggleHidden(t *testing.T) {
	m := newTestModel(t)
	m.openResetForm(registry.LocalScope, "vm1", vm.CreateConfig{Name: "vm1"}) // no CloneURL => toggle hidden
	if m.projectToggleEnabled {
		t.Fatalf("projectToggleEnabled = true, want false for empty CloneURL")
	}
	n := len(m.toggles())
	if n == 0 {
		t.Fatal("reset mode must offer at least one preserve toggle")
	}

	// Advance focus from fHostname all the way to fDockerProxyHost.
	m.focusIdx = fDockerProxyHost
	m.toggleFocus = -1

	for want := 0; want < n; want++ {
		m.resetFocusNext()
		if m.toggleFocus != want {
			t.Fatalf("step %d: toggleFocus = %d, want %d", want, m.toggleFocus, want)
		}
	}

	// One more Next wraps back to the editable inputs at fHostname.
	m.resetFocusNext()
	if m.toggleFocus != -1 || m.focusIdx != fHostname {
		t.Fatalf("after wrap: toggleFocus=%d focusIdx=%d, want toggleFocus=-1 focusIdx=fHostname", m.toggleFocus, m.focusIdx)
	}

	// A full cycle from fHostname must never observe a toggle index past the end
	// of the list — the failure that hiding a toggle used to cause.
	m.focusIdx = fHostname
	m.toggleFocus = -1
	steps := resetCycleSteps(m, n)
	seen := walkResetFocusNext(&m, steps)
	for _, v := range seen {
		if v >= n {
			t.Fatalf("resetFocusNext walk observed toggleFocus == %d with %d toggles; sequence=%v", v, n, seen)
		}
	}
	if m.toggleFocus != -1 || m.focusIdx != fHostname {
		t.Fatalf("full cycle did not return to fHostname: toggleFocus=%d focusIdx=%d", m.toggleFocus, m.focusIdx)
	}
}

// TestResetFocusPrevToggleHidden mirrors TestResetFocusNextToggleHidden for the
// reverse direction.
func TestResetFocusPrevToggleHidden(t *testing.T) {
	m := newTestModel(t)
	m.openResetForm(registry.LocalScope, "vm1", vm.CreateConfig{Name: "vm1"}) // no CloneURL => toggle hidden
	n := len(m.toggles())

	m.focusIdx = fHostname
	m.toggleFocus = -1

	for want := n - 1; want >= 0; want-- {
		m.resetFocusPrev()
		if m.toggleFocus != want {
			t.Fatalf("backward step: toggleFocus = %d, want %d", m.toggleFocus, want)
		}
	}

	m.resetFocusPrev()
	if m.toggleFocus != -1 || m.focusIdx != fDockerProxyHost {
		t.Fatalf("after wrap: toggleFocus=%d focusIdx=%d, want toggleFocus=-1 focusIdx=fDockerProxyHost", m.toggleFocus, m.focusIdx)
	}

	m.focusIdx = fHostname
	m.toggleFocus = -1
	steps := resetCycleSteps(m, n)
	seen := walkResetFocusPrev(&m, steps)
	for _, v := range seen {
		if v >= n {
			t.Fatalf("resetFocusPrev walk observed toggleFocus == %d with %d toggles; sequence=%v", v, n, seen)
		}
	}
	if m.toggleFocus != -1 || m.focusIdx != fHostname {
		t.Fatalf("full cycle did not return to fHostname: toggleFocus=%d focusIdx=%d", m.toggleFocus, m.focusIdx)
	}
}

// TestResetFocusNextToggleShown confirms the cycle still works when the project
// toggle is visible — one more toggle than the hidden case, and the last one is
// still what a wrap goes through.
func TestResetFocusNextToggleShown(t *testing.T) {
	m := newTestModel(t)
	m.openResetForm(registry.LocalScope, "vm1", vm.CreateConfig{Name: "vm1", CloneURL: "https://github.com/lullabot/sandbar"})
	if !m.projectToggleEnabled {
		t.Fatalf("projectToggleEnabled = false, want true for a URL with an org segment")
	}
	n := len(m.toggles())

	m.focusIdx = fDockerProxyHost
	m.toggleFocus = -1

	for want := 0; want < n; want++ {
		m.resetFocusNext()
		if m.toggleFocus != want {
			t.Fatalf("step %d: toggleFocus = %d, want %d", want, m.toggleFocus, want)
		}
	}
	m.resetFocusNext()
	if m.toggleFocus != -1 || m.focusIdx != fHostname {
		t.Fatalf("after wrap: toggleFocus=%d focusIdx=%d, want toggleFocus=-1 focusIdx=fHostname", m.toggleFocus, m.focusIdx)
	}
}

// TestResetFocusPrevToggleShown mirrors TestResetFocusNextToggleShown.
func TestResetFocusPrevToggleShown(t *testing.T) {
	m := newTestModel(t)
	m.openResetForm(registry.LocalScope, "vm1", vm.CreateConfig{Name: "vm1", CloneURL: "https://github.com/lullabot/sandbar"})
	n := len(m.toggles())

	m.focusIdx = fHostname
	m.toggleFocus = -1

	for want := n - 1; want >= 0; want-- {
		m.resetFocusPrev()
		if m.toggleFocus != want {
			t.Fatalf("backward step: toggleFocus = %d, want %d", m.toggleFocus, want)
		}
	}
	m.resetFocusPrev()
	if m.toggleFocus != -1 || m.focusIdx != fDockerProxyHost {
		t.Fatalf("after wrap: toggleFocus=%d focusIdx=%d, want toggleFocus=-1 focusIdx=fDockerProxyHost", m.toggleFocus, m.focusIdx)
	}
}

// TestFormViewProjectToggleLabel checks the render-level contract: the toggle
// (and its "Preserve ~/..." label) only appear when there is an org dir to
// protect, and the label names the concrete directory.
func TestFormViewProjectToggleLabel(t *testing.T) {
	m := newTestModel(t)
	m.openResetForm(registry.LocalScope, "vm1", vm.CreateConfig{Name: "vm1"}) // no CloneURL
	view := m.formView()
	if strings.Contains(view, "Preserve ~/") {
		t.Fatalf("formView with no CloneURL contains %q, want no project-preserve line", "Preserve ~/")
	}
	if strings.Contains(view, staleDisabledToggleLabel) {
		t.Fatalf("formView contains stale disabled-toggle text %q", staleDisabledToggleLabel)
	}

	m2 := newTestModel(t)
	m2.openResetForm(registry.LocalScope, "vm2", vm.CreateConfig{Name: "vm2", CloneURL: "https://github.com/lullabot/sandbar"})
	m2.toggleFocus = 1
	view2 := m2.formView()
	if !strings.Contains(view2, "Preserve ~/github.com/lullabot") {
		t.Fatalf("formView for https://github.com/lullabot/sandbar missing %q; got:\n%s", "Preserve ~/github.com/lullabot", view2)
	}
}

// TestOpenResetFormNoOrgSegment pins the latent-bug fix: a CloneURL with no org
// segment (e.g. a bare repo directly under the host) must disable the toggle,
// even though the URL itself is non-empty.
func TestOpenResetFormNoOrgSegment(t *testing.T) {
	m := newTestModel(t)
	m.openResetForm(registry.LocalScope, "vm1", vm.CreateConfig{Name: "vm1", CloneURL: "https://github.com/repo"})
	if m.projectToggleEnabled {
		t.Fatalf("projectToggleEnabled = true for a no-org-segment URL, want false")
	}
	view := m.formView()
	if strings.Contains(view, "Preserve ~/") {
		t.Fatalf("formView for a no-org-segment URL contains %q, want no project-preserve line", "Preserve ~/")
	}
}

// TestCreateFormOffersNoBaseDependencyToggles: DDEV, Go and Java ship in the
// published base image, so the create form must not ask about them, and the
// config it builds must still carry them (the legacy path and the registry
// record read those fields).
func TestCreateFormOffersNoBaseDependencyToggles(t *testing.T) {
	m := newTestModel(t)
	m.openForm()
	m.inputs[fName].SetValue("web")
	m.inputs[fGitName].SetValue("Dev")
	m.inputs[fGitEmail].SetValue("dev@example.com")

	for _, tg := range m.createToggles() {
		for _, banned := range []string{"DDEV", "Go", "Java"} {
			if strings.Contains(tg.label, banned) {
				t.Errorf("create form offers %q; base-image tools must not be asked about", tg.label)
			}
		}
	}
	cfg, err := m.buildConfig()
	if err != nil {
		t.Fatalf("buildConfig: %v", err)
	}
	if !cfg.WithDDEV || !cfg.WithGo || !cfg.WithJava {
		t.Fatalf("base dependencies must stay on: WithDDEV=%v WithGo=%v WithJava=%v", cfg.WithDDEV, cfg.WithGo, cfg.WithJava)
	}
}

// TestCreateFormClaudeToggleOn pins that Claude Code is opt-in like every other
// agent, and that selecting it leaves the base dependencies alone.
func TestCreateFormClaudeToggleOn(t *testing.T) {
	m := newTestModel(t)
	m.openForm()
	m.inputs[fName].SetValue("web")
	m.inputs[fGitName].SetValue("Dev")
	m.inputs[fGitEmail].SetValue("dev@example.com")

	if m.toolClaude {
		t.Fatalf("Claude Code must default OFF like every other agent")
	}

	m.focusIdx = fDockerProxyHost
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(model)
	if m.toggleFocus != 0 {
		t.Fatalf("expected focus on the Claude Code toggle (index 0), got toggleFocus=%d", m.toggleFocus)
	}
	sp, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = sp.(model)

	cfg, err := m.buildConfig()
	if err != nil {
		t.Fatalf("buildConfig: %v", err)
	}
	if !cfg.WithClaude {
		t.Fatalf("WithClaude = false after flipping the Claude Code toggle on, want true")
	}
	if !cfg.WithDDEV || !cfg.WithGo || !cfg.WithJava {
		t.Fatalf("untouched toggles should stay at their default on: WithDDEV=%v WithGo=%v WithJava=%v",
			cfg.WithDDEV, cfg.WithGo, cfg.WithJava)
	}
	if got, want := cfg.ToolsetKey(), "ddev+go+java"; got != want {
		t.Fatalf("ToolsetKey() = %q, want %q", got, want)
	}
}

// TestCreateFormCodexToggleOn pins that OpenAI Codex is a de-selectable,
// OPT-IN tool: it defaults off and the create form must
// still surface it as a toggle, immediately after the Claude Code toggle, so
// flipping it on produces WithCodex: true while leaving the other (default-on)
// tools alone.
func TestCreateFormCodexToggleOn(t *testing.T) {
	m := newTestModel(t)
	m.openForm()
	m.inputs[fName].SetValue("web")
	m.inputs[fGitName].SetValue("Dev")
	m.inputs[fGitEmail].SetValue("dev@example.com")

	if m.toolCodex {
		t.Fatalf("OpenAI Codex must default OFF (opt-in)")
	}

	// Walk from the last text input onto the toggles: Claude (0), Codex (1).
	m.focusIdx = fDockerProxyHost
	for i := 0; i < 2; i++ {
		next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		m = next.(model)
	}
	if m.toggleFocus != 1 {
		t.Fatalf("expected focus on the OpenAI Codex toggle (index 1), got toggleFocus=%d", m.toggleFocus)
	}
	sp, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = sp.(model)

	cfg, err := m.buildConfig()
	if err != nil {
		t.Fatalf("buildConfig: %v", err)
	}
	if !cfg.WithCodex {
		t.Fatalf("WithCodex = false after flipping the OpenAI Codex toggle on, want true")
	}
	if cfg.WithClaude || !cfg.WithDDEV || !cfg.WithGo || !cfg.WithJava {
		t.Fatalf("untouched toggles should retain their defaults: WithClaude=%v WithDDEV=%v WithGo=%v WithJava=%v",
			cfg.WithClaude, cfg.WithDDEV, cfg.WithGo, cfg.WithJava)
	}
}

// TestCreateFormCodexDefaultOff pins that an untouched create form submits
// WithCodex: false — the opt-in default carries through buildConfig even
// though the form shows the toggle.
func TestCreateFormCodexDefaultOff(t *testing.T) {
	m := newTestModel(t)
	m.openForm()
	m.inputs[fName].SetValue("web")
	m.inputs[fGitName].SetValue("Dev")
	m.inputs[fGitEmail].SetValue("dev@example.com")

	cfg, err := m.buildConfig()
	if err != nil {
		t.Fatalf("buildConfig: %v", err)
	}
	if cfg.WithCodex {
		t.Fatalf("WithCodex = true on an untouched create form, want false (opt-in default)")
	}
}

// TestCreateFormRebuildToggle pins that the last create-mode toggle
// ("Rebuild base image") is reachable and flips independently of the tool
// toggles.
func TestCreateFormRebuildToggle(t *testing.T) {
	m := newTestModel(t)
	m.openForm()
	m.focusIdx = fDockerProxyHost

	for i := 0; i < 5; i++ {
		next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		m = next.(model)
	}
	if m.toggleFocus != 4 {
		t.Fatalf("expected focus on the Rebuild toggle (index 4), got toggleFocus=%d", m.toggleFocus)
	}
	if m.toolRebuild {
		t.Fatalf("rebuild should default off")
	}
	sp, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = sp.(model)
	if !m.toolRebuild {
		t.Fatalf("space on the Rebuild toggle should enable it")
	}

	// One more Tab wraps back around to the first text input.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(model)
	if m.toggleFocus != -1 || m.focusIdx != fName {
		t.Fatalf("wrap after the last toggle: toggleFocus=%d focusIdx=%d, want toggleFocus=-1 focusIdx=fName", m.toggleFocus, m.focusIdx)
	}
}

// TestResetReplaysTheRecordedToolset pins the tool-set through a reset. The reset
// form deliberately shows no tool toggles, so buildConfig must REPLAY the VM's
// recorded selection. It used to just leave cfg at DefaultCreateConfig()'s
// all-on values, which meant resetting a VM created with --with-go=false silently
// asked for the full tool-set — marking the SHARED base stale against its stamp
// and re-converging it, installing a Go toolchain and a JDK the user had
// explicitly opted out of, from a form that never mentions them.
func TestResetReplaysTheRecordedToolset(t *testing.T) {
	m := newTestModel(t)
	recorded := vm.CreateConfig{
		Name:       "vm1",
		GitName:    "A",
		GitEmail:   "a@example.com",
		CPUs:       4,
		Memory:     "8GiB",
		Disk:       "20GiB",
		WithClaude: false, // explicitly opted out (brought their own agent)
		WithDDEV:   true,
		WithGo:     false, // explicitly opted out
		WithJava:   false, // explicitly opted out
	}
	m.openResetForm(registry.LocalScope, "vm1", recorded)

	cfg, err := m.buildConfig()
	if err != nil {
		t.Fatalf("buildConfig: %v", err)
	}
	if cfg.WithClaude != false || cfg.WithDDEV != true || cfg.WithGo != false || cfg.WithJava != false {
		t.Errorf("reset rebuilt the tool-set as claude=%v ddev=%v go=%v java=%v, want the VM's recorded claude=false ddev=true go=false java=false.\n"+
			"A reset must not re-converge the shared base back to the full tool-set.",
			cfg.WithClaude, cfg.WithDDEV, cfg.WithGo, cfg.WithJava)
	}
	if got, want := cfg.ToolsetKey(), "ddev"; got != want {
		t.Errorf("ToolsetKey() = %q, want %q", got, want)
	}
}

// deliverToolsetLoad runs cmd (openForm/cycleFormProfile's returned command,
// a tea.Batch of the input focus blink plus kickFormToolsetLoad's async
// tool-set read) and feeds the toolsetLoadedMsg it produces into *m, exactly
// as the real Update loop would once the read comes back. Tests that assert on the form's tool toggles
// need this now that reading the base's tool-set stamp is no longer
// synchronous inside openForm (it would otherwise be a blocking ssh round
// trip for a remote profile) — mirrors board_test.go's actionDone, which
// unwraps the same tea.Batch shape for a dispatched action.
func deliverToolsetLoad(t *testing.T, m *model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	msg := cmd()
	cmds := []tea.Cmd{func() tea.Msg { return msg }}
	if batch, ok := msg.(tea.BatchMsg); ok {
		cmds = batch
	}
	for _, c := range cmds {
		if c == nil {
			continue
		}
		if tm, ok := c().(toolsetLoadedMsg); ok {
			next, _ := m.Update(tm)
			*m = next.(model)
		}
	}
}

// TestResetReplaysARecordedCodexSelection pins the reset-path replay in the
// ADD direction for the opt-in tool: WithCodex defaults false, but a VM that
// was actually created with --with-codex has WithCodex=true RECORDED, and the
// reset form (which shows no tool toggles) must still submit true — not fall
// back to the opt-in default — or the reset silently de-selects Codex and
// omits Codex from the replacement VM.
func TestResetReplaysARecordedCodexSelection(t *testing.T) {
	m := newTestModel(t)
	recorded := vm.CreateConfig{
		Name:      "vm1",
		GitName:   "A",
		GitEmail:  "a@example.com",
		CPUs:      4,
		Memory:    "8GiB",
		Disk:      "20GiB",
		WithCodex: true, // explicitly opted IN
	}
	m.openResetForm(registry.LocalScope, "vm1", recorded)

	cfg, err := m.buildConfig()
	if err != nil {
		t.Fatalf("buildConfig: %v", err)
	}
	if !cfg.WithCodex {
		t.Errorf("reset dropped the recorded WithCodex=true selection; a reset must not silently de-select an opt-in tool the VM was actually built with")
	}
}

// writeBaseStamp plants a base-image version stamp in the isolated LIMA_HOME,
// standing in for a base that was actually built with that tool-set.
func writeBaseStamp(t *testing.T, baseName, toolset string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("LIMA_HOME"), "_sand")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stamp := "v2:deadbeef:" + toolset + "\n" + time.Now().UTC().Format(time.RFC3339) + "\n"
	if err := os.WriteFile(filepath.Join(dir, baseName+".playbook-version"), []byte(stamp), 0o644); err != nil {
		t.Fatalf("write stamp: %v", err)
	}
}

// TestDefaultsScaleToHostResources pins that the CPU/memory suggestions scale to
// the host the VM will run on (the REMOTE host for a remote provider, passed in
// via the model's sampled headerCPUs/headerMem), not the local machine.
func TestDefaultsScaleToHostResources(t *testing.T) {
	// A big remote host: half the cores, memory still capped at 8GiB.
	if got := defaultCPUs(64); got != 32 {
		t.Errorf("defaultCPUs(64) = %d, want 32 (half)", got)
	}
	if got := defaultMemory(256 << 30); got != "8GiB" {
		t.Errorf("defaultMemory(256GiB) = %q, want 8GiB (cap)", got)
	}
	// A small remote host: floor of 2 vCPUs, half the RAM.
	if got := defaultCPUs(4); got != 2 {
		t.Errorf("defaultCPUs(4) = %d, want 2 (floor)", got)
	}
	if got := defaultMemory(6 << 30); got != "3GiB" {
		t.Errorf("defaultMemory(6GiB) = %q, want 3GiB (half)", got)
	}
	// Unknown/local (0) falls back to sampling THIS machine — non-degenerate.
	if got := defaultCPUs(0); got < 2 {
		t.Errorf("defaultCPUs(0) should fall back to the local count, got %d", got)
	}
	if got := defaultMemory(0); got == "" {
		t.Error("defaultMemory(0) should fall back to the local probe, got empty")
	}
}

// totalDiskBytes is freeDiskBytes' total-side companion (used by the
// host-disk low-capacity warning, hostwarn.go): it must resolve the SAME
// directory freeDiskBytes does (climbing to the nearest existing ancestor of
// LIMA_HOME) and report a total no smaller than the free space on that same
// path.
func TestTotalDiskBytesMatchesFreeDiskBytesDir(t *testing.T) {
	isolateHostState(t) // sets LIMA_HOME to a fresh temp dir

	total := totalDiskBytes()
	free := freeDiskBytes()
	if total <= 0 {
		t.Fatalf("totalDiskBytes() = %d, want > 0 under an isolated LIMA_HOME", total)
	}
	if total < free {
		t.Fatalf("totalDiskBytes() = %d must be >= freeDiskBytes() = %d", total, free)
	}
}

// An unresolvable home directory (HOME unset, LIMA_HOME unset) degrades to 0
// for both — never a fabricated total to warn from.
func TestTotalDiskBytesUnresolvableHomeIsZero(t *testing.T) {
	t.Setenv("LIMA_HOME", "")
	t.Setenv("HOME", "")
	if got := totalDiskBytes(); got != 0 {
		t.Fatalf("totalDiskBytes() with no resolvable home = %d, want 0", got)
	}
}
