package ui

// editor.go is the `c` verb: VS Code in the workstation's browser, connected
// to the VM under the ring. internal/webeditor owns a session's guest and
// network side; this file owns which sessions exist, when they end, and what
// the user is told.
//
// A session is not a job. It has no end of its own and no result, so it would
// hold a VM "busy" for hours and make every quit ask about it.

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/webeditor"

	tea "charm.land/bubbletea/v2"
)

// editorRunFunc is the seam over a session's Run, so a test never installs
// anything in a guest or opens a browser.
type editorRunFunc func(ctx context.Context, sess *webeditor.Session, w io.Writer) error

func defaultEditorRun(ctx context.Context, sess *webeditor.Session, w io.Writer) error {
	return sess.Run(ctx, w)
}

// editorSession is one live session. Its registry's mutex guards every field
// but done.
type editorSession struct {
	cancel context.CancelFunc
	// done closes once Run has returned, which is after the guest's processes
	// are stopped. Cancelling only asks for that; waiting is what guarantees
	// it, and a process that exits without waiting leaves them running.
	done chan struct{}
	url  string // "" until the editor answers
	// closing is set once the session has been told to end.
	closing bool
}

// editorRegistry holds every live session, at most one per VM.
//
// It is locked, unlike the model's plain fields, because both ends of a
// session's life are off the Update goroutine: a lifecycle command looks up
// the session to end when it RUNS (a session can start after its confirmation
// was raised), and a session removes itself when it is over. Removing itself
// is also what makes a late message harmless: messages carry only log text,
// so none can clear a newer session's handles.
type editorRegistry struct {
	mu       sync.Mutex
	sessions map[vmHandle]*editorSession
	// held counts the lifecycle actions in progress on a VM. See hold.
	held map[vmHandle]int
}

func newEditorRegistry() *editorRegistry {
	return &editorRegistry{sessions: map[vmHandle]*editorSession{}, held: map[vmHandle]int{}}
}

// get returns a copy of h's session, or nil when there is none.
func (r *editorRegistry) get(h vmHandle) *editorSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[h]
	if s == nil {
		return nil
	}
	c := *s
	return &c
}

// begin registers a new session, or returns nil if h has one or is held.
func (r *editorRegistry) begin(h vmHandle, cancel context.CancelFunc) *editorSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[h] != nil || r.held[h] > 0 {
		return nil
	}
	s := &editorSession{cancel: cancel, done: make(chan struct{})}
	r.sessions[h] = s
	return s
}

func (r *editorRegistry) ready(s *editorSession, url string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.url = url
}

// finish is a session's last act, once its guest side is stopped.
func (r *editorRegistry) finish(h vmHandle, s *editorSession) {
	r.mu.Lock()
	delete(r.sessions, h) // s, since begin never replaces a live session
	r.mu.Unlock()
	close(s.done)
}

// cancelWhere tells the matching sessions to end, without waiting for them.
func (r *editorRegistry) cancelWhere(match func(vmHandle) bool) []<-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	var done []<-chan struct{}
	for h, s := range r.sessions {
		if match(h) {
			s.closing = true
			s.cancel()
			done = append(done, s.done)
		}
	}
	return done
}

func (r *editorRegistry) cancelAll() []<-chan struct{} {
	return r.cancelWhere(func(vmHandle) bool { return true })
}

func (r *editorRegistry) cancelScope(scope registry.Scope) {
	r.cancelWhere(func(h vmHandle) bool { return h.Scope == scope })
}

// hold ends the named VMs' sessions, waits for their teardown and keeps new
// ones from starting until release is called. Every action that stops or
// removes a VM runs inside one: Lima calls a VM Running until it is down, so
// `c` stays enabled while the VM is going away.
//
// It blocks, so it belongs in a command's goroutine and never in Update. The
// wait is bounded: a guest too wedged to stop its editor is exactly the guest
// a user wants to stop or delete.
func (r *editorRegistry) hold(scope registry.Scope, names ...string) (release func()) {
	add := func(n int) {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, name := range names {
			h := vmHandle{Scope: scope, Name: name}
			if r.held[h] += n; r.held[h] == 0 {
				delete(r.held, h)
			}
		}
	}
	add(1)
	waitClosed(r.cancelWhere(func(h vmHandle) bool {
		if h.Scope != scope {
			return false
		}
		for _, name := range names {
			if h.Name == name {
				return true
			}
		}
		return false
	}), quitTeardownTimeout)
	return func() { add(-1) }
}

// holding wraps a lifecycle command in hold. cmd must do its work before it
// returns; a tea.Batch would be released before its parts had run.
func (r *editorRegistry) holding(cmd tea.Cmd, scope registry.Scope, names ...string) tea.Cmd {
	return func() tea.Msg {
		defer r.hold(scope, names...)()
		return cmd()
	}
}

// waitClosed waits for every channel to close, within one shared limit.
func waitClosed(done []<-chan struct{}, limit time.Duration) {
	timeout := time.After(limit)
	for _, d := range done {
		select {
		case <-d:
		case <-timeout:
			return
		}
	}
}

// editorEvent is one line for the message log. url travels apart from text so
// it can be drawn as a link, and so the token is in nothing else.
type editorEvent struct {
	text string
	url  string
	warn bool
}

// editorEventMsg delivers an event. more is the session's stream, nil for the
// result of reopening a browser.
type editorEventMsg struct {
	editorEvent
	more <-chan editorEvent
}

func awaitEditorEvent(events <-chan editorEvent) tea.Cmd {
	if events == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-events
		if !ok {
			return nil
		}
		return editorEventMsg{editorEvent: ev, more: events}
	}
}

func (m *model) handleEditorEvent(msg editorEventMsg) tea.Cmd {
	m.logLink(msg.text, msg.url, msg.warn)
	return awaitEditorEvent(msg.more)
}

// editorLicensedMsg starts the session a yes to the license was given for. A
// message, because starting one needs the model and a confirmation's run is a
// bare command.
type editorLicensedMsg struct {
	v   boardVM
	err error // from saving the answer
}

// openEditor is the `c` verb.
func (m *model) openEditor(v boardVM) tea.Cmd {
	h := vmHandle{Scope: v.scope, Name: v.Name}
	if s := m.editors.get(h); s != nil {
		switch {
		case s.closing:
			m.logMsg("VS Code in " + v.Name + " is still closing; try again in a moment")
		case s.url == "":
			m.logMsg("VS Code in " + v.Name + " is still starting")
		default:
			m.logMsg("reopening VS Code for " + v.Name)
			return m.reopenEditorCmd(v.Name, s.url)
		}
		return nil
	}
	accepted, err := webeditor.LicenseAccepted()
	if err != nil {
		m.logWarn(err.Error())
	}
	if accepted {
		return m.startEditor(v)
	}
	m.confirm = &confirmState{
		prompt: "Accept Microsoft's terms for VS Code Server?",
		details: []string{
			"License: " + osc8Link(webeditor.LicenseURL, webeditor.LicenseURL),
			"Privacy: " + osc8Link(webeditor.PrivacyURL, webeditor.PrivacyURL),
		},
		run: func() tea.Msg {
			return editorLicensedMsg{v: v, err: webeditor.SaveLicenseAccepted()}
		},
		scope:  v.scope,
		vmName: v.Name,
	}
	return nil
}

func (m *model) handleEditorLicensed(msg editorLicensedMsg) tea.Cmd {
	m.acting = false // raised by the confirmation; nothing else clears it here
	if msg.err != nil {
		m.logWarn(msg.err.Error() + " (you will be asked again next time)")
	}
	return m.startEditor(msg.v)
}

func (m *model) startEditor(v boardVM) tea.Cmd {
	p := m.provFor(v.scope)
	if p == nil || m.quitting {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := vmHandle{Scope: v.scope, Name: v.Name}
	s := m.editors.begin(h, cancel)
	if s == nil {
		cancel()
		m.logMsg("VS Code cannot start until another action on " + v.Name + " finishes")
		return nil
	}
	m.logMsg("starting VS Code in " + v.Name + "…")

	// Buffered beyond what a session ever says, so that a send never holds up
	// a teardown while Update is suspended by a shell or gone after a quit.
	events := make(chan editorEvent, 16)
	browser, run, editors := m.ghActions, m.editorRun, m.editors
	sess := &webeditor.Session{
		Provider: p,
		VM:       v.VM,
		Scope:    v.scope,
		OnReady: func(url string) {
			editors.ready(s, url)
			events <- editorEvent{text: "VS Code for " + v.Name + " is ready:", url: url}
		},
		// Opened by the session, not on a message, so that it still happens
		// while a shell has the TUI suspended. A failure is logged here, with
		// the URL, and so not returned for Run to log as well.
		Open: func(ctx context.Context, url string) error {
			if err := browser.OpenInBrowser(ctx, url); err != nil && ctx.Err() == nil {
				events <- editorOpenFailed(v.Name, url, err)
			}
			return nil
		},
	}
	// Started here and not in the returned command, so that done always closes
	// even if a quit means the command never runs.
	go func() {
		defer close(events)
		defer cancel()
		err := run(ctx, sess, editorProgress(events))
		editors.finish(h, s)
		if err == nil || errors.Is(err, context.Canceled) {
			events <- editorEvent{text: "VS Code in " + v.Name + " closed"}
			return
		}
		events <- editorEvent{text: "VS Code session for " + v.Name + " failed: " + err.Error(), warn: true}
	}()
	return awaitEditorEvent(events)
}

// reopenEditorCmd opens another browser on a session that is already up.
func (m model) reopenEditorCmd(name, url string) tea.Cmd {
	browser := m.ghActions
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := browser.OpenInBrowser(ctx, url); err != nil {
			return editorEventMsg{editorEvent: editorOpenFailed(name, url, err)}
		}
		return nil
	}
}

func editorOpenFailed(name, url string, err error) editorEvent {
	// An opener may name what it was asked to open.
	reason := strings.ReplaceAll(err.Error(), url, "the address")
	return editorEvent{
		text: "could not open a browser (" + reason + "); open VS Code for " + name + " yourself:",
		url:  url,
		warn: true,
	}
}

// editorProgress forwards a session's progress lines to the log.
type editorProgress chan<- editorEvent

func (p editorProgress) Write(b []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		// OnReady reports the URL, as a link. The line that spells it out
		// would put the token in ordinary message text.
		if line != "" && !strings.Contains(line, "tkn=") {
			p <- editorEvent{text: line}
		}
	}
	return len(b), nil
}
