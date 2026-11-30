package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lullabot/sandbar/internal/drupalorg"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/vm"
)

// publish_destination_test.go drives doPublish end to end over the REAL
// guest scripts (run against a real git checkout standing in for the guest)
// and the REAL liveDestPublisher (pointed at an httptest stand-in for
// git.drupalcode.org), so what it asserts is the request that would carry the
// workstation's account-wide drupal.org token — not an intermediate value.
//
// The checkout's origin remote is guest-controlled: anything running in the
// VM can rewrite it. These tests pin that a remote rewritten to name some
// other module's issue fork does not, on its own, decide where the host
// writes.

// publishFakeGitLab models just enough of git.drupalcode.org for one
// publication onto any issue fork, recording every authenticated write.
type publishFakeGitLab struct {
	baseTip  string
	mu       sync.Mutex
	writes   []string // "POST <escaped path>" of every request carrying PRIVATE-TOKEN
	requests []string
}

func (f *publishFakeGitLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4")
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+path)
	if r.Header.Get("PRIVATE-TOKEN") != "" {
		f.writes = append(f.writes, r.Method+" "+path)
	}
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }

	// "/projects/<ns>%2F<name>[/rest]"
	rest, ok := strings.CutPrefix(path, "/projects/")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		reply(map[string]string{"message": "404 Not Found"})
		return
	}
	project, sub, _ := strings.Cut(rest, "/")
	project = strings.ReplaceAll(project, "%2F", "/")

	switch {
	case strings.HasPrefix(project, "issue/") && sub == "" && r.Method == http.MethodGet:
		// Any issue fork exists, as it would for any real issue someone has
		// opened a fork on. Its parent is the module its name embeds.
		module := strings.TrimPrefix(project, "issue/")
		module = module[:strings.LastIndex(module, "-")]
		reply(map[string]any{
			"id":             500,
			"default_branch": "1.0.x",
			"forked_from_project": map[string]any{
				"id": 42, "path_with_namespace": "project/" + module, "default_branch": "1.0.x",
			},
		})
	case strings.HasPrefix(project, "project/") && strings.HasPrefix(sub, "repository/branches/"):
		reply(map[string]any{"name": "1.0.x", "commit": map[string]string{"id": f.baseTip}})
	case strings.HasPrefix(project, "issue/") && strings.HasPrefix(sub, "repository/branches/"):
		reply(map[string]any{"name": strings.TrimPrefix(sub, "repository/branches/")})
	case sub == "repository/commits" && r.Method == http.MethodGet:
		reply([]any{})
	case sub == "merge_requests" && r.Method == http.MethodGet:
		reply([]any{})
	case sub == "repository/commits" && r.Method == http.MethodPost:
		reply(map[string]string{"id": "f00dfeedf00dfeedf00dfeedf00dfeedf00dfeed"})
	case sub == "merge_requests" && r.Method == http.MethodPost:
		reply(map[string]any{"iid": 1, "web_url": "https://git.drupalcode.example/" + project + "/-/merge_requests/1"})
	default:
		w.WriteHeader(http.StatusNotFound)
		reply(map[string]string{"message": "404 Not Found"})
	}
}

func (f *publishFakeGitLab) authenticatedWrites() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...)
}

// publishGuestCheckout builds the checkout an agent left behind: a branch
// tracking its fork, one new commit on top, and an origin remote the guest
// has rewritten to originURL. It returns the checkout path and the base
// commit (standing in for the canonical project's base-branch tip).
func publishGuestCheckout(t *testing.T, originURL string) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	home := t.TempDir()
	// The guest scripts run as child processes of this test, so the git
	// identity and config isolation go through the process environment.
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig-absent"))
	t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(home, ".gitconfig-absent-system"))
	t.Setenv("GIT_AUTHOR_NAME", "Dev Eloper")
	t.Setenv("GIT_AUTHOR_EMAIL", "dev@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Dev Eloper")
	t.Setenv("GIT_COMMITTER_EMAIL", "dev@example.com")
	// The post-publish sync runs a real `git fetch` against the checkout's
	// remote, which names git.drupalcode.org. Only local transports are
	// allowed, so that fetch fails here instead of reaching the network.
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_SSH_COMMAND", "false")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")

	dir := filepath.Join(home, "mymodule")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", "mymodule-3600001")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("commit", "-q", "-m", "base")
	base := git("rev-parse", "HEAD")
	git("remote", "add", "origin", originURL)
	git("update-ref", "refs/remotes/origin/mymodule-3600001", base)
	if err := os.WriteFile(filepath.Join(dir, "payload.php"), []byte("<?php // agent-authored\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "payload.php")
	git("commit", "-q", "-m", "Agent-authored change")
	return dir, base
}

// guestRunner runs every guest expression locally in the checkout, which is
// what provider.RunCaptured does over limactl/ssh for a real VM.
func guestRunner() *providerfake.Provider {
	return &providerfake.Provider{
		RunArgvFunc: func(_ vm.VM, workdir, expr string) []string {
			return []string{"bash", "-c", `cd -- "$1" && exec bash -c "$2"`, "guest", workdir, expr}
		},
	}
}

// recordedMyModule is the clone URL the host recorded when it created the
// VM in these tests: the canonical mymodule repository.
const recordedMyModule = "https://git.drupalcode.org/project/mymodule.git"

// publishHarness isolates host state, writes a throwaway drupal.org token,
// builds the guest checkout with originURL as its remote, and returns a real
// liveDestPublisher pointed at a fake git.drupalcode.org.
func publishHarness(t *testing.T, originURL string) (string, *liveDestPublisher, *publishFakeGitLab, *countingRunner) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	if err := os.MkdirAll(filepath.Join(cfgHome, "sandbar"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgHome, "sandbar", "drupalorg.token"), []byte("test-pat-not-real\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	path, base := publishGuestCheckout(t, originURL)

	gl := &publishFakeGitLab{baseTip: base}
	srv := httptest.NewServer(gl)
	t.Cleanup(srv.Close)
	client, err := drupalorg.New(drupalorg.Config{BaseURL: srv.URL + "/api/v4", IssueBaseURL: srv.URL + "/api-d7"})
	if err != nil {
		t.Fatal(err)
	}
	return path, &liveDestPublisher{client: client, pub: drupalorg.NewPublisher(client)}, gl, &countingRunner{}
}

// countingRunner wraps guestRunner and counts guest commands, so a test can
// assert that a refusal happened before the guest was read at all.
type countingRunner struct {
	mu    sync.Mutex
	calls int
}

func (c *countingRunner) provider() *providerfake.Provider {
	inner := guestRunner()
	return &providerfake.Provider{
		RunArgvFunc: func(v vm.VM, workdir, expr string) []string {
			c.mu.Lock()
			c.calls++
			c.mu.Unlock()
			return inner.RunArgvFunc(v, workdir, expr)
		},
	}
}

func (f *publishFakeGitLab) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// TestDoPublishGuestRemoteDoesNotChooseDestinationUnattended is a guest that
// rewrote its checkout's origin remote to another module's issue fork, and an
// operator who passes --yes without an ISSUE, as a script would. Nothing but
// the guest's remote would name the destination and nobody would look at it,
// so the publish must be refused before the guest is read or drupal.org is
// asked anything, and so before any request carrying the token.
func TestDoPublishGuestRemoteDoesNotChooseDestinationUnattended(t *testing.T) {
	path, dp, gl, guest := publishHarness(t, "https://git.drupalcode.org/issue/victim_module-3999999.git")

	var stdout strings.Builder
	runErr := doPublish(context.Background(), &stdout, strings.NewReader(""), false,
		providerCollector{p: guest.provider()}, dp, vm.VM{Name: "dev", Status: "Running"},
		path, 0 /* no ISSUE given */, recordedMyModule, true /* --yes */, false)

	if runErr == nil {
		t.Fatal("doPublish published with --yes and no ISSUE; want a refusal")
	}
	for _, want := range []string{"--yes", "ISSUE"} {
		if !strings.Contains(runErr.Error(), want) {
			t.Errorf("refusal %q does not mention %q", runErr.Error(), want)
		}
	}
	if w := gl.authenticatedWrites(); len(w) != 0 {
		t.Errorf("authenticated writes were sent despite the refusal:\n  %s", strings.Join(w, "\n  "))
	}
	if n := gl.requestCount(); n != 0 {
		t.Errorf("%d request(s) reached drupal.org before the refusal; want none", n)
	}
	if guest.calls != 0 {
		t.Errorf("%d guest command(s) ran before the refusal; want none", guest.calls)
	}
}

// TestRunPublishRefusesYesWithoutIssueAtTheArgvBoundary pins that the CLI
// entry point refuses, in every spelling of the flag, before it looks for a
// token, a profile or a VM.
func TestRunPublishRefusesYesWithoutIssueAtTheArgvBoundary(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // no token: a later check would fail differently
	for _, args := range [][]string{
		{"dev", "/home/u/mymodule", "--yes"},
		{"--yes", "dev", "/home/u/mymodule"},
		{"-yes", "dev", "/home/u/mymodule"},
		{"--yes=true", "dev", "/home/u/mymodule"},
	} {
		err := runPublish(args)
		if err == nil || !strings.Contains(err.Error(), "refusing --yes without an ISSUE") {
			t.Errorf("runPublish(%q) = %v; want the --yes-without-ISSUE refusal", args, err)
		}
	}
}

// TestDoPublishYesWithExplicitIssuePublishes is the unattended path that
// stays supported: the operator typed the ISSUE, so the fork is
// issue/<module>-<ISSUE> whatever else the remote says.
func TestDoPublishYesWithExplicitIssuePublishes(t *testing.T) {
	path, dp, gl, guest := publishHarness(t, "https://git.drupalcode.org/issue/mymodule-3600001.git")

	var stdout strings.Builder
	if err := doPublish(context.Background(), &stdout, strings.NewReader(""), false,
		providerCollector{p: guest.provider()}, dp, vm.VM{Name: "dev", Status: "Running"},
		path, 3600001, recordedMyModule, true, false); err != nil {
		t.Fatalf("doPublish: %v\n%s", err, stdout.String())
	}
	want := []string{
		"POST /projects/issue%2Fmymodule-3600001/repository/commits",
		"POST /projects/issue%2Fmymodule-3600001/merge_requests",
	}
	if got := gl.authenticatedWrites(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("authenticated writes = %q, want %q", got, want)
	}
	if strings.Contains(stdout.String(), "Warning:") {
		t.Errorf("confirmation warns although the module matches the recorded project:\n%s", stdout.String())
	}
}

// TestDoPublishInteractiveDerivesIssueAndWarnsOnModuleMismatch is the
// interactive path without an ISSUE: it still prompts, announces the issue it
// read from the remote, names the other module's fork, and, because the VM
// was created for mymodule, warns that the module differs. Declining writes
// nothing.
func TestDoPublishInteractiveDerivesIssueAndWarnsOnModuleMismatch(t *testing.T) {
	path, dp, gl, guest := publishHarness(t, "git@git.drupal.org:issue/victim_module-3999999.git")

	var stdout strings.Builder
	if err := doPublish(context.Background(), &stdout, strings.NewReader("n\n"), true,
		providerCollector{p: guest.provider()}, dp, vm.VM{Name: "dev", Status: "Running"},
		path, 0, recordedMyModule, false, false); err != nil {
		t.Fatalf("doPublish: %v", err)
	}
	out := stdout.String()
	for _, want := range []string{
		"issue 3999999, read from this checkout's remote",
		"Destination: issue/victim_module-3999999",
		"Merge request target: project/victim_module",
		"Warning: this VM was created for project/mymodule, but this destination's module, victim_module, comes from the checkout's remote.",
		"Publish the above to drupal.org? [y/N]",
		"declined",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if w := gl.authenticatedWrites(); len(w) != 0 {
		t.Errorf("declined publish still wrote: %v", w)
	}
}

// TestDoPublishNoWarningWithoutRecordedDrupalProject covers a VM with no
// recorded drupal.org project: nothing recorded, or a non-drupal.org one.
func TestDoPublishNoWarningWithoutRecordedDrupalProject(t *testing.T) {
	for _, recorded := range []string{"", "https://github.com/example/site.git"} {
		path, dp, _, guest := publishHarness(t, "https://git.drupalcode.org/issue/victim_module-3999999.git")
		var stdout strings.Builder
		if err := doPublish(context.Background(), &stdout, strings.NewReader("n\n"), true,
			providerCollector{p: guest.provider()}, dp, vm.VM{Name: "dev", Status: "Running"},
			path, 0, recorded, false, false); err != nil {
			t.Fatalf("doPublish (recorded %q): %v", recorded, err)
		}
		if strings.Contains(stdout.String(), "Warning:") {
			t.Errorf("recorded %q: confirmation warns with no recorded drupal.org project:\n%s", recorded, stdout.String())
		}
	}
}
