package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/provision"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// lifecycleRun is one lifecycle script the guest was asked to run, read back
// from the positional parameters the shared runner passes after
// "sandbar-lifecycle": script, VM name, profile, lifecycle, timeout.
type lifecycleRun struct {
	user, script, vm, profile, lifecycle string
}

// recordLifecycleRuns returns a ShellFunc that records lifecycle runs and
// succeeds, plus the slice it records into. Any other guest command (there
// should be none, since the secrets applier is stubbed) is ignored.
func recordLifecycleRuns() (func(context.Context, string, io.Reader, io.Writer, ...string) error, *[]lifecycleRun) {
	var runs []lifecycleRun
	return func(_ context.Context, _ string, _ io.Reader, _ io.Writer, argv ...string) error {
		for i, a := range argv {
			if a == "sandbar-lifecycle" && i+4 < len(argv) {
				runs = append(runs, lifecycleRun{user: argv[3], script: argv[i+1], vm: argv[i+2], profile: argv[i+3], lifecycle: argv[i+4]})
			}
		}
		return nil
	}, &runs
}

// isolateLifecycleState isolates every host directory a create or reset
// touches, stubs the guest secrets write (it has its own tests), and installs
// one executable script for each of after-create and after-reset in the
// isolated config dir, where provision.RunLifecycleScripts discovers them.
func isolateLifecycleState(t *testing.T) {
	t.Helper()
	isolateCreateState(t)
	t.Setenv("TMPDIR", t.TempDir())
	orig := guestSecretsApplier
	guestSecretsApplier = func(context.Context, provider.Provider, string, string, map[string]map[string]string, io.Writer) error {
		return nil
	}
	t.Cleanup(func() { guestSecretsApplier = orig })

	root := provision.LifecycleScriptsDir()
	for _, lc := range []string{provision.LifecycleAfterCreate, provision.LifecycleAfterReset} {
		dir := filepath.Join(root, lc)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "10-setup"), []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// wantOneRun asserts the guest ran exactly the one installed script for
// lifecycle, on name as user, told it was on the Local profile.
func wantOneRun(t *testing.T, runs []lifecycleRun, name, user, lifecycle string) {
	t.Helper()
	want := lifecycleRun{user: user, script: "10-setup", vm: name, profile: profiles.DefaultLocalName, lifecycle: lifecycle}
	if len(runs) != 1 || runs[0] != want {
		t.Fatalf("lifecycle runs = %+v, want exactly [%+v]", runs, want)
	}
}

func TestCreateRunsAfterCreateScripts(t *testing.T) {
	isolateLifecycleState(t)
	shell, runs := recordLifecycleRuns()
	p := &providerfake.Provider{HostFilesFunc: lima.LocalFiles, ShellFunc: shell}
	if err := runCreateWithBinding(createAgentArgs("lcvm"), bindCreateFake(p)); err != nil {
		t.Fatal(err)
	}
	wantOneRun(t, *runs, "lcvm", "tester", provision.LifecycleAfterCreate)
}

// A recreate rebuilds an existing VM, so it is a reset as far as the user's
// scripts are concerned — the same call the TUI makes for a recreating job.
func TestRecreateRunsAfterResetScripts(t *testing.T) {
	isolateLifecycleState(t)
	rec := vm.DefaultCreateConfig()
	rec.Name = "lcvm"
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(rec); err != nil {
		t.Fatal(err)
	}
	shell, runs := recordLifecycleRuns()
	p := &providerfake.Provider{
		HostFilesFunc: lima.LocalFiles,
		ShellFunc:     shell,
		ListFunc:      func() ([]vm.VM, error) { return []vm.VM{{Name: "lcvm"}}, nil },
	}
	if err := runCreateWithBinding(createAgentArgs("lcvm", "--recreate"), bindCreateFake(p)); err != nil {
		t.Fatal(err)
	}
	wantOneRun(t, *runs, "lcvm", "tester", provision.LifecycleAfterReset)
}

// A build that failed has no VM to customise; running scripts against it would
// only add noise beneath the real error.
func TestFailedCreateRunsNoLifecycleScripts(t *testing.T) {
	isolateLifecycleState(t)
	shell, runs := recordLifecycleRuns()
	p := &providerfake.Provider{
		HostFilesFunc: lima.LocalFiles,
		ShellFunc:     shell,
		CreateFunc: func(context.Context, vm.CreateConfig, provision.CreateOptions, io.Writer) error {
			return errors.New("boom")
		},
	}
	if err := runCreateWithBinding(createAgentArgs("lcvm"), bindCreateFake(p)); err == nil {
		t.Fatal("failed create reported success")
	}
	if len(*runs) != 0 {
		t.Fatalf("failed create ran lifecycle scripts: %+v", *runs)
	}
}

func TestResetRunsAfterResetScripts(t *testing.T) {
	isolateLifecycleState(t)
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(recordedVM()); err != nil {
		t.Fatal(err)
	}
	shell, runs := recordLifecycleRuns()
	p := &providerfake.Provider{
		HostFilesFunc: lima.LocalFiles,
		ShellFunc:     shell,
		ListFunc:      func() ([]vm.VM, error) { return []vm.VM{{Name: "web"}}, nil },
	}
	orig := resetProviderFor
	resetProviderFor = func(profiles.Profile) (provider.Provider, registry.Scope, error) {
		return p, registry.LocalScope, nil
	}
	t.Cleanup(func() { resetProviderFor = orig })

	if err := runReset([]string{"web", "--profile", profiles.DefaultLocalName}); err != nil {
		t.Fatal(err)
	}
	wantOneRun(t, *runs, "web", "ada", provision.LifecycleAfterReset)
}

// A failing script is a warning on a VM that is already usable, never a
// failed create: a non-zero exit would invite rebuilding the whole VM over a
// typo in a personal script.
func TestFailingLifecycleScriptKeepsCreateSuccessful(t *testing.T) {
	isolateLifecycleState(t)
	p := &providerfake.Provider{
		HostFilesFunc: lima.LocalFiles,
		ShellFunc: func(context.Context, string, io.Reader, io.Writer, ...string) error {
			return errors.New("script blew up")
		},
	}
	if err := runCreateWithBinding(createAgentArgs("lcvm"), bindCreateFake(p)); err != nil {
		t.Fatalf("create with a failing lifecycle script returned %v, want success", err)
	}
}
