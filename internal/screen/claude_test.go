package screen

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/moldabekov/herdr-push/internal/cells"
)

const claude = "claude-code"

// para is a paragraph of the given lines.
func para(lines ...string) Block { return Block{Lines: lines} }

// list is a list of the given items.
func list(items ...string) Block { return Block{List: true, Lines: items} }

func wantBlocks(t *testing.T, got []Block, want ...Block) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("said\n%#v\nwant\n%#v", got, want)
	}
}

func TestAPermissionDialogIsReadAsWhatWasSaidAndWhatRuns(t *testing.T) {
	v := Read(claude, fixture(t, "bash"), true)
	if !v.Known {
		t.Fatal("the screen was not recognised")
	}
	wantBlocks(t, v.Said, para("I'm going to delete the untracked build/ directory, which holds the previous build output. Then I'll run make release to rebuild the project from scratch."))
	if v.Title != "Bash command" || v.Body != "rm -rf build/ && make release" || v.Lang != "bash" {
		t.Errorf("title %q, body %q, lang %q", v.Title, v.Body, v.Lang)
	}
	if !strings.Contains(v.Rest, "Do you want to proceed?") || !strings.Contains(v.Rest, "4. No") {
		t.Errorf("the rest must show the dialog a person answers:\n%s", v.Rest)
	}
}

func TestAnEditDialogCarriesItsDiff(t *testing.T) {
	v := Read(claude, fixture(t, "edit"), true)
	wantBlocks(t, v.Said)
	want := "1  package main\n2\n3  func main() {\n4 -  println(\"hello\")\n4 +  println(\"hello, world\")\n5  }"
	if !v.Known || v.Title != "Edit file" || v.Body != want || v.Lang != "" {
		t.Errorf("known %v, title %q, lang %q, body\n%s\nwant\n%s", v.Known, v.Title, v.Lang, v.Body, want)
	}
}

func TestAQuestionDialogHasNoBody(t *testing.T) {
	v := Read(claude, fixture(t, "question"), true)
	wantBlocks(t, v.Said)
	if !v.Known || v.Title != "Ask · Database" || v.Body != "" {
		t.Errorf("known %v, title %q, body %q", v.Known, v.Title, v.Body)
	}
}

func TestADialogWithoutNumbersIsStillKnown(t *testing.T) {
	v := Read(claude, fixture(t, "trust"), true)
	wantBlocks(t, v.Said)
	if !v.Known || v.Title != "Accessing workspace:" || v.Body != "" {
		t.Errorf("known %v, title %q, body %q", v.Known, v.Title, v.Body)
	}
}

func TestAFinishedTurnIsReadAsParagraphsAndLists(t *testing.T) {
	v := Read(claude, fixture(t, "done"), false)
	if !v.Known {
		t.Fatal("the screen was not recognised")
	}
	wantBlocks(t, v.Said,
		para(`main.go is a minimal Go program. It declares package main and defines func main(), the entry point that runs when the program starts. Its only statement is println("hello").`),
		// On screen this one is two lines: it wrapped at the terminal's edge.
		para("println is a built-in function, not part of the standard library. It writes to standard error rather than standard output, and its formatting is not guaranteed to be stable. The file does not import any packages."),
		list("Use fmt.Println so the output goes to standard output and matches normal Go conventions.",
			"Move the greeting into a small function, such as greet() string, so it can be unit tested without capturing stderr."),
		para("package main"),
		para(`import "fmt"`),
		para(`func main() { fmt.Println("hello") }`),
	)
	if v.Title != "" || v.Body != "" {
		t.Errorf("a screen that asks nothing has no dialog: title %q, body %q", v.Title, v.Body)
	}
}

func TestTheFrameOfAFinishedTurnIsCutFromTheRest(t *testing.T) {
	v := Read(claude, fixture(t, "done"), false)
	if !strings.HasSuffix(v.Rest, "✻ Baked for 2s · done 5:55 PM") {
		t.Errorf("the rest must end with the turn, not with the input box:\n…%s", v.Rest[max(0, len(v.Rest)-300):])
	}
	for _, r := range v.Rest {
		if r >= 0xE000 && r <= 0xF8FF || r >= 0xF0000 {
			t.Fatalf("the rest holds %q, a character of the status bar", r)
		}
	}
}

func TestWrappedTextIsJoinedInANarrowTerminal(t *testing.T) {
	v := Read(claude, fixture(t, "narrow"), true)
	wantBlocks(t, v.Said, para("I'm about to delete the build/ directory, which is untracked, and then run make release. Both steps are what you asked for, so I'll run the single command now."))
	if v.Title != "Bash command" || v.Body != "rm -rf build/ && make release" {
		t.Errorf("title %q, body %q", v.Title, v.Body)
	}
}

func TestLinesThatDidNotWrapStayApart(t *testing.T) {
	rule := strings.Repeat("─", 60)
	raw := "❯ go\n\n⏺ First line, short.\n  Second line, also short.\n  - one\n  - two\n\n" + rule + "\n❯ \n" + rule + "\n  status"
	v := Read(claude, raw, false)
	wantBlocks(t, v.Said, para("First line, short.", "Second line, also short."), list("one", "two"))
}

// Only what follows the agent's own mark is the agent's. An indented
// paragraph right after the person's message may be the rest of that message.
func TestTheRestOfThePersonsOwnMessageIsNotWhatTheAgentSaid(t *testing.T) {
	rule := strings.Repeat("─", 60)
	raw := "⏺ An earlier answer.\n\n❯ my question\n\n  with a second paragraph of mine\n\n⏺ The answer.\n\n✻ Baked for 2s\n\n" + rule + "\n❯ \n" + rule + "\n  status"
	v := Read(claude, raw, false)
	wantBlocks(t, v.Said, para("The answer."))
}

func TestToolCallsAreNotWhatTheAgentSaid(t *testing.T) {
	rule := strings.Repeat("─", 60)
	raw := "❯ do it\n\n⏺ I will read the file.\n\n  Read 1 file\n  ⎿  Loaded rules.md\n\n⏺ Update(main.go)\n\n" + rule + "\n Edit file\n main.go\n\n Do you want to make this edit to main.go?\n ❯ 1. Yes\n   2. No\n"
	v := Read(claude, raw, true)
	wantBlocks(t, v.Said, para("I will read the file."))
}

func TestAScreenThatDoesNotLookLikeClaudeCodeIsNotKnown(t *testing.T) {
	done := fixture(t, "done")
	lines := strings.Split(done, "\n")
	for i := len(lines) - 1; i >= 0; i-- { // drop the input box's lower line
		if _, ok := ruled(lines[i]); ok {
			lines = append(lines[:i], lines[i+1:]...)
			break
		}
	}
	oneRule := strings.Join(lines, "\n")
	cases := []struct {
		name, raw string
		asks      bool
	}{
		{"no rule, asking", "just\nsome text", true},
		{"no rule, not asking", "just\nsome text", false},
		{"one rule, not asking", oneRule, false},
		{"asking, but the screen shows the input box and no dialog", done, true},
		{"empty", "", true},
	}
	for _, c := range cases {
		v := Read(claude, c.raw, c.asks)
		if v.Known || len(v.Said) != 0 || v.Title != "" || v.Body != "" || v.Rest != Clean(c.raw) {
			t.Errorf("%s: known %v, said %d blocks, title %q, body %q; want the cleaned screen and nothing else", c.name, v.Known, len(v.Said), v.Title, v.Body)
		}
	}
}

func TestAnotherProgramIsNotRead(t *testing.T) {
	raw := fixture(t, "bash")
	for _, app := range []string{"codex", "", "pwncode"} {
		if v := Read(app, raw, true); v.Known || len(v.Said) != 0 || v.Rest != Clean(raw) {
			t.Errorf("app %q: known %v, said %d blocks; want only the cleaned screen", app, v.Known, len(v.Said))
		}
	}
}

// text joins everything a view says the agent wrote, a line each.
func text(v View) string {
	var lines []string
	for _, b := range v.Said {
		lines = append(lines, b.Lines...)
	}
	return strings.Join(lines, "\n")
}

// Claude Code can show a panel at the right of what it says: a diff, its
// agents. The border between the two runs down every line. Neither the
// border nor the panel is something the agent said.
func TestAPanelAtTheRightIsLeftOutOfAFinishedTurn(t *testing.T) {
	v := Read("claude-code", fixture(t, "panel-done"), false)
	if !v.Known || len(v.Said) < 2 {
		t.Fatalf("known %v with %d blocks; a screen with a panel must still be read", v.Known, len(v.Said))
	}
	said := text(v)
	for _, alien := range []string{"│", "files changed", "/diff to close", "(untracked)"} {
		if strings.Contains(said, alien) || strings.Contains(v.Rest, alien) {
			t.Errorf("%q is in what the agent said or in the screen to show", alien)
		}
	}
	// The turn ran tools and said things on the way. What it said last is
	// its answer.
	wantBlocks(t, v.Said,
		para("You picked Postgres, so that is the database named in the project. The file still passes gofmt and go vet."),
		list("Ran mkdir -p build && date > build/stamp.txt, creating build/stamp.txt", "Added // Database: Postgres as line 1 of main.go"),
	)
	for _, line := range strings.Split(v.Rest, "\n") {
		if w := cells.Width(line); w > 110 {
			t.Errorf("a line of the screen to show is %d cells wide, want the left side only (110): %q", w, line)
		}
	}
}

func TestAPanelAtTheRightIsLeftOutOfAPrompt(t *testing.T) {
	v := Read("claude-code", fixture(t, "panel-bash"), true)
	if !v.Known || v.Title != "Bash command" || v.Body != "mkdir -p out && date > out/stamp.txt" || v.Lang != "bash" {
		t.Fatalf("known %v, title %q, body %q, lang %q", v.Known, v.Title, v.Body, v.Lang)
	}
	if strings.Contains(v.Rest, "│") || strings.Contains(v.Rest, "files changed") || !strings.Contains(v.Rest, " Do you want to proceed?\n ❯ 1. Yes\n") {
		t.Errorf("the screen to show:\n%s", v.Rest)
	}
}

// A table has borders too. It is what the agent wrote, and it never reaches
// down to the frame: the line that says how long the turn took follows it.
func TestATableTheAgentDrewIsNotAPanel(t *testing.T) {
	rule := strings.Repeat("─", 60)
	table := strings.Repeat("  │ name    │ state │\n", 12)
	raw := "❯ go\n\n⏺ The agents:\n\n" + table + "\n✻ Baked for 2s\n\n" + rule + "\n❯ \n" + rule + "\n  status"
	v := Read("claude-code", raw, false)
	if !v.Known || strings.Count(v.Rest, "│ name    │ state │") != 12 {
		t.Errorf("known %v; the table was cut:\n%s", v.Known, v.Rest)
	}
	if !strings.Contains(text(v), "│ name    │ state │") {
		t.Errorf("the table is not in what the agent said:\n%s", text(v))
	}
}

// A border on a few lines is no panel: too little to go by.
func TestAFewLinesWithABorderAreNotAPanel(t *testing.T) {
	rule := strings.Repeat("─", 40)
	raw := "⏺ Done.   │\n  More.   │\n          │\n" + rule + "\n❯ \n" + rule
	if v := Read("claude-code", raw, false); !v.Known || !strings.Contains(text(v), "Done.   │") {
		t.Errorf("known %v, said %q", v.Known, text(v))
	}
}

// What scrolled away before the panel opened has no border. The panel is
// still one.
func TestAPanelBelowOlderLinesWithoutABorderIsStillCut(t *testing.T) {
	older := strings.Repeat("an older line of the transcript\n", 200)
	v := Read("claude-code", older+fixture(t, "panel-done"), false)
	if !v.Known || strings.Contains(text(v), "│") || !strings.Contains(text(v), "You picked Postgres") {
		t.Errorf("known %v, said\n%s", v.Known, text(v))
	}
}

// A character two cells wide is one character in the text of its line, so
// the border stands one place further left there.
func TestABorderMovedByAWideCharacterIsStillThePanels(t *testing.T) {
	raw := fixture(t, "panel-done")
	plain := "⏺ You picked Postgres, so that is the database named"
	if !strings.Contains(raw, plain+" in the project.") {
		t.Fatal("the fixture changed")
	}
	// As the terminal would hold it: the wide mark in place of two cells.
	raw = strings.Replace(raw, plain+" in ", plain+"✅ in", 1)
	raw = strings.Replace(raw, "go vet.  │", "go vet. │", 1)
	v := Read("claude-code", raw, false)
	if !v.Known || strings.Contains(text(v), "│") || !strings.Contains(text(v), "named✅ inthe project. The file still passes gofmt and go vet.") {
		t.Errorf("known %v, said\n%s", v.Known, text(v))
	}
}

// A turn is many steps: the agent says what it will do, calls tools, and
// says what came of it. A notification shows its last message, not the way
// there.
func TestOnlyTheAgentsLastMessageIsWhatItSaid(t *testing.T) {
	rule := strings.Repeat("─", 60)
	raw := "❯ go\n\n⏺ First I will look around.\n\n  And then decide.\n\n⏺ Update(main.go)\n  ⎿  Added 1 line\n\n" +
		"⏺ Fixed it. The tests pass.\n\n  - one\n  - two\n\n✻ Baked for 2s\n\n" + rule + "\n❯ \n" + rule + "\n  status"
	v := Read(claude, raw, false)
	wantBlocks(t, v.Said, para("Fixed it. The tests pass."), list("one", "two"))
}

// Claude Code folds tool calls away into one line: "Ran 1 shell command".
// It stands like a paragraph of the agent's, and is none.
func TestAFoldedToolCallIsNotWhatTheAgentSaid(t *testing.T) {
	rule := strings.Repeat("─", 60)
	raw := "❯ go\n\n⏺ Let me check the tests first.\n\n  Ran 1 shell command\n\n  Ran 3 tests. All of them pass.\n\n  Read 1 file, ran 2 shell commands\n\n" +
		rule + "\n Bash command\n make\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n"
	v := Read(claude, raw, true)
	wantBlocks(t, v.Said, para("Let me check the tests first."), para("Ran 3 tests. All of them pass."))
}

// Beside a panel, text wraps at the panel's border and not at the edge of
// the terminal.
func TestTextBesideAPanelWrapsAtThePanelsEdge(t *testing.T) {
	left := []string{
		"❯ go",
		"",
		"⏺ aaaa bbbb cccc dddd eeee ffff gggg hhh",
		"  iiii jjjj.",
		"",
		"✻ Baked for 2s",
		"",
	}
	var lines []string
	for _, l := range left {
		lines = append(lines, l+strings.Repeat(" ", 42-len([]rune(l)))+"│ a panel")
	}
	rule := strings.Repeat("─", 80)
	v := Read(claude, strings.Join(lines, "\n")+"\n"+rule+"\n❯ \n"+rule+"\n  status", false)
	wantBlocks(t, v.Said, para("aaaa bbbb cccc dddd eeee ffff gggg hhh iiii jjjj."))
}

// A quote or a file tree has a border too, near the left edge, and may be
// the last thing above a prompt. A panel leaves room for the transcript at
// its left.
func TestABorderNearTheLeftEdgeIsNotAPanel(t *testing.T) {
	rule := strings.Repeat("─", 60)
	raw := "❯ go\n\n⏺ The note says:\n\n  │ first of the note\n  │ second of the note\n  │ third of the note\n  │ fourth of the note\n  │ fifth of the note\n  │ sixth of the note\n\n" +
		rule + "\n Bash command\n make\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n"
	v := Read(claude, raw, true)
	if !v.Known {
		t.Fatal("the screen was not recognised")
	}
	if said := text(v); !strings.Contains(said, "sixth of the note") {
		t.Errorf("the note was cut out of what the agent said:\n%s", said)
	}
	if !strings.Contains(v.Rest, "first of the note") {
		t.Errorf("the note was cut out of the screen:\n%s", v.Rest)
	}
}

// A real turn with searches, reads, a listing and a shell command, each
// folded into one line, and a word from the agent before each.
func TestARealTurnWithFoldedToolCallsShowsItsLastMessage(t *testing.T) {
	v := Read(claude, fixture(t, "fold-done"), false)
	if !v.Known || len(v.Said) != 1 || v.Said[0].List || len(v.Said[0].Lines) != 1 {
		t.Fatalf("known %v, said %+v", v.Known, v.Said)
	}
	said := v.Said[0].Lines[0]
	if !strings.HasPrefix(said, "This folder is a minimal placeholder Go project") || !strings.HasSuffix(said, ".claude/ directories.") {
		t.Errorf("said %q, want the agent's last message, joined where the terminal wrapped it", said)
	}
}

func dialogAfter(transcript string) string {
	return transcript + strings.Repeat("─", 60) + "\n Bash command\n make\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n"
}

// Every form a folded tool call was seen in.
func TestEveryFoldedToolCallSeenIsLeftOut(t *testing.T) {
	raw := dialogAfter("❯ go\n\n⏺ Let me look around.\n\n  Searched for 1 pattern\n\n  Listed 1 directory\n\n  Read 2 files\n\n  Ran 1 shell command\n\n  Read 1 file, ran 2 shell commands\n\n  Searched for 2 patterns, read 3 files\n\n")
	wantBlocks(t, Read(claude, raw, true).Said, para("Let me look around."))
}

// What a tool printed belongs to the tool, also where a blank line stands
// in it. The agent's message ends where its next tool call starts.
func TestTheAgentsMessageEndsAtItsNextToolCall(t *testing.T) {
	raw := dialogAfter("❯ go\n\n⏺ I will list the files.\n\n  They are few.\n\n⏺ Bash(ls)\n  ⎿  a.go\n\n     b.go, after a blank line\n\n")
	wantBlocks(t, Read(claude, raw, true).Said, para("I will list the files."), para("They are few."))
}

// "Advising using …" is a line of the program about a tool it runs, with
// or without a result under it.
func TestALineAboutARunningToolIsNotTheAgentsLastMessage(t *testing.T) {
	raw := dialogAfter("❯ go\n\n⏺ The plan is ready.\n\n⏺ Advising using Mythos 5.2\n\n")
	wantBlocks(t, Read(claude, raw, true).Said, para("The plan is ready."))
}

// A note of the program starts in the first column. Nothing after it is the
// agent's, also not what is indented.
func TestANoteOfTheProgramEndsTheAgentsMessage(t *testing.T) {
	rule := strings.Repeat("─", 60)
	raw := "❯ go\n\n⏺ Done.\n\n✻ Baked for 2s\n\n※ recap: the build was fixed\n\n  and a second paragraph of the recap\n\n" + rule + "\n❯ \n" + rule + "\n  status"
	wantBlocks(t, Read(claude, raw, false).Said, para("Done."))
}

// A terminal that was wider once still shows older lines at that width.
// Text wraps at the width the frame has now.
func TestTextWrapsAtTheWidthOfTheFrameNotOfOlderLines(t *testing.T) {
	rule := strings.Repeat("─", 42)
	raw := "⏺ " + strings.Repeat("old ", 30) + "\n\n❯ go\n\n⏺ aaaa bbbb cccc dddd eeee ffff gggg hhh\n  iiii jjjj.\n\n✻ Baked for 2s\n\n" + rule + "\n❯ \n" + rule + "\n  status"
	wantBlocks(t, Read(claude, raw, false).Said, para("aaaa bbbb cccc dddd eeee ffff gggg hhh iiii jjjj."))
}

// Claude Code can write a short label into the rule over the input line.
func TestARuleWithALabelIsStillTheFrame(t *testing.T) {
	rule := strings.Repeat("─", 60)
	labelled := strings.Repeat("─", 50) + " label " + "───"
	raw := "❯ go\n\n⏺ The answer.\n\n✻ Baked for 2s\n\n" + labelled + "\n❯ \n" + rule + "\n  status"
	v := Read(claude, raw, false)
	if !v.Known {
		t.Fatal("the screen was not recognised")
	}
	wantBlocks(t, v.Said, para("The answer."))
	if strings.Contains(v.Rest, "label") {
		t.Errorf("the frame is in the rest:\n%s", v.Rest)
	}
}

// A line of text with a few rule characters in it is no rule.
func TestTextWithARuleInItIsNotAFrame(t *testing.T) {
	for _, line := range []string{
		strings.Repeat("─", 25) + " a heading the agent drew with words on it that go on and on " + strings.Repeat("─", 25),
		"see " + strings.Repeat("─", 30),
		strings.Repeat("─", 20) + " one " + strings.Repeat("─", 5) + " two " + strings.Repeat("─", 5),
	} {
		if _, ok := ruled(line); ok {
			t.Errorf("%q was taken for a rule", line)
		}
	}
}

// The part of a screen the agent speaks in: for Claude Code, what is left
// of a panel. A screen without one, and one of another program, stay as
// they are.
func TestTheMainPartOfAScreenIsWithoutClaudeCodesPanel(t *testing.T) {
	raw := fixture(t, "panel-bash")
	main := Main(claude, raw)
	if strings.Contains(main, "│") {
		t.Error("the panel's border is still there")
	}
	if got, want := strings.Count(main, "\n"), strings.Count(raw, "\n"); got != want {
		t.Errorf("%d lines became %d: a line must stay a line, or the end of the screen is another", want, got)
	}
	if !strings.Contains(main, " ❯ 1. Yes\n") {
		t.Errorf("the prompt is not what is left:\n…%s", main[max(0, len(main)-400):])
	}
	if Main("codex", raw) != raw {
		t.Error("the screen of another program was changed")
	}
	if plain := fixture(t, "bash"); Main(claude, plain) != plain {
		t.Error("a screen without a panel was changed")
	}
}

// padTo fills a line with spaces up to a cell of the terminal.
func padTo(line string, cell int) string {
	return line + strings.Repeat(" ", cell-cells.Width(line))
}

// A terminal puts a panel's border in one cell on every line. In the text
// of a line it stands further left after wide characters, and further right
// after characters made of several runes. The fixture rows are what a real
// terminal returned.
func TestAPanelIsCutAtItsCellWhateverStandsLeftOfIt(t *testing.T) {
	data, err := os.ReadFile("../cells/testdata/hc-0.1.23.txt")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	var want []string
	for _, row := range rows {
		body, _, _ := strings.Cut(row, "│")
		want = append(want, strings.TrimRight(body, " "))
	}
	left, width, ok := pane(rows)
	if !ok || width != 40 {
		t.Fatalf("pane found %v at width %d, want a panel at cell 40", ok, width)
	}
	for i := range want {
		if left[i] != want[i] {
			t.Errorf("row %d: left of the panel is %q, want %q", i, left[i], want[i])
		}
	}
}

// A border the agent drew behind wide text does not stand in the panel's
// cell, though it stands at the same place in the text of its line.
func TestABorderInAnotherCellIsNotThePanels(t *testing.T) {
	var lines []string
	for i := 0; i < 6; i++ {
		lines = append(lines, padTo("some text", 30)+"│ a panel")
	}
	// 30 runes before this border, as above, but 38 cells.
	lines = append(lines, strings.Repeat("漢", 8)+strings.Repeat("x", 22)+"│ not the panel")
	left, _, ok := pane(lines[:6])
	if !ok || left[0] != "some text" {
		t.Fatalf("the six lines with a panel were not cut: %v %q", ok, left[0])
	}
	if _, _, ok := pane(lines); ok {
		t.Error("a line whose border stands in another cell was taken for the end of the panel")
	}
}

// Claude Code breaks a line by what fits the screen, and a wide character
// fills two cells of it.
func TestWideTextIsUnwrappedByItsCells(t *testing.T) {
	rule := strings.Repeat("─", 40)
	text := "❯ go\n\n" +
		"⏺ " + strings.Repeat("漢字", 9) + "\n" + // 38 of 40 cells: the next word did not fit
		"  日本語のテキスト です\n\n" +
		"✻ Baked for 2s\n\n" + rule + "\n❯ \n" + rule + "\n  status"
	v := Read(claude, text, false)
	wantBlocks(t, v.Said, para(strings.Repeat("漢字", 9)+" 日本語のテキスト です"))
}

// When every line left of a panel holds wide text, the border stands at
// another place in the text of each, and near the left edge in some. It is
// one cell all the same.
func TestAPanelBesideLinesThatAllHoldWideTextIsFound(t *testing.T) {
	var lines, want []string
	for n := 3; n <= 14; n += 2 {
		text := strings.Repeat("漢", n)
		want = append(want, text)
		lines = append(lines, padTo(text, 30)+"│ a panel")
	}
	left, width, ok := pane(lines)
	if !ok || width != 30 {
		t.Fatalf("pane found %v at width %d, want a panel at cell 30", ok, width)
	}
	if !reflect.DeepEqual(left, want) {
		t.Errorf("left of the panel = %q, want %q", left, want)
	}
}

// What an answer is compared with is the screen without its panel. A
// screen that has none must come through untouched: were a border of the
// agent's own text taken for a panel, a prompt that differs only right of
// it would pass for the one a message showed.
func TestAScreenWithoutAPanelIsNeverCut(t *testing.T) {
	for _, name := range []string{"bash", "done", "edit", "question", "trust", "narrow", "fold-done"} {
		raw := fixture(t, name)
		if got := Main(claude, raw); got != raw {
			t.Errorf("%s: a screen without a panel was changed", name)
		}
		// And every end of it a prompt can be read from.
		lines := strings.Split(raw, "\n")
		for n := 5; n <= len(lines); n += 5 {
			tail := strings.Join(lines[len(lines)-n:], "\n")
			if got := Main(claude, tail); got != tail {
				t.Errorf("%s: its last %d lines were changed", name, n)
			}
		}
	}
	// The two with a panel are cut, so the loop above proves something.
	for _, name := range []string{"panel-bash", "panel-done"} {
		if raw := fixture(t, name); Main(claude, raw) == raw {
			t.Errorf("%s: the panel was not cut", name)
		}
	}
}
