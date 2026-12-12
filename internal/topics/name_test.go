package topics

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
)

func TestATopicIsNamedByStatePlaceProgramAndHost(t *testing.T) {
	agent := herdr.Terminal{Source: "core", Address: "t7", Where: "api / 1", Program: "claude", App: "claude-code"}
	shell := herdr.Terminal{Source: "core", Address: "t8", Where: "api / 2", Program: "zsh", OwnFront: true}
	far := herdr.Terminal{Address: "vps/t3", Where: "ops / 1", Program: "bash"}
	in := func(t herdr.Terminal, state string) herdr.Terminal { t.State = state; return t }
	for _, c := range []struct {
		name    string
		term    herdr.Terminal
		address bool
		want    string
	}{
		{"an agent that waits", in(agent, "blocked"), false, "⚠️ api / 1 · claude-code @mbp"},
		{"an agent at work", in(agent, "working"), false, "⏳ api / 1 · claude-code @mbp"},
		{"a finished turn", in(agent, "done"), false, "✅ api / 1 · claude-code @mbp"},
		{"an error", in(agent, "error"), false, "❌ api / 1 · claude-code @mbp"},
		{"an idle agent", in(agent, "idle"), false, "api / 1 · claude-code @mbp"},
		{"a state nobody knows", in(agent, "dreaming"), false, "api / 1 · claude-code @mbp"},
		{"a shell", shell, false, "api / 2 · zsh @mbp"},
		{"no program known", herdr.Terminal{Address: "t8", Where: "api / 2"}, false, "api / 2 · terminal @mbp"},
		{"an agent, told apart by its address", in(agent, "blocked"), true, "⚠️ api / 1 (t7) · claude-code @mbp"},
		{"a shell, told apart by its address", shell, true, "api / 2 (t8) · zsh @mbp"},
		{"no place known: the address stands for it", herdr.Terminal{Address: "t7", Program: "zsh"}, false, "t7 · zsh @mbp"},
		{"an agent on another machine", in(herdr.Terminal{Address: "vps/t3", Where: "ops / 1", App: "claude-code"}, "blocked"), false, "⚠️ ops / 1 · claude-code @vps"},
		{"a shell on another machine", far, false, "ops / 1 · bash @vps"},
		{"on another machine, told apart by its address", far, true, "ops / 1 (t3) · bash @vps"},
		{"another machine, no place known", herdr.Terminal{Address: "vps/t3", Program: "zsh"}, false, "t3 · zsh @vps"},
	} {
		if got := Name(c.term, "mbp", c.address); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Two terminals whose topics would read alike are twins, whatever their
// agents tell: a mark that comes and goes must not change who has a twin.
func TestTwinsAreTerminalsThatReadAlikeButForMarkAndAddress(t *testing.T) {
	a := herdr.Terminal{Address: "t7", Where: "api / 1", App: "claude-code", State: "working"}
	for _, c := range []struct {
		name  string
		other herdr.Terminal
		twin  bool
	}{
		{"the same place and program, another state", herdr.Terminal{Address: "t8", Where: "api / 1", App: "claude-code", State: "done"}, true},
		{"another program", herdr.Terminal{Address: "t8", Where: "api / 1", Program: "zsh"}, false},
		{"another place", herdr.Terminal{Address: "t8", Where: "api / 2", App: "claude-code"}, false},
		{"another machine", herdr.Terminal{Address: "vps/t7", Where: "api / 1", App: "claude-code"}, false},
	} {
		if got := Twin(a, "mbp") == Twin(c.other, "mbp"); got != c.twin {
			t.Errorf("%s: twins %v, want %v", c.name, got, c.twin)
		}
	}
	// Without a place the address is the place, so there is no twin.
	if Twin(herdr.Terminal{Address: "t7", Program: "zsh"}, "mbp") == Twin(herdr.Terminal{Address: "t8", Program: "zsh"}, "mbp") {
		t.Errorf("two terminals without a place read alike")
	}
}

func TestANameThatIsTooLongLosesTheEndOfItsPlace(t *testing.T) {
	long := herdr.Terminal{Address: "t7", Where: strings.Repeat("é", 300), Program: "zsh", State: "blocked"}
	got := Name(long, "mbp", true)
	if n := len(utf16.Encode([]rune(got))); n != notify.TopicNameMax {
		t.Errorf("the name has %d characters, want %d: %q", n, notify.TopicNameMax, got)
	}
	if !strings.HasPrefix(got, "⚠️ ééé") || !strings.HasSuffix(got, "é… (t7) · zsh @mbp") || !utf8.ValidString(got) {
		t.Errorf("name %q, want the mark, the start of the place, and all that follows it", got)
	}
	if got = Name(long, "mbp", false); len(utf16.Encode([]rune(got))) != notify.TopicNameMax || !strings.HasSuffix(got, "é… · zsh @mbp") {
		t.Errorf("without its address the name is %q, want it cut the same way", got)
	}
	// Telegram counts a character outside the basic plane as two.
	wide := herdr.Terminal{Address: "t7", Where: strings.Repeat("🚀", 100), Program: "zsh"}
	got = Name(wide, "mbp", true)
	if n := len(utf16.Encode([]rune(got))); n > notify.TopicNameMax || !utf8.ValidString(got) || !strings.HasSuffix(got, "… (t7) · zsh @mbp") {
		t.Errorf("the name has %d characters, want at most %d and nothing cut in half: %q", n, notify.TopicNameMax, got)
	}
}

func TestANameIsNeverLongerThanTelegramTakes(t *testing.T) {
	huge := herdr.Terminal{Address: strings.Repeat("a", 200), Program: strings.Repeat("p", 200)}
	if got := Name(huge, "mbp", false); len(utf16.Encode([]rune(got))) > notify.TopicNameMax || !utf8.ValidString(got) {
		t.Errorf("name of %d characters: %q", len(utf16.Encode([]rune(got))), got)
	}
}
