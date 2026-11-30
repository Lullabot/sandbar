package ui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// The retained log of a run is bounded, and the bound keeps BOTH ends.
//
// A run's output is untrusted: a compromised guest can make `limactl copy -v`
// echo names of its choosing, or a provision stream, for as long as it likes. The
// stream buffer (jobstream.go) caps what is undrained, but the log the registry
// keeps for the progress screen used to grow with every byte ever produced, and
// the screen re-wrapped all of it on every chunk. So the cost of each chunk grew
// with the run, and memory grew until sandbar quit.
//
// Sizing: a whole verbose provision is a few hundred KiB, so about 1 MiB retains
// an ordinary run entire and costs a flood a small, fixed amount of memory. The
// TAIL is the larger share because a failed run's error is the last thing it
// printed, and the log is the only record of that failure. The HEAD is kept
// because it says what the run was (the phase banners, the command line). What is
// dropped is the middle, and the log says so in place, so it never reads as
// complete when it is not.
const (
	maxJobLogHead = 64 << 10
	maxJobLogTail = 960 << 10

	// jobLogSlack is how far past the cap the log may grow before it is compacted.
	// Compacting copies the retained bytes, so doing it on every write past the cap
	// would be O(cap) per chunk; doing it once per slack's worth of output makes it
	// amortised O(1) per byte.
	jobLogSlack = 256 << 10
)

// jobLog is a run's retained output. The zero value is an empty log. It holds a
// strings.Builder, so like job it must never be copied after first use.
type jobLog struct {
	b strings.Builder

	// elided is how many bytes of guest output have been dropped from the middle,
	// and noticeLen the length of the marker currently standing in for them (0
	// before the first compaction).
	elided    int64
	noticeLen int

	// headLen is where the kept head ends, fixed by the first compaction. Later
	// compactions reuse it rather than searching again: the marker now sits right
	// after the head, and a fresh search could land inside or past it.
	headLen int
}

// WriteString appends s, compacting once the log has outgrown its bound.
func (l *jobLog) WriteString(s string) {
	l.b.WriteString(s)
	if l.b.Len() > maxJobLogHead+maxJobLogTail+jobLogSlack {
		l.compact()
	}
}

// String returns the retained log. Like Builder.String it copies nothing.
func (l *jobLog) String() string { return l.b.String() }

// Elided reports how many bytes of output have been dropped from the middle.
func (l *jobLog) Elided() int64 { return l.elided }

// compact rewrites the log as head + marker + tail. The cuts land on line
// boundaries when one is near, and always on rune boundaries, so neither half
// starts or ends mid-line or mid-character: the Ansible parser and the wrapped
// view both read the log line by line.
func (l *jobLog) compact() {
	s := l.b.String()
	headEnd := l.headLen
	if headEnd == 0 {
		headEnd = cutAtLine(s, maxJobLogHead, -1)
	}
	tailStart := cutAtLine(s, len(s)-maxJobLogTail, +1)
	if tailStart <= headEnd {
		return
	}
	// After the first compaction the old marker sits at the start of the middle;
	// it is not guest output, so it does not count as dropped.
	l.elided += int64(tailStart-headEnd) - int64(l.noticeLen)
	notice := fmt.Sprintf("\n… %d bytes of output dropped from the middle: this run produced more than sandbar keeps …\n", l.elided)
	next := s[:headEnd] + notice + s[tailStart:]
	// Reset and rewrite rather than assigning a new Builder over this one: a
	// Builder copied by value panics on its next write.
	l.b.Reset()
	l.b.Grow(len(next) + jobLogSlack)
	l.b.WriteString(next)
	l.noticeLen = len(notice)
	l.headLen = headEnd
}

// cutAtLine returns an offset near pos at which to cut s: just past the nearest
// newline within a bounded search in direction dir (-1 searches backward from
// pos, +1 forward), else the nearest rune boundary. The search is bounded so a
// flood with no newlines at all cannot make a cut scan the whole log.
func cutAtLine(s string, pos, dir int) int {
	const reach = 4 << 10
	if pos < 0 {
		pos = 0
	}
	if pos > len(s) {
		pos = len(s)
	}
	if dir < 0 {
		for i := pos; i > 0 && pos-i < reach; i-- {
			if s[i-1] == '\n' {
				return i
			}
		}
	} else {
		for i := pos; i < len(s) && i-pos < reach; i++ {
			if s[i] == '\n' {
				return i + 1
			}
		}
	}
	for pos < len(s) && !utf8.RuneStart(s[pos]) {
		pos++
	}
	return pos
}

// wrapLog is the wrap setOutput applies to a job's log. A variable so a test can
// count how often the log is re-wrapped; nothing else replaces it.
var wrapLog = ansi.Wrap

// logView is the progress screen's record of whether its viewport is behind the
// job log. See model.noteLogGrew.
type logView struct {
	stale bool
}
