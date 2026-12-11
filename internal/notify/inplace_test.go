package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// chatting makes the Bot API number its messages from 1, as a chat does.
// A changed message comes back with the picture "redrawn".
func chatting(api *richBot) {
	var mu sync.Mutex
	n := 0
	answer := func(id int, picture string) (int, string) {
		return http.StatusOK, fmt.Sprintf(`{"ok":true,"result":{"message_id":%d,"rich_message":{"blocks":[`+
			`{"type":"photo","photo":[{"file_id":%q,"width":800,"height":400}]}]}}}`, id, picture)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	api.reply = func(method string) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case methodSendRich, methodSendMessage:
			n++
			return answer(n, "drawn")
		case methodEditText:
			return answer(n, "redrawn")
		}
		return 0, ""
	}
}

// count returns how often the Bot API was asked for a method.
func (b *richBot) count(method string) int {
	n := 0
	for _, m := range b.methods() {
		if m == method {
			n++
		}
	}
	return n
}

// send hands a notification to the bot as the watcher does.
func send(t *testing.T, bot *Telegram, m Message) Sent {
	t.Helper()
	sent, err := bot.Send(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	return sent
}

// done is a finished turn of the agent that about tells of. Its turn began
// a minute ago.
func done(t *testing.T) Message {
	t.Helper()
	m := about(t, "done", "done")
	m.Kind, m.Started = "", time.Now().Add(-time.Minute)
	return m
}

func richOf(c asked) (html string, rich map[string]any) {
	rich, _ = c.params["rich_message"].(map[string]any)
	html, _ = rich["html"].(string)
	return html, rich
}

// The message that asked is still the last one of the chat when the agent
// finishes: it becomes the finished turn, with the screen as it is now and
// without its buttons.
func TestAFinishedTurnUpdatesTheAgentsLastMessage(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	sent := send(t, bot, done(t))

	if n := api.count(methodSendRich); n != 1 {
		t.Fatalf("%d messages were sent, want the prompt only: %v", n, api.methods())
	}
	c := api.last(methodEditText)
	html, rich := richOf(c)
	inOrder(t, html, "<h3>✅ api / 1 (t4) · claude-code is done</h3>", "<p>main.go is a minimal Go program.", "<details><summary>Full screen</summary>")
	media, _ := json.Marshal(rich["media"])
	if c.params["message_id"] != float64(1) || string(media) != `[{"id":"screen","media":{"media":"attach://screen_file","type":"photo"}}]` || c.files[photoFile] == "" {
		t.Errorf("message %v is changed with media %s and %d files; want message 1 with a new picture", c.params["message_id"], media, len(c.files))
	}
	// The buttons of the prompt go. The agent takes text now, so the
	// message has the button that asks for it, and Read.
	if got := pressable(c); got != inputAndRead {
		t.Errorf("the buttons do %q, want %q", got, inputAndRead)
	}
	if sent.ID != "1" || sent.Photo != "redrawn" || !strings.Contains(sent.Body, "main.go is a minimal Go program.") {
		t.Errorf("what is kept of the message: %+v", sent)
	}
}

// An edited message stays where it is and makes no sound. So a finished turn
// is only written into a message that is still the last one of the chat.
func TestAFinishedTurnComesNewWhenSomethingCameAfterTheAgentsMessage(t *testing.T) {
	other := func(t *testing.T) Message {
		m := about(t, "blocked", "bash")
		m.Address = "t9"
		return m
	}
	cases := map[string]func(t *testing.T, bot *Telegram){
		"a message about another agent": func(t *testing.T, bot *Telegram) { send(t, bot, other(t)) },
		"a text of the bot": func(t *testing.T, bot *Telegram) {
			if _, err := bot.SendText(context.Background(), "⌨️ Pressed", 0); err != nil {
				t.Fatal(err)
			}
		},
		"a message of the person": func(_ *testing.T, bot *Telegram) { bot.Saw(0, 2) },
	}
	for name, after := range cases {
		t.Run(name, func(t *testing.T) {
			bot, api := richly(t)
			chatting(api)
			send(t, bot, about(t, "blocked", "bash"))
			after(t, bot)
			before := api.count(methodSendRich)
			send(t, bot, done(t))
			if api.count(methodEditText) != 0 || api.count(methodSendRich) != before+1 {
				t.Errorf("want a new message and no change of an old one: %v", api.methods())
			}
		})
	}
}

func TestAnOlderMessageOfThePersonDoesNotHideTheAgentsMessage(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	send(t, bot, about(t, "blocked", "bash")) // message 2
	bot.Saw(0, 1)                             // an update that comes late
	send(t, bot, done(t))
	if c := api.last(methodEditText); c.params["message_id"] != float64(2) {
		t.Errorf("message %v was changed, want 2: %v", c.params["message_id"], api.methods())
	}
}

func TestTheFirstMessageAboutAnAgentIsSentThoughItIsAFinishedTurn(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	if sent := send(t, bot, done(t)); sent.ID != "1" || api.count(methodEditText) != 0 {
		t.Errorf("sent %+v by %v", sent, api.methods())
	}
}

// A prompt and an error must ring, and a change of a message cannot.
func TestOnlyAFinishedTurnIsWrittenIntoAMessage(t *testing.T) {
	for _, event := range []string{"blocked", "error"} {
		t.Run(event, func(t *testing.T) {
			bot, api := richly(t)
			chatting(api)
			send(t, bot, about(t, "blocked", "bash"))
			send(t, bot, about(t, event, "bash"))
			if api.count(methodEditText) != 0 || api.count(methodSendRich) != 2 {
				t.Errorf("want two messages: %v", api.methods())
			}
		})
	}
}

// What the person chose stood in the heading of the prompt. The finished
// turn takes that heading's place, so the choice goes to the end of the
// message, above the line that says how to answer.
func TestTheFinishedTurnKeepsWhatWasChosenAtItsEnd(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	bot.Chose(1, "✓ You chose 1 · Yes & <more>")
	sent := send(t, bot, done(t))

	html, _ := richOf(api.last(methodEditText))
	inOrder(t, html, "claude-code is done</h3>", "<details><summary>Full screen</summary>", "</details>",
		"<p>✓ You chose 1 · Yes &amp; &lt;more&gt;</p>", "<footer>"+hintOther+"</footer>")
	if !strings.HasSuffix(sent.Body, "<p>✓ You chose 1 · Yes &amp; &lt;more&gt;</p>") {
		t.Errorf("what is kept of the message ends otherwise: %q", sent.Body)
	}
}

// A choice says something about the turn it was made in, and about no other.
func TestAChoiceIsOnlyShownOnTheTurnItWasMadeIn(t *testing.T) {
	cases := map[string]func(m *Message){
		"a turn that began after it":      func(m *Message) { m.Started = time.Now().Add(time.Minute) },
		"a turn whose start nobody knows": func(m *Message) { m.Started = time.Time{} },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			bot, api := richly(t)
			chatting(api)
			send(t, bot, about(t, "blocked", "bash"))
			bot.Chose(1, "✓ You chose 1 · Yes")
			m := done(t)
			change(&m)
			send(t, bot, m)
			if html, _ := richOf(api.last(methodEditText)); html == "" || strings.Contains(html, "You chose") {
				t.Errorf("the finished turn shows a choice that is not its own:\n%s", html)
			}
		})
	}
}

func TestAChoiceIsShownOnOneFinishedTurnOnly(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	bot.Chose(1, "✓ You chose 1 · Yes")
	send(t, bot, done(t))
	send(t, bot, done(t))
	if html, _ := richOf(api.last(methodEditText)); api.count(methodEditText) != 2 || strings.Contains(html, "You chose") {
		t.Errorf("after %v the message still shows the choice:\n%s", api.methods(), html)
	}
}

func TestAChoiceOnAnotherMessageIsNotShown(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	send(t, bot, about(t, "blocked", "bash")) // message 2
	bot.Chose(1, "✓ You chose 1 · Yes")
	send(t, bot, done(t))
	if html, _ := richOf(api.last(methodEditText)); html == "" || strings.Contains(html, "You chose") {
		t.Errorf("message 2 shows what was chosen on message 1:\n%s", html)
	}
}

// The person may have deleted the message. The finished turn is told all
// the same, and the message that told it is the agent's last one from then.
func TestWhenTheMessageCannotBeChangedTheFinishedTurnComesNew(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	numbered := api.reply
	api.mu.Lock()
	api.reply = func(method string) (int, string) {
		if method == methodEditText {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`
		}
		return numbered(method)
	}
	api.mu.Unlock()
	if sent := send(t, bot, done(t)); sent.ID != "2" || api.count(methodSendRich) != 2 {
		t.Fatalf("sent %+v by %v, want a new message 2", sent, api.methods())
	}
	api.mu.Lock()
	api.reply = numbered
	api.mu.Unlock()
	send(t, bot, done(t))
	if c := api.last(methodEditText); c.params["message_id"] != float64(2) {
		t.Errorf("message %v was changed then, want 2", c.params["message_id"])
	}
}

// After a failure that is no refusal the change may still arrive. A new
// message on top would tell the turn twice, so the watcher sends it again.
func TestAChangeThatFailedIsNotSentAsANewMessage(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	numbered := api.reply
	api.mu.Lock()
	api.reply = func(method string) (int, string) {
		if method == methodEditText {
			return http.StatusBadGateway, "bad gateway"
		}
		return numbered(method)
	}
	api.mu.Unlock()
	_, err := bot.Send(context.Background(), done(t))
	// The error has the type by which the watcher knows to send it again.
	var down *Unavailable
	if !errors.As(err, &down) || api.count(methodSendRich) != 1 {
		t.Fatalf("err %v after %v, want Unavailable and no new message", err, api.methods())
	}
	api.mu.Lock()
	api.reply = numbered
	api.mu.Unlock()
	if sent := send(t, bot, done(t)); sent.ID != "1" || api.count(methodSendRich) != 1 {
		t.Errorf("sent again: %+v by %v, want message 1 changed", sent, api.methods())
	}
}

// A heading is changed with what the message showed when it was sent. Once
// the message shows a finished turn, that would put the old prompt back.
func TestAHeadingForWhatAMessageShowedBeforeIsNotWritten(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	prompt := send(t, bot, about(t, "blocked", "bash"))
	send(t, bot, done(t))
	err := bot.EditRich(context.Background(), 1, Heading("◽ api / 1 (t4) · claude-code: no longer asked"), prompt)
	if !errors.Is(err, ErrRewritten) || api.count(methodEditText) != 1 {
		t.Errorf("err %v after %v, want ErrRewritten and the one change of the finished turn", err, api.methods())
	}
}

// Two changes of one message must not pass each other on the way: the one
// that was asked for first has to arrive first.
func TestChangesOfAMessageDoNotPassEachOther(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	prompt := send(t, bot, about(t, "blocked", "bash"))
	numbered := api.reply
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	api.mu.Lock()
	api.reply = func(method string) (int, string) {
		if method == methodEditText {
			arrived <- struct{}{}
			<-release
		}
		return numbered(method)
	}
	api.mu.Unlock()

	var wg sync.WaitGroup
	wg.Go(func() {
		if err := bot.EditRich(context.Background(), 1, Heading("✓ you chose 1"), prompt); err != nil {
			t.Error(err)
		}
	})
	<-arrived // the heading is on its way
	wg.Go(func() { send(t, bot, done(t)) })
	select {
	case <-arrived:
		t.Error("the finished turn left while the heading was still on its way")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	wg.Wait()
	if html, _ := richOf(api.last(methodEditText)); !strings.Contains(html, "is done</h3>") {
		t.Errorf("the message ends up as\n%s", html)
	}
}

func TestAPlainMessageIsNeverChanged(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	bot.Plain = true
	send(t, bot, about(t, "blocked", "bash"))
	send(t, bot, done(t))
	if api.count(methodEditText) != 0 || api.count(methodSendMessage) != 2 {
		t.Errorf("want two plain messages: %v", api.methods())
	}
}

// A rich message that Telegram refused went out plain. It has no rich body
// to write a finished turn into.
func TestAMessageThatWentOutPlainIsNotChanged(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	numbered := api.reply
	api.mu.Lock()
	api.reply = func(method string) (int, string) {
		if method == methodSendRich {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: RICH_MESSAGE_INVALID"}`
		}
		return numbered(method)
	}
	api.mu.Unlock()
	send(t, bot, about(t, "blocked", "bash"))
	send(t, bot, done(t))
	if api.count(methodEditText) != 0 || api.count(methodSendMessage) != 2 {
		t.Errorf("want two plain messages: %v", api.methods())
	}
}

func TestTheStartOfATurnStaysOutOfAWebhook(t *testing.T) {
	out, err := json.Marshal(Message{Event: "done", Time: "2026-01-02T03:04:05Z", Started: time.Date(2031, 5, 6, 7, 8, 9, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "2031") || strings.Contains(strings.ToLower(string(out)), "started") {
		t.Errorf("a webhook gets %s", out)
	}
}

// Telegram refuses messages for a while, and a finished turn waits for its
// turn like every message. A heading does not wait: it must not be held up
// behind a finished turn that does.
func TestAFinishedTurnThatWaitsDoesNotHoldUpAHeading(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	clock := newClock()
	clock.hold = true
	bot.Clock = clock
	send(t, bot, about(t, "blocked", "bash"))
	bot.pace.hold(clock.Now(), 30*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := bot.Send(ctx, done(t)); err != nil {
			t.Error(err)
		}
	})
	for len(clock.waits()) == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	headed := make(chan error, 1)
	go func() {
		headed <- bot.EditRich(ctx, 77, Heading("✓ you chose 1"), Sent{Body: "<p>another message</p>"})
	}()
	select {
	case err := <-headed:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		t.Error("the heading waits behind a finished turn that waits for its turn")
	}
	clock.forward(31 * time.Second)
	wg.Wait()
	if c := api.last(methodEditText); c.params["message_id"] != float64(1) {
		t.Errorf("after the wait message %v was changed, want 1", c.params["message_id"])
	}
}

// Telegram refuses the change itself for sending too much. Nothing new is
// sent for it: the watcher sends the turn again, and every other message
// waits as long as Telegram said.
func TestAFinishedTurnRefusedForSendingTooMuchIsLeftToBeSentAgain(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	clock := newClock()
	bot.Clock = clock
	send(t, bot, about(t, "blocked", "bash"))
	numbered := api.reply
	api.mu.Lock()
	api.reply = func(method string) (int, string) {
		if method == methodEditText {
			return http.StatusTooManyRequests, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 7","parameters":{"retry_after":7}}`
		}
		return numbered(method)
	}
	api.mu.Unlock()
	_, err := bot.Send(context.Background(), done(t))
	var limited *RateLimited
	if !errors.As(err, &limited) || limited.After != 7*time.Second || api.count(methodSendRich) != 1 {
		t.Fatalf("err %v after %v, want a refusal for 7s and no new message", err, api.methods())
	}
	if _, err := bot.SendText(context.Background(), "next", 0); err != nil {
		t.Fatal(err)
	}
	if got := clock.waits(); len(got) != 1 || got[0] != 7*time.Second {
		t.Errorf("the next message waited %v, want 7s", got)
	}
}

// Telegram refuses messages for longer than this one can wait. It goes back
// to the watcher as it is, and nothing is sent or changed for it.
func TestAFinishedTurnThatCannotWaitLongEnoughIsLeftToBeSentAgain(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	clock := newClock()
	bot.Clock = clock
	send(t, bot, about(t, "blocked", "bash"))
	bot.pace.hold(clock.Now(), 10*time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := bot.Send(ctx, done(t))
	var limited *RateLimited
	if !errors.As(err, &limited) || api.count(methodEditText) != 0 || api.count(methodSendRich) != 1 {
		t.Errorf("err %v after %v, want a refusal and nothing sent", err, api.methods())
	}
}

// While a finished turn waited for its turn, something else arrived. The
// agent's message is no longer the last one, so the turn comes new.
func TestWhatArrivesWhileAFinishedTurnWaitsIsNotPassedOver(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	clock := newClock()
	clock.hold = true
	bot.Clock = clock
	send(t, bot, about(t, "blocked", "bash"))
	bot.pace.hold(clock.Now(), 30*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := bot.Send(ctx, done(t)); err != nil {
			t.Error(err)
		}
	})
	for len(clock.waits()) == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	bot.Saw(0, 2)
	clock.forward(31 * time.Second)
	wg.Wait()
	if api.count(methodEditText) != 0 || api.count(methodSendRich) != 2 {
		t.Errorf("want a new message and no change of the old one: %v", api.methods())
	}
}

// What the bot remembers of the messages it rewrote does not grow.
func TestOnlyTheLastRewrittenMessagesAreRemembered(t *testing.T) {
	var c chat
	for id := int64(1); id <= keepRewritten+1; id++ {
		c.rewrote(id, 0)
		c.rewrote(id, 0) // a message that became a finished turn twice is one message
	}
	if c.wasRewritten(1) || !c.wasRewritten(2) || !c.wasRewritten(keepRewritten+1) || len(c.rewritten) != keepRewritten {
		t.Errorf("after %d messages %d are remembered: 1 %v, 2 %v", keepRewritten+1, len(c.rewritten), c.wasRewritten(1), c.wasRewritten(2))
	}
}

// told is a message of about, for the revision of the status it tells.
func told(t *testing.T, event, name string, rev uint64) Message {
	t.Helper()
	m := about(t, event, name)
	if event == "done" {
		m = done(t)
	}
	m.Rev = rev
	return m
}

// A finished turn that Telegram failed to take is sent again later. The
// agent may ask something new meanwhile. The old turn must not be written
// into that prompt: its choices would go while the agent still waits. It is
// not told at all, for "is done" after "needs you" would be false.
func TestAFinishedTurnSentAgainDoesNotOverwriteAPromptThatCameSince(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, told(t, "blocked", "bash", 5))
	numbered := api.reply
	api.mu.Lock()
	api.reply = func(method string) (int, string) {
		if method == methodEditText {
			return http.StatusBadGateway, "bad gateway"
		}
		return numbered(method)
	}
	api.mu.Unlock()
	if _, err := bot.Send(context.Background(), told(t, "done", "done", 7)); err == nil {
		t.Fatal("the finished turn arrived, want it to fail once")
	}
	api.mu.Lock()
	api.reply = numbered
	api.mu.Unlock()
	send(t, bot, told(t, "blocked", "bash", 9)) // the agent asks again
	edits, posts := api.count(methodEditText), api.count(methodSendRich)
	_, err := bot.Send(context.Background(), told(t, "done", "done", 7)) // the turn of before, sent again
	if !errors.Is(err, ErrOutdated) {
		t.Errorf("err = %v, want ErrOutdated", err)
	}
	if api.count(methodEditText) != edits || api.count(methodSendRich) != posts {
		t.Errorf("after %v, want no change and no new message: the newest message of the agent is a prompt it still asks", api.methods())
	}
}

// What a message tells may be as new as the turn: a look taken after the
// turn ended. The turn is still written into it.
func TestAFinishedTurnIsWrittenIntoAMessageThatIsAsNewAsItIs(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	if _, err := bot.Post(context.Background(), told(t, "look", "done", 7), 0); err != nil {
		t.Fatal(err)
	}
	if sent := send(t, bot, told(t, "done", "done", 7)); sent.ID != "1" || api.count(methodEditText) != 1 {
		t.Errorf("sent %+v by %v, want message 1 changed", sent, api.methods())
	}
}

// A message that took a finished turn tells that turn from then on. An
// older turn that arrives late must not replace it.
func TestAnOlderFinishedTurnDoesNotReplaceANewerOne(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, told(t, "blocked", "bash", 5))
	send(t, bot, told(t, "done", "done", 8)) // written into the prompt's message
	edits := api.count(methodEditText)
	_, err := bot.Send(context.Background(), told(t, "done", "done", 6))
	if !errors.Is(err, ErrOutdated) || api.count(methodEditText) != edits || api.count(methodSendRich) != 1 {
		t.Errorf("err %v after %v, want ErrOutdated and nothing sent", err, api.methods())
	}
}

// A message without a revision comes from someone who does not know one.
// It is told as before there were revisions.
func TestAFinishedTurnWithoutARevisionIsWrittenAsBefore(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, told(t, "blocked", "bash", 9))
	if sent := send(t, bot, done(t)); sent.ID != "1" || api.count(methodEditText) != 1 {
		t.Errorf("sent %+v by %v, want message 1 changed", sent, api.methods())
	}
}

func TestTheRevisionOfAMessageNeverLeavesInAWebhook(t *testing.T) {
	raw, err := json.Marshal(Message{Event: "done", Address: "t7", Rev: 7})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "rev") {
		t.Errorf("the message leaves as %s", raw)
	}
}
