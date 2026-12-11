package notify

import (
	"context"
	"errors"
	"net/http"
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

// startAndRead is what the buttons do under the screen of a terminal where
// claude and codex may be started.
const startAndRead = DataStart + "claude " + DataStart + "codex " + DataRead

// Where an agent may be started, the screen of a terminal without one has a
// button for each command, and what a tap sends back is the command itself.
func TestTheScreenOfATerminalOffersItsStartCommands(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		m := terminalLook()
		m.Start = []string{"claude", "codex"}
		if _, err := bot.Post(context.Background(), m, 0); err != nil {
			t.Fatal(err)
		}
		if got := pressable(api.last(method)); got != startAndRead {
			t.Errorf("the buttons do %q, want %q", got, startAndRead)
		}
		text, _ := richOf(api.last(method))
		if plain, ok := api.last(method).params["text"].(string); ok {
			text = plain
		}
		if !strings.Contains(text, "▶ starts one") {
			t.Errorf("the message does not say what ▶ does: %s", text)
		}
	})
}

// Starting is acting: where replies are off there is no button for it.
func TestNoStartButtonWhereRepliesAreOff(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		bot.ReplyMachines = Machines{"vps"}
		m := terminalLook()
		m.Start = []string{"claude", "codex"}
		if _, err := bot.Post(context.Background(), m, 0); err != nil {
			t.Fatal(err)
		}
		if got := pressable(api.last(method)); got != DataRead {
			t.Errorf("the buttons do %q, want %q", got, DataRead)
		}
	})
}

// A start button names its command and sends it back whole.
func TestAStartButtonCarriesItsCommand(t *testing.T) {
	rows := StartRows([]string{"claude", "codex --full-auto"})
	if len(rows) != 2 || len(rows[0]) != 1 || len(rows[1]) != 1 {
		t.Fatalf("rows = %v, want one button in a row for each command", rows)
	}
	if b := rows[1][0]; b.Text != "▶ codex --full-auto" || b.Data != "start:codex --full-auto" {
		t.Errorf("the button reads %q and sends %q", b.Text, b.Data)
	}
	if StartRows(nil) != nil {
		t.Error("no commands still make rows")
	}
}

// The bot keeps a message with the start buttons in the topic of a terminal
// without an agent. It comes without a sound, and counts as the last
// message of its topic: a turn that ends later is told below it.
func TestTheStartMessageGoesIntoATopicWithoutASound(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	inTopics(bot)
	bot.Start = []string{"claude", "codex"}
	if _, err := bot.Post(context.Background(), told(t, "look", "done", 7), 0); err != nil {
		t.Fatal(err)
	}
	id, err := bot.PostStart(context.Background(), topicOfT4)
	if err != nil || id != 2 {
		t.Fatalf("PostStart = %d, %v; want message 2", id, err)
	}
	sent := api.last(methodSendMessage)
	if sent.params[paramThread] != float64(topicOfT4) || sent.params["disable_notification"] != true {
		t.Errorf("the message was sent with %v, want it in the topic and without a sound", sent.params)
	}
	if got := pressable(sent); got != startAndRead {
		t.Errorf("the buttons do %q, want %q", got, startAndRead)
	}
	if text, _ := sent.params["text"].(string); !strings.Contains(text, "No agent runs in this terminal") {
		t.Errorf("the message reads %q", text)
	}
	if sent := send(t, bot, told(t, "done", "done", 7)); sent.ID != "3" || api.count(methodEditText) != 0 {
		t.Errorf("the finished turn came as %+v by %v, want a message of its own below the start message", sent, api.methods())
	}
}

// A bot that starts nothing has no start message to post.
func TestWithoutStartCommandsThereIsNoStartMessage(t *testing.T) {
	bot, api := richly(t)
	if id, err := bot.PostStart(context.Background(), topicOfT4); err == nil || id != 0 || len(api.methods()) != 0 {
		t.Errorf("PostStart = %d, %v after %v; want an error and no call", id, err, api.methods())
	}
}

// Starts says where the start buttons act: where replies do, when there is
// something to start.
func TestStartsWhereRepliesActAndThereIsSomethingToStart(t *testing.T) {
	bot, _ := richly(t)
	if bot.Starts("t4") {
		t.Error("a bot without start commands starts something")
	}
	bot.Start = []string{"claude"}
	if !bot.Starts("t4") || bot.Starts("vps/t3") {
		t.Errorf("Starts: here %v, on vps %v; want here only", bot.Starts("t4"), bot.Starts("vps/t3"))
	}
}

func TestAMessageIsDeleted(t *testing.T) {
	bot, api := richly(t)
	if err := bot.DeleteMessage(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	if c := api.last("deleteMessage"); c.params["message_id"] != float64(5) || c.params["chat_id"] != "42" {
		t.Errorf("Telegram was asked %v", c.params)
	}
	api.reply = func(string) (int, string) {
		return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message can't be deleted"}`
	}
	var refusal *Rejected
	if err := bot.DeleteMessage(context.Background(), 5); !errors.As(err, &refusal) {
		t.Errorf("err = %v, want the refusal of Telegram", err)
	}
}

// The message that says a command was started goes into the topic of its
// terminal with Input and Read: the agent that comes up has told nothing
// yet, and its first task has to go somewhere.
func TestTheStartedMessageHasInputAndRead(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	id, err := bot.Started(context.Background(), topicOfT4, "codex --model <best>", "api / 1 & 2")
	if err != nil || id != 1 {
		t.Fatalf("Started = %d, %v; want message 1", id, err)
	}
	sent := api.last(methodSendMessage)
	if sent.params[paramThread] != float64(topicOfT4) {
		t.Errorf("it went into thread %v, want %d", sent.params[paramThread], topicOfT4)
	}
	if got := pressable(sent); got != DataInput+" "+DataRead {
		t.Errorf("its buttons do %q, want Input and Read", got)
	}
	text, _ := sent.params["text"].(string)
	if !strings.Contains(text, "<code>codex --model &lt;best&gt;</code>") || !strings.Contains(text, "api / 1 &amp; 2") {
		t.Errorf("it reads %q, want the command and the place, escaped", text)
	}
}

// A message about an agent is never dropped for want of a topic: it goes
// outside the topics. The start message belongs to its topic. When that is
// gone it is not posted at all, and the caller hears that the topic is gone.
func TestTheStartMessageDoesNotLeaveATopicThatIsGone(t *testing.T) {
	bot, api := richly(t)
	lost := inTopics(bot)
	bot.Start = []string{"claude"}
	goneOnce(api, methodSendMessage)
	id, err := bot.PostStart(context.Background(), topicOfT4)
	if !errors.Is(err, ErrNoTopic) || id != 0 {
		t.Errorf("PostStart = %d, %v; want that the topic does not exist", id, err)
	}
	if n := api.count(methodSendMessage); n != 1 {
		t.Errorf("the message was sent %d times, want once and not again outside the topics", n)
	}
	if len(*lost) != 0 {
		t.Errorf("the topics %v were reported as lost, want that left to the caller", *lost)
	}
	if id, err := bot.PostStart(context.Background(), 0); err == nil || id != 0 {
		t.Errorf("outside the topics PostStart = %d, %v; want an error", id, err)
	}
}
