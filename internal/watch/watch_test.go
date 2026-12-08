package watch

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/yatping/herdr-push/internal/herdr"
	"github.com/yatping/herdr-push/internal/notify"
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

func TestObserveIgnoresTheFirstSnapshotAndRepeats(t *testing.T) {
	now := time.Unix(1000, 0)
	w := &Watcher{Cooldown: 10 * time.Second, Now: func() time.Time { return now }}
	if ev := w.Observe(agent("t1", "blocked"), true); ev != "" {
		t.Fatalf("a snapshot notified %q", ev)
	}
	if ev := w.Observe(agent("t1", "working"), false); ev != "" {
		t.Fatalf("working notified %q", ev)
	}
	if ev := w.Observe(agent("t1", "blocked"), false); ev != "blocked" {
		t.Fatalf("blocked = %q", ev)
	}
	// The same prompt reported again is not news.
	if ev := w.Observe(agent("t1", "blocked"), false); ev != "" {
		t.Fatalf("the same blocked state notified again: %q", ev)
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
	return errors.New("stream ended")
}

// The stream restarts from a snapshot after the core restarts or the
// subscriber falls behind. A prompt that appeared in between still waits for
// someone, so the new snapshot must announce it. The first snapshot of all
// stays quiet: it would replay what is already on screen.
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
	for len(got()) < 2 {
		select {
		case <-ctx.Done():
			t.Fatalf("notified %v, want the prompts of t1 and t3", got())
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(50 * time.Millisecond) // anything wrongly announced would arrive by now
	if g := got(); len(g) != 2 || g[0] != "blocked t1" || g[1] != "blocked t3" {
		t.Errorf("notified %v, want only the prompts of t1 and t3 (t2 was already waiting at the start)", g)
	}
}

type fakeBackend struct{ screen string }

func (f *fakeBackend) Name() string                                { return "core" }
func (f *fakeBackend) Available(context.Context) bool              { return true }
func (f *fakeBackend) Watch(context.Context, herdr.Observer) error { return nil }
func (f *fakeBackend) Read(context.Context, string, int) (string, error) {
	return f.screen, nil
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
	var sent []string
	w := &Watcher{
		ScreenLines: 5,
		Targets: []Target{
			{Notifier: all, Wants: func(string) bool { return true }},
			{Notifier: blockedOnly, Wants: func(ev string) bool { return ev == "blocked" }},
		},
		OnSent: func(n notify.Notifier, s notify.Sent, a herdr.Agent) {
			sent = append(sent, n.Name()+":"+s.ID+":"+a.Key())
		},
		Logf: func(string, ...any) {},
	}
	b := &fakeBackend{screen: "Allow?\n1. Yes"}
	w.Notify(context.Background(), b, agent("t1", "done"), "done")
	w.Notify(context.Background(), b, agent("t1", "blocked"), "blocked")
	if len(all.got) != 2 || len(blockedOnly.got) != 1 || blockedOnly.got[0].Event != "blocked" {
		t.Fatalf("all got %d, blocked-only got %+v", len(all.got), blockedOnly.got)
	}
	if all.got[0].Screen != "Allow?\n1. Yes" || all.got[0].Where != "api / 1" {
		t.Errorf("message = %+v", all.got[0])
	}
	if len(sent) != 3 || sent[0] != "all:42:core/t1" {
		t.Errorf("OnSent calls = %v", sent)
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
