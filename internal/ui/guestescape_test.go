package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/lullabot/sandbar/internal/checkouts"
	"github.com/lullabot/sandbar/internal/landgh"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/teatest/v2"
)

// These tests answer one question for every place the TUI draws text a guest
// chose: after Bubble Tea's cell compositor has had its say, what is still in
// the BYTES the program writes to the terminal?
//
// The goldens cannot answer it (they are ansi.Strip'd on purpose), and a
// model-level assertion cannot either. setOutput's comment relies on the
// compositor to discard everything but printable text, SGR and OSC 8, and it
// is right about the 7-bit forms, but it does not discard the 8-bit C1 forms
// (U+009B and friends, which a UTF-8 terminal such as xterm executes), it
// re-emits any SGR and OSC 8 the text carries, and it acts on CR and BS inside
// its own cell buffer, so a guest can rewrite what the host drew earlier on the
// same row. Each test therefore boots a real tea.Program, forces a colour
// profile so SGR and OSC 8 are not dropped for a non-TTY writer, captures
// everything the program emits into a buffer (never a real terminal), and
// looks for each class of sequence in those bytes.

const (
	preMark  = "PREMARK"
	postMark = "POSTMARK"
)

// escapeClass is one family of terminal control sequence a guest might plant,
// with a detector for its effect in the emitted byte stream.
type escapeClass struct {
	name    string
	payload string
	// found reports whether the class's EFFECT is present in the raw output.
	// Detectors look for the injected values specifically (a URL, a colour
	// triple, a cursor distance nothing legitimate uses), because the renderer
	// emits plenty of its own SGR and cursor movement. They look for the
	// control sequence, never for the payload's visible words: a sanitizer that
	// shows the sequence as escaped text has neutralised it.
	found func(raw, after string) bool
}

var (
	sgrSeq = regexp.MustCompile("\x1b\\[([0-9;:]*)m")
	// oscIntro is an OSC introducer in either form: the 7-bit ESC ] the
	// compositor discards and the 8-bit C1 U+009D it does not.
	oscIntro = "(?:\x1b\\]|\u009d)"
	osc8Evil = regexp.MustCompile(oscIntro + `8;[^\x1b\x07\x{9c}]*evil\.example`)
	oscTitle = regexp.MustCompile(oscIntro + `(?:0|2|52);`)
)

// hasConceal reports whether any SGR sequence in raw switches on the conceal
// attribute (8), skipping the sub-parameters of 38/48/58 extended colours so
// the 8 in "38;5;8" is not mistaken for it.
func hasConceal(raw string) bool {
	for _, m := range sgrSeq.FindAllStringSubmatch(raw, -1) {
		params := strings.FieldsFunc(m[1], func(r rune) bool { return r == ';' || r == ':' })
		for i := 0; i < len(params); i++ {
			switch params[i] {
			case "38", "48", "58":
				if i+1 < len(params) && params[i+1] == "5" {
					i += 2
				} else if i+1 < len(params) && params[i+1] == "2" {
					i += 4
				}
			case "8":
				return true
			}
		}
	}
	return false
}

// bidiControls are the explicit directional embedding, override and isolate
// characters. They are built from rune values so this file carries none of them.
var bidiControls = func() string {
	var b strings.Builder
	for r := rune(0x202a); r <= 0x202e; r++ {
		b.WriteRune(r)
	}
	for r := rune(0x2066); r <= 0x2069; r++ {
		b.WriteRune(r)
	}
	return b.String()
}()

var escapeClasses = []escapeClass{
	{
		name:    "OSC 8 hyperlink",
		payload: "\x1b]8;;evil.example:80\x1b\\LINKTEXT\x1b]8;;\x1b\\",
		found:   func(raw, after string) bool { return osc8Evil.MatchString(raw) },
	},
	{
		name:    "unterminated OSC swallows the rest",
		payload: "\x1b]8;;evil.example:80",
		found: func(raw, after string) bool {
			// Everything after the payload, the host's own text included,
			// vanishes into the unfinished string. Surfaces with no host
			// text after the value report nothing here.
			return after != "" && !strings.Contains(ansi.Strip(raw), after)
		},
	},
	{
		name:    "SGR conceal",
		payload: "\x1b[8mCONCEALED\x1b[0m",
		found:   func(raw, _ string) bool { return hasConceal(raw) },
	},
	{
		name:    "SGR colour",
		payload: "\x1b[38;2;1;2;3mFGCOLOUR\x1b[48;2;4;5;6mBGCOLOUR\x1b[0m",
		found: func(raw, after string) bool {
			for _, m := range sgrSeq.FindAllStringSubmatch(raw, -1) {
				for _, want := range []string{"38;2;1;2;3", "48;2;4;5;6", "38:2::1:2:3", "48:2::4:5:6"} {
					if strings.Contains(m[1], want) {
						return true
					}
				}
			}
			return false
		},
	},
	{
		name:    "cursor movement and erase CSI",
		payload: "\x1b[97A\x1b[3J\x1b[55;66H\x1b[2K",
		found: func(raw, after string) bool {
			return strings.Contains(raw, "\x1b[97A") || strings.Contains(raw, "\x1b[3J") ||
				strings.Contains(raw, "\x1b[55;66H")
		},
	},
	{
		name:    "window title and clipboard OSC",
		payload: "\x1b]0;PWNEDTITLE\x07\x1b]52;c;ZXZpbA==\x07",
		found:   func(raw, after string) bool { return oscTitle.MatchString(raw) },
	},
	{
		name:    "CR and BS overwrite the row",
		payload: "C0A\rC0B\bC0C\x07C0D\x00C0E\x7fC0F",
		found: func(raw, after string) bool {
			// The raw bytes carry no CR: the compositor performs it in its
			// buffer, and what reaches the terminal is the row with the
			// host's own earlier text gone.
			return !strings.Contains(ansi.Strip(raw), preMark) ||
				strings.ContainsAny(raw, "\x07\x00\x7f")
		},
	},
	{
		name:    "bidi override and isolate",
		payload: string(rune(0x202e)) + "BIDIRTL" + string(rune(0x2066)),
		found:   func(raw, after string) bool { return strings.ContainsAny(raw, bidiControls) },
	},
	{
		name:    "8-bit C1 CSI, OSC 8, title and DCS",
		payload: "\u009b97AC1TEXT\u009d0;C1TITLE\u009c\u009d8;;evil.example:80\u009cC1LINK\u009d8;;\u009c\u0090qDCS\u009c",
		found: func(raw, after string) bool {
			for _, r := range raw {
				if r >= 0x80 && r <= 0x9f {
					return true
				}
			}
			return false
		},
	},
}

// rawProgram boots m in a real tea.Program over a 200x40 simulated terminal
// whose colour profile is forced to true colour (a bytes.Buffer is not a TTY,
// and without this the writer would strip the very SGR and OSC 8 under test),
// waits until wait is visible, quits and returns every byte it emitted. wait
// must be text the HOST wrote on the same frame as the guest's, so a payload
// that swallows or overwrites text cannot also hide the signal that the screen
// rendered.
func rawProgram(t *testing.T, m tea.Model, wait string) string {
	t.Helper()
	tm := teatest.NewTestModel(t, m,
		teatest.WithInitialTermSize(200, 40),
		teatest.WithProgramOptions(tea.WithEnvironment([]string{
			"TERM=xterm-256color", "COLORTERM=truecolor", "TTY_FORCE=1",
		})),
	)
	var acc bytes.Buffer
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, _ = io.Copy(&acc, tm.Output())
		if strings.Contains(ansi.Strip(acc.String()), wait) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q never appeared in the output:\n%q", wait, acc.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Let any frame queued behind the first flush too.
	time.Sleep(100 * time.Millisecond)
	_, _ = io.Copy(&acc, tm.Output())
	if err := tm.Quit(); err != nil {
		t.Fatalf("quit: %v", err)
	}
	tm.WaitFinished(t, teatest.WithFinalTimeout(3*time.Second))
	_, _ = io.Copy(&acc, tm.FinalOutput(t))
	return acc.String()
}

// sweepWith renders raw guest sweep output for one checkout whose path, branch
// and remote host carry the given values, in the exact line format the guest
// script prints, so the values reach the host through ParseSweep.
func sweepWith(path, branch, host string) string {
	return strings.Join([]string{
		"path=/home/u/" + path,
		"kind=repo",
		"branch=" + branch,
		"url=https://" + host + "/org/repo.git",
		"tracking=1",
		"ahead=2",
		"localonly=2",
		"dirty=1",
		"---sand-sweep-record---",
		"",
	}, "\n")
}

// guestSwept is a model with one running VM, "web", whose checkout registry
// holds the sweep text the guest produced.
func guestSwept(t *testing.T, sweep string) (model, boardVM) {
	t.Helper()
	m, v := landingTestVM(t, "web")
	if err := m.checkouts.Set(v.scope, v.Name, checkouts.ParseSweep(sweep)); err != nil {
		t.Fatalf("seed checkouts: %v", err)
	}
	m.ghActions = &fakeGhActions{availability: landgh.Availability{}}
	return m, v
}

// surfaceRun is one place the TUI draws guest text.
type surfaceRun struct {
	name string
	// build returns the model to boot and the host-authored text that proves
	// the surface rendered. val is the guest-chosen value, already bracketed by
	// preMark and postMark so the detectors can tell an overwrite or a swallow.
	build func(t *testing.T, val string) (m tea.Model, wait, after string)
}

func guestSurfaces() []surfaceRun {
	return []surfaceRun{
		{"landing row path", func(t *testing.T, val string) (tea.Model, string, string) {
			m, v := guestSwept(t, sweepWith(val, "main", "github.com"))
			m.openLandingPane(v)
			return m, "Landing: web", "1 uncommitted"
		}},
		{"landing row branch", func(t *testing.T, val string) (tea.Model, string, string) {
			m, v := guestSwept(t, sweepWith("repo", val, "github.com"))
			m.openLandingPane(v)
			return m, "Landing: web", "1 uncommitted"
		}},
		{"landing row forge", func(t *testing.T, val string) (tea.Model, string, string) {
			// The forge is named only on a pushed, clean checkout of a
			// non-GitHub remote.
			sweep := strings.NewReplacer("ahead=2", "ahead=0", "dirty=1", "dirty=0", "localonly=2", "localonly=0").
				Replace(sweepWith("repo", "feature", val))
			m, v := guestSwept(t, sweep)
			m.openLandingPane(v)
			return m, "Landing: web", "(no landing action)"
		}},
		{"fresh-review confirmation prompt", func(t *testing.T, val string) (tea.Model, string, string) {
			m, v := guestSwept(t, sweepWith(val, "main", "github.com"))
			m.openLandingPane(v)
			m.confirmCleanReview()
			return m, "Landing: web", "Any review already saved there is discarded"
		}},
		{"reset form checkout row and help", func(t *testing.T, val string) (tea.Model, string, string) {
			cfg := resetConfig()
			m := newTestModel(t)
			sw := strings.ReplaceAll(sweepWith(val, val, "github.com"), "/home/u/", "/home/ada/src/")
			if err := m.checkouts.Set(registry.LocalScope, cfg.Name, checkouts.ParseSweep(sw)); err != nil {
				t.Fatalf("seed checkouts: %v", err)
			}
			m.openResetForm(registry.LocalScope, cfg.Name, cfg)
			if len(m.resetCheckouts) != 1 {
				t.Fatalf("reset rows = %d, want 1", len(m.resetCheckouts))
			}
			m.toggleFocus = toggleIndexByLabel(m, m.resetCheckouts[0].label)
			return m, "Disk can only grow", "out of the VM"
		}},
		{"download browser file name", func(t *testing.T, val string) (tea.Model, string, string) {
			return guestBrowser(t, val, nil), "ctrl+s: select", "enter: open dir"
		}},
		{"download browser listing error", func(t *testing.T, val string) (tea.Model, string, string) {
			return guestBrowser(t, "x", errors.New("find: permission denied "+val)), "ctrl+s: select", ""
		}},
		{"job title and failure line on the progress screen", func(t *testing.T, val string) (tea.Model, string, string) {
			m, _ := guestSwept(t, sweepWith("repo", "main", "github.com"))
			l := newTeaLoop(t, m)
			key := transferKey(registry.LocalScope, "web")
			// A title is built from a checkout's remote and branch; the failure
			// is whatever the command printed.
			cmd, _ := l.m.beginStream(key, "Open draft PR: org#"+val, func(context.Context, io.Writer) error {
				return errors.New("gh: " + val)
			})
			l.exec(cmd)
			l.pump("the job to finish", func(m model) bool { return !m.jobs.running(key) })
			l.m.focusJob(key)
			return l.m, "esc", "Failed:"
		}},
		{"log line from a guest-derived error", func(t *testing.T, val string) (tea.Model, string, string) {
			m, v := guestSwept(t, sweepWith("repo", "main", "github.com"))
			m.review = activeReview{scope: v.scope, vm: v.Name, path: "/home/u/repo"}
			m.view = viewBoard
			next, _ := m.Update(landReviewDoneMsg{
				scope: v.scope, vm: v.Name, path: "/home/u/repo",
				err: errors.New("the review server failed: exit status 1 " + val),
			})
			return next, "Messages", ""
		}},
	}
}

// guestBrowser is a model on the download browser whose guest `find` printed a
// single entry named name, or failed with listErr.
func guestBrowser(t *testing.T, name string, listErr error) model {
	t.Helper()
	isolateHostState(t)
	prov := &providerfake.Provider{
		ShellFunc: func(_ context.Context, _ string, _ io.Reader, out io.Writer, _ ...string) error {
			if listErr != nil {
				_, _ = io.WriteString(out, listErr.Error())
				return listErr
			}
			_, err := fmt.Fprintf(out, "f\t12\t%s\n", name)
			return err
		},
	}
	m, ok := New(singleFleet(prov, registry.LocalScope)).(model)
	if !ok {
		t.Fatal("New did not return a model")
	}
	m = resized(m, 200, 40)
	m = putOnBoard(t, m, vm.VM{Name: "web", Status: limaRunning, CPUs: 2})
	v, _ := m.focusedVM()
	next, cmd := m.startTransfer(v, false)
	m = next.(model)
	next, _ = m.Update(cmd())
	return next.(model)
}

// TestGuestTextControlSequencesNeverReachTheTerminal boots every surface that
// draws guest-chosen text with every class of control sequence in that text,
// and requires that none of them has its effect in the emitted bytes.
//
// The control run first proves the harness can see what it claims to: with a
// plain value the surface must render both marks intact, otherwise a "nothing
// survived" result could just mean nothing rendered.
func TestGuestTextControlSequencesNeverReachTheTerminal(t *testing.T) {
	if testing.Short() {
		t.Skip("boots a program per surface and class")
	}
	for _, s := range guestSurfaces() {
		t.Run(s.name, func(t *testing.T) {
			m, wait, after := s.build(t, preMark+"plain"+postMark)
			controlRaw := rawProgram(t, m, wait)
			control := ansi.Strip(controlRaw)
			for _, mark := range []string{preMark, postMark, after} {
				if !strings.Contains(control, mark) {
					t.Fatalf("control run lost %q: the surface does not show the guest value, so this test proves nothing:\n%s", mark, control)
				}
			}
			// A detector that fires on plain text would make every row below
			// fail for the wrong reason.
			for _, c := range escapeClasses {
				if c.found(controlRaw, after) {
					t.Fatalf("detector %q fires on a plain value:\n%q", c.name, controlRaw)
				}
			}
			for _, c := range escapeClasses {
				t.Run(c.name, func(t *testing.T) {
					m, wait, after := s.build(t, preMark+c.payload+postMark)
					raw := rawProgram(t, m, wait)
					if c.found(raw, after) {
						t.Errorf("%s: %q reaches the terminal. Raw output:\n%q", s.name, c.name, raw)
					}
				})
			}
		})
	}
}

// A checkout's path is drawn escaped but is also handed back to the guest: as
// the working directory of a commit and push, as the tar path a reset preserves,
// as the checkout a review starts in. If display escaping leaked into those, a
// reset would skip preserving a checkout the user ticked, with only a notice.
func TestGuestPathsStayByteExactForOperations(t *testing.T) {
	raw := "/home/ada/src/odd" + "\x1b[8m" + string(rune(0x9b)) + "dir"

	t.Run("reset preserve row", func(t *testing.T) {
		cfg := resetConfig()
		m := newTestModel(t)
		sw := strings.Replace(sweepWith("x", "main", "github.com"), "path=/home/u/x", "path="+raw, 1)
		if err := m.checkouts.Set(registry.LocalScope, cfg.Name, checkouts.ParseSweep(sw)); err != nil {
			t.Fatal(err)
		}
		m.openResetForm(registry.LocalScope, cfg.Name, cfg)
		if len(m.resetCheckouts) != 1 {
			t.Fatalf("reset rows = %d, want 1", len(m.resetCheckouts))
		}
		row := m.resetCheckouts[0]
		if row.path != raw {
			t.Errorf("preserve path = %q, want the guest's bytes %q: it becomes a tar path", row.path, raw)
		}
		if strings.ContainsAny(row.label, "\x1b") || strings.Contains(row.label, string(rune(0x9b))) {
			t.Errorf("label %q carries a raw control character", row.label)
		}
	})

	t.Run("fresh review confirmation", func(t *testing.T) {
		sw := strings.Replace(sweepWith("x", "main", "github.com"), "path=/home/u/x", "path="+raw, 1)
		m, v := guestSwept(t, sw)
		m.openLandingPane(v)
		if got := m.landing.rows[0].Checkout.Path; got != raw {
			t.Fatalf("landing row Path = %q, want the guest's bytes %q", got, raw)
		}
		m.confirmCleanReview()
		msg, ok := m.confirm.run().(landReviewCleanMsg)
		if !ok {
			t.Fatalf("confirm.run produced %T, want landReviewCleanMsg", m.confirm.run())
		}
		if msg.path != raw {
			t.Errorf("review path = %q, want the guest's bytes %q", msg.path, raw)
		}
		if strings.Contains(m.confirm.prompt, "\x1b") || strings.Contains(m.confirm.prompt, string(rune(0x9b))) {
			t.Errorf("prompt %q carries a raw control character", m.confirm.prompt)
		}
	})
}

// logMsg is the one place every log line passes. A newline in guest text must
// not be able to start a second entry that reads as the host's own.
func TestLogMsgCannotForgeALogEntry(t *testing.T) {
	m := newTestModel(t)
	m.logMsg("review of /home/u/repo did not complete: boom\nreview of /home/u/repo finished — written to /tmp/x")
	if len(m.messages) != 1 {
		t.Fatalf("logged %d entries, want 1", len(m.messages))
	}
	if got := m.lastMessage(); strings.ContainsAny(got, "\n\r") {
		t.Errorf("entry %q still contains a line break", got)
	}
	m.logWarn("warn\x1b]8;;evil.example\x1b\\x")
	if got := m.lastMessage(); strings.Contains(got, "\x1b") {
		t.Errorf("warning %q still contains an ESC", got)
	}
	// The host's own wording is untouched.
	m.logMsg("tip: `sandbar shell --cc web` opens native tabs; 100% fine")
	if got := m.lastMessage(); got != "tip: `sandbar shell --cc web` opens native tabs; 100% fine" {
		t.Errorf("an ordinary message was altered: %q", got)
	}
}
