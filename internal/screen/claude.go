package screen

import (
	"regexp"
	"strings"

	"github.com/moldabekov/herdr-push/internal/cells"
)

// What Claude Code draws, as of 2.1.340.
//
// A screen that asks nothing ends with a frame: a rule, the input line, a
// rule, and the status bar. A screen that asks replaces the frame with a
// dialog under one rule: a title, sometimes a command or a diff between two
// dashed rules, the question and its choices.
//
// A panel may stand at the right of all that, see pane.
//
// Above either is the transcript. A line that starts in the first column
// starts something: "❯ " what the person wrote, "⏺ " what the agent wrote or
// a tool it called, anything else a note of the program. What belongs to it
// follows indented. Tool results hang under a "⎿".
const (
	userMark   = "❯"
	resultMark = "⎿"
	bashTitle  = "Bash command"
	langBash   = "bash"
)

var (
	agentMarks = []string{"⏺ ", "● "}
	// toolCall is a tool the agent called, shown by name: "⏺ Update(main.go)".
	toolCall = regexp.MustCompile(`^[⏺●] \w+\(.*\)$`)
	// toolStatus is a line of the program about a tool it runs for the
	// agent, shown under the agent's mark: "⏺ Advising using Mythos 5.2".
	toolStatus = regexp.MustCompile(`^[⏺●] Advising using \S.*$`)
	// toolsFolded is the line tool calls are folded away into: "Ran 1 shell
	// command", "Searched for 1 pattern", "Listed 1 directory", "Read 1
	// file, ran 2 shell commands". No sentence: each part is a verb, a
	// count and what was counted, and no full stop ends it.
	toolsFolded = regexp.MustCompile(`^\s*[A-Z][a-z]+(?: [a-z]+)* \d+ [a-z ]+(?:, [a-z]+(?: [a-z]+)* \d+ [a-z ]+)*$`)
	// listItem is the mark that starts an item of a list.
	listItem = regexp.MustCompile(`^(?:[-*•]|\d+[.)])\s+`)
)

func readClaude(raw string, asks bool) View {
	// Text wraps at the width of the frame, or of what is left of a panel.
	width := 0
	lines, left, beside := pane(strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n"))
	if beside {
		width = left
	}
	clean := Clean(strings.Join(lines, "\n"))
	lines = strings.Split(clean, "\n")
	cut, ok := frame(lines, asks)
	if !ok {
		return View{Rest: Clean(raw)} // as it is, panel and all
	}
	if !beside {
		// The frame is as wide as the terminal is now. Older lines may
		// be wider: the terminal was, when they were written.
		width = cells.Width(strings.TrimSpace(lines[cut]))
	}
	v := View{Known: true, Rest: clean, Said: said(lines[:cut], width)}
	if !asks {
		v.Rest = Clean(strings.Join(lines[:cut], "\n"))
		return v
	}
	v.Title, v.Body = dialog(lines[cut+1:])
	if v.Title == bashTitle {
		v.Lang = langBash
	}
	return v
}

// frame finds the line where the transcript ends: the rule over the dialog
// when the agent asks, else the rule over the input line. It reports false
// for a screen that has no such line, and for one that should show a dialog
// but shows the input line.
func frame(lines []string, asks bool) (int, bool) {
	var rules []int
	for i, line := range lines {
		if dashed, ok := ruled(line); ok && !dashed {
			rules = append(rules, i)
		}
	}
	n := len(rules)
	boxed := n >= 2 && inputBox(lines[rules[n-2]+1:rules[n-1]])
	switch {
	case asks && n >= 1 && !boxed:
		return rules[n-1], true
	case !asks && boxed:
		return rules[n-2], true
	}
	return 0, false
}

// inputBox reports whether the lines between two rules are the input line.
func inputBox(between []string) bool {
	return len(between) > 0 && strings.HasPrefix(between[0], userMark)
}

// dialog reads the title of a dialog and what it is about.
func dialog(lines []string) (title, body string) {
	var dashes []int
	for i, line := range lines {
		if title == "" {
			title = strings.TrimSpace(line)
		}
		if dashed, ok := ruled(line); ok && dashed {
			dashes = append(dashes, i)
		}
	}
	if len(dashes) < 2 {
		return title, ""
	}
	return title, undent(lines[dashes[0]+1 : dashes[1]])
}

// undent joins lines without the indent they all share.
func undent(lines []string) string {
	shared := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if in := len(line) - len(strings.TrimLeft(line, " ")); shared < 0 || in < shared {
			shared = in
		}
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		if len(line) >= shared && shared > 0 {
			line = line[shared:]
		}
		out[i] = line
	}
	return Clean(strings.Join(out, "\n"))
}

// said returns the agent's last message: what it wrote last after the
// person's last message. A turn has many steps, and what the agent said on
// the way is not what it ends with.
//
// The message starts at the agent's last mark that is no tool call, and goes
// on in the indented paragraphs after it, up to its next tool call or a note
// of the program: what follows those is a tool's output or the note's own
// text. An indented paragraph further up may be the rest of the person's own
// message.
func said(transcript []string, width int) []Block {
	last := 0
	for i, line := range transcript {
		if strings.HasPrefix(line, userMark) {
			last = i
		}
	}
	ps := paragraphs(transcript[last:])
	start := -1
	for i, p := range ps {
		if agents(p[0]) && !tool(p) {
			start = i
		}
	}
	if start < 0 {
		return nil
	}
	var out []Block
	for _, p := range ps[start:] {
		if tool(p) || !agents(p[0]) && !strings.HasPrefix(p[0], " ") {
			break // its next tool call, or a note of the program
		}
		if len(p) == 1 && toolsFolded.MatchString(p[0]) {
			continue
		}
		out = append(out, blocks(p, width)...)
	}
	return out
}

// agents reports whether a line starts something the agent wrote.
func agents(line string) bool {
	for _, mark := range agentMarks {
		if strings.HasPrefix(line, mark) {
			return true
		}
	}
	return false
}

// tool reports whether a paragraph shows a tool call or its result.
func tool(p []string) bool {
	if toolCall.MatchString(p[0]) || toolStatus.MatchString(p[0]) {
		return true
	}
	for _, line := range p {
		if strings.HasPrefix(strings.TrimSpace(line), resultMark) {
			return true
		}
	}
	return false
}

// paragraphs splits lines at blank lines and at every line that starts in
// the first column.
func paragraphs(lines []string) [][]string {
	var out [][]string
	var cur []string
	for _, line := range lines {
		blank := strings.TrimSpace(line) == ""
		if (blank || !strings.HasPrefix(line, " ")) && len(cur) > 0 {
			out, cur = append(out, cur), nil
		}
		if !blank {
			cur = append(cur, line)
		}
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// blocks turns the lines of one paragraph on screen into paragraphs and
// lists as the agent wrote them: a line the terminal wrapped is joined to
// the one it continues, and a run of list items becomes a list.
func blocks(p []string, width int) []Block {
	var out []Block
	for _, line := range unwrap(p, width) {
		item := listItem.FindString(line)
		text := strings.TrimSpace(line[len(item):])
		if n := len(out); n > 0 && out[n-1].List == (item != "") {
			out[n-1].Lines = append(out[n-1].Lines, text)
			continue
		}
		out = append(out, Block{List: item != "", Lines: []string{text}})
	}
	return out
}

// unwrap returns the lines of a paragraph as written, without the agent's
// mark and the indent. A terminal breaks a line where the next word does not
// fit any more. So a line continues the one above when its first word would
// not have fit there, and it does not start a list item.
func unwrap(p []string, width int) []string {
	var out []string
	above := 0 // the length on screen of the line above
	for i, raw := range p {
		text := strings.TrimSpace(raw)
		if i == 0 {
			for _, mark := range agentMarks {
				text = strings.TrimPrefix(text, mark)
			}
		}
		word, _, _ := strings.Cut(text, " ")
		wrapped := i > 0 && above+1+cells.Width(word) > width && !listItem.MatchString(text)
		above = cells.Width(raw)
		if wrapped {
			out[len(out)-1] += " " + text
			continue
		}
		out = append(out, text)
	}
	return out
}
