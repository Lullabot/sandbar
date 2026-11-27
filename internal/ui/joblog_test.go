package ui

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/bubbles/v2/spinner"

	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
)

// logChunk is one 32 KiB read's worth of numbered lines, so a test can tell which
// part of a run survived.
func logChunk(start int) (string, int) {
	var b strings.Builder
	n := start
	for b.Len() < jobReadChunk {
		fmt.Fprintf(&b, "line %07d copying /home/user/guest-chosen/name-%07d\n", n, n)
		n++
	}
	return b.String(), n
}

// countWraps swaps in a wrapLog that counts calls and the bytes it was given.
func countWraps(t *testing.T) (calls, bytes *int) {
	t.Helper()
	orig := wrapLog
	t.Cleanup(func() { wrapLog = orig })
	calls, bytes = new(int), new(int)
	wrapLog = func(s string, w int, bp string) string {
		*calls++
		*bytes += len(s)
		return orig(s, w, bp)
	}
	return calls, bytes
}

// The retained log used to grow with every byte a run ever produced.
func TestJobLogIsBoundedAndKeepsBothEnds(t *testing.T) {
	var l jobLog
	var written int64
	next := 0
	for written < 40<<20 {
		var c string
		c, next = logChunk(next)
		l.WriteString(c)
		written += int64(len(c))
	}
	last := next - 1

	got := l.String()
	limit := maxJobLogHead + maxJobLogTail + jobLogSlack + 1<<10
	if len(got) > limit {
		t.Fatalf("retained log is %d bytes after %d written; want at most %d", len(got), written, limit)
	}
	if !strings.HasPrefix(got, "line 0000000 ") {
		t.Fatalf("the head of the run was lost: %.60q", got)
	}
	if !strings.Contains(got, fmt.Sprintf("line %07d ", last)) || !strings.HasSuffix(got, "\n") {
		t.Fatalf("the tail of the run was lost (want line %d at the end)", last)
	}
	if !strings.Contains(got, "bytes of output dropped from the middle") {
		t.Fatal("a log with a gap must say so where the gap is")
	}
	// Every byte is either kept or counted as dropped; the marker is neither.
	if kept := int64(len(got) - l.noticeLen); kept+l.Elided() != written {
		t.Fatalf("kept %d + elided %d != written %d", kept, l.Elided(), written)
	}
	if strings.Count(got, "bytes of output dropped") != 1 {
		t.Fatal("repeated compactions must leave one marker, not one per compaction")
	}
}

// A run under the bound is kept verbatim: the bound is for floods, not builds.
func TestJobLogUnderBoundIsVerbatim(t *testing.T) {
	var l jobLog
	var want strings.Builder
	next := 0
	for want.Len() < 512<<10 {
		var c string
		c, next = logChunk(next)
		l.WriteString(c)
		want.WriteString(c)
	}
	if l.String() != want.String() || l.Elided() != 0 {
		t.Fatal("a log under the bound must not be altered")
	}
}

// Cuts must not split a character, or the log stops being valid UTF-8.
func TestJobLogCutsOnRuneBoundaries(t *testing.T) {
	var l jobLog
	// No newlines at all, so every cut falls back to the rune search.
	chunk := strings.Repeat("日本語", 4000)
	for i := 0; i < 200; i++ {
		l.WriteString(chunk)
	}
	if !utf8.ValidString(l.String()) {
		t.Fatal("compaction split a multi-byte character")
	}
	if len(l.String()) > maxJobLogHead+maxJobLogTail+jobLogSlack+1<<10 {
		t.Fatalf("a log with no newlines still has to be bounded, got %d", len(l.String()))
	}
}

// A flooding run through the real message path: the registry's log stays bounded,
// the failure at the end is still there, and the progress screen is not re-wrapped
// per chunk.
func TestFloodedRunStaysBoundedAndIsNotRewrappedPerChunk(t *testing.T) {
	isolateHostState(t)
	m := newTestModel(t)
	m = resized(m, 100, 30)
	seedJob(t, &m, "web", vm.CreateConfig{Name: "web", BaseName: "b"})
	key := provisionKey(registry.LocalScope, "web")
	calls, _ := countWraps(t)

	next := 0
	for i := 0; i < 1600; i++ { // 50 MiB
		var c string
		c, next = logChunk(next)
		out, _ := m.Update(provisionOutputMsg{job: key, chunk: c})
		m = out.(model)
	}
	if *calls != 0 {
		t.Fatalf("%d wraps while 1600 chunks streamed in; chunks must not each re-wrap the log", *calls)
	}
	out, _ := m.Update(provisionOutputMsg{job: key, chunk: "ERROR: the real failure\n"})
	m = out.(model)

	if n := len(jobOutput(m, key)); n > maxJobLogHead+maxJobLogTail+jobLogSlack+1<<10 {
		t.Fatalf("retained log is %d bytes after a 50 MiB flood", n)
	}

	out, _ = m.Update(spinner.TickMsg{})
	m = out.(model)
	if *calls != 1 {
		t.Fatalf("one tick should repaint the log once, got %d wraps", *calls)
	}
	if !strings.Contains(m.viewport.View(), "ERROR: the real failure") {
		t.Fatalf("the screen is not showing the end of the log:\n%s", m.viewport.View())
	}
	// Nothing new arrived, so the next tick has nothing to repaint.
	out, _ = m.Update(spinner.TickMsg{})
	m = out.(model)
	if *calls != 1 {
		t.Fatalf("an idle tick re-wrapped the log (%d wraps)", *calls)
	}
}

// progressJob is never cleared, and applySize runs on every member refresh, so a
// log that was once viewed used to be re-wrapped every few seconds with the screen
// closed.
func TestRefreshDoesNotRewrapLogWhileProgressViewClosed(t *testing.T) {
	isolateHostState(t)
	m := newTestModel(t)
	m = resized(m, 100, 30)
	seedJob(t, &m, "web", vm.CreateConfig{Name: "web", BaseName: "b"})
	key := provisionKey(registry.LocalScope, "web")
	next := 0
	for i := 0; i < 30; i++ {
		var c string
		c, next = logChunk(next)
		out, _ := m.Update(provisionOutputMsg{job: key, chunk: c})
		m = out.(model)
	}
	m.view = viewBoard // what esc does; progressJob stays set

	calls, _ := countWraps(t)
	for i := 0; i < 5; i++ {
		out, _ := m.Update(vmsLoadedMsg{vms: []vm.VM{{Name: "other", Status: "Running"}}})
		m = out.(model)
	}
	out, _ := m.Update(vmsLoadedMsg{err: errAnsibleBoom})
	m = out.(model)
	if *calls != 0 {
		t.Fatalf("%d wraps across member refreshes with the progress screen closed", *calls)
	}

	// Reopening still shows the log, and a resize while it is open still reflows it.
	m.focusJob(key)
	if *calls != 1 {
		t.Fatalf("entering the progress screen should wrap once, got %d", *calls)
	}
	m = resized(m, 80, 30)
	if *calls != 2 {
		t.Fatalf("a resize with the log showing should reflow it, got %d wraps", *calls)
	}
}
