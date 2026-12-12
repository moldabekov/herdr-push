package notify

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The trust question of Claude Code: a menu whose choices have no numbers.
// A cursor marks one of them, and the arrow keys and Enter pick one.
const trustMenu = ` Accessing workspace:

 /w/api

 Quick safety check: Is this a project you created or one you trust?

 Claude Code'll be able to read, edit, and execute files here.

 Security guide

 ❯ No, exit
   Yes, I trust this folder

 enter to confirm · esc to cancel`

// onSecond is the same menu with the cursor on its second choice.
var onSecond = strings.NewReplacer(" ❯ No, exit", "   No, exit", "   Yes, I trust", " ❯ Yes, I trust").Replace(trustMenu)

func TestAMenuWithoutNumbersIsReadByItsCursor(t *testing.T) {
	p := ReadPrompt(trustMenu)
	want := []Option{{Key: "pick:1", Label: "No, exit"}, {Key: "pick:2", Label: "Yes, I trust this folder"}}
	if !p.Arrows || p.Cursor != 0 || !slices.Equal(p.Options, want) {
		t.Fatalf("read %+v, want its two choices, picked with the arrow keys, the cursor on the first", p)
	}
	if len(p.Above) == 0 || p.Above[0] != "Security guide" {
		t.Errorf("the lines above the choices are %q", p.Above)
	}
	moved := ReadPrompt(onSecond)
	if moved.Cursor != 1 || !moved.Same(p) || !p.Same(moved) {
		t.Errorf("with the cursor on the second choice: %+v; want the same menu, the cursor there", moved)
	}
}

// Only the trust question of the screens the screen package keeps is a menu
// without numbers. Every other one reads as it did.
func TestOfTheRealScreensOnlyTheTrustQuestionIsAMenuWithoutNumbers(t *testing.T) {
	files, err := filepath.Glob("../screen/testdata/claude-code/*.txt")
	if err != nil || len(files) == 0 {
		t.Fatalf("no screens: %v", err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		p := ReadPrompt(PromptScreen("claude-code", string(raw), 30))
		trust := filepath.Base(file) == "trust.txt"
		if p.Arrows != trust || trust && len(p.Options) != 2 {
			t.Errorf("%s reads as %+v", filepath.Base(file), p)
		}
	}
}

func TestWhatOnlyLooksLikeAMenuIsNone(t *testing.T) {
	for name, screen := range map[string]string{
		"the input line of Claude Code": "────────\n❯ \n────────\n  ? for shortcuts",
		"a line typed into it":          "────────\n❯ fix the flaky test\n────────\n  ? for shortcuts",
		"one choice":                    " ❯ No, exit\n\n enter to confirm",
		"lines that are not lined up":   " ❯ No, exit\n     Yes, I trust this folder",
		"a gap between the lines":       " ❯ No, exit\n\n   Yes, I trust this folder",
		"two cursors":                   " ❯ No, exit\n ❯ Yes, I trust this folder",
		"a quote":                       " > No, exit\n   Yes, I trust this folder",
		"a list":                        " * No, exit\n   Yes, I trust this folder",
		"too much under it":             " ❯ No, exit\n   Yes, I trust this folder\n\n a\n b\n c\n d",
		"more than nine lines":          " ❯ a\n" + strings.Repeat("   b\n", 9),
	} {
		if p := ReadPrompt(screen); len(p.Options) != 0 || p.Arrows {
			t.Errorf("%s reads as a menu: %+v", name, p)
		}
	}
}

// A numbered menu is read as before, also with a cursor that has the look of
// one without numbers.
func TestANumberedMenuStaysOne(t *testing.T) {
	p := ReadPrompt("Do you want to proceed?\n ❯ 1. Yes\n   2. No")
	if p.Arrows || !slices.Equal(p.Options, []Option{{Key: "1", Label: "1 · Yes"}, {Key: "2", Label: "2 · No"}}) {
		t.Errorf("read %+v, want the numbered choices", p)
	}
	unnumbered := Prompt{Options: p.Options, Above: p.Above, Arrows: true}
	if p.Same(unnumbered) || unnumbered.Same(p) {
		t.Error("a menu without numbers is the same as a numbered one with the same choices")
	}
}

func TestAMenuWithoutNumbersHasAButtonForEachChoiceAndNoNumbers(t *testing.T) {
	rows := Buttons(Message{Event: "blocked", Screen: trustMenu})
	var got []string
	for _, row := range rows {
		for _, b := range row {
			got = append(got, b.Text+"|"+b.Data+"|"+b.Style)
		}
	}
	want := []string{"No, exit|pick:1|danger", "Yes, I trust this folder|pick:2|success", "⎋ Esc|key:esc|", "📄 Read|read|"}
	if !slices.Equal(got, want) {
		t.Errorf("buttons %q\n want %q", got, want)
	}
	if Notes(trustMenu) != nil {
		t.Errorf("a menu without numbers has notes %v", Notes(trustMenu))
	}
}

func TestTheHintUnderAMenuWithoutNumbersAsksForNoNumber(t *testing.T) {
	bot := &Telegram{ChatID: "42"}
	for name, m := range map[string]Message{
		"without numbers": {Event: "blocked", Screen: trustMenu},
		"numbered":        {Event: "blocked", Screen: "Do you want to proceed?\n❯ 1. Yes\n  2. No"},
	} {
		plain := bot.Text(m, true)
		rich := bot.richFooter(m, true)
		numbered := name == "numbered"
		for layout, text := range map[string]string{"plain": plain, "rich": rich} {
			if strings.Contains(text, "reply with its number") != numbered || !strings.Contains(text, "Tap a choice") {
				t.Errorf("%s, %s layout: the hint is in %q", name, layout, text)
			}
		}
	}
}
