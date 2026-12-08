// Package reply lets a person answer an agent by replying to its notification.
package reply

import (
	"context"
	"errors"
	"fmt"
	"html"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yatping/herdr-push/internal/herdr"
	"github.com/yatping/herdr-push/internal/notify"
)

// Lookup finds the backend and current state of an agent by key.
type Lookup func(key string) (herdr.Backend, herdr.Agent, bool)

// Telegram receives messages from one chat through long polling. Only that
// chat and the people allowed in it are listened to; anything else is
// dropped unread.
type Telegram struct {
	Bot         *notify.Telegram
	Lookup      Lookup
	Agents      func() []herdr.Agent
	ScreenLines int
	Logf        func(format string, args ...any)
	// AllowedUsers lists the Telegram user ids that may answer. Empty means
	// the chat is a private one: the only sender there is the person whose
	// id is the chat id.
	AllowedUsers []int64

	mu      sync.Mutex
	targets map[int64]string // notification message id -> agent key
	order   []int64
}

const keepTargets = 1000

// Remember maps a delivered notification to its agent.
func (t *Telegram) Remember(messageID int64, key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.targets == nil {
		t.targets = map[int64]string{}
	}
	t.targets[messageID] = key
	t.order = append(t.order, messageID)
	for len(t.order) > keepTargets {
		delete(t.targets, t.order[0])
		t.order = t.order[1:]
	}
}

func (t *Telegram) target(messageID int64) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k, ok := t.targets[messageID]
	return k, ok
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

// Run polls for messages until ctx ends.
func (t *Telegram) Run(ctx context.Context) {
	// Skip whatever was sent while herdr-push was not running: an old reply
	// must not reach an agent that has moved on.
	offset, _ := t.dropBacklog(ctx, 0)
	backoff := time.Second
	for ctx.Err() == nil {
		ups, err := t.poll(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, notify.ErrUnreadable) {
				// Asking again would return the same batch and stop replies
				// for good. Dropping it loses at most some answers.
				offset, _ = t.dropBacklog(ctx, offset)
				t.logf("telegram replies: %v; dropped the pending messages", err)
			} else {
				t.logf("telegram replies: %v; retrying in %s", err, backoff)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < time.Minute {
				backoff *= 2
			}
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
	if m := u.Message; m != nil && t.allowed(m.Chat.ID, m.From, m.SenderChat) {
		t.handle(ctx, m)
	}
	if c := u.CallbackQuery; c != nil && c.Message != nil && t.allowed(c.Message.Chat.ID, c.From, nil) {
		t.tap(ctx, c)
	}
}

func (t *Telegram) say(ctx context.Context, replyTo int64, text string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := t.Bot.SendText(ctx, text, replyTo); err != nil {
		t.logf("telegram replies: %v", err)
	}
}

const help = `<b>herdr-push</b>
Reply to a notification to type into that agent and press Enter.
In a reply:
/keys esc · /keys down enter · /keys ctrl+c — press keys
/read — show its screen now
Anywhere:
/agents — list agents and their state`

// answerTap closes the spinner on the tapped button, with a short toast.
func (t *Telegram) answerTap(ctx context.Context, c *callback, text string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := t.Bot.Call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID, "text": text}, nil); err != nil {
		t.logf("telegram replies: %v", err)
	}
}

// dropButtons removes a notification's buttons once it has been answered.
func (t *Telegram) dropButtons(ctx context.Context, messageID int64) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	params := map[string]any{"chat_id": t.Bot.ChatID, "message_id": messageID, "reply_markup": map[string]any{"inline_keyboard": [][]any{}}}
	if err := t.Bot.Call(ctx, "editMessageReplyMarkup", params, nil); err != nil {
		t.logf("telegram replies: %v", err)
	}
}

// tap acts on a button press from the configured chat.
func (t *Telegram) tap(ctx context.Context, c *callback) {
	note := c.Message.MessageID
	key, ok := t.target(note)
	if !ok {
		t.answerTap(ctx, c, "I don't know which agent this was about any more.")
		return
	}
	b, a, ok := t.Lookup(key)
	if !ok {
		t.answerTap(ctx, c, "That agent is gone.")
		t.dropButtons(ctx, note)
		return
	}
	actx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	switch {
	case c.Data == "read":
		t.answerTap(ctx, c, "")
		t.handle(ctx, &message{MessageID: note, Text: "/read", ReplyToMessage: &message{MessageID: note}})
	case strings.HasPrefix(c.Data, "key:"):
		k := strings.TrimPrefix(c.Data, "key:")
		if k != "esc" && (len(k) != 1 || k[0] < '1' || k[0] > '9') {
			t.answerTap(ctx, c, "Unknown button.")
			return
		}
		// A choice only means something while the agent still asks. Pressed
		// later, the digit would land in whatever it shows now.
		if a.State != "blocked" {
			t.answerTap(ctx, c, "It isn't waiting for an answer any more.")
			t.dropButtons(ctx, note)
			return
		}
		if err := b.Keys(actx, a.Address, []string{k}); err != nil {
			t.answerTap(ctx, c, "Couldn't press it: "+err.Error())
			return
		}
		t.answerTap(ctx, c, "Pressed "+k)
		t.dropButtons(ctx, note)
		t.say(ctx, note, "⌨️ Pressed "+html.EscapeString(k)+" in "+html.EscapeString(label(a)))
		t.logf("telegram: button %s -> %s", k, a.Key())
	default:
		t.answerTap(ctx, c, "Unknown button.")
	}
}

// handle acts on one message from the configured chat.
func (t *Telegram) handle(ctx context.Context, m *message) {
	text := strings.TrimSpace(m.Text)
	if text == "" {
		return
	}
	cmd, arg, _ := strings.Cut(text, " ")
	cmd = strings.SplitN(cmd, "@", 2)[0] // /keys@my_bot
	switch cmd {
	case "/start", "/help":
		t.say(ctx, m.MessageID, help)
		return
	case "/agents":
		t.say(ctx, m.MessageID, t.list())
		return
	}
	if m.ReplyToMessage == nil {
		t.say(ctx, m.MessageID, "Reply to a notification to answer that agent. /help shows what else works.")
		return
	}
	key, ok := t.target(m.ReplyToMessage.MessageID)
	if !ok {
		t.say(ctx, m.MessageID, "I don't know which agent that message was about (it may be older than this herdr-push run). Reply to a newer notification.")
		return
	}
	b, a, ok := t.Lookup(key)
	if !ok {
		t.say(ctx, m.MessageID, "That agent is gone.")
		return
	}
	actx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	switch cmd {
	case "/read":
		screen, err := b.Read(actx, a.Address, max(t.ScreenLines, 20))
		if err != nil {
			t.say(ctx, m.MessageID, "Couldn't read it: "+html.EscapeString(err.Error()))
			return
		}
		t.say(ctx, m.MessageID, "<pre>"+html.EscapeString(tail(screen, 3500))+"</pre>")
	case "/keys":
		keys := strings.Fields(arg)
		if len(keys) == 0 {
			t.say(ctx, m.MessageID, "Name the keys, e.g. /keys esc or /keys down enter")
			return
		}
		if err := b.Keys(actx, a.Address, keys); err != nil {
			t.say(ctx, m.MessageID, "Couldn't press them: "+html.EscapeString(err.Error()))
			return
		}
		t.say(ctx, m.MessageID, "⌨️ Pressed "+html.EscapeString(strings.Join(keys, " "))+" in "+html.EscapeString(label(a)))
		t.logf("telegram: keys %s -> %s", strings.Join(keys, " "), a.Key())
	default:
		if err := b.Send(actx, a.Address, text, a.State == "blocked"); err != nil {
			t.say(ctx, m.MessageID, "Couldn't send it: "+html.EscapeString(err.Error()))
			return
		}
		t.say(ctx, m.MessageID, "📨 Sent to "+html.EscapeString(label(a)))
		t.logf("telegram: sent %d characters -> %s", len(text), a.Key())
	}
}

func label(a herdr.Agent) string {
	return notify.Place(a.Where, a.Address) + " · " + a.Name()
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
	agents := t.Agents()
	if len(agents) == 0 {
		return "No agents with a status right now."
	}
	rank := map[string]int{"blocked": 0, "error": 1, "working": 2, "done": 3, "idle": 4}
	sort.Slice(agents, func(i, j int) bool {
		ri, rj := rank[agents[i].State], rank[agents[j].State]
		if ri != rj {
			return ri < rj
		}
		return label(agents[i]) < label(agents[j])
	})
	icon := map[string]string{"blocked": "⚠️", "error": "❌", "working": "⏳", "done": "✅", "idle": "💤"}
	var b strings.Builder
	for _, a := range agents {
		fmt.Fprintf(&b, "%s %s — %s", icon[a.State], html.EscapeString(label(a)), html.EscapeString(a.State))
		if a.Title != "" {
			b.WriteString(": " + html.EscapeString(a.Title))
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}
