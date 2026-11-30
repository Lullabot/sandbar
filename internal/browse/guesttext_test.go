package browse

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// A file name is chosen by whoever created the file (the guest, for a
// download), is drawn in the host's terminal, and is joined onto the directory
// to become the path the copy reads. The browser therefore draws an escaped
// name and keeps the real one.

var (
	c1CSI = string(rune(0x9b))
	c1OSC = string(rune(0x9d))
)

func oddName() string {
	return "a\x1b]8;;evil.example:80\x1b\\b\x1b[8m" + c1CSI + "\r.txt"
}

func hasActionable(s string) bool {
	return strings.Contains(s, "\x1b]") || strings.Contains(s, c1CSI) || strings.Contains(s, c1OSC) ||
		strings.Contains(s, "\x1b[8m") || strings.ContainsRune(s, '\r')
}

func TestBrowserDrawsAnEscapedNameButSelectsTheRealOne(t *testing.T) {
	name := oddName()
	f := fakeLister{"/root": {{Name: name, Size: 3}}}
	b := NewBrowser(f, "test")
	b.SetSize(120, 24)
	b, _ = b.Update(runCmd(b.Open("/root")))

	if view := b.View(); hasActionable(view) {
		t.Fatalf("the list view carries a raw control sequence:\n%q", view)
	}
	// ".." is the first row; the odd file is the second.
	it, ok := b.list.Items()[1].(item)
	if !ok {
		t.Fatalf("items[1] is %T, want item", b.list.Items()[1])
	}
	for _, s := range []string{it.Title(), it.FilterValue()} {
		if hasActionable(s) {
			t.Errorf("%q carries a raw control character", s)
		}
	}
	if !strings.Contains(it.Title(), `\x1b]8;;evil.example:80`) {
		t.Errorf("Title = %q, want the removed sequence shown as an escape", it.Title())
	}

	// Choosing it must hand back the guest's real name: the copy reads it.
	b, _ = b.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	b, _ = b.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	p, isDir, ok := b.Selected()
	if !ok || isDir || p != "/root/"+name {
		t.Fatalf("Selected = (%q, %v, %v), want the raw path %q", p, isDir, ok, "/root/"+name)
	}
}

func TestBrowserDrawsALoadErrorEscaped(t *testing.T) {
	b := NewBrowser(escapedErrLister{}, "test")
	b.SetSize(120, 24)
	b, _ = b.Update(runCmd(b.Open("/root")))
	view := b.View()
	if hasActionable(view) {
		t.Fatalf("the error view carries a raw control sequence:\n%q", view)
	}
	if !strings.Contains(view, "error:") || !strings.Contains(view, "denied") {
		t.Fatalf("the error view lost its text:\n%q", view)
	}
}

type escapedErrLister struct{}

func (escapedErrLister) List(context.Context, string) ([]DirEntry, error) {
	return nil, errors.New("find: denied \x1b]8;;evil.example:80\x1b\\x" + c1OSC + "8;;")
}
