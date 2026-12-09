package screen

import (
	"reflect"
	"strings"
	"testing"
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
