package notify

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// sample reads one of the real Claude Code screens the screen package keeps.
func sample(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../screen/testdata/claude-code/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTheQuestionIsTheLineAboveTheChoices(t *testing.T) {
	cases := map[string]string{
		"bash":     "Do you want to proceed?",
		"edit":     "Do you want to make this edit to main.go?",
		"question": "Which database should the project use?",
		"trust":    "", // no numbered choices, so no menu and no question
	}
	for name, want := range cases {
		if got := ReadPrompt(sample(t, name)).Question(); got != want {
			t.Errorf("%s: question %q, want %q", name, got, want)
		}
	}
	notAsked := ReadPrompt(" Edit file\n ❯ 1. Yes\n   2. No\n")
	if len(notAsked.Options) != 2 || notAsked.Question() != "" {
		t.Errorf("a line that does not ask is not a question: %q with %d choices", notAsked.Question(), len(notAsked.Options))
	}
}

func TestTheLinesUnderAChoiceAreItsNote(t *testing.T) {
	want := map[string]string{
		"1": "Full-featured, server-based relational database with strong standards compliance and advanced features.",
		"2": "Embedded, file-based database with no separate server, well suited to single-user or local use.",
		"3": "Widely deployed server-based relational database with broad hosting and tooling support.",
	}
	if got := Notes(sample(t, "question")); !reflect.DeepEqual(got, want) {
		t.Errorf("notes\n%q\nwant\n%q", got, want)
	}
	// The line of key hints under the last choice is not about that choice.
	if got := Notes(sample(t, "bash")); len(got) != 0 {
		t.Errorf("a menu without descriptions has no notes, got %q", got)
	}
	if got := Notes(sample(t, "trust")); got != nil {
		t.Errorf("without a menu there is nothing to note, got %q", got)
	}
}

func TestAWrappedChoiceShowsItsRestAsANote(t *testing.T) {
	got := Notes(sample(t, "narrow"))
	if want := map[string]string{"2": "/Users/me/src/api"}; !reflect.DeepEqual(got, want) {
		t.Errorf("notes %q, want %q", got, want)
	}
}

func TestANoteIsOnlyWhatIsIndentedUnderItsChoice(t *testing.T) {
	screen := " Pick one?\n ❯ 1. First\n      about the first\n      and more of it\n   2. Second\n Enter to confirm\n"
	want := map[string]string{"1": "about the first and more of it"}
	if got := Notes(screen); !reflect.DeepEqual(got, want) {
		t.Errorf("notes %q, want %q", got, want)
	}
}

func styles(rows [][]Button) []string {
	var out []string
	for _, row := range rows {
		for _, b := range row {
			out = append(out, b.Style)
		}
	}
	return out
}

func TestChoicesAreColouredByWhatTheySay(t *testing.T) {
	rows := Buttons(Message{Event: "blocked", Screen: sample(t, "bash")})
	want := []string{"success", "primary", "primary", "danger", "", ""}
	if got := styles(rows); !reflect.DeepEqual(got, want) {
		t.Errorf("styles %q, want %q", got, want)
	}
	if last := rows[len(rows)-1]; !strings.Contains(last[0].Text, "Esc") || len(last) != 2 {
		t.Errorf("the last row must stay Esc and Read, got %+v", last)
	}
}

func TestAChoiceThatOnlyStartsLikeYesIsNotColoured(t *testing.T) {
	screen := " Which?\n ❯ 1. Yesterday's plan\n   2. Nothing\n   3. Node 22\n   4. yes, lower case\n   5. No.\n"
	want := []string{"", "", "", "success", "danger", "", ""}
	if got := styles(Buttons(Message{Event: "blocked", Screen: screen})); !reflect.DeepEqual(got, want) {
		t.Errorf("styles %q, want %q", got, want)
	}
}
