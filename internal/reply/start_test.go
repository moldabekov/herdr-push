package reply

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
)

// card is a message with start buttons that the bot does not remember: the
// one it keeps in the topic of a terminal without an agent, or a screen of
// such a terminal from before a restart.
const card = 50

// ctrlCThenClaude is what a start of claude does in the shell t9.
const ctrlCThenClaude = "keys t9: ctrl+c|send t9: claude"

// starting gives the rig its topics, lets claude and codex be started, and
// puts a shell at its prompt into the terminals without an agent.
func (g *rig) starting() {
	g.t.Helper()
	g.withTopics()
	g.r.Bot.Start = []string{"claude", "codex --full-auto"}
	g.backend.at = map[string]herdr.Terminal{"t9": shell("t9", "api / 2"), "vps/t3": shell("vps/t3", "ops / 1")}
}

// startTap is a tap on the start button of a command, in a topic.
func startTap(id int64, command string, thread int64) map[string]any {
	return inTopic(tap(id, 123, notify.DataStart+command, card), thread)
}

// toast returns what the last tap was answered with.
func (g *rig) toast() string {
	g.t.Helper()
	answers := g.bot.answers()
	if len(answers) == 0 {
		g.t.Fatal("no tap was answered")
	}
	return answers[len(answers)-1]
}

// A tap on a start button clears the line of the shell and types the
// command, with Enter. It is never forced, and the terminal is looked at
// once before anything is pressed.
func TestAStartTapTypesItsCommandIntoAShellAtItsPrompt(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.do(startTap(1, "claude", topicOfShell))
	if got := g.backend.done(); got != ctrlCThenClaude {
		t.Fatalf("the terminal got %q, want %q", got, ctrlCThenClaude)
	}
	if g.backend.looks != 1 {
		t.Errorf("the terminal was looked at %d times, want once", g.backend.looks)
	}
	told := g.bot.last()
	if text := shown(told); !strings.Contains(text, "claude") || !strings.Contains(text, "api / 2") {
		t.Errorf("the bot said %q, want what was started and where", text)
	}
	if told["message_thread_id"] != float64(topicOfShell) {
		t.Errorf("that went into thread %v, want %d", told["message_thread_id"], topicOfShell)
	}
	if got := g.bot.buttons(); got != inputAndRead {
		t.Errorf("its buttons do %q, want %q: the first task has to go somewhere", got, inputAndRead)
	}
	if !strings.Contains(g.log(), `started "claude" in core/t9`) {
		t.Errorf("the log does not tell of the start:\n%s", g.log())
	}
}

// The command is typed as it stands in the config, spaces and all.
func TestAStartTypesTheWholeCommand(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.do(startTap(1, "codex --full-auto", topicOfShell))
	if got, want := g.backend.done(), "keys t9: ctrl+c|send t9: codex --full-auto"; got != want {
		t.Errorf("the terminal got %q, want %q", got, want)
	}
}

// noLook is a backend that cannot look at one terminal.
type noLook struct{ herdr.Backend }

// A start types a command into a shell. Whatever leaves a doubt that the
// shell of that topic sits at its prompt, and that this person may start
// this command there, means nothing is pressed and nothing is typed. The
// tap is told why.
func TestAStartIsRefusedOnAnyDoubt(t *testing.T) {
	shellTap := func() map[string]any { return startTap(1, "claude", topicOfShell) }
	found := func(change func(*herdr.Terminal)) func(*rig) {
		return func(g *rig) {
			now := shell("t9", "api / 2")
			change(&now)
			g.backend.at["t9"] = now
		}
	}
	cases := []struct {
		name    string
		arrange func(g *rig)
		tap     func() map[string]any
		want    string
	}{
		{"a command that is not on the list", nil, func() map[string]any { return startTap(1, "rm -rf x", topicOfShell) }, "not on the list"},
		{"a command that is almost on the list", nil, func() map[string]any { return startTap(1, "Claude", topicOfShell) }, "not on the list"},
		{"a command with a space more", nil, func() map[string]any { return startTap(1, "claude ", topicOfShell) }, "not on the list"},
		{"no command", nil, func() map[string]any { return startTap(1, "", topicOfShell) }, "not on the list"},
		{"a list that is empty by now", func(g *rig) { g.r.Bot.Start = nil }, shellTap, "not on the list"},
		{"a tap outside the topics", nil, func() map[string]any { return tap(1, 123, notify.DataStart+"claude", card) }, "which terminal"},
		{"a topic no terminal lives in", nil, func() map[string]any { return startTap(1, "claude", topicOfNone) }, "which terminal"},
		{"a machine replies are off for", nil, func() map[string]any { return startTap(1, "claude", topicOfVps) }, "Replies are off for vps"},
		{"an agent the watcher knows there", func(g *rig) { g.becomes("idle") }, func() map[string]any { return startTap(1, "claude", topicOfT7) }, "An agent runs there already"},
		{"a look that fails", func(g *rig) { g.backend.lookErr = errors.New("hc get: timed out") }, shellTap, "Couldn't check"},
		{"a terminal that is gone", func(g *rig) { delete(g.backend.at, "t9") }, shellTap, "Couldn't check"},
		{"another terminal at that address", found(func(now *herdr.Terminal) { now.Created = 4 }), shellTap, "another terminal"},
		{"an agent the look finds", found(func(now *herdr.Terminal) { now.App, now.State = "claude-code", "idle" }), shellTap, "An agent runs there already"},
		{"a status without an app", found(func(now *herdr.Terminal) { now.State = "working" }), shellTap, "An agent runs there already"},
		{"a program in front of the shell", found(func(now *herdr.Terminal) { now.Program, now.OwnFront = "htop", false }), shellTap, "htop runs there"},
		{"a program that is no shell", found(func(now *herdr.Terminal) { now.Program = "python3" }), shellTap, "python3 is not a shell"},
		{"a shell under another program", found(func(now *herdr.Terminal) { now.OwnFront = false }), shellTap, "zsh runs there"},
		{"a front that is unknown", found(func(now *herdr.Terminal) { now.Program, now.OwnFront = "", false }), shellTap, "It is not known whether"},
		{"a backend that cannot look", func(g *rig) { g.r.Backends["core"] = noLook{g.backend} }, shellTap, "cannot be checked"},
		{"a source that is not followed", func(g *rig) { g.r.Backends = map[string]herdr.Backend{} }, shellTap, "cannot be checked"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t)
			g.starting()
			if c.arrange != nil {
				c.arrange(g)
			}
			sent := g.bot.lastID()
			g.do(c.tap())
			g.nothingTyped(c.name)
			if got := g.toast(); !strings.Contains(got, c.want) {
				t.Errorf("the tap was answered %q, want it to say %q", got, c.want)
			}
			if g.bot.lastID() != sent {
				t.Errorf("the bot said %q, want no message: nothing was started", g.bot.lastText())
			}
		})
	}
}

// The line of the shell is cleared first. When that fails, a command would
// be added to whatever stands there, so it is not typed.
func TestNothingIsTypedWhenTheLineCannotBeCleared(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.backend.keysErr = errors.New("hc keys: timed out")
	g.do(startTap(1, "claude", topicOfShell))
	if got := g.backend.done(); got != "keys t9: ctrl+c" {
		t.Errorf("the terminal got %q, want ctrl+c only", got)
	}
	if got := g.toast(); !strings.Contains(got, "nothing was typed") {
		t.Errorf("the tap was answered %q, want that nothing was typed", got)
	}
}

func TestAStartThatCannotBeTypedSaysSo(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.backend.sendErr = errors.New("hc send: timed out")
	sent := g.bot.lastID()
	g.do(startTap(1, "claude", topicOfShell))
	if got := g.toast(); !strings.Contains(got, "Couldn't type") {
		t.Errorf("the tap was answered %q, want that it could not be typed", got)
	}
	if g.bot.lastID() != sent {
		t.Errorf("the bot said %q, want no message that it was started", g.bot.lastText())
	}
}

// A shell takes a moment to put the program it starts in front. A second
// tap in that moment still finds the shell at its prompt, and would type
// the command into the program that is coming up. So a terminal takes no
// second start for a while.
func TestATerminalTakesNoSecondStartForAWhile(t *testing.T) {
	g := newRig(t)
	g.starting()
	now := time.Unix(1765000000, 0)
	g.r.clock = func() time.Time { return now }
	g.do(startTap(1, "claude", topicOfShell))
	now = now.Add(startApart - time.Second)
	g.do(startTap(2, "codex --full-auto", topicOfShell))
	if got := g.backend.done(); got != ctrlCThenClaude {
		t.Fatalf("the terminal got %q, want the first start only", got)
	}
	if got := g.toast(); !strings.Contains(got, "was just started there") {
		t.Errorf("the second tap was answered %q, want that a start was just typed", got)
	}
	now = now.Add(time.Second)
	g.do(startTap(3, "codex --full-auto", topicOfShell))
	if got, want := g.backend.done(), ctrlCThenClaude+"|keys t9: ctrl+c|send t9: codex --full-auto"; got != want {
		t.Errorf("after the wait the terminal got %q, want %q", got, want)
	}
}

// A start that was refused typed nothing, so it does not hold the next one
// back.
func TestARefusedStartDoesNotHoldTheNextOneBack(t *testing.T) {
	g := newRig(t)
	g.starting()
	busy := shell("t9", "api / 2")
	busy.Program, busy.OwnFront = "make", false
	g.backend.at["t9"] = busy
	g.do(startTap(1, "claude", topicOfShell))
	g.backend.at["t9"] = shell("t9", "api / 2")
	g.do(startTap(2, "claude", topicOfShell))
	if got := g.backend.done(); got != ctrlCThenClaude {
		t.Errorf("the terminal got %q, want %q", got, ctrlCThenClaude)
	}
}

// claudeIn is the agent a start brought up in the shell t9.
func claudeIn(state string) herdr.Agent {
	return herdr.Agent{Source: "core", Address: "t9", App: "claude-code", Where: "api / 2", State: state}
}

// A started agent has told nothing yet, so there is no message to answer
// it by. The message that says it was started has Input for that. Until the
// agent is up, Input asks to try again and keeps its buttons; then it asks
// for the text, and the reply is typed into the agent.
func TestInputUnderAStartGivesTheAgentItsFirstTask(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.do(startTap(1, "claude", topicOfShell))
	started := g.bot.lastID()

	g.do(inTopic(tap(2, 123, notify.DataInput, started), topicOfShell))
	if got := g.toast(); !strings.Contains(got, "not up yet") {
		t.Errorf("before the agent is up the tap was answered %q, want to try again", got)
	}
	if g.bot.lastID() != started || len(g.bot.dropped()) != 0 {
		t.Errorf("the bot said %q and dropped the buttons of %v, want neither", g.bot.lastText(), g.bot.dropped())
	}
	if got := g.backend.done(); got != ctrlCThenClaude {
		t.Fatalf("the terminal got %q, want nothing after the start", got)
	}

	g.sees(claudeIn("idle"))
	g.do(inTopic(tap(3, 123, notify.DataInput, started), topicOfShell))
	if asks, to := asksToWrite(g.bot.last()); !asks || to != float64(started) {
		t.Fatalf("with the agent up the bot sent %v, want a question for the text", g.bot.last())
	}
	g.do(inTopic(msg(4, 123, "fix the failing test", g.bot.lastID()), topicOfShell))
	if got, want := g.backend.done(), ctrlCThenClaude+"|send t9: fix the failing test"; got != want {
		t.Errorf("the terminal got %q, want %q", got, want)
	}
}

// Text written as a reply to that message is for the agent. While none
// runs, it would be a command to the shell, so it is not typed.
func TestAReplyToAStartIsNotTypedBeforeTheAgentIsUp(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.do(startTap(1, "claude", topicOfShell))
	started := g.bot.lastID()
	g.do(inTopic(msg(2, 123, "rm -rf build", started), topicOfShell))
	if got := g.backend.done(); got != ctrlCThenClaude {
		t.Errorf("the terminal got %q, want nothing after the start", got)
	}
	if got := g.bot.lastText(); !strings.Contains(got, "No agent runs in that terminal") {
		t.Errorf("the bot said %q, want that no agent runs there", got)
	}
}

// Read under that message shows the terminal as it is: what the command
// printed, when the agent did not come up.
func TestReadUnderAStartShowsTheTerminal(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.backend.show("$ claude\nzsh: command not found: claude")
	g.do(startTap(1, "claude", topicOfShell))
	started := g.bot.lastID()
	g.do(inTopic(tap(2, 123, notify.DataRead, started), topicOfShell))
	if got := g.bot.lastText(); !strings.Contains(got, "command not found") {
		t.Errorf("the bot said %q, want the screen of the terminal", got)
	}
}

// The screen of a terminal without an agent has the start buttons where a
// start may act: in the topic of a terminal on a machine replies are on
// for.
func TestTheScreenOfATerminalHasTheStartButtons(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.do(inTopic(msg(1, 123, "/read", 0), topicOfShell))
	want := notify.DataStart + "claude " + notify.DataStart + "codex --full-auto " + notify.DataRead
	if got := g.bot.buttons(); got != want {
		t.Errorf("the buttons do %q, want %q", got, want)
	}
	g.do(inTopic(tap(2, 123, notify.DataStart+"claude", g.bot.lastID()), topicOfShell))
	if got := g.backend.done(); got != ctrlCThenClaude {
		t.Errorf("a tap on one got the terminal %q, want %q", got, ctrlCThenClaude)
	}
}

// A terminal without a topic has no start button: a tap on one could not
// say which terminal it means.
func TestATerminalWithoutATopicHasNoStartButton(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.becomes("working")
	note := g.becomes("done")
	g.sees(exited())
	g.r.Bot.Threads = func(string, string) (int64, bool) { return 0, false }
	g.do(msg(1, 123, "/read", note))
	if got := g.bot.buttons(); got != notify.DataRead {
		t.Errorf("the buttons do %q, want %q only", got, notify.DataRead)
	}
}

// A start button belongs under a message about a terminal without an
// agent. What claims to be one under a message about an agent starts
// nothing.
func TestAStartTapUnderAMessageOfAnAgentTypesNothing(t *testing.T) {
	g := newRig(t)
	g.starting()
	g.becomes("working")
	note := g.becomes("done")
	g.do(inTopic(tap(1, 123, notify.DataStart+"claude", note), topicOfT7))
	g.nothingTyped("a start tap under the message of an agent")
	if g.backend.looks != 0 {
		t.Errorf("the terminal was looked at %d times, want none", g.backend.looks)
	}
}
