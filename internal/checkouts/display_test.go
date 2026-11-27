package checkouts

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/registry"
)

// A checkout's path and branch are chosen by the guest, drawn in the host's
// terminal AND handed back to the guest as a working directory, a tar path and
// a PR head. These tests pin the split that lets both be true: the stored
// value is byte-exact, and only the Display accessors are escaped.

const (
	esc    = "\x1b"
	oscSeq = esc + "]8;;evil.example:80" + esc + `\` + "link" + esc + "]8;;" + esc + `\`
)

// guestRecord is one guest sweep record with the given values.
func guestRecord(path, branch, url string) string {
	return strings.Join([]string{
		"path=" + path,
		"kind=repo",
		"branch=" + branch,
		"url=" + url,
		"tracking=1",
		"---sand-sweep-record---",
		"",
	}, "\n")
}

func TestParseSweepKeepsPathAndBranchByteExact(t *testing.T) {
	c1 := string(rune(0x9b))
	rlo := string(rune(0x202e))
	path := "/home/u/odd" + esc + "[8m" + c1 + "dir" + rlo
	branch := "feat" + oscSeq
	vc := ParseSweep(guestRecord(path, branch, "https://github.com/org/repo.git"))
	if len(vc.Checkouts) != 1 {
		t.Fatalf("got %d checkouts, want 1", len(vc.Checkouts))
	}
	co := vc.Checkouts[0]
	if co.Path != path {
		t.Errorf("Path = %q, want the guest's bytes %q: it is passed back to the guest as a working directory", co.Path, path)
	}
	if co.Branch != branch {
		t.Errorf("Branch = %q, want the guest's bytes %q", co.Branch, branch)
	}
}

func TestDisplayAccessorsEscapeWhatTheTerminalWouldAct(t *testing.T) {
	co := Checkout{
		Path:   "/home/u/a" + esc + "[8m",
		Parent: "/home/u/p" + oscSeq,
		Branch: "b" + esc + "]52;c;ZXZpbA==" + "\x07",
	}
	for name, got := range map[string]string{
		"DisplayPath": co.DisplayPath(), "DisplayParent": co.DisplayParent(), "DisplayBranch": co.DisplayBranch(),
	} {
		for _, r := range got {
			if r < 0x20 || r == 0x7f {
				t.Errorf("%s = %q still has the control character %U", name, got, r)
			}
		}
	}
	if got, want := co.DisplayPath(), `/home/u/a\x1b[8m`; got != want {
		t.Errorf("DisplayPath = %q, want %q", got, want)
	}
	plain := Checkout{Path: "/home/u/repo", Branch: "feature/x", Parent: "/home/u"}
	if plain.DisplayPath() != plain.Path || plain.DisplayBranch() != plain.Branch || plain.DisplayParent() != plain.Parent {
		t.Errorf("an ordinary checkout must display exactly as stored: %q %q %q",
			plain.DisplayPath(), plain.DisplayBranch(), plain.DisplayParent())
	}
}

// Forge and OrgRepo are escaped at ingest: no real host or slug contains an
// escaped character, so nothing legitimate is altered, and what is stored (and
// so persisted and compared) is already safe.
func TestParseSweepEscapesForgeAndOrgRepoAtIngest(t *testing.T) {
	vc := ParseSweep(guestRecord("/home/u/repo", "main", "https://git"+esc+"[8mhost.example/or"+esc+"g/repo.git"))
	co := vc.Checkouts[0]
	for name, v := range map[string]string{"Forge": co.Forge, "OrgRepo": co.OrgRepo} {
		if strings.ContainsRune(v, 0x1b) {
			t.Errorf("%s = %q still contains an ESC", name, v)
		}
	}
	if co.Forge != `git\x1b[8mhost.example` {
		t.Errorf("Forge = %q, want the escaped host", co.Forge)
	}

	legit := ParseSweep(guestRecord("/home/u/repo", "main", "git@github.com:org/repo.git")).Checkouts[0]
	if legit.Forge != "github.com" || legit.OrgRepo != "org/repo" {
		t.Errorf("a real remote must be unchanged, got forge %q org/repo %q", legit.Forge, legit.OrgRepo)
	}
}

// The raw path must survive the host-side store, or the next sweep read, the
// delete guard and every operation keyed on it would disagree with the guest.
func TestRegistryRoundTripKeepsRawPath(t *testing.T) {
	path := "/home/u/odd" + esc + "[8m" + string(rune(0x9b)) + "dir"
	file := filepath.Join(t.TempDir(), "reg.json")
	r, err := LoadFrom(file)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if err := r.Set(registry.LocalScope, "web", ParseSweep(guestRecord(path, "main", "https://github.com/o/r.git"))); err != nil {
		t.Fatalf("Set: %v", err)
	}
	again, err := LoadFrom(file)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	got, ok := again.Get(registry.LocalScope, "web")
	if !ok || len(got.Checkouts) != 1 || got.Checkouts[0].Path != path {
		t.Fatalf("reloaded checkouts = %+v, want the one raw path %q", got.Checkouts, path)
	}
}
