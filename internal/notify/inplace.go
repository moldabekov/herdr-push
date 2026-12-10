package notify

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"slices"
	"strings"
	"sync"
	"time"
)

// A finished turn makes no sound, and it says what the agent's last message
// leads up to. So when that message is still the last one of the chat, the
// turn is written into it instead of being sent below it. Anything that
// came after it, from anyone, and the turn is a message of its own: a
// changed message stays where it is, out of sight.
//
// The bot knows the chat only by what it sent and what it was told of, see
// Saw. A message it never heard of counts for nothing here.

// ErrRewritten says that a message shows a finished turn by now, so a
// heading made for what it showed before was not written.
var ErrRewritten = errors.New("telegram editMessageText: the message shows a finished turn by now")

// keepRewritten is how many of the messages that became a finished turn are
// remembered, to refuse a heading made for what they showed before. Such a
// heading is on its way while its message is rewritten, or never.
const keepRewritten = 64

// tail is the last message of the chat.
type tail struct {
	id     int64
	agent  string    // the agent a rich message tells about; empty for any other message
	chose  string    // what the person chose on it
	chosen time.Time // when they did
}

// chat is what the bot remembers of its chat.
type chat struct {
	mu        sync.Mutex
	last      tail
	rewritten []int64 // the messages that became a finished turn, oldest first
}

// add notes a message of the chat. Updates may come late, so only a message
// newer than all the bot knows of becomes the last one.
func (c *chat) add(id int64, agent string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id > c.last.id {
		c.last = tail{id: id, agent: agent}
	}
}

// lastOf returns the last message of the chat, and whether it tells about
// agent.
func (c *chat) lastOf(agent string) (tail, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, agent != "" && c.last.agent == agent
}

// rewrote notes that a message shows a finished turn now. What was chosen
// on it was told with that turn, and is told with no later one.
func (c *chat) rewrote(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last.id == id {
		c.last.chose, c.last.chosen = "", time.Time{}
	}
	if slices.Contains(c.rewritten, id) {
		return
	}
	c.rewritten = append(c.rewritten, id)
	if len(c.rewritten) > keepRewritten {
		c.rewritten = c.rewritten[1:]
	}
}

func (c *chat) wasRewritten(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Contains(c.rewritten, id)
}

// agentOf names the agent a notification is about.
func agentOf(m Message) string {
	if m.Address == "" {
		return ""
	}
	return m.Source + "/" + m.Address
}

// Saw tells the bot of a message in its chat that it did not send itself.
func (t *Telegram) Saw(messageID int64) { t.chat.add(messageID, "") }

// Chose notes what the person chose on a message, as the line that says so.
// A finished turn that is written into that message ends with it.
func (t *Telegram) Chose(messageID int64, line string) {
	c := &t.chat
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last.id == messageID {
		c.last.chose, c.last.chosen = line, t.clock().Now()
	}
}

// choice returns the line that says what was chosen on a message, when the
// choice was made in the turn that m ends. A turn nobody saw begin gets
// none: the choice may be an earlier turn's.
func choice(last tail, m Message) string {
	if last.chose == "" || m.Started.IsZero() || last.chosen.Before(m.Started) {
		return ""
	}
	return closing(last.chose)
}

// closing lays out the line a message ends with.
func closing(line string) string { return "<p>" + html.EscapeString(line) + "</p>" }

// Closing returns what is kept of a message with a line at its end: what
// was chosen on it.
func (s Sent) Closing(line string) Sent {
	s.Body += closing(line)
	return s
}

// finish writes a finished turn into the agent's last message, when that is
// still the last one of the chat. told is false when the turn has to be
// sent as a message of its own.
//
// Only a refusal of the change leads to a new message. After any other
// failure the change may still arrive, and a message on top would tell the
// turn twice. One that Telegram refuses for sending too much goes back to
// the caller, who sends the turn again later.
func (t *Telegram) finish(ctx context.Context, m Message) (sent Sent, told bool, err error) {
	agent := agentOf(m)
	if _, ok := t.chat.lastOf(agent); !ok {
		return Sent{}, false, nil
	}
	// While Telegram refuses messages, this one waits like every other.
	// It waits before it locks: a heading must not wait behind it.
	if err := t.turn(ctx, methodEditText); err != nil {
		return Sent{}, true, err
	}
	l := t.Layout(m, t.Answers(m.Address))
	t.edits.Lock()
	defer t.edits.Unlock()
	last, ok := t.chat.lastOf(agent)
	if !ok {
		return Sent{}, false, nil // something came meanwhile
	}
	l.Body = strings.TrimSuffix(l.Body, l.footer) + choice(last, m) + l.footer
	answer, err := t.rewrite(ctx, last.id, l)
	var refusal *Rejected
	if errors.As(err, &refusal) {
		t.logf("telegram: message %d cannot be changed, so the finished turn comes as a new one: %v", last.id, err)
		return Sent{}, false, nil
	}
	if err != nil {
		return Sent{}, true, err
	}
	t.chat.rewrote(last.id)
	return l.kept(last.id, answer), true, nil
}

// rewrite gives a message what a layout shows and takes its buttons away.
// It returns the rich message Telegram answers with.
func (t *Telegram) rewrite(ctx context.Context, id int64, l Layout) (json.RawMessage, error) {
	rich, files := l.request()
	params := map[string]any{
		"chat_id": t.ChatID, "message_id": id, "rich_message": rich,
		"reply_markup": map[string]any{"inline_keyboard": [][]Button{}},
	}
	var res struct {
		Rich json.RawMessage `json:"rich_message"`
	}
	err := t.CallFiles(ctx, methodEditText, params, files, &res)
	var limit *RateLimited
	if errors.As(err, &limit) {
		t.pace.hold(t.clock().Now(), limit.After) // every message waits, as after a refused one
	}
	return res.Rich, err
}
