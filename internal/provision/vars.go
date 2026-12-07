package provision

import (
	"fmt"

	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/vm"
	"gopkg.in/yaml.v3"
)

// varItem is one ordered key/value pair in the generated all.yml.
type varItem struct {
	key   string
	value any
}

// PreservationVars tells finalize which existing home files came from the VM
// being reset. A fresh create passes the zero value and has no ownership claim.
type PreservationVars struct {
	Home, Agents bool
	FreshClone   bool
	// OnSetupRevision is called after a successful finalize with the revision
	// computed before the guest run began.
	OnSetupRevision func(string)
}

// GuestTarget is what the connection profile a VM runs on contributes to its
// extra-vars: which kind of backend it is, and the profile's guest settings.
type GuestTarget struct {
	Type profiles.Type
	// SkipDiskFlush emits sand_skip_disk_flush for finalize/full, which makes
	// roles/base tell the guest kernel its disks have no volatile write cache.
	// See profiles.Profile.SkipDiskFlush.
	SkipDiskFlush bool
}

// BuildExtraVars renders the Ansible extra-vars (all.yml) for one provisioning
// phase, mirroring the original bash provisioner's build_allyml. The phase
// (base/finalize/full) drives which tasks site.yml runs.
//
// The base image is identity-free, so the git identity and the project-clone
// vars (which may include a token) are emitted only for non-base phases — they
// are neither needed nor wanted baked into the long-lived base disk. Scalars are
// marshaled with gopkg.in/yaml.v3, which replaces the script's hand-rolled
// yaml_str quoting.
//
// aptUpgrade emits base_apt_upgrade: true, which roles/base/tasks/main.yml
// gates its "Upgrade all apt packages" task on. It must be true ONLY for a base
// self-refresh run (internal/provision/provision.go's reapplyBase, called with
// aptUpgrade=true from ensureBaseStopped's 30-day age check) — never for the
// cold base build and never for a clone's finalize phase, so every clone from a
// fresh base skips the upgrade entirely.
//
// target.Type is the connection-profile type the VM runs on. It reaches the guest
// (with the VM's name) only so the agent-context role can tell an agent facts
// it cannot discover from inside: the name host-side `sandbar` commands take
// (the hostname may be customised away from it) and which answer applies to
// reaching a guest port from the workstation.
func BuildExtraVars(cfg vm.CreateConfig, phase, hostname string, target GuestTarget, aptUpgrade bool, preservation ...PreservationVars) ([]byte, error) {
	items := []varItem{
		{"user_name", cfg.User},
		{"base_hostname", hostname},
		{"base_domain", cfg.Domain},
		{"base_locale", cfg.Locale},
		{"provision_phase", phase},
		// Lima VMs have no host-home mount to share, so skip Samba.
		{"samba_enabled", false},
	}
	if phase == "finalize" && len(preservation) > 0 {
		if preservation[0].FreshClone {
			items = append(items, varItem{"sand_fresh_clone", true})
		}
		if preservation[0].Home {
			items = append(items, varItem{"sand_preserved_home", true})
		}
		if preservation[0].Agents {
			items = append(items, varItem{"sand_preserved_agents", true})
		}
	}

	// The timezone is emitted for EVERY phase, including finalize — unlike the
	// locale, which roles/base applies in the base phase only. Two reasons:
	// the base is shared and long-lived, so a base built before this existed
	// (or on a host that has since moved) still yields correctly-zoned clones;
	// and the guest-side work is a symlink, not a locale compile, so re-paying
	// it per clone costs nothing worth gating on.
	//
	// The timezone VALUE is deliberately not an input to the base version stamp
	// (internal/provision/baseversion.go hashes the playbook fileset and the
	// toolset key, nothing from here). So a laptop that changes timezone, or two
	// hosts sharing one base, do not mark that base stale and re-converge it —
	// the finalize phase re-points each clone instead, which is the cheaper half
	// and the only one the user actually looks at.
	//
	// Empty means "say nothing and let roles/base's Etc/UTC default stand",
	// which is what a caller that predates the field gets.
	//
	// base_timezone_required carries whether the user NAMED this zone. The role
	// fails the run on a zone it does not have only when that is true; a zone
	// sand merely detected degrades to a warning there instead, so a host
	// carrying a name the guest lacks cannot turn a working `sandbar create` into
	// a mid-provision failure. See CreateConfig.TimezoneExplicit.
	if cfg.Timezone != "" {
		items = append(items,
			varItem{"base_timezone", cfg.Timezone},
			varItem{"base_timezone_required", cfg.TimezoneExplicit},
		)
	}

	if cfg.DockerProxyHost != "" {
		items = append(items,
			varItem{"devtools_docker_registry_proxy_enabled", true},
			varItem{"devtools_docker_registry_proxy_host", cfg.DockerProxyHost},
		)
	}

	// Shared dependencies belong to the base; coding-agent selections belong
	// to each VM and are emitted for finalize/full, including explicit false.
	if phase == "base" {
		items = append(items,
			varItem{"toolset_ddev", cfg.WithDDEV},
			varItem{"toolset_go", cfg.WithGo},
			varItem{"toolset_java", cfg.WithJava},
		)
		if aptUpgrade {
			items = append(items, varItem{"base_apt_upgrade", true})
		}
	}

	if phase != "base" {
		if cfg.WithClaude {
			if channel := claudeNotificationChannel(); channel != "" {
				items = append(items, varItem{"claude_notification_channel", channel})
			}
		}
		items = append(items,
			varItem{"toolset_claude", cfg.WithClaude},
			varItem{"toolset_codex", cfg.WithCodex},
			varItem{"toolset_opencode", cfg.WithOpenCode},
			varItem{"toolset_pi", cfg.WithPi},
			varItem{"user_git_user_name", cfg.GitName},
			varItem{"user_git_user_email", cfg.GitEmail},
			varItem{"sandbar_vm_name", cfg.Name},
			varItem{"sandbar_profile_type", string(target.Type)},
			// Emitted as an explicit false too, so the role REMOVES a rule
			// left behind by an older run rather than only ever adding one.
			// Never emitted for the base phase: the setting belongs to the
			// profile, and the shared base image must not carry it.
			varItem{"sand_skip_disk_flush", target.SkipDiskFlush},
		)
		if cfg.CloneURL != "" {
			forge, err := vm.ResolveCloneForge(cfg.CloneURL, cfg.CloneForge)
			if err != nil {
				return nil, err
			}
			items = append(items, varItem{"project_clone_url", cfg.CloneURL}, varItem{"project_clone_forge", forge})
			if cfg.CloneToken != "" {
				items = append(items, varItem{"project_clone_token", cfg.CloneToken})
			}
		}
	}

	// Build an ordered mapping node so output is stable and yaml.v3 handles all
	// scalar quoting (notably for a token containing special characters).
	mapping := &yaml.Node{Kind: yaml.MappingNode}
	for _, it := range items {
		key := &yaml.Node{}
		if err := key.Encode(it.key); err != nil {
			return nil, fmt.Errorf("encode key %q: %w", it.key, err)
		}
		val := &yaml.Node{}
		if err := val.Encode(it.value); err != nil {
			return nil, fmt.Errorf("encode value for %q: %w", it.key, err)
		}
		mapping.Content = append(mapping.Content, key, val)
	}

	out, err := yaml.Marshal(mapping)
	if err != nil {
		return nil, fmt.Errorf("marshal extra-vars: %w", err)
	}
	return out, nil
}
