package landgh

import (
	"context"
	"testing"
)

func TestValidateOrgRepo(t *testing.T) {
	cases := []struct {
		name    string
		orgRepo string
		wantErr bool
	}{
		{"valid simple", "acme/widgets", false},
		{"valid with dots and dashes", "my-org.io/some_repo.go", false},
		{"missing slash", "acmewidgets", true},
		{"empty", "", true},
		{"two slashes", "acme/widgets/extra", true},
		{"empty owner", "/widgets", true},
		{"empty repo", "acme/", true},
		{"shell metacharacters", "acme/widgets; rm -rf /", true},
		{"space", "acme/wid gets", true},
		{"backtick", "acme/`id`", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateOrgRepo(tc.orgRepo)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateOrgRepo(%q) error = %v, wantErr %v", tc.orgRepo, err, tc.wantErr)
			}
		})
	}
}

// gh's -R flag reads a third path segment, or a URL, as the HOST to contact and
// authenticate to. A guest chooses its checkouts' remotes, so neither form may
// reach gh at all.
func TestGuestRemoteCannotRedirectGh(t *testing.T) {
	for _, orgRepo := range []string{"evil.example/acme/widgets", "https://evil.example/acme/widgets", "evil.example:8443/acme/widgets", ""} {
		run := &fakeRunner{}
		c := &Client{run: run}
		if _, err := c.PRState(context.Background(), Repo{GitHubHost, orgRepo}, "main"); err == nil {
			t.Errorf("PRState(%q) accepted a redirected repository", orgRepo)
		}
		if _, err := c.CreateDraftPR(context.Background(), Repo{GitHubHost, orgRepo}, "main"); err == nil {
			t.Errorf("CreateDraftPR(%q) accepted a redirected repository", orgRepo)
		}
		if len(run.calls) != 0 {
			t.Errorf("gh was run for %q: %v", orgRepo, run.calls)
		}
	}
}
