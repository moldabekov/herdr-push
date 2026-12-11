package notify

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// pressable lists what the buttons of a sent or changed message do, by the
// data each one sends back: "key:1 key:esc read".
func pressable(c asked) string {
	markup, _ := c.params["reply_markup"].(map[string]any)
	rows, _ := markup["inline_keyboard"].([]any)
	var out []string
	for _, row := range rows {
		for _, b := range row.([]any) {
			out = append(out, b.(map[string]any)["callback_data"].(string))
		}
	}
	return strings.Join(out, " ")
}

// layouts runs a test for the rich layout and for the plain one, with the
// method each sends a message by.
func layouts(t *testing.T, run func(t *testing.T, bot *Telegram, api *richBot, method string)) {
	for name, plain := range map[string]bool{"rich": false, "plain": true} {
		t.Run(name, func(t *testing.T) {
			bot, api := richly(t)
			bot.Plain = plain
			method := methodSendRich
			if plain {
				method = methodSendMessage
			}
			run(t, bot, api, method)
		})
	}
}

// inputAndRead is what the buttons do under a message about an agent that
// does not wait, when the message shows a screen.
const inputAndRead = DataInput + " " + DataRead

// An agent that does not wait takes text as its next message. Its
// notification has a button that asks for that text, and beside it one
// that reads the screen again, as /read does.
func TestAMessageAboutAnAgentThatDoesNotWaitOffersInputAndRead(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		for _, event := range []string{"done", "error", "look"} {
			if _, err := bot.Post(context.Background(), about(t, event, "done"), 0); err != nil {
				t.Fatal(err)
			}
			if got := pressable(api.last(method)); got != inputAndRead {
				t.Errorf("%s: the buttons do %q, want %q", event, got, inputAndRead)
			}
		}
	})
}

// A message without a screen comes from a setup where screens are not
// read, and Read could only say so. As under a prompt, it is left out.
func TestAMessageThatShowsNoScreenOffersNoRead(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		m := about(t, "done", "done")
		m.Screen, m.Full = "", ""
		if _, err := bot.Post(context.Background(), m, 0); err != nil {
			t.Fatal(err)
		}
		if got := pressable(api.last(method)); got != DataInput {
			t.Errorf("the buttons do %q, want %q alone", got, DataInput)
		}
	})
}

func TestInputAndReadShareOneRow(t *testing.T) {
	bot, _ := richly(t)
	rows := bot.Layout(about(t, "done", "done"), true).Rows
	if len(rows) != 1 || len(rows[0]) != 2 || rows[0][0].Text != "✏️ Input" || rows[0][1].Text != "📄 Read" {
		t.Errorf("the rows are %+v, want Input and Read side by side", rows)
	}
}

// Text typed into a prompt with choices may press one of them. So a message
// that shows a prompt offers its choices, and typing stays a command.
func TestAPromptOffersItsChoicesAndNoInput(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		send(t, bot, about(t, "blocked", "bash"))
		got := pressable(api.last(method))
		if !strings.HasPrefix(got, "key:1 ") || !strings.HasSuffix(got, "key:esc read") || strings.Contains(got, DataInput) {
			t.Errorf("the buttons of a prompt do %q, want its choices, Esc and Read", got)
		}
	})
}

func TestAMessageThatCannotBeAnsweredOffersNoInput(t *testing.T) {
	layouts(t, func(t *testing.T, bot *Telegram, api *richBot, method string) {
		elsewhere := about(t, "done", "done")
		elsewhere.Address = "prod/t3" // replies are off for that machine
		send(t, bot, elsewhere)
		if _, has := api.last(method).params["reply_markup"]; has {
			t.Errorf("a message about a machine where replies are off has buttons: %v", api.last(method).params["reply_markup"])
		}
		bot.ReplyHint = false
		send(t, bot, about(t, "error", "done"))
		if _, has := api.last(method).params["reply_markup"]; has {
			t.Errorf("a message has buttons while replies are off")
		}
	})
	bot, api := richly(t)
	bot.Plain = true
	if _, err := bot.Send(context.Background(), Message{Event: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, has := api.last(methodSendMessage).params["reply_markup"]; has {
		t.Errorf("the test message has buttons")
	}
}

// A finished turn that is written into a message that cannot be answered
// leaves it without buttons, as before.
func TestAFinishedTurnWrittenIntoAMessageThatCannotBeAnsweredHasNoButtons(t *testing.T) {
	bot, api := richly(t)
	bot.ReplyHint = false
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	send(t, bot, done(t))
	c := api.last(methodEditText)
	if markup, _ := json.Marshal(c.params["reply_markup"]); string(markup) != `{"inline_keyboard":[]}` {
		t.Errorf("reply_markup %s, want the buttons taken away", markup)
	}
}

func TestAskOpensTheReplyFieldOfThePerson(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	bot.Saw(topicOfT5, 5)
	long := strings.Repeat("ж", placeholderMax+10)
	id, err := bot.Ask(context.Background(), "Write to <b>api / 1</b>", 5, long)
	if err != nil || id != 1 {
		t.Fatalf("Ask = %d, %v", id, err)
	}
	c := api.last(methodSendMessage)
	markup, _ := json.Marshal(c.params["reply_markup"])
	want, _ := json.Marshal(map[string]any{"force_reply": true, "input_field_placeholder": strings.Repeat("ж", placeholderMax-1) + ellipsis})
	if string(markup) != string(want) {
		t.Errorf("reply_markup %s, want %s", markup, want)
	}
	answers, _ := c.params["reply_parameters"].(map[string]any)
	if c.params["text"] != "Write to <b>api / 1</b>" || answers["message_id"] != float64(5) || c.params[paramThread] != float64(topicOfT5) {
		t.Errorf("asked with %v", c.params)
	}
	// Telegram takes no empty placeholder.
	if _, err := bot.Ask(context.Background(), "x", 0, ""); err != nil {
		t.Fatal(err)
	}
	if markup, _ := json.Marshal(api.last(methodSendMessage).params["reply_markup"]); string(markup) != `{"force_reply":true}` {
		t.Errorf("without a placeholder, reply_markup %s", markup)
	}
}

// A message that became a finished turn has the buttons of that turn. A
// request to take away the buttons it had before must not take those.
func TestTheButtonsOfAFinishedTurnAreNotTakenAwayAsThoseOfItsPrompt(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	if err := bot.DropButtons(context.Background(), 1, false); err != nil {
		t.Fatal(err)
	}
	c := api.last(methodEditMarkup)
	if markup, _ := json.Marshal(c.params["reply_markup"]); c.params["message_id"] != float64(1) || string(markup) != `{"inline_keyboard":[]}` {
		t.Errorf("asked %v, want the buttons of message 1 taken away", c.params)
	}
	send(t, bot, done(t)) // message 1 shows the finished turn now
	before := api.count(methodEditMarkup)
	if err := bot.DropButtons(context.Background(), 1, false); !errors.Is(err, ErrRewritten) || api.count(methodEditMarkup) != before {
		t.Errorf("DropButtons = %v after %v, want it refused and nothing asked", err, api.methods())
	}
	// An agent that is gone takes no text: then every button goes.
	if err := bot.DropButtons(context.Background(), 1, true); err != nil || api.count(methodEditMarkup) != before+1 {
		t.Errorf("DropButtons of all = %v after %v, want the buttons taken away", err, api.methods())
	}
}

func TestTheHintUnderAMessageNamesInput(t *testing.T) {
	bot, _ := richly(t)
	for _, plain := range []bool{false, true} {
		bot.Plain = plain
		body := bot.Layout(about(t, "done", "done"), true).Body
		if plain {
			body = bot.Text(about(t, "done", "done"), true)
		}
		if !strings.Contains(body, "Tap Input") || strings.Contains(body, "/type") {
			t.Errorf("plain %v: the hint of a finished turn is not about Input: %s", plain, body)
		}
	}
}
