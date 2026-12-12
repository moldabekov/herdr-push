package reply

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/moldabekov/herdr-push/internal/cells"
	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
	"github.com/moldabekov/herdr-push/internal/watch"
	"strconv"
)

const (
	// What was chosen stands at the end of a message, not in its heading.
	chose1   = "<p>✓ You chose 1 · Yes</p>"
	fromHere = "<h3>✓ api / 1 · claude-code: answered from here</h3>"
	gone     = "<h3>◽ api / 1 · claude-code: no longer asked</h3>"
)

// The message that asked says what became of it: nobody has to look for a
// second message to know that a prompt was answered.
func TestAPromptAnsweredFromTelegramSaysWhatWasChosen(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	if text := g.bot.lastText(); !strings.HasPrefix(text, "<h3>⚠️ api / 1 · claude-code") || g.bot.buttons() != "key:1 key:2 key:esc read" {
		t.Fatalf("the notification was %q with buttons %q, want the rich layout", text, g.bot.buttons())
	}
	keysAtEdit := "the heading never changed"
	g.bot.onEdit = func() { _, keysAtEdit = g.backend.typed() }
	said := len(g.bot.texts())
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Fatalf("keys = %q", keys)
	}
	e := g.bot.edits()
	if len(e) != 1 || e[0].id != note || !strings.HasPrefix(e[0].html, fromHere) || !strings.HasSuffix(e[0].html, chose1) {
		t.Fatalf("edits = %+v, want the prompt to say at its end what was chosen", e)
	}
	if !strings.Contains(e[0].html, "<p><b>Do you want to proceed?</b></p>") || !e[0].media {
		t.Errorf("the rest of the message must stay, picture and all: %+v", e[0])
	}
	if strings.Contains(e[0].html, "Tap a choice") {
		t.Errorf("an answered prompt still says how to answer it: %s", e[0].html)
	}
	if keysAtEdit != "t7: 1" {
		t.Errorf("when the heading changed the keys pressed were %q: it must not say so before the key is pressed", keysAtEdit)
	}
	if now := len(g.bot.texts()); now != said {
		t.Errorf("%d more messages were sent; the changed heading is the confirmation", now-said)
	}
	if a := g.bot.answers(); len(a) != 1 || a[0] != "Pressed 1" {
		t.Errorf("the tap was answered %q", a)
	}
	// What a message says became of it is said once.
	g.do(tap(2, 123, "key:2", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q after a second tap on an answered message", keys)
	}
	if e := g.bot.edits(); len(e) != 1 {
		t.Errorf("the heading was changed again: %+v", e)
	}
}

func TestEscSaysEsc(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:esc", note))
	if e := g.bot.edits(); len(e) != 1 || !strings.HasPrefix(e[0].html, fromHere) || !strings.HasSuffix(e[0].html, "<p>✓ You pressed Esc</p>") {
		t.Errorf("edits = %+v", e)
	}
}

// A message in the plain layout has no heading to change, so the tap is
// confirmed by a message, as before.
func TestAPlainPromptStillGetsItsPressedMessage(t *testing.T) {
	g := newRichRig(t)
	g.bot.noRich = true
	note := g.asks(askLs)
	if text := g.bot.lastText(); !strings.HasPrefix(text, "<b>⚠️ api / 1 · claude-code") || g.bot.buttons() != "key:1 key:2 key:esc read" {
		t.Fatalf("the notification was %q with buttons %q, want the plain layout", text, g.bot.buttons())
	}
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q", keys)
	}
	if text := g.bot.lastText(); text != "⌨️ Pressed 1 · Yes in api / 1 · claude-code" {
		t.Errorf("the bot said %q", text)
	}
	if e := g.bot.edits(); len(e) != 0 {
		t.Errorf("a plain message was edited: %+v", e)
	}
}

func TestAHeadingThatCannotBeChangedFallsBackToThePressedMessage(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.bot.failEdit = true
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q", keys)
	}
	if text := g.bot.lastText(); text != "⌨️ Pressed 1 · Yes in api / 1 · claude-code" {
		t.Errorf("the bot said %q, want the confirmation the heading could not give", text)
	}
	if !strings.Contains(g.log(), "can't be edited") {
		t.Errorf("the failure was not logged: %q", g.log())
	}
}

func TestATypedChoiceMarksThePromptAndKeepsItsConfirmation(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.do(msg(1, 123, "1", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Fatalf("keys = %q", keys)
	}
	if e := g.bot.edits(); len(e) != 1 || e[0].id != note || !strings.HasPrefix(e[0].html, fromHere) || !strings.HasSuffix(e[0].html, chose1) {
		t.Errorf("edits = %+v", e)
	}
	if text := g.bot.lastText(); text != "⌨️ Pressed 1 · Yes in api / 1 · claude-code" {
		t.Errorf("a typed reply is answered where it was typed; the bot said %q", text)
	}
}

func TestKeysAndTypedTextMarkThePromptAnsweredFromHere(t *testing.T) {
	for _, reply := range []string{"/keys down enter", "/type use staging"} {
		g := newRichRig(t)
		note := g.asks(askLs)
		g.do(msg(1, 123, reply, note))
		if sends, keys := g.backend.typed(); sends+keys == "" {
			t.Fatalf("%q reached nothing", reply)
		}
		if e := g.bot.edits(); len(e) != 1 || e[0].id != note || !strings.HasPrefix(e[0].html, fromHere) {
			t.Errorf("after %q: edits = %+v", reply, e)
		}
	}
}

func TestKeysForAnAgentThatDoesNotWaitMarkNothing(t *testing.T) {
	g := newRichRig(t)
	g.becomes("working") // an agent seen for the first time is no news
	note := g.becomes("done")
	g.do(msg(1, 123, "/keys esc", note), msg(2, 123, "go on", note))
	if sends, keys := g.backend.typed(); sends != "t7: go on" || keys != "t7: esc" {
		t.Fatalf("sends %q, keys %q", sends, keys)
	}
	if e := g.bot.edits(); len(e) != 0 {
		t.Errorf("a message that asked nothing was marked answered: %+v", e)
	}
}

// A prompt answered at the keyboard must not stay in the chat looking open.
func TestAPromptAnsweredAtTheDeskIsMarkedNoLongerAsked(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.becomes("working")
	g.r.bg.Wait()
	if d := g.bot.dropped(); len(d) != 1 || d[0] != note {
		t.Errorf("buttons were dropped from %v, want from the prompt's message", d)
	}
	e := g.bot.edits()
	if len(e) != 1 || e[0].id != note || !strings.HasPrefix(e[0].html, gone) || !strings.Contains(e[0].html, "<p><b>Do you want to proceed?</b></p>") {
		t.Fatalf("edits = %+v", e)
	}
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Errorf("a tap on a prompt that is no longer asked pressed %q", keys)
	}
	if e := g.bot.edits(); len(e) != 1 {
		t.Errorf("the heading was changed again: %+v", e)
	}
}

// Being told of a change only ever takes the right to answer away.
func TestAChangeNeverMakesAMessageAnswerable(t *testing.T) {
	g := newRichRig(t)
	first := g.asks(askLs)
	g.becomes("working")
	second := g.asks(askRm)
	g.r.bg.Wait()
	marked := len(g.bot.edits()) // the first prompt, when the agent went on
	a, rev, _ := g.w.Agent("core/t7")
	g.r.Changed(a, rev)   // told again of the status the newest message was made for
	g.r.Changed(a, rev-1) // and, late, of an earlier one
	g.r.bg.Wait()
	if e := g.bot.edits(); len(e) != marked {
		t.Fatalf("a prompt that is still asked was marked: %+v", e)
	}
	g.do(tap(1, 123, "key:1", second), tap(2, 123, "key:1", second))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Fatalf("keys = %q, want the newest message to answer once", keys)
	}
	g.do(tap(3, 123, "key:1", first))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q: the message of an earlier prompt pressed a key", keys)
	}

	// A change the watcher never recorded costs a message its right at
	// most; the person is shown the prompt again.
	g = newRichRig(t)
	note := g.asks(askLs)
	a, rev, _ = g.w.Agent("core/t7")
	g.r.Changed(a, rev+1)
	g.r.bg.Wait()
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Errorf("keys = %q from a message that was told its prompt is gone", keys)
	}
}

// The press itself makes the agent go on, and the watcher may hear of that
// before the answer is confirmed. The message was answered, not abandoned.
func TestAChangeDuringAnAnswerDoesNotOverwriteWhatWasChosen(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.backend.onKeys = func() { g.becomes("working") }
	g.do(tap(1, 123, "key:1", note))
	g.r.bg.Wait()
	if e := g.bot.edits(); len(e) != 1 || e[0].id != note || !strings.HasPrefix(e[0].html, fromHere) || !strings.HasSuffix(e[0].html, chose1) {
		t.Errorf("edits = %+v, want only what was chosen", e)
	}
}

// A notification can go out after its agent has moved on: sending takes
// time. Nothing will tell of that change again, so it is marked on arrival.
func TestAPromptDeliveredAfterTheAgentMovedOnIsMarkedAtOnce(t *testing.T) {
	g := newRichRig(t)
	g.backend.show(askLs)
	a := t7("blocked")
	g.w.Observe(a, false)
	_, rev, _ := g.w.Agent(a.Key())
	g.becomes("working")
	g.w.Notify(context.Background(), g.backend, a, "blocked", rev) // the notification, late
	g.r.bg.Wait()
	note := g.bot.lastID()
	if e := g.bot.edits(); len(e) != 1 || e[0].id != note || !strings.HasPrefix(e[0].html, gone) {
		t.Fatalf("edits = %+v", e)
	}
	if d := g.bot.dropped(); len(d) != 1 || d[0] != note {
		t.Errorf("buttons were dropped from %v", d)
	}
}

func TestReadShowsTheRichLayout(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.loseStream() // the notification answers nothing now
	reads := g.backend.reads
	g.do(msg(1, 123, "/read", note))
	fresh := g.bot.lastID()
	text := g.bot.lastText()
	if fresh == note || !strings.HasPrefix(text, "<h3>⚠️ api / 1 · claude-code") || !strings.Contains(text, `<img src="tg://photo?id=screen"/>`) {
		t.Fatalf("Read sent %q", text)
	}
	if g.bot.buttons() != "key:1 key:2 key:esc read" || g.bot.last()[filesSent] != float64(1) {
		t.Errorf("buttons %q, files %v; want the choices and the picture", g.bot.buttons(), g.bot.last()[filesSent])
	}
	if g.backend.reads != reads+1 {
		t.Errorf("the screen was read %d times for one message", g.backend.reads-reads)
	}
	g.do(tap(2, 123, "key:1", fresh), tap(3, 123, "key:1", fresh))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want the message Read sent to answer once", keys)
	}
	// Two headings changed: the notification's, when Read took its place,
	// and the new message's, when it was answered.
	if h := headings(g); len(g.bot.edits()) != 2 || h[note] != seeNewer || h[fresh] != fromHere || !strings.HasSuffix(lastEdit(g, fresh), chose1) {
		t.Errorf("headings = %+v after %d edits", h, len(g.bot.edits()))
	}
}

// It has no button that presses a key: only Input, which asks for text.
func TestReadOfAnAgentThatDoesNotWaitShowsItsScreenWithoutChoices(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.becomes("working")
	g.backend.show("Compiling <main>...")
	g.do(msg(1, 123, "/read", note))
	text := g.bot.lastText()
	if !strings.HasPrefix(text, "<h3>👀 api / 1 · claude-code</h3>") || !strings.Contains(text, "<details open>") {
		t.Errorf("Read sent %q", text)
	}
	if g.bot.buttons() != inputAndRead || g.bot.last()[filesSent] != float64(1) {
		t.Errorf("buttons %q, files %v; want a picture, Input and Read", g.bot.buttons(), g.bot.last()[filesSent])
	}
}

// The line under a look says a reply reaches the agent, so it must.
func TestALookCanBeRepliedToAndNeverAnswersAPrompt(t *testing.T) {
	for _, rig := range []func(*testing.T) *rig{newRig, newRichRig} {
		g := rig(t)
		g.becomes("working") // an agent seen for the first time is no news
		note := g.becomes("done")
		g.backend.show("All tests pass.")
		g.do(msg(1, 123, "/read", note))
		look := g.bot.lastID()
		if look == note || g.bot.buttons() != inputAndRead {
			t.Fatalf("Read sent no message of its own, or one with buttons %q", g.bot.buttons())
		}
		g.do(msg(2, 123, "go on", look))
		if sends, _ := g.backend.typed(); sends != "t7: go on" {
			t.Fatalf("sends = %q, want the reply to a look to reach its agent", sends)
		}
		g.asks(askRm)
		g.do(msg(3, 123, "1", look), msg(4, 123, "/keys 1", look), msg(5, 123, "/type yes", look), tap(6, 123, "key:1", look))
		if sends, keys := g.backend.typed(); sends != "t7: go on" || keys != "" {
			t.Errorf("a look reached a prompt it never showed: sends %q, keys %q", sends, keys)
		}
	}
}

// What an answer is checked against must be what its message showed. The
// message is made from a longer read than the check does, and both must
// come to the same prompt.
func TestTheScreenAnAnswerIsCheckedAgainstIsTheOneItsMessageShowed(t *testing.T) {
	var history []string
	for i := 1; i <= 150; i++ {
		history = append(history, fmt.Sprintf("line %d", i))
	}
	history[20] = "Which one?\n❯ 1. An old choice\n  2. Another"
	screen := strings.Join(history, "\n") + "\n" + askLs
	g := newRichRig(t)
	note := g.asks(screen)
	if got := g.backend.asked; len(got) != 1 || got[0] != notify.FullLines {
		t.Fatalf("the notification read %v lines, want one read of %d", got, notify.FullLines)
	}
	g.r.mu.Lock()
	armed := g.r.live["core/t7"].prompt
	g.r.mu.Unlock()
	checked := notify.ReadPrompt(herdr.Tail(screen, notify.PromptLines(g.r.ScreenLines)))
	if len(armed.Options) != 2 || !armed.Same(checked) {
		t.Fatalf("the message showed %+v and an answer is checked against %+v", armed, checked)
	}
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q", keys)
	}
	if got := g.backend.asked; len(got) != 2 || got[1] != notify.PromptLines(g.r.ScreenLines) {
		t.Errorf("reads asked for %v lines", got)
	}
	// And the same for the message Read sends.
	g = newRichRig(t)
	note = g.asks(screen)
	g.loseStream()
	g.do(msg(1, 123, "/read", note))
	g.r.mu.Lock()
	armed = g.r.live["core/t7"].prompt
	g.r.mu.Unlock()
	if !armed.Same(checked) {
		t.Errorf("the message Read sent showed %+v and an answer is checked against %+v", armed, checked)
	}
}

// A menu can be taller than what is read for a prompt. Whatever is read of
// it then, the message and the check must read the same, or the message
// could never answer.
func TestATallMenuIsReadTheSameForItsMessageAndForTheCheck(t *testing.T) {
	var lines []string
	for i := 1; i <= 100; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	lines = append(lines, "Which one?", "❯ 1. Choice 1")
	for i := 2; i <= 9; i++ {
		lines = append(lines, "     what the choice above means", "     in three lines", "     of text", fmt.Sprintf("  %d. Choice %d", i, i))
	}
	screen := strings.Join(lines, "\n")
	checked := notify.ReadPrompt(herdr.Tail(screen, notify.PromptLines(8)))
	if whole := notify.ReadPrompt(screen); readAlike(whole, checked) {
		t.Fatal("this screen must read differently whole than by its end, or the test proves nothing")
	}
	g := newRichRig(t)
	note := g.asks(screen)
	g.r.mu.Lock()
	armed := g.r.live["core/t7"].prompt
	g.r.mu.Unlock()
	if !readAlike(armed, checked) {
		t.Errorf("the notification showed %+v and an answer is checked against %+v", armed, checked)
	}
	g.loseStream()
	g.do(msg(1, 123, "/read", note))
	g.r.mu.Lock()
	armed = g.r.live["core/t7"].prompt
	g.r.mu.Unlock()
	if !readAlike(armed, checked) {
		t.Errorf("the message Read sent showed %+v and an answer is checked against %+v", armed, checked)
	}
	// So it answers: with /keys, as nothing of the menu became a button.
	g.do(msg(2, 123, "/keys 3", g.bot.lastID()))
	if _, keys := g.backend.typed(); keys != "t7: 3" {
		t.Errorf("keys = %q, want the message Read sent to answer", keys)
	}
}

// readAlike reports whether two readings of a screen found the same prompt,
// or both found none.
func readAlike(a, b notify.Prompt) bool {
	return len(a.Options) == 0 && len(b.Options) == 0 || a.Same(b)
}

// A screen read while the agent went on is not what the agent asks now. It
// is shown as what it was, without a way to answer.
func TestAScreenReadWhileTheAgentMovedOnIsNotOfferedAsItsPrompt(t *testing.T) {
	for _, rig := range []func(*testing.T) *rig{newRig, newRichRig} {
		g := rig(t)
		note := g.asks(askLs)
		g.backend.mu.Lock()
		g.backend.onRead = func() { g.becomes("working") }
		g.backend.mu.Unlock()
		g.do(msg(1, 123, "/read", note))
		if text := g.bot.lastText(); !strings.Contains(text, "It changed while this was read") || !strings.Contains(text, "ls -la") || g.bot.buttons() != "" {
			t.Errorf("Read sent %q with buttons %q", text, g.bot.buttons())
		}
		g.do(msg(2, 123, "/keys 1", g.bot.lastID()))
		if _, keys := g.backend.typed(); keys != "" {
			t.Errorf("keys = %q from a message that showed what was asked before", keys)
		}
	}
}

func TestAHeadingIsChangedOnce(t *testing.T) {
	g := newRichRig(t)
	g.r.remember(1, "core/t7", rich{sent: notify.Sent{ID: "1", Body: "<p>x</p>"}, about: "api / 1 · claude"})
	first := g.r.settle(context.Background(), 1, markAnswered, answeredHere)
	second := g.r.settle(context.Background(), 1, markGone, goneNow)
	e := g.bot.edits()
	if !first || second || len(e) != 1 || e[0].html != "<h3>✓ api / 1 · claude: answered from here</h3><p>x</p>" {
		t.Errorf("first %v, second %v, edits %+v", first, second, e)
	}
}

func TestWhatIsKeptOfAMessageIsForgottenWithIt(t *testing.T) {
	g := newRichRig(t)
	g.r.remember(1, "core/t7", rich{sent: notify.Sent{ID: "1", Body: "<p>x</p>"}, about: "api / 1 · claude"})
	for i := int64(2); i <= keepTargets+1; i++ {
		g.r.Remember(i, "core/t7")
	}
	if g.r.settle(context.Background(), 1, markAnswered, "answered from here") {
		t.Error("a message that was forgotten had its heading changed")
	}
	g.r.mu.Lock()
	defer g.r.mu.Unlock()
	if len(g.r.kept) != 0 || len(g.r.targets) != keepTargets {
		t.Errorf("%d kept, %d targets", len(g.r.kept), len(g.r.targets))
	}
}

// With screens off Read says so, whatever the agent does.
func TestWithScreensOffReadShowsNoScreenOfAnyAgent(t *testing.T) {
	for _, rig := range []func(*testing.T) *rig{newRig, newRichRig} {
		g := rig(t)
		g.w.ScreenLines, g.r.ScreenLines = 0, 0
		g.becomes("working") // an agent seen for the first time is no news
		note := g.becomes("done")
		g.do(msg(1, 123, "/read", note))
		if text := g.bot.lastText(); text != screensOff || g.backend.reads != 0 {
			t.Errorf("Read sent %q after %d reads", text, g.backend.reads)
		}
		other := herdr.Agent{Source: "core", Address: "vps/t9", App: "codex", State: "blocked"}
		theirs := g.sees(other)
		g.do(msg(2, 123, "/read", theirs))
		if text := g.bot.lastText(); !strings.HasPrefix(text, screensOff+"\n") || !strings.Contains(text, "Replies are off for vps") || g.bot.buttons() != "" {
			t.Errorf("Read of an agent that may not be answered sent %q with buttons %q", text, g.bot.buttons())
		}
	}
}

// beside puts a panel at the right of a screen: a border in cell col, and
// what says after it on every line.
func beside(screen string, col int, says string) string {
	var out []string
	for _, line := range strings.Split(screen, "\n") {
		out = append(out, line+strings.Repeat(" ", col-cells.Width(line))+"│ "+says)
	}
	return strings.Join(out, "\n")
}

const askBeside = "Bash command\n  ls -la\n\nDo you want to proceed?\n❯ 1. Yes\n  2. No\n\nEsc to cancel"

// Claude Code can show a panel at the right of a prompt, and what it shows
// changes while the prompt waits. The panel is not what is asked: buttons
// are named without it, and an answer is checked without it.
func TestAPromptBesideAPanelIsAnsweredAlthoughThePanelChanged(t *testing.T) {
	for name, newRig := range map[string]func(*testing.T) *rig{"rich": newRichRig, "plain": newRig} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			g.becomes("working")
			var history []string
			for i := 1; i <= 60; i++ {
				history = append(history, fmt.Sprintf("line %d", i))
			}
			above := strings.Join(history, "\n") + "\n"
			note := g.asks(above + beside(askBeside, 40, "a diff, part one"))
			if got := g.bot.buttons(); got != "key:1 key:2 key:esc read" {
				t.Fatalf("buttons = %q", got)
			}
			g.backend.show(above + beside(askBeside, 40, "a diff, part two"))
			g.do(tap(1, 123, "key:1", note))
			if _, keys := g.backend.typed(); keys != "t7: 1" {
				t.Fatalf("keys = %q, want the answer to reach the prompt: only the panel changed\n%s", keys, g.log())
			}
		})
	}
}

// The check is as strict as before: when what is asked changed, the panel
// does not hide it.
func TestAPromptBesideAPanelThatChangedItselfIsNotAnswered(t *testing.T) {
	g := newRichRig(t)
	g.becomes("working")
	note := g.asks(beside(askBeside, 40, "a diff"))
	g.backend.show(beside(strings.Replace(askBeside, "ls -la", "rm -rf ~", 1), 40, "a diff"))
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Fatalf("keys = %q, want nothing pressed: the command is another now", keys)
	}
}

// The message Read sends is read the same way: without the panel.
func TestReadOfAPromptBesideAPanelIsAnsweredAlthoughThePanelChanged(t *testing.T) {
	g := newRichRig(t)
	g.becomes("working")
	first := g.asks(beside(askBeside, 40, "a diff, part one"))
	g.backend.show(beside(askBeside, 40, "a diff, part two"))
	g.do(msg(1, 123, "/read", first))
	again := g.bot.lastID()
	if again == first || g.bot.buttons() != "key:1 key:2 key:esc read" {
		t.Fatalf("Read sent message %d with buttons %q", again, g.bot.buttons())
	}
	if text := g.bot.lastText(); strings.Contains(text, "a diff") {
		t.Errorf("the message shows the panel as what is asked: %s", text)
	}
	g.backend.show(beside(askBeside, 40, "a diff, part three"))
	g.do(tap(2, 123, "key:2", again))
	if _, keys := g.backend.typed(); keys != "t7: 2" {
		t.Fatalf("keys = %q, want the answer to reach the prompt: only the panel changed\n%s", keys, g.log())
	}
}

const (
	seeNewer = "<h3>◽ api / 1 · claude-code: see the newer message</h3>"
	notYet   = "<h3>◽ api / 1 · claude-code: not answered from here · reply /read</h3>"
)

// headings returns the heading each message was last changed to.
func headings(g *rig) map[int64]string {
	out := map[int64]string{}
	for _, e := range g.bot.edits() {
		h, _, _ := strings.Cut(e.html, "</h3>")
		out[e.id] = h + "</h3>"
	}
	return out
}

// Read sends a new message for the same prompt. The older one can answer
// nothing from then on, and must not look as if it could.
func TestThePromptThatReadReplacesSaysWhereToLook(t *testing.T) {
	g := newRichRig(t)
	first := g.asks(askLs)
	g.do(msg(1, 123, "/read", first))
	again := g.bot.lastID()
	if again == first {
		t.Fatal("Read sent no message")
	}
	if got := headings(g)[first]; got != seeNewer {
		t.Errorf("the older message is headed %q, want %q", got, seeNewer)
	}
	if !slices.Contains(g.bot.dropped(), first) {
		t.Errorf("the older message kept its buttons: dropped %v", g.bot.dropped())
	}
	if _, changed := headings(g)[again]; changed {
		t.Error("the new message was changed too")
	}
	g.do(tap(2, 123, "key:1", again))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want the new message to answer", keys)
	}
}

// A second Read does not take the right from the message of the first by
// mistake: that one is replaced in turn, and only the last answers.
func TestEveryReadReplacesTheOneBefore(t *testing.T) {
	g := newRichRig(t)
	first := g.asks(askLs)
	g.do(msg(1, 123, "/read", first))
	second := g.bot.lastID()
	g.do(msg(2, 123, "/read", second))
	third := g.bot.lastID()
	h := headings(g)
	if h[first] != seeNewer || h[second] != seeNewer || h[third] != "" {
		t.Errorf("headings = %q, %q, %q", h[first], h[second], h[third])
	}
}

// A press that failed may have arrived all the same. The message has lost
// its buttons, so it says what to do, and does not say nothing was pressed.
func TestAMessageWhoseAnswerFailedSaysWhatToDo(t *testing.T) {
	cases := map[string]func(g *rig, note int64){
		"a tap":     func(g *rig, note int64) { g.do(tap(1, 123, "key:1", note)) },
		"a typed 1": func(g *rig, note int64) { g.do(msg(1, 123, "1", note)) },
		"/keys":     func(g *rig, note int64) { g.do(msg(1, 123, "/keys 1", note)) },
		"/type":     func(g *rig, note int64) { g.do(msg(1, 123, "/type yes please", note)) },
		"a failed read": func(g *rig, note int64) {
			g.backend.mu.Lock()
			g.backend.readErr = errors.New("hc read: timed out")
			g.backend.mu.Unlock()
			g.do(tap(1, 123, "key:1", note))
		},
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			g := newRichRig(t)
			note := g.asks(askLs)
			g.backend.keysErr = errors.New("hc keys: timed out")
			g.backend.sendErr = errors.New("hc send: timed out")
			answer(g, note)
			if got := headings(g)[note]; got != notYet {
				t.Errorf("the message is headed %q, want %q", got, notYet)
			}
		})
	}
}

// A tap on a prompt that is not what the agent asks any more: the message
// says so, and the current prompt comes in a new one.
func TestAPromptThatChangedUnderATapSaysItIsNoLongerAsked(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.backend.show(askRm) // the same revision, another prompt: the screen is what tells
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Fatalf("keys = %q", keys)
	}
	if got := headings(g)[note]; got != gone {
		t.Errorf("the message is headed %q, want %q", got, gone)
	}
	if g.bot.lastID() == note || g.bot.buttons() != "key:1 key:2 key:esc read" {
		t.Errorf("the current prompt was not shown in a new message: buttons %q", g.bot.buttons())
	}
}

// A reply to a message that never asked anything changes no heading: a
// finished turn was not "no longer asked".
func TestAReplyToAFinishedTurnWhileTheAgentAsksLeavesItsHeading(t *testing.T) {
	g := newRichRig(t)
	g.becomes("working")
	done := g.becomes("done")
	g.asks(askLs)
	g.do(msg(1, 123, "1", done))
	if got, changed := headings(g)[done]; changed {
		t.Errorf("the finished turn is headed %q now", got)
	}
}

// A notification for a newer prompt can arrive while Read is at work. Its
// message is the one that answers; the message Read sends then must not
// take its buttons.
func TestReadDoesNotRetireTheMessageOfANewerPrompt(t *testing.T) {
	g := newRichRig(t)
	first := g.asks(askLs)
	const newer = 999
	g.backend.onRead = func() {
		_, rev, _ := g.w.Agent("core/t7")
		g.r.arm("core/t7", view{message: newer, rev: rev + 1, prompt: notify.ReadPrompt(askRm)})
	}
	g.do(msg(1, 123, "/read", first))
	if slices.Contains(g.bot.dropped(), newer) {
		t.Errorf("the newer prompt's message lost its buttons: dropped %v", g.bot.dropped())
	}
	if got := g.r.armed("core/t7"); got != newer {
		t.Errorf("message %d answers now, want the newer prompt's %d", got, newer)
	}
}

const askWide = "Bash command\n  echo 完了しました ✅ 漢字漢字漢字\n\nDo you want to proceed?\n❯ 1. はい、実行します 👍\n  2. いいえ\n\nEsc to cancel"

// Wide characters in what is asked move the panel's border in the text of
// their lines. The prompt is still read without the panel.
func TestAPromptOfWideTextBesideAPanelIsAnswered(t *testing.T) {
	g := newRichRig(t)
	g.becomes("working")
	note := g.asks(beside(askWide, 40, "a diff, part one"))
	if got := g.bot.buttons(); got != "key:1 key:2 key:esc read" {
		t.Fatalf("buttons = %q", got)
	}
	g.backend.show(beside(askWide, 40, "a diff, part two"))
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Fatalf("keys = %q, want the answer to reach the prompt: only the panel changed\n%s", keys, g.log())
	}
}

func TestAPromptOfWideTextBesideAPanelThatChangedItselfIsNotAnswered(t *testing.T) {
	g := newRichRig(t)
	g.becomes("working")
	note := g.asks(beside(askWide, 40, "a diff"))
	g.backend.show(beside(strings.Replace(askWide, "echo", "rm -rf", 1), 40, "a diff"))
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Fatalf("keys = %q, want nothing pressed: the command is another now", keys)
	}
}

// A key press that failed may have arrived all the same: hc reported the
// failure, not what the terminal got. So the person is not told that
// nothing was pressed. When the screen could not even be checked, nothing
// was tried, and that is said.
func TestAFailedPressIsNotSaidToHavePressedNothing(t *testing.T) {
	said := func(g *rig) string { return strings.Join(append(g.bot.answers(), g.bot.lastText()), " | ") }
	t.Run("a tap", func(t *testing.T) {
		g := newRichRig(t)
		note := g.asks(askLs)
		g.backend.keysErr = errors.New("hc keys: timed out")
		g.do(tap(1, 123, "key:1", note))
		if got := said(g); !strings.Contains(got, "Couldn't press it: hc keys: timed out") || strings.Contains(got, "Nothing was pressed") {
			t.Errorf("the person was told %q", got)
		}
	})
	t.Run("a typed choice", func(t *testing.T) {
		g := newRichRig(t)
		note := g.asks(askLs)
		g.backend.keysErr = errors.New("hc keys: timed out")
		g.do(msg(1, 123, "1", note))
		if got := said(g); !strings.Contains(got, "Couldn't press it: hc keys: timed out") || strings.Contains(got, "Nothing was pressed") {
			t.Errorf("the person was told %q", got)
		}
	})
	t.Run("a screen that could not be checked", func(t *testing.T) {
		g := newRichRig(t)
		note := g.asks(askLs)
		g.backend.mu.Lock()
		g.backend.readErr = errors.New("hc read: timed out")
		g.backend.mu.Unlock()
		g.do(tap(1, 123, "key:1", note))
		if got := said(g); !strings.Contains(got, "Nothing was pressed: couldn't check its screen") {
			t.Errorf("the person was told %q", got)
		}
		if _, keys := g.backend.typed(); keys != "" {
			t.Errorf("keys = %q", keys)
		}
	})
}

// finished is how a message is headed that shows a finished turn.
const finished = "<h3>✅ api / 1 · claude-code is done</h3>"

// lastEdit returns what a message was last changed to.
func lastEdit(g *rig, id int64) string {
	out := ""
	for _, e := range g.bot.edits() {
		if e.id == id {
			out = e.html
		}
	}
	return out
}

// The message that asked becomes the finished turn when nothing came after
// it. What was tapped on it stood in its heading, and goes to its end.
func TestATapIsToldWithTheFinishedTurn(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:1", note))
	g.becomes("working")
	if id := g.becomes("done"); id != note {
		t.Fatalf("the finished turn came as message %d, want it in message %d", id, note)
	}
	html := lastEdit(g, note)
	if !strings.HasPrefix(html, finished) || strings.Count(html, chose1) != 1 {
		t.Errorf("the message ends up as\n%s", html)
	}
}

func TestEscIsToldWithTheFinishedTurn(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:esc", note))
	g.becomes("working")
	g.becomes("done")
	if html := lastEdit(g, note); !strings.Contains(html, "<p>✓ You pressed Esc</p>") {
		t.Errorf("the message ends up as\n%s", html)
	}
}

// A message that became a finished turn is still about its agent.
func TestAReplyToAMessageThatBecameAFinishedTurnReachesItsAgent(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:1", note))
	g.becomes("working")
	g.becomes("done")
	g.do(msg(600, 123, "run the tests too", note))
	if sends, _ := g.backend.typed(); !strings.Contains(sends, "run the tests too") {
		t.Errorf("typed %q; the bot said %q", sends, g.bot.lastText())
	}
}

// One message may become a finished turn again and again. It is one of the
// messages that are remembered, however often it was changed.
func TestAMessageThatIsChangedOftenStaysKnown(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	again := watch.Delivery{
		Notifier: g.r.Bot, Agent: t7("done"), Message: notify.Message{Event: "done"},
		Sent: notify.Sent{ID: strconv.FormatInt(note, 10), Body: "<p>done</p>"},
	}
	for range keepTargets + 1 {
		g.r.Delivered(again)
	}
	if _, ok := g.r.target(note); !ok {
		t.Error("the message is no longer known, so a reply to it reaches nobody")
	}
}

// Something came after the agent's message that the bot did not answer: a
// picture, say. The finished turn must not be written in above it.
func TestAfterAMessageOfThePersonAFinishedTurnComesNew(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:1", note))
	g.do(msg(600, 123, "", 0))
	g.becomes("working")
	if id := g.becomes("done"); id == note || strings.HasPrefix(lastEdit(g, note), finished) {
		t.Errorf("the finished turn was written into message %d, above what came after it", note)
	}
}

// The bot's messages are numbered across all its chats. What someone writes
// to it elsewhere is not in this chat, and nobody here has seen it.
func TestAMessageInAnotherChatDoesNotCount(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:1", note))
	g.do(msg(600, 999, "hello", 0))
	g.becomes("working")
	if id := g.becomes("done"); id != note {
		t.Errorf("the finished turn came as message %d, want it in message %d", id, note)
	}
}

// The person answered at the terminal, so the message is told to be no
// longer asked, by a change that nobody waits for. However late that one
// is, the finished turn is what the message shows in the end.
func TestALateHeadingDoesNotHideAFinishedTurn(t *testing.T) {
	for range 20 {
		g := newRichRig(t)
		note := g.asks(askLs)
		g.becomes("working")
		g.becomes("done")
		g.r.bg.Wait()
		if html := lastEdit(g, note); !strings.HasPrefix(html, finished) {
			t.Fatalf("the message ends up as\n%s", html)
		}
	}
}

// A message that became a finished turn shows no prompt any more. When the
// agent asks again, even the very same thing, nothing that is done to that
// message answers it: the new prompt has a message of its own.
func TestAMessageThatBecameAFinishedTurnAnswersNothing(t *testing.T) {
	cases := map[string]func(g *rig, note int64){
		"a late tap": func(g *rig, note int64) { g.do(tap(700, 123, "key:1", note)) },
		"a typed 1":  func(g *rig, note int64) { g.do(msg(700, 123, "1", note)) },
		"/keys":      func(g *rig, note int64) { g.do(msg(700, 123, "/keys 1", note)) },
		"/type":      func(g *rig, note int64) { g.do(msg(700, 123, "/type yes", note)) },
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			g := newRichRig(t)
			note := g.asks(askLs)
			g.do(tap(1, 123, "key:1", note))
			g.becomes("working")
			if id := g.becomes("done"); id != note {
				t.Fatalf("the finished turn came as message %d, want it in message %d", id, note)
			}
			if next := g.asks(askLs); next == note {
				t.Fatal("the new prompt has no message of its own")
			}
			sends, keys := g.backend.typed()
			answer(g, note)
			if s, k := g.backend.typed(); s != sends || k != keys {
				t.Errorf("it reached the agent: sends %q, keys %q", s, k)
			}
			if html := lastEdit(g, note); !strings.HasPrefix(html, finished) {
				t.Errorf("the finished turn is headed otherwise now:\n%s", html)
			}
		})
	}
}

// What was chosen is said once, under what was asked: the heading only
// says that the prompt was answered, and nothing is said of how to answer.
func TestAChoiceStandsUnderWhatWasAskedAndNotInTheHeading(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:1", note))
	html := lastEdit(g, note)
	heading, body, _ := strings.Cut(html, "</h3>")
	if strings.Contains(heading, "chose") || strings.Contains(heading, "Yes") {
		t.Errorf("the heading says what was chosen: %s", heading)
	}
	if strings.Count(body, chose1) != 1 || !strings.HasSuffix(body, "<b>Do you want to proceed?</b></p>"+chose1) || strings.Contains(body, "<footer>") {
		t.Errorf("under the heading the message reads\n%s", body)
	}
}

// The agent finishes the moment the key goes down, before the tap is done
// with. The finished turn is written into the message first, and it has to
// say what was chosen all the same. Nothing is sent on top to say it again.
func TestAnAgentThatFinishesAtOnceStillShowsWhatWasChosen(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.backend.onKeys = func() {
		g.becomes("working")
		g.becomes("done")
	}
	g.do(tap(1, 123, "key:1", note))
	if html := lastEdit(g, note); !strings.HasPrefix(html, finished) || strings.Count(html, chose1) != 1 {
		t.Errorf("the message ends up as\n%s", html)
	}
	if id := g.bot.lastID(); id != note {
		t.Errorf("a message was sent on top: %q", g.bot.lastText())
	}
	if strings.Contains(g.log(), "finished turn by now") {
		t.Errorf("a heading that came too late is no failure to report: %s", g.log())
	}
}

// The key could not be pressed, and the person answers at the terminal, with
// whatever choice. The finished turn must not say what was tapped here.
func TestAChoiceThatCouldNotBePressedIsNotToldWithTheFinishedTurn(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.backend.keysErr = errors.New("hc keys: timed out")
	g.do(tap(1, 123, "key:1", note))
	g.becomes("working")
	g.becomes("done")
	if html := lastEdit(g, note); !strings.HasPrefix(html, finished) || strings.Contains(html, "You chose") {
		t.Errorf("the message ends up as\n%s", html)
	}
}

// A message has one name for its agent. The heading that later says what
// became of it uses that name, also when an agent that reads alike has
// appeared meanwhile.
func TestAHeadingKeepsTheNameItsMessageWasSentWith(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	g.sees(t8("working"))
	g.do(tap(1, 123, "key:1", note))
	if h := headings(g); h[note] != fromHere {
		t.Errorf("the heading reads %q, want %q", h[note], fromHere)
	}
	// What the bot looks at from now on has the address.
	g.becomes("working")
	g.backend.show("Compiling...")
	g.do(msg(2, 123, "/read", note))
	if text := g.bot.lastText(); !strings.HasPrefix(text, "<h3>👀 api / 1 (t7) · claude-code</h3>") {
		t.Errorf("Read sent %q, want the address now that another agent reads alike", text)
	}
}

// The name is the one in the message, not one made up when the message has
// arrived: an agent that reads alike may appear while it is on its way.
func TestAHeadingKeepsItsNameThoughATwinAppearsWhileTheMessageIsSent(t *testing.T) {
	g := newRichRig(t)
	g.bot.onRich = func() { g.w.Observe(t8("working"), true) }
	note := g.asks(askLs)
	if text := g.bot.lastText(); !strings.HasPrefix(text, "<h3>⚠️ api / 1 · claude-code") {
		t.Fatalf("the prompt reads %q, want no address: it was alone when the message was made", text)
	}
	g.do(tap(1, 123, "key:1", note))
	if h := headings(g); h[note] != fromHere {
		t.Errorf("the heading reads %q, want %q", h[note], fromHere)
	}
}

// handOver gives the bot a finished turn of t7 for a status older than the
// one the agent has now, as the watcher does when it sends one again.
func handOver(g *rig) (edits int, err error) {
	g.t.Helper()
	a, rev, ok := g.w.Agent("core/t7")
	if !ok || rev < 2 {
		g.t.Fatalf("the agent has revision %d, want one with a status before it", rev)
	}
	before := len(g.bot.edits())
	_, err = g.r.Bot.Send(context.Background(), notify.Message{
		Event: "done", Source: a.Source, Address: a.Address, App: a.App, Where: a.Where,
		Screen: "All tests pass.", Full: "All tests pass.", Alone: true, Rev: rev - 1,
	})
	return len(g.bot.edits()) - before, err
}

// The watcher says with every notification which status it tells. So a
// finished turn of before a prompt, sent again late, leaves that prompt as
// it is.
func TestAnOldFinishedTurnLeavesAPromptOfTheWatcherAsItIs(t *testing.T) {
	g := newRichRig(t)
	g.becomes("working") // so that the prompt is not the first status of the agent
	note := g.asks(askLs)
	edits, err := handOver(g)
	if !errors.Is(err, notify.ErrOutdated) || edits != 0 {
		t.Fatalf("err %v and %d changes, want ErrOutdated and none", err, edits)
	}
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want the prompt to answer still", keys)
	}
}

// Read sends a prompt of its own, and that message is the one that answers
// from then on. It says which status it shows too.
func TestAnOldFinishedTurnLeavesAPromptThatReadSentAsItIs(t *testing.T) {
	g := newRichRig(t)
	g.becomes("working") // so that the prompt is not the first status of the agent
	note := g.asks(askLs)
	g.do(tap(1, 123, "read", note))
	fresh := g.bot.lastID()
	if fresh == note {
		t.Fatal("Read sent no message of its own")
	}
	edits, err := handOver(g)
	if !errors.Is(err, notify.ErrOutdated) || edits != 0 {
		t.Fatalf("err %v and %d changes, want ErrOutdated and none", err, edits)
	}
	g.do(tap(2, 123, "key:2", fresh))
	if _, keys := g.backend.typed(); keys != "t7: 2" {
		t.Errorf("keys = %q, want the fresh prompt to answer still", keys)
	}
}
