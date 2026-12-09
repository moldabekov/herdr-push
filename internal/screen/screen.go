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

	"github.com/yatping/herdr-push/internal/cells"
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
// tells: the length of its widest line, in cells. A program that draws a
// line across the whole terminal gives the true width.
func Width(raw string) int {
	width := 0
	for _, line := range strings.Split(raw, "\n") {
		width = max(width, cells.Width(strings.TrimRight(line, " \t\r")))
	}
	return width
}

const (
	solidRule  = '─'
	dashedRule = '╌'
	// minRule is how long a line of dashes must be to count as a rule. A
	// shorter one is part of some text.
	minRule = 20
	// maxRuleLabel is how long a label written into a rule may be.
	maxRuleLabel = 24
)

// ruled reports whether a line draws a rule across the screen, and whether
// it is dashed. A solid rule may carry one short label, as the rule over
// Claude Code's input line can: "────── label ─".
func ruled(line string) (dashed, ok bool) {
	line = strings.TrimSpace(line)
	first, _ := utf8.DecodeRuneInString(line)
	if first != solidRule && first != dashedRule {
		return false, false
	}
	if strings.Count(line, string(first)) < minRule {
		return false, false
	}
	label := strings.Trim(line, string(first)) // what stands between the rule's two parts
	switch {
	case label == "":
		return first == dashedRule, true
	case first == dashedRule, utf8.RuneCountInString(label) > maxRuleLabel:
		return false, false
	case !strings.HasPrefix(label, " "), strings.ContainsAny(label, string(solidRule)+string(dashedRule)):
		return false, false // not words set off from the rule, or a second rule
	}
	return false, true
}
