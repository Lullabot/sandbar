package guesttext

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// The tests build their non-ASCII inputs from rune values rather than writing
// the characters or \u escapes into the source, so that what each case feeds in
// cannot be altered by an editor or a diff view, which is the very problem
// this package exists to solve.
var (
	c1CSI = string(rune(0x9b))
	c1OSC = string(rune(0x9d))
	c1ST  = string(rune(0x9c))
	c1DCS = string(rune(0x90))
	rlo   = string(rune(0x202e)) // right-to-left override
	lri   = string(rune(0x2066)) // left-to-right isolate
	rlm   = string(rune(0x200f)) // right-to-left mark
	zwsp  = string(rune(0x200b)) // zero-width space
	zwnj  = string(rune(0x200c)) // zero-width non-joiner: ordinary in Persian
	zwj   = string(rune(0x200d)) // zero-width joiner: ordinary in emoji
	bom   = string(rune(0xfeff)) // byte order mark / zero-width no-break space
	lsep  = string(rune(0x2028)) // line separator
	tagA  = string(rune(0xe0041))
)

// esc is how Name spells one rune it escaped.
func esc(r rune) string { return fmt.Sprintf(`\u%04x`, r) }

func TestNameLeavesOrdinaryTextAlone(t *testing.T) {
	for _, s := range []string{
		"",
		"/home/ada/github.com/org/repo",
		"feature/PROJ-123_fix thing",
		"naïve café.txt",
		"日本語のファイル",
		"emoji 👩" + zwj + "💻 with a joiner",
		"فارسی" + zwnj + "مثال",
		`back\slash\names`,
	} {
		if got := Name(s); got != s {
			t.Errorf("Name(%q) = %q, want it unchanged", s, got)
		}
	}
}

func TestNameEscapesEveryUnsafeClass(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"ESC", "a\x1bb", `a\x1bb`},
		{"CR", "a\rb", `a\rb`},
		{"BS", "a\bb", `a\bb`},
		{"BEL", "a\ab", `a\ab`},
		{"NUL", "a\x00b", `a\x00b`},
		{"DEL", "a\x7fb", `a\x7fb`},
		{"newline", "a\nb", `a\nb`},
		{"tab", "a\tb", `a\tb`},
		{"C1 CSI", "a" + c1CSI + "b", `a\u009bb`},
		{"C1 OSC", "a" + c1OSC + "b", `a\u009db`},
		{"C1 ST", "a" + c1ST + "b", `a\u009cb`},
		{"C1 DCS", "a" + c1DCS + "b", `a\u0090b`},
		{"bidi override", "a" + rlo + "b", `a` + esc(0x202e) + `b`},
		{"bidi isolate", "a" + lri + "b", `a` + esc(0x2066) + `b`},
		{"right-to-left mark", "a" + rlm + "b", `a` + esc(0x200f) + `b`},
		{"zero-width space", "a" + zwsp + "b", `a` + esc(0x200b) + `b`},
		{"byte order mark", "a" + bom + "b", `a` + esc(0xfeff) + `b`},
		{"line separator", "a" + lsep + "b", `a` + esc(0x2028) + `b`},
		{"tag character", "a" + tagA + "b", `a\U000e0041b`},
		{"invalid UTF-8", "a\xffb", `a` + esc(0xfffd) + `b`},
		{"whole OSC 8 link", "\x1b]8;;http://x\x1b\\t", `\x1b]8;;http://x\x1b\t`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Name(tc.in); got != tc.want {
				t.Errorf("Name(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// Name must not use ansi.Strip: a stripped sequence would show a name that is
// not the real one, and an unfinished OSC would swallow the text after it.
func TestNameKeepsTextAfterAnUnterminatedOSC(t *testing.T) {
	got := Name("/home/u/repo\x1b]8;;evil.example/home/u/tail")
	if !strings.HasSuffix(got, "/home/u/tail") {
		t.Fatalf("Name dropped the text after an unterminated OSC: %q", got)
	}
	if strings.ContainsRune(got, 0x1b) {
		t.Fatalf("Name left an ESC in %q", got)
	}
}

func TestLineStripsSequencesAndEscapesTheRest(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "exit status 1", "exit status 1"},
		{"SGR colour is dropped", "\x1b[31merror:\x1b[0m boom", "error: boom"},
		{"OSC 8 link is dropped, text kept", "see \x1b]8;;http://evil.example\x1b\\here\x1b]8;;\x1b\\ now", "see here now"},
		{"title OSC is dropped", "a\x1b]0;PWNED\x07b", "ab"},
		{"cursor CSI is dropped", "a\x1b[97Ab", "ab"},
		{"LF becomes a space", "line one\nline two", "line one line two"},
		{"CRLF becomes one space", "line one\r\nline two", "line one line two"},
		{"lone CR cannot overwrite", "host text\rGUEST", "host text GUEST"},
		{"tab becomes a space", "a\tb", "a b"},
		{"BEL is escaped", "a\ab", `a\ab`},
		{"C1 is escaped", "a" + c1CSI + "97Ab", `a\u009b97Ab`},
		{"bidi is escaped", "a" + rlo + "b", `a` + esc(0x202e) + `b`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Line(tc.in); got != tc.want {
				t.Errorf("Line(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestErr(t *testing.T) {
	if got := Err(nil); got != "" {
		t.Errorf("Err(nil) = %q, want empty", got)
	}
	err := errors.New("review server failed: \x1b]8;;evil.example\x1b\\click\x1b]8;;\x1b\\\nsecond line" + rlo)
	got := Err(err)
	if want := `review server failed: click second line` + esc(0x202e); got != want {
		t.Errorf("Err = %q, want %q", got, want)
	}
}

// Whatever is thrown at them, neither function may return a character a
// terminal could act on. The corpus mixes every introducer with truncations of
// itself, since a parser differential between the stripper and a terminal is
// exactly what escaping the remainder exists to make irrelevant.
func TestOutputNeverContainsAnActionableCharacter(t *testing.T) {
	pieces := []string{
		"\x1b", "\x1b]", "\x1b[", "\x1bP", "\x1b_", "\x1b^", "\x1bX", "\x1b\\", "\x07", "\r", "\n", "\b", "\x00", "\x7f",
		c1CSI, c1OSC, c1ST, c1DCS, rlo, lri, rlm, bom,
		"8;;http://evil.example", "0;title", "52;c;ZXZpbA==", "31m", "97A", "plain", "\xff\xfe", "é", "日本",
	}
	var corpus []string
	for _, a := range pieces {
		corpus = append(corpus, a)
		for _, b := range pieces {
			corpus = append(corpus, a+b)
			for _, c := range pieces {
				corpus = append(corpus, a+b+c)
			}
		}
	}
	for _, in := range corpus {
		for fn, f := range map[string]func(string) string{"Name": Name, "Line": Line} {
			out := f(in)
			if !utf8.ValidString(out) {
				t.Fatalf("%s(%q) = %q is not valid UTF-8", fn, in, out)
			}
			for _, r := range out {
				if unicode.IsControl(r) || unsafe(r) {
					t.Fatalf("%s(%q) = %q still contains %U", fn, in, out, r)
				}
			}
		}
	}
}

func TestNameDoesNotAllocateForOrdinaryText(t *testing.T) {
	s := "/home/ada/github.com/org/repo"
	if n := testing.AllocsPerRun(100, func() { _ = Name(s) }); n != 0 {
		t.Errorf("Name allocated %v times for a clean string, want 0", n)
	}
}
