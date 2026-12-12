// Package picture draws the text of a terminal screen as an image, for
// places that cannot show fixed-width text well.
package picture

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/moldabekov/herdr-push/internal/cells"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

const (
	// Columns is how many characters fit on a line. A longer line wraps, as
	// in a terminal that narrow: a phone cannot show more and stay readable.
	Columns = 80
	// MaxLines is how many lines a picture shows: the last ones.
	MaxLines = 60

	minColumns = 40 // a picture is at least this wide, so a short text is not a sliver
	fontSize   = 24 // pixels
	lineGap    = 8
	lineHeight = fontSize + lineGap
	pad        = 24 // around the text
	ruleWeight = 2  // how thick a rule is drawn
	dashLength = 8  // of a dashed rule; the gap is as long
	dpi        = 72 // at 72 a point is a pixel
	// missing stands for a character the font has no shape for.
	missing = '?'
)

var (
	background = color.RGBA{0x18, 0x18, 0x1B, 0xFF}
	foreground = color.RGBA{0xE4, 0xE4, 0xE7, 0xFF}
	faint      = color.RGBA{0x71, 0x71, 0x7A, 0xFF}
)

// substitutes are stand-ins for characters terminals draw often and the
// font lacks.
var substitutes = map[rune]rune{
	'❯': '>', '›': '>', '▶': '>', '⏵': '>', '→': '>', '←': '<',
	'⏺': '●', '⎿': '└', '✻': '*', '✢': '*', '✽': '*', '✶': '*', '∗': '*',
	'─': '-', '╌': '-', '━': '-', '═': '=', '│': '|', '┃': '|',
	'╭': '+', '╮': '+', '╰': '+', '╯': '+',
	'…': '.', '·': '.', '•': '*', '◯': 'o', '○': 'o', '◐': 'o', '⏸': '=',
	'↑': '^', '↓': 'v', '▎': '|', '░': '.', '\t': ' ',
	'✓': 'v', '✔': 'v', '✗': 'x', '✘': 'x', '✕': 'x', '✖': 'x', '▾': 'v', '▸': '>',
	'▛': '█', '▜': '█', '▙': '█', '▟': '█', '▝': '▀', '▘': '▀', '▗': '▄', '▖': '▄',
}

// parsed is the font, read once. It is safe to share; a face made from it
// is not.
var parsed = sync.OnceValues(func() (*sfnt.Font, error) { return opentype.Parse(gomono.TTF) })

// has reports whether the font has a shape for r.
func has(r rune) bool {
	f, err := parsed()
	if err != nil {
		return false
	}
	i, err := f.GlyphIndex(&sfnt.Buffer{}, r)
	return err == nil && i != 0
}

// glyph returns the character to draw for r: r when the font has it, else
// its stand-in, else the missing mark.
func glyph(r rune) rune {
	if has(r) {
		return r
	}
	if s, ok := substitutes[r]; ok && has(s) {
		return s
	}
	return missing
}

// rules are the characters a terminal draws a line across the screen with.
// The value says whether the line is dashed.
var rules = map[rune]bool{'─': false, '━': false, '═': false, '╌': true, '┄': true, '┈': true}

// minRule is how long a run of one such character must be to be a rule.
const minRule = 8

// ruled reports whether a line only draws a rule: its indent, its length and
// whether it is dashed.
func ruled(line string) (indent, length int, dashed, ok bool) {
	text := strings.TrimLeft(line, " ")
	indent = utf8.RuneCountInString(line) - utf8.RuneCountInString(text)
	text = strings.TrimRight(text, " ")
	first, _ := utf8.DecodeRuneInString(text)
	dashed, known := rules[first]
	length = utf8.RuneCountInString(text)
	if !known || length < minRule || strings.Trim(text, string(first)) != "" {
		return 0, 0, false, false
	}
	return indent, length, dashed, true
}

// wrap breaks text into lines of at most cols cells. A line that goes on is
// indented as the line it continues, and two more. A rule is cut, not
// wrapped.
func wrap(text string, cols int) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(strings.ReplaceAll(line, "\t", " "), " \r")
		if _, _, _, ok := ruled(line); ok {
			out = append(out, string([]rune(line)[:min(cols, utf8.RuneCountInString(line))]))
			continue
		}
		out = append(out, wrapLine([]rune(line), cols)...)
	}
	return out
}

func wrapLine(line []rune, cols int) []string {
	indent := 0
	for indent < len(line) && line[indent] == ' ' {
		indent++
	}
	next := strings.Repeat(" ", min(indent+2, cols/2))
	var out []string
	prefix := ""
	for len(prefix)+cells.Width(string(line)) > cols {
		room := fits(line, cols-len(prefix))
		if room >= len(line) { // one character wider than the room: it cannot be broken
			break
		}
		cut := room
		for i := room; i > indent; i-- { // the last space the line still has room for
			if line[i] == ' ' {
				cut = i
				break
			}
		}
		out = append(out, prefix+strings.TrimRight(string(line[:cut]), " "))
		line = []rune(strings.TrimLeft(string(line[cut:]), " "))
		prefix, indent = next, 0
	}
	return append(out, prefix+string(line))
}

// fits returns how many runes of a line fit into room cells: one
// character at least, so that breaking a line always ends. A character
// made of several runes is not parted: the runes after its first take no
// cell, so they fit where it does.
func fits(line []rune, room int) int {
	widths := cells.Widths(string(line))
	n, used := 0, 0
	for n < len(line) && (n == 0 || used+widths[n] <= room) {
		used += widths[n]
		n++
	}
	return n
}

// PNG draws text as a terminal would show it: light on dark, in a fixed
// width. Blank text has no picture: PNG then returns nil and no error.
func PNG(text string) ([]byte, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	lines := wrap(text, Columns)
	if len(lines) > MaxLines {
		lines = lines[len(lines)-MaxLines:]
	}
	f, err := parsed()
	if err != nil {
		return nil, fmt.Errorf("picture: the font cannot be read: %w", err)
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: fontSize, DPI: dpi, Hinting: font.HintingFull})
	if err != nil {
		return nil, fmt.Errorf("picture: the font cannot be used: %w", err)
	}
	defer func() { _ = face.Close() }()
	cols := minColumns
	for _, line := range lines {
		cols = max(cols, cells.Width(line))
	}
	c := canvas{face: face, cell: cell(face)}
	c.img = image.NewRGBA(image.Rect(0, 0, 2*pad+min(cols, Columns)*c.cell, 2*pad+len(lines)*lineHeight))
	draw.Draw(c.img, c.img.Bounds(), image.NewUniform(background), image.Point{}, draw.Src)
	for i, line := range lines {
		c.line(i, line)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, c.img); err != nil {
		return nil, fmt.Errorf("picture: %w", err)
	}
	return out.Bytes(), nil
}

// cell is the width of one character, in pixels.
func cell(face font.Face) int {
	advance, ok := face.GlyphAdvance('M')
	if !ok {
		return fontSize / 2
	}
	return advance.Ceil()
}

type canvas struct {
	img  *image.RGBA
	face font.Face
	cell int
}

// line draws one line of text in row i. Every character sits in the cells
// a terminal gives it, so columns line up whatever stands in for a
// character: a wide one the font has no shape for is a mark and an empty
// cell. A rune that takes no cell is not drawn.
func (c canvas) line(i int, text string) {
	top := pad + i*lineHeight
	if indent, length, dashed, ok := ruled(text); ok {
		c.rule(top+lineHeight/2, pad+indent*c.cell, pad+(indent+length)*c.cell, dashed)
		return
	}
	d := font.Drawer{Dst: c.img, Src: image.NewUniform(foreground), Face: c.face}
	baseline := top + c.face.Metrics().Ascent.Ceil()
	col, widths := 0, cells.Widths(text)
	for i, r := range []rune(text) {
		if widths[i] == 0 {
			continue
		}
		if g := glyph(r); g != ' ' {
			d.Dot = fixed.P(pad+col*c.cell, baseline)
			d.DrawString(string(g))
		}
		col += widths[i]
	}
}

// rule draws a horizontal line from x0 to x1 around y.
func (c canvas) rule(y, x0, x1 int, dashed bool) {
	x1 = min(x1, c.img.Bounds().Max.X-pad)
	for x := x0; x < x1; x++ {
		if dashed && (x-x0)/dashLength%2 == 1 {
			continue
		}
		for w := 0; w < ruleWeight; w++ {
			c.img.SetRGBA(x, y+w, faint)
		}
	}
}
