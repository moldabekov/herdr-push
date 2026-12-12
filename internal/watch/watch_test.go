package watch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moldabekov/herdr-push/internal/cells"
	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
)

func TestEvent(t *testing.T) {
	cases := []struct{ prev, cur, want string }{
		{"working", "blocked", "blocked"},
		{"idle", "blocked", "blocked"},
		{"working", "done", "done"},
		{"working", "idle", "done"}, // a finished turn seen while watching the pane
		{"blocked", "idle", "done"},
		{"done", "idle", ""}, // the same turn, already told
		{"", "idle", ""},
		{"idle", "working", ""},
		{"working", "error", "error"},
		{"blocked", "blocked", ""},
		{"working", "", ""},
	}
	for _, c := range cases {
		if got := Event(c.prev, c.cur); got != c.want {
			t.Errorf("Event(%q, %q) = %q, want %q", c.prev, c.cur, got, c.want)
		}
	}
}

func agent(addr, state string) herdr.Agent {
	return herdr.Agent{Source: "core", Address: addr, App: "claude-code", Where: "api / 1", State: state}
}

// An agent that waits for someone is always told: when it starts to wait,
// and when it already waits the first time it is seen, at the start as well
// as later. Without that, nothing could answer a prompt that was up before
// herdr-push started. Everything else seen for the first time stays quiet:
// it would replay what is already on screen.
func TestObserveAnnouncesWhatWaitsAndIgnoresRepeats(t *testing.T) {
	now := time.Unix(1000, 0)
	w := &Watcher{Cooldown: 10 * time.Second, Now: func() time.Time { return now }}
	for _, state := range []string{"working", "done", "idle", "error"} {
		if ev := w.Observe(agent("s-"+state, state), true); ev != "" {
			t.Errorf("the first snapshot told %q for an agent that is %s", ev, state)
		}
	}
	if ev := w.Observe(agent("t1", "blocked"), true); ev != "blocked" {
		t.Fatalf("an agent that waits in the first snapshot = %q, want blocked", ev)
	}
	// The same prompt reported again is not news, in an event or a snapshot.
	if ev := w.Observe(agent("t1", "blocked"), false); ev != "" {
		t.Fatalf("the same blocked state notified again: %q", ev)
	}
	if ev := w.Observe(agent("t1", "blocked"), true); ev != "" {
		t.Fatalf("the same blocked state in a later snapshot notified again: %q", ev)
	}
	if ev := w.Observe(agent("t1", "working"), false); ev != "" {
		t.Fatalf("working notified %q", ev)
	}
	if ev := w.Observe(agent("t1", "blocked"), false); ev != "blocked" {
		t.Fatalf("blocked = %q", ev)
	}
	// An agent first seen mid-stream notifies only when it already waits.
	if ev := w.Observe(agent("t2", "done"), false); ev != "" {
		t.Fatalf("new done agent notified %q", ev)
	}
	if ev := w.Observe(agent("t3", "blocked"), false); ev != "blocked" {
		t.Fatalf("new blocked agent = %q", ev)
	}
}

// Each prompt is a question the person has not seen. The cooldown must not
// swallow one that comes seconds after the last, as a second permission
// request does once the first is answered.
func TestEveryNewPromptNotifiesWhateverTheCooldown(t *testing.T) {
	now := time.Unix(1000, 0)
	w := &Watcher{Cooldown: 10 * time.Second, Now: func() time.Time { return now }}
	w.Observe(agent("t1", "working"), true)
	if ev := w.Observe(agent("t1", "blocked"), false); ev != "blocked" {
		t.Fatalf("the first prompt = %q", ev)
	}
	now = now.Add(3 * time.Second)
	w.Observe(agent("t1", "working"), false)
	if ev := w.Observe(agent("t1", "blocked"), false); ev != "blocked" {
		t.Fatalf("a second prompt 3 s after the first = %q, want blocked", ev)
	}
}

// An agent can go from one question to the next without leaving blocked.
func TestADifferentQuestionWhileStillBlockedNotifies(t *testing.T) {
	w := &Watcher{Cooldown: 10 * time.Second}
	first := agent("t1", "blocked")
	first.Kind, first.Msg = "permission", "Run ls?"
	second := first
	second.Msg = "Run rm -rf build?"
	w.Observe(agent("t1", "working"), true)
	if ev := w.Observe(first, false); ev != "blocked" {
		t.Fatalf("the first question = %q", ev)
	}
	if ev := w.Observe(first, false); ev != "" {
		t.Fatalf("the same question reported twice notified %q", ev)
	}
	if ev := w.Observe(second, false); ev != "blocked" {
		t.Fatalf("a different question = %q, want blocked", ev)
	}
}

func TestTheCooldownQuietsAFinishThatRepeats(t *testing.T) {
	now := time.Unix(1000, 0)
	w := &Watcher{Cooldown: 10 * time.Second, Now: func() time.Time { return now }}
	w.Observe(agent("t1", "working"), true)
	if ev := w.Observe(agent("t1", "done"), false); ev != "done" {
		t.Fatalf("done = %q", ev)
	}
	w.Observe(agent("t1", "working"), false)
	if ev := w.Observe(agent("t1", "done"), false); ev != "" {
		t.Fatalf("done again within the cooldown notified %q", ev)
	}
	now = now.Add(11 * time.Second)
	w.Observe(agent("t1", "working"), false)
	if ev := w.Observe(agent("t1", "done"), false); ev != "done" {
		t.Fatalf("done after the cooldown = %q", ev)
	}
}

// scriptedBackend plays one list of observations per Watch call and then
// reports the stream as ended, the way hc events ends when the core restarts.
// Once the lists run out, Watch waits for ctx.
type scriptedBackend struct {
	fakeBackend
	mu    sync.Mutex
	runs  [][]observation
	calls int
	stay  bool // keep the stream open after a list instead of ending it
}

type observation struct {
	a       herdr.Agent
	initial bool
}

func (s *scriptedBackend) Watch(ctx context.Context, obs herdr.Observer) error {
	s.mu.Lock()
	n := s.calls
	s.calls++
	s.mu.Unlock()
	if n >= len(s.runs) {
		<-ctx.Done()
		return ctx.Err()
	}
	for _, o := range s.runs[n] {
		obs(o.a, o.initial)
	}
	if s.stay {
		<-ctx.Done()
		return ctx.Err()
	}
	return errors.New("stream ended")
}

// The stream restarts from a snapshot after the core restarts or the
// subscriber falls behind. A prompt that appeared in between still waits for
// someone, so the new snapshot must announce it. A prompt that was announced
// before is not announced again.
func TestAPromptThatAppearedWhileReconnectingIsAnnounced(t *testing.T) {
	b := &scriptedBackend{runs: [][]observation{
		{{agent("t1", "working"), true}, {agent("t2", "blocked"), true}}, // the first snapshot
		{{agent("t1", "blocked"), true}, {agent("t2", "blocked"), true}, {agent("t3", "blocked"), true}},
	}}
	n := &fakeNotifier{name: "all"}
	w := &Watcher{
		Backends: []herdr.Backend{b},
		Targets:  []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:     func(string, ...any) {},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go w.Run(ctx)
	got := func() []string {
		n.mu.Lock()
		defer n.mu.Unlock()
		var out []string
		for _, m := range n.got {
			out = append(out, m.Event+" "+m.Address)
		}
		sort.Strings(out)
		return out
	}
	for len(got()) < 3 {
		select {
		case <-ctx.Done():
			t.Fatalf("notified %v, want the prompts of t1, t2 and t3", got())
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(50 * time.Millisecond) // anything wrongly announced would arrive by now
	if g := strings.Join(got(), ", "); g != "blocked t1, blocked t2, blocked t3" {
		t.Errorf("notified %q, want each prompt once (t2 waited in both snapshots)", g)
	}
}

// A revision names one status of one agent. A reply made for an older
// status must be told apart from one made for the current status, even when
// both are "blocked".
func TestTheRevisionChangesWithTheStatusAndOnlyWithIt(t *testing.T) {
	w := &Watcher{}
	rev := func() uint64 {
		_, r, ok := w.Agent("core/t1")
		if !ok {
			t.Fatal("the agent is not known")
		}
		return r
	}
	w.Observe(agent("t1", "working"), true)
	working := rev()
	w.Observe(agent("t1", "working"), false)
	if rev() != working {
		t.Error("the same status reported again changed the revision")
	}
	first := agent("t1", "blocked")
	first.Msg = "Run ls?"
	w.Observe(first, false)
	asked := rev()
	if asked == working {
		t.Error("going from working to blocked kept the revision")
	}
	renamed := first
	renamed.Title = "A new title"
	w.Observe(renamed, false)
	if rev() != asked {
		t.Error("a new title changed the revision: the prompt is the same")
	}
	second := first
	second.Msg = "Run rm -rf build?"
	w.Observe(second, false)
	if rev() == asked {
		t.Error("a different question kept the revision of the first")
	}
}

// After the watcher lost a backend's stream nobody knows what happened in
// between: an agent that still waits may ask something new that reads the
// same. Its revision changes, so nothing made for the earlier prompt can
// answer this one.
func TestLosingTheStreamChangesTheRevisionOfItsAgents(t *testing.T) {
	core := &scriptedBackend{runs: [][]observation{{{agent("t1", "blocked"), true}}}}
	w := &Watcher{Backends: []herdr.Backend{core}, Logf: func(string, ...any) {}}
	other := herdr.Agent{Source: "tui", Address: "w1:p1", State: "blocked"}
	w.Observe(other, true)
	_, otherBefore, _ := w.Agent(other.Key())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go w.Run(ctx)
	// The first run shows t1 and ends; the second waits for ctx.
	for {
		core.mu.Lock()
		again := core.calls >= 2
		core.mu.Unlock()
		if again {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the watcher never reconnected")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, rev, _ := w.Agent("core/t1"); rev != 2 {
		t.Errorf("revision of core/t1 after the stream was lost = %d, want 2 (it was 1)", rev)
	}
	if _, rev, _ := w.Agent(other.Key()); rev != otherBefore {
		t.Error("losing the core stream changed the revision of an agent of another backend")
	}
}

// A backend may show every agent again without having lost anything: the
// herdr TUI subscribes anew whenever a pane opens or closes. That is no
// reason to doubt a prompt, so the revision stays.
func TestSeeingAnAgentAgainInASnapshotKeepsItsRevision(t *testing.T) {
	w := &Watcher{}
	w.Observe(agent("t1", "blocked"), true)
	_, before, _ := w.Agent("core/t1")
	if ev := w.Observe(agent("t1", "blocked"), true); ev != "" {
		t.Errorf("the same prompt in a later snapshot notified %q", ev)
	}
	if _, after, _ := w.Agent("core/t1"); after != before {
		t.Errorf("the revision went from %d to %d for a snapshot that shows the same", before, after)
	}
}

// The revision is taken when the status is seen, not when the notification
// goes out: the screen is read in between, and the agent may have moved on.
func TestANotificationCarriesTheRevisionOfTheStatusItTells(t *testing.T) {
	b := &scriptedBackend{stay: true, runs: [][]observation{{{agent("t1", "working"), true}, {agent("t1", "blocked"), false}}}}
	got := make(chan Delivery, 1)
	w := &Watcher{
		Backends: []herdr.Backend{b},
		Targets:  []Target{{Notifier: &fakeNotifier{name: "all"}, Wants: func(string) bool { return true }}},
		OnSent:   func(d Delivery) { got <- d },
		Logf:     func(string, ...any) {},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go w.Run(ctx)
	select {
	case d := <-got:
		_, rev, _ := w.Agent("core/t1")
		if d.Rev == 0 || d.Rev != rev {
			t.Errorf("the delivery has revision %d, the agent %d", d.Rev, rev)
		}
	case <-ctx.Done():
		t.Fatal("nothing was delivered")
	}
}

type fakeBackend struct {
	screen  string
	readErr error
	mu      sync.Mutex
	read    []int // the number of lines each Read asked for
}

func (f *fakeBackend) Name() string                                { return "core" }
func (f *fakeBackend) Available(context.Context) bool              { return true }
func (f *fakeBackend) Watch(context.Context, herdr.Observer) error { return nil }
func (f *fakeBackend) Read(_ context.Context, _ string, lines int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = append(f.read, lines)
	return f.screen, f.readErr
}

// A screen that cannot be read must not hold the notification back, and
// must not pass unnoticed either. What came with the error is not sent: it
// may be half a screen.
func TestAScreenThatCannotBeReadIsLoggedAndLeftOut(t *testing.T) {
	n := &fakeNotifier{name: "all"}
	var logged []string
	w := &Watcher{
		ScreenLines: 5,
		Targets:     []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:        func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
	}
	b := &fakeBackend{screen: "half a scr", readErr: errors.New("hc read: timed out")}
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 1)
	if len(n.got) != 1 || n.got[0].Screen != "" {
		t.Fatalf("sent %+v, want one notification without a screen", n.got)
	}
	if all := strings.Join(logged, "\n"); !strings.Contains(all, "hc read: timed out") || !strings.Contains(all, "core/t1") {
		t.Errorf("log = %q, want the read error and the agent", all)
	}
}

// answerable is a notifier whose messages can be answered for some agents,
// as the Telegram bot with replies on.
type answerable struct {
	fakeNotifier
	addresses map[string]bool
}

func (a *answerable) Answers(address string) bool { return a.addresses[address] }

func numbered(n int) string {
	var lines []string
	for i := 1; i <= n; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	return strings.Join(lines, "\n")
}

// screen_lines says how much of a screen may leave the machine, and people
// set it low for services they share. Only a service that can answer a
// prompt needs more: the choices must be on its message, or a person answers
// without having seen them. So a prompt is read taller for that service
// alone, and everything else gets screen_lines and no more.
func TestOnlyAServiceThatCanAnswerGetsTheTallerScreenOfAPrompt(t *testing.T) {
	bot := &answerable{fakeNotifier: fakeNotifier{name: "bot"}, addresses: map[string]bool{"t1": true}}
	shared := &fakeNotifier{name: "shared"}
	w := &Watcher{
		ScreenLines: 5,
		Targets: []Target{
			{Notifier: bot, Wants: func(string) bool { return true }},
			{Notifier: shared, Wants: func(string) bool { return true }},
		},
		Logf: func(string, ...any) {},
	}
	b := &fakeBackend{screen: numbered(30)}
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 1)
	if len(b.read) != 1 || b.read[0] != 30 {
		t.Fatalf("lines read = %v, want one read of 30", b.read)
	}
	if got := strings.Count(bot.got[0].Screen, "\n") + 1; got != 30 {
		t.Errorf("the service that can answer got %d lines, want 30", got)
	}
	if got := shared.got[0].Screen; got != "line 26\nline 27\nline 28\nline 29\nline 30" {
		t.Errorf("the shared service got %q, want the last 5 lines and no more", got)
	}
	// A finished turn is not a prompt, and an agent the bot does not answer
	// for (another machine) has no choices to show.
	w.Notify(context.Background(), b, agent("t1", "done"), "done", 2)
	w.Notify(context.Background(), b, agent("prod/t9", "blocked"), "blocked", 1)
	if len(b.read) != 3 || b.read[1] != 5 || b.read[2] != 5 {
		t.Errorf("lines read = %v, want 5 for a finished turn and 5 for an agent nobody can answer", b.read)
	}
}

// Without a service that can answer, no setting but screen_lines decides.
func TestWithoutAServiceThatCanAnswerAPromptIsReadAsScreenLinesSays(t *testing.T) {
	n := &fakeNotifier{name: "all"}
	w := &Watcher{
		ScreenLines: 5,
		Targets:     []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:        func(string, ...any) {},
	}
	b := &fakeBackend{screen: "x"}
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 1)
	if len(b.read) != 1 || b.read[0] != 5 {
		t.Errorf("lines read = %v, want exactly screen_lines = 5", b.read)
	}
	// screen_lines = 0 means no screen leaves the machine, prompt or not.
	w.ScreenLines = 0
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 2)
	if len(b.read) != 1 {
		t.Errorf("a screen was read with screen_lines = 0: %v", b.read)
	}
	if got := n.got[1].Screen; got != "" {
		t.Errorf("a screen was sent with screen_lines = 0: %q", got)
	}
}

func (f *fakeBackend) Send(context.Context, string, string, bool) error { return nil }
func (f *fakeBackend) Keys(context.Context, string, []string) error     { return nil }

type fakeNotifier struct {
	name string
	mu   sync.Mutex
	got  []notify.Message
}

func (f *fakeNotifier) Name() string { return f.name }
func (f *fakeNotifier) Send(_ context.Context, m notify.Message) (notify.Sent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, m)
	return notify.Sent{ID: "42"}, nil
}

func TestNotifySendsToTheTargetsThatWantTheEvent(t *testing.T) {
	all, blockedOnly := &fakeNotifier{name: "all"}, &fakeNotifier{name: "blocked"}
	var mu sync.Mutex
	var sent []string
	w := &Watcher{
		ScreenLines: 5,
		Targets: []Target{
			{Notifier: all, Wants: func(string) bool { return true }},
			{Notifier: blockedOnly, Wants: func(ev string) bool { return ev == "blocked" }},
		},
		OnSent: func(d Delivery) {
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, fmt.Sprintf("%s:%s:%s:rev%d:%s", d.Notifier.Name(), d.Sent.ID, d.Agent.Key(), d.Rev, d.Message.Event))
			if d.Message.Screen != "Allow?\n1. Yes" {
				t.Errorf("the delivery lost the screen it showed: %q", d.Message.Screen)
			}
		},
		Logf: func(string, ...any) {},
	}
	b := &fakeBackend{screen: "Allow?\n1. Yes"}
	w.Notify(context.Background(), b, agent("t1", "done"), "done", 4)
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 5)
	if len(all.got) != 2 || len(blockedOnly.got) != 1 || blockedOnly.got[0].Event != "blocked" {
		t.Fatalf("all got %d, blocked-only got %+v", len(all.got), blockedOnly.got)
	}
	if all.got[0].Screen != "Allow?\n1. Yes" || all.got[0].Where != "api / 1" {
		t.Errorf("message = %+v", all.got[0])
	}
	// A reply is matched to the prompt a notification showed, so each
	// delivery carries the agent's revision at that moment.
	// The services of one event are served side by side, in no order.
	sort.Strings(sent)
	want := []string{"all:42:core/t1:rev4:done", "all:42:core/t1:rev5:blocked", "blocked:42:core/t1:rev5:blocked"}
	if strings.Join(sent, " ") != strings.Join(want, " ") {
		t.Errorf("OnSent calls = %v, want %v", sent, want)
	}
}

func TestQuickTurnsStayQuiet(t *testing.T) {
	now := time.Unix(1000, 0)
	w := &Watcher{MinWorking: 30 * time.Second, Now: func() time.Time { return now }}
	w.Observe(agent("t1", "idle"), true)
	w.Observe(agent("t1", "working"), false)
	now = now.Add(5 * time.Second)
	if ev := w.Observe(agent("t1", "idle"), false); ev != "" {
		t.Fatalf("a 5 s turn notified %q", ev)
	}
	w.Observe(agent("t1", "working"), false)
	now = now.Add(20 * time.Second)
	if ev := w.Observe(agent("t1", "blocked"), false); ev != "blocked" {
		t.Fatalf("blocked must always notify, got %q", ev)
	}
	now = now.Add(20 * time.Second) // 40 s since the turn began, waiting included
	w.Observe(agent("t1", "working"), false)
	if ev := w.Observe(agent("t1", "done"), false); ev != "done" {
		t.Fatalf("a 40 s turn = %q", ev)
	}
	// A turn already running when herdr-push started has no known start: it notifies.
	w.Observe(agent("t2", "working"), true)
	if ev := w.Observe(agent("t2", "done"), false); ev != "done" {
		t.Fatalf("a turn of unknown length = %q", ev)
	}
}

// refusing is a service that refuses messages for sending too much, as
// Telegram does: once for each wait in refuse, then it takes them.
type refusing struct {
	fakeNotifier
	refuse []time.Duration
	always bool            // refuse every message, asking for no time at all
	before func()          // called when a send starts
	budget []time.Duration // the time each send was given
}

func (r *refusing) Send(ctx context.Context, m notify.Message) (notify.Sent, error) {
	if r.before != nil {
		r.before()
	}
	r.mu.Lock()
	deadline, _ := ctx.Deadline()
	r.budget = append(r.budget, time.Until(deadline))
	if r.always {
		r.mu.Unlock()
		return notify.Sent{}, &notify.RateLimited{Method: "sendMessage"}
	}
	if len(r.refuse) > 0 {
		wait := r.refuse[0]
		r.refuse = r.refuse[1:]
		r.mu.Unlock()
		return notify.Sent{}, &notify.RateLimited{Method: "sendMessage", After: wait}
	}
	r.mu.Unlock()
	return r.fakeNotifier.Send(ctx, m)
}

func (f *fakeNotifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

// logbook collects log lines from several goroutines.
type logbook struct {
	mu    sync.Mutex
	lines []string
}

func (l *logbook) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logbook) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func everything(string) bool { return true }

// A notification that a service refuses for sending too much is the only
// message that can answer a prompt. It is sent again, with the time the
// service asked for on top of the usual time for a send.
func TestANotificationRefusedForSendingTooMuchIsSentAgain(t *testing.T) {
	bot := &refusing{fakeNotifier: fakeNotifier{name: "bot"}, refuse: []time.Duration{30 * time.Second}}
	var mu sync.Mutex
	var sent []Delivery
	w := &Watcher{
		Targets: []Target{{Notifier: bot, Wants: everything}},
		OnSent: func(d Delivery) {
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, d)
		},
		Logf: func(string, ...any) {},
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 7)
	if bot.count() != 1 {
		t.Fatalf("the service took %d messages, want 1", bot.count())
	}
	if len(sent) != 1 || sent[0].Rev != 7 || sent[0].Notifier.Name() != "bot" {
		t.Errorf("deliveries = %+v, want one from the bot with revision 7", sent)
	}
	if len(bot.budget) != 2 {
		t.Fatalf("the service was asked %d times, want 2", len(bot.budget))
	}
	if first := bot.budget[0]; first > 20*time.Second || first < 19*time.Second {
		t.Errorf("the first send was given %s, want 20s", first)
	}
	if second := bot.budget[1]; second > 50*time.Second || second < 49*time.Second {
		t.Errorf("the second send was given %s, want the 30s asked for and 20s to send", second)
	}
}

// A service that makes a message wait must not make the other services wait.
func TestAServiceThatRefusesDoesNotHoldUpTheOthers(t *testing.T) {
	other := &fakeNotifier{name: "other"}
	served := make(chan bool, 2)
	bot := &refusing{fakeNotifier: fakeNotifier{name: "bot"}, refuse: []time.Duration{30 * time.Second}}
	bot.before = func() {
		// Each time the bot is asked, the other service must get its message
		// without the bot having finished.
		deadline := time.Now().Add(2 * time.Second)
		for other.count() == 0 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		served <- other.count() == 1
	}
	w := &Watcher{
		Targets: []Target{{Notifier: bot, Wants: everything}, {Notifier: other, Wants: everything}},
		Logf:    func(string, ...any) {},
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if !<-served {
		t.Error("the other service got nothing while the bot was still being asked")
	}
	if bot.count() != 1 || other.count() != 1 {
		t.Errorf("the bot took %d messages and the other service %d, want 1 and 1", bot.count(), other.count())
	}
}

// Nobody wants a notification an hour late, and a service that refuses again
// and again is not asked for ever: the waits it asks for may add up to two
// minutes. What is given up is logged with the agent it was about.
func TestANotificationIsGivenUpWhenTheWaitsAddUpToTooMuch(t *testing.T) {
	for name, tc := range map[string]struct {
		bot   *refusing
		asked int
	}{
		"one wait of ten minutes": {&refusing{refuse: []time.Duration{10 * time.Minute}}, 1},
		"three waits of 50s":      {&refusing{refuse: []time.Duration{50 * time.Second, 50 * time.Second, 50 * time.Second}}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			tc.bot.name = "bot"
			var log logbook
			w := &Watcher{Targets: []Target{{Notifier: tc.bot, Wants: everything}}, Logf: log.logf}
			w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
			if tc.bot.count() != 0 {
				t.Errorf("the service took %d messages, want none", tc.bot.count())
			}
			if len(tc.bot.budget) != tc.asked {
				t.Errorf("the service was asked %d times, want %d", len(tc.bot.budget), tc.asked)
			}
			if got := log.String(); !strings.Contains(got, "gave up") || !strings.Contains(got, "core/t1") {
				t.Errorf("the log does not say what was given up: %q", got)
			}
		})
	}
}

// A service that refuses again and again, asking for little or no time each
// time, is handed a notification four times and no more. Every time it may
// try more than once itself, so more would be a flood of its own.
func TestAServiceThatAlwaysRefusesIsNotAskedForEver(t *testing.T) {
	bot := &refusing{fakeNotifier: fakeNotifier{name: "bot"}, always: true}
	var log logbook
	w := &Watcher{Targets: []Target{{Notifier: bot, Wants: everything}}, Logf: log.logf}
	done := make(chan struct{})
	go func() {
		w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the service is still being asked")
	}
	if !strings.Contains(log.String(), "gave up") {
		t.Errorf("the log does not say that it was given up: %q", log.String())
	}
	if len(bot.budget) != 4 {
		t.Errorf("the service was handed the notification %d times, want 4", len(bot.budget))
	}
}

// wholeScreen is a notifier that asks for the whole screen, as the Telegram bot
// does for its rich layout.
type wholeScreen struct {
	answerable
	full bool
}

func (f *wholeScreen) Full() bool { return f.full }

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// screen_lines says how much of a screen may leave the machine. A service
// that lays a notification out for reading needs the whole screen to find
// what the agent said in it. Only that service gets it.
func TestOnlyAServiceThatAsksGetsTheWholeScreen(t *testing.T) {
	rich := &wholeScreen{answerable: answerable{fakeNotifier: fakeNotifier{name: "rich"}}, full: true}
	shared := &fakeNotifier{name: "shared"}
	w := &Watcher{
		ScreenLines: 5,
		Targets: []Target{
			{Notifier: rich, Wants: func(string) bool { return true }},
			{Notifier: shared, Wants: func(string) bool { return true }},
		},
		Logf: func(string, ...any) {},
	}
	b := &fakeBackend{screen: numbered(100)}
	w.Notify(context.Background(), b, agent("t1", "done"), "done", 1)
	if len(b.read) != 1 || b.read[0] != notify.FullLines {
		t.Fatalf("lines read = %v, want one read of %d for all services", b.read, notify.FullLines)
	}
	if got := lineCount(rich.got[0].Full); got != 100 {
		t.Errorf("the service that asked got %d lines of the whole screen, want 100", got)
	}
	last5 := "line 96\nline 97\nline 98\nline 99\nline 100"
	if rich.got[0].Screen != last5 {
		t.Errorf("its screen_lines part = %q, want the last 5 lines", rich.got[0].Screen)
	}
	if shared.got[0].Full != "" || shared.got[0].Screen != last5 {
		t.Errorf("the shared service got Full %q and Screen %q; want no whole screen and the last 5 lines", shared.got[0].Full, shared.got[0].Screen)
	}
}

func TestWithScreenLinesZeroNobodyGetsAnyScreen(t *testing.T) {
	rich := &wholeScreen{answerable: answerable{fakeNotifier: fakeNotifier{name: "rich"}, addresses: map[string]bool{"t1": true}}, full: true}
	w := &Watcher{ScreenLines: 0, Targets: []Target{{Notifier: rich, Wants: func(string) bool { return true }}}, Logf: func(string, ...any) {}}
	b := &fakeBackend{screen: numbered(100)}
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 1)
	if len(b.read) != 0 || rich.got[0].Full != "" || rich.got[0].Screen != "" {
		t.Errorf("read %v, Full %q, Screen %q; screen_lines = 0 means no screen is read or sent", b.read, rich.got[0].Full, rich.got[0].Screen)
	}
}

// What a prompt's buttons are read from, and what an answer is later checked
// against, must not depend on who else listens or how a message is laid out.
func TestTheTallerScreenOfAPromptIsTheSameWithAndWithoutAFuller(t *testing.T) {
	var screens []string
	for _, full := range []bool{true, false} {
		bot := &wholeScreen{answerable: answerable{fakeNotifier: fakeNotifier{name: "bot"}, addresses: map[string]bool{"t1": true}}, full: full}
		w := &Watcher{ScreenLines: 5, Targets: []Target{{Notifier: bot, Wants: func(string) bool { return true }}}, Logf: func(string, ...any) {}}
		b := &fakeBackend{screen: numbered(100)}
		w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 1)
		if full != (bot.got[0].Full != "") {
			t.Errorf("full %v: whole screen of %d lines", full, lineCount(bot.got[0].Full))
		}
		screens = append(screens, bot.got[0].Screen)
	}
	if screens[0] != screens[1] || lineCount(screens[0]) != notify.MinPromptLines || !strings.HasSuffix(screens[0], "line 100") {
		t.Errorf("the prompt's screen is %d lines with the whole screen and %d without; want the same last %d",
			lineCount(screens[0]), lineCount(screens[1]), notify.MinPromptLines)
	}
}

func TestAServiceThatDoesNotTakeTheEventDoesNotMakeTheReadBigger(t *testing.T) {
	rich := &wholeScreen{answerable: answerable{fakeNotifier: fakeNotifier{name: "rich"}}, full: true}
	plain := &wholeScreen{answerable: answerable{fakeNotifier: fakeNotifier{name: "plain"}}, full: false}
	shared := &fakeNotifier{name: "shared"}
	w := &Watcher{
		ScreenLines: 5,
		Targets: []Target{
			{Notifier: rich, Wants: func(ev string) bool { return ev == "blocked" }},
			{Notifier: plain, Wants: func(string) bool { return true }},
			{Notifier: shared, Wants: func(string) bool { return true }},
		},
		Logf: func(string, ...any) {},
	}
	b := &fakeBackend{screen: numbered(100)}
	w.Notify(context.Background(), b, agent("t1", "done"), "done", 1)
	if len(b.read) != 1 || b.read[0] != 5 {
		t.Errorf("lines read = %v, want 5: nobody who takes this event asked for more", b.read)
	}
	if len(rich.got) != 0 || plain.got[0].Full != "" || shared.got[0].Full != "" {
		t.Error("nobody may get the whole screen here")
	}
}

// However many services take an event, and whatever each of them gets, the
// agent's screen is read once: two reads could show two different screens,
// and one message would carry choices another message never showed.
func TestTheScreenIsReadOnceForAllServices(t *testing.T) {
	rich := &wholeScreen{answerable: answerable{fakeNotifier: fakeNotifier{name: "rich"}, addresses: map[string]bool{"t1": true}}, full: true}
	bot := &answerable{fakeNotifier: fakeNotifier{name: "bot"}, addresses: map[string]bool{"t1": true}}
	shared := &fakeNotifier{name: "shared"}
	all := func(string) bool { return true }
	w := &Watcher{
		ScreenLines: 5,
		Targets:     []Target{{Notifier: rich, Wants: all}, {Notifier: bot, Wants: all}, {Notifier: shared, Wants: all}},
		Logf:        func(string, ...any) {},
	}
	b := &fakeBackend{screen: numbered(100)}
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 1)
	if len(b.read) != 1 || b.read[0] != notify.FullLines {
		t.Fatalf("lines read = %v, want one read of %d", b.read, notify.FullLines)
	}
	if lineCount(rich.got[0].Full) != 100 || lineCount(rich.got[0].Screen) != notify.MinPromptLines {
		t.Errorf("the rich service got %d lines whole and %d to answer from", lineCount(rich.got[0].Full), lineCount(rich.got[0].Screen))
	}
	if bot.got[0].Full != "" || bot.got[0].Screen != rich.got[0].Screen {
		t.Error("a service that answers gets the same taller screen, and not the whole one")
	}
	if shared.got[0].Full != "" || lineCount(shared.got[0].Screen) != 5 {
		t.Errorf("the shared service got %d lines, want 5", lineCount(shared.got[0].Screen))
	}
}

// seenChange is one call of OnChange.
type seenChange struct {
	state string
	rev   uint64
}

// Whoever keeps messages about an agent must hear when the agent moves on,
// with the revision that names its new status, in the order it happened.
func TestAChangeOfStatusIsReportedWithItsRevision(t *testing.T) {
	core := &scriptedBackend{stay: true, runs: [][]observation{{
		{agent("t1", "working"), true},
		{agent("t1", "blocked"), false},
		{agent("t1", "blocked"), false}, // the same again: no change
		{agent("t1", "done"), false},
	}}}
	var mu sync.Mutex
	var got []seenChange
	w := &Watcher{Backends: []herdr.Backend{core}, Logf: func(string, ...any) {}}
	w.OnChange = func(a herdr.Agent, rev uint64) {
		if _, now, _ := w.Agent(a.Key()); now < rev {
			t.Errorf("a change was reported at revision %d before the watcher recorded it (%d)", rev, now)
		}
		mu.Lock()
		defer mu.Unlock()
		got = append(got, seenChange{a.State, rev})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go w.Run(ctx)
	want := []seenChange{{"working", 1}, {"blocked", 2}, {"done", 3}}
	for {
		mu.Lock()
		done := len(got) >= len(want)
		mu.Unlock()
		if done {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("changes reported: %v, want %v", got, want)
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(50 * time.Millisecond) // a report for the unchanged status would come now
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("changes reported: %v, want %v", got, want)
	}
}

func TestLosingTheStreamIsNotReportedAsAChange(t *testing.T) {
	core := &scriptedBackend{runs: [][]observation{{{agent("t1", "blocked"), true}}}}
	var mu sync.Mutex
	var revs []uint64
	w := &Watcher{Backends: []herdr.Backend{core}, Logf: func(string, ...any) {}}
	w.OnChange = func(_ herdr.Agent, rev uint64) {
		mu.Lock()
		defer mu.Unlock()
		revs = append(revs, rev)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go w.Run(ctx)
	for {
		if _, rev, ok := w.Agent("core/t1"); ok && rev == 2 { // the stream ended once
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the stream was never lost")
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(revs) != 1 || revs[0] != 1 {
		t.Errorf("changes reported at revisions %v, want only the first sight: nobody knows what a lost agent does", revs)
	}
}

// flaky is a notifier whose first sends fail with the errors it was given.
type flaky struct {
	fakeNotifier
	errs  []error
	calls int
}

func (f *flaky) Send(ctx context.Context, m notify.Message) (notify.Sent, error) {
	f.mu.Lock()
	n := f.calls
	f.calls++
	f.mu.Unlock()
	if n < len(f.errs) {
		return notify.Sent{}, f.errs[n]
	}
	return f.fakeNotifier.Send(ctx, m)
}

// A notification that never left the machine has not arrived, so sending it
// again cannot show it twice. A prompt must not be lost to one bad
// connection.
func TestANotificationThatNeverLeftIsSentAgain(t *testing.T) {
	unsent := &notify.NotSent{Err: errors.New("api.telegram.org: net/http: TLS handshake timeout")}
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{unsent, unsent}}
	var logged []string
	delivered := 0
	w := &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		OnSent:  func(Delivery) { delivered++ },
		Logf:    func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
		sleep:   func(context.Context, time.Duration) error { return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if n.calls != 3 || len(n.got) != 1 || delivered != 1 {
		t.Errorf("%d sends, %d arrived, %d delivered; want the third send to arrive", n.calls, len(n.got), delivered)
	}
	if all := strings.Join(logged, "\n"); strings.Count(all, "sending it again") != 2 {
		t.Errorf("log = %q, want both failures and that it is sent again", all)
	}
}

func TestANotificationThatKeepsNotLeavingIsGivenUp(t *testing.T) {
	unsent := &notify.NotSent{Err: errors.New("no route to host")}
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{unsent, unsent, unsent, unsent, unsent, unsent}}
	var logged []string
	var paused []time.Duration
	w := &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:    func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
		sleep:   func(_ context.Context, d time.Duration) error { paused = append(paused, d); return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	// A machine that just woke up has no route for a few seconds. Sending
	// again at once would use up every try before there is one.
	if want := []time.Duration{unsentPause, 2 * unsentPause, 4 * unsentPause}; !slices.Equal(paused, want) {
		t.Errorf("waited %v between the sends, want %v", paused, want)
	}
	if n.calls != maxSends || len(n.got) != 0 {
		t.Errorf("%d sends, want %d and no more", n.calls, maxSends)
	}
	if all := strings.Join(logged, "\n"); !strings.Contains(all, "gave up on blocked core/t1") {
		t.Errorf("log = %q, want it to say the notification was given up", all)
	}
}

// After a failure that says nothing about whether the message arrived, it
// is not sent again: it may have arrived.
func TestANotificationThatMayHaveArrivedIsNotSentAgain(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{errors.New("api.telegram.org: context deadline exceeded")}}
	w := &Watcher{Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}}, Logf: func(string, ...any) {}}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if n.calls != 1 {
		t.Errorf("%d sends, want one", n.calls)
	}
}

// A service that refuses a message for sending too much waits itself, in the
// time it is given. The watcher does not wait on top of that.
func TestARefusedNotificationIsNotMadeToWaitTwice(t *testing.T) {
	n := &refusing{fakeNotifier: fakeNotifier{name: "bot"}, refuse: []time.Duration{time.Millisecond}}
	paused := 0
	w := &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:    func(string, ...any) {},
		sleep:   func(context.Context, time.Duration) error { paused++; return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if n.count() != 1 || paused != 0 {
		t.Errorf("%d arrived after %d waits of the watcher's own; want one and none", n.count(), paused)
	}
}

func TestAWatcherThatEndsWhileItWaitsSendsNoMore(t *testing.T) {
	unsent := &notify.NotSent{Err: errors.New("no route to host")}
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{unsent, unsent}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &Watcher{Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}}, Logf: func(string, ...any) {}}
	w.sleep = func(ctx context.Context, _ time.Duration) error {
		cancel() // the watcher is stopped during the wait
		return ctx.Err()
	}
	w.Notify(ctx, nil, agent("t1", "blocked"), "blocked", 1)
	if n.calls != 1 {
		t.Errorf("%d sends, want none after the watcher ended", n.calls)
	}
}

func TestAWaitEndsWhenItsTimeIsOverOrTheWatcherEnds(t *testing.T) {
	w := &Watcher{}
	if err := w.rest(context.Background(), time.Millisecond); err != nil {
		t.Errorf("a wait that was not cut short: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.rest(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("a wait of a watcher that ended: %v, want it to end at once", err)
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

// Claude Code's side panel is not what the agent asks. A prompt is read
// from the screen without it, and the screen is shown without it. Only the
// service that lays the screen out itself gets it whole.
func TestAPromptBesideAPanelIsHandedOnWithoutThePanel(t *testing.T) {
	rich := &wholeScreen{answerable: answerable{fakeNotifier: fakeNotifier{name: "rich"}, addresses: map[string]bool{"t1": true}}, full: true}
	shared := &fakeNotifier{name: "shared"}
	w := &Watcher{
		ScreenLines: 6,
		Targets: []Target{
			{Notifier: rich, Wants: func(string) bool { return true }},
			{Notifier: shared, Wants: func(string) bool { return true }},
		},
		Logf: func(string, ...any) {},
	}
	prompt := "Bash command\n  ls -la\n\nDo you want to proceed?\n❯ 1. Yes\n  2. No"
	b := &fakeBackend{screen: numbered(40) + "\n" + beside(prompt, 40, "a diff that goes on")}
	a := agent("t1", "blocked")
	a.App = "claude-code"
	w.Notify(context.Background(), b, a, "blocked", 1)
	for name, got := range map[string]string{"the answering service": rich.got[0].Screen, "the other service": shared.got[0].Screen} {
		if strings.Contains(got, "│") || strings.Contains(got, "a diff") {
			t.Errorf("%s got the panel:\n%s", name, got)
		}
	}
	if p := notify.ReadPrompt(rich.got[0].Screen); len(p.Options) != 2 || p.Options[0].Label != "1 · Yes" {
		t.Errorf("the prompt reads %+v", p.Options)
	}
	if !strings.HasSuffix(shared.got[0].Screen, "❯ 1. Yes\n  2. No") {
		t.Errorf("the other service's lines end with %q", shared.got[0].Screen)
	}
	if !strings.Contains(rich.got[0].Full, "│ a diff that goes on") {
		t.Error("the whole screen must stay whole: its reader cuts the panel itself, and needs its width")
	}
	// Another program's screen is nobody's to cut.
	a.App = "codex"
	w.Notify(context.Background(), b, a, "blocked", 2)
	if !strings.Contains(shared.got[1].Screen, "│ a diff") {
		t.Errorf("the screen of another program was cut:\n%s", shared.got[1].Screen)
	}
}

// A service that shows what was chosen in a turn must know which turn an
// event belongs to. Every notification of one turn names the same start,
// and one of a turn nobody saw begin names none.
func TestANotificationSaysWhenItsTurnBegan(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	seen := &fakeNotifier{name: "seen"}
	w := &Watcher{
		Targets: []Target{{Notifier: seen, Wants: func(string) bool { return true }}},
		Now:     func() time.Time { return now },
		Logf:    func(string, ...any) {},
	}
	tell := func(address, state string, initial bool) {
		t.Helper()
		a := agent(address, state)
		if ev, rev, _ := w.observe(a, initial); ev != "" {
			w.Notify(context.Background(), nil, a, ev, rev)
		}
		now = now.Add(time.Minute)
	}
	began := now.Add(time.Minute)
	tell("t1", "idle", false)
	tell("t1", "working", false)
	tell("t1", "blocked", false)
	tell("t1", "working", false)
	tell("t1", "done", false)
	if len(seen.got) != 2 || !seen.got[0].Started.Equal(began) || !seen.got[1].Started.Equal(began) {
		t.Fatalf("the prompt and the finished turn of one turn: %+v", seen.got)
	}
	next := now
	tell("t1", "working", false)
	tell("t1", "done", false)
	if len(seen.got) != 3 || !seen.got[2].Started.Equal(next) {
		t.Errorf("the next turn began at %v, its notification says %v", next, seen.got[len(seen.got)-1].Started)
	}

	// Found at work when the watcher starts, and in a list after the stream
	// was down: when these turns began is not known.
	tell("t2", "working", true)
	tell("t2", "done", false)
	tell("t1", "working", true)
	tell("t1", "done", false)
	if len(seen.got) != 5 || !seen.got[3].Started.IsZero() || !seen.got[4].Started.IsZero() {
		t.Errorf("turns nobody saw begin: %+v", seen.got[3:])
	}
}

// While the stream was down a turn may have ended and another begun. So a
// turn that runs when the stream comes back is one nobody saw begin, even
// if a turn of that agent was seen to begin before.
func TestATurnThatRunsAfterTheStreamWasLostHasNoKnownStart(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	seen := &fakeNotifier{name: "seen"}
	w := &Watcher{
		Targets: []Target{{Notifier: seen, Wants: func(string) bool { return true }}},
		Now:     func() time.Time { return now },
		Logf:    func(string, ...any) {},
	}
	w.Observe(agent("t1", "idle"), false)
	w.Observe(agent("t1", "working"), false)
	w.lost("core")
	w.Observe(agent("t1", "working"), true) // the list that comes with the new stream
	a := agent("t1", "done")
	ev, rev, _ := w.observe(a, false)
	w.Notify(context.Background(), nil, a, ev, rev)
	if len(seen.got) != 1 || !seen.got[0].Started.IsZero() {
		t.Errorf("the finished turn says it began at %+v", seen.got)
	}
}

// The watcher knows every agent with a status, so it is the one to say
// whether a notification's agent can be named without its address.
func TestANotificationSaysWhetherItsAgentIsAlone(t *testing.T) {
	all := &fakeNotifier{name: "all"}
	w := &Watcher{Targets: []Target{{Notifier: all, Wants: func(string) bool { return true }}}, Logf: func(string, ...any) {}}
	b := &fakeBackend{}
	w.Observe(agent("t1", "working"), true)
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 1)
	w.Observe(agent("t2", "working"), true) // another pane of the same tab, with the same program
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked", 2)
	// herdr says that pane ended: its agent has no status any more.
	w.Observe(agent("t2", ""), false)
	w.Notify(context.Background(), b, agent("t1", "done"), "done", 3)
	if len(all.got) != 3 {
		t.Fatalf("%d notifications, want 3", len(all.got))
	}
	for i, want := range []bool{true, false, true} {
		if all.got[i].Alone != want {
			t.Errorf("notification %d: Alone = %v, want %v (%s)", i, all.got[i].Alone, want, all.got[i].Headline())
		}
	}
	if got := all.got[2].Headline(); got != "✅ api / 1 · claude-code is done" {
		t.Errorf("Headline = %q", got)
	}
}

// listingBackend lists two agents, the second only when the screen of the
// first is being read: a notification is on its way while herdr still
// lists what there is.
type listingBackend struct {
	fakeBackend
	first, second herdr.Agent
	reading       chan struct{} // closed when the first screen read begins
	listed        chan struct{} // closed when the second agent is listed
	once          sync.Once
}

func (l *listingBackend) Watch(ctx context.Context, obs herdr.Observer) error {
	obs(l.first, true)
	select {
	case <-l.reading:
	case <-ctx.Done():
		return ctx.Err()
	}
	obs(l.second, true)
	close(l.listed)
	<-ctx.Done()
	return ctx.Err()
}

func (l *listingBackend) Read(ctx context.Context, _ string, _ int) (string, error) {
	l.once.Do(func() { close(l.reading) })
	select {
	case <-l.listed:
	case <-ctx.Done():
	}
	return "Allow?", nil
}

// At a start herdr lists every agent, and each that waits is told. Two
// that read alike must both be named with their addresses, also the one
// listed first: whether it is alone is decided as late as can be, when
// its screen has been read.
func TestTwinsThatWaitAtTheStartAreBothNamedWithTheirAddresses(t *testing.T) {
	b := &listingBackend{
		first: agent("t1", "blocked"), second: agent("t2", "blocked"),
		reading: make(chan struct{}), listed: make(chan struct{}),
	}
	got := make(chan Delivery, 2)
	w := &Watcher{
		ScreenLines: 5,
		Backends:    []herdr.Backend{b},
		Targets:     []Target{{Notifier: &fakeNotifier{name: "all"}, Wants: func(string) bool { return true }}},
		OnSent:      func(d Delivery) { got <- d },
		Logf:        func(string, ...any) {},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go w.Run(ctx)
	for range 2 {
		select {
		case d := <-got:
			if d.Message.Alone {
				t.Errorf("%s was told as %q, want its address: another agent reads as it does", d.Agent.Key(), d.Message.Headline())
			}
		case <-ctx.Done():
			t.Fatal("two prompts were not delivered")
		}
	}
}

// down is what a send fails with when Telegram's own servers fail.
func down() error {
	return &notify.Unavailable{Method: "sendRichMessage", Status: http.StatusBadGateway, Err: errors.New("HTTP 502: Bad Gateway")}
}

// Telegram's servers fail for seconds or minutes at a time. A message they
// failed to take has most likely not arrived, and a prompt nobody is told
// of leaves an agent waiting. So it is sent again, at the price of a
// message that now and then arrives twice.
func TestANotificationTelegramFailedToTakeIsSentAgain(t *testing.T) {
	for _, event := range []string{"blocked", "done", "error"} {
		n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{down(), down()}}
		var logged []string
		var paused []time.Duration
		delivered := 0
		w := &Watcher{
			Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
			OnSent:  func(Delivery) { delivered++ },
			Logf:    func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
			sleep:   func(_ context.Context, d time.Duration) error { paused = append(paused, d); return nil },
		}
		w.Notify(context.Background(), nil, agent("t1", event), event, 1)
		if n.calls != 3 || len(n.got) != 1 || delivered != 1 {
			t.Errorf("%s: %d sends, %d arrived, %d delivered; want the third send to arrive", event, n.calls, len(n.got), delivered)
		}
		if want := []time.Duration{downPause, 2 * downPause}; !slices.Equal(paused, want) {
			t.Errorf("%s: waited %v between the sends, want %v", event, paused, want)
		}
		if all := strings.Join(logged, "\n"); strings.Count(all, "HTTP 502: Bad Gateway; sending it again then") != 2 {
			t.Errorf("%s: log = %q, want both failures and that it is sent again", event, all)
		}
	}
}

// Such a failure lasts longer than a lost route. The tries are spread so
// that the last comes more than a minute after the first, and still within
// the time a notification is worth waiting for.
func TestANotificationTelegramKeepsFailingToTakeIsGivenUp(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{down(), down(), down(), down(), down(), down()}}
	var logged []string
	var paused []time.Duration
	w := &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:    func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
		sleep:   func(_ context.Context, d time.Duration) error { paused = append(paused, d); return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if want := []time.Duration{downPause, 2 * downPause, 4 * downPause}; !slices.Equal(paused, want) {
		t.Fatalf("waited %v between the sends, want %v", paused, want)
	}
	if all := paused[0] + paused[1] + paused[2]; all < time.Minute || all > maxRateWait {
		t.Errorf("the last send comes %v after the first, want between a minute and %v", all, maxRateWait)
	}
	if n.calls != maxSends || len(n.got) != 0 {
		t.Errorf("%d sends, want %d and no more", n.calls, maxSends)
	}
	if all := strings.Join(logged, "\n"); !strings.Contains(all, "gave up on blocked core/t1 after 4 tries") {
		t.Errorf("log = %q, want it to say the notification was given up", all)
	}
}

// While Telegram fails, a send may also not leave at all. Each failure is
// judged by itself.
func TestAFailureOfTelegramAndThenNoRouteIsStillSentAgain(t *testing.T) {
	unsent := &notify.NotSent{Err: errors.New("no route to host")}
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{down(), unsent}}
	var paused []time.Duration
	w := &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:    func(string, ...any) {},
		sleep:   func(_ context.Context, d time.Duration) error { paused = append(paused, d); return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if n.calls != 3 || len(n.got) != 1 {
		t.Errorf("%d sends, %d arrived; want the third send to arrive", n.calls, len(n.got))
	}
	if want := []time.Duration{downPause, 2 * unsentPause}; !slices.Equal(paused, want) {
		t.Errorf("waited %v, want %v", paused, want)
	}
}

// A send that got no answer in time may have arrived as well as not. After
// a failure of Telegram and then such a silence, it is not sent again.
func TestAFailureOfTelegramAndThenNoAnswerEndsTheTries(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{down(), errors.New("api.telegram.org: context deadline exceeded")}}
	w := &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:    func(string, ...any) {},
		sleep:   func(context.Context, time.Duration) error { return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if n.calls != 2 || len(n.got) != 0 {
		t.Errorf("%d sends, %d arrived; want two sends and nothing", n.calls, len(n.got))
	}
}

// botAPI is a Bot API that answers the first calls of a method with a
// status of its own choosing, and every later one as Telegram does.
type botAPI struct {
	mu     sync.Mutex
	fail   int // how many calls still fail
	status int
	calls  []string
}

func (b *botAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
	if b.fail > 0 {
		b.fail--
		w.WriteHeader(b.status)
		_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":%d,"description":"Bad Gateway"}`, b.status)
		return
	}
	_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":7}}`)
}

func (b *botAPI) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.calls)
}

// The watcher and the bot together, against a Bot API that answers 502
// once: the prompt arrives with the second request and can be answered.
func TestAPromptThatTelegramAnswersWith502ArrivesOnTheNextTry(t *testing.T) {
	api := &botAPI{fail: 1, status: http.StatusBadGateway}
	s := httptest.NewServer(api)
	defer s.Close()
	bot := &notify.Telegram{Token: "x", ChatID: "1", API: s.URL, Plain: true}
	var got []Delivery
	var paused []time.Duration
	w := &Watcher{
		Targets: []Target{{Notifier: bot, Wants: func(string) bool { return true }}},
		OnSent:  func(d Delivery) { got = append(got, d) },
		Logf:    func(string, ...any) {},
		sleep:   func(_ context.Context, d time.Duration) error { paused = append(paused, d); return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if api.count() != 2 || len(got) != 1 || got[0].Sent.ID != "7" {
		t.Fatalf("%d requests, deliveries %+v; want two requests and message 7 delivered", api.count(), got)
	}
	if !slices.Equal(paused, []time.Duration{downPause}) {
		t.Errorf("waited %v, want once for %v", paused, downPause)
	}
}

// Only Telegram is sent to again. What a second message does at another
// service, a webhook above all, is not known.
func TestA502OfAnotherServiceIsNotSentAgain(t *testing.T) {
	api := &botAPI{fail: 9, status: http.StatusBadGateway}
	s := httptest.NewServer(api)
	defer s.Close()
	for _, n := range []notify.Notifier{&notify.Webhook{URL: s.URL}, &notify.Ntfy{Server: s.URL, Topic: "t"}, &notify.Discord{URL: s.URL}} {
		before := api.count()
		w := &Watcher{
			Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
			Logf:    func(string, ...any) {},
			sleep:   func(context.Context, time.Duration) error { return nil },
		}
		w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
		if sent := api.count() - before; sent != 1 {
			t.Errorf("%s: %d requests, want one", n.Name(), sent)
		}
	}
}

// The bot refuses a finished turn that is older than what the chat shows
// of its agent. Sending it again would get the same answer.
func TestAFinishedTurnTheBotCallsOutdatedIsNotSentAgain(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{notify.ErrOutdated}}
	var logged []string
	w := &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:    func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
		sleep:   func(context.Context, time.Duration) error { return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "done"), "done", 3)
	if n.calls != 1 || len(n.got) != 0 {
		t.Errorf("%d sends, %d arrived; want one send and nothing", n.calls, len(n.got))
	}
	if all := strings.Join(logged, "\n"); !strings.Contains(all, "bot: done core/t1: its agent has told of something newer since") || strings.Contains(all, "again") {
		t.Errorf("log = %q, want the refusal and no word of sending again", all)
	}
}

// A message says which status of its agent it tells, so that the bot can
// tell an old turn from a newer prompt.
func TestANotificationCarriesItsRevisionInTheMessage(t *testing.T) {
	all := &fakeNotifier{name: "all"}
	w := &Watcher{Targets: []Target{{Notifier: all, Wants: func(string) bool { return true }}}, Logf: func(string, ...any) {}}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 4)
	if len(all.got) != 1 || all.got[0].Rev != 4 {
		t.Errorf("messages %+v, want one with revision 4", all.got)
	}
}

// silent is what a send fails with when it left and no answer came.
func silent() error {
	return &notify.NoAnswer{Method: "sendRichMessage", Err: errors.New("api.telegram.org: context deadline exceeded")}
}

// asking is a watcher that knows t1 and that it waits, with one service and
// a record of the log and of the pauses between sends.
type asking struct {
	w      *Watcher
	rev    uint64
	logged []string
	paused []time.Duration
	during func(pause int) // runs in every pause, with its number from 1
}

func newAsking(t *testing.T, n notify.Notifier) *asking {
	t.Helper()
	k := &asking{}
	k.w = &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:    func(format string, args ...any) { k.logged = append(k.logged, fmt.Sprintf(format, args...)) },
		sleep: func(_ context.Context, d time.Duration) error {
			k.paused = append(k.paused, d)
			if k.during != nil {
				k.during(len(k.paused))
			}
			return nil
		},
	}
	k.w.Observe(agent("t1", "working"), true)
	k.w.Observe(agent("t1", "blocked"), false)
	_, k.rev, _ = k.w.Agent("core/t1")
	return k
}

func (k *asking) notify(event string) {
	k.w.Notify(context.Background(), nil, agent("t1", event), event, k.rev)
}

func (k *asking) log() string { return strings.Join(k.logged, "\n") }

func repeat(err error, n int) []error {
	out := make([]error, n)
	for i := range out {
		out[i] = err
	}
	return out
}

// A prompt nobody is told of leaves an agent waiting for as long as it
// takes someone to look. So while its agent still asks it, a prompt that
// has certainly not arrived is sent until it does: there is no last try.
func TestAPromptIsSentUntilItArrivesWhileItsAgentStillAsks(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want []time.Duration
	}{
		"it never left":             {&notify.NotSent{Err: errors.New("no route to host")}, []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute, time.Minute, time.Minute, time.Minute}},
		"Telegram's servers failed": {down(), []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute, time.Minute, time.Minute, time.Minute, time.Minute, time.Minute, time.Minute}},
	} {
		n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: repeat(c.err, 10)}
		k := newAsking(t, n)
		delivered := 0
		k.w.OnSent = func(Delivery) { delivered++ }
		k.notify("blocked")
		if n.calls != 11 || len(n.got) != 1 || delivered != 1 {
			t.Errorf("%s: %d sends, %d arrived, %d delivered; want the eleventh send to arrive", name, n.calls, len(n.got), delivered)
		}
		if !slices.Equal(k.paused, c.want) {
			t.Errorf("%s: waited %v, want %v", name, k.paused, c.want)
		}
		// The log does not get a line a minute for as long as it takes.
		all := k.log()
		if again, keeps := strings.Count(all, "sending it again then"), strings.Count(all, "keeps being sent"); again != maxSends-1 || keeps != 1 {
			t.Errorf("%s: the log says %d times that it is sent again and %d times that it keeps being sent, want %d and 1:\n%s", name, again, keeps, maxSends-1, all)
		}
		if !strings.Contains(all, "bot: blocked core/t1 (api / 1) after 11 tries") {
			t.Errorf("%s: the log does not say after how many sends it arrived:\n%s", name, all)
		}
	}
}

// Once the agent goes on, the prompt is of no use to anyone.
func TestAPromptIsNotSentAgainOnceItsAgentAsksItNoLonger(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: repeat(&notify.NotSent{Err: errors.New("no route to host")}, 50)}
	k := newAsking(t, n)
	k.during = func(pause int) {
		if pause == 6 { // someone answered at the desk
			k.w.Observe(agent("t1", "working"), false)
		}
	}
	k.notify("blocked")
	if n.calls != 6 || len(n.got) != 0 {
		t.Errorf("%d sends, %d arrived; want six sends and no more", n.calls, len(n.got))
	}
	if all := k.log(); !strings.Contains(all, "bot: blocked core/t1 is asked no longer, so it is not sent again") {
		t.Errorf("the log does not say why the sending ended:\n%s", all)
	}
}

// That holds from the first pause on, not only past the tries of before.
func TestAPromptAnsweredDuringTheFirstPauseIsNotSentAgain(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: repeat(down(), 50)}
	k := newAsking(t, n)
	k.during = func(int) { k.w.Observe(agent("t1", "working"), false) }
	k.notify("blocked")
	if n.calls != 1 {
		t.Errorf("%d sends, want one", n.calls)
	}
}

// A send that left and got no answer may have arrived. Over a link that
// carries requests and loses the answers every try would put one more
// prompt into the chat, so these tries have an end whatever the agent does.
func TestAPromptThatGetsNoAnswerIsSentThreeTimesAtMost(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: repeat(silent(), 50)}
	k := newAsking(t, n)
	k.notify("blocked")
	if n.calls != maxUnanswered || maxUnanswered != 3 {
		t.Errorf("%d sends, want %d", n.calls, maxUnanswered)
	}
	if want := []time.Duration{downPause, 2 * downPause}; !slices.Equal(k.paused, want) {
		t.Errorf("waited %v, want %v", k.paused, want)
	}
	if all := k.log(); !strings.Contains(all, "gave up on blocked core/t1 after 3 tries") {
		t.Errorf("the log does not say that it was given up:\n%s", all)
	}
}

// The sends without an answer are counted by themselves: failures of
// another kind in between neither use them up nor give them back.
func TestSendsWithoutAnAnswerAreCountedAmongOtherFailures(t *testing.T) {
	unsent := &notify.NotSent{Err: errors.New("no route to host")}
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: []error{silent(), unsent, down(), silent(), unsent, unsent, silent(), unsent}}
	k := newAsking(t, n)
	k.notify("blocked")
	if n.calls != 7 || len(n.got) != 0 {
		t.Errorf("%d sends, %d arrived; want it given up with the third send that got no answer, the seventh", n.calls, len(n.got))
	}
}

// The same against a Bot API that takes every message and never answers,
// with the bot as it runs.
func TestAPromptIsNotSentForEverToABotAPIThatNeverAnswers(t *testing.T) {
	taken := 0
	var mu sync.Mutex
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		taken++
		mu.Unlock()
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}))
	defer s.Close()
	k := newAsking(t, &notify.Telegram{Token: "x", ChatID: "1", API: s.URL, Plain: true})
	k.notify("blocked")
	mu.Lock()
	defer mu.Unlock()
	if taken != maxUnanswered {
		t.Errorf("the Bot API took %d messages, want %d and no more", taken, maxUnanswered)
	}
}

// Only a prompt is sent again after no answer, and only a prompt is sent
// without a last try. A finished turn is news for a while, not for ever.
func TestAFinishedTurnKeepsTheRulesOfBefore(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: repeat(silent(), 50)}
	k := newAsking(t, n)
	k.w.Observe(agent("t1", "done"), false)
	_, k.rev, _ = k.w.Agent("core/t1")
	k.notify("done")
	if n.calls != 1 {
		t.Errorf("a finished turn without an answer: %d sends, want one", n.calls)
	}
	n = &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: repeat(down(), 50)}
	k = newAsking(t, n)
	k.w.Observe(agent("t1", "done"), false)
	_, k.rev, _ = k.w.Agent("core/t1")
	k.notify("done")
	if n.calls != maxSends {
		t.Errorf("a finished turn Telegram fails to take: %d sends, want %d", n.calls, maxSends)
	}
}

// Whether an agent still asks is known only of an agent the watcher has
// seen. For any other the tries end as they did.
func TestAPromptOfAnAgentTheWatcherDoesNotKnowHasALastTry(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: repeat(down(), 50)}
	w := &Watcher{
		Targets: []Target{{Notifier: n, Wants: func(string) bool { return true }}},
		Logf:    func(string, ...any) {},
		sleep:   func(context.Context, time.Duration) error { return nil },
	}
	w.Notify(context.Background(), nil, agent("t1", "blocked"), "blocked", 1)
	if n.calls != maxSends {
		t.Errorf("%d sends, want %d", n.calls, maxSends)
	}
}

// When the watcher loses the stream of herdr, every agent of it gets a new
// revision: what it asks then is not known to be what it asked. A prompt
// that is still on its way ends there.
func TestAPromptOnItsWayEndsWhenTheStreamIsLost(t *testing.T) {
	n := &flaky{fakeNotifier: fakeNotifier{name: "bot"}, errs: repeat(down(), 50)}
	k := newAsking(t, n)
	k.during = func(pause int) {
		if pause == 2 {
			k.w.lost("core")
		}
	}
	k.notify("blocked")
	if n.calls != 2 {
		t.Errorf("%d sends, want two", n.calls)
	}
}

// The pause doubles and stays at a minute. Left to double, it would pass
// what a duration holds after some thirty tries and turn into no pause at
// all: a send after a send, without end.
func TestThePauseBetweenSendsNeverPassesAMinute(t *testing.T) {
	for _, base := range []time.Duration{unsentPause, downPause} {
		last := time.Duration(0)
		for try := 1; try <= 200; try++ {
			p := pause(base, try)
			if p < last || p <= 0 || p > maxPause {
				t.Fatalf("base %v, try %d: the pause is %v after %v, want it to grow up to %v", base, try, p, last, maxPause)
			}
			last = p
		}
		if last != maxPause || maxPause != time.Minute {
			t.Errorf("base %v: the pause ends at %v, want a minute", base, last)
		}
	}
}
