// Package reply lets a person answer an agent by replying to its notification.
package reply

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
	"github.com/moldabekov/herdr-push/internal/watch"
)

// Watcher is what the reply side needs of the watcher: the agents as they
// are now. *watch.Watcher is one.
type Watcher interface {
	// Agent returns an agent and its revision, see watch.Watcher.Agent.
	Agent(key string) (herdr.Agent, uint64, bool)
	Agents() []herdr.Agent
}

// Topics is what the reply side needs of the topics the bot keeps: the
// terminal that lives in one. *topics.Keeper is one.
type Topics interface {
	TerminalOf(thread int64) (herdr.Terminal, bool)
}

// Telegram receives messages from one chat through long polling. Only that
// chat and the people allowed in it are listened to; anything else is
// dropped unread.
//
// A reply acts only on agents of the machines the bot answers for, see
// notify.Telegram.Answers. While an agent waits for an answer, one message
// at most may answer it: the newest that showed what the agent asks, see
// claim.
type Telegram struct {
	Bot         *notify.Telegram
	Watcher     Watcher
	Backends    map[string]herdr.Backend // by name
	ScreenLines int
	Logf        func(format string, args ...any)
	// AllowedUsers lists the Telegram user ids that may answer. Empty means
	// the chat is a private one: the only sender there is the person whose
	// id is the chat id.
	AllowedUsers []int64
	// Topics, when set, says which terminal a topic is of. Then /read works
	// in a topic without a reply. Nothing is typed or pressed by it.
	Topics Topics

	mu      sync.Mutex
	targets map[int64]string     // message id -> agent key
	kept    map[int64]rich       // message id -> what its heading is changed with
	asked   map[int64]bool       // the messages that are a question of Input
	started map[int64]bool       // the messages that say a command was started
	starts  map[string]time.Time // terminal key -> when a command was last started there
	clock   func() time.Time     // the time now; time.Now when nil
	order   []int64
	live    map[string]view // agent key -> the message that may answer it
	bg      sync.WaitGroup  // changes of messages that nobody waits for
	// How the first message from a topic, the first from outside the topics
	// and the first tap in a topic arrived is logged, once each.
	firstInTopic, firstOutside, firstTap sync.Once
}

// rich is a message in the rich layout, kept so that its heading can say
// later what became of it.
type rich struct {
	sent  notify.Sent
	about string // the agent, as the heading named it
}

// view is a message that showed what an agent asks.
type view struct {
	message int64         // the Telegram message
	rev     uint64        // the agent's revision when it was made
	prompt  notify.Prompt // the choices it showed, and the lines above them
}

// seen is an agent as the watcher knows it now.
type seen struct {
	backend herdr.Backend
	agent   herdr.Agent
	rev     uint64
}

// waits reports whether the agent waits for an answer.
func (s seen) waits() bool { return s.agent.State == "blocked" }

// runs reports whether an agent runs in the terminal: something there
// reports a status. The watcher hears of every terminal, also of a plain
// shell, and goes on hearing of one whose agent has exited. Text for an
// agent would be a command to such a shell, so nothing is typed or pressed
// where no agent runs.
func (s seen) runs() bool { return s.agent.State != "" }

const (
	keepTargets = 1000
	actTimeout  = 15 * time.Second // for one hc call
	sayTimeout  = 20 * time.Second // for one Bot API call
	toastMax    = 190              // Telegram shows at most 200 characters in a toast
)

// errEarlier says a message does not show what its agent asks now.
var errEarlier = errors.New("that message does not show what it asks now")

// Remember maps a message to the agent it is about.
func (t *Telegram) Remember(messageID int64, key string) {
	t.remember(messageID, key, rich{})
}

// remember is Remember for a message the bot sent. One in the rich layout
// is kept for as long as it is remembered.
func (t *Telegram) remember(messageID int64, key string, r rich) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.targets == nil {
		t.targets = map[int64]string{}
	}
	if t.kept == nil {
		t.kept = map[int64]rich{}
	}
	// A message that became a finished turn comes here again. It is still
	// one message: counted twice, it would be forgotten while it is known.
	if _, known := t.targets[messageID]; !known {
		t.order = append(t.order, messageID)
	}
	t.targets[messageID] = key
	if r.sent.Body != "" {
		t.kept[messageID] = r
	}
	for len(t.order) > keepTargets {
		delete(t.targets, t.order[0])
		delete(t.kept, t.order[0])
		delete(t.asked, t.order[0])
		delete(t.started, t.order[0])
		t.order = t.order[1:]
	}
}

// question remembers a message that asks for text to send an agent, see
// tapInput. A reply to it is that text, whatever it begins with.
func (t *Telegram) question(messageID int64, key string) {
	t.mu.Lock()
	if t.asked == nil {
		t.asked = map[int64]bool{}
	}
	t.asked[messageID] = true
	t.mu.Unlock()
	t.remember(messageID, key, rich{}) // which forgets the mark with the message
}

// wasAsked reports whether a message is a reply to a question of Input.
func (t *Telegram) wasAsked(m *message) bool {
	if m.ReplyToMessage == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.asked[m.ReplyToMessage.MessageID]
}

// What a message's heading says once it can answer nothing more.
const (
	markAnswered = "✓"
	markGone     = "◽"
	answeredHere = "answered from here"
	goneNow      = "no longer asked"
	// newerBelow heads a message that another message for the same prompt
	// took the place of.
	newerBelow = "see the newer message"
	// notAnswered heads a message whose answer failed. It does not say that
	// nothing was pressed: a press that failed may have arrived.
	notAnswered = "not answered from here · reply /read"
	// What a person is told when an answer failed: before a key was
	// pressed, or by pressing it.
	nothingPressed = "Nothing was pressed"
	pressFailed    = "Couldn't press it"
)

// unpressed says what became of a press that choose reported an error for.
// A choice the message never offered was not pressed. Every other error is
// hc's about the press itself, and such a press may have arrived.
func unpressed(err error) string {
	if errors.Is(err, errEarlier) {
		return nothingPressed
	}
	return pressFailed
}

// choiceLine says which choice was pressed. It stands at the end of the
// message that asked: the heading tells what became of the prompt, and
// later of the turn, and has no room for it.
func choiceLine(key, name string) string {
	if key == "esc" {
		return markAnswered + " You pressed Esc"
	}
	return markAnswered + " You chose " + name
}

// settle changes the heading of a message to say what became of it, and
// reports whether it did. Only a message in the rich layout has a heading,
// and it is changed once. It never touches which message may answer.
func (t *Telegram) settle(ctx context.Context, messageID int64, mark, what string) bool {
	return t.conclude(ctx, messageID, mark, what, "")
}

// chosen is settle for a prompt that a choice answered. Its heading says
// that it was answered, and line, at its end, says by which choice.
func (t *Telegram) chosen(ctx context.Context, messageID int64, line string) bool {
	return t.conclude(ctx, messageID, markAnswered, answeredHere, line)
}

// conclude is settle that also ends the message with a line, when given one.
func (t *Telegram) conclude(ctx context.Context, messageID int64, mark, what, line string) bool {
	t.mu.Lock()
	r, ok := t.kept[messageID]
	delete(t.kept, messageID)
	t.mu.Unlock()
	if !ok {
		return false
	}
	sent := r.sent
	if line != "" {
		sent = sent.Closing(line)
	}
	ctx, cancel := context.WithTimeout(ctx, sayTimeout)
	defer cancel()
	heading := notify.Heading(mark + " " + r.about + ": " + what)
	err := t.Bot.EditRich(ctx, messageID, heading, sent)
	if errors.Is(err, notify.ErrRewritten) {
		// The agent was faster: the message shows its finished turn, and
		// with it what was chosen. There is nothing left to say.
		return true
	}
	if err != nil {
		t.logf("telegram replies: %v", err)
		return false
	}
	return true
}

// Changed hears that an agent has another status than before, with the
// revision that names it. The message that could answer what the agent
// asked until then no longer can: it loses its buttons and says so.
//
// It removes only: nothing here can make a message answerable. It returns
// at once; the message is changed in the background.
func (t *Telegram) Changed(a herdr.Agent, rev uint64) {
	key := a.Key()
	t.mu.Lock()
	v, ok := t.live[key]
	if ok = ok && v.rev < rev; ok {
		delete(t.live, key)
	}
	t.mu.Unlock()
	if !ok {
		return
	}
	t.bg.Go(func() {
		// The calls end by their own timeouts.
		t.retire(context.Background(), v.message, goneNow)
	})
}

// retire shows in the chat that a message can answer nothing any more: its
// buttons go, and its heading says why. It takes no right away; whoever
// calls it has done that.
func (t *Telegram) retire(ctx context.Context, messageID int64, why string) {
	t.dropButtons(ctx, messageID)
	t.settle(ctx, messageID, markGone, why)
}

// armed returns the message that can answer what the agent asks now, or 0.
func (t *Telegram) armed(key string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.live[key].message
}

// take is claim. It also reports whether the message was the one that could
// answer: such a message has lost its buttons by then, whatever came of it.
func (t *Telegram) take(ctx context.Context, messageID int64, s seen) (p notify.Prompt, was bool, err error) {
	_, was = t.shows(messageID, s, false)
	p, err = t.claim(ctx, messageID, s)
	return p, was, err
}

func (t *Telegram) target(messageID int64) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k, ok := t.targets[messageID]
	return k, ok
}

// Delivered records a notification the bot sent, so an answer to it can be
// matched to its agent. A notification about a prompt becomes the message
// that may answer it.
func (t *Telegram) Delivered(d watch.Delivery) {
	if d.Notifier != notify.Notifier(t.Bot) || d.Sent.ID == "" {
		return
	}
	id, err := strconv.ParseInt(d.Sent.ID, 10, 64)
	if err != nil {
		t.logf("telegram replies: message id %q is not a number, so that notification cannot be answered", d.Sent.ID)
		return
	}
	key := d.Agent.Key()
	t.remember(id, key, rich{sent: d.Sent, about: d.Message.Subject()})
	if d.Message.Event != "blocked" {
		return
	}
	t.arm(key, view{message: id, rev: d.Rev, prompt: notify.ReadPrompt(d.Message.Screen)})
	// Sending takes time, and the agent may have gone on meanwhile. Nothing
	// will tell of that change again.
	if a, now, ok := t.Watcher.Agent(key); ok && now > d.Rev {
		t.Changed(a, now)
	}
}

// arm makes a message the one that may answer what its agent asks. The
// message of an earlier prompt that arrives late does not take over.
func (t *Telegram) arm(key string, v view) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.live == nil {
		t.live = map[string]view{}
	}
	if cur, ok := t.live[key]; ok && cur.rev > v.rev {
		return
	}
	t.live[key] = v
}

// shows reports whether a message shows what the agent asks now, and what
// it showed. With take, the message gives that up.
//
// A revision of 0 is no revision: it matches nothing, so a revision that got
// lost on the way refuses every answer instead of allowing every one.
func (t *Telegram) shows(messageID int64, s seen, take bool) (notify.Prompt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := s.agent.Key()
	v, ok := t.live[key]
	if !ok || !s.waits() || s.rev == 0 || v.rev != s.rev || v.message != messageID || !t.Bot.Answers(s.agent.Address) {
		return notify.Prompt{}, false
	}
	if take {
		delete(t.live, key)
	}
	return v.prompt, true
}

// claim is the one gate for everything that presses a key or types while an
// agent waits for an answer: a button, a typed number, /keys and /type.
//
// herdr says "blocked" for one prompt and for the next alike. So it passes
// for one message only: the newest that showed what the agent asks, made at
// the agent's current revision. And it passes once: the message gives up its
// right here, before anything is pressed. A press can reach the agent even
// when hc reports a failure, and after it the screen is no longer the one
// the message showed.
//
// Last, the screen must still ask what the message showed, see stillAsks.
// It returns errEarlier when the message does not show what the agent asks
// now, and another error when that could not be found out.
func (t *Telegram) claim(ctx context.Context, messageID int64, s seen) (notify.Prompt, error) {
	p, ok := t.shows(messageID, s, true)
	if !ok {
		return p, errEarlier
	}
	t.dropButtons(ctx, messageID)
	return p, t.stillAsks(ctx, s, p)
}

// stillAsks reads the agent's screen and reports whether it still asks what
// a message showed: the same choices under the same lines. An agent can go
// from one question to the next without telling herdr, and "1. Yes" reads
// the same under both.
//
// The revision is checked again after the read: a screen read while the
// agent moved on proves nothing. A message that showed no menu has nothing
// to compare the screen with, and passes on its revision alone.
func (t *Telegram) stillAsks(ctx context.Context, s seen, p notify.Prompt) error {
	if len(p.Options) == 0 {
		return nil
	}
	screen, err := t.read(ctx, s)
	if err != nil {
		return fmt.Errorf("couldn't check its screen (reply /read to try again): %w", err)
	}
	if now, ok := t.find(s.agent.Key()); !ok || now.rev != s.rev || !notify.ReadPrompt(screen).Same(p) {
		return errEarlier
	}
	return nil
}

// find returns an agent as the watcher knows it now.
func (t *Telegram) find(key string) (seen, bool) {
	a, rev, ok := t.Watcher.Agent(key)
	if !ok {
		return seen{}, false
	}
	b, ok := t.Backends[a.Source]
	return seen{backend: b, agent: a, rev: rev}, ok
}

type update struct {
	UpdateID      int64     `json:"update_id"`
	Message       *message  `json:"message"`
	CallbackQuery *callback `json:"callback_query"`
}

// callback is a tap on a notification's button.
type callback struct {
	ID      string   `json:"id"`
	Data    string   `json:"data"`
	From    *sender  `json:"from"`
	Message *message `json:"message"`
}

// sender is the user or chat a message or tap comes from.
type sender struct {
	ID int64 `json:"id"`
}

type message struct {
	MessageID int64 `json:"message_id"`
	Chat      struct {
		ID int64 `json:"id"`
	} `json:"chat"`
	From *sender `json:"from"`
	// SenderChat is set when a message is posted in the name of a chat (an
	// anonymous group admin, a channel) rather than a person.
	SenderChat     *sender  `json:"sender_chat"`
	Text           string   `json:"text"`
	ReplyToMessage *message `json:"reply_to_message"`
	// Thread is the topic the message is in; 0 outside the topics.
	Thread int64 `json:"message_thread_id"`
	// TopicCreated is set on the message with which Telegram made a topic.
	TopicCreated *struct{} `json:"forum_topic_created"`
}

func (t *Telegram) logf(format string, args ...any) {
	if t.Logf != nil {
		t.Logf(format, args...)
	}
}

// dropBacklog forgets every pending update and returns the offset after the
// last one. When it cannot, it returns the offset it was given and the error.
func (t *Telegram) dropBacklog(ctx context.Context, offset int64) (int64, error) {
	var pending []update
	if err := t.Bot.Call(ctx, "getUpdates", map[string]any{"offset": -1, "timeout": 0}, &pending); err != nil {
		return offset, err
	}
	if len(pending) > 0 {
		return pending[len(pending)-1].UpdateID + 1, nil
	}
	return offset, nil
}

// poll waits for updates from offset on.
func (t *Telegram) poll(ctx context.Context, offset int64) ([]update, error) {
	var ups []update
	pctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	params := map[string]any{"offset": offset, "timeout": 50, "allowed_updates": []string{"message", "callback_query"}}
	return ups, t.Bot.Call(pctx, "getUpdates", params, &ups)
}

// pause waits for d and reports whether ctx is still alive.
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// longer returns the next wait after one that was not enough.
func longer(backoff time.Duration) time.Duration {
	if backoff < time.Minute {
		return backoff * 2
	}
	return backoff
}

// skipEarlier drops what was sent while herdr-push was not running: an old
// reply must not reach an agent that has moved on. It does not give up,
// because reading on without it would replay all of that. It reports false
// when ctx ended first.
func (t *Telegram) skipEarlier(ctx context.Context) (int64, bool) {
	for backoff := time.Second; ; backoff = longer(backoff) {
		offset, err := t.dropBacklog(ctx, 0)
		if err == nil {
			return offset, true
		}
		if ctx.Err() != nil {
			return 0, false
		}
		t.logf("telegram replies: could not skip earlier messages: %v; retrying in %s", err, backoff)
		if !pause(ctx, backoff) {
			return 0, false
		}
	}
}

// afterError logs a failed poll and returns the offset to ask from next.
func (t *Telegram) afterError(ctx context.Context, err error, offset int64, backoff time.Duration) int64 {
	if !errors.Is(err, notify.ErrUnreadable) {
		t.logf("telegram replies: %v; retrying in %s", err, backoff)
		return offset
	}
	// Asking again would return the same batch and stop replies for good.
	// Dropping it loses at most some answers.
	next, derr := t.dropBacklog(ctx, offset)
	if derr != nil {
		t.logf("telegram replies: %v; could not drop the pending messages either: %v; retrying in %s", err, derr, backoff)
		return offset
	}
	t.logf("telegram replies: %v; dropped the pending messages", err)
	return next
}

// Run polls for messages until ctx ends.
func (t *Telegram) Run(ctx context.Context) {
	offset, ok := t.skipEarlier(ctx)
	backoff := time.Second
	for ok && ctx.Err() == nil {
		ups, err := t.poll(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			offset = t.afterError(ctx, err, offset, backoff)
			ok = pause(ctx, backoff)
			backoff = longer(backoff)
			continue
		}
		backoff = time.Second
		for _, u := range ups {
			offset = u.UpdateID + 1
			t.dispatch(ctx, u)
		}
	}
}

// allowed reports whether a message or tap in chat, from a sender, may act.
//
// The chat id says where something was posted, not who wrote it, so the
// sender is checked too. With AllowedUsers the sender must be listed. Without,
// the chat must be a private one, where the sender's id is the chat's id.
// What is posted in the name of a chat has no person behind it to check.
func (t *Telegram) allowed(chat int64, from, senderChat *sender) bool {
	if strconv.FormatInt(chat, 10) != t.Bot.ChatID || from == nil || senderChat != nil {
		return false
	}
	if len(t.AllowedUsers) == 0 {
		return from.ID == chat
	}
	for _, id := range t.AllowedUsers {
		if id == from.ID {
			return true
		}
	}
	return false
}

// dispatch hands one update to its handler when its sender may act.
// Everything else is dropped unread.
func (t *Telegram) dispatch(ctx context.Context, u update) {
	// Whoever wrote a message in the chat, and whatever it holds: the bot's
	// messages before it are no longer the last ones.
	if m := u.Message; m != nil && strconv.FormatInt(m.Chat.ID, 10) == t.Bot.ChatID {
		t.Bot.Saw(m.Thread, m.MessageID)
	}
	if m := u.Message; m != nil && t.allowed(m.Chat.ID, m.From, m.SenderChat) {
		t.shape(m, nil)
		t.handle(ctx, m)
	}
	if c := u.CallbackQuery; c != nil && c.Message != nil && t.allowed(c.Message.Chat.ID, c.From, nil) {
		t.shape(nil, c)
		t.tap(ctx, c)
	}
}

// shape logs how the first message from a topic, the first from outside the
// topics and the first tap on a message in a topic arrived, once each. What
// the Telegram apps send from a chat with topics is known from Telegram's
// documentation only; these lines say what they do. A bot that keeps no
// topics logs none.
func (t *Telegram) shape(m *message, c *callback) {
	switch {
	case t.Bot.Threads == nil:
	case c != nil && c.Message.Thread != 0:
		t.firstTap.Do(func() {
			t.logf("telegram replies: the first tap on a message in a topic: thread %d", c.Message.Thread)
		})
	case m != nil && m.Thread != 0:
		t.firstInTopic.Do(func() {
			t.logf("telegram replies: the first message from a topic: thread %d, %s", m.Thread, answering(m))
		})
	case m != nil:
		t.firstOutside.Do(func() {
			t.logf("telegram replies: the first message outside a topic: %s", answering(m))
		})
	}
}

// answering says what a message is a reply to, for shape.
func answering(m *message) string {
	switch r := m.ReplyToMessage; {
	case r == nil:
		return "in reply to nothing"
	case r.TopicCreated != nil:
		return "in reply to the message that made the topic"
	default:
		return fmt.Sprintf("in reply to message %d", r.MessageID)
	}
}

func (t *Telegram) say(ctx context.Context, replyTo int64, text string) {
	ctx, cancel := context.WithTimeout(ctx, sayTimeout)
	defer cancel()
	if _, err := t.Bot.SendText(ctx, text, replyTo); err != nil {
		t.logf("telegram replies: %v", err)
	}
}

const help = `<b>herdr-push</b>
Tap ✏️ Input under a notification, or reply to it, to send that agent a message. Your text is sent whole.
When it asks something: tap a choice, or reply with its number.
In a reply:
/type your text — type text into what it asks, and press Enter
/keys esc · /keys down enter · /keys ctrl+c — press keys
/read — show its screen now, as 📄 Read does
In a topic, /read needs no reply: it shows the terminal of the topic.
Anywhere:
/agents — list agents and their state
Only the newest message that shows what an agent asks can answer it, once. /read gives a new one.`

const (
	notATyping = "It waits for an answer, so your text was not typed into it. Tap a choice or reply with its number. To type into what it asks, reply /type your text."
	// The same under a menu whose choices have no numbers.
	notATypingMenu = "It waits for an answer, so your text was not typed into it. Tap a choice. To type into what it asks, reply /type your text."
	screensOff     = "Screens are not sent (screen_lines = 0)."
	// About a terminal in which no agent runs, and a topic without one.
	noAgent     = "No agent runs in that terminal, so nothing was typed or pressed. /read shows its screen."
	noAgentTap  = "No agent runs there any more."
	noTerminal  = "No terminal is known for this topic. If herdr-push has just started, try again in a moment."
	terminalOff = "No agent runs in that terminal, and its screen is shown only where replies are on."
	// noProgram names a terminal of which nothing is known to run.
	noProgram  = "terminal"
	unknownTap = "I don't know which agent this was about any more."
)

// answerTap closes the spinner on the tapped button, with a short toast.
func (t *Telegram) answerTap(ctx context.Context, c *callback, text string) {
	ctx, cancel := context.WithTimeout(ctx, sayTimeout)
	defer cancel()
	if r := []rune(text); len(r) > toastMax {
		text = string(r[:toastMax]) + "…"
	}
	if err := t.Bot.Call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID, "text": text}, nil); err != nil {
		t.logf("telegram replies: %v", err)
	}
}

// dropButtons removes the buttons a message had for what its agent asked,
// once it can answer that no more. A message that shows a finished turn by
// now keeps its own.
func (t *Telegram) dropButtons(ctx context.Context, messageID int64) {
	t.unbutton(ctx, messageID, false)
}

// unbutton is dropButtons, and with all it removes every button: an agent
// that is gone takes nothing.
func (t *Telegram) unbutton(ctx context.Context, messageID int64, all bool) {
	ctx, cancel := context.WithTimeout(ctx, sayTimeout)
	defer cancel()
	if err := t.Bot.DropButtons(ctx, messageID, all); err != nil && !errors.Is(err, notify.ErrRewritten) {
		t.logf("telegram replies: %v", err)
	}
}

// What the question of Input says, and what the reply field shows while it
// is empty.
const (
	askForText  = "✏️ Reply to this message with your text for <b>%s</b>. It is typed in as you write it, also a line that begins with a slash, and Enter is pressed."
	askingField = "Text for %s"
	asksNow     = "It asks something now. See the new message."
)

// tapInput asks for the text to send an agent, for a tap on Input. The
// person's app opens its reply field on the question, and what they write
// there is a reply like any other, see handle: nothing waits for it, and no
// message that is not a reply reaches an agent.
//
// An agent that asks something gets no such question. Text typed into a
// prompt with choices may press one of them, so it is shown what it asks.
func (t *Telegram) tapInput(ctx context.Context, c *callback, s seen) {
	note := c.Message.MessageID
	if s.waits() {
		t.answerTap(ctx, c, asksNow)
		t.again(ctx, note, s.agent.Key())
		return
	}
	name := t.label(s.agent)
	sctx, cancel := context.WithTimeout(ctx, sayTimeout)
	defer cancel()
	id, err := t.Bot.Ask(sctx, fmt.Sprintf(askForText, html.EscapeString(name)), note, fmt.Sprintf(askingField, name))
	if err != nil {
		t.logf("telegram replies: %v", err)
		t.answerTap(ctx, c, "Couldn't ask for your text. Reply to the message instead.")
		return
	}
	t.question(id, s.agent.Key())
	t.answerTap(ctx, c, "")
	t.logf("telegram: input asked -> %s", s.agent.Key())
}

// read returns the agent's screen, tall enough to show a prompt.
func (t *Telegram) read(ctx context.Context, s seen) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	lines := notify.PromptLines(t.ScreenLines)
	screen, err := s.backend.Read(ctx, s.agent.Address, lines)
	if err != nil {
		return "", err
	}
	return notify.PromptScreen(s.agent.App, screen, lines), nil
}

// whole returns the agent's screen for a message about it: all of it when
// the bot lays its messages out for reading, else as read does.
func (t *Telegram) whole(ctx context.Context, s seen) (string, error) {
	lines := notify.PromptLines(t.ScreenLines)
	if t.Bot.Full() {
		lines = max(lines, notify.FullLines)
	}
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	return s.backend.Read(ctx, s.agent.Address, lines)
}

// about returns a message about an agent that asks nothing of the person.
func (t *Telegram) about(s seen, screen string) notify.Message {
	a := s.agent
	return notify.Message{
		Event: "look", Source: a.Source, Address: a.Address, App: a.App, Title: a.Title,
		Where: a.Where, Kind: a.Kind, Msg: a.Msg, Screen: screen,
		Alone: notify.Alone(a, t.Watcher.Agents()),
		Rev:   s.rev,
	}
}

const changedMeanwhile = "It changed while this was read. Reply /read again to answer it."

// show sends an agent's screen as it is now. While the agent waits for an
// answer, the message becomes the one that may answer: it shows the prompt
// with its choices as buttons and takes over from any earlier message.
//
// The revision is taken before the screen is read and checked after: a
// screen read while the agent moved on must not be tied to what it asks now.
// What the message's choices are read from is what a notification's are:
// the end of the screen, as tall as stillAsks reads it.
func (t *Telegram) show(ctx context.Context, replyTo int64, s seen) {
	if !s.runs() {
		t.showTerminal(ctx, replyTo, asTerminal(s.agent))
		return
	}
	if t.ScreenLines <= 0 {
		t.showUnseen(ctx, replyTo, s)
		return
	}
	full, err := t.whole(ctx, s)
	if err != nil {
		t.say(ctx, replyTo, "Couldn't read it: "+html.EscapeString(err.Error()))
		return
	}
	a := s.agent
	screen := notify.PromptScreen(a.App, full, notify.PromptLines(t.ScreenLines))
	now, ok := t.find(a.Key())
	arms := s.waits() && t.Bot.Answers(a.Address)
	switch {
	case !s.waits() && screen == "":
		t.say(ctx, replyTo, look(screen, t.ScreenLines))
		return
	case arms && (!ok || now.rev != s.rev):
		t.say(ctx, replyTo, look(screen, t.ScreenLines)+"\n"+changedMeanwhile)
		return
	}
	m := t.about(s, screen)
	if s.waits() {
		m.Event = "blocked"
	}
	if t.Bot.Full() {
		m.Full = full
	}
	id, sent, ok := t.post(ctx, replyTo, m)
	if !ok {
		return
	}
	t.remember(id, a.Key(), rich{sent: sent, about: m.Subject()})
	if !arms {
		return
	}
	older := t.armed(a.Key())
	t.arm(a.Key(), view{message: id, rev: s.rev, prompt: notify.ReadPrompt(screen)})
	// The message that could answer until now cannot any more, and must
	// not look as if it could.
	if older != 0 && older != id && t.armed(a.Key()) == id {
		t.retire(ctx, older, newerBelow)
	}
}

// asTerminal returns the terminal the watcher tells of as an agent, as far
// as that says: what runs in front of it is not known this way.
func asTerminal(a herdr.Agent) herdr.Terminal {
	return herdr.Terminal{Source: a.Source, Address: a.Address, Where: a.Where}
}

// showTerminal sends the screen of a terminal in which no agent runs. The
// message answers nothing: it is remembered for no agent, and its only
// button reads the screen again.
//
// The screen of an agent goes where its notifications go already. This one
// goes nowhere unasked, so it is shown only for the machines replies are on
// for, and not at all with screens off.
func (t *Telegram) showTerminal(ctx context.Context, replyTo int64, term herdr.Terminal) {
	b, followed := t.Backends[term.Source]
	switch {
	case t.ScreenLines <= 0:
		t.say(ctx, replyTo, screensOff)
		return
	case !t.Bot.Answers(term.Address):
		t.say(ctx, replyTo, terminalOff+"\n"+html.EscapeString(notify.RepliesOff(term.Address)))
		return
	case !followed:
		t.say(ctx, replyTo, "Couldn't read it: herdr-push does not follow "+html.EscapeString(term.Source)+".")
		return
	}
	s := seen{backend: b, agent: herdr.Agent{Source: term.Source, Address: term.Address, Where: term.Where, App: cmp.Or(term.Program, noProgram)}}
	full, err := t.whole(ctx, s)
	if err != nil {
		t.say(ctx, replyTo, "Couldn't read it: "+html.EscapeString(err.Error()))
		return
	}
	a := s.agent
	screen := notify.PromptScreen(a.App, full, notify.PromptLines(t.ScreenLines))
	if strings.TrimSpace(screen) == "" {
		t.say(ctx, replyTo, look(screen, t.ScreenLines))
		return
	}
	m := notify.Message{
		Event: notify.EventTerminal, Source: a.Source, Address: a.Address, App: a.App, Where: a.Where,
		Screen: screen, Alone: notify.Alone(a, t.Watcher.Agents()), Start: t.startsIn(term),
	}
	if t.Bot.Full() {
		m.Full = full
	}
	if _, _, ok := t.post(ctx, replyTo, m); ok {
		t.logf("telegram: showed the screen of %s, a terminal without an agent", term.Key())
	}
}

// post sends a message about an agent and returns its id.
func (t *Telegram) post(ctx context.Context, replyTo int64, m notify.Message) (int64, notify.Sent, bool) {
	ctx, cancel := context.WithTimeout(ctx, sayTimeout)
	defer cancel()
	sent, err := t.Bot.Post(ctx, m, replyTo)
	if err != nil {
		t.logf("telegram replies: %v", err)
		return 0, sent, false
	}
	id, err := strconv.ParseInt(sent.ID, 10, 64)
	if err != nil {
		t.logf("telegram replies: message id %q is not a number, so that message cannot be answered", sent.ID)
		return 0, sent, false
	}
	return id, sent, true
}

// showUnseen is show with screens off (screen_lines = 0). It reads nothing
// and says so. A prompt still gets a message that can answer: without one,
// it could not be reached again after a reconnect.
func (t *Telegram) showUnseen(ctx context.Context, replyTo int64, s seen) {
	a := s.agent
	now, ok := t.find(a.Key())
	switch {
	case !s.waits():
		t.say(ctx, replyTo, screensOff)
		return
	case !t.Bot.Answers(a.Address):
		t.say(ctx, replyTo, screensOff+"\n"+html.EscapeString(notify.RepliesOff(a.Address)))
		return
	case !ok || now.rev != s.rev:
		t.say(ctx, replyTo, screensOff+"\n"+changedMeanwhile)
		return
	}
	m := t.about(s, "")
	m.Event = "blocked"
	sctx, cancel := context.WithTimeout(ctx, sayTimeout)
	defer cancel()
	id, err := t.Bot.SendWithButtons(sctx, t.Bot.Text(m, true)+"\n"+screensOff, replyTo, notify.Buttons(m))
	if err != nil {
		t.logf("telegram replies: %v", err)
		return
	}
	t.Remember(id, a.Key())
	t.arm(a.Key(), view{message: id, rev: s.rev, prompt: notify.ReadPrompt("")})
}

// look renders a screen without a message of its own: an empty one, or one
// that changed while it was read.
func look(screen string, lines int) string {
	switch {
	case lines <= 0:
		return screensOff
	case strings.TrimSpace(screen) == "":
		return "Its screen is empty."
	}
	return "<pre>" + html.EscapeString(tail(screen, 3500)) + "</pre>"
}

// again shows what an agent asks now, after a message that no longer does.
func (t *Telegram) again(ctx context.Context, replyTo int64, key string) {
	if s, ok := t.find(key); ok {
		t.show(ctx, replyTo, s)
	}
}

// choose presses the key of a choice, or Esc, for a message that passed
// claim and showed p. It returns what was pressed, by its label.
func (t *Telegram) choose(ctx context.Context, s seen, p notify.Prompt, key string) (string, error) {
	name := key
	if key != "esc" {
		i := slices.IndexFunc(p.Options, func(o notify.Option) bool { return o.Key == key })
		if i < 0 {
			return "", errEarlier // the message never offered that
		}
		name = p.Options[i].Label
		if p.Arrows {
			return name, t.pick(ctx, s, p, i)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	return name, s.backend.Keys(ctx, s.agent.Address, []string{key})
}

// tap acts on a button press from someone allowed.
func (t *Telegram) tap(ctx context.Context, c *callback) {
	note := c.Message.MessageID
	key, ok := t.target(note)
	if !ok {
		t.tapUnknown(ctx, c)
		return
	}
	s, ok := t.find(key)
	if !ok {
		t.answerTap(ctx, c, "That agent is gone.")
		t.unbutton(ctx, note, true)
		return
	}
	switch {
	case !s.runs() && c.Data == notify.DataInput && t.toldOfAStart(note):
		t.answerTap(ctx, c, notUpYet)
	case !s.runs() && c.Data != notify.DataRead:
		t.answerTap(ctx, c, noAgentTap)
		t.unbutton(ctx, note, true)
	case c.Data == notify.DataRead:
		t.answerTap(ctx, c, "")
		t.show(ctx, note, s)
	case !t.Bot.Answers(s.agent.Address):
		t.answerTap(ctx, c, notify.RepliesOff(s.agent.Address))
	case c.Data == notify.DataInput:
		t.tapInput(ctx, c, s)
	case strings.HasPrefix(c.Data, "key:"):
		t.tapKey(ctx, c, s, strings.TrimPrefix(c.Data, "key:"))
	case strings.HasPrefix(c.Data, notify.DataPick):
		t.tapChoice(ctx, c, s, c.Data)
	default:
		t.answerTap(ctx, c, "Unknown button.")
	}
}

// startApart is how long a terminal takes no second start after one. A
// shell needs a moment to put the program it starts in front. Tried by
// hand, herdr still reported the shell one second after claude was typed,
// and claude after three. Until then a look still finds the shell at its
// prompt.
const startApart = 10 * time.Second

// shells are the programs a command is typed into: the name the shell of a
// terminal goes by when it runs in front.
var shells = []string{"zsh", "bash", "fish", "sh", "dash", "ksh", "nu"}

// What a tap on a start button is told when nothing was started, and what
// Input under a start is told before the agent is up.
const (
	notListed     = "That command is not on the list of commands to start any more (start in the config)."
	whichTerminal = "I don't know which terminal this is about. /read in its topic shows it with new buttons."
	agentAlready  = "An agent runs there already."
	uncheckable   = "That terminal cannot be checked from here, so nothing was typed."
	lookFailed    = "Couldn't check that terminal, so nothing was typed."
	otherTerminal = "That is another terminal by now, so nothing was typed."
	frontUnknown  = "It is not known whether its shell is at its prompt, so nothing was typed."
	inFront       = "%s runs there, so nothing was typed. Start it when the shell is at its prompt."
	noShell       = "%s is not a shell I know, so nothing was typed."
	justStarted   = "A command was just started there. Give it a moment."
	notCleared    = "Couldn't clear the line of its shell, so nothing was typed."
	notTyped      = "Couldn't type it. /read shows the terminal."
	notUpYet      = "The agent is not up yet. Try again in a moment. 📄 Read shows the terminal."
)

// tapStart starts a command in the shell of a topic, for a tap on a start
// button. The command is typed into a shell, where it runs as that person,
// so every doubt refuses:
//
//   - what the button sends back is the command itself, and it is typed
//     only when it stands in the config as it came, see mayStart;
//   - the terminal is the one of the topic the tap came from, on a machine
//     replies are on for, and no agent is known in it;
//   - it is looked at now, and must be that terminal still, with a shell
//     at its prompt and no status, see atPrompt;
//   - it takes one start in startApart.
//
// Then the line of the shell is cleared with ctrl+c, so that the command is
// not added to what stood there, and the command is typed with Enter. It is
// never forced.
func (t *Telegram) tapStart(ctx context.Context, c *callback, command string) {
	term, refusal := t.mayStart(c.Message.Thread, command)
	if refusal == "" {
		refusal = t.atPrompt(ctx, term)
	}
	if refusal == "" && !t.claimStart(term.Key()) {
		refusal = justStarted
	}
	if refusal == "" {
		refusal = t.typeCommand(ctx, term, command)
	}
	if refusal != "" {
		t.logf("telegram: %q was not started in the terminal of thread %d: %s", command, c.Message.Thread, refusal)
		t.answerTap(ctx, c, refusal)
		return
	}
	t.logf("telegram: started %q in %s", command, term.Key())
	t.answerTap(ctx, c, "")
	t.tellStarted(ctx, c.Message.Thread, term, command)
}

// mayStart returns the terminal of a topic when a command may be started
// there as far as is known without a look at it, else why it may not.
func (t *Telegram) mayStart(thread int64, command string) (herdr.Terminal, string) {
	if !slices.Contains(t.Bot.Start, command) {
		return herdr.Terminal{}, notListed
	}
	term, ok := t.terminalOf(thread)
	switch {
	case !ok:
		return herdr.Terminal{}, whichTerminal
	case !t.Bot.Starts(term.Address):
		return term, notify.RepliesOff(term.Address)
	case t.agentIn(term):
		return term, agentAlready
	}
	return term, ""
}

// atPrompt looks at a terminal as it is now. It returns "" when that is
// the terminal the topic is of, a shell sits at its prompt there and
// nothing reports a status, else why no command is typed into it. What the
// stream told of the terminal may be a moment old, and a moment is enough
// for a program to start there.
func (t *Telegram) atPrompt(ctx context.Context, term herdr.Terminal) string {
	looker, ok := t.Backends[term.Source].(herdr.Looker)
	if !ok {
		return uncheckable
	}
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	now, err := looker.Look(ctx, term.Address)
	switch {
	case err != nil:
		t.logf("telegram replies: %v", err)
		return lookFailed
	case now.ID() != term.ID():
		return otherTerminal
	case now.App != "" || now.State != "":
		return agentAlready
	case now.Program == "":
		return frontUnknown
	case !now.OwnFront:
		return fmt.Sprintf(inFront, now.Program)
	case !slices.Contains(shells, now.Program):
		return fmt.Sprintf(noShell, now.Program)
	}
	return ""
}

// claimStart reports whether a terminal takes a start now, and takes the
// turn when it does: for startApart it takes no other.
func (t *Telegram) claimStart(key string) bool {
	now := time.Now()
	if t.clock != nil {
		now = t.clock()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if at, ok := t.starts[key]; ok && now.Sub(at) < startApart {
		return false
	}
	if t.starts == nil {
		t.starts = map[string]time.Time{}
	}
	for other, at := range t.starts {
		if now.Sub(at) >= startApart {
			delete(t.starts, other)
		}
	}
	t.starts[key] = now
	return true
}

// typeCommand clears the line of a shell and types a command into it, with
// Enter. It returns "" when the command was typed, else what went wrong.
// When the line cannot be cleared nothing is typed: the command would be
// added to whatever stands there.
func (t *Telegram) typeCommand(ctx context.Context, term herdr.Terminal, command string) string {
	b, ok := t.Backends[term.Source]
	if !ok {
		return uncheckable
	}
	kctx, cancel := context.WithTimeout(ctx, actTimeout)
	err := b.Keys(kctx, term.Address, []string{"ctrl+c"})
	cancel()
	if err != nil {
		t.logf("telegram replies: %v", err)
		return notCleared
	}
	sctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	if err := b.Send(sctx, term.Address, command, false); err != nil {
		t.logf("telegram replies: %v", err)
		return notTyped
	}
	return ""
}

// tellStarted posts into the topic that a command was typed into its
// terminal. That message is remembered for the terminal: the agent that
// comes up there is answered by it, see toldOfAStart.
func (t *Telegram) tellStarted(ctx context.Context, thread int64, term herdr.Terminal, command string) {
	ctx, cancel := context.WithTimeout(ctx, sayTimeout)
	defer cancel()
	id, err := t.Bot.Started(ctx, thread, command, cmp.Or(term.Where, term.Address))
	if err != nil {
		t.logf("telegram replies: %v", err)
		return
	}
	t.mu.Lock()
	if t.started == nil {
		t.started = map[int64]bool{}
	}
	t.started[id] = true
	t.mu.Unlock()
	t.remember(id, term.Key(), rich{}) // which forgets the mark with the message
}

// toldOfAStart reports whether a message is one that told of a start. Its
// agent may not be up yet. Then Input under it says so and keeps its
// buttons, where a message of an agent that is gone would lose them.
func (t *Telegram) toldOfAStart(messageID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.started[messageID]
}

// startsIn returns the commands that may be started in a terminal from a
// message that shows its screen: those of the bot, where a tap on a start
// button would act, and where it would find the terminal, which it does by
// the topic.
func (t *Telegram) startsIn(term herdr.Terminal) []string {
	if t.Topics == nil || t.Bot.Threads == nil || !t.Bot.Starts(term.Address) {
		return nil
	}
	if _, ok := t.Bot.Threads(term.Source, term.Address); !ok {
		return nil
	}
	return t.Bot.Start
}

// terminalOf returns the terminal of a topic, when the bot keeps topics and
// one lives there.
func (t *Telegram) terminalOf(thread int64) (herdr.Terminal, bool) {
	if t.Topics == nil || thread == 0 {
		return herdr.Terminal{}, false
	}
	return t.Topics.TerminalOf(thread)
}

// tapUnknown answers a tap on a message the bot does not remember, such as
// one from before it was started. In a topic, Read still shows the terminal
// of the topic, and a start button starts its command there, see tapStart.
// Nothing else finds its way by the topic: a key is pressed, and text is
// asked for, only from a message that is known to be about the agent.
func (t *Telegram) tapUnknown(ctx context.Context, c *callback) {
	if command, start := strings.CutPrefix(c.Data, notify.DataStart); start {
		t.tapStart(ctx, c, command)
		return
	}
	term, ok := t.terminalOf(c.Message.Thread)
	if !ok || c.Data != notify.DataRead {
		t.answerTap(ctx, c, unknownTap)
		return
	}
	t.answerTap(ctx, c, "")
	t.showOf(ctx, c.Message.MessageID, term)
}

// showOf shows the screen of a terminal: as the agent's when one runs
// there, else as the screen of a terminal without one.
func (t *Telegram) showOf(ctx context.Context, replyTo int64, term herdr.Terminal) {
	if s, ok := t.find(term.Key()); ok && s.runs() {
		t.show(ctx, replyTo, s)
		return
	}
	t.showTerminal(ctx, replyTo, term)
}

// byTopic handles a message in a topic that answers no message the bot
// remembers, and reports whether it did. The topic says which terminal the
// message is about, and that is enough for looking: /read shows its screen.
//
// It is not enough for typing. Text for an agent still takes a reply, which
// the caller asks for. In the topic of a terminal without an agent, text is
// refused here: to a shell it would be a command.
func (t *Telegram) byTopic(ctx context.Context, m *message, cmd string) bool {
	if t.Topics == nil || m.Thread == 0 || t.knows(m) {
		return false
	}
	term, ok := t.terminalOf(m.Thread)
	switch {
	case !ok && cmd == "/read":
		t.say(ctx, m.MessageID, noTerminal)
	case !ok:
		return false
	case cmd == "/read":
		t.showOf(ctx, m.MessageID, term)
	case t.agentIn(term):
		return false
	default:
		t.say(ctx, m.MessageID, noAgent)
	}
	return true
}

// agentIn reports whether an agent runs in a terminal.
func (t *Telegram) agentIn(term herdr.Terminal) bool {
	s, ok := t.find(term.Key())
	return ok && s.runs()
}

// repliedTo returns the message a message answers, and nil when it answers
// none. The message with which Telegram made a topic is none: some apps
// send what is written in a topic as a reply to it.
func repliedTo(m *message) *message {
	if r := m.ReplyToMessage; r != nil && r.TopicCreated == nil {
		return r
	}
	return nil
}

// knows reports whether a message answers one the bot remembers.
func (t *Telegram) knows(m *message) bool {
	r := repliedTo(m)
	if r == nil {
		return false
	}
	_, ok := t.target(r.MessageID)
	return ok
}

// press claims a message for a tap and presses its key. what says, for a
// failure, how to word it.
//
// The bot is told of the choice before the key goes down. The agent may
// finish at once, and the finished turn that is then written into the
// message has to find the choice there. A key that was not pressed chose
// nothing: the person may answer at the terminal, with another choice.
func (t *Telegram) press(ctx context.Context, note int64, s seen, k string) (name, what string, err error) {
	p, err := t.claim(ctx, note, s)
	if err != nil {
		return "", nothingPressed, err
	}
	t.Bot.Chose(note, choiceLine(k, labelOf(p, k)))
	if name, err = t.choose(ctx, s, p, k); err != nil {
		t.Bot.Chose(note, "")
		return "", unpressed(err), err
	}
	return name, "", nil
}

// labelOf returns the label of the choice a prompt offers for a key, and
// nothing when it offers none.
func labelOf(p notify.Prompt, key string) string {
	for _, o := range p.Options {
		if o.Key == key {
			return o.Label
		}
	}
	return ""
}

// tapKey acts on the button of a numbered choice or Esc.
func (t *Telegram) tapKey(ctx context.Context, c *callback, s seen, k string) {
	if k != "esc" && (len(k) != 1 || k[0] < '1' || k[0] > '9') {
		t.answerTap(ctx, c, "Unknown button.")
		return
	}
	t.tapChoice(ctx, c, s, k)
}

// tapChoice acts on the button of a choice: k is the digit of a numbered
// one, esc, or the data of one without a number (notify.DataPick).
func (t *Telegram) tapChoice(ctx context.Context, c *callback, s seen, k string) {
	note := c.Message.MessageID
	// A choice only means something while the agent still asks. Pressed
	// later, the digit would land in whatever it shows now.
	if !s.waits() {
		t.answerTap(ctx, c, "It isn't waiting for an answer any more.")
		t.dropButtons(ctx, note)
		return
	}
	name, what, err := t.press(ctx, note, s, k)
	switch {
	case errors.Is(err, errEarlier):
		t.answerTap(ctx, c, "That is not what it asks now. See the new message.")
		t.retire(ctx, note, goneNow)
		t.again(ctx, note, s.agent.Key())
	case err != nil:
		t.answerTap(ctx, c, what+": "+err.Error())
		t.settle(ctx, note, markGone, notAnswered)
	default:
		did := "Pressed " + k
		if strings.HasPrefix(k, notify.DataPick) {
			did = "Chose " + name // its data means nothing to a person
		}
		t.answerTap(ctx, c, did)
		// The message that asked says what was chosen. One that cannot,
		// a plain one, is answered by a message as before.
		if !t.chosen(ctx, note, choiceLine(k, name)) {
			t.say(ctx, note, "⌨️ "+html.EscapeString(strings.Replace(did, k, name, 1))+" in "+html.EscapeString(t.label(s.agent)))
		}
		t.logf("telegram: button %s -> %s", k, s.agent.Key())
	}
}

// answer is one reply to a message about an agent.
type answer struct {
	id   int64 // the person's message, which the bot answers
	note int64 // the message it replies to
	s    seen
}

// handle acts on one message from someone allowed.
func (t *Telegram) handle(ctx context.Context, m *message) {
	text := strings.TrimSpace(m.Text)
	if text == "" {
		return
	}
	cmd, arg, _ := strings.Cut(text, " ")
	cmd = strings.SplitN(cmd, "@", 2)[0] // /keys@my_bot
	if t.wasAsked(m) {
		// What is written to the question of Input is text for the agent,
		// whole: /help and /agents are commands of the agents too.
		cmd = ""
	}
	switch cmd {
	case "/start", "/help":
		t.say(ctx, m.MessageID, help)
		return
	case "/agents":
		t.say(ctx, m.MessageID, t.list())
		return
	}
	if t.byTopic(ctx, m, cmd) {
		return
	}
	r, ok := t.answered(ctx, m)
	if !ok {
		return
	}
	t.act(ctx, r, cmd, arg, text)
}

// act does what a reply to a message about an agent asks for.
func (t *Telegram) act(ctx context.Context, r answer, cmd, arg, text string) {
	s := r.s
	// Looking is allowed for every agent a notification came from. Acting
	// is not: a reply acts only where an agent runs, and only on the
	// machines that are listed.
	switch {
	case cmd == "/read":
	case !s.runs():
		t.say(ctx, r.id, noAgent)
		return
	case !t.Bot.Answers(s.agent.Address):
		t.say(ctx, r.id, html.EscapeString(notify.RepliesOff(s.agent.Address)))
		return
	}
	switch cmd {
	case "/read":
		t.show(ctx, r.id, s)
	case "/keys":
		t.keys(ctx, r, strings.Fields(arg))
	case "/type":
		t.typed(ctx, r, strings.TrimSpace(arg))
	default:
		t.plain(ctx, r, text)
	}
}

// answered finds the agent a message answers, by the message it replies
// to. It tells the person when there is none.
func (t *Telegram) answered(ctx context.Context, m *message) (answer, bool) {
	note := repliedTo(m)
	if note == nil {
		t.say(ctx, m.MessageID, "Reply to a notification to answer that agent. /help shows what else works.")
		return answer{}, false
	}
	key, ok := t.target(note.MessageID)
	if !ok {
		t.say(ctx, m.MessageID, "I don't know which agent that message was about (it may be older than this herdr-push run). Reply to a newer notification.")
		return answer{}, false
	}
	s, ok := t.find(key)
	if !ok {
		t.say(ctx, m.MessageID, "That agent is gone.")
		return answer{}, false
	}
	return answer{id: m.MessageID, note: note.MessageID, s: s}, true
}

// refused tells the person why a reply did nothing, when err says it did
// not pass claim, and reports whether it told. For a message that does not
// show what the agent asks now, it also shows what the agent does ask.
func (t *Telegram) refused(ctx context.Context, r answer, was bool, err error, what string) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errEarlier):
		t.say(ctx, r.id, what+": the message you replied to does not show what it asks now. This is its screen:")
		if was {
			t.settle(ctx, r.note, markGone, goneNow)
		}
		t.again(ctx, r.id, r.s.agent.Key())
	default:
		t.say(ctx, r.id, what+": "+html.EscapeString(err.Error()))
		if was {
			t.settle(ctx, r.note, markGone, notAnswered)
		}
	}
	return true
}

// keys presses the keys of a /keys reply.
func (t *Telegram) keys(ctx context.Context, r answer, keys []string) {
	if len(keys) == 0 {
		t.say(ctx, r.id, "Name the keys, e.g. /keys esc or /keys down enter")
		return
	}
	if r.s.waits() {
		if _, was, err := t.take(ctx, r.note, r.s); t.refused(ctx, r, was, err, nothingPressed) {
			return
		}
	}
	actx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	if err := r.s.backend.Keys(actx, r.s.agent.Address, keys); err != nil {
		t.say(ctx, r.id, "Couldn't press them: "+html.EscapeString(err.Error()))
		if r.s.waits() {
			t.settle(ctx, r.note, markGone, notAnswered)
		}
		return
	}
	if r.s.waits() {
		t.settle(ctx, r.note, markAnswered, answeredHere)
	}
	t.say(ctx, r.id, "⌨️ Pressed "+html.EscapeString(strings.Join(keys, " "))+" in "+html.EscapeString(t.label(r.s.agent)))
	t.logf("telegram: keys %s -> %s", strings.Join(keys, " "), r.s.agent.Key())
}

// typed types the text of a /type reply and presses Enter. Into an agent
// that waits for an answer this is forced, so it goes through claim.
func (t *Telegram) typed(ctx context.Context, r answer, text string) {
	if text == "" {
		t.say(ctx, r.id, "Say what to type, e.g. /type use the staging database")
		return
	}
	if !r.s.waits() {
		t.send(ctx, r, text, false)
		return
	}
	if _, was, err := t.take(ctx, r.note, r.s); t.refused(ctx, r, was, err, "Nothing was typed") {
		return
	}
	if t.send(ctx, r, text, true) {
		t.settle(ctx, r.note, markAnswered, answeredHere)
		return
	}
	t.settle(ctx, r.note, markGone, notAnswered)
}

// plain handles a reply that is no command. An agent that does not wait
// takes it as its next message. One that waits takes only the number of a
// choice its message showed: other text is not typed into a prompt unasked.
func (t *Telegram) plain(ctx context.Context, r answer, text string) {
	if !r.s.waits() {
		t.send(ctx, r, text, false)
		return
	}
	p, ok := t.shows(r.note, r.s, false)
	if !ok {
		t.refused(ctx, r, false, errEarlier, "Nothing was typed")
		return
	}
	if p.Arrows {
		t.say(ctx, r.id, notATypingMenu) // its choices are picked by their buttons alone
		return
	}
	if !slices.ContainsFunc(p.Options, func(o notify.Option) bool { return o.Key == text }) {
		t.say(ctx, r.id, notATyping)
		return
	}
	name, what := "", nothingPressed
	_, err := t.claim(ctx, r.note, r.s)
	if err == nil {
		if name, err = t.choose(ctx, r.s, p, text); err != nil {
			what = unpressed(err)
		}
	}
	if t.refused(ctx, r, true, err, what) {
		return
	}
	t.chosen(ctx, r.note, choiceLine(text, name))
	t.say(ctx, r.id, "⌨️ Pressed "+html.EscapeString(name)+" in "+html.EscapeString(t.label(r.s.agent)))
	t.logf("telegram: choice %s -> %s", text, r.s.agent.Key())
}

// send types text into the agent and presses Enter, and reports whether hc
// took it. force types even into a program that waits for an answer; without
// it hc refuses that.
func (t *Telegram) send(ctx context.Context, r answer, text string, force bool) bool {
	actx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	if err := r.s.backend.Send(actx, r.s.agent.Address, text, force); err != nil {
		t.say(ctx, r.id, "Couldn't send it: "+html.EscapeString(err.Error()))
		return false
	}
	t.say(ctx, r.id, "📨 Sent to "+html.EscapeString(t.label(r.s.agent)))
	t.logf("telegram: sent %d characters -> %s", len(text), r.s.agent.Key())
	return true
}

// label names an agent as the bot speaks of it now, see notify.Subject. A
// message that tells of the agent has a name of its own, the one it was
// sent with.
func (t *Telegram) label(a herdr.Agent) string {
	return among(a, t.Watcher.Agents())
}

// among names an agent among the agents there are.
func among(a herdr.Agent, all []herdr.Agent) string {
	return notify.Subject(a.Where, a.Address, a.Name(), notify.Alone(a, all))
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	start := len(s) - n
	for start < len(s) && s[start]&0xC0 == 0x80 { // not inside a UTF-8 rune
		start++
	}
	return "…" + s[start:]
}

func (t *Telegram) list() string {
	agents := t.Watcher.Agents()
	if len(agents) == 0 {
		return "No agents with a status right now."
	}
	rank := map[string]int{"blocked": 0, "error": 1, "working": 2, "done": 3, "idle": 4}
	sort.Slice(agents, func(i, j int) bool {
		ri, rj := rank[agents[i].State], rank[agents[j].State]
		if ri != rj {
			return ri < rj
		}
		return among(agents[i], agents) < among(agents[j], agents)
	})
	icon := map[string]string{"blocked": "⚠️", "error": "❌", "working": "⏳", "done": "✅", "idle": "💤"}
	var b strings.Builder
	for _, a := range agents {
		fmt.Fprintf(&b, "%s %s — %s", icon[a.State], html.EscapeString(among(a, agents)), html.EscapeString(a.State))
		if a.Title != "" {
			b.WriteString(": " + html.EscapeString(a.Title))
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// A menu without numbers is answered with the arrow keys and Enter, and Enter
// takes whatever the cursor is on. Where an arrow takes the cursor is not
// known in advance: a label too long for its line reads as two choices, and
// a key can be lost. So the cursor is moved one line at a time, each move is
// seen on the screen before the next, and Enter goes down only when the
// screen shows the cursor on the choice that was tapped, under the same
// lines as the message showed.

const (
	// moveWait is how long the cursor has to move after an arrow.
	moveWait = 2 * time.Second
	// movePoll is how often the screen is read meanwhile.
	movePoll = 50 * time.Millisecond
)

var (
	errStuck  = errors.New("the cursor did not move, so nothing was chosen")
	errAstray = errors.New("the cursor did not get to that choice, so nothing was chosen")
)

// pick moves the cursor of a menu without numbers onto its choice number
// target, from 0, and takes it with Enter.
func (t *Telegram) pick(ctx context.Context, s seen, p notify.Prompt, target int) error {
	now, err := t.menuNow(ctx, s, p)
	for moves := 0; err == nil && now.Cursor != target; moves++ {
		if moves == len(p.Options) {
			return errAstray
		}
		arrow := "down"
		if target < now.Cursor {
			arrow = "up"
		}
		if err = t.press1(ctx, s, arrow); err == nil {
			now, err = t.moved(ctx, s, p, now.Cursor)
		}
	}
	if err != nil {
		return err
	}
	return t.press1(ctx, s, "enter")
}

// menuNow reads the screen, and returns the menu on it while it is the one
// the message showed and the agent's status has not changed.
func (t *Telegram) menuNow(ctx context.Context, s seen, p notify.Prompt) (notify.Prompt, error) {
	screen, err := t.read(ctx, s)
	if err != nil {
		return notify.Prompt{}, fmt.Errorf("couldn't check its screen (reply /read to try again): %w", err)
	}
	now := notify.ReadPrompt(screen)
	if cur, ok := t.find(s.agent.Key()); !ok || cur.rev != s.rev || !now.Same(p) {
		return notify.Prompt{}, errEarlier
	}
	return now, nil
}

// moved waits until the screen shows the cursor away from the choice it was
// on, and returns the menu then.
func (t *Telegram) moved(ctx context.Context, s seen, p notify.Prompt, from int) (notify.Prompt, error) {
	wait, cancel := context.WithTimeout(ctx, moveWait)
	defer cancel()
	for {
		now, err := t.menuNow(ctx, s, p)
		if err != nil || now.Cursor != from {
			return now, err
		}
		select {
		case <-wait.Done():
			return now, errStuck
		case <-time.After(movePoll):
		}
	}
}

// press1 presses one key in the agent.
func (t *Telegram) press1(ctx context.Context, s seen, key string) error {
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	return s.backend.Keys(ctx, s.agent.Address, []string{key})
}
