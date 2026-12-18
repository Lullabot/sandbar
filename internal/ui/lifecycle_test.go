package ui

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// lifecycleCall is one guest Shell call the runner made for a lifecycle
// script, decoded from the runner's positional parameters.
type lifecycleCall struct {
	script, vm, profile, lifecycle string
}

// lifecycleRecorder is a providerfake.Provider whose Shell records every
// lifecycle-script invocation (recognised by the runner's $0,
// "sandbar-lifecycle") and lets ApplySecrets' own Shell calls succeed. When
// failScripts is set, only the lifecycle calls fail, so a test can tell a
// script warning apart from a secrets one.
func lifecycleRecorder(calls *[]lifecycleCall, failScripts bool) *providerfake.Provider {
	return &providerfake.Provider{
		ShellFunc: func(_ context.Context, name string, stdin io.Reader, _ io.Writer, argv ...string) error {
			for i, a := range argv {
				if a == "sandbar-lifecycle" && i+4 < len(argv) {
					*calls = append(*calls, lifecycleCall{script: argv[i+1], vm: argv[i+2], profile: argv[i+3], lifecycle: argv[i+4]})
					if failScripts {
						return errors.New("connection reset by peer")
					}
					return nil
				}
			}
			return nil
		},
	}
}

// writeLifecycleScript places an executable script for lifecycle under the
// isolated XDG_CONFIG_HOME, which is where the runner looks.
func writeLifecycleScript(t *testing.T, lifecycle, name string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sandbar", "scripts", lifecycle)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestStartRunsAfterStartScriptsWithVMAndProfile(t *testing.T) {
	isolateHostState(t)
	writeLifecycleScript(t, provision.LifecycleAfterStart, "10-hello")
	var calls []lifecycleCall
	p := lifecycleRecorder(&calls, false)

	done := startCmd(p, registry.LocalScope, "claude", "ada", "work", nil)().(actionDoneMsg)
	if done.err != nil || done.warn != "" {
		t.Fatalf("done = err %v, warn %q; want a clean start", done.err, done.warn)
	}
	want := []lifecycleCall{{script: "10-hello", vm: "claude", profile: "work", lifecycle: "after-start"}}
	if len(calls) != 1 || calls[0] != want[0] {
		t.Fatalf("lifecycle calls = %+v, want %+v", calls, want)
	}
}

func TestRestartRunsAfterStartScripts(t *testing.T) {
	isolateHostState(t)
	writeLifecycleScript(t, provision.LifecycleAfterStart, "10-hello")
	var calls []lifecycleCall
	p := lifecycleRecorder(&calls, false)

	done := restartCmd(p, registry.LocalScope, "claude", "ada", "work", nil)().(actionDoneMsg)
	if done.err != nil {
		t.Fatalf("done.err = %v", done.err)
	}
	if len(calls) != 1 || calls[0].lifecycle != "after-start" || calls[0].profile != "work" {
		t.Fatalf("lifecycle calls = %+v, want one after-start call for profile work", calls)
	}
}

// A failing script is a warning on an otherwise successful start, and the
// warning reaches the log line through the actionDoneMsg handler.
func TestStartScriptFailureIsAWarning(t *testing.T) {
	isolateHostState(t)
	writeLifecycleScript(t, provision.LifecycleAfterStart, "10-hello")
	var calls []lifecycleCall
	p := lifecycleRecorder(&calls, true)

	done := startCmd(p, registry.LocalScope, "claude", "ada", "work", nil)().(actionDoneMsg)
	if done.err != nil {
		t.Fatalf("a failing script must not fail the start, err = %v", done.err)
	}
	if !strings.Contains(done.warn, "after-start script 10-hello") {
		t.Fatalf("warn = %q, want it to name the failing script", done.warn)
	}

	m := newTestModel(t)
	next, _ := m.Update(done)
	m = next.(model)
	if got := m.lastMessage(); !strings.Contains(got, "start claude ok") || !strings.Contains(got, "10-hello") {
		t.Fatalf("status %q should report the start ok and the script warning", got)
	}
}

func TestStartWithoutScriptsDirMakesNoLifecycleCall(t *testing.T) {
	isolateHostState(t)
	var calls []lifecycleCall
	p := lifecycleRecorder(&calls, false)

	done := startCmd(p, registry.LocalScope, "claude", "ada", "work", nil)().(actionDoneMsg)
	if done.err != nil || done.warn != "" {
		t.Fatalf("done = err %v, warn %q; want a clean start", done.err, done.warn)
	}
	if len(calls) != 0 {
		t.Fatalf("lifecycle calls = %+v, want none without a scripts directory", calls)
	}
}

// A failed start runs no scripts.
func TestFailedStartRunsNoScripts(t *testing.T) {
	isolateHostState(t)
	writeLifecycleScript(t, provision.LifecycleAfterStart, "10-hello")
	var calls []lifecycleCall
	p := lifecycleRecorder(&calls, false)
	p.StartFunc = func(string) error { return errors.New("boom") }

	if done := startCmd(p, registry.LocalScope, "claude", "ada", "work", nil)().(actionDoneMsg); done.err == nil {
		t.Fatal("a failed start should surface as done.err")
	}
	if len(calls) != 0 {
		t.Fatalf("lifecycle calls = %+v, want none after a failed start", calls)
	}
}

// runBatch runs cmd and, if it yields a batch, every command inside it,
// returning every message produced.
func runBatch(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	var out []tea.Msg
	for _, c := range batch {
		out = append(out, runBatch(c)...)
	}
	return out
}

// A successful build runs after-create, and a successful reset runs
// after-reset, both from the provisionDoneMsg follow-up and both under the
// owning member's profile name. A failed build runs nothing.
func TestProvisionDoneRunsLifecycleForCreateAndReset(t *testing.T) {
	cases := []struct {
		name      string
		recreates bool
		err       error
		want      string // "" means no script may run
	}{
		{name: "create", want: provision.LifecycleAfterCreate},
		{name: "reset", recreates: true, want: provision.LifecycleAfterReset},
		{name: "failed", err: errors.New("ansible failed")},
		{name: "cancelled", err: context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateHostState(t)
			writeLifecycleScript(t, provision.LifecycleAfterCreate, "10-create")
			writeLifecycleScript(t, provision.LifecycleAfterReset, "10-reset")
			var calls []lifecycleCall
			p := lifecycleRecorder(&calls, false)
			m, ok := New(singleFleet(p, registry.LocalScope)).(model)
			if !ok {
				t.Fatal("New did not return a model")
			}
			seedJob(t, &m, "claude", vm.CreateConfig{Name: "claude", BaseName: "sandbar-base"})
			m.jobs.markProvision(registry.LocalScope, "claude", vm.CreateConfig{Name: "claude", BaseName: "sandbar-base"}, tc.recreates)

			_, cmd := m.Update(provisionDoneMsg{job: provisionKey(registry.LocalScope, "claude"), err: tc.err})
			runBatch(cmd)

			if tc.want == "" {
				if len(calls) != 0 {
					t.Fatalf("lifecycle calls = %+v, want none after a failed build", calls)
				}
				return
			}
			if len(calls) != 1 || calls[0].lifecycle != tc.want || calls[0].vm != "claude" || calls[0].profile != profiles.DefaultLocalName {
				t.Fatalf("lifecycle calls = %+v, want one %s call for claude under profile %q", calls, tc.want, profiles.DefaultLocalName)
			}
		})
	}
}
