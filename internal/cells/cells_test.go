package cells

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// measuredAt is the cell the border of every row of the fixture was put in.
const measuredAt = 40

// The fixture is what a terminal of hc 0.1.23 returned for rows that were
// printed like this: some text, then a border put in cell 40 by a cursor
// movement, then the row's name. Where the border stands in the text of a
// row says how many cells the terminal gave the text before it.
func TestTheBorderOfEveryMeasuredRowStandsInItsCell(t *testing.T) {
	data, err := os.ReadFile("testdata/hc-0.1.23.txt")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(rows) < 20 {
		t.Fatalf("only %d rows", len(rows))
	}
	for _, row := range rows {
		body, name, _ := strings.Cut(row, "│")
		if got := Width(body); got != measuredAt {
			t.Errorf("%s: the text before the border takes %d cells, the terminal gave it %d", name, got, measuredAt)
		}
		at, ok := At(row, measuredAt)
		if !ok || []rune(row)[at] != '│' {
			t.Errorf("%s: cell %d holds rune %d (found %v), want the border", name, measuredAt, at, ok)
		}
	}
}

// The width of what a terminal shows as one character stands on its first
// rune. The runes that only change it take no cell of their own.
func TestAWidthStandsOnTheFirstRuneOfACharacter(t *testing.T) {
	cases := map[string][]int{
		"":            nil,
		"ab":          {1, 1},
		"漢a":          {2, 1},
		"⚠️!":         {2, 0, 1},          // shown as an emoji: two cells
		"⚠!":          {1, 1},             // shown as text: one
		"éx":         {1, 0, 1},          // an accent that combines
		"1️⃣":         {2, 0, 0},          // a keycap
		"👍\U0001F3FD": {2, 0},             // a skin tone
		"👨‍👩‍👧.":      {2, 0, 0, 0, 0, 1}, // a family, joined to one
	}
	for s, want := range cases {
		if got := Widths(s); !slices.Equal(got, want) {
			t.Errorf("Widths(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestNoRuneStartsInTheSecondCellOfAWideCharacter(t *testing.T) {
	if at, ok := At("漢a", 2); !ok || at != 1 {
		t.Errorf("cell 2 of 漢a = rune %d (found %v), want rune 1", at, ok)
	}
	if _, ok := At("漢a", 1); ok {
		t.Error("cell 1 is the second half of the wide character: no rune starts there")
	}
	if _, ok := At("ab", 5); ok {
		t.Error("a cell past the end of the text holds no rune")
	}
	// A rune that takes no cell does not stand for the cell after it.
	if at, ok := At("éx", 1); !ok || at != 2 {
		t.Errorf("cell 1 of an accented e and x = rune %d (found %v), want rune 2", at, ok)
	}
}
