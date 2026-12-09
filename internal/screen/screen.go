// Package screen turns the text of an agent's terminal screen into something
// to show a person: cleaned up, and for programs it knows, taken apart into
// what the agent said and what it asks.
//
// Nothing here decides what a key means. The choices a prompt offers are
// read in one place only, notify.ReadPrompt.
package screen

import (
	"strings"
	"unicode/utf8"
)

// Clean returns a screen as text to show: no trailing spaces, a run of blank
// lines as one, and no blank lines at either end. Indents stay.
func Clean(raw string) string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, line)
	}
	if n := len(out); n > 0 && out[n-1] == "" {
		out = out[:n-1]
	}
	return strings.Join(out, "\n")
}

// Width is how wide the terminal of a screen is, as far as the screen
// tells: the length of its widest line, in characters. A program that draws
// a line across the whole terminal gives the true width.
func Width(raw string) int {
	width := 0
	for _, line := range strings.Split(raw, "\n") {
		width = max(width, utf8.RuneCountInString(strings.TrimRight(line, " \t\r")))
	}
	return width
}

const (
	solidRule  = '─'
	dashedRule = '╌'
	// minRule is how long a line of dashes must be to count as a rule. A
	// shorter one is part of some text.
	minRule = 20
)

// ruled reports whether a line only draws a horizontal line across the
// screen, and whether that line is dashed.
func ruled(line string) (dashed, ok bool) {
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) < minRule {
		return false, false
	}
	first, _ := utf8.DecodeRuneInString(line)
	if first != solidRule && first != dashedRule {
		return false, false
	}
	for _, r := range line {
		if r != first {
			return false, false
		}
	}
	return first == dashedRule, true
}
