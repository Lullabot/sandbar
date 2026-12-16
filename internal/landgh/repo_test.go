package landgh

import (
	"context"
	"slices"
	"testing"
)

// The remote is the guest's to rewrite, so it may only select between github.com
// and the host the workstation recorded. Anything else must never reach gh.
func TestRepoFor(t *testing.T) {
	for _, tc := range []struct{ remote, enterprise, want string }{
		{"github.com", "", "github.com"},
		{"GitHub.com", "acme.ghe.com", "github.com"},
		{"acme.ghe.com", "acme.ghe.com", "acme.ghe.com"},
		{"Acme.GHE.com", "acme.ghe.com", "acme.ghe.com"},
		{"ghes.example.com", "ghes.example.com", "ghes.example.com"},
		{"other.ghe.com", "acme.ghe.com", ""},
		{"acme.ghe.com", "", ""},
		{"evil.example", "acme.ghe.com", ""},
		{"acme.ghe.com.evil.example", "acme.ghe.com", ""},
		{"acme.ghe.com:8443", "acme.ghe.com", ""},
		{"gitlab.com", "", ""},
		{"", "", ""},
	} {
		got, ok := RepoFor(tc.remote, "org/repo", tc.enterprise)
		if got.Host != tc.want || ok != (tc.want != "") {
			t.Errorf("RepoFor(%q, enterprise %q) = %+v, %v; want host %q", tc.remote, tc.enterprise, got, ok, tc.want)
		}
	}
}

func TestEveryCallNamesItsHost(t *testing.T) {
	repo := Repo{Host: "acme.ghe.com", OrgRepo: "org/repo"}
	run := &sequentialRunner{outputs: [][]byte{[]byte("main"), []byte("Title"), []byte(`{"number":1}`), []byte("[]"), nil}}
	c := &Client{run: run, lookPath: func(string) (string, error) { return "gh", nil }}
	ctx := context.Background()
	if _, err := c.CreateDraftPR(ctx, repo, "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PRState(ctx, repo, "b"); err != nil {
		t.Fatal(err)
	}
	c.Availability(ctx, repo.Host)
	if len(run.calls) != 5 {
		t.Fatalf("gh calls = %v, want 5", run.calls)
	}
	for _, argv := range run.calls {
		i := slices.Index(argv, "--hostname")
		if !(i >= 0 && argv[i+1] == repo.Host) && !slices.Contains(argv, "acme.ghe.com/org/repo") {
			t.Errorf("gh call does not name its host: %v", argv)
		}
	}
	if got, err := CompareURL(repo, "b"); err != nil || got != "https://acme.ghe.com/org/repo/pull/new/b" {
		t.Errorf("CompareURL = %q, %v", got, err)
	}
	if got, err := PRURL(repo, 3); err != nil || got != "https://acme.ghe.com/org/repo/pull/3" {
		t.Errorf("PRURL = %q, %v", got, err)
	}
}

func TestInvalidHostNeverReachesGh(t *testing.T) {
	for _, host := range []string{"", "-flag", "evil.example/x", "a@evil.example", "host:8443", "a b"} {
		run := &fakeRunner{}
		c := &Client{run: run}
		repo := Repo{Host: host, OrgRepo: "org/repo"}
		_, e1 := c.PRState(context.Background(), repo, "b")
		_, e2 := c.CreateDraftPR(context.Background(), repo, "b")
		_, e3 := CompareURL(repo, "b")
		if e1 == nil || e2 == nil || e3 == nil || len(run.calls) != 0 {
			t.Errorf("host %q accepted; calls %v", host, run.calls)
		}
	}
}
