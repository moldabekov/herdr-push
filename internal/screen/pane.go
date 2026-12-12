package screen

import (
	"strings"

	"github.com/moldabekov/herdr-push/internal/cells"
)

// Claude Code can show a panel at the right of what it says: a diff, its
// agents. A border runs between the two on every line, down to the frame, or
// to the end of the screen when a dialog is shown: the dialog is drawn left
// of the border too.
const (
	paneBorder   = '│'
	minPaneLines = 5 // fewer lines with a border prove no panel
	// minPaneLeft is the least room a panel leaves at its left, in cells.
	// A quote or a file tree the agent drew has its border nearer to the
	// edge.
	minPaneLeft = 20
)

// pane returns the lines of a screen without a panel at their right, and the
// width of what is left. For a screen without a panel ok is false and the
// lines are as they were.
//
// A border is a panel's when it stands in one cell of the terminal,
// minPaneLeft or more from the left, on minPaneLines lines in a row at
// least, and ends where the frame begins or the screen ends. The cell is
// what counts, not the place in the text of a line: wide characters left
// of the border move it there (see package cells). A table the agent drew has borders too,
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

// borderColumn returns the cell most lines have a border in, of those that
// leave room at their left, or -1.
func borderColumn(lines []string) int {
	count := map[int]int{}
	for _, line := range lines {
		if !strings.ContainsRune(line, paneBorder) {
			continue
		}
		col, widths := 0, cells.Widths(line)
		for i, r := range []rune(line) {
			if r == paneBorder && col >= minPaneLeft {
				count[col]++
			}
			col += widths[i]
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

// borderAt finds the border of a line in cell col: where it stands in the
// runes of the line.
func borderAt(line string, col int) (int, bool) {
	at, ok := cells.At(line, col)
	if !ok || []rune(line)[at] != paneBorder {
		return 0, false
	}
	return at, true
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
