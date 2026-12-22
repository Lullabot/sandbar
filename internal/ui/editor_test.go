package ui

// editor_test.go covers the `c` verb (editor.go). Every test fakes
// m.editorRun: a real session would install software in a guest and start a
// forwarder. internal/webeditor's own suite covers the session itself.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
	"github.com/lullabot/sandbar/internal/webeditor"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// eventLog records what happened in which order, across goroutines.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, fmt.Sprintf(format, args...))
}

func (l *eventLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

func (l *eventLog) count(want string) int {
	n := 0
	for _, e := range l.list() {
		if e == want {
			n++
		}
	}
	return n
}

// editorBrowser is the browser seam. fakeGhActions records without a lock, and
// a session opens the browser from its own goroutine.
type editorBrowser struct {
	fakeGhActions
	log *eventLog
	err error
}

func (b *editorBrowser) OpenInBrowser(_ context.Context, target string) error {
	b.log.add("browser %s", target)
	if b.err != nil {
		return fmt.Errorf("%w: %s", b.err, target)
	}
	return nil
}

// editorHarness is a board over two connections, with every VM operation and
// every editor session recorded in one log.
type editorHarness struct {
	*teaLoop
	log     *eventLog
	browser *editorBrowser
	// ready lets sessions become ready; until it is closed they are starting.
	ready chan struct{}
}

const editorTeardown = 30 * time.Millisecond

func editorURL(scope registry.Scope, name string) string {
	where := "local"
	if scope != registry.LocalScope {
		where = "remote"
	}
	return "http://" + name + "-" + where + ".localhost:4321/?tkn=" + strings.Repeat("ab", 32)
}

func newEditorHarness(t *testing.T) *editorHarness {
	t.Helper()
	isolateHostState(t)
	log := &eventLog{}
	op := func(where, verb string) func(string) error {
		return func(name string) error { log.add("%s %s %s", verb, where, name); return nil }
	}
	member := func(where string) *providerfake.Provider {
		return &providerfake.Provider{
			StartFunc:  op(where, "start"),
			StopFunc:   op(where, "stop"),
			DeleteFunc: func(name string, _ bool) error { log.add("delete %s %s", where, name); return nil },
			ResetFunc: func(_ context.Context, cfg vm.CreateConfig, _ provision.ResetOptions, _ io.Writer) error {
				log.add("reset %s %s", where, cfg.Name)
				return nil
			},
			SnapshotTemplateFunc: func(_ context.Context, source, _ string, _ io.Writer) (provision.SnapshotResult, error) {
				log.add("snapshot %s %s", where, source)
				return provision.SnapshotResult{}, nil
			},
		}
	}
	m := New(twoMemberFleet(member("local"), member("remote"))).(model)
	// Guest probes would run their own Shell calls; none belong in these tests.
	m.heartbeats, m.sweeps = newHeartbeats(newFakeShell()), newSweeps(newFakeShell())
	browser := &editorBrowser{log: log}
	m.ghActions = browser
	h := &editorHarness{log: log, browser: browser, ready: make(chan struct{})}
	m.editorRun = func(ctx context.Context, s *webeditor.Session, w io.Writer) error {
		id := "local"
		if s.Scope != registry.LocalScope {
			id = "remote"
		}
		id += " " + s.VM.Name
		log.add("open %s", id)
		defer log.add("closed %s", id)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.ready:
		}
		url := editorURL(s.Scope, s.VM.Name)
		fmt.Fprintf(w, "VS Code for %s is ready at %s\n", s.VM.Name, url)
		s.OnReady(url)
		if err := s.Open(ctx, url); err != nil {
			t.Errorf("Open reported %v; the UI already logs it", err)
		}
		<-ctx.Done()
		time.Sleep(editorTeardown) // the guest-side stop
		return nil
	}
	h.teaLoop = newTeaLoop(t, resized(m, 80, 40))
	for _, sc := range []registry.Scope{registry.LocalScope, remoteScope} {
		for i := range h.m.members {
			if h.m.members[i].scope != sc {
				continue
			}
			h.m.members[i].state = connConnected
			for _, name := range []string{"web", "api"} {
				cfg := vm.DefaultCreateConfig()
				cfg.Name, cfg.BaseName, cfg.User = name, "sandbar-base", "dev"
				cfg.GitName, cfg.GitEmail = "Dev", "dev@example.com"
				if err := h.m.reg.AddScoped(cfg, sc); err != nil {
					t.Fatal(err)
				}
				h.m.members[i].vms = append(h.m.members[i].vms, vm.VM{Name: name, Status: limaRunning, CPUs: 2})
			}
		}
	}
	h.focus(registry.LocalScope, "web")
	// Nothing a test starts may outlive it.
	t.Cleanup(func() { waitClosed(h.m.editors.cancelAll(), 5*time.Second) })
	return h
}

func (h *editorHarness) focus(scope registry.Scope, name string) {
	h.m.view = viewBoard
	h.m.focusVM = vmHandle{Scope: scope, Name: name}
}

func (h *editorHarness) acceptLicense() {
	h.t.Helper()
	if err := webeditor.SaveLicenseAccepted(); err != nil {
		h.t.Fatal(err)
	}
}

func (h *editorHarness) waitEvent(want string) {
	h.t.Helper()
	h.pump(want, func(model) bool { return h.log.count(want) > 0 })
}

func (h *editorHarness) waitMessage(want string) {
	h.t.Helper()
	h.pump("message "+want, func(m model) bool { return loggedMessage(m, want) })
}

func loggedMessage(m model, want string) bool {
	for _, msg := range m.messages {
		if strings.Contains(msg.text, want) {
			return true
		}
	}
	return false
}

// openReady opens a session for the focused VM and waits for its first browser.
func (h *editorHarness) openReady(scope registry.Scope, name string) {
	h.t.Helper()
	h.focus(scope, name)
	h.send(runeKey('c'))
	h.waitEvent("browser " + editorURL(scope, name))
}

func TestEditorAsksForTheLicenseOnce(t *testing.T) {
	h := newEditorHarness(t)
	close(h.ready)
	// The tightest supported screen: the smallest size, with a filter that
	// wants the same row.
	h.m = resized(h.m, 80, 24)
	h.m.searchQuery = "web"

	h.send(runeKey('c'))
	screen := ansi.Strip(h.m.View().Content)
	for _, want := range []string{webeditor.LicenseURL, webeditor.PrivacyURL, "Accept Microsoft's terms", "[y] yes", "y confirm"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("the license question does not show %q:\n%s", want, screen)
		}
	}
	h.send(runeKey('n'))
	if h.m.confirm != nil || h.m.editors.get(h.m.focusVM) != nil || len(h.log.list()) != 0 {
		t.Fatalf("declining started something: %v", h.log.list())
	}
	if ok, err := webeditor.LicenseAccepted(); ok || err != nil {
		t.Fatalf("declining recorded an answer: %v, %v", ok, err)
	}

	h.send(runeKey('c'))
	h.send(runeKey('y'))
	h.waitEvent("open local web")
	if ok, err := webeditor.LicenseAccepted(); !ok || err != nil {
		t.Fatalf("a yes was not recorded: %v, %v", ok, err)
	}
	if h.m.acting {
		t.Error("answering the question left the action spinner running")
	}

	h.m.searchQuery = ""
	h.focus(registry.LocalScope, "api")
	h.send(runeKey('c'))
	if h.m.confirm != nil {
		t.Fatal("the license question came back after a yes")
	}
	h.waitEvent("open local api")
}

func TestEditorStartsWhenTheLicenseAnswerCannotBeSaved(t *testing.T) {
	h := newEditorHarness(t)
	// A directory where the record belongs can be neither read nor replaced.
	if err := os.MkdirAll(filepath.Join(os.Getenv("XDG_STATE_HOME"), "sandbar", "vscode-license.json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.send(runeKey('c'))
	h.send(runeKey('y'))
	h.waitEvent("open local web")
	if !loggedMessage(h.m, "save VS Code license answer") {
		t.Fatalf("the failure to save was not logged: %+v", h.m.messages)
	}
}

func TestEditorSecondKeyReportsThenReopens(t *testing.T) {
	h := newEditorHarness(t)
	h.acceptLicense()
	url := editorURL(registry.LocalScope, "web")

	h.send(runeKey('c'))
	h.send(runeKey('c'))
	if !loggedMessage(h.m, "still starting") {
		t.Fatalf("a second c while starting said nothing: %+v", h.m.messages)
	}
	close(h.ready)
	h.waitEvent("browser " + url)
	h.waitMessage("is ready")

	h.send(runeKey('c'))
	h.pump("the browser to reopen", func(model) bool { return h.log.count("browser "+url) == 2 })
	if n := h.log.count("open local web"); n != 1 {
		t.Fatalf("%d sessions were started, want 1", n)
	}
}

func TestEditorSessionsAreSeparatePerVMAndScope(t *testing.T) {
	h := newEditorHarness(t)
	h.acceptLicense()
	close(h.ready)

	h.openReady(registry.LocalScope, "web")
	h.openReady(registry.LocalScope, "api")
	h.openReady(remoteScope, "web")

	h.focus(remoteScope, "web")
	h.send(runeKey('x'))
	h.send(runeKey('y'))
	h.waitEvent("stop remote web")
	if h.m.editors.get(vmHandle{Scope: remoteScope, Name: "web"}) != nil {
		t.Error("the stopped VM's session is still registered")
	}
	for _, name := range []string{"web", "api"} {
		if h.m.editors.get(vmHandle{Scope: registry.LocalScope, Name: name}) == nil {
			t.Errorf("stopping the remote web ended local %s's session", name)
		}
	}
}

// The URL is the only way in when no browser opens, so it has to be reachable
// from a pane narrower than it is: every row carries the whole address.
func TestEditorURLIsUsableWhenTheBrowserDoesNotOpen(t *testing.T) {
	h := newEditorHarness(t)
	h.acceptLicense()
	h.browser.err = errors.New("no browser here")
	close(h.ready)
	url := editorURL(registry.LocalScope, "web")

	h.send(runeKey('c'))
	h.waitMessage("no browser here")

	for _, size := range [][2]int{{80, 40}, {160, 40}, {80, 24}} {
		m := resized(h.m, size[0], size[1])
		out := m.View().Content
		if !strings.Contains(out, "\x1b]8;;"+url+"\x1b\\") {
			t.Errorf("at %v no link carries the whole URL:\n%q", size, out)
		}
		if size[0] == 160 && !strings.Contains(ansi.Strip(out), " "+url+" ") {
			t.Errorf("a wide terminal does not show the URL on one row:\n%s", ansi.Strip(out))
		}
	}
	// And past the compositor, in the bytes a terminal receives.
	if raw := rawProgram(t, h.m, "no browser here"); !regexp.MustCompile("\x1b\\]8;[^;]*;" + regexp.QuoteMeta(url)).MatchString(raw) {
		t.Errorf("the emitted bytes hold no link to the whole URL")
	}
	for _, msg := range h.m.messages {
		if strings.Contains(msg.text, "tkn=") {
			t.Errorf("the token is in a message's text: %q", msg.text)
		}
	}
}

func TestEditorFailureIsLoggedAndCanBeRetried(t *testing.T) {
	h := newEditorHarness(t)
	h.acceptLicense()
	run := h.m.editorRun
	h.m.editorRun = func(context.Context, *webeditor.Session, io.Writer) error {
		return errors.New("installing the VS Code CLI in web: exit status 1\n\x1b[8mno space left")
	}
	h.send(runeKey('c'))
	h.waitMessage("no space left")
	for _, msg := range h.m.messages {
		if strings.ContainsAny(msg.text, "\n\x1b") {
			t.Errorf("unsafe text in the log: %q", msg.text)
		}
	}

	h.m.editorRun = run
	h.pump("the failed session to be gone", func(m model) bool { return m.editors.get(m.focusVM) == nil })
	h.send(runeKey('c'))
	h.waitEvent("open local web")
}

func TestQuitWaitsForEveryEditorSession(t *testing.T) {
	h := newEditorHarness(t)
	h.acceptLicense()
	close(h.ready)
	h.openReady(registry.LocalScope, "web")
	h.openReady(remoteScope, "web")
	reviewDone := make(chan struct{})
	h.m.review = activeReview{path: "/repo", cancel: func() { h.log.add("closed review"); close(reviewDone) }, done: reviewDone}

	if _, ok := h.m.quit()().(tea.QuitMsg); !ok {
		t.Fatal("quit did not quit")
	}
	for _, want := range []string{"closed local web", "closed remote web", "closed review"} {
		if h.log.count(want) != 1 {
			t.Errorf("quit returned before %q: %v", want, h.log.list())
		}
	}
	h.send(runeKey('c'))
	if h.m.editors.get(h.m.focusVM) != nil {
		t.Error("a session was started while quitting")
	}
}

func TestQuitSharesOneTeardownTimeout(t *testing.T) {
	shrinkTeardownTimeout(t, 200*time.Millisecond)
	h := newEditorHarness(t)
	h.acceptLicense()
	wedged := make(chan struct{})
	t.Cleanup(func() { close(wedged) })
	h.m.editorRun = func(context.Context, *webeditor.Session, io.Writer) error { <-wedged; return nil }
	for _, name := range []string{"web", "api"} {
		h.focus(registry.LocalScope, name)
		h.send(runeKey('c'))
	}
	h.focus(remoteScope, "web")
	h.send(runeKey('c'))

	start := time.Now()
	h.m.quit()()
	if took := time.Since(start); took < 200*time.Millisecond || took > 550*time.Millisecond {
		t.Fatalf("quit took %s, want one 200ms limit for all three sessions", took)
	}
}

func shrinkTeardownTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := quitTeardownTimeout
	quitTeardownTimeout = d
	t.Cleanup(func() { quitTeardownTimeout = old })
}

func TestLifecycleActionsEndTheEditorFirst(t *testing.T) {
	confirm := func(k rune) func(*editorHarness) {
		return func(h *editorHarness) {
			h.send(runeKey(k))
			// Delete holds its confirmation until a fresh sweep lands.
			h.pump("the confirmation", func(m model) bool { return m.confirm != nil && !m.confirm.checking })
			if h.log.count("closed local web") != 0 {
				h.t.Fatal("the session ended before the user confirmed")
			}
			h.send(runeKey('y'))
		}
	}
	for _, tc := range []struct {
		name string
		act  func(*editorHarness)
		want string
	}{
		{"stop", confirm('x'), "stop local web"},
		{"restart", confirm('r'), "stop local web"},
		{"stop all", confirm('X'), "stop local web"},
		{"delete", confirm('d'), "delete local web"},
		{"snapshot", func(h *editorHarness) {
			h.send(runeKey('t'))
			h.m.snapshotInput.SetValue("golden")
			h.send(ctrlKey('s'))
		}, "snapshot local web"},
		{"reset", func(h *editorHarness) {
			h.send(runeKey('R'))
			if h.log.count("closed local web") != 0 {
				h.t.Fatal("opening the reset form ended the session")
			}
			h.send(ctrlKey('s'))
			if h.m.formErr != nil {
				h.t.Fatal(h.m.formErr)
			}
		}, "reset local web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newEditorHarness(t)
			h.acceptLicense()
			close(h.ready)
			h.openReady(registry.LocalScope, "web")

			tc.act(h)
			h.waitEvent(tc.want)
			order := strings.Join(h.log.list(), "\n")
			closed, acted := strings.Index(order, "closed local web"), strings.Index(order, tc.want)
			if closed < 0 || closed > acted {
				t.Fatalf("%q ran before the session was closed:\n%s", tc.want, order)
			}
		})
	}
}

// Lima still calls a VM Running while it is being stopped, so the verb stays
// enabled; a session begun then would be running when the VM goes away.
func TestEditorIsRefusedWhileItsVMIsBeingStopped(t *testing.T) {
	h := newEditorHarness(t)
	h.acceptLicense()
	stopping, release := make(chan struct{}), make(chan struct{})
	h.m.members[0].prov.(*providerfake.Provider).StopFunc = func(string) error {
		close(stopping)
		<-release
		return nil
	}
	h.send(runeKey('x'))
	h.send(runeKey('y'))
	<-stopping
	h.send(runeKey('c'))
	if h.log.count("open local web") != 0 || h.m.editors.get(h.m.focusVM) != nil {
		t.Fatal("a session started while its VM was stopping")
	}
	if !loggedMessage(h.m, "another action on web") {
		t.Fatalf("the refusal was not explained: %+v", h.m.messages)
	}
	close(release)
	h.waitMessage("stop web ok")
	h.send(runeKey('c'))
	h.waitEvent("open local web")
}

// A wedged guest must not make its own VM impossible to stop.
func TestLifecycleActionProceedsWhenTeardownTimesOut(t *testing.T) {
	shrinkTeardownTimeout(t, 30*time.Millisecond)
	h := newEditorHarness(t)
	h.acceptLicense()
	wedged := make(chan struct{})
	t.Cleanup(func() { close(wedged) })
	h.m.editorRun = func(context.Context, *webeditor.Session, io.Writer) error { <-wedged; return nil }
	h.send(runeKey('c'))
	h.send(runeKey('x'))
	h.send(runeKey('y'))
	h.waitEvent("stop local web")
}

// A disabled profile has no tiles left, so nothing on the board could reach or
// end a session under it.
func TestDisablingAProfileEndsItsEditors(t *testing.T) {
	h := newEditorHarness(t)
	h.acceptLicense()
	close(h.ready)
	h.openReady(registry.LocalScope, "web")
	h.openReady(remoteScope, "web")
	h.m.disableProfile(profiles.LocalProfileID)
	h.waitEvent("closed local web")
	if h.log.count("closed remote web") != 0 {
		t.Error("the other profile's session ended too")
	}
}

func TestEditorIsOfferedOnlyOnARunningVMThatIsNotBuilding(t *testing.T) {
	h := newEditorHarness(t)
	h.acceptLicense()
	const verb = "c vs code"
	if !strings.Contains(boardVerbs(h.m), verb) {
		t.Fatalf("a running VM does not offer it:\n%s", boardVerbs(h.m))
	}

	h.m.members[0].vms[0].Status = "Stopped"
	h.send(runeKey('c'))
	if strings.Contains(boardVerbs(h.m), verb) || h.m.editors.get(h.m.focusVM) != nil {
		t.Error("offered on a stopped VM")
	}

	h.m.members[0].vms[0].Status = limaRunning
	seedJob(t, &h.m, "web", vm.CreateConfig{Name: "web", BaseName: "sandbar-base"})
	h.focus(registry.LocalScope, "web")
	h.send(runeKey('c'))
	if strings.Contains(boardVerbs(h.m), verb) || h.m.editors.get(h.m.focusVM) != nil {
		t.Error("offered on a building VM")
	}
}
