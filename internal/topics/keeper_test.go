package topics

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
)

// fakeBot is the Telegram side of a keeper: it records what it is asked and
// hands out threads from 101 on.
type fakeBot struct {
	mu      sync.Mutex
	calls   []string
	thread  int64
	message int64             // the start message posted last
	fail    []error           // what the next calls answer, in order; nil works
	during  func(call string) // runs inside a call
}

func (b *fakeBot) call(format string, args ...any) error {
	call := fmt.Sprintf(format, args...)
	b.mu.Lock()
	b.calls = append(b.calls, call)
	var err error
	if len(b.fail) > 0 {
		err, b.fail = b.fail[0], b.fail[1:]
	}
	during := b.during
	b.mu.Unlock()
	if during != nil {
		during(call)
	}
	return err
}

func (b *fakeBot) CreateTopic(_ context.Context, name string) (int64, error) {
	if err := b.call("create %s", name); err != nil {
		return 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.thread == 0 {
		b.thread = 100
	}
	b.thread++
	return b.thread, nil
}

func (b *fakeBot) RenameTopic(_ context.Context, thread int64, name string) error {
	return b.call("rename %d %s", thread, name)
}

func (b *fakeBot) DeleteTopic(_ context.Context, thread int64) error {
	return b.call("delete %d", thread)
}

func (b *fakeBot) RestoreTopics(_ context.Context, before map[string]bool) error {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(before)) {
		parts = append(parts, fmt.Sprintf("%s=%v", name, before[name]))
	}
	return b.call("restore %s", strings.Join(parts, ","))
}

// asked returns the calls so far and forgets them.
func (b *fakeBot) asked() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.calls
	b.calls = nil
	return out
}

// rig is a keeper with its bot, its store and a clock the test moves.
type rig struct {
	t     *testing.T
	k     *Keeper
	bot   *fakeBot
	store *Store
	mu    sync.Mutex
	now   time.Time
	logs  []string
}

func newRig(t *testing.T, stored ...Topic) *rig {
	t.Helper()
	g := &rig{t: t, bot: &fakeBot{}, store: storeIn(t), now: time.Unix(1_765_000_000, 0)}
	if len(stored) > 0 {
		if err := g.store.Save(State{Topics: stored}); err != nil {
			t.Fatal(err)
		}
	}
	k, err := Open(g.bot, g.store, "mbp", func(format string, args ...any) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.logs = append(g.logs, fmt.Sprintf(format, args...))
	})
	if err != nil {
		t.Fatal(err)
	}
	k.Now = func() time.Time {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.now
	}
	g.k = k
	return g
}

func (g *rig) later(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = g.now.Add(d)
}

func (g *rig) log() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.Join(g.logs, "\n")
}

// settle lets the keeper do everything that is due now, and returns what it
// asked of Telegram.
func (g *rig) settle() []string {
	g.t.Helper()
	for range 200 {
		if did, _ := g.k.step(context.Background()); !did {
			return g.bot.asked()
		}
	}
	g.t.Fatal("the keeper never came to rest")
	return nil
}

// allDue is settle that also lets the pauses between creations pass.
func (g *rig) allDue() []string {
	g.t.Helper()
	var asked []string
	for range 200 {
		asked = append(asked, g.settle()...)
		_, wait := g.k.step(context.Background())
		if wait <= 0 {
			return append(asked, g.bot.asked()...)
		}
		g.later(wait)
	}
	g.t.Fatal("the keeper never came to rest")
	return nil
}

func (g *rig) saved() []Topic {
	g.t.Helper()
	return g.state().Topics
}

func (g *rig) state() State {
	g.t.Helper()
	state, err := g.store.Load()
	if err != nil {
		g.t.Fatal(err)
	}
	return state
}

func tab(address string, created int64, where string) herdr.Terminal {
	return herdr.Terminal{Source: "core", Address: address, Created: created, Where: where, Window: true, Program: "zsh", OwnFront: true}
}

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n   got %q\n  want %q", what, got, want)
	}
}

func TestATopicIsMadeForEveryTerminalOfTheWindow(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 2")})
	same(t, "asked", g.allDue(), []string{"create 1 · api / zsh @mbp", "create 2 · api / zsh @mbp"})
	want := []Topic{
		{ID: "core/t7@1", Thread: 101, Name: "1 · api / zsh @mbp"},
		{ID: "core/t8@2", Thread: 102, Name: "2 · api / zsh @mbp"},
	}
	if got := g.saved(); !reflect.DeepEqual(got, want) {
		t.Errorf("the store holds %+v\n  want %+v", got, want)
	}
}

func TestNoTopicForATerminalThatAnAgentStarted(t *testing.T) {
	g := newRig(t)
	job := tab("t9", 3, "api / 1")
	job.Window = false
	g.k.Listed("core", []herdr.Terminal{job})
	g.k.Seen(job)
	same(t, "asked", g.allDue(), nil)
}

func TestNoTopicForATerminalWithoutACreationTime(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 0, "api / 1"))
	same(t, "asked", g.allDue(), nil)
	if !strings.Contains(g.log(), "t7") {
		t.Errorf("nothing was logged about the terminal that gets no topic: %q", g.log())
	}
}

// missedIn counts the lines of a log that say a terminal is in no list.
func missedIn(log string) int {
	return strings.Count(log, "is not in herdr's list")
}

func TestATerminalOfAnotherMachineGetsATopicNamedAfterItsMachine(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("vps/t3", 4, "ops / 1"))
	same(t, "asked", g.allDue(), []string{"create 1 · ops / zsh @vps"})
	if thread, ok := g.k.Thread("core", "vps/t3"); !ok || thread != 101 {
		t.Errorf("Thread = %d, %v, want the topic that was made", thread, ok)
	}
}

// The link to another machine can drop, and what herdr lists then is not
// known. A deleted topic cannot be brought back. So a list that lacks a
// terminal of another machine ends nothing there.
func TestAListWithoutATerminalOfAnotherMachineDeletesNoTopic(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("vps/t3", 2, "ops / 1")})
	g.allDue()
	rest := []herdr.Terminal{tab("t8", 3, "api / 2")}
	g.k.Listed("core", rest)
	same(t, "asked", g.allDue(), []string{"delete 101", "create 2 · api / zsh @mbp"})
	if thread, ok := g.k.Thread("core", "vps/t3"); !ok || thread != 102 {
		t.Errorf("Thread = %d, %v, want the topic of the terminal on the other machine", thread, ok)
	}
	if log := g.log(); missedIn(log) != 1 || !strings.Contains(log, "core/vps/t3") || !strings.Contains(log, "link to vps") {
		t.Errorf("want one line that says which terminal is missing and why its topic stays, got %q", log)
	}
	g.k.Listed("core", rest)
	same(t, "asked", g.allDue(), nil)
	if n := missedIn(g.log()); n != 1 {
		t.Errorf("the missing terminal was logged %d times, want once", n)
	}
}

func TestATerminalOfAnotherMachineThatComesBackAndGoesAgainIsLoggedAgain(t *testing.T) {
	g := newRig(t)
	far := tab("vps/t3", 2, "ops / 1")
	g.k.Listed("core", []herdr.Terminal{far})
	g.allDue()
	g.k.Listed("core", nil)
	g.k.Listed("core", []herdr.Terminal{far})
	g.k.Listed("core", nil)
	same(t, "asked", g.allDue(), nil)
	if n := missedIn(g.log()); n != 2 {
		t.Errorf("the missing terminal was logged %d times, want once each time it went", n)
	}
}

func TestATopicOfAnotherMachineInTheStoreOutlivesAStartWithoutItsTerminal(t *testing.T) {
	g := newRig(t,
		Topic{ID: "core/t7@1", Thread: 555, Name: "1 · api / zsh @mbp"},
		Topic{ID: "core/vps/t3@2", Thread: 556, Name: "1 · ops / zsh @vps"})
	g.k.Listed("core", nil)
	same(t, "asked", g.allDue(), []string{"delete 555"})
	// The link is back: the terminal is listed again, and has its topic.
	g.k.Listed("core", []herdr.Terminal{tab("vps/t3", 2, "ops / 1")})
	same(t, "asked", g.allDue(), nil)
	if thread, ok := g.k.Thread("core", "vps/t3"); !ok || thread != 556 {
		t.Errorf("Thread = %d, %v, want the topic from the store", thread, ok)
	}
}

func TestHerdrSayingSoEndsATerminalOfAnotherMachine(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("vps/t3", 4, "ops / 1"))
	g.allDue()
	g.k.Ended("core", "vps/t3")
	same(t, "asked", g.allDue(), []string{"delete 101"})
}

func TestAnotherTerminalAtItsAddressEndsATerminalOfAnotherMachine(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("vps/t3", 4, "ops / 1"))
	g.allDue()
	g.k.Listed("core", []herdr.Terminal{tab("vps/t3", 9, "ops / 1")})
	same(t, "asked", g.allDue(), []string{"delete 101", "create 1 · ops / zsh @vps"})
	if n := missedIn(g.log()); n != 0 {
		t.Errorf("a terminal whose address went to another was logged as missing: %q", g.log())
	}
}

// A message that Telegram refuses because its topic is gone tells the
// keeper so: someone deleted the topic.
func TestATopicThatTelegramSaysIsGoneIsMadeAgain(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 2")})
	g.allDue()
	g.k.Lost(101)
	if _, ok := g.k.Thread("core", "t7"); ok {
		t.Errorf("the topic that is gone is still given out")
	}
	same(t, "asked", g.allDue(), []string{"create 1 · api / zsh @mbp"})
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 103 {
		t.Errorf("Thread = %d, %v, want the new topic", thread, ok)
	}
	if thread, ok := g.k.Thread("core", "t8"); !ok || thread != 102 {
		t.Errorf("the other topic is %d, %v, want it untouched", thread, ok)
	}
	saved := g.saved()
	if len(saved) != 2 || saved[0].Thread != 103 || saved[1].Thread != 102 {
		t.Errorf("the store holds %+v, want the new topic and the other one", saved)
	}
	if !strings.Contains(g.log(), "core/t7") {
		t.Errorf("nothing was logged about the topic that is gone: %q", g.log())
	}
}

func TestATopicThatIsGoneAndNotKnownChangesNothing(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.allDue()
	g.k.Lost(999)
	same(t, "asked", g.allDue(), nil)
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 101 {
		t.Errorf("Thread = %d, %v, want the topic kept", thread, ok)
	}
}

func TestATopicThatIsGoneIsNotMadeAgainForATerminalThatEnded(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.allDue()
	g.k.Ended("core", "t7")
	g.k.Lost(101)
	same(t, "asked", g.allDue(), nil)
}

func TestTwoTerminalsThatReadAlikeAreToldApartByTheirAddresses(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 1"), tab("t9", 3, "api / 2")})
	same(t, "asked", g.allDue(), []string{
		"create 1 (t7) · api / zsh @mbp", "create 1 (t8) · api / zsh @mbp", "create 2 · api / zsh @mbp",
	})
}

func TestATopicCarriesItsAddressOnlyWhileItHasATwin(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.allDue(), []string{"create 1 · api / zsh @mbp"})
	g.k.Seen(tab("t8", 2, "api / 1"))
	same(t, "asked", g.allDue(), []string{"create 1 (t8) · api / zsh @mbp", "rename 101 1 (t7) · api / zsh @mbp"})
	g.k.Ended("core", "t8")
	same(t, "asked", g.allDue(), []string{"delete 102", "rename 101 1 · api / zsh @mbp"})
}

// A mark comes and goes with what an agent does. It must not change who has
// a twin, or two panes would be renamed with every turn.
func TestWhatAnAgentTellsDoesNotDecideWhoIsATwin(t *testing.T) {
	g := newRig(t)
	working, finished := tab("t7", 1, "api / 1"), tab("t8", 2, "api / 1")
	working.App, working.State = "claude-code", "working"
	finished.App, finished.State = "claude-code", "done"
	g.k.Listed("core", []herdr.Terminal{working, finished})
	same(t, "asked", g.allDue(), []string{"create ⏳ 1 (t7) · api / claude-code @mbp", "create ✅ 1 (t8) · api / claude-code @mbp"})
}

// A start with a build that names topics another way renames every one of
// them. They must not all be asked of Telegram at once.
func TestTopicsAreRenamedOneAtATimeAndApart(t *testing.T) {
	g := newRig(t,
		Topic{ID: "core/t7@1", Thread: 555, Name: "old 7"},
		Topic{ID: "core/t8@2", Thread: 556, Name: "old 8"},
		Topic{ID: "core/t9@3", Thread: 557, Name: "old 9"})
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 2"), tab("t9", 3, "api / 3")})
	g.later(settleFor)
	same(t, "asked at once", g.settle(), []string{"rename 555 1 · api / zsh @mbp"})
	g.later(renameApart - time.Millisecond)
	same(t, "asked a moment later", g.settle(), nil)
	g.later(time.Millisecond)
	same(t, "asked after the pause", g.settle(), []string{"rename 556 2 · api / zsh @mbp"})
	same(t, "asked in the end", g.allDue(), []string{"rename 557 3 · api / zsh @mbp"})
}

func TestTopicsAreMadeInTheOrderOfTheirPlaces(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t9", 3, "web / 1"), tab("t8", 2, "api / 2"), tab("t7", 1, "api / 2"), tab("t6", 4, "api / 1")})
	same(t, "asked", g.allDue(), []string{
		"create 1 · api / zsh @mbp", "create 2 (t7) · api / zsh @mbp",
		"create 2 (t8) · api / zsh @mbp", "create 1 · web / zsh @mbp",
	})
}

func TestCreationsAreSpaced(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 2"), tab("t9", 3, "api / 3")})
	same(t, "at once", g.settle(), []string{"create 1 · api / zsh @mbp"})
	if _, wait := g.k.step(context.Background()); wait != createEvery {
		t.Errorf("the next creation is due in %s, want %s", wait, createEvery)
	}
	g.later(createEvery - time.Millisecond)
	same(t, "a moment too early", g.settle(), nil)
	g.later(time.Millisecond)
	same(t, "after the pause", g.settle(), []string{"create 2 · api / zsh @mbp"})
}

func TestATopicIsRenamedWhenItsTerminalChanges(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	g.k.Seen(term)
	g.allDue()
	term.App, term.State, term.OwnFront = "claude-code", "blocked", false
	g.k.Seen(term)
	same(t, "asked", g.allDue(), []string{"rename 101 ⚠️ 1 · api / claude-code @mbp"})
	if got := g.saved(); len(got) != 1 || got[0].Name != "⚠️ 1 · api / claude-code @mbp" {
		t.Errorf("the store holds %+v, want the new name", got)
	}
	// Seen again with nothing new: there is nothing to do.
	g.later(time.Hour)
	g.k.Seen(term)
	same(t, "asked again", g.allDue(), nil)
}

func TestATopicIsRenamedOnlyOnceItsNewNameHasStood(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	g.k.Seen(term)
	g.allDue()
	g.later(time.Hour)
	// A quick command: what it would name the topic is over before anyone reads it.
	quick := term
	quick.Program, quick.OwnFront = "ls", false
	g.k.Seen(quick)
	same(t, "at once", g.settle(), nil)
	if _, wait := g.k.step(context.Background()); wait != settleFor {
		t.Errorf("the rename is due in %s, want %s", wait, settleFor)
	}
	g.later(time.Second)
	g.k.Seen(term)
	g.later(time.Hour)
	same(t, "after the quick command", g.allDue(), nil)
	// A program that stays.
	long := term
	long.Program, long.OwnFront = "make", false
	g.k.Seen(long)
	g.later(settleFor - time.Second)
	g.k.Seen(long) // seen again, reading the same: the wait does not start over
	same(t, "too early", g.settle(), nil)
	g.later(time.Second)
	same(t, "once it has stood", g.settle(), []string{"rename 101 1 · api / make @mbp"})
}

func TestRenamesOfOneTopicAreSpacedAndTheLastNameWins(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	term.App = "pi"
	g.k.Seen(term)
	g.allDue()
	term.State = "working"
	g.k.Seen(term)
	g.later(settleFor)
	same(t, "the first change", g.settle(), []string{"rename 101 ⏳ 1 · api / pi @mbp"})
	for _, state := range []string{"blocked", "done"} {
		g.later(time.Second)
		term.State = state
		g.k.Seen(term)
	}
	same(t, "within the pause", g.settle(), nil)
	if _, wait := g.k.step(context.Background()); wait != renameEvery-2*time.Second {
		t.Errorf("the next rename is due in %s, want %s", wait, renameEvery-2*time.Second)
	}
	g.later(renameEvery - 2*time.Second)
	same(t, "after the pause", g.settle(), []string{"rename 101 ✅ 1 · api / pi @mbp"})
}

func TestATopicIsDeletedWhenItsTerminalEnded(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.allDue()
	g.k.Ended("core", "t7")
	g.k.Ended("core", "t7") // herdr says "finished" and then "removed"
	same(t, "asked", g.allDue(), []string{"delete 101"})
	if got := g.saved(); len(got) != 0 {
		t.Errorf("the store still holds %+v", got)
	}
	if _, ok := g.k.Thread("core", "t7"); ok {
		t.Error("the ended terminal still has a topic")
	}
}

func TestATopicIsDeletedWhenItsTerminalIsMissingFromAList(t *testing.T) {
	g := newRig(t, Topic{ID: "core/t7@1", Thread: 101, Name: "1 · api / zsh @mbp"}, Topic{ID: "core/t8@2", Thread: 102, Name: "2 · api / zsh @mbp"})
	g.k.Listed("core", []herdr.Terminal{tab("t8", 2, "api / 2")})
	same(t, "asked", g.allDue(), []string{"delete 101"})
	want := []Topic{{ID: "core/t8@2", Thread: 102, Name: "2 · api / zsh @mbp"}}
	if got := g.saved(); !reflect.DeepEqual(got, want) {
		t.Errorf("the store holds %+v\n  want %+v", got, want)
	}
}

func TestNothingIsDeletedBeforeAListArrived(t *testing.T) {
	g := newRig(t, Topic{ID: "core/t7@1", Thread: 101, Name: "1 · api / zsh @mbp"}, Topic{ID: "core/t8@2", Thread: 102, Name: "2 · api / zsh @mbp"})
	same(t, "at the start", g.allDue(), nil)
	g.k.Seen(tab("t9", 3, "api / 3"))
	same(t, "after one terminal was seen", g.allDue(), []string{"create 3 · api / zsh @mbp"})
	if got := g.saved(); len(got) != 3 {
		t.Errorf("the store holds %+v, want the two from before and the new one", got)
	}
}

func TestAListOfOneSourceEndsNothingOfAnother(t *testing.T) {
	g := newRig(t, Topic{ID: "core/t7@1", Thread: 101, Name: "x"}, Topic{ID: "corex/t7@1", Thread: 102, Name: "y"})
	g.k.Listed("tui", nil)
	same(t, "after an empty list of another source", g.allDue(), nil)
	g.k.Listed("core", nil)
	same(t, "after an empty list of its own source", g.allDue(), []string{"delete 101"})
}

func TestAnAddressGivenToAnotherTerminalGetsANewTopicAndTheOldOneGoes(t *testing.T) {
	g := newRig(t, Topic{ID: "core/t7@1", Thread: 555, Name: "1 · api / zsh @mbp"})
	g.k.Seen(tab("t7", 9, "web / 1")) // another terminal at t7, before any list
	if _, ok := g.k.Thread("core", "t7"); ok {
		t.Error("the new terminal at t7 has the topic of the one before")
	}
	same(t, "asked", g.allDue(), []string{"delete 555", "create 1 · web / zsh @mbp"})
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 101 {
		t.Errorf("Thread = %d, %v, want the new topic 101", thread, ok)
	}
	want := []Topic{{ID: "core/t7@9", Thread: 101, Name: "1 · web / zsh @mbp"}}
	if got := g.saved(); !reflect.DeepEqual(got, want) {
		t.Errorf("the store holds %+v\n  want %+v", got, want)
	}
}

func TestARestartFindsItsTopicsInTheStore(t *testing.T) {
	g := newRig(t, Topic{ID: "core/t7@1", Thread: 555, Name: "1 · api / zsh @mbp"})
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 555 {
		t.Errorf("before a list: Thread = %d, %v, want 555", thread, ok)
	}
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1")})
	same(t, "asked", g.allDue(), nil)
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 555 {
		t.Errorf("Thread = %d, %v, want 555", thread, ok)
	}
}

func TestATopicFromTheStoreGetsTheNameItsTerminalHasNow(t *testing.T) {
	g := newRig(t, Topic{ID: "core/t7@1", Thread: 555, Name: "⏳ 1 · api / pi @mbp"})
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1")})
	same(t, "at once", g.settle(), nil) // what runs there at the start may be over in a moment
	same(t, "asked", g.allDue(), []string{"rename 555 1 · api / zsh @mbp"})
}

func TestTheThreadIsKeptUntilTelegramConfirmedTheDeletion(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.allDue()
	g.bot.fail = []error{errors.New("no route to host")}
	g.k.Ended("core", "t7")
	same(t, "asked", g.settle(), []string{"delete 101"})
	if got := g.saved(); len(got) != 1 || got[0].Thread != 101 {
		t.Errorf("the store holds %+v, want the thread kept", got)
	}
	if !strings.Contains(g.log(), "no route to host") {
		t.Errorf("the failure was not logged: %q", g.log())
	}
	if _, wait := g.k.step(context.Background()); wait != retryFirst {
		t.Errorf("tried again in %s, want %s", wait, retryFirst)
	}
	g.later(retryFirst)
	same(t, "asked again", g.settle(), []string{"delete 101"})
	if got := g.saved(); len(got) != 0 {
		t.Errorf("the store still holds %+v", got)
	}
}

func TestADeletionOfATopicThatIsGoneCountsAsDone(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.allDue()
	g.bot.fail = []error{fmt.Errorf("%w: gone", notify.ErrNoTopic)}
	g.k.Ended("core", "t7")
	same(t, "asked", g.allDue(), []string{"delete 101"})
	if got := g.saved(); len(got) != 0 {
		t.Errorf("the store still holds %+v", got)
	}
}

func TestATopicDeletedByHandIsMadeAgain(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	g.k.Seen(term)
	g.allDue()
	g.bot.fail = []error{fmt.Errorf("%w: gone", notify.ErrNoTopic)}
	term.State, term.App = "blocked", "pi"
	g.k.Seen(term)
	g.later(settleFor)
	g.k.step(context.Background()) // the rename, and no more
	same(t, "asked", g.bot.asked(), []string{"rename 101 ⚠️ 1 · api / pi @mbp"})
	if _, ok := g.k.Thread("core", "t7"); ok {
		t.Error("the topic that is gone is still handed out")
	}
	if got := g.saved(); len(got) != 0 {
		t.Errorf("the store still holds the topic that is gone: %+v", got)
	}
	same(t, "then", g.allDue(), []string{"create ⚠️ 1 · api / pi @mbp"})
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 102 {
		t.Errorf("Thread = %d, %v, want the new topic 102", thread, ok)
	}
	if got := g.saved(); len(got) != 1 || got[0].Thread != 102 {
		t.Errorf("the store holds %+v, want the new thread", got)
	}
}

func TestACreationThatFailedIsTriedAgainLater(t *testing.T) {
	g := newRig(t)
	g.bot.fail = []error{errors.New("no route to host"), errors.New("no route to host")}
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.settle(), []string{"create 1 · api / zsh @mbp"})
	if _, ok := g.k.Thread("core", "t7"); ok {
		t.Error("a topic that was not made is known")
	}
	g.later(retryFirst - time.Millisecond)
	same(t, "too early", g.settle(), nil)
	g.later(time.Millisecond)
	same(t, "the second try", g.settle(), []string{"create 1 · api / zsh @mbp"})
	if _, wait := g.k.step(context.Background()); wait != 2*retryFirst {
		t.Errorf("the third try is due in %s, want %s: the wait doubles", wait, 2*retryFirst)
	}
	g.later(2 * retryFirst)
	same(t, "the third try", g.settle(), []string{"create 1 · api / zsh @mbp"})
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 101 {
		t.Errorf("Thread = %d, %v, want 101", thread, ok)
	}
}

func TestTheWaitAfterFailuresHasALimitAndEndsWithASuccess(t *testing.T) {
	g := newRig(t)
	for range 12 {
		g.bot.fail = append(g.bot.fail, errors.New("no route to host"))
	}
	g.k.Seen(tab("t7", 1, "api / 1"))
	var longest time.Duration
	for range 12 {
		g.settle()
		_, wait := g.k.step(context.Background())
		longest = max(longest, wait)
		g.later(wait)
	}
	if longest != retryMost {
		t.Errorf("the longest wait was %s, want %s", longest, retryMost)
	}
	g.settle() // works now
	g.bot.fail = []error{errors.New("no route to host")}
	g.k.Ended("core", "t7")
	g.settle()
	if _, wait := g.k.step(context.Background()); wait != retryFirst {
		t.Errorf("after a success the wait is %s, want %s again", wait, retryFirst)
	}
}

func TestARefusalForSendingTooMuchIsWaitedOutAsLongAsItSays(t *testing.T) {
	g := newRig(t)
	g.bot.fail = []error{&notify.RateLimited{Method: "createForumTopic", After: 37 * time.Second}}
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.settle(), []string{"create 1 · api / zsh @mbp"})
	if _, wait := g.k.step(context.Background()); wait != 37*time.Second {
		t.Errorf("tried again in %s, want the 37s Telegram asked for", wait)
	}
	g.later(37 * time.Second)
	same(t, "asked again", g.settle(), []string{"create 1 · api / zsh @mbp"})
}

// refusal is a call Telegram refused for a reason of its own.
func refusal(method string) error {
	return &notify.Rejected{Method: method, Code: 400, Description: "Bad Request: SOMETHING_NEW"}
}

func TestARefusedDeletionDoesNotHoldTheOtherTopicsBack(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	g.allDue()
	g.bot.fail = []error{refusal("deleteForumTopic")}
	g.k.Ended("core", "t7")
	g.k.Seen(tab("t8", 2, "api / 2"))
	g.later(createEvery)
	same(t, "asked", g.settle(), []string{"delete 101", "create 2 · api / zsh @mbp"})
	if !strings.Contains(g.log(), "SOMETHING_NEW") {
		t.Errorf("the refusal was not logged: %q", g.log())
	}
	if _, wait := g.k.step(context.Background()); wait != retryMost {
		t.Errorf("the deletion is tried again in %s, want %s", wait, retryMost)
	}
	g.later(retryMost)
	same(t, "asked again", g.settle(), []string{"delete 101"})
	if got := g.saved(); len(got) != 1 || got[0].ID != "core/t8@2" {
		t.Errorf("the store holds %+v, want the topic of t8 alone", got)
	}
}

func TestARefusedRenameDoesNotHoldTheOtherTopicsBack(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	g.k.Seen(term)
	g.allDue()
	g.bot.fail = []error{nil, refusal("editForumTopic")} // the creation works, the rename is refused
	term.State, term.App = "blocked", "pi"
	g.k.Seen(term)
	g.k.Seen(tab("t8", 2, "api / 2"))
	g.later(settleFor)
	same(t, "asked", g.settle(), []string{"create 2 · api / zsh @mbp", "rename 101 ⚠️ 1 · api / pi @mbp"})
	if _, wait := g.k.step(context.Background()); wait != retryMost {
		t.Errorf("the rename is tried again in %s, want %s", wait, retryMost)
	}
	g.later(retryMost)
	same(t, "asked again", g.settle(), []string{"rename 101 ⚠️ 1 · api / pi @mbp"})
	// It worked, and the next change of the topic waits no longer than any other.
	term.State = "done"
	g.k.Seen(term)
	g.later(renameEvery)
	same(t, "the next change", g.settle(), []string{"rename 101 ✅ 1 · api / pi @mbp"})
}

func TestARefusedCreationHoldsEveryCallBack(t *testing.T) {
	// Telegram has nothing against the name: it is the chat that takes no topics.
	g := newRig(t)
	g.bot.fail = []error{refusal("createForumTopic")}
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 2")})
	same(t, "asked", g.settle(), []string{"create 1 · api / zsh @mbp"})
	if _, wait := g.k.step(context.Background()); wait != retryFirst {
		t.Errorf("tried again in %s, want %s", wait, retryFirst)
	}
}

func TestATerminalThatIsNoTabAnyMoreBeforeItsTopicIsMadeGetsNone(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	g.k.Seen(term)
	term.Window = false
	g.k.Seen(term)
	same(t, "asked", g.allDue(), nil)
	// A tab again: now it gets one.
	term.Window = true
	g.k.Seen(term)
	same(t, "a tab again", g.allDue(), []string{"create 1 · api / zsh @mbp"})
}

func TestATopicMadeForATerminalThatIsNoTabAnyMoreIsDeleted(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	g.bot.during = func(call string) {
		if strings.HasPrefix(call, "create") {
			gone := term
			gone.Window = false
			g.k.Seen(gone)
		}
	}
	g.k.Seen(term)
	same(t, "asked", g.allDue(), []string{"create 1 · api / zsh @mbp", "delete 101"})
}

func TestACallCutShortByTheEndOfTheRunIsNoFailure(t *testing.T) {
	g := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	g.bot.during = func(string) { cancel() }
	g.bot.fail = []error{context.Canceled}
	g.k.Seen(tab("t7", 1, "api / 1"))
	if did, wait := g.k.step(ctx); did || wait != 0 {
		t.Errorf("step = %v, %s, want nothing done and nothing due", did, wait)
	}
	if g.log() != "" {
		t.Errorf("the end of the run was logged as a failure: %q", g.log())
	}
	g.bot.during = nil
	g.bot.asked() // the call that was cut short
	same(t, "the next run", g.settle(), []string{"create 1 · api / zsh @mbp"})
}

// A window of 28 terminals at the first start, with a Telegram that refuses
// and fails on the way: every topic is made in the end, and none twice.
func TestEveryTopicOfALargeWindowIsMadeOnceThoughTelegramFails(t *testing.T) {
	g := newRig(t)
	var all []herdr.Terminal
	for i := range 28 {
		all = append(all, tab(fmt.Sprintf("t%02d", i), int64(i+1), fmt.Sprintf("space / %02d", i)))
	}
	for i := range 40 {
		switch i % 5 {
		case 1:
			g.bot.fail = append(g.bot.fail, errors.New("no route to host"))
		case 3:
			g.bot.fail = append(g.bot.fail, &notify.RateLimited{Method: "createForumTopic", After: 7 * time.Second})
		default:
			g.bot.fail = append(g.bot.fail, nil)
		}
	}
	g.k.Listed("core", all)
	asked := g.allDue()
	saved := g.saved()
	if len(saved) != 28 {
		t.Fatalf("the store holds %d topics, want 28", len(saved))
	}
	threads, names := map[int64]bool{}, map[string]bool{}
	for _, topic := range saved {
		threads[topic.Thread], names[topic.Name] = true, true
	}
	if len(threads) != 28 || len(names) != 28 {
		t.Errorf("%d threads and %d names for 28 terminals", len(threads), len(names))
	}
	// 16 of the first 40 calls failed, so 28 topics take 44 calls, and no more.
	if len(asked) != 44 {
		t.Errorf("Telegram was asked %d times, want 44", len(asked))
	}
	g.later(time.Hour)
	same(t, "afterwards", g.allDue(), nil)
}

func TestATerminalThatEndsWhileItsTopicIsMadeLosesItRightAfter(t *testing.T) {
	g := newRig(t)
	g.bot.during = func(call string) {
		if strings.HasPrefix(call, "create") {
			g.k.Ended("core", "t7")
		}
	}
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.allDue(), []string{"create 1 · api / zsh @mbp", "delete 101"})
	if got := g.saved(); len(got) != 0 {
		t.Errorf("the store still holds %+v", got)
	}
}

func TestATerminalThatEndedBeforeItsTopicWasMadeGetsNone(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 2")})
	g.k.Ended("core", "t8")
	same(t, "asked", g.allDue(), []string{"create 1 · api / zsh @mbp"})
}

func TestATerminalSeenAgainAfterItEndedKeepsItsTopic(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	g.k.Seen(term)
	g.allDue()
	g.k.Ended("core", "t7")
	g.k.Seen(term) // herdr started it again before the topic was deleted
	same(t, "asked", g.allDue(), nil)
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 101 {
		t.Errorf("Thread = %d, %v, want 101", thread, ok)
	}
}

func TestATerminalThatIsNoTabAnyMoreKeepsItsTopic(t *testing.T) {
	g := newRig(t)
	term := tab("t7", 1, "api / 1")
	g.k.Seen(term)
	g.allDue()
	term.Window, term.Where = false, "api / 9"
	g.k.Seen(term)
	same(t, "asked", g.allDue(), []string{"rename 101 9 · api / zsh @mbp"})
}

func TestASaveThatFailsIsLoggedAndDoesNotStopTheKeeper(t *testing.T) {
	g := newRig(t)
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	good := g.store.Path
	g.store.Path = filepath.Join(file, "topics.json") // its folder is a file
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.allDue(), []string{"create 1 · api / zsh @mbp"})
	if !strings.Contains(g.log(), "not saved") {
		t.Errorf("the failed save was not logged: %q", g.log())
	}
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 101 {
		t.Errorf("Thread = %d, %v: the keeper lost what it could not save", thread, ok)
	}
	// With the next change everything is saved, the earlier topic too.
	g.store.Path = good
	g.k.Seen(tab("t8", 2, "api / 2"))
	g.allDue()
	if got := g.saved(); len(got) != 2 {
		t.Errorf("the store holds %+v, want both topics", got)
	}
}

func TestThreadGivesTheTopicOfTheLiveTerminalAtAnAddress(t *testing.T) {
	g := newRig(t)
	g.k.Seen(tab("t7", 1, "api / 1"))
	if _, ok := g.k.Thread("core", "t7"); ok {
		t.Error("a topic is known before it was made")
	}
	g.allDue()
	if thread, ok := g.k.Thread("core", "t7"); !ok || thread != 101 {
		t.Errorf("Thread = %d, %v, want 101", thread, ok)
	}
	if _, ok := g.k.Thread("core", "t8"); ok {
		t.Error("an address nobody saw has a topic")
	}
	if _, ok := g.k.Thread("tui", "t7"); ok {
		t.Error("the same address of another source has a topic")
	}
	g.k.Ended("core", "t7")
	if _, ok := g.k.Thread("core", "t7"); ok {
		t.Error("an ended terminal has a topic, though it is about to be deleted")
	}
}

func TestRunDoesWhatIsDueUntilItsContextEnds(t *testing.T) {
	g := newRig(t)
	g.k.Now = nil // the real clock
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { g.k.Run(ctx); close(done) }()
	g.k.Seen(tab("t7", 1, "api / 1"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := g.k.Thread("core", "t7"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the topic was never made")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not end with its context")
	}
}

func TestOpenSaysWhyAStateFileCannotBeUsed(t *testing.T) {
	s := storeIn(t)
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path, []byte("topics!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k, err := Open(&fakeBot{}, s, "mbp", nil); err == nil || k != nil || !strings.Contains(err.Error(), s.Path) {
		t.Errorf("Open = %v, %v, want an error that names the file", k, err)
	}
}

func TestAKeeperWorksWithoutALog(t *testing.T) {
	k, err := Open(&fakeBot{fail: []error{errors.New("no route to host")}}, storeIn(t), "mbp", nil)
	if err != nil {
		t.Fatal(err)
	}
	k.Seen(tab("t7", 0, "api / 1"))
	k.Seen(tab("t7", 1, "api / 1"))
	k.step(context.Background()) // fails, and has nowhere to say so
}

// setup is the setup of a keeper: it counts its runs and answers what it is told to.
type setup struct {
	runs   int
	before map[string]bool // the settings it changed, each with what it was
	err    error
}

func (s *setup) run(context.Context) (map[string]bool, error) {
	s.runs++
	return s.before, s.err
}

func TestNoTopicCallGoesOutBeforeTheSetupWorked(t *testing.T) {
	g := newRig(t)
	su := &setup{err: errors.New("no route to host")}
	g.k.Setup = su.run
	g.k.Seen(tab("t7", 1, "api / 1"))
	same(t, "asked", g.settle(), nil)
	if _, wait := g.k.step(context.Background()); su.runs != 1 || wait != retryFirst {
		t.Errorf("the setup ran %d times and is tried again in %s, want once and %s", su.runs, wait, retryFirst)
	}
	if !strings.Contains(g.log(), "no route to host") {
		t.Errorf("the failed setup was not logged: %q", g.log())
	}
	su.err = refusal("setMySettings") // a refusal waits like any failure: without topic mode nothing else can work
	g.later(retryFirst)
	same(t, "asked", g.settle(), nil)
	if _, wait := g.k.step(context.Background()); su.runs != 2 || wait != 2*retryFirst {
		t.Errorf("the setup ran %d times and is tried again in %s, want twice and %s", su.runs, wait, 2*retryFirst)
	}
	su.err = nil
	g.later(2 * retryFirst)
	same(t, "once it worked", g.settle(), []string{"create 1 · api / zsh @mbp"})
	g.k.Ended("core", "t7")
	g.allDue()
	if su.runs != 3 {
		t.Errorf("the setup ran %d times, want 3: not again once it worked", su.runs)
	}
}

func TestWhatTheSetupChangedIsKeptAcrossRestartsAndSaves(t *testing.T) {
	g := newRig(t)
	g.k.Setup = (&setup{before: map[string]bool{"has_topics_enabled": false, "has_topic_sidebar": false}}).run
	g.settle()
	first := map[string]bool{"has_topics_enabled": false, "has_topic_sidebar": false}
	if got := g.state().Before; !maps.Equal(got, first) {
		t.Fatalf("the store says the settings were %v, want %v", got, first)
	}
	if !strings.Contains(g.log(), "has_topic_sidebar") {
		t.Errorf("what was changed was not logged: %q", g.log())
	}
	// What a setting was before herdr-push first changed it is what counts:
	// a later start that has to set it again does not know better.
	all := map[string]bool{"has_topics_enabled": false, "has_topic_sidebar": false, "allows_users_to_create_topics": true}
	for _, start := range []struct {
		what   string
		before map[string]bool
	}{
		{"a start that changes one more, and one again", map[string]bool{"allows_users_to_create_topics": true, "has_topic_sidebar": true}},
		{"a start that finds all of it as needed", nil},
	} {
		k, err := Open(g.bot, g.store, "mbp", nil)
		if err != nil {
			t.Fatal(err)
		}
		k.Setup = (&setup{before: start.before}).run
		k.step(context.Background())
		k.Seen(tab("t7", 1, "api / 1"))
		k.step(context.Background()) // makes a topic, and saves
		if got := g.state(); !maps.Equal(got.Before, all) || len(got.Topics) != 1 {
			t.Errorf("%s: the store holds %+v, want one topic and %v", start.what, got, all)
		}
	}
}

// heard collects what a Clear says.
type heard struct{ lines []string }

func (h *heard) logf(format string, args ...any) {
	h.lines = append(h.lines, fmt.Sprintf(format, args...))
}

// clearing returns a bot, a store that holds state, and an ear for a Clear.
func clearing(t *testing.T, state State) (*fakeBot, *Store, *heard) {
	t.Helper()
	store := storeIn(t)
	if err := store.Save(state); err != nil {
		t.Fatal(err)
	}
	return &fakeBot{}, store, &heard{}
}

var twoTopics = State{
	Topics: []Topic{{ID: "core/t7@1", Thread: 101, Name: "1 · api / zsh @mbp"}, {ID: "core/t8@2", Thread: 102, Name: "2 · api / zsh @mbp"}},
	Before: map[string]bool{"has_topics_enabled": false, "allows_users_to_create_topics": true},
}

func TestClearDeletesEveryTopicAndSetsTheSettingsBack(t *testing.T) {
	bot, store, said := clearing(t, twoTopics)
	got, err := Clear(context.Background(), bot, store, said.logf)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Cleared{Topics: 2, Restored: twoTopics.Before}); !reflect.DeepEqual(got, want) {
		t.Errorf("Clear = %+v, want %+v", got, want)
	}
	same(t, "asked", bot.asked(), []string{"delete 101", "delete 102", "restore allows_users_to_create_topics=true,has_topics_enabled=false"})
	if _, err := os.Stat(store.Path); !os.IsNotExist(err) {
		t.Errorf("the state file is still there: %v", err)
	}
	if text := strings.Join(said.lines, "\n"); !strings.Contains(text, "1 · api / zsh") || !strings.Contains(text, "allows_users_to_create_topics") {
		t.Errorf("Clear did not say what it deleted and set back: %q", text)
	}
}

func TestClearKeepsWhatItCouldNotDeleteAndLeavesTheSettingsAlone(t *testing.T) {
	bot, store, said := clearing(t, twoTopics)
	bot.fail = []error{nil, errors.New("no route to host")}
	got, err := Clear(context.Background(), bot, store, said.logf)
	if err == nil || !strings.Contains(err.Error(), "no route to host") || got.Topics != 1 || len(got.Restored) != 0 {
		t.Errorf("Clear = %+v, %v, want one deleted and the failure", got, err)
	}
	// Nobody knows what deleting a topic does once topic mode is off.
	same(t, "asked", bot.asked(), []string{"delete 101", "delete 102"})
	state, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := (State{Topics: twoTopics.Topics[1:], Before: twoTopics.Before}); !reflect.DeepEqual(state, want) {
		t.Errorf("the store holds %+v\n  want %+v", state, want)
	}
}

func TestClearTakesATopicThatIsGoneAsDeleted(t *testing.T) {
	bot, store, said := clearing(t, twoTopics)
	bot.fail = []error{fmt.Errorf("%w: gone", notify.ErrNoTopic)}
	got, err := Clear(context.Background(), bot, store, said.logf)
	if err != nil || got.Topics != 2 {
		t.Errorf("Clear = %+v, %v, want both gone", got, err)
	}
}

func TestClearWaitsOutARefusalForSendingTooMuch(t *testing.T) {
	bot, store, said := clearing(t, twoTopics)
	bot.fail = []error{&notify.RateLimited{Method: "deleteForumTopic", After: 20 * time.Millisecond}}
	started := time.Now()
	got, err := Clear(context.Background(), bot, store, said.logf)
	if err != nil || got.Topics != 2 {
		t.Fatalf("Clear = %+v, %v, want both gone", got, err)
	}
	same(t, "asked", bot.asked()[:3], []string{"delete 101", "delete 101", "delete 102"})
	if waited := time.Since(started); waited < 20*time.Millisecond {
		t.Errorf("waited %s, want the 20ms Telegram asked for", waited)
	}
}

func TestClearEndsWithItsContextWhileItWaits(t *testing.T) {
	bot, store, said := clearing(t, twoTopics)
	bot.fail = []error{&notify.RateLimited{Method: "deleteForumTopic", After: time.Hour}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	got, err := Clear(ctx, bot, store, said.logf)
	if !errors.Is(err, context.DeadlineExceeded) || got.Topics != 0 {
		t.Errorf("Clear = %+v, %v, want nothing deleted and the end of the context", got, err)
	}
	if state, _ := store.Load(); len(state.Topics) != 2 {
		t.Errorf("the store holds %+v, want both topics still", state)
	}
}

func TestClearKeepsTheRecordOfASettingItCouldNotSetBack(t *testing.T) {
	bot, store, said := clearing(t, State{Before: map[string]bool{"has_topics_enabled": false}})
	bot.fail = []error{errors.New("no route to host")}
	got, err := Clear(context.Background(), bot, store, said.logf)
	if err == nil || len(got.Restored) != 0 {
		t.Errorf("Clear = %+v, %v, want the failure and nothing set back", got, err)
	}
	if state, _ := store.Load(); !maps.Equal(state.Before, map[string]bool{"has_topics_enabled": false}) {
		t.Errorf("the store holds %+v, want the record kept for the next try", state)
	}
}

func TestClearWithNothingToClearAsksNothing(t *testing.T) {
	bot, store := &fakeBot{}, storeIn(t)
	got, err := Clear(context.Background(), bot, store, nil)
	if err != nil || got.Topics != 0 || len(got.Restored) != 0 {
		t.Errorf("Clear = %+v, %v, want nothing done", got, err)
	}
	same(t, "asked", bot.asked(), nil)
}

func TestClearSaysWhyAStateFileCannotBeUsed(t *testing.T) {
	store := storeIn(t)
	if err := os.MkdirAll(filepath.Dir(store.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.Path, []byte("topics!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Clear(context.Background(), &fakeBot{}, store, nil); err == nil || !strings.Contains(err.Error(), store.Path) {
		t.Errorf("Clear = %v, want an error that names the file", err)
	}
}

// A topic names its terminal: what is asked in a topic is asked of the
// terminal that lives there now, as herdr last told of it.
func TestATopicNamesItsTerminal(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1"), tab("t8", 2, "api / 2")})
	g.allDue()
	got, ok := g.k.TerminalOf(102)
	if !ok || got.ID() != "core/t8@2" || got.Where != "api / 2" {
		t.Errorf("topic 102 names %+v, %v; want the terminal core/t8@2", got, ok)
	}
	claude := tab("t8", 2, "api / 2")
	claude.App, claude.State, claude.OwnFront = "claude-code", "working", false
	g.k.Seen(claude)
	if got, ok := g.k.TerminalOf(102); !ok || got.App != "claude-code" {
		t.Errorf("topic 102 names %+v, %v; want the terminal as it was last seen", got, ok)
	}
	if got, ok := g.k.TerminalOf(999); ok {
		t.Errorf("a topic nobody made names %+v", got)
	}
	if got, ok := g.k.TerminalOf(0); ok {
		t.Errorf("the chat outside the topics names %+v", got)
	}
}

// A terminal that has ended is asked nothing more, though its topic is
// still there until Telegram has deleted it.
func TestATopicOfATerminalThatEndedNamesNone(t *testing.T) {
	g := newRig(t)
	g.k.Listed("core", []herdr.Terminal{tab("t7", 1, "api / 1")})
	g.allDue()
	g.k.Ended("core", "t7")
	if got, ok := g.k.TerminalOf(101); ok {
		t.Errorf("the topic of an ended terminal names %+v", got)
	}
}

// A topic from an earlier run names no terminal before herdr has told of
// it: what the store holds is an address, and who lives there now is not
// known yet.
func TestATopicFromTheStoreNamesNoTerminalBeforeItIsSeen(t *testing.T) {
	g := newRig(t, Topic{ID: "core/t7@1", Thread: 55, Name: "1 · api / zsh @mbp"})
	if got, ok := g.k.TerminalOf(55); ok {
		t.Errorf("a topic names %+v before its terminal was seen", got)
	}
	g.k.Seen(tab("t7", 1, "api / 1"))
	if got, ok := g.k.TerminalOf(55); !ok || got.ID() != "core/t7@1" {
		t.Errorf("topic 55 names %+v, %v; want core/t7@1 once it was seen", got, ok)
	}
	// Another terminal has the address now: the topic is the old one's.
	g.k.Seen(tab("t7", 9, "api / 1"))
	if got, ok := g.k.TerminalOf(55); ok {
		t.Errorf("the topic of a terminal whose address went to another names %+v", got)
	}
}
