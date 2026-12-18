package ui

// docshots_test.go is the documentation screenshot GENERATOR, the docs-site
// counterpart of boardshot_test.go's home-page image. It is not an assertion:
// it writes the COLOURED render of each screen a docs page shows to
// $DOC_SHOTS_DIR/<name>.ansi, and skips when that variable is unset, so a
// normal `go test` never runs it. `freeze` turns each file into the PNG under
// docs/images/ (see "Regenerating the docs screenshots" in
// docs/contributing/development.md).
//
// Each scene reaches its screen the way a user does wherever it can: real key
// presses through Update, the real form submit, the real build-finished
// message. Only what would need a live VM is seeded: the provider is a fake,
// the build log is a recorded Ansible run, and the guest heartbeat is a fixed
// reading. That keeps the images reproducible (no host stats, no real build)
// while the rendering — and as much of the path to it as possible — is the
// application's own. A refactor that breaks a scene's path fails here rather
// than leaving a screenshot of a screen users can no longer reach.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lullabot/sandbar/internal/checkouts"
	"github.com/lullabot/sandbar/internal/landgh"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// docShotWidth/Height is one terminal size for every docs image, so they line
// up across pages. 100x30 fits the whole New VM form without scrolling.
const (
	docShotWidth  = 100
	docShotHeight = 30
)

func TestGenerateDocShots(t *testing.T) {
	dir := os.Getenv("DOC_SHOTS_DIR")
	if dir == "" {
		t.Skip("set DOC_SHOTS_DIR to regenerate the docs screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, m model) {
		t.Helper()
		path := filepath.Join(dir, name+".ansi")
		// The build spinner's frames are braille characters, which JetBrains
		// Mono (the one font freeze embeds) cannot draw: each would render as
		// a missing-glyph box. A still image shows one frame anyway, so the
		// dotted circle, which the font has, stands in for it.
		content := strings.Map(func(r rune) rune {
			if r >= 0x2800 && r <= 0x28FF {
				return '◌'
			}
			return r
		}, m.View().Content)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	isolateHostState(t)
	pinHostCapacity(t, 16<<30, 200<<30) // 16 GiB RAM, 200 GiB free disk, 16 cores
	pinVersion(t, "0.8.0")

	m := New(singleFleet(&providerfake.Provider{}, registry.LocalScope)).(model)
	m = resized(m, docShotWidth, docShotHeight)
	m = docShotUpdate(t, m, vmsLoadedMsg{scope: registry.LocalScope})

	// Quickstart step 1: the empty board, focus on the add-a-VM tile.
	write("quickstart-board-empty", m)

	// Quickstart step 2: the New VM form, filled in as the page says.
	m, cmd := press(t, m, runeKey('n'))
	deliverToolsetLoad(t, &m, cmd)
	m.inputs[fName].SetValue("drupal")
	m.inputs[fGitName].SetValue("Alex Example")
	m.inputs[fGitEmail].SetValue("alex@example.com")
	m.inputs[fCloneURL].SetValue("https://github.com/acme/mysite")
	// Values the form seeds from the machine running the test, pinned so the
	// image shows neither this machine's user nor its free disk.
	m.inputs[fUser].SetValue("alex")
	m.inputs[fCPUs].SetValue("4")
	m.hostDiskFree = 200 << 30
	// Move down to the checkbox with the arrow key, as the reader does.
	for range 30 {
		if m.toggleFocus >= 0 && m.createToggles()[m.toggleFocus].label == "Install Claude Code" {
			break
		}
		m, _ = press(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	m, _ = press(t, m, tea.KeyPressMsg{Code: tea.KeySpace})
	if !m.toolClaude {
		t.Fatal("space on Install Claude Code did not check it")
	}
	write("quickstart-new-vm-form", m)

	// ctrl+s submits the form and returns to the board with a building tile.
	// The returned command would start the real build; it is deliberately not
	// run, and the recorded log below stands in for its output.
	m, _ = press(t, m, ctrlKey('s'))
	if m.view != viewBoard {
		t.Fatalf("ctrl+s should return to the board, view = %v", m.view)
	}
	key := provisionKey(registry.LocalScope, "drupal")
	m.jobs.addOutput(key, recordedBuildLog(t, 30))
	write("quickstart-building", m)

	// The build finishes: Lima lists the VM, and its first heartbeat lands.
	m = docShotUpdate(t, m, provisionDoneMsg{job: key})
	const gib = int64(1) << 30
	m = docShotUpdate(t, m, vmsLoadedMsg{scope: registry.LocalScope, vms: []vm.VM{{
		Name:     "drupal",
		Status:   "Running",
		CPUs:     4,
		Memory:   strconv.FormatInt(8*gib, 10),
		Disk:     strconv.FormatInt(100*gib, 10),
		DiskUsed: strconv.FormatInt(9*gib, 10),
		Arch:     "aarch64",
		UpSince:  time.Now().Add(-4 * time.Minute),
	}}})
	m.heartbeats.beats[vmHandle{Scope: registry.LocalScope, Name: "drupal"}] = &heartbeat{
		seen:   true,
		cancel: func() {}, // nothing to stop: no stream was started
		last: guestSample{
			CPUPct: 3, HasCPU: true,
			MemUsed: uint64(18 * gib / 10), MemTotal: uint64(8 * gib),
			Cache: uint64(5 * gib / 10), HasCache: true,
			// Local Lima's host-side reading (the VM process's RSS), which
			// the tile and header prefer over the guest's own figure.
			HostMemUsed: uint64(21 * gib / 10), HasHostMem: true,
			DiskUsed: uint64(9 * gib), DiskTotal: uint64(98 * gib),
		},
	}
	write("quickstart-running", m)

	// Pull request tutorial: the Landing pane for the same VM. `l` opens it the
	// way a reader does; the sweep, gh check and PR lookup it would start are
	// answered with the messages those commands return, since each would reach
	// a live guest or GitHub.
	m.ghActions = &fakeGhActions{availability: ghUp()}
	m, _ = press(t, m, runeKey('l'))
	if m.view != viewLanding {
		t.Fatalf("l should open the Landing pane, view = %v", m.view)
	}
	checkout := checkouts.Checkout{
		Path:          "/home/alex/github.com/acme/mysite",
		Kind:          checkouts.KindRepo,
		Branch:        "sandbar-tutorial",
		Forge:         "github.com",
		OrgRepo:       "acme/mysite",
		DefaultBranch: "main",
		PushState:     checkouts.PushStateNever,
		Ahead:         1,
	}
	landingSweep := func(c checkouts.Checkout) tea.Msg {
		return landRefreshMsg{scope: registry.LocalScope, vm: "drupal",
			vc: checkouts.VMCheckouts{Checkouts: []checkouts.Checkout{c}, SweptAt: time.Now()}}
	}
	m = docShotUpdate(t, m, landingSweep(checkout))
	m = docShotUpdate(t, m, landingAvailableMsg{host: "github.com", scope: registry.LocalScope, vm: "drupal", availability: ghUp()})
	write("pull-request-landing-never-pushed", m)

	// After the push: the branch is on GitHub and has no pull request yet.
	checkout.PushState, checkout.Ahead = checkouts.PushStatePushed, 0
	m = docShotUpdate(t, m, landingSweep(checkout))
	m = docShotUpdate(t, m, landingPRStateMsg{scope: registry.LocalScope, vm: "drupal", path: checkout.Path})
	write("pull-request-landing-pushed", m)

	// After "open draft PR": the lookup finds the new draft pull request.
	m = docShotUpdate(t, m, landingPRStateMsg{scope: registry.LocalScope, vm: "drupal", path: checkout.Path,
		pr: &landgh.PR{Number: 12, URL: "https://github.com/acme/mysite/pull/12", State: "OPEN", Draft: true}})
	write("pull-request-landing-pr-open", m)

	// Push your work and open a pull request: the same pane with several
	// checkouts, one in each common state, so the page can show its rows side
	// by side. The sweep and the pull request lookups are answered as above.
	repo := func(name, branch string, state checkouts.PushState, dirty int) checkouts.Checkout {
		return checkouts.Checkout{
			Path: "/home/alex/github.com/acme/" + name, Kind: checkouts.KindRepo,
			Branch: branch, Forge: "github.com", OrgRepo: "acme/" + name,
			DefaultBranch: "main", PushState: state, Dirty: dirty,
		}
	}
	several := []checkouts.Checkout{
		repo("mysite", "fix-search", checkouts.PushStateNever, 2),
		repo("api", "add-rate-limit", checkouts.PushStatePushed, 0),
		repo("theme", "new-header", checkouts.PushStatePushed, 0),
		repo("docs", "main", checkouts.PushStatePushed, 0),
	}
	m = docShotUpdate(t, m, landRefreshMsg{scope: registry.LocalScope, vm: "drupal",
		vc: checkouts.VMCheckouts{Checkouts: several, SweptAt: time.Now().Add(-2 * time.Minute)}})
	for _, c := range several[1:] {
		msg := landingPRStateMsg{scope: registry.LocalScope, vm: "drupal", path: c.Path}
		if c.Branch == "new-header" {
			msg.pr = &landgh.PR{Number: 12, URL: "https://github.com/acme/theme/pull/12", State: "OPEN", Draft: true}
		}
		m = docShotUpdate(t, m, msg)
	}
	write("landing-several-checkouts", m)

	// Create and manage VMs: a board with a running VM and a stopped one, so the
	// page can show both kinds of tile. A fresh board, started after both VMs
	// are recorded as managed (as their own earlier builds would have done),
	// with Lima listing both and the running one's heartbeat landed.
	seedManagedIndex(t, "nextjs-app")
	b := New(singleFleet(&providerfake.Provider{}, registry.LocalScope)).(model)
	b = resized(b, docShotWidth, docShotHeight)
	running := vm.VM{
		Name:     "drupal",
		Status:   "Running",
		CPUs:     4,
		Memory:   strconv.FormatInt(8*gib, 10),
		Disk:     strconv.FormatInt(100*gib, 10),
		DiskUsed: strconv.FormatInt(9*gib, 10),
		Arch:     "aarch64",
		UpSince:  time.Now().Add(-3*time.Hour - 42*time.Minute),
	}
	b = docShotUpdate(t, b, vmsLoadedMsg{scope: registry.LocalScope, vms: []vm.VM{running, {
		Name:     "nextjs-app",
		Status:   "Stopped",
		CPUs:     2,
		Memory:   strconv.FormatInt(4*gib, 10),
		Disk:     strconv.FormatInt(50*gib, 10),
		DiskUsed: strconv.FormatInt(12*gib, 10),
		Arch:     "aarch64",
		LastUsed: time.Now().Add(-60 * time.Hour), // inside the "2d ago" bucket
	}}})
	b.heartbeats.beats[vmHandle{Scope: registry.LocalScope, Name: "drupal"}] = &heartbeat{
		seen:   true,
		cancel: func() {},
		last: guestSample{
			CPUPct: 12, HasCPU: true,
			MemUsed: uint64(3 * gib), MemTotal: uint64(8 * gib),
			Cache: uint64(gib), HasCache: true,
			HostMemUsed: uint64(34 * gib / 10), HasHostMem: true,
			DiskUsed: uint64(9 * gib), DiskTotal: uint64(98 * gib),
		},
	}
	// The Messages strip, with lines the board itself writes for a start, a
	// secrets save and a shell, oldest first.
	b.logMsg("starting drupal…")
	b.logMsg("secrets saved for drupal — applying to the running VM…")
	b.logMsg("opened drupal in a new tmux window")
	write("manage-vms-board", b)

	// Copy files and paste images: an upload, from the same board. `u` opens the
	// host file browser in the directory sandbar was started from, so the scene
	// starts from a temporary directory holding the files a reader would upload;
	// the browser shows names, never that directory's path.
	uploads := t.TempDir()
	for _, f := range []string{"mysite.sql.gz", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(uploads, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(uploads, "fixtures"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(uploads)
	b, cmd = press(t, b, runeKey('u'))
	if b.view != viewBrowse {
		t.Fatalf("u should open the upload browser, view = %v", b.view)
	}
	b = docShotUpdate(t, b, cmd()) // the directory listing the browser asked for
	for range 5 {
		if strings.Contains(ansi.Strip(b.browser.View()), "│ mysite.sql.gz") {
			break
		}
		b, _ = press(t, b, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if !strings.Contains(ansi.Strip(b.browser.View()), "│ mysite.sql.gz") {
		t.Fatalf("could not highlight mysite.sql.gz:\n%s", b.browser.View())
	}
	write("files-upload-browse", b)

	// enter on a file chooses it and moves on to the destination, which sandbar
	// fills in with the VM's project folder.
	b, _ = press(t, b, tea.KeyPressMsg{Code: tea.KeyEnter})
	if b.view != viewDest {
		t.Fatalf("enter on a file should open the destination step, view = %v", b.view)
	}
	write("files-upload-destination", b)

	// Give a VM tokens and secrets: the secrets editor, opened with `e` on the
	// same tile. esc twice backs out of the upload the way a reader does. The
	// store holds the page's example, as if saved earlier; the values are
	// placeholders, never anything resembling a real key.
	b, _ = press(t, b, tea.KeyPressMsg{Code: tea.KeyEscape}) // destination → browser
	b, _ = press(t, b, tea.KeyPressMsg{Code: tea.KeyEscape}) // browser → board
	if b.view != viewBoard {
		t.Fatalf("esc twice should return to the board, view = %v", b.view)
	}
	if err := b.sec.SetAll("drupal", registry.LocalScope, map[string]map[string]string{
		"":                       {"OPENAI_API_KEY": "sk-..."},
		"github.com/acme/mysite": {"STRIPE_TEST_KEY": "sk_test_..."},
	}); err != nil {
		t.Fatal(err)
	}
	b, _ = press(t, b, runeKey('e'))
	if b.view != viewSecrets {
		t.Fatalf("e should open the secrets editor, view = %v", b.view)
	}
	write("secrets-editor", b)

	// Reset or update a VM: the Reset VM form, moved down to its preserve
	// options with the whole home folder checked, so the rows it covers show as
	// locked. esc leaves the secrets editor; `R` on the tile opens the form,
	// and the arrow keys and space are what a reader presses. The checkout
	// rows come from the sweep the Landing scene recorded.
	b, _ = press(t, b, tea.KeyPressMsg{Code: tea.KeyEscape})
	if b.view != viewBoard {
		t.Fatalf("esc should leave the secrets editor, view = %v", b.view)
	}
	b, cmd = press(t, b, runeKey('R'))
	if cmd != nil {
		deliverToolsetLoad(t, &b, cmd)
	}
	if b.view != viewForm {
		t.Fatalf("R should open the Reset VM form, view = %v", b.view)
	}
	for range 40 {
		if b.toggleFocus >= 0 && b.toggles()[b.toggleFocus].label == "Preserve the entire home directory" {
			break
		}
		b, _ = press(t, b, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	b, _ = press(t, b, tea.KeyPressMsg{Code: tea.KeySpace})
	if !b.preserveHome {
		t.Fatal("space on Preserve the entire home directory did not check it")
	}
	// Pinned like the New VM form's: the form warns against this machine's own
	// free disk, which would otherwise end up in the image. The help under the
	// form is capped at three lines, so this scene is wider than the others to
	// let the focused option's help show in full.
	b.hostDiskFree = 200 << 30
	b = resized(b, 120, docShotHeight)
	write("reset-preserve-options", b)

	// Reset or update a VM: an update notice. A fresh board like the one above,
	// where Lima's listing also reports that nextjs-app's base image has an
	// update, as the refresh would after checking its marker. The right arrow
	// moves the focus ring onto it, so the notice is on the selected tile.
	u := New(singleFleet(&providerfake.Provider{}, registry.LocalScope)).(model)
	u = resized(u, docShotWidth, docShotHeight)
	u = docShotUpdate(t, u, vmsLoadedMsg{scope: registry.LocalScope,
		vms: []vm.VM{running, {
			Name:     "nextjs-app",
			Status:   "Stopped",
			CPUs:     2,
			Memory:   strconv.FormatInt(4*gib, 10),
			Disk:     strconv.FormatInt(50*gib, 10),
			DiskUsed: strconv.FormatInt(12*gib, 10),
			Arch:     "aarch64",
			LastUsed: time.Now().Add(-60 * time.Hour),
		}},
		updates: map[string]provider.UpdateStatus{
			"nextjs-app": {Base: provider.UpdateAvailable, Setup: provider.UpdateCurrent},
		},
	})
	u.heartbeats.beats[vmHandle{Scope: registry.LocalScope, Name: "drupal"}] = &heartbeat{
		seen:   true,
		cancel: func() {},
		last: guestSample{
			CPUPct: 12, HasCPU: true,
			MemUsed: uint64(3 * gib), MemTotal: uint64(8 * gib),
			Cache: uint64(gib), HasCache: true,
			HostMemUsed: uint64(34 * gib / 10), HasHostMem: true,
			DiskUsed: uint64(9 * gib), DiskTotal: uint64(98 * gib),
		},
	}
	u, _ = press(t, u, tea.KeyPressMsg{Code: tea.KeyRight})
	if v, ok := u.focusedVM(); !ok || v.Name != "nextjs-app" {
		t.Fatalf("right arrow should focus nextjs-app")
	}
	write("reset-update-notice", u)

	// Run VMs on another machine: the Remote SSH profile form, filled in with
	// example values. p opens the profile screen, n the type picker, and enter
	// picks Remote SSH, its first choice; the arrow keys move focus to the
	// identity path so its help shows under the form.
	u, _ = press(t, u, runeKey('p'))
	u, _ = press(t, u, runeKey('n'))
	u, _ = press(t, u, tea.KeyPressMsg{Code: tea.KeyEnter})
	if u.profileFormType != profiles.TypeRemoteSSH {
		t.Fatalf("enter on the type picker should open the Remote SSH form, got %v", u.profileFormType)
	}
	u.profileInputs[pfName].SetValue("build-server")
	u.profileInputs[pfHost].SetValue("build.example.com")
	u.profileInputs[pfUser].SetValue("alex")
	u.profileInputs[pfPort].SetValue("22")
	u.profileInputs[pfIdentityPath].SetValue("~/.ssh/sandbar_ed25519")
	for range 10 {
		if u.profileFormFocus == pfIdentityPath {
			break
		}
		u, _ = press(t, u, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if u.profileFormFocus != pfIdentityPath {
		t.Fatalf("could not move focus to the identity path, focus = %d", u.profileFormFocus)
	}
	write("profiles-remote-ssh-form", u)

	// Save a VM as a template: the New VM form with a saved template chosen on
	// its Source row. The template was snapshotted from drupal three days ago;
	// n opens the form, the up arrow reaches Source, and the right arrow
	// moves from the shared base to the template.
	tmplNow := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	pinTemplateNow(t, tmplNow)
	seedTemplate(t, registry.Template{
		Name:            "golden",
		Scope:           registry.LocalScope,
		Source:          "drupal",
		CreatedAt:       tmplNow.Add(-72 * time.Hour),
		PlaybookVersion: "not-a-real-content-hash",
		Config:          vm.CreateConfig{Name: "drupal", BaseName: vm.TemplateInstanceName("golden")},
	})
	tp := New(singleFleet(&providerfake.Provider{TemplateDiskBytesFunc: func(string) int64 { return 4 << 30 }}, registry.LocalScope)).(model)
	tp = resized(tp, docShotWidth, docShotHeight)
	tp = docShotUpdate(t, tp, vmsLoadedMsg{scope: registry.LocalScope, vms: []vm.VM{running}})
	tp, cmd = press(t, tp, runeKey('n'))
	deliverToolsetLoad(t, &tp, cmd)
	tp.inputs[fName].SetValue("client-site")
	tp.inputs[fUser].SetValue("alex")
	tp.inputs[fGitName].SetValue("Alex Example")
	tp.inputs[fGitEmail].SetValue("alex@example.com")
	tp.inputs[fCPUs].SetValue("4")
	tp.hostDiskFree = 200 << 30
	for range 5 {
		if tp.focusIdx == fSourceSelector {
			break
		}
		tp, _ = press(t, tp, tea.KeyPressMsg{Code: tea.KeyUp})
	}
	if tp.focusIdx != fSourceSelector {
		t.Fatalf("could not move focus to the Source row, focus = %d", tp.focusIdx)
	}
	tp, _ = press(t, tp, tea.KeyPressMsg{Code: tea.KeyRight})
	write("templates-source-row", tp)
}

// docShotUpdate delivers one message through the real Update path. The
// commands it returns (refresh ticks, heartbeats) are dropped: a scene is a
// still frame, and running them would reach for a live host.
func docShotUpdate(t *testing.T, m model, msg tea.Msg) model {
	t.Helper()
	next, _ := m.Update(msg)
	return next.(model)
}

// recordedBuildLog is the start of a real finalize run's output, cut after the
// n-th Ansible task, so the tile's progress bar shows a real fraction parsed by
// the real parser.
func recordedBuildLog(t *testing.T, n int) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "ansible-finalize.log"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	tasks := 0
	for _, line := range strings.SplitAfter(string(raw), "\n") {
		if strings.HasPrefix(line, taskPrefix) {
			tasks++
			if tasks > n {
				break
			}
		}
		out.WriteString(line)
	}
	return out.String()
}
