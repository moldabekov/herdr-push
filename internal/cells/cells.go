// Package cells says how many cells of a terminal a text takes.
//
// A terminal shows a wide character, as of Chinese, Japanese or Korean
// writing and most emoji, in two cells, and some runes in none: they change
// the character before them. So where a character stands on the screen is
// not where it stands in the text of its line.
//
// The widths are those of the Unicode table of East Asian widths, and four
// rules for characters made of several runes. Both were checked against a
// terminal of hc 0.1.23; testdata holds what it returned. Another terminal
// may count some characters differently.
package cells

import (
	"unicode"

	"golang.org/x/text/width"
)

const (
	joiner       = 0x200D // zero width joiner: what follows belongs to the character before
	asEmoji      = 0xFE0F // variation selector 16: show the character before as an emoji
	firstSkin    = 0x1F3FB
	lastSkin     = 0x1F3FF
	narrow, wide = 1, 2
)

// Widths returns how many cells each rune of s takes. The width of a
// character made of several runes stands on its first rune; the others
// have 0.
func Widths(s string) []int {
	var out []int
	base := -1 // the rune the next runes without a width of their own change
	joined := false
	for _, r := range s {
		w := 0
		switch {
		case r == joiner:
			joined = true
		case r == asEmoji:
			if base >= 0 && out[base] == narrow {
				out[base] = wide
			}
		case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf), r >= firstSkin && r <= lastSkin:
			// a mark, a format character or a skin tone: no cell
		case joined:
			joined = false
		default:
			w, base = own(r), len(out)
		}
		out = append(out, w)
	}
	return out
}

// own is the width of a rune that stands alone.
func own(r rune) int {
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return wide
	}
	return narrow
}

// Width returns how many cells s takes.
func Width(s string) int {
	n := 0
	for _, w := range Widths(s) {
		n += w
	}
	return n
}

// At returns the index of the rune of s that starts in cell col, counted
// from 0. No rune starts in the second cell of a wide character, nor past
// the end of s.
func At(s string, col int) (int, bool) {
	at := 0
	for i, w := range Widths(s) {
		if w == 0 {
			continue
		}
		if at >= col {
			return i, at == col
		}
		at += w
	}
	return 0, false
}
