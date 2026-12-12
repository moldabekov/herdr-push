package topics

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
)

// The start message is the message with the start buttons. As a Starter the
// fake bot posts it as message 501 and up, and lets a start act everywhere
// but on the machine vps.

func (b *fakeBot) Starts(address string) bool { return !strings.HasPrefix(address, "vps/") }

func (b *fakeBot) PostStart(_ context.Context, thread int64) (int64, error) {
	if err := b.call("card %d", thread); err != nil {
		return 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.message == 0 {
		b.message = 500
	}
	b.message++
	return b.message, nil
}

func (b *fakeBot) DeleteMessage(_ context.Context, messageID int64) error {
	return b.call("uncard %d", messageID)
}

// offering is a rig whose keeper keeps a start message that offers claude.
func offering(t *testing.T, stored ...Topic) *rig {
	t.Helper()
	g := newRig(t, stored...)
	g.k.Starter, g.k.Offers = g.bot, "claude"
	return g
}

// withAgent is the terminal with an agent in it.
func withAgent(t herdr.Terminal, state string) herdr.Terminal {
	t.Program, t.OwnFront, t.App, t.State = "claude", false, "claude-code", state
	return t
}

// cardOf returns the start message the store holds for a terminal, and the
// commands it offers.
func (g *rig) cardOf(id string) (int64, string) {
	g.t.Helper()
	for _, topic := range g.saved() {
		if topic.ID == id {
			return topic.Card, topic.Offers
		}
	}
	g.t.Fatalf("the store holds no topic of %s", id)
	return 0, ""
}

// The topic of a terminal without an agent would be empty, with nothing to
// tap. It gets the start message once the terminal has read the same way
// for a while, and the store remembers that message.
func TestATerminalWithoutAnAgentGetsTheStartMessage(t *testing.T) {
	g := offering(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "at once", g.settle(), []string{"create api / 1 · zsh @mbp"})
	g.later(settleFor - time.Second)
	same(t, "before it has settled", g.settle(), nil)
	g.later(time.Second)
	same(t, "once it has settled", g.settle(), []string{"card 101"})
	if card, offers := g.cardOf("core/t7@1"); card != 501 || offers != "claude" {
		t.Errorf("the store holds the message %d that offers %q, want 501 and claude", card, offers)
	}
	same(t, "after that", g.allDue(), nil)
}

func TestATerminalWithAnAgentGetsNoStartMessage(t *testing.T) {
	g := offering(t)
	g.k.Seen(withAgent(tab("t7", 1, "api / 1"), "idle"))
	same(t, "asked", g.allDue(), []string{"create api / 1 · claude-code @mbp"})
	// Whatever reports a status there counts as one, named or not.
	state, app := tab("t8", 2, "api / 2"), tab("t9", 3, "api / 3")
	state.State, app.App = "working", "pi"
	g.k.Seen(state)
	g.k.Seen(app)
	same(t, "a status alone, an app alone", g.allDue(), []string{"create ⏳ api / 2 · zsh @mbp", "create api / 3 · pi @mbp"})
}

// A keeper that offers nothing, and one that was given no way to post,
// keep no start message.
func TestWithoutCommandsThereIsNoStartMessage(t *testing.T) {
	g := offering(t)
	g.k.Offers = ""
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "nothing offered", g.allDue(), []string{"create api / 1 · zsh @mbp"})
	g = newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "no way to post", g.allDue(), []string{"create api / 1 · zsh @mbp"})
}

// A start acts only on the machines replies are on for, so the terminal of
// another machine gets no buttons that could only refuse.
func TestNoStartMessageWhereAStartMayNotAct(t *testing.T) {
	g := offering(t)
	g.k.Seen(tab("vps/t3", 1, "ops / 1"))
	same(t, "asked", g.allDue(), []string{"create ops / 1 · zsh @vps"})
}

// When an agent comes up the message has done its work and goes, without
// waiting for the terminal to settle. When the agent has exited it comes
// back, below what the agent told.
func TestTheStartMessageGoesWithAnAgentAndComesBackAfterIt(t *testing.T) {
	g := offering(t)
	term := tab("t7", 1, "api / 1")
	g.k.Seen(term)
	g.allDue()
	g.later(cardApart)
	g.k.Seen(withAgent(term, "idle"))
	same(t, "the agent is up", g.settle(), []string{"uncard 501"})
	if card, offers := g.cardOf("core/t7@1"); card != 0 || offers != "" {
		t.Errorf("the store still holds the message %d that offers %q", card, offers)
	}
	g.allDue() // the rename
	g.k.Seen(term)
	g.later(settleFor - time.Second)
	if asked := g.settle(); len(asked) != 0 {
		t.Errorf("before the terminal has settled: asked %q, want nothing", asked)
	}
	if asked := g.allDue(); !contains(asked, "card 101") || contains(asked, "uncard 501") {
		t.Errorf("after the agent exited: asked %q, want the message again", asked)
	}
	if card, _ := g.cardOf("core/t7@1"); card != 502 {
		t.Errorf("the store holds the message %d, want the new one, 502", card)
	}
}

func contains(calls []string, call string) bool {
	for _, c := range calls {
		if c == call {
			return true
		}
	}
	return false
}

// What a restart finds in the store is not posted again, and what it finds
// there for a terminal with an agent goes.
func TestAfterARestartTheStartMessageIsKeptOrRemovedAsTheTerminalIs(t *testing.T) {
	stored := []Topic{
		{ID: "core/t7@1", Thread: 77, Name: "api / 1 · zsh @mbp", Card: 61, Offers: "claude"},
		{ID: "core/t8@2", Thread: 78, Name: "api / 2 · claude-code @mbp", Card: 62, Offers: "claude"},
	}
	g := offering(t, stored...)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), withAgent(tab("t8", 2, "api / 2"), "idle")})
	same(t, "asked", g.allDue(), []string{"uncard 62"})
}

// A message from before the commands changed offers the wrong ones. It is
// replaced.
func TestTheStartMessageIsReplacedWhenTheCommandsChange(t *testing.T) {
	g := offering(t, Topic{ID: "core/t7@1", Thread: 77, Name: "api / 1 · zsh @mbp", Card: 61, Offers: "claude"})
	g.k.Offers = "claude\ncodex"
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.allDue(), []string{"uncard 61", "card 77"})
	if card, offers := g.cardOf("core/t7@1"); card != 501 || offers != "claude\ncodex" {
		t.Errorf("the store holds the message %d that offers %q", card, offers)
	}
}

// With start taken out of the config, the messages go.
func TestTheStartMessageGoesWhenNothingIsOfferedAnyMore(t *testing.T) {
	g := offering(t, Topic{ID: "core/t7@1", Thread: 77, Name: "api / 1 · zsh @mbp", Card: 61, Offers: "claude"})
	g.k.Offers = ""
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.allDue(), []string{"uncard 61"})
}

// Nothing is known of a terminal that this run has not seen, so its message
// is left alone. And the message of a terminal that ended goes with its
// topic.
func TestTheStartMessageOfATerminalThatIsNotSeenOrHasEndedIsLeftAlone(t *testing.T) {
	g := offering(t,
		Topic{ID: "core/t5@1", Thread: 75, Name: "api / 5 · zsh @mbp"},
		Topic{ID: "core/t6@1", Thread: 76, Name: "api / 6 · zsh @mbp", Card: 61, Offers: "codex"})
	g.later(settleFor)
	same(t, "not seen", g.allDue(), nil)
	g = offering(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.allDue()
	g.k.Ended("core", "t7")
	same(t, "ended", g.allDue(), []string{"delete 101"})
}

// The topics come first: the message of one terminal waits for the topic of
// another.
func TestTheStartMessageComesAfterEverythingAboutTheTopics(t *testing.T) {
	g := offering(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.settle()
	g.later(settleFor)
	g.k.Seen(tab("t8", 2, "api / 2"))
	same(t, "asked", g.settle(), []string{"create api / 2 · zsh @mbp", "card 101"})
}

// Two messages are not posted in one breath.
func TestStartMessagesArePostedApart(t *testing.T) {
	g := offering(t,
		Topic{ID: "core/t7@1", Thread: 77, Name: "api / 1 · zsh @mbp"},
		Topic{ID: "core/t8@2", Thread: 78, Name: "api / 2 · zsh @mbp"})
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 2")})
	g.later(settleFor)
	same(t, "at once", g.settle(), []string{"card 77"})
	if _, wait := g.k.step(context.Background()); wait != cardApart {
		t.Errorf("the next one is due in %s, want %s", wait, cardApart)
	}
	g.later(cardApart)
	same(t, "then", g.settle(), []string{"card 78"})
}

// The message is a convenience. Whatever goes wrong with it, the topics are
// made, renamed and deleted as if it were not there, and it is tried again
// later.
func TestAStartMessageThatFailsDoesNotHoldTheTopicsBack(t *testing.T) {
	failures := map[string]struct {
		err   error
		again time.Duration
	}{
		"a call that got no answer": {errors.New("telegram sendMessage: timeout"), retryFirst},
		"a refusal":                 {refusal("sendMessage"), retryMost},
		"too many requests":         {&notify.RateLimited{After: 7 * time.Second}, 7 * time.Second},
	}
	for name, f := range failures {
		t.Run(name, func(t *testing.T) {
			g := offering(t)
			g.k.Seen(tab("t7", 1, "api / 1"))
			g.settle()
			g.later(settleFor)
			g.bot.fail = []error{f.err}
			same(t, "asked", g.settle(), []string{"card 101"})
			g.k.Seen(tab("t8", 2, "api / 2"))
			g.k.Ended("core", "t7")
			same(t, "the topics go on", g.settle(), []string{"delete 101", "create api / 2 · zsh @mbp"})
			if !strings.Contains(g.log(), "start message") {
				t.Errorf("the failure was not logged: %q", g.log())
			}
			g.later(settleFor) // by now the other terminal has settled
			early := g.settle()
			if f.again <= settleFor {
				same(t, "tried again", early, []string{"card 102"})
				return
			}
			same(t, "before it may be tried again", early, nil)
			g.later(f.again)
			same(t, "tried again", g.settle(), []string{"card 102"})
		})
	}
}

// Telegram deletes a message for a bot only for a while after it was sent.
// One it refuses to delete is forgotten: its buttons check the terminal
// before they act, so it does no harm where it stands.
func TestAStartMessageThatCannotBeDeletedIsForgotten(t *testing.T) {
	g := offering(t, Topic{ID: "core/t7@1", Thread: 77, Name: "api / 1 · claude-code @mbp", Card: 61, Offers: "claude"})
	g.bot.fail = []error{refusal("deleteMessage")}
	g.k.Seen(withAgent(tab("t7", 1, "api / 1"), "idle"))
	same(t, "asked", g.allDue(), []string{"uncard 61"})
	if card, _ := g.cardOf("core/t7@1"); card != 0 {
		t.Errorf("the store still holds the message %d", card)
	}
	if !strings.Contains(g.log(), "start message") {
		t.Errorf("the refusal was not logged: %q", g.log())
	}
}

// A message for a topic that someone deleted finds no topic. The terminal
// lives, so it gets a new topic, and the message goes there.
func TestAStartMessageForATopicThatIsGoneMakesTheTopicAgain(t *testing.T) {
	g := offering(t, Topic{ID: "core/t7@1", Thread: 77, Name: "api / 1 · zsh @mbp"})
	g.bot.fail = []error{fmt.Errorf("%w: thread not found", notify.ErrNoTopic)}
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.allDue(), []string{"card 77", "create api / 1 · zsh @mbp", "card 101"})
}

// A topic that is lost takes its message with it: the new topic gets a new
// one, and nothing is asked about the old.
func TestALostTopicTakesItsStartMessageWithIt(t *testing.T) {
	g := offering(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.allDue()
	g.k.Lost(101)
	same(t, "asked", g.allDue(), []string{"create api / 1 · zsh @mbp", "card 102"})
	if card, _ := g.cardOf("core/t7@1"); card != 502 {
		t.Errorf("the store holds the message %d, want 502", card)
	}
}

// The message was posted while its topic was lost and made again: it went
// into the old one, and is not the message of the new.
func TestAStartMessagePostedIntoATopicThatWasLostMeanwhileIsNotKept(t *testing.T) {
	g := offering(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.settle()
	g.later(settleFor)
	g.bot.during = func(call string) {
		if call == "card 101" {
			g.k.Lost(101)
		}
	}
	same(t, "asked", g.settle(), []string{"card 101", "create api / 1 · zsh @mbp"})
	g.bot.during = nil
	if card, _ := g.cardOf("core/t7@1"); card != 0 {
		t.Errorf("the new topic holds the message %d of the lost one", card)
	}
	same(t, "then", g.allDue(), []string{"card 102"})
	if card, _ := g.cardOf("core/t7@1"); card != 502 {
		t.Errorf("the store holds the message %d, want 502", card)
	}
}

// The store keeps the message of a topic, and a file from before there was
// one reads as it did.
func TestTheStoreKeepsTheStartMessage(t *testing.T) {
	store := storeIn(t)
	topics := []Topic{{ID: "core/t7@1", Thread: 77, Name: "api / 1", Card: 61, Offers: "claude\ncodex"}, {ID: "core/t8@2", Thread: 78, Name: "api / 2"}}
	if err := store.Save(State{Topics: topics}); err != nil {
		t.Fatal(err)
	}
	state, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Topics) != 2 || state.Topics[0] != topics[0] || state.Topics[1] != topics[1] {
		t.Errorf("loaded %+v, want %+v", state.Topics, topics)
	}
}

// The topic of a terminal that ended is on its way out, also while
// Telegram refuses to delete it. Nothing is posted into it meanwhile.
func TestATopicThatWaitsForItsDeletionGetsNoStartMessage(t *testing.T) {
	g := offering(t, Topic{ID: "core/t7@1", Thread: 77, Name: "api / 1 · zsh @mbp"})
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.bot.fail = []error{refusal("deleteForumTopic")}
	g.k.Ended("core", "t7")
	same(t, "asked", g.settle(), []string{"delete 77"})
	g.later(settleFor)
	same(t, "while the deletion waits", g.settle(), nil)
}
