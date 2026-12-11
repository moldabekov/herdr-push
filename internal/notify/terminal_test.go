package notify

import (
	"context"
	"strings"
	"testing"
)

// terminalLook is the screen of a terminal in which no agent runs, as it is
// shown on request.
func terminalLook() Message {
	return Message{
		Event: EventTerminal, Source: "core", Address: "t4", App: "zsh", Where: "api / 1",
		Screen: "$ ls\nmain.go", Full: "$ ls\nmain.go", Alone: true,
	}
}

// Nothing is typed into a terminal without an agent, so its screen has no
// Input: Read is all there is to tap.
func TestTheScreenOfATerminalWithoutAnAgentOffersReadAndNoInput(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		if _, err := bot.Post(context.Background(), terminalLook(), 0); err != nil {
			t.Fatal(err)
		}
		if got := pressable(api.last(method)); got != DataRead {
			t.Errorf("the buttons do %q, want %q", got, DataRead)
		}
	})
}

// Read is there also where replies are off: looking is not acting.
func TestTheScreenOfATerminalOffersReadWhereRepliesAreOff(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		bot.ReplyMachines = Machines{"vps"}
		if _, err := bot.Post(context.Background(), terminalLook(), 0); err != nil {
			t.Fatal(err)
		}
		if got := pressable(api.last(method)); got != DataRead {
			t.Errorf("the buttons do %q, want %q", got, DataRead)
		}
	})
}

func TestTheScreenOfATerminalWithoutAnAgentSaysWhatItIs(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		if _, err := bot.Post(context.Background(), terminalLook(), 0); err != nil {
			t.Fatal(err)
		}
		text, _ := richOf(api.last(method))
		if plain, ok := api.last(method).params["text"].(string); ok {
			text = plain
		}
		if !strings.Contains(text, "🖥 api / 1 · zsh") {
			t.Errorf("the message does not name the terminal: %s", text)
		}
		if !strings.Contains(text, "No agent runs here") {
			t.Errorf("the message does not say that no agent runs there: %s", text)
		}
		for _, wrong := range []string{"Tap Input", "/type", "/keys", "Replies are off"} {
			if strings.Contains(text, wrong) {
				t.Errorf("the message speaks of %q, which is not for a terminal without an agent: %s", wrong, text)
			}
		}
	})
}

// A message without a screen has nothing that Read could show again.
func TestATerminalMessageWithoutAScreenHasNoButtons(t *testing.T) {
	m := terminalLook()
	m.Screen = ""
	if rows := rowsOf(m, true); rows != nil {
		t.Errorf("rows = %v, want none", rows)
	}
}

// The screen of a terminal is no message of an agent. When an agent runs in
// that terminal later, its finished turn is told in a message of its own:
// written into the screen, it would stand under a heading nobody asked for.
func TestAFinishedTurnIsNotWrittenIntoTheScreenOfATerminal(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	if _, err := bot.Post(context.Background(), terminalLook(), 0); err != nil {
		t.Fatal(err)
	}
	if sent := send(t, bot, done(t)); sent.ID != "2" || api.count(methodEditText) != 0 {
		t.Errorf("sent %+v by %v, want a second message and no change of the first", sent, api.methods())
	}
}
