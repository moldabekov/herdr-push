package topics

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yatping/herdr-push/internal/herdr"
	"github.com/yatping/herdr-push/internal/notify"
)

func TestATopicIsNamedByStatePlaceProgramAndHost(t *testing.T) {
	agent := herdr.Terminal{Source: "core", Address: "t7", Where: "api / 1", Program: "claude", App: "claude-code"}
	shell := herdr.Terminal{Source: "core", Address: "t8", Where: "api / 2", Program: "zsh", OwnFront: true}
	in := func(t herdr.Terminal, state string) herdr.Terminal { t.State = state; return t }
	for _, c := range []struct {
		name string
		term herdr.Terminal
		want string
	}{
		{"an agent that waits", in(agent, "blocked"), "⚠️ api / 1 (t7) · claude-code @mbp"},
		{"an agent at work", in(agent, "working"), "⏳ api / 1 (t7) · claude-code @mbp"},
		{"a finished turn", in(agent, "done"), "✅ api / 1 (t7) · claude-code @mbp"},
		{"an error", in(agent, "error"), "❌ api / 1 (t7) · claude-code @mbp"},
		{"an idle agent", in(agent, "idle"), "api / 1 (t7) · claude-code @mbp"},
		{"a state nobody knows", in(agent, "dreaming"), "api / 1 (t7) · claude-code @mbp"},
		{"a shell", shell, "api / 2 (t8) · zsh @mbp"},
		{"no program known", herdr.Terminal{Address: "t8", Where: "api / 2"}, "api / 2 (t8) · terminal @mbp"},
		{"no place known", herdr.Terminal{Address: "t7", Program: "zsh"}, "t7 · zsh @mbp"},
		{"an agent on another machine", in(herdr.Terminal{Address: "vps/t3", Where: "ops / 1", App: "claude-code"}, "blocked"), "⚠️ ops / 1 (t3) · claude-code @vps"},
		{"a shell on another machine", herdr.Terminal{Address: "vps/t3", Where: "ops / 1", Program: "bash"}, "ops / 1 (t3) · bash @vps"},
		{"another machine, no place known", herdr.Terminal{Address: "vps/t3", Program: "zsh"}, "t3 · zsh @vps"},
	} {
		if got := Name(c.term, "mbp"); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestANameThatIsTooLongLosesTheEndOfItsPlace(t *testing.T) {
	long := herdr.Terminal{Address: "t7", Where: strings.Repeat("é", 300), Program: "zsh", State: "blocked"}
	got := Name(long, "mbp")
	if n := len(utf16.Encode([]rune(got))); n != notify.TopicNameMax {
		t.Errorf("the name has %d characters, want %d: %q", n, notify.TopicNameMax, got)
	}
	if !strings.HasPrefix(got, "⚠️ ééé") || !strings.HasSuffix(got, "é… (t7) · zsh @mbp") || !utf8.ValidString(got) {
		t.Errorf("name %q, want the mark, the start of the place, and all that follows it", got)
	}
	// Telegram counts a character outside the basic plane as two.
	wide := herdr.Terminal{Address: "t7", Where: strings.Repeat("🚀", 100), Program: "zsh"}
	got = Name(wide, "mbp")
	if n := len(utf16.Encode([]rune(got))); n > notify.TopicNameMax || !utf8.ValidString(got) || !strings.HasSuffix(got, "… (t7) · zsh @mbp") {
		t.Errorf("the name has %d characters, want at most %d and nothing cut in half: %q", n, notify.TopicNameMax, got)
	}
}

func TestANameIsNeverLongerThanTelegramTakes(t *testing.T) {
	huge := herdr.Terminal{Address: strings.Repeat("a", 200), Program: strings.Repeat("p", 200)}
	if got := Name(huge, "mbp"); len(utf16.Encode([]rune(got))) > notify.TopicNameMax || !utf8.ValidString(got) {
		t.Errorf("name of %d characters: %q", len(utf16.Encode([]rune(got))), got)
	}
}
