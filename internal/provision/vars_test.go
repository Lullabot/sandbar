package provision

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/vm"
	"gopkg.in/yaml.v3"
)

// fullConfig is a CreateConfig with every identity/optional field populated, so
// the phase-gating assertions prove keys are omitted by phase, not merely
// because the source field was empty.
func fullConfig() vm.CreateConfig {
	return vm.CreateConfig{
		Name:       "claude",
		BaseName:   "sandbar-base",
		User:       "andrew",
		GitName:    "Andrew Berry",
		GitEmail:   "andrew@example.com",
		Memory:     "8GiB",
		Disk:       "100GiB",
		Domain:     "lan",
		Locale:     "en_US.UTF-8",
		Timezone:   "America/Toronto",
		CPUs:       4,
		CloneURL:   "https://github.com/example/repo.git",
		CloneToken: `tok"en\with-specials`,
		WithClaude: true,
		WithDDEV:   true,
		WithGo:     true,
		WithJava:   true,
	}
}

func parseVars(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatalf("extra-vars is not valid YAML: %v\n%s", err, data)
	}
	return m
}

func TestBuildExtraVars_PreservationSignals(t *testing.T) {
	cfg := fullConfig()
	for _, tc := range []struct {
		name                 string
		opts                 PreservationVars
		wantHome, wantAgents bool
	}{
		{"fresh", PreservationVars{FreshClone: true}, false, false},
		{"preserved home and agents", PreservationVars{FreshClone: true, Home: true, Agents: true}, true, true},
		{"preserved agents only", PreservationVars{FreshClone: true, Agents: true}, false, true},
		{"golden template clone", PreservationVars{}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := BuildExtraVars(cfg, "finalize", cfg.Name, GuestTarget{Type: profiles.TypeLocal}, false, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			vars := parseVars(t, data)
			if (vars["sand_fresh_clone"] == true) != tc.opts.FreshClone || (vars["sand_preserved_home"] == true) != tc.wantHome || (vars["sand_preserved_agents"] == true) != tc.wantAgents {
				t.Fatalf("preservation vars = %+v", vars)
			}
		})
	}
	data, err := BuildExtraVars(cfg, "full", cfg.Name, GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatal(err)
	}
	if vars := parseVars(t, data); vars["sand_fresh_clone"] != nil || vars["sand_preserved_home"] != nil {
		t.Fatalf("full reapply claimed a fresh clone: %+v", vars)
	}
}

func TestBuildExtraVars_BasePhase(t *testing.T) {
	cfg := fullConfig()
	data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)

	// Always-present keys.
	if m["user_name"] != "andrew" {
		t.Errorf("user_name = %v, want andrew", m["user_name"])
	}
	if m["base_hostname"] != "sandbar-base" {
		t.Errorf("base_hostname = %v, want sandbar-base", m["base_hostname"])
	}
	if m["provision_phase"] != "base" {
		t.Errorf("provision_phase = %v, want base", m["provision_phase"])
	}
	// samba_enabled must be present AND false (a missing key would also read as
	// nil, so assert the type/value explicitly).
	v, ok := m["samba_enabled"]
	if !ok {
		t.Fatalf("samba_enabled missing; want false")
	}
	if b, ok := v.(bool); !ok || b {
		t.Errorf("samba_enabled = %v (%T), want bool false", v, v)
	}

	// The base image is identity-free: no git identity or project-clone keys,
	// even though the config carries them.
	for _, k := range []string{"user_git_user_name", "user_git_user_email", "project_clone_url", "project_clone_token"} {
		if _, ok := m[k]; ok {
			t.Errorf("base phase unexpectedly emitted %q", k)
		}
	}

	// The tool-set booleans are emitted for the base phase — that is where the
	// tools are installed — as real bools, unconditionally (the samba_enabled
	// precedent), not gated on being non-default like the docker-proxy vars.
	for key, want := range map[string]bool{
		"toolset_ddev": true,
		"toolset_go":   true,
		"toolset_java": true,
	} {
		v, ok := m[key]
		if !ok {
			t.Fatalf("%s missing; want %v", key, want)
		}
		if b, ok := v.(bool); !ok || b != want {
			t.Errorf("%s = %v (%T), want bool %v", key, v, v, want)
		}
	}
}

// TestBuildExtraVars_ToolsetReflectsConfig proves the emitted booleans track
// cfg, not a hardcoded true — a config with one tool deselected must emit
// that one as false while the others stay true.
func TestBuildExtraVars_ToolsetReflectsConfig(t *testing.T) {
	cfg := fullConfig()
	cfg.WithJava = false
	data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)

	if v, ok := m["toolset_java"].(bool); !ok || v {
		t.Errorf("toolset_java = %v, want false", m["toolset_java"])
	}
	if _, ok := m["toolset_claude"]; ok {
		t.Errorf("base must not emit coding-agent selections")
	}
	if v, ok := m["toolset_ddev"].(bool); !ok || !v {
		t.Errorf("toolset_ddev = %v, want true", m["toolset_ddev"])
	}
	if v, ok := m["toolset_go"].(bool); !ok || !v {
		t.Errorf("toolset_go = %v, want true", m["toolset_go"])
	}
}

// TestBuildExtraVars_ClaudeCanBeDeselected: toolset_claude=false is what gates
// the claude-code role off in site.yml, so this value must keep reaching the
// per-VM finalize pass even though the role default is also safely off.
func TestBuildExtraVars_ClaudeCanBeDeselected(t *testing.T) {
	cfg := fullConfig()
	cfg.WithClaude = false
	data, err := BuildExtraVars(cfg, "finalize", "myhost", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)

	if v, ok := m["toolset_claude"].(bool); !ok || v {
		t.Errorf("toolset_claude = %v, want false", m["toolset_claude"])
	}
	if v, ok := m["toolset_opencode"].(bool); !ok || v {
		t.Errorf("toolset_opencode = %v, want false", m["toolset_opencode"])
	}
}

// TestBuildExtraVars_ToolsetOmittedOnFinalize: the tools are installed only
// in the base phase, so emitting the toolset vars for finalize too would be
// dead weight at best and, if any role read them without checking phase, a
// source of drift at worst.
func TestBuildExtraVars_ToolsetOmittedOnFinalize(t *testing.T) {
	cfg := fullConfig()
	data, err := BuildExtraVars(cfg, "finalize", "myhost", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)
	for _, k := range []string{"toolset_ddev", "toolset_go", "toolset_java"} {
		if _, ok := m[k]; ok {
			t.Errorf("finalize phase unexpectedly emitted %q", k)
		}
	}
}

// TestBuildExtraVars_CodexCanBeSelected: the inverse of
// TestBuildExtraVars_ClaudeCanBeDeselected — codex defaults off, so this
// proves toolset_codex=true is emitted (and the other tools are unaffected)
// when a user opts in, gating the codex install task on in site.yml.
func TestBuildExtraVars_CodexCanBeSelected(t *testing.T) {
	cfg := fullConfig()
	cfg.WithCodex = true
	data, err := BuildExtraVars(cfg, "finalize", "myhost", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)

	if v, ok := m["toolset_codex"].(bool); !ok || !v {
		t.Errorf("toolset_codex = %v, want true", m["toolset_codex"])
	}
	if v, ok := m["toolset_claude"].(bool); !ok || !v {
		t.Errorf("toolset_claude = %v, want true", m["toolset_claude"])
	}
}

func TestBuildExtraVars_FinalizePhase(t *testing.T) {
	cfg := fullConfig()
	cfg.DockerProxyHost = "proxy.lan:5000"
	data, err := BuildExtraVars(cfg, "finalize", "myhost", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)

	if m["base_hostname"] != "myhost" {
		t.Errorf("base_hostname = %v, want myhost", m["base_hostname"])
	}
	if m["provision_phase"] != "finalize" {
		t.Errorf("provision_phase = %v, want finalize", m["provision_phase"])
	}

	// Git identity appears for non-base phases.
	if m["user_git_user_name"] != "Andrew Berry" {
		t.Errorf("user_git_user_name = %v, want Andrew Berry", m["user_git_user_name"])
	}
	if m["user_git_user_email"] != "andrew@example.com" {
		t.Errorf("user_git_user_email = %v, want andrew@example.com", m["user_git_user_email"])
	}

	// Project clone vars appear, and the token (which contains a double quote and
	// a backslash) round-trips exactly — proving yaml.v3 quoted it correctly.
	if m["project_clone_url"] != "https://github.com/example/repo.git" {
		t.Errorf("project_clone_url = %v", m["project_clone_url"])
	}
	if got := m["project_clone_token"]; got != cfg.CloneToken {
		t.Errorf("project_clone_token = %q, want %q (quoting must round-trip)", got, cfg.CloneToken)
	}

	// Docker proxy vars are gated on DockerProxyHost.
	if v, ok := m["devtools_docker_registry_proxy_enabled"].(bool); !ok || !v {
		t.Errorf("devtools_docker_registry_proxy_enabled = %v, want true", m["devtools_docker_registry_proxy_enabled"])
	}
	if m["devtools_docker_registry_proxy_host"] != "proxy.lan:5000" {
		t.Errorf("devtools_docker_registry_proxy_host = %v", m["devtools_docker_registry_proxy_host"])
	}
}

func TestBuildExtraVars_NoDockerProxyByDefault(t *testing.T) {
	cfg := fullConfig() // DockerProxyHost empty
	data, err := BuildExtraVars(cfg, "finalize", "myhost", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)
	for _, k := range []string{"devtools_docker_registry_proxy_enabled", "devtools_docker_registry_proxy_host"} {
		if _, ok := m[k]; ok {
			t.Errorf("unexpected %q when DockerProxyHost is empty", k)
		}
	}
}

// TestBuildExtraVars_AptUpgradeOmittedByDefault: a plain base build/re-apply
// (aptUpgrade=false) must never emit base_apt_upgrade — roles/base/tasks/main.yml
// defaults it to false, but this pins the Go side of that contract too, so a
// cold base build never gets a second apt pass (the "one apt pass" property).
func TestBuildExtraVars_AptUpgradeOmittedByDefault(t *testing.T) {
	cfg := fullConfig()
	data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)
	if _, ok := m["base_apt_upgrade"]; ok {
		t.Errorf("base_apt_upgrade unexpectedly emitted when aptUpgrade=false: %v", m["base_apt_upgrade"])
	}
}

// TestBuildExtraVars_AptUpgradeEmittedOnRefresh: the base self-refresh run
// (aptUpgrade=true, base phase) must emit base_apt_upgrade: true — the only
// signal roles/base/tasks/main.yml's "Upgrade all apt packages" task is gated
// on.
func TestBuildExtraVars_AptUpgradeEmittedOnRefresh(t *testing.T) {
	cfg := fullConfig()
	data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal}, true)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)
	if v, ok := m["base_apt_upgrade"].(bool); !ok || !v {
		t.Errorf("base_apt_upgrade = %v, want bool true", m["base_apt_upgrade"])
	}
}

// TestBuildExtraVars_AptUpgradeIgnoredOnFinalize: aptUpgrade must have no
// effect outside the base phase — a clone's finalize pass never upgrades, even
// if a caller passed aptUpgrade=true by mistake.
func TestBuildExtraVars_AptUpgradeIgnoredOnFinalize(t *testing.T) {
	cfg := fullConfig()
	data, err := BuildExtraVars(cfg, "finalize", "myhost", GuestTarget{Type: profiles.TypeLocal}, true)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	m := parseVars(t, data)
	if _, ok := m["base_apt_upgrade"]; ok {
		t.Errorf("finalize phase unexpectedly emitted base_apt_upgrade: %v", m["base_apt_upgrade"])
	}
}

// The timezone is the one guest-identity var that is NOT phase-gated: the base
// needs it, and finalize needs it too so a clone taken from a base that
// predates the setting (or from a host that has since moved) still lands in the
// right zone. Assert every phase, because the whole point is that none of them
// skips it.
func TestBuildExtraVars_TimezoneEmittedInEveryPhase(t *testing.T) {
	for _, phase := range []string{"base", "finalize", "full"} {
		t.Run(phase, func(t *testing.T) {
			data, err := BuildExtraVars(fullConfig(), phase, "claude", GuestTarget{Type: profiles.TypeLocal}, false)
			if err != nil {
				t.Fatalf("BuildExtraVars: %v", err)
			}
			if got := parseVars(t, data)["base_timezone"]; got != "America/Toronto" {
				t.Errorf("base_timezone = %v, want America/Toronto", got)
			}
		})
	}
}

// An unset Timezone must emit NOTHING rather than an empty string: roles/base's
// own Etc/UTC default is the intended fallback, and `base_timezone: ""` would
// override it with a name that fails the guest's zoneinfo assert.
func TestBuildExtraVars_TimezoneOmittedWhenUnset(t *testing.T) {
	cfg := fullConfig()
	cfg.Timezone = ""
	data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	if _, ok := parseVars(t, data)["base_timezone"]; ok {
		t.Error("base_timezone present for an empty cfg.Timezone; want the key omitted so the role default stands")
	}
}

// DefaultCreateConfig must stay a PURE defaults accessor — no filesystem I/O —
// because the board calls it once per VM just to read .BaseName. Host detection
// therefore lives at the two provisioning entrypoints, not here, and this test
// pins that: a TZ the process is running under must NOT leak in.
func TestBuildExtraVars_DefaultConfigDoesNotDetectHostTimezone(t *testing.T) {
	t.Setenv("TZ", "Australia/Sydney")
	cfg := vm.DefaultCreateConfig()
	cfg.User = "andrew"
	data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars: %v", err)
	}
	if got := parseVars(t, data)["base_timezone"]; got != vm.FallbackTimezone {
		t.Errorf("base_timezone = %v, want %q — DefaultCreateConfig must not read the host", got, vm.FallbackTimezone)
	}
}

// base_timezone_required is what stops a DETECTED zone the guest lacks from
// failing an otherwise-fine create, so its two states have to survive the
// round trip as real YAML bools rather than being dropped or stringified.
func TestBuildExtraVars_TimezoneRequiredTracksExplicitFlag(t *testing.T) {
	for _, explicit := range []bool{true, false} {
		cfg := fullConfig()
		cfg.TimezoneExplicit = explicit
		data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal}, false)
		if err != nil {
			t.Fatalf("BuildExtraVars: %v", err)
		}
		v, ok := parseVars(t, data)["base_timezone_required"]
		if !ok {
			t.Fatalf("base_timezone_required missing for TimezoneExplicit=%v", explicit)
		}
		if b, ok := v.(bool); !ok || b != explicit {
			t.Errorf("base_timezone_required = %v (%T), want bool %v", v, v, explicit)
		}
	}
}

// TestBuildExtraVars_VMIdentityOnlyOutsideBase: the agent-context role writes
// the VM's name and profile type into a reference file, because neither is
// discoverable from inside the guest. They are per-VM facts, so the shared,
// identity-free base must never receive them.
func TestBuildExtraVars_VMIdentityOnlyOutsideBase(t *testing.T) {
	cfg := fullConfig()
	cfg.Hostname = "custom-host"
	for _, phase := range []string{"finalize", "full"} {
		data, err := BuildExtraVars(cfg, phase, cfg.EffectiveHostname(), GuestTarget{Type: profiles.TypeProxmox}, false)
		if err != nil {
			t.Fatalf("BuildExtraVars(%s): %v", phase, err)
		}
		m := parseVars(t, data)
		if m["sandbar_vm_name"] != "claude" {
			t.Errorf("%s: sandbar_vm_name = %v, want the VM name, not its hostname", phase, m["sandbar_vm_name"])
		}
		if m["sandbar_profile_type"] != "proxmox" {
			t.Errorf("%s: sandbar_profile_type = %v, want proxmox", phase, m["sandbar_profile_type"])
		}
	}

	data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars(base): %v", err)
	}
	m := parseVars(t, data)
	for _, k := range []string{"sandbar_vm_name", "sandbar_profile_type"} {
		if _, ok := m[k]; ok {
			t.Errorf("base phase unexpectedly emitted %q", k)
		}
	}
}

// TestBuildExtraVars_SkipDiskFlush: the profile's setting reaches finalize
// and full as an explicit boolean either way, so the role can remove a rule
// as well as add one, and never reaches the shared base image.
func TestBuildExtraVars_SkipDiskFlush(t *testing.T) {
	cfg := fullConfig()
	for _, phase := range []string{"finalize", "full"} {
		for _, want := range []bool{true, false} {
			data, err := BuildExtraVars(cfg, phase, "claude", GuestTarget{Type: profiles.TypeLocal, SkipDiskFlush: want}, false)
			if err != nil {
				t.Fatalf("BuildExtraVars(%s): %v", phase, err)
			}
			got, ok := parseVars(t, data)["sand_skip_disk_flush"]
			if !ok || got != want {
				t.Errorf("%s with SkipDiskFlush=%v: sand_skip_disk_flush = %v (present %v), want %v", phase, want, got, ok, want)
			}
		}
	}

	data, err := BuildExtraVars(cfg, "base", "sandbar-base", GuestTarget{Type: profiles.TypeLocal, SkipDiskFlush: true}, false)
	if err != nil {
		t.Fatalf("BuildExtraVars(base): %v", err)
	}
	if _, ok := parseVars(t, data)["sand_skip_disk_flush"]; ok {
		t.Error("base phase emitted sand_skip_disk_flush; the shared image must not carry a profile's setting")
	}
}

// TestProvisionerSendsSkipDiskFlushToGuest: the Provisioner's field is what
// the local and remote-Lima providers set. Checked on the bytes runProvision
// streams into the guest, not on BuildExtraVars, because the claim is that
// the setting reaches the playbook.
func TestProvisionerSendsSkipDiskFlushToGuest(t *testing.T) {
	t.Setenv("LIMA_HOME", t.TempDir())
	for _, want := range []bool{true, false} {
		f := &fakeRunner{}
		p := &Provisioner{Lima: lima.New(hostCmdRunner{fakeRunner: f}), PlaybookDir: "/playbook", SkipDiskFlush: want}
		if err := p.runProvision(context.Background(), "claude", "finalize", "claude", testConfig(), false, io.Discard); err != nil {
			t.Fatalf("runProvision: %v", err)
		}
		line := fmt.Sprintf("sand_skip_disk_flush: %v", want)
		found := false
		for _, s := range f.streams {
			if strings.Contains(s, line) {
				found = true
			}
		}
		if !found {
			t.Errorf("SkipDiskFlush=%v: no stream into the guest carried %q; streams:\n%v", want, line, f.streams)
		}
	}
}

// TestProvisionerProfileType: the Lima provisioner serves both the local and
// the remote-ssh profile, and only its host handle tells them apart.
func TestProvisionerProfileType(t *testing.T) {
	if got := (&Provisioner{}).profileType(); got != profiles.TypeLocal {
		t.Errorf("local provisioner = %q, want %q", got, profiles.TypeLocal)
	}
	if got := (&Provisioner{HostFiles: &lima.SSHHost{}}).profileType(); got != profiles.TypeRemoteSSH {
		t.Errorf("remote provisioner = %q, want %q", got, profiles.TypeRemoteSSH)
	}
}
