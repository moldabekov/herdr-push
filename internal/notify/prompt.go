package notify

import (
	"regexp"
	"strconv"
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
	if p := ReadPrompt(screen); len(p.Options) == 0 || p.Arrows {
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
	if strings.HasPrefix(o.Key, DataPick) {
		text = o.Label // a choice without a number has nothing before its text
	}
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

// A menu without numbers: a cursor marks one of its choices, and the arrow
// keys and Enter pick one. Claude Code asks whether to trust a folder this
// way.

const (
	// cursorMark is the cursor of such a menu. Only this one: ">" and "*"
	// start lines of ordinary text.
	cursorMark = "❯"
	// maxArrowChoices is the most choices such a menu has.
	maxArrowChoices = 9
)

var (
	// cursorLine matches the line the cursor is on: its text is group 1.
	cursorLine = regexp.MustCompile(`^[\s│|]*` + cursorMark + `\s+(\S.*?)[\s│|]*$`)
	// choiceText is the text of any other line, without its frame.
	choiceText = regexp.MustCompile(`^[\s│|]*(\S.*?)[\s│|]*$`)
)

// arrowMenu reads the menu without numbers at the end of a screen. It is
// read narrowly, because Enter takes whatever the cursor is on: the last
// line with the cursor, and the lines right above and below it whose text
// starts where the cursor's does, two to nine of them in all, with at most a
// few lines of hints under them. The input line of Claude Code has the
// cursor too, alone.
func arrowMenu(lines []string) Prompt {
	at := -1
	for i := len(lines) - 1; i >= 0 && at < 0; i-- {
		if strings.Contains(lines[i], cursorMark) {
			at = i
		}
	}
	if at < 0 {
		return Prompt{}
	}
	m := cursorLine.FindStringSubmatchIndex(lines[at])
	if m == nil {
		return Prompt{}
	}
	column := utf8.RuneCountInString(lines[at][:m[2]])
	first, last := at, at
	for first > 0 && inMenu(lines[first-1], column) {
		first--
	}
	for last < len(lines)-1 && inMenu(lines[last+1], column) {
		last++
	}
	if n := last - first + 1; n < 2 || n > maxArrowChoices || textLines(lines[last+1:]) > maxBelow {
		return Prompt{}
	}
	p := Prompt{Above: linesAbove(lines, first), Arrows: true, Cursor: at - first}
	for i := first; i <= last; i++ {
		var label string
		if i == at {
			label = lines[i][m[2]:m[3]]
		} else {
			label = choiceText.FindStringSubmatch(lines[i])[1]
		}
		p.Options = append(p.Options, Option{Key: DataPick + strconv.Itoa(i-first+1), Label: label})
	}
	return p
}

// inMenu reports whether a line is another choice of a menu without numbers
// whose text starts at column.
func inMenu(line string, column int) bool {
	return bare(line) != "" && !strings.Contains(line, cursorMark) && indent(line) == column
}

// textLines counts the lines that hold text.
func textLines(lines []string) int {
	n := 0
	for _, line := range lines {
		if bare(line) != "" {
			n++
		}
	}
	return n
}
