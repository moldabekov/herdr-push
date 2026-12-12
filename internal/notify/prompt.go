package notify

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/screen"
)

// PromptScreen returns the end of an agent's screen as a notification shows
// it and as a prompt is read from it: its last lines, without what the
// agent's program shows beside the agent's own part (see screen.Main).
//
// Everything that reads a prompt reads it from this: a notification, its
// buttons, and the check before a key is pressed. They must be given the
// same text for the same screen, or an answer is refused; so the lines are
// taken first, and what is beside them is cut from those.
func PromptScreen(app, text string, lines int) string {
	return screen.Main(app, herdr.Tail(text, lines))
}

// What a prompt shows around its choices. ReadPrompt decides what the
// choices are; nothing here adds one or changes what a key means.

// Question is the line right above the choices when it asks something, else
// "".
func (p Prompt) Question() string {
	if len(p.Above) == 0 || !strings.HasSuffix(p.Above[0], "?") {
		return ""
	}
	return p.Above[0]
}

// Notes reads the lines under each choice of the menu ReadPrompt finds on a
// screen, by the choice's key: a description of the choice, or the rest of
// a label the terminal wrapped. A line belongs to a choice when it is
// indented further than the choice's number. Without a menu, Notes is nil.
func Notes(screen string) map[string]string {
	if len(ReadPrompt(screen).Options) == 0 {
		return nil
	}
	lines := strings.Split(screen, "\n")
	opts, first, _, _ := lastList(lines)
	notes := map[string]string{}
	next, key, column := 0, "", 0
	for _, line := range lines[first:] {
		if m := optionLine.FindStringSubmatchIndex(line); m != nil && next < len(opts) && line[m[4]:m[5]] == opts[next].Key {
			key, column = opts[next].Key, utf8.RuneCountInString(line[:m[4]])
			next++
			continue
		}
		text := bare(line)
		if text == "" || indent(line) <= column {
			if next == len(opts) {
				break // past the last choice and what hangs under it
			}
			continue
		}
		notes[key] = strings.TrimSpace(notes[key] + " " + text)
	}
	return notes
}

// indent is how far a line's text starts from the left, in characters.
func indent(line string) int {
	return utf8.RuneCountInString(line) - utf8.RuneCountInString(strings.TrimLeft(line, " \t│|"))
}

// The colours a choice button can have.
const (
	styleYes     = "success"
	styleAlsoYes = "primary"
	styleNo      = "danger"
)

var (
	saysYes = regexp.MustCompile(`(?i)^yes\b`)
	saysNo  = regexp.MustCompile(`(?i)^no\b`)
)

// style colours a choice by what its label says: the first that says yes,
// other ones that say yes, and those that say no. Any other choice has no
// colour: a colour must not claim more than the label does.
func style(o Option, yesSeen bool) string {
	_, text, _ := strings.Cut(o.Label, " · ")
	switch {
	case saysNo.MatchString(text):
		return styleNo
	case !saysYes.MatchString(text):
		return ""
	case yesSeen:
		return styleAlsoYes
	}
	return styleYes
}
