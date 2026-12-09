package picture

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yatping/herdr-push/internal/screen"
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
