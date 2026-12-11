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

// mainThread is the chat outside every topic. Telegram has the id
// generalThread for the topic it calls General, which is the same place:
// a message the bot sends there has no thread at all.
const (
	mainThread    int64 = 0
	generalThread int64 = 1
)

// keepThreads is of how many messages the bot remembers the topic they are
// in, to answer one where it is.
const keepThreads = 1000

// ErrOutdated is the error of a finished turn that is older than what the
// chat already shows of its agent, see finish. It is not told, and telling
// it later gets the same answer.
var ErrOutdated = errors.New("its agent has told of something newer since, so the finished turn is not told")

// tail is the last message of a thread.
type tail struct {
	id     int64
	agent  string    // the agent a rich message tells about; empty for any other message
	rev    uint64    // the status of that agent it tells, see Message.Rev; zero when not known
	chose  string    // what the person chose on it
	chosen time.Time // when they did
}

// chat is what the bot remembers of its chat. A chat with topics has a last
// message in each of them: a topic shows its own messages only.
type chat struct {
	mu        sync.Mutex
	last      map[int64]tail  // by thread: its last message
	threads   map[int64]int64 // message id -> the topic it is in; none for the chat outside the topics
	order     []int64         // the messages in threads, oldest first
	rewritten []int64         // the messages that became a finished turn, oldest first
}

// add notes a message of a thread. Updates may come late, so only a message
// newer than all the bot knows of in its thread becomes the last one there.
func (c *chat) add(thread, id int64, agent string, rev uint64) {
	if thread == generalThread {
		thread = mainThread
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil {
		c.last, c.threads = map[int64]tail{}, map[int64]int64{}
	}
	if id > c.last[thread].id {
		c.last[thread] = tail{id: id, agent: agent, rev: rev}
	}
	if _, known := c.threads[id]; thread == mainThread || known {
		return
	}
	c.threads[id] = thread
	c.order = append(c.order, id)
	if len(c.order) > keepThreads {
		delete(c.threads, c.order[0])
		c.order = c.order[1:]
	}
}

// threadOf returns the topic a message is in, and mainThread for one that is
// in none or that the bot does not remember.
func (c *chat) threadOf(id int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.threads[id]
}

// lastOf returns the last message of a thread, and whether it tells about
// agent.
func (c *chat) lastOf(thread int64, agent string) (tail, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	last := c.last[thread]
	return last, agent != "" && last.agent == agent
}

// edit changes what is remembered of a message that is the last one of its
// thread, and does nothing for any other. c.mu is held.
func (c *chat) edit(id int64, change func(*tail)) {
	for thread, last := range c.last {
		if last.id == id {
			change(&last)
			c.last[thread] = last
		}
	}
}

// rewrote notes that a message shows a finished turn now. What was chosen
// on it was told with that turn, and is told with no later one.
func (c *chat) rewrote(id int64, rev uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// The message tells the finished turn from now on.
	c.edit(id, func(last *tail) { last.chose, last.chosen, last.rev = "", time.Time{}, max(last.rev, rev) })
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

// agentOf names the agent a notification is about. The screen of a terminal
// in which no agent runs is about none: what an agent that runs there later
// tells is not written into it.
func agentOf(m Message) string {
	if m.Address == "" || m.Event == EventTerminal {
		return ""
	}
	return m.Source + "/" + m.Address
}

// Saw tells the bot of a message in its chat that it did not send itself,
// and of the topic it is in: 0 for none.
func (t *Telegram) Saw(thread, messageID int64) { t.chat.add(thread, messageID, "", 0) }

// Chose notes what the person chose on a message, as the line that says so.
// A finished turn that is written into that message ends with it.
func (t *Telegram) Chose(messageID int64, line string) {
	c := &t.chat
	now := t.clock().Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.edit(messageID, func(last *tail) { last.chose, last.chosen = line, now })
}

// place returns the topic a message goes into. An answer goes where the
// message it answers is, when the bot remembers that; where it does not,
// Telegram puts it there itself. Any other message about a terminal goes
// into that terminal's topic. mainThread is the chat outside every topic.
func (t *Telegram) place(m Message, replyTo int64) int64 {
	if replyTo != 0 {
		return t.chat.threadOf(replyTo)
	}
	if t.Threads == nil || m.Address == "" {
		return mainThread
	}
	thread, _ := t.Threads(m.Source, m.Address)
	return thread
}

// paramThread names, in a call, the topic a message goes into.
const paramThread = "message_thread_id"

// deliver sends a message: into a topic when thread is one. When Telegram
// says that topic is gone, Lost hears of it and the message goes outside
// the topics this once, without the message it was to answer, which went
// with the topic. A message is never dropped for want of a topic. It
// returns the thread the message went into.
func (t *Telegram) deliver(ctx context.Context, method string, params map[string]any, files []File, result any, thread int64) (int64, error) {
	if thread == mainThread {
		return mainThread, t.send(ctx, method, params, files, result)
	}
	params[paramThread] = thread
	err := t.send(ctx, method, params, files, result)
	if !errors.Is(topicErr(err), ErrNoTopic) {
		return thread, err
	}
	t.logf("telegram: topic %d is gone, so the message goes outside the topics: %v", thread, err)
	if t.Lost != nil {
		t.Lost(thread)
	}
	delete(params, paramThread)
	delete(params, "reply_parameters")
	return mainThread, t.send(ctx, method, params, files, result)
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
// still the last one of its thread: of the terminal's topic, or of the chat
// outside the topics. told is false when the turn has to be sent as a
// message of its own.
//
// Only a refusal of the change leads to a new message. After any other
// failure the change may still arrive, and a message on top would tell the
// turn twice. One that Telegram refuses for sending too much goes back to
// the caller, who sends the turn again later.
func (t *Telegram) finish(ctx context.Context, m Message) (sent Sent, told bool, err error) {
	agent, thread := agentOf(m), t.place(m, 0)
	if _, ok := t.chat.lastOf(thread, agent); !ok {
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
	last, ok := t.chat.lastOf(thread, agent)
	if !ok {
		return Sent{}, false, nil // something came meanwhile
	}
	if outdated(m, last) {
		return Sent{}, true, ErrOutdated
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
	t.chat.rewrote(last.id, m.Rev)
	// A changed message makes no sound and stays where it is. The log is
	// where to see that a turn was told this way.
	t.logf("telegram: the finished turn of %s is written into message %d", agent, last.id)
	return l.kept(last.id, answer), true, nil
}

// noButtons is the reply_markup that takes the buttons of a message away.
// outdated reports whether a finished turn is older than what the last
// message of its agent tells. A notification can arrive late: Telegram made
// it wait, or it was sent again. The agent may ask something new meanwhile,
// and the turn must not be written into that prompt, whose choices would go
// while the agent still waits.
//
// A message as new as the turn takes it: a look that was taken after the
// turn ended. A turn without a revision is told as before there were any.
func outdated(m Message, last tail) bool {
	return m.Rev != 0 && last.rev > m.Rev
}

func noButtons() map[string]any { return map[string]any{"inline_keyboard": [][]Button{}} }

// DropButtons takes the buttons of a message away. A message that became a
// finished turn has the buttons of that turn, and a caller who means the
// ones it had before must not take those: they stay, and ErrRewritten says
// so. With all, every button goes.
func (t *Telegram) DropButtons(ctx context.Context, messageID int64, all bool) error {
	t.edits.Lock()
	defer t.edits.Unlock()
	if !all && t.chat.wasRewritten(messageID) {
		return ErrRewritten
	}
	params := map[string]any{"chat_id": t.ChatID, "message_id": messageID, "reply_markup": noButtons()}
	return t.Call(ctx, methodEditMarkup, params, nil)
}

// rewrite gives a message what a layout shows, with the buttons of that
// layout in the place of those it had. It returns the rich message Telegram
// answers with.
func (t *Telegram) rewrite(ctx context.Context, id int64, l Layout) (json.RawMessage, error) {
	rich, files := l.request()
	markup := noButtons()
	if len(l.Rows) > 0 {
		markup = map[string]any{"inline_keyboard": l.Rows}
	}
	params := map[string]any{"chat_id": t.ChatID, "message_id": id, "rich_message": rich, "reply_markup": markup}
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
