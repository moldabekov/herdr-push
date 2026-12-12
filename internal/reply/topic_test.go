package reply

import (
	"slices"
	"strings"
	"testing"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
)

// topicsOf is the topics of a test: the terminal of each, by its thread.
type topicsOf map[int64]herdr.Terminal

func (ts topicsOf) TerminalOf(thread int64) (herdr.Terminal, bool) {
	t, ok := ts[thread]
	return t, ok
}

// The topics of the terminals a test with topics has.
const (
	topicOfShell = 79 // of t9, a tab in which no agent runs
	topicOfVps   = 80 // of vps/t3, such a tab on a machine replies are off for
	topicOfNone  = 99 // a topic no terminal lives in
)

// shell is a tab in which no agent runs: zsh at its prompt.
func shell(address, where string) herdr.Terminal {
	return herdr.Terminal{Source: "core", Address: address, Created: 3, Where: where, Window: true, Program: "zsh", OwnFront: true}
}

// bare is what the stream tells of a terminal without a status: the watcher
// hears of every terminal, also of those in which no agent runs.
func bare(address, where string) herdr.Agent {
	return herdr.Agent{Source: "core", Address: address, Where: where}
}

// withTopics gives the rig a topic for the agent t7, one for the shell t9
// and one for the shell vps/t3, and shows "$ make" on every screen.
func (g *rig) withTopics() {
	g.t.Helper()
	threads := map[string]int64{"t7": topicOfT7, "t9": topicOfShell, "vps/t3": topicOfVps}
	g.r.Bot.Threads = func(source, address string) (int64, bool) {
		thread, ok := threads[address]
		return thread, ok && source == "core"
	}
	agent := shell("t7", "api / 1")
	agent.Program, agent.OwnFront, agent.App, agent.State = "claude", false, "claude-code", "working"
	g.r.Topics = topicsOf{topicOfT7: agent, topicOfShell: shell("t9", "api / 2"), topicOfVps: shell("vps/t3", "ops / 1")}
	g.sees(bare("t9", "api / 2"))
	g.sees(bare("vps/t3", "ops / 1"))
	g.backend.show("$ make\nok")
}

// nothingTyped fails when anything was typed or pressed in a terminal.
func (g *rig) nothingTyped(when string) {
	g.t.Helper()
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		g.t.Errorf("%s: typed %q, pressed %q; want nothing", when, sends, keys)
	}
}

// reads returns how often a screen was read.
func (g *rig) reads() int {
	g.backend.mu.Lock()
	defer g.backend.mu.Unlock()
	return g.backend.reads
}

// startOf makes the message of an update a reply to the message with which
// Telegram made its topic. Some apps send what is written in a topic that
// way.
func startOf(u map[string]any, thread int64) map[string]any {
	m := inTopic(u, thread)["message"].(map[string]any)
	m["reply_to_message"] = map[string]any{
		"message_id": thread, "chat": m["chat"],
		"forum_topic_created": map[string]any{"name": "api / 1", "icon_color": 1},
	}
	return u
}

// In its topic an agent is read without a reply: the topic says which one.
func TestReadInATopicShowsTheScreenOfItsAgent(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.becomes("working")
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfT7))
	text := g.bot.lastText()
	if !strings.Contains(text, "👀 api / 1 · claude-code") || !strings.Contains(text, "$ make") {
		t.Errorf("the bot said %q, want the screen of the agent of that topic", text)
	}
	if got := g.bot.buttons(); got != inputAndRead {
		t.Errorf("the buttons do %q, want %q", got, inputAndRead)
	}
	if got := g.bot.last()["message_thread_id"]; got != float64(topicOfT7) {
		t.Errorf("the screen went into thread %v, want %d", got, topicOfT7)
	}
}

// While its agent asks, the screen that /read shows in the topic can answer
// it, as the screen of a /read reply can.
func TestReadInATopicOfAnAgentThatAsksCanAnswerIt(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.asks(askLs)
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfT7))
	look := g.bot.lastID()
	if got := g.bot.buttons(); !strings.HasPrefix(got, "key:1 key:2 key:esc") {
		t.Fatalf("the buttons do %q, want the choices of the prompt", got)
	}
	g.do(inTopic(tap(2, 123, "key:1", look), topicOfT7))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want the choice pressed from the screen that /read showed", keys)
	}
}

func TestReadInTheTopicOfATerminalWithoutAnAgentShowsItsScreen(t *testing.T) {
	for name, plain := range map[string]bool{"rich": false, "plain": true} {
		t.Run(name, func(t *testing.T) {
			g := newRigWith(t, plain)
			g.withTopics()
			g.do(inTopic(msg(1, 123, "/read", 0), topicOfShell))
			text := shown(g.bot.last())
			if !strings.Contains(text, "🖥 api / 2 · zsh") {
				t.Errorf("the bot said %q, want the terminal of that topic by its place and program", text)
			}
			if plain && !strings.Contains(text, "$ make") {
				t.Errorf("the bot said %q, want the screen", text)
			}
			if !plain && g.bot.last()[filesSent] != float64(1) {
				t.Errorf("the bot sent %v, want the screen as a picture", g.bot.last())
			}
			if got := g.bot.buttons(); got != notify.DataRead {
				t.Errorf("the buttons do %q, want %q and nothing that types", got, notify.DataRead)
			}
			if got := g.bot.last()["message_thread_id"]; got != float64(topicOfShell) {
				t.Errorf("the screen went into thread %v, want %d", got, topicOfShell)
			}
			if log := g.log(); !strings.Contains(log, "telegram: showed the screen of core/t9, a terminal without an agent") {
				t.Errorf("the log does not tell of the screen that was shown:\n%s", log)
			}
			g.nothingTyped("after /read")
		})
	}
}

// The screen of a terminal without an agent answers nothing: not while no
// agent runs there, and not once one does. A reply to it must not be typed
// into an agent that was started there later.
func TestTheScreenOfATerminalWithoutAnAgentCannotBeAnswered(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfShell))
	look := g.bot.lastID()
	answers := []string{"ls -la", "/type make clean", "/keys enter", "1"}
	for i, text := range answers {
		g.do(inTopic(msg(int64(10+i), 123, text, look), topicOfShell))
	}
	g.nothingTyped("no agent runs there")
	agent := bare("t9", "api / 2")
	agent.App, agent.State = "claude-code", "idle"
	g.sees(agent)
	for i, text := range answers {
		g.do(inTopic(msg(int64(20+i), 123, text, look), topicOfShell))
	}
	g.do(inTopic(tap(30, 123, notify.DataInput, look), topicOfShell), inTopic(tap(31, 123, "key:1", look), topicOfShell))
	g.nothingTyped("an agent was started there since")
	if asks, _ := asksToWrite(g.bot.last()); asks {
		t.Error("the bot asked for text under the screen of a terminal")
	}
}

// What is written in the topic of a terminal without an agent is not typed
// into it, whatever it is: there, text would be a command for the shell.
func TestTextInTheTopicOfATerminalWithoutAnAgentIsNotTyped(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	for i, text := range []string{"ls -la", "/type make clean", "/keys enter", "claude"} {
		g.do(inTopic(msg(int64(1+i), 123, text, 0), topicOfShell))
		if got := g.bot.lastText(); !strings.Contains(got, "No agent runs in that terminal") {
			t.Errorf("%q: the bot said %q, want that no agent runs there", text, got)
		}
	}
	g.nothingTyped("text in the topic of a shell")
	if g.reads() != 0 {
		t.Errorf("the screen was read %d times, want it read on /read only", g.reads())
	}
}

// The topic says which terminal is looked at. It does not say which agent
// text is for: that takes a reply, as before.
func TestTextInTheTopicOfAnAgentStillNeedsAReply(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.becomes("working")
	for i, text := range []string{"use the staging database", "/type make clean", "/keys esc"} {
		g.do(inTopic(msg(int64(1+i), 123, text, 0), topicOfT7))
		if got := g.bot.lastText(); !strings.Contains(got, "Reply to a notification") {
			t.Errorf("%q: the bot said %q, want it to ask for a reply", text, got)
		}
	}
	g.nothingTyped("text in the topic of an agent, in reply to nothing")
}

// A message that answers the message which made its topic answers nothing
// the bot sent: it counts as written in the topic.
func TestAMessageThatAnswersTheStartOfItsTopicCountsAsNoReply(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.becomes("working")
	g.do(startOf(msg(1, 123, "/read", 0), topicOfT7))
	if text := g.bot.lastText(); !strings.Contains(text, "👀 api / 1 · claude-code") {
		t.Errorf("the bot said %q, want the screen of the agent of that topic", text)
	}
	g.do(startOf(msg(2, 123, "use the staging database", 0), topicOfT7))
	if text := g.bot.lastText(); !strings.Contains(text, "Reply to a notification") {
		t.Errorf("the bot said %q, want it to ask for a reply", text)
	}
	g.nothingTyped("a message that answers the start of its topic")
}

// A reply says which agent it is for. The topic it is written in does not
// change that.
func TestAReplyToAKnownMessageWinsOverTheTopic(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.becomes("working")
	note := g.becomes("done")
	g.do(inTopic(msg(1, 123, "/read", note), topicOfShell))
	if text := g.bot.lastText(); !strings.Contains(text, "👀 api / 1 · claude-code") {
		t.Errorf("the bot said %q, want the agent the reply names", text)
	}
	g.do(inTopic(msg(2, 123, "go on", note), topicOfShell))
	if sends, _ := g.backend.typed(); sends != "t7: go on" {
		t.Errorf("sends = %q, want the text sent to the agent the reply names", sends)
	}
}

// A reply to a message the bot does not remember, in a topic: /read still
// shows the terminal of the topic. Nothing else finds its way by the topic.
func TestAReplyToAnUnknownMessageInATopicReadsByTheTopic(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.becomes("working")
	g.do(inTopic(msg(1, 123, "/read", 400), topicOfT7))
	if text := g.bot.lastText(); !strings.Contains(text, "👀 api / 1 · claude-code") {
		t.Errorf("the bot said %q, want the screen of the agent of that topic", text)
	}
	g.do(inTopic(msg(2, 123, "go on", 400), topicOfT7))
	if text := g.bot.lastText(); !strings.Contains(text, "I don't know which agent that message was about") {
		t.Errorf("the bot said %q, want it to say it does not know that message", text)
	}
	g.nothingTyped("a reply to a message the bot does not remember")
}

func TestReadOutsideTheTopicsStillNeedsAReply(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.becomes("working")
	g.do(msg(1, 123, "/read", 0))
	if text := g.bot.lastText(); !strings.Contains(text, "Reply to a notification") {
		t.Errorf("the bot said %q, want it to ask for a reply", text)
	}
	if g.reads() != 0 {
		t.Errorf("a screen was read %d times for a /read that names no terminal", g.reads())
	}
}

// A bot that keeps no topics reads nothing by a thread, whatever a message
// says of one.
func TestWithoutTopicsNothingIsReadByAThread(t *testing.T) {
	g := newRig(t)
	g.becomes("working")
	g.backend.show("$ make")
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfT7), inTopic(msg(2, 123, "ls", 0), topicOfShell))
	for _, text := range g.bot.texts() {
		if !strings.Contains(text, "Reply to a notification") {
			t.Errorf("the bot said %q, want it to ask for a reply", text)
		}
	}
	if g.reads() != 0 {
		t.Errorf("a screen was read %d times by a bot without topics", g.reads())
	}
	g.do(inTopic(tap(3, 123, notify.DataRead, 400), topicOfT7))
	if got := g.bot.answers(); !slices.Contains(got, "I don't know which agent this was about any more.") {
		t.Errorf("the tap was answered with %q", got)
	}
}

func TestReadInATopicWithoutATerminalSaysSo(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfNone))
	if text := g.bot.lastText(); !strings.Contains(text, "No terminal is known for this topic") {
		t.Errorf("the bot said %q, want that the topic has no terminal", text)
	}
	if g.reads() != 0 {
		t.Errorf("a screen was read %d times for a topic without a terminal", g.reads())
	}
}

// With screens off, the screen of a terminal is not read either.
func TestTheScreenOfATerminalIsNotReadWithScreensOff(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.r.ScreenLines = 0
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfShell))
	if text := g.bot.lastText(); !strings.Contains(text, "screen_lines = 0") {
		t.Errorf("the bot said %q, want that screens are off", text)
	}
	if g.reads() != 0 {
		t.Errorf("the screen was read %d times with screens off", g.reads())
	}
}

// The screen of an agent goes where its notifications go already. That of
// a terminal without an agent goes nowhere today, so it is shown only for
// the machines the person opened for replies.
func TestTheScreenOfATerminalIsShownOnlyWhereRepliesAreOn(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfVps))
	if text := g.bot.lastText(); !strings.Contains(text, "Replies are off for vps") {
		t.Errorf("the bot said %q, want that replies are off for that machine", text)
	}
	if g.reads() != 0 {
		t.Errorf("the screen of a machine with replies off was read %d times", g.reads())
	}
	g.r.Bot.ReplyMachines = notify.Machines{"local", "vps"}
	g.do(inTopic(msg(2, 123, "/read", 0), topicOfVps))
	if text := g.bot.lastText(); !strings.Contains(text, "🖥 ops / 1 (vps) · zsh") {
		t.Errorf("the bot said %q, want the screen of the terminal on that machine", text)
	}
}

func TestATapOnReadUnderTheScreenOfATerminalReadsItAgain(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfShell))
	look := g.bot.lastID()
	g.backend.show("$ make test\nPASS")
	g.do(inTopic(tap(2, 123, notify.DataRead, look), topicOfShell))
	if g.bot.lastID() == look || !strings.Contains(g.bot.lastText(), "PASS") {
		t.Errorf("after the tap the bot said %q, want the screen as it is now", g.bot.lastText())
	}
	if got := g.bot.buttons(); got != notify.DataRead {
		t.Errorf("the buttons do %q, want %q", got, notify.DataRead)
	}
}

// In a topic, Read finds its terminal by the topic when the bot does not
// remember the message, as after a restart. A choice never does: a key is
// pressed only from the message that showed what the key means.
func TestOfAnUnknownMessageInATopicOnlyReadFindsItsTerminal(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.asks(askLs)
	sent := g.bot.lastID()
	g.do(inTopic(tap(1, 123, notify.DataRead, 400), topicOfT7))
	if g.bot.lastID() == sent || !strings.Contains(g.bot.lastText(), "api / 1 · claude-code") {
		t.Errorf("after the tap on Read the bot said %q, want the screen of the agent of that topic", g.bot.lastText())
	}
	sent = g.bot.lastID()
	g.do(inTopic(tap(2, 123, "key:1", 400), topicOfT7), inTopic(tap(3, 123, notify.DataInput, 400), topicOfT7))
	g.nothingTyped("taps on a message the bot does not remember")
	if g.bot.lastID() != sent {
		t.Errorf("the bot said %q after a tap it knows no message for", g.bot.lastText())
	}
	if got := g.bot.answers(); len(got) < 2 || !strings.Contains(got[len(got)-1], "I don't know which agent") || !strings.Contains(got[len(got)-2], "I don't know which agent") {
		t.Errorf("the taps were answered with %q", got)
	}
}

// exited is what the stream tells of t7 once its agent has exited: the
// terminal is still there, without a status.
func exited() herdr.Agent { return bare("t7", "api / 1") }

// An agent that exited leaves a shell behind. A reply to what it told
// before must not be typed there: to the shell it would be a command.
func TestAReplyIsNotTypedWhereTheAgentIsGone(t *testing.T) {
	g := newRig(t)
	g.becomes("working")
	note := g.becomes("done")
	g.sees(exited())
	for i, text := range []string{"rm -rf build", "/type make clean", "/keys enter"} {
		g.do(msg(int64(1+i), 123, text, note))
		if got := g.bot.lastText(); !strings.Contains(got, "No agent runs in that terminal") {
			t.Errorf("%q: the bot said %q, want that no agent runs there", text, got)
		}
	}
	g.nothingTyped("the agent is gone")
}

func TestInputIsNotAskedWhereTheAgentIsGone(t *testing.T) {
	g := newRig(t)
	g.becomes("working")
	note := g.becomes("done")
	g.sees(exited())
	sent := g.bot.lastID()
	g.do(tap(1, 123, notify.DataInput, note))
	if g.bot.lastID() != sent {
		t.Errorf("the bot said %q, want no question for text", g.bot.lastText())
	}
	if got := g.bot.answers(); len(got) != 1 || !strings.Contains(got[0], "No agent runs there") {
		t.Errorf("the tap was answered with %q, want that no agent runs there", got)
	}
	if got := g.bot.dropped(); !slices.Contains(got, note) {
		t.Errorf("the buttons of message %d stayed: dropped %v", note, got)
	}
}

// The question of Input was asked while the agent ran. What is written to
// it after the agent exited is not typed.
func TestAnAnswerToTheQuestionOfInputIsNotTypedOnceTheAgentIsGone(t *testing.T) {
	g := newRig(t)
	g.becomes("working")
	note := g.becomes("done")
	g.do(tap(1, 123, notify.DataInput, note))
	question := g.bot.lastID()
	if asks, _ := asksToWrite(g.bot.last()); !asks {
		t.Fatalf("the bot sent %v, want its question", g.bot.last())
	}
	g.sees(exited())
	g.do(msg(2, 123, "rm -rf build", question))
	if got := g.bot.lastText(); !strings.Contains(got, "No agent runs in that terminal") {
		t.Errorf("the bot said %q, want that no agent runs there", got)
	}
	g.nothingTyped("the agent is gone")
}

// Where the agent is gone, /read and Read show the terminal as what it is
// now: without Input.
func TestReadWhereTheAgentIsGoneShowsTheTerminalWithoutInput(t *testing.T) {
	g := newRig(t)
	g.becomes("working")
	note := g.becomes("done")
	g.sees(exited())
	g.backend.show("$ exit")
	g.do(msg(1, 123, "/read", note))
	if text := g.bot.lastText(); !strings.Contains(text, "🖥 api / 1 · terminal") || !strings.Contains(text, "$ exit") {
		t.Errorf("the bot said %q, want the terminal and its screen", text)
	}
	if got := g.bot.buttons(); got != notify.DataRead {
		t.Errorf("the buttons do %q, want %q", got, notify.DataRead)
	}
	look := g.bot.lastID()
	g.do(tap(2, 123, notify.DataRead, note))
	if g.bot.lastID() == look || g.bot.buttons() != notify.DataRead {
		t.Errorf("after the tap on Read the bot said %q with buttons %q", g.bot.lastText(), g.bot.buttons())
	}
}

// Outside the topics no terminal is found by a thread, whatever the topics
// say of the chat outside them.
func TestOutsideTheTopicsATapFindsNoTerminal(t *testing.T) {
	g := newRig(t)
	g.withTopics()
	g.r.Topics = topicsOf{0: shell("t9", "api / 2")}
	g.do(tap(1, 123, notify.DataRead, 400))
	if got := g.bot.answers(); len(got) != 1 || !strings.Contains(got[0], "I don't know which agent") {
		t.Errorf("the tap was answered with %q", got)
	}
	if g.reads() != 0 {
		t.Errorf("a screen was read %d times for a tap outside the topics", g.reads())
	}
}
