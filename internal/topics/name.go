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

	placeSeparator = " / " // between the space and the tab, as herdr writes where a terminal is
)

// Name is the name of a terminal's topic, e.g.
// "⚠️ 1 · api / claude-code @mbp": what its agent tells, its tab, its
// space, what runs in it, and on which machine. The tab comes first: it is
// what tells the topics of one space apart, and Telegram cuts the end of a
// long name in its list. host names this machine. A terminal on another
// machine is named after that one, as herdr calls it.
//
// With address the name also holds the terminal's address, as in
// "1 (t7) · api / zsh @mbp", without its machine. It tells apart two
// terminals that read alike otherwise, see Twin. A terminal of which no place
// is known has its address in the place of the tab, and no space.
//
// A name longer than Telegram takes loses the end of its space, and then of
// its tab: the address, the program and the machine tell terminals apart,
// and stay.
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
	tail := cmp.Or(t.App, t.Program, noProgram) + " @" + host
	named := func(tab, space string) string {
		if space == "" {
			return head + notify.Place(tab, at) + " · " + tail
		}
		return head + notify.Place(tab, at) + " · " + space + " / " + tail
	}
	tab, space := tabAndSpace(t.Where)
	name := named(tab, space)
	cutSpace := []rune(space)
	for length(name) > notify.TopicNameMax && len(cutSpace) > 0 {
		cutSpace = cutSpace[:len(cutSpace)-1]
		space = string(cutSpace) + cutMark
		name = named(tab, space)
	}
	cutTab := []rune(tab)
	for length(name) > notify.TopicNameMax && len(cutTab) > 0 {
		cutTab = cutTab[:len(cutTab)-1]
		name = named(string(cutTab)+cutMark, space)
	}
	return clip(name, notify.TopicNameMax)
}

// tabAndSpace splits where a terminal is, "api / 1", into its tab and its
// space. The tab is what follows the last " / ": a space may have one in
// its name. A place without one is all tab.
func tabAndSpace(where string) (tab, space string) {
	if i := strings.LastIndex(where, placeSeparator); i >= 0 {
		return where[i+len(placeSeparator):], where[:i]
	}
	return where, ""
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
