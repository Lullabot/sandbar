package webeditor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"sync"

	"github.com/lullabot/sandbar/internal/guesttext"
	"github.com/lullabot/sandbar/internal/registry"
)

// maxLabel is the longest label DNS allows.
const maxLabel = 63

var notLabelChars = regexp.MustCompile(`[^a-z0-9-]+`)

// hostLabel names a VM's own host under .localhost.
//
// VS Code's token cookie is scoped to the hostname and ignores the port, so
// two sessions on 127.0.0.1 sign each other out. The hash is what makes the
// label unique: reducing a name to DNS characters can make two names equal,
// and two connection profiles can each hold a VM of the same name.
func hostLabel(scope registry.Scope, name string) string {
	sum := sha256.Sum256([]byte(scope.Provider + "\x00" + scope.RemoteTarget + "\x00" + name))
	suffix := "-" + hex.EncodeToString(sum[:3])

	base := strings.Trim(notLabelChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if limit := maxLabel - len(suffix); len(base) > limit {
		base = strings.TrimRight(base[:limit], "-")
	}
	if base == "" {
		base = "vm"
	}
	return base + suffix
}

var tokenParam = regexp.MustCompile(`tkn=[^\s&"'<>]+`)

// clean makes text that may hold guest output safe to show: escapes are
// neutralised line by line, then the token is removed. That order matters,
// because stripping an escape can join two halves of a token.
func clean(text, token string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(guesttext.Line(line)); line != "" {
			lines = append(lines, line)
		}
	}
	text = strings.Join(lines, "\n")
	if token != "" {
		text = strings.ReplaceAll(text, token, "[redacted]")
	}
	return tokenParam.ReplaceAllString(text, "tkn=[redacted]")
}

// cleanError carries a cleaned message. It answers errors.Is for the cause but
// does not unwrap to it, because the cause's own text is not clean.
type cleanError struct {
	msg   string
	cause error
}

func (e *cleanError) Error() string        { return e.msg }
func (e *cleanError) Is(target error) bool { return errors.Is(e.cause, target) }

func cleanErr(err error, token string) error {
	if err == nil {
		return nil
	}
	return &cleanError{msg: clean(err.Error(), token), cause: err}
}

const (
	// maxTail bounds the output kept from a child. A session lasts for hours
	// and the server logs throughout, so keeping everything is not an option.
	maxTail = 64 << 10
	// detailLines is how much of that an error shows.
	detailLines = 15
)

// tail keeps the end of a child's output while another goroutine reads it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > maxTail {
		// Drop whole lines only: a line cut in the middle of the token would
		// leave a piece that redaction cannot recognise.
		cut := t.buf[len(t.buf)-maxTail/2:]
		if i := bytes.IndexByte(cut, '\n'); i >= 0 {
			cut = cut[i+1:]
		} else {
			cut = nil
		}
		t.buf = append([]byte(nil), cut...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// detail is the last lines of a child's output, as a suffix to an error whose
// first line stays the summary.
func (t *tail) detail() string {
	out := strings.TrimSpace(t.String())
	if out == "" {
		return ""
	}
	lines := strings.Split(out, "\n")
	if len(lines) > detailLines {
		lines = lines[len(lines)-detailLines:]
	}
	return "\n" + strings.Join(lines, "\n")
}
