package vm

import (
	"strings"
	"testing"
)

func TestCloneForgeValidation(t *testing.T) {
	for _, tc := range []struct{ url, selection, forge, key string }{
		{"https://github.com/acme/repo", "", "github", "GH_TOKEN"},
		{"https://acme.ghe.com/ORG/repo.git", "", "github", "GH_TOKEN"},
		{"https://Acme.GHE.com/org/repo", "auto", "github", "GH_TOKEN"},
		{"https://acme.ghe.com/org/repo", "github", "github", "GH_TOKEN"},
		// Lookalikes GitHub does not own, and the bare domain, stay unknown.
		{"https://evilghe.com/org/repo", "", "", ""},
		{"https://acme.ghe.com.evil.test/org/repo", "", "", ""},
		{"https://ghe.com/org/repo", "", "", ""},
		{"https://gitlab.com/acme/team/repo", "auto", "gitlab", "GITLAB_TOKEN"},
		{"https://gitlab.example.com/acme/repo", "gitlab", "gitlab", "GITLAB_TOKEN"},
		{"https://github.example.com/acme/repo", "github", "github", "GH_ENTERPRISE_TOKEN"},
		{"https://github.example.com/acme/repo", "", "", ""},
		{"", "github", "github", "GH_TOKEN"},
		{"https://example.com/acme/repo", "", "", ""},
	} {
		got, err := ResolveCloneForge(tc.url, tc.selection)
		if err != nil || got != tc.forge || CloneTokenKey(tc.url, tc.selection) != tc.key {
			t.Fatalf("%+v: forge=%q err=%v", tc, got, err)
		}
	}
	for _, tc := range []struct{ url, selection string }{{"https://github.com/acme/repo", "gitlab"}, {"https://gitlab.com/acme/repo", "github"}, {"https://acme.ghe.com/acme/repo", "gitlab"}, {"https://github.com/acme/repo", "other"}, {"https://%zz/repo", "auto"}} {
		if _, err := ResolveCloneForge(tc.url, tc.selection); err == nil {
			t.Errorf("accepted mismatched or invalid forge input: %+v", tc)
		}
		if key := CloneTokenKey(tc.url, tc.selection); key != "" {
			t.Errorf("invalid forge produced token key %q", key)
		}
	}
	cfg := DefaultCreateConfig()
	cfg.Name = "test"
	cfg.GitName = "Test"
	cfg.GitEmail = "test@example.com"
	cfg.CloneToken = "secret"
	for _, u := range []string{"https://example.com/org/repo", "http://gitlab.com/org/repo", "https://user:pass@gitlab.com/org/repo", "https://gitlab.com/org/../repo", "https://gitlab.com/org/repo?x=1", "https://[::1]/org/repo", "https://gitlab.com:8443/org/repo", "https://gitlab.com:443/org/repo"} {
		cfg.CloneURL = u
		if err := cfg.Validate(); err == nil {
			t.Errorf("accepted token URL %q", u)
		} else if strings.Contains(err.Error(), cfg.CloneToken) {
			t.Fatal("leaked token")
		}
	}
	cfg.CloneURL = "https://acme.ghe.com/ORG/repo.git"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("rejected a GitHub Enterprise Cloud token URL: %v", err)
	}
	cfg.CloneURL = "https://git.example.com/org/repo"
	for _, forge := range []string{"gitlab", "github"} {
		cfg.CloneForge = forge
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGitHubEnterpriseHost(t *testing.T) {
	for _, tc := range []struct{ url, forge, want string }{
		{"https://Acme.ghe.com/org/repo.git", "", "acme.ghe.com"},
		{"https://ghes.example.com/org/repo", "github", "ghes.example.com"},
		{"https://ghes.example.com/org/repo", "auto", ""},
		{"https://ghes.example.com:8443/org/repo", "github", ""},
		{"https://git.example.com/org/repo", "gitlab", ""},
		{"https://github.com/org/repo", "github", ""},
		{"", "", ""},
		{"", "github", ""},
	} {
		if got := (CreateConfig{CloneURL: tc.url, CloneForge: tc.forge}).GitHubEnterpriseHost(); got != tc.want {
			t.Errorf("GitHubEnterpriseHost(%q, %q) = %q, want %q", tc.url, tc.forge, got, tc.want)
		}
	}
}
