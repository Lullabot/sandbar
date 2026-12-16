package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// fakeSecretStore is an in-memory secretStore: enough to see what the CLI
// writes to the host store and what it hands the guest, with no XDG data dir
// involved.
type fakeSecretStore struct {
	scopes  map[string]map[string]string // directory scope -> KEY -> VALUE
	setErr  error
	setCall int
}

func newFakeSecretStore() *fakeSecretStore {
	return &fakeSecretStore{scopes: map[string]map[string]string{}}
}

func (f *fakeSecretStore) Get(_ string, _ registry.Scope) map[string]string {
	out := map[string]string{}
	for k, v := range f.scopes[""] {
		out[k] = v
	}
	return out
}

func (f *fakeSecretStore) Set(_ string, _ registry.Scope, pairs map[string]string) error {
	f.setCall++
	if f.setErr != nil {
		return f.setErr
	}
	cp := map[string]string{}
	for k, v := range pairs {
		cp[k] = v
	}
	f.scopes[""] = cp
	return nil
}

func (f *fakeSecretStore) GetAll(_ string, _ registry.Scope) map[string]map[string]string {
	out := map[string]map[string]string{}
	for scope, pairs := range f.scopes {
		cp := map[string]string{}
		for k, v := range pairs {
			cp[k] = v
		}
		out[scope] = cp
	}
	return out
}

func (f *fakeSecretStore) SetAll(_ string, _ registry.Scope, scopes map[string]map[string]string) error {
	f.setCall++
	if f.setErr != nil {
		return f.setErr
	}
	f.scopes = scopes
	return nil
}

func TestSettleSecretsSeedsScopedGitLabToken(t *testing.T) {
	store := newFakeSecretStore()
	store.scopes[""] = map[string]string{"GH_TOKEN": "github-token"}
	store.scopes["git.example.test/group"] = map[string]string{"OTHER": "kept"}
	applied := captureApply(t, nil)
	cfg := vm.CreateConfig{Name: "web", User: "ada", CloneURL: "https://git.example.test/group/repo.git", CloneForge: "gitlab", CloneToken: "gitlab-token"}
	settleSecretsIn(context.Background(), nil, store, registry.LocalScope, cfg, io.Discard)
	if got := store.scopes["git.example.test/group"]["GITLAB_TOKEN"]; got != "gitlab-token" {
		t.Errorf("scoped GitLab token = %q", got)
	}
	if got := store.scopes["git.example.test/group"]["OTHER"]; got != "kept" {
		t.Errorf("existing scoped secret = %q", got)
	}
	if got := store.scopes[""]["GH_TOKEN"]; got != "github-token" {
		t.Errorf("global GitHub token = %q", got)
	}
	if got := applied.scopes["git.example.test/group"]["GITLAB_TOKEN"]; got != "gitlab-token" {
		t.Errorf("applied GitLab token = %q", got)
	}
}

// An Enterprise Server token is only for its own host, so it must not be saved
// VM-wide beside (or over) a github.com token.
func TestSettleSecretsSeedsScopedEnterpriseServerToken(t *testing.T) {
	store := newFakeSecretStore()
	store.scopes[""] = map[string]string{"GH_TOKEN": "github-token"}
	applied := captureApply(t, nil)
	cfg := vm.CreateConfig{Name: "web", User: "ada", CloneURL: "https://ghes.example.test/org/repo.git", CloneForge: "github", CloneToken: "server-token"}
	settleSecretsIn(context.Background(), nil, store, registry.LocalScope, cfg, io.Discard)
	for name, scopes := range map[string]map[string]map[string]string{"stored": store.scopes, "applied": applied.scopes} {
		if got := scopes["ghes.example.test/org"]["GH_ENTERPRISE_TOKEN"]; got != "server-token" {
			t.Errorf("%s scoped token = %q", name, got)
		}
		if len(scopes[""]) != 1 || scopes[""]["GH_TOKEN"] != "github-token" {
			t.Errorf("%s global secrets changed", name)
		}
	}
}

// captureApply swaps the guest-apply seam for the duration of a test and
// returns what it was called with.
type applyCall struct {
	name, user string
	scopes     map[string]map[string]string
	called     bool
}

func captureApply(t *testing.T, err error) *applyCall {
	t.Helper()
	got := &applyCall{}
	prev := guestSecretsApplier
	guestSecretsApplier = func(_ context.Context, _ provider.Provider, name, user string, scopes map[string]map[string]string, _ io.Writer) error {
		got.called, got.name, got.user, got.scopes = true, name, user, scopes
		return err
	}
	t.Cleanup(func() { guestSecretsApplier = prev })
	return got
}

// TestSettleSecretsSeedsTheCloneToken is the create half of CLI/TUI parity: the
// token passed for the clone becomes the VM's GH_TOKEN secret, so it can be
// rotated later from the secrets editor without a rebuild. The TUI has always
// done this with the create form's token; the headless path recorded nothing,
// so the same VM built from the CLI had no secret to edit.
func TestSettleSecretsSeedsTheCloneToken(t *testing.T) {
	store := newFakeSecretStore()
	applied := captureApply(t, nil)

	cfg := vm.CreateConfig{Name: "web", User: "ada", CloneURL: "https://github.com/acme/web", CloneToken: "ghp_secret"}
	settleSecretsIn(context.Background(), nil, store, registry.LocalScope, cfg, io.Discard)

	if got := store.scopes[""]["GH_TOKEN"]; got != "ghp_secret" {
		t.Errorf("GH_TOKEN in the host store = %q, want the clone token", got)
	}
	if !applied.called {
		t.Fatal("the VM's secrets were never applied to the guest")
	}
	if applied.name != "web" || applied.user != "ada" {
		t.Errorf("applied to %q as %q, want web as ada", applied.name, applied.user)
	}
	if applied.scopes[""]["GH_TOKEN"] != "ghp_secret" {
		t.Errorf("the guest apply did not carry the freshly seeded token: %v", applied.scopes)
	}
}

// TestSettleSecretsAppliesExistingSecretsWithoutAToken is the reset half: a
// rebuilt VM comes up with none of the secrets the old one had, and nothing
// else will write them until its next start. `sandbar create --recreate` skipped
// this entirely, so a recreated VM silently lost its secrets until someone
// happened to start it from the TUI.
func TestSettleSecretsAppliesExistingSecretsWithoutAToken(t *testing.T) {
	store := newFakeSecretStore()
	store.scopes[""] = map[string]string{"GH_TOKEN": "already-here", "OTHER": "x"}
	applied := captureApply(t, nil)

	cfg := vm.CreateConfig{Name: "web", User: "ada"} // no --clone-token
	settleSecretsIn(context.Background(), nil, store, registry.LocalScope, cfg, io.Discard)

	if store.setCall != 0 {
		t.Errorf("no token was passed, so nothing should have been written to the store (Set called %d times)", store.setCall)
	}
	if !applied.called {
		t.Fatal("a reset must push the VM's stored secrets into the rebuilt guest")
	}
	if applied.scopes[""]["GH_TOKEN"] != "already-here" || applied.scopes[""]["OTHER"] != "x" {
		t.Errorf("the guest apply did not carry the stored secrets: %v", applied.scopes)
	}
}

// TestSettleSecretsFailureIsAWarning: the VM is already up by this point. A
// secret that could not be written is worth saying loudly and is not worth
// reporting as a failed build — which would invite a retry of the whole thing.
func TestSettleSecretsFailureIsAWarning(t *testing.T) {
	store := newFakeSecretStore()
	store.setErr = errors.New("store is read-only")
	captureApply(t, errors.New("guest unreachable"))

	var out strings.Builder
	cfg := vm.CreateConfig{Name: "web", User: "ada", CloneURL: "https://github.com/acme/web", CloneToken: "ghp_secret"}
	settleSecretsIn(context.Background(), nil, store, registry.LocalScope, cfg, &out)

	for _, want := range []string{"token could not be saved", "secrets were not applied"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q; got:\n%s", want, out.String())
		}
	}
}

// TestSettleSecretsDefaultsTheGuestUser: a config with no recorded user (an old
// index entry) still applies as SOMEONE — the host user, matching how every
// other entrypoint defaults it — rather than shelling out as an empty account.
func TestSettleSecretsDefaultsTheGuestUser(t *testing.T) {
	applied := captureApply(t, nil)
	settleSecretsIn(context.Background(), nil, newFakeSecretStore(), registry.LocalScope, vm.CreateConfig{Name: "web"}, io.Discard)

	if applied.user == "" {
		t.Error("secrets were applied as an empty user")
	}
	if applied.user != vm.HostUser() {
		t.Errorf("applied as %q, want the host user %q", applied.user, vm.HostUser())
	}
}

// TestSettleSecretsLeavesANewerStoreFileUntouched drives the real store: a
// secrets file from a newer sandbar fails to load, settleSecrets carries on
// with the store it was handed, and its save of the clone token must refuse
// rather than replace every VM's saved secrets.
func TestSettleSecretsLeavesANewerStoreFileUntouched(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	path := filepath.Join(dir, "sandbar", "secrets.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	newer := []byte(`{"version":99,"scopes":[{"provider":"lima","vms":{"web":{"":{"GH_TOKEN":"keep-me"}}}}]}`)
	if err := os.WriteFile(path, newer, 0o600); err != nil {
		t.Fatal(err)
	}
	captureApply(t, nil)

	var out strings.Builder
	cfg := vm.CreateConfig{Name: "other", User: "ada", CloneURL: "https://github.com/acme/web", CloneToken: "ghp_new"}
	settleSecrets(context.Background(), nil, registry.LocalScope, cfg, &out)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newer) {
		t.Fatalf("secrets file was rewritten:\n got %s\nwant %s", got, newer)
	}
	if !strings.Contains(out.String(), "token could not be saved") {
		t.Errorf("want a warning that the token was not saved; got:\n%s", out.String())
	}
}
