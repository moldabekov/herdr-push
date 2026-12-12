package picture

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/moldabekov/herdr-push/internal/cells"
	"github.com/moldabekov/herdr-push/internal/screen"
)

func decode(t *testing.T, text string) image.Image {
	t.Helper()
	data, err := PNG(text)
	if err != nil {
		t.Fatal(err)
	}
	if data == nil {
		t.Fatalf("no picture for %q", text)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("not a PNG: %v", err)
	}
	return img
}

func size(t *testing.T, text string) (width, height int) {
	t.Helper()
	b := decode(t, text).Bounds()
	return b.Dx(), b.Dy()
}

func TestAPictureIsAPNGOfItsLines(t *testing.T) {
	_, two := size(t, "one\ntwo")
	if want := 2*pad + 2*lineHeight; two != want {
		t.Errorf("two lines are %d pixels high, want %d", two, want)
	}
	if _, three := size(t, "one\ntwo\nthree"); three != two+lineHeight {
		t.Errorf("a third line adds %d pixels, want %d", three-two, lineHeight)
	}
}

func TestAPictureShowsItsText(t *testing.T) {
	img := decode(t, "hello")
	lit := 0
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if r, g, bl, _ := img.At(x, y).RGBA(); r > 0x8000 && g > 0x8000 && bl > 0x8000 {
				lit++
			}
		}
	}
	if lit < 50 {
		t.Errorf("only %d light pixels: the text was not drawn", lit)
	}
	if r, _, _, _ := img.At(0, 0).RGBA(); r > 0x4000 {
		t.Error("the background must be dark")
	}
}

func TestAPictureIsNeverWiderThanItsColumns(t *testing.T) {
	wide, _ := size(t, strings.Repeat("x", 281))
	full, _ := size(t, strings.Repeat("x", Columns))
	if wide != full {
		t.Errorf("281 characters give %d pixels, %d characters give %d: they must be the same", wide, Columns, full)
	}
	short, _ := size(t, "hi")
	least, _ := size(t, strings.Repeat("x", minColumns))
	if short != least || short >= full {
		t.Errorf("a short text is %d pixels wide, want %d (and less than %d)", short, least, full)
	}
}

func TestALongLineWrapsAndKeepsItsIndent(t *testing.T) {
	line := "  " + strings.TrimSpace(strings.Repeat("word ", 20))
	got := wrap(line, 20)
	if len(got) < 5 {
		t.Fatalf("wrapped into %d lines: %q", len(got), got)
	}
	for i, l := range got {
		if n := utf8.RuneCountInString(l); n > 20 {
			t.Errorf("line %d is %d characters: %q", i, n, l)
		}
		if i > 0 && (!strings.HasPrefix(l, "    w") || strings.HasSuffix(l, " ")) {
			t.Errorf("line %d must continue with four spaces and end with a word: %q", i, l)
		}
	}
	if joined := strings.Join(strings.Fields(strings.Join(got, " ")), " "); joined != strings.TrimSpace(line) {
		t.Errorf("wrapping lost text: %q", joined)
	}
}

func TestAWordLongerThanALineIsCut(t *testing.T) {
	got := wrap(strings.Repeat("x", 50), 20)
	want := []string{strings.Repeat("x", 20), "  " + strings.Repeat("x", 18), "  " + strings.Repeat("x", 12)}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("wrapped into %q, want %q", got, want)
	}
}

func TestARuleIsCutToTheWidth(t *testing.T) {
	for _, dash := range []string{"─", "╌"} {
		got := wrap(strings.Repeat(dash, 281), Columns)
		if len(got) != 1 || got[0] != strings.Repeat(dash, Columns) {
			t.Errorf("a rule of 281 %s became %d lines, the first %d long", dash, len(got), utf8.RuneCountInString(got[0]))
		}
	}
	if got := wrap(strings.Repeat("─", 30), Columns); len(got) != 1 || got[0] != strings.Repeat("─", 30) {
		t.Errorf("a short rule must stay as it is, got %q", got)
	}
}

func TestOnlyTheLastLinesAreDrawn(t *testing.T) {
	_, most := size(t, strings.Repeat("line\n", MaxLines))
	_, more := size(t, strings.Repeat("line\n", 200))
	if more != most {
		t.Errorf("200 lines are %d pixels high, want the %d of %d lines", more, most, MaxLines)
	}
}

func TestEveryCharacterOfTheSampleScreensCanBeDrawn(t *testing.T) {
	asks := map[string]bool{"trust": true, "bash": true, "edit": true, "question": true, "narrow": true, "done": false, "panel-bash": true, "panel-done": false, "fold-done": false}
	for name, ask := range asks {
		raw, err := os.ReadFile("../screen/testdata/claude-code/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		v := screen.Read("claude-code", string(raw), ask)
		if !v.Known {
			t.Fatalf("%s: the sample was not recognised", name)
		}
		lost := map[rune]bool{}
		for _, r := range v.Rest {
			if r == '\n' || r == missing {
				continue
			}
			if g := glyph(r); g == missing || !has(g) {
				lost[r] = true
			}
		}
		for r := range lost {
			t.Errorf("%s: %q (U+%04X) cannot be drawn", name, r, r)
		}
	}
}

func TestACharacterTheFontLacksDoesNotBreakThePicture(t *testing.T) {
	if _, h := size(t, "日本語 🙂 \ttab"); h != 2*pad+lineHeight {
		t.Errorf("height %d, want one line", h)
	}
	if glyph('日') != missing || glyph('') != missing {
		t.Error("a character the font lacks, and has no stand-in for, is drawn as the missing mark")
	}
	if glyph('a') != 'a' {
		t.Error("a character the font has is drawn as itself")
	}
}

func TestAnEmptyScreenHasNoPicture(t *testing.T) {
	for _, text := range []string{"", "  \n", "\n\n\t\n"} {
		if data, err := PNG(text); data != nil || err != nil {
			t.Errorf("PNG(%q) = %d bytes, %v; want nothing", text, len(data), err)
		}
	}
}

// lit returns the first and the last column of row i that has a light pixel
// right of a cell, or -1 and -1.
func lit(t *testing.T, img image.Image, row, fromCell int) (first, last int) {
	t.Helper()
	first, last = -1, -1
	least, _ := size(t, "x") // a picture of the least width: minColumns cells and its padding
	c := (least - 2*pad) / minColumns
	for x := pad + fromCell*c; x < img.Bounds().Max.X; x++ {
		for y := pad + row*lineHeight; y < pad+(row+1)*lineHeight; y++ {
			if r, g, b, _ := img.At(x, y).RGBA(); r > 0x8000 && g > 0x8000 && b > 0x8000 {
				if first < 0 {
					first = x
				}
				last = x
			}
		}
	}
	return first, last
}

// A terminal gives a wide character two cells, and none to a rune that
// only changes the character before it. A picture that gave each one cell
// would draw everything after it in the wrong place: a border of a panel
// would not be a straight line any more.
func TestWhatFollowsAWideCharacterIsDrawnInItsCell(t *testing.T) {
	rows := []string{
		strings.Repeat("a", 20) + "│",
		strings.Repeat("漢", 10) + "│",
		"😀🎉" + strings.Repeat(" ", 16) + "│",
		"⚠\uFE0F e\u0301 👨\u200D👩\u200D👧" + strings.Repeat(" ", 13) + "│",
	}
	img := decode(t, strings.Join(rows, "\n"))
	wantFirst, wantLast := lit(t, img, 0, 20)
	if wantFirst < 0 {
		t.Fatal("the border of the first row was not drawn")
	}
	for i := 1; i < len(rows); i++ {
		if first, last := lit(t, img, i, 20); first != wantFirst || last != wantLast {
			t.Errorf("row %d (%q): what stands in cell 20 is drawn at %d–%d, in the row of narrow text at %d–%d", i, rows[i], first, last, wantFirst, wantLast)
		}
	}
}

// A line is as long as its cells. One of wide characters is broken at half
// as many of them, or its end would be outside the picture.
func TestALineOfWideCharactersWrapsAtItsCells(t *testing.T) {
	// Half of Columns fill the first line. The line that goes on is
	// indented by two cells, so it holds one character less.
	text := strings.Repeat("漢", Columns-1)
	lines := wrap(text, Columns)
	if len(lines) != 2 {
		t.Fatalf("%d wide characters became %d lines, want 2: %q", Columns-1, len(lines), lines)
	}
	for _, l := range lines {
		if cells.Width(l) > Columns {
			t.Errorf("a line of %d cells in a picture of %d", cells.Width(l), Columns)
		}
	}
	if got := strings.ReplaceAll(strings.Join(lines, ""), " ", ""); got != text {
		t.Error("the lines do not hold the text any more")
	}
	wide, high := size(t, text)
	full, one := size(t, strings.Repeat("x", Columns))
	if wide != full || high != one+lineHeight {
		t.Errorf("the picture is %d by %d pixels, want %d by %d: as wide as its columns, and two lines", wide, high, full, one+lineHeight)
	}
}

// A character made of several runes is never broken in two.
func TestACharacterOfSeveralRunesStaysWholeWhenALineIsBroken(t *testing.T) {
	family := "👨\u200D👩\u200D👧"
	for _, l := range wrap(strings.Repeat(family, Columns), Columns) {
		if rest := strings.ReplaceAll(strings.TrimSpace(l), family, ""); rest != "" {
			t.Fatalf("a line holds a part of a character: %q", rest)
		}
	}
}

// A character wider than the room a line has is not broken, and does not
// stop the picture from being made: it stands on a line of its own.
func TestACharacterWiderThanALineStillEndsTheWrapping(t *testing.T) {
	done := make(chan []string, 1)
	go func() { done <- wrap("漢字", 1) }()
	select {
	case lines := <-done:
		if len(lines) != 2 || lines[0] != "漢" || lines[1] != "字" {
			t.Errorf("lines = %q, want one character on each", lines)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wrapping a wide character into one cell never ends")
	}
}
