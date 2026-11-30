// Package guesttext makes text a guest chose safe to draw in the workstation's
// terminal.
//
// The guest runs untrusted code, so every string that originates there is
// attacker-controlled: checkout paths and branch names from the sweep, file
// names from the guest browser, the stderr of a failed command. Drawn as-is, a
// string can carry terminal control sequences: an OSC 8 hyperlink the user can
// click, SGR that hides or recolours the host's own warning beside it, a CR
// that overwrites the text before it, an 8-bit C1 control that a UTF-8 terminal
// such as xterm executes as CSI or OSC, or a bidi override that reorders what
// the eye reads.
//
// Bubble Tea's cell compositor discards the 7-bit ESC forms of cursor movement
// and OSC 52/title, but it re-emits SGR, OSC 8 and the C1 forms, and it acts on
// CR and BS inside its own buffer. This package does not rely on it. Both
// functions return text containing no character a terminal could treat as
// anything but a glyph, showing each one it removed as a visible escape so the
// reader can see something was there. The same stripping-then-escaping is what
// the drupal.org publish confirmation applies to commit messages.
//
// These are DISPLAY functions. A guest-chosen path or branch is also handed
// back to the guest as an argument (a working directory, a tar path, a copy
// source), and for that use it must stay byte-exact: escaping a legitimate but
// unusual name would send the operation to a path that does not exist. Keep
// the raw value for operations and call these at the point of drawing.
package guesttext

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Name returns s with every character a terminal could act on, or that could
// disguise text, replaced by a visible Go-style escape (\x1b, \u009b, ‮).
// It is for identifiers: a path, a branch, a file name, a host. It removes
// nothing silently. An unfinished OSC string is shown as the escape and the
// text that follows it, not allowed to swallow the rest of the row.
//
// It returns s unchanged, without allocating, when there is nothing to escape,
// which is the overwhelmingly common case.
func Name(s string) string {
	return escape(s, false)
}

// Line returns s as a single line of prose safe to draw: complete escape
// sequences are stripped (a tool's colour codes read better gone than as
// escapes), every control character that remains is escaped as in Name, and
// line breaks (CR, LF) and tabs become a space. A guest-authored newline must
// not be able to start a second log entry or an extra row of a prompt, and a
// bare CR must not be able to overwrite what the host drew before it.
//
// It is for text the host did not write but must show: a command's output, an
// error that wraps one. Do not use it for an identifier, where silently
// dropping a sequence would show a name that is not the real one; use Name.
func Line(s string) string {
	return escape(ansi.Strip(s), true)
}

// Err is Line applied to an error's message, or "" for nil. It is the one call
// for an error that may carry guest output before it reaches a log line, a
// prompt or a job title.
func Err(err error) string {
	if err == nil {
		return ""
	}
	return Line(err.Error())
}

// escape is the shared pass. collapseSpace turns CR LF, a lone CR, LF and tab
// into a single space instead of escaping them.
func escape(s string, collapseSpace bool) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return unsafe(r) || (collapseSpace && isSpaceControl(r)) }) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case collapseSpace && r == '\r' && strings.HasPrefix(s[i:], "\r\n"):
			b.WriteByte(' ')
			i += 2
			continue
		case collapseSpace && isSpaceControl(r):
			b.WriteByte(' ')
		case unsafe(r):
			// QuoteToASCII spells every control, format and non-ASCII
			// rune as an escape; the quotes are trimmed so it reads
			// inline. An invalid byte decodes to RuneError, which is
			// escaped as U+FFFD: the original byte is not recoverable
			// from the rune.
			b.WriteString(strings.Trim(strconv.QuoteToASCII(string(r)), `"`))
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

// isSpaceControl reports the line-break and tab characters Line turns into a
// space.
func isSpaceControl(r rune) bool { return r == '\n' || r == '\r' || r == '\t' }

// unsafe reports whether r must be escaped rather than drawn.
func unsafe(r rune) bool {
	switch {
	case r == utf8.RuneError:
		return true
	case unicode.IsControl(r): // C0, DEL and the C1 range, U+0080 to U+009F
		return true
	}
	switch r {
	case 0x00AD, // soft hyphen: invisible
		0x061C,         // Arabic letter mark (bidi)
		0x180E,         // Mongolian vowel separator: invisible
		0x200B,         // zero-width space
		0x200E, 0x200F, // left-to-right / right-to-left mark
		0x2028, 0x2029, // line and paragraph separator
		0xFEFF: // zero-width no-break space
		return true
	}
	switch {
	case r >= 0x202A && r <= 0x202E: // bidi embedding and override
		return true
	case r >= 0x2060 && r <= 0x206F: // word joiner, invisible operators, deprecated format controls, bidi isolates
		return true
	case r >= 0xE0000 && r <= 0xE007F: // tag characters: invisible ASCII
		return true
	}
	return false
}
