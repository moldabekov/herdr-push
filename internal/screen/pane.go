package screen

import "strings"

// Claude Code can show a panel at the right of what it says: a diff, its
// agents. A border runs between the two on every line, down to the frame, or
// to the end of the screen when a dialog is shown: the dialog is drawn left
// of the border too.
const (
	paneBorder   = '│'
	minPaneLines = 5 // fewer lines with a border prove no panel
	// minPaneLeft is the least room a panel leaves at its left. A quote or
	// a file tree the agent drew has its border nearer to the edge.
	minPaneLeft = 20
	// wideSlack is how many places left of its column a border may stand.
	// A character two cells wide moves everything after it one place left
	// in the text of its line.
	wideSlack = 4
)

// pane returns the lines of a screen without a panel at their right, and the
// width of what is left. For a screen without a panel ok is false and the
// lines are as they were.
//
// A border is a panel's when it stands in one column, minPaneLeft or more
// from the left, on minPaneLines lines in a row at least, and ends where the
// frame begins or the screen ends. A table the agent drew has borders too,
// but text follows it. Lines further
// up may be without the border: they scrolled away before the panel opened.
func pane(lines []string) (left []string, width int, ok bool) {
	col := borderColumn(lines)
	if col < 0 {
		return lines, 0, false
	}
	last := len(lines) - 1
	for ; last >= 0; last-- {
		if _, ok := borderAt(lines[last], col); ok {
			break
		}
	}
	first := last
	for first > 0 {
		if _, ok := borderAt(lines[first-1], col); !ok {
			break
		}
		first--
	}
	n := last - first + 1
	if n < minPaneLines || !endsThePane(lines[last+1:]) {
		return lines, 0, false
	}
	left = append([]string(nil), lines...)
	for i := first; i <= last; i++ {
		at, _ := borderAt(lines[i], col)
		left[i] = strings.TrimRight(string([]rune(lines[i])[:at]), " ")
	}
	return left, col, true
}

// borderColumn returns the column most lines have a border in, of those that
// leave room at their left, or -1.
func borderColumn(lines []string) int {
	count := map[int]int{}
	for _, line := range lines {
		col := 0
		for _, r := range line {
			if r == paneBorder && col >= minPaneLeft {
				count[col]++
			}
			col++
		}
	}
	best := -1
	for col, n := range count {
		if n > count[best] || n == count[best] && col < best {
			best = col
		}
	}
	return best
}

// borderAt finds the border of a line: in column col, or a few places left
// of it.
func borderAt(line string, col int) (int, bool) {
	r := []rune(line)
	for at := col; at >= 0 && at >= col-wideSlack; at-- {
		if at < len(r) && r[at] == paneBorder {
			return at, true
		}
	}
	return 0, false
}

// endsThePane reports whether what follows the last line with a border is
// the frame, or nothing.
func endsThePane(below []string) bool {
	for _, line := range below {
		if strings.TrimSpace(line) == "" {
			continue
		}
		dashed, ok := ruled(line)
		return ok && !dashed
	}
	return true
}

// Main returns a screen without what its program shows beside the part the
// agent speaks in: the panel at the right of a Claude Code screen. A line
// stays a line. A screen without a panel, and the screen of another
// program, are returned as they are.
func Main(app, raw string) string {
	if app != appClaudeCode {
		return raw
	}
	lines, _, ok := pane(strings.Split(raw, "\n"))
	if !ok {
		return raw
	}
	return strings.Join(lines, "\n")
}
