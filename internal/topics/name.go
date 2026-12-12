package topics

import (
	"cmp"
	"strings"
	"unicode/utf16"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
)

// marks start the name of a topic whose agent has something to tell. An
// agent that idles, and a terminal without one, have none.
var marks = map[string]string{"blocked": "⚠️", "error": "❌", "working": "⏳", "done": "✅"}

const (
	noProgram = "terminal" // names a terminal of which nothing is known to run
	cutMark   = "…"        // ends a place that was cut
)

// Name is the name of a terminal's topic, e.g.
// "⚠️ api / 1 · claude-code @mbp": what its agent tells, where it is, what
// runs in it, and on which machine. host names this machine. A terminal on
// another machine is named after that one, as herdr calls it.
//
// With address the name also holds the terminal's address, as in
// "api / 1 (t7) · zsh @mbp", without its machine. It tells apart two
// terminals that read alike otherwise, see Twin. A terminal of which no place
// is known has its address in the place of it.
//
// A name longer than Telegram takes loses the end of its place: the address,
// the program and the machine tell terminals apart, and stay.
func Name(t herdr.Terminal, host string, address bool) string {
	head := ""
	if m := marks[t.State]; m != "" {
		head = m + " "
	}
	at := t.Address
	if machine := notify.Machine(at); machine != "" {
		host, at = machine, strings.TrimPrefix(at, machine+"/")
	}
	if !address && t.Where != "" {
		at = ""
	}
	tail := " · " + cmp.Or(t.App, t.Program, noProgram) + " @" + host
	name := head + notify.Place(t.Where, at) + tail
	where := []rune(t.Where)
	for length(name) > notify.TopicNameMax && len(where) > 0 {
		where = where[:len(where)-1]
		name = head + notify.Place(string(where)+cutMark, at) + tail
	}
	return clip(name, notify.TopicNameMax)
}

// Twin returns what the topics of two terminals share when they would read
// alike: the name without the address and without what the agent tells. A
// mark comes and goes, and must not change who has a twin.
func Twin(t herdr.Terminal, host string) string {
	t.State = ""
	return Name(t, host, false)
}

// length counts a text as Telegram does: a character outside the basic plane
// is two.
func length(s string) int { return len(utf16.Encode([]rune(s))) }

// clip cuts a text to at most max characters as Telegram counts them,
// without cutting one in half.
func clip(s string, max int) string {
	r := []rune(s)
	for length(string(r)) > max {
		r = r[:len(r)-1]
	}
	return string(r)
}
