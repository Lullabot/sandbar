package provision

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitLabCredentialsAtGitBoundary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	entries := collectGitCredEntries(map[string]map[string]string{"git.example.com/group/subgroup": {"GH_TOKEN": "github-secret", "GITLAB_TOKEN": "lab:@/?secret"}, "gitlab.com/empty": {"GITLAB_TOKEN": ""}, "gitlab/group": {"GITLAB_TOKEN": "single-host"}, "GitHub.COM/team": {"GH_TOKEN": "gh-mixed"}, "acme.ghe.com/team": {"GH_TOKEN": "ghe-secret", "GH_ENTERPRISE_TOKEN": "unused"}, "ghes.example.com/team": {"GH_ENTERPRISE_TOKEN": "ghes-secret"}, "gitlab.com": {"GITLAB_TOKEN": "cloud-host"}, "GitLab.Example.COM/team": {"GITLAB_TOKEN": "mixed-host"}})
	run := func(script, body string) {
		t.Helper()
		cmd := exec.Command("bash", "-c", script)
		cmd.Stdin = strings.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("script failed: %v %s", err, out)
		}
	}
	run(`printf '[credential]\n helper = "!f() { input=$(cat); case $input in *host=github.com*|*host=git.example.com*) echo username=wrong; echo password=wrong;; esac; }; f"\n' > "$HOME/.gitconfig"`, "")
	slugs := []string{}
	for _, e := range entries {
		run(gitCredWriteScript(e.slug, e.host), renderGitCredentialLine(e))
		slugs = append(slugs, e.slug)
	}
	run(gitCredReconcileScript(slugs), renderGitconfigManagedBlock(entries, ""))
	repo := filepath.Join(home, "git.example.com/group/subgroup/repo")
	for _, scope := range []string{"git.example.com/group/subgroup", "gitlab/group", "GitHub.COM/team", "acme.ghe.com/team", "ghes.example.com/team", "gitlab.com", "GitLab.Example.COM/team"} {
		dir := filepath.Join(home, scope, "repo")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
	}

	for _, tc := range []struct{ host, want string }{{"github.com", "github-secret"}, {"git.example.com", "lab:@/?secret"}, {"unrelated.example.com", ""}, {"gitlab.com", ""}} {
		cmd := exec.Command("git", "-C", repo, "credential", "fill")
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + tc.host + "\n\n")
		out, err := cmd.CombinedOutput()
		if tc.want == "" {
			if err == nil {
				t.Fatalf("unexpected credentials for %s: %s", tc.host, out)
			}
			continue
		}
		if err != nil || !strings.Contains(string(out), "password="+tc.want+"\n") {
			t.Fatalf("credential %s failed: %v %s", tc.host, err, out)
		}
	}

	for _, tc := range []struct{ scope, host, want string }{{"gitlab/group", "gitlab", "single-host"}, {"GitHub.COM/team", "github.com", "gh-mixed"}, {"acme.ghe.com/team", "acme.ghe.com", "ghe-secret"}, {"ghes.example.com/team", "ghes.example.com", "ghes-secret"}, {"gitlab.com", "gitlab.com", "cloud-host"}, {"GitLab.Example.COM/team", "GitLab.Example.COM", "mixed-host"}} {
		cmd := exec.Command("git", "-C", filepath.Join(home, tc.scope, "repo"), "credential", "fill")
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + tc.host + "\n\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "password="+tc.want+"\n") {
			t.Fatalf("%s credential failed: %v %s", tc.scope, err, out)
		}
	}
	// A ghe.com scope's token belongs to that site: github.com must not get it.
	wrongSite := exec.Command("git", "-C", filepath.Join(home, "acme.ghe.com/team/repo"), "credential", "fill")
	wrongSite.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	if out, _ := wrongSite.CombinedOutput(); strings.Contains(string(out), "ghe-secret") {
		t.Fatalf("ghe.com token offered to github.com: %s", out)
	}
	// A rebuilt guest has no managed files. Reapplying stored scopes restores
	// the credential usable by Git, independent of the initial clone's role.
	if err := os.RemoveAll(filepath.Join(home, ".config", "sandbar")); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		run(gitCredWriteScript(e.slug, e.host), renderGitCredentialLine(e))
	}
	run(gitCredReconcileScript(slugs), renderGitconfigManagedBlock(entries, ""))
	restored := exec.Command("git", "-C", repo, "credential", "fill")
	restored.Stdin = strings.NewReader("protocol=https\nhost=git.example.com\n\n")
	if out, err := restored.CombinedOutput(); err != nil || !strings.Contains(string(out), "password=lab:@/?secret\n") {
		t.Fatalf("rebuild restoration failed: %v %s", err, out)
	}

	// Rotation replaces the credential file; removal prunes it and its include.
	// Remove the deliberately conflicting fixture helper before testing removal.
	if out, err := exec.Command("git", "config", "--global", "--unset-all", "credential.helper").CombinedOutput(); err != nil {
		t.Fatalf("clear fixture: %v %s", err, out)
	}
	for _, token := range []string{"rotated-token", ""} {
		changed := collectGitCredEntries(map[string]map[string]string{"git.example.com/group/subgroup": {"GH_TOKEN": "github-secret", "GITLAB_TOKEN": token}})
		desired := []string{}
		for _, e := range changed {
			run(gitCredWriteScript(e.slug, e.host), renderGitCredentialLine(e))
			desired = append(desired, e.slug)
		}
		run(gitCredReconcileScript(desired), renderGitconfigManagedBlock(changed, ""))
		cmd := exec.Command("git", "-C", repo, "credential", "fill")
		cmd.Stdin = strings.NewReader("protocol=https\nhost=git.example.com\n\n")
		out, err := cmd.CombinedOutput()
		if token == "" {
			if err == nil {
				t.Fatalf("removed token still resolves: %s", out)
			}
		} else if err != nil || !strings.Contains(string(out), "password="+token+"\n") {
			t.Fatalf("rotated token failed: %v %s", err, out)
		}
	}

}

// gh offers GH_ENTERPRISE_TOKEN to any host it does not know, and the guest's
// VM-wide helper runs gh for every host. The helper must therefore hide that
// token, or any server that asks Git for a login receives it.
func TestGitconfigHelperHidesEnterpriseToken(t *testing.T) {
	template, err := os.ReadFile("../../roles/user/templates/gitconfig.j2")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.LastIndex(string(template), "[credential]")
	if i < 0 || !strings.Contains(string(template)[i:], "/usr/bin/gh") {
		t.Fatal("gitconfig.j2 no longer wires gh as the credential helper")
	}
	home := t.TempDir()
	gh := filepath.Join(home, "gh")
	// Like gh: GH_TOKEN for github.com only, the enterprise token for the rest.
	stub := "#!/bin/sh\nin=$(cat)\ncase $in in *host=github.com*) t=$GH_TOKEN;; *) t=$GH_ENTERPRISE_TOKEN$GITHUB_ENTERPRISE_TOKEN;; esac\n[ -n \"$t\" ] || exit 1\necho username=x\necho password=$t\n"
	if err := os.WriteFile(gh, []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(config, []byte(strings.ReplaceAll(string(template)[i:], "/usr/bin/gh", gh)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ host, want string }{{"github.com", "password=public\n"}, {"unrelated.example.org", ""}} {
		cmd := exec.Command("git", "credential", "fill")
		cmd.Dir = home
		cmd.Env = append(os.Environ(), "HOME="+home, "GIT_CONFIG_GLOBAL="+config, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GH_TOKEN=public", "GH_ENTERPRISE_TOKEN=private-a", "GITHUB_ENTERPRISE_TOKEN=private-b")
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + tc.host + "\n\n")
		out, _ := cmd.CombinedOutput()
		if strings.Contains(string(out), "private-") || !strings.Contains(string(out), tc.want) {
			t.Fatalf("%s: wrong credential offered: %s", tc.host, out)
		}
	}
}
