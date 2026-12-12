// Package watch turns herdr status changes into notifications.
package watch

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
)

// Event decides whether a change from prev to cur is worth telling someone:
// blocked or error when it becomes that, and done when a turn ends.
//
// herdr reports a finished turn as idle instead of done when the person is
// already looking at the pane, so working or blocked to idle counts as done
// too. done followed by idle is the same turn and does not notify again.
func Event(prev, cur string) string {
	if cur == prev {
		return ""
	}
	switch cur {
	case "blocked":
		return "blocked"
	case "error":
		return "error"
	case "done":
		return "done"
	case "idle":
		if prev == "working" || prev == "blocked" {
			return "done"
		}
	}
	return ""
}

// Target is one service and the events it takes.
type Target struct {
	Notifier notify.Notifier
	Wants    func(event string) bool
}

// Delivery is one notification that reached one service.
type Delivery struct {
	Notifier notify.Notifier
	Sent     notify.Sent
	Agent    herdr.Agent
	Message  notify.Message // what was shown, with the screen as it was read
	Rev      uint64         // the agent's revision when the event was seen
}

// SentFunc is called after a delivery, so a reply can be matched to the agent
// and to the prompt the notification showed.
type SentFunc func(d Delivery)

// Watcher follows backends and notifies targets.
type Watcher struct {
	Backends    []herdr.Backend
	Targets     []Target
	ScreenLines int
	Cooldown    time.Duration
	MinWorking  time.Duration // a done turn shorter than this stays quiet
	OnSent      SentFunc
	// OnChange is called whenever an agent is seen with another status than
	// before, with the revision that names the new one. Losing a backend's
	// stream is no such sight. The calls come from the goroutine that
	// follows the stream, in the order the changes were seen, and the
	// stream waits for each: it must return quickly.
	OnChange func(a herdr.Agent, rev uint64)
	Logf     func(format string, args ...any)
	Now      func() time.Time
	// sleep replaces the wait before a notification is sent again, in tests.
	sleep func(ctx context.Context, d time.Duration) error

	mu    sync.Mutex
	state map[string]string    // agent key -> last state
	last  map[string]time.Time // agent key + event -> last notification
	seen  map[string]herdr.Agent
	turn  map[string]time.Time // agent key -> when its current turn started
	began map[string]time.Time // agent key -> when the turn of its last event began, when that was seen
	rev   map[string]uint64    // agent key -> revision, see Agent
}

func busy(state string) bool { return state == "working" || state == "blocked" }

func (w *Watcher) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
	} else {
		log.Printf(format, args...)
	}
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// Agent returns the last known state of an agent and its revision.
//
// The revision names one status of that agent. It starts at 1 and changes
// whenever the state, the kind or the message does, and whenever the watcher
// loses the stream of the agent's backend: what happened until it is back is
// unknown. Two prompts of one agent thus never share a revision, even when
// both read "blocked".
func (w *Watcher) Agent(key string) (herdr.Agent, uint64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	a, ok := w.seen[key]
	return a, w.rev[key], ok
}

// Agents returns every agent with a status.
func (w *Watcher) Agents() []herdr.Agent {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []herdr.Agent
	for _, a := range w.seen {
		if a.State != "" {
			out = append(out, a)
		}
	}
	return out
}

func (w *Watcher) init() {
	if w.state == nil {
		w.state, w.last, w.seen, w.turn = map[string]string{}, map[string]time.Time{}, map[string]herdr.Agent{}, map[string]time.Time{}
		w.rev = map[string]uint64{}
		w.began = map[string]time.Time{}
	}
}

// lost records that a backend's stream ended. Every agent of that backend
// gets a new revision: until the stream is back nobody knows what they do,
// so nothing made for what they asked before may answer what they ask then.
//
// A backend that only shows its agents again, as the herdr TUI does whenever
// a pane opens or closes, has lost nothing and does not come here.
func (w *Watcher) lost(backend string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.init()
	for key, a := range w.seen {
		if a.Source == backend {
			w.rev[key]++
			// A turn may end and the next begin unseen. The one that runs
			// when the stream is back is not known to be the one that began.
			delete(w.turn, key)
		}
	}
}

// newQuestion reports whether a blocked agent asks something else than it did.
func newQuestion(old, cur herdr.Agent) bool {
	return old.State == "blocked" && cur.State == "blocked" && (old.Kind != cur.Kind || old.Msg != cur.Msg)
}

// sameStatus reports whether two observations of an agent say the same thing.
// turnOf returns when the turn began that the agent's last event belongs
// to, and the zero time when nobody saw it begin.
func (w *Watcher) turnOf(key string) time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.began[key]
}

func sameStatus(old, cur herdr.Agent) bool {
	return old.State == cur.State && old.Kind == cur.Kind && old.Msg == cur.Msg
}

// Observe records an agent's state and reports the event to notify, if any.
func (w *Watcher) Observe(a herdr.Agent, initial bool) string {
	ev, _, _ := w.observe(a, initial)
	return ev
}

// observe is Observe that also returns the agent's revision as of this
// observation, and whether the observation changed it.
func (w *Watcher) observe(a herdr.Agent, initial bool) (event string, rev uint64, changed bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.init()
	key := a.Key()
	before, known := w.seen[key]
	if changed = !known || !sameStatus(before, a); changed {
		w.rev[key]++
	}
	return w.event(a, initial), w.rev[key], changed
}

// event records the observation and decides what to tell. w.mu is held.
func (w *Watcher) event(a herdr.Agent, initial bool) string {
	key := a.Key()
	prev, known := w.state[key]
	before := w.seen[key]
	w.state[key] = a.State
	w.seen[key] = a
	if !initial && busy(a.State) && !busy(prev) {
		w.turn[key] = w.now() // a turn starts; one already running at start has no known start
	}
	started, timed := w.turn[key]
	if !busy(a.State) {
		delete(w.turn, key)
	}
	if timed {
		w.began[key] = started
	} else {
		delete(w.began, key)
	}
	// An agent seen for the first time is not a change: telling it would
	// replay what is already on screen. One that already waits for someone
	// is told all the same, at the start as well as later: nothing else
	// would make its prompt answerable. A known agent is compared with what
	// was known, in a snapshot too, so what happened while the stream was
	// down is told.
	if !known && a.State != "blocked" {
		return ""
	}
	ev := Event(prev, a.State)
	if ev == "" && newQuestion(before, a) {
		ev = "blocked"
	}
	if ev == "" {
		return ""
	}
	if ev == "done" && timed && w.now().Sub(started) < w.MinWorking {
		return "" // a quick turn: the person likely saw the answer come
	}
	// Every prompt is a question nobody has answered yet, so the cooldown
	// never holds one back. It quiets repeated done and error only.
	if t, ok := w.last[key+" "+ev]; ok && ev != "blocked" && w.now().Sub(t) < w.Cooldown {
		return ""
	}
	w.last[key+" "+ev] = w.now()
	return ev
}

// answers reports whether a target's messages about an agent can be answered.
func answers(t Target, address string) bool {
	an, ok := t.Notifier.(notify.Answerer)
	return ok && an.Answers(address)
}

// fuller reports whether a target shows more of a screen than screen_lines.
func fuller(t Target) bool {
	f, ok := t.Notifier.(notify.Fuller)
	return ok && f.Full()
}

// screens reads the agent's screen for an event, once, and cuts it for who
// gets what.
//
// short is what screen_lines allows, and goes to every service. tall is more
// of the same screen, for a service that can answer a prompt: the choices
// must be on its message, or a person answers without having seen them. full
// is the whole screen, for a service that lays a notification out for
// reading. More than screen_lines is read only when a service that takes
// this event needs it; otherwise tall is short and full is empty.
func (w *Watcher) screens(ctx context.Context, b herdr.Backend, a herdr.Agent, event string) (short, tall, full string) {
	lines := w.ScreenLines
	if lines <= 0 || b == nil {
		return "", "", ""
	}
	prompt, whole := lines, false
	for _, t := range w.Targets {
		if !t.Wants(event) {
			continue
		}
		if event == "blocked" && answers(t, a.Address) {
			prompt = notify.PromptLines(lines)
		}
		whole = whole || fuller(t)
	}
	want := prompt
	if whole {
		want = max(want, notify.FullLines)
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	screen, err := b.Read(rctx, a.Address, want)
	if err != nil {
		w.logf("%s: could not read the screen of %s: %v", b.Name(), a.Key(), err)
		return "", "", ""
	}
	if whole {
		full = screen
	}
	return notify.PromptScreen(a.App, screen, lines), notify.PromptScreen(a.App, screen, prompt), full
}

const (
	// sendTimeout is the time one send to one service gets.
	sendTimeout = 20 * time.Second
	// maxRateWait is how much waiting, in all, a service may ask of one
	// notification by refusing it for sending too much. Later than that the
	// notification is of little use, and it is given up.
	maxRateWait = 2 * time.Minute
	// maxSends is how often one notification is handed to a service that
	// keeps refusing it. The service may try more than once each time.
	maxSends = 4
	// unsentPause is the wait before a notification that never left the
	// machine is sent again. It doubles with every try: a machine that just
	// woke up, or changed networks, has no route for a few seconds.
	unsentPause = 2 * time.Second
	// downPause is the wait before a notification that Telegram's servers
	// failed to take is sent again. It doubles with every try. Such a
	// failure lasts from seconds to minutes, so the tries are spread wider
	// than for a lost route: the last comes 70 seconds after the first.
	downPause = 10 * time.Second
	// maxPause is the longest wait between two sends of one notification.
	maxPause = time.Minute
	// maxDoublings is how often a pause doubles. Past it every pause is
	// longer than maxPause anyway, and a shift by more than some thirty
	// would turn a duration into nothing.
	maxDoublings = 5
	// maxUnanswered is how many sends of one prompt may end without an
	// answer. Each of them may have arrived, so this is also how many
	// copies of a prompt a poor connection can put into a chat.
	maxUnanswered = 3
)

// pause is the wait before the send after the try-th: base, doubled with
// every try, and never more than maxPause.
func pause(base time.Duration, try int) time.Duration {
	return min(base<<min(try-1, maxDoublings), maxPause)
}

// Notify builds the message for an event and sends it to every target that
// wants it. rev is the agent's revision when the event was seen.
//
// The targets are served side by side, so a service that is slow, or makes
// a message wait, does not hold up the others. Notify returns when all are
// done.
func (w *Watcher) Notify(ctx context.Context, b herdr.Backend, a herdr.Agent, event string, rev uint64) {
	m := notify.Message{
		Event: event, Source: a.Source, Address: a.Address, App: a.App, Title: a.Title,
		Where: a.Where, Kind: a.Kind, Msg: a.Msg, Time: w.now().UTC().Format(time.RFC3339),
		Started: w.turnOf(a.Key()),
		Rev:     rev,
	}
	short, tall, full := w.screens(ctx, b, a, event)
	// Decided as late as can be: at a start herdr lists the agents one by
	// one, and the first of two that read alike is told before the second
	// is seen. Reading the screen gives the list time to end.
	m.Alone = notify.Alone(a, w.Agents())
	var wg sync.WaitGroup
	for _, t := range w.Targets {
		if !t.Wants(event) {
			continue
		}
		mine := m // each service its own copy: the screen differs
		mine.Screen = short
		if event == "blocked" && answers(t, a.Address) {
			mine.Screen = tall
		}
		if fuller(t) {
			mine.Full = full
		}
		wg.Go(func() { w.deliver(ctx, t, mine, a, rev) })
	}
	wg.Wait()
}

// deliver sends m to one service. A send that failed is made again in two
// cases only, see retry. A notification is given up when the waits add up to
// more than maxRateWait, or after maxSends sends.
func (w *Watcher) deliver(ctx context.Context, t Target, m notify.Message, a herdr.Agent, rev uint64) {
	var wait, waited time.Duration
	unanswered := 0
	name, key := t.Notifier.Name(), a.Key()
	for try := 1; ; try++ {
		sctx, cancel := context.WithTimeout(ctx, wait+sendTimeout)
		s, err := t.Notifier.Send(sctx, m)
		cancel()
		if err == nil {
			w.arrived(Delivery{Notifier: t.Notifier, Sent: s, Agent: a, Message: m, Rev: rev}, try)
			return
		}
		next, ok := retry(err, try, m.Event)
		if !ok || ctx.Err() != nil {
			w.logf("%s: %s %s: %v", name, m.Event, key, err)
			return
		}
		if next.unanswered {
			unanswered++
		}
		wait = next.wait
		waited += next.wait + next.pause
		asked := m.Event == "blocked" && w.asks(key, rev)
		if unanswered == maxUnanswered || !asked && (try == maxSends || waited > maxRateWait) {
			w.logf("%s: gave up on %s %s after %d tries: %v", name, m.Event, key, try, err)
			return
		}
		w.logAgain(name, m.Event, key, try, err)
		if w.rest(ctx, next.pause) != nil {
			return // the watcher ended
		}
		if m.Event == "blocked" && w.asksElse(key, rev) {
			w.logf("%s: %s %s is asked no longer, so it is not sent again", name, m.Event, key)
			return
		}
	}
}

// arrived records a notification that a service took, at its try-th send.
func (w *Watcher) arrived(d Delivery, try int) {
	name, event, key := d.Notifier.Name(), d.Message.Event, d.Agent.Key()
	if try > 1 {
		w.logf("%s: %s %s (%s) after %d tries", name, event, key, d.Message.Where, try)
	} else {
		w.logf("%s: %s %s (%s)", name, event, key, d.Message.Where)
	}
	if w.OnSent != nil {
		w.OnSent(d)
	}
}

// logAgain says that a send failed and is made again. A prompt may be sent
// for as long as its agent asks, so past the tries every notification gets
// the log says so once and is then silent until the prompt arrives or the
// sending ends.
func (w *Watcher) logAgain(name, event, key string, try int, err error) {
	switch {
	case try < maxSends:
		w.logf("%s: %s %s: %v; sending it again then", name, event, key, err)
	case try == maxSends:
		w.logf("%s: %s %s: %v; it keeps being sent while its agent asks, %s apart at most", name, event, key, err, maxPause)
	}
}

// asks reports whether an agent the watcher knows still has the status of
// revision rev: it asks what it asked when the prompt was seen. Of an agent
// the watcher does not know, nothing is known.
func (w *Watcher) asks(key string, rev uint64) bool {
	_, now, ok := w.Agent(key)
	return ok && now == rev
}

// asksElse reports whether an agent the watcher knows has gone on from the
// status of revision rev: it was answered, or asks something else, or the
// stream of its backend was lost and what it does is not known.
func (w *Watcher) asksElse(key string, rev uint64) bool {
	_, now, ok := w.Agent(key)
	return ok && now != rev
}

// again is how a send that failed is made once more: after pause, and with
// wait more time, in which the service holds the message until it may go.
// unanswered marks a send that left and got no answer: it may have arrived.
type again struct {
	pause, wait time.Duration
	unanswered  bool
}

// retry reports whether the send that failed with err, the try-th of its
// notification of an event, may be made again, and how.
//
// A service that refused the message for sending too much says how long: it
// is asked again with that time on top, and waits itself. A message that
// never left the machine goes again after a pause.
//
// So does one that Telegram's own servers failed to take. It has most
// likely not arrived, and a prompt nobody is told of leaves an agent
// waiting. Now and then it did arrive, and is then there twice: the copy
// the bot got no answer for is unknown to it and answers nothing.
//
// A send to Telegram that left and got no answer may have arrived as well
// as not. A prompt is sent again all the same, a few times: an agent that
// waits unnoticed costs more than a prompt shown twice. A finished turn or
// an error is not: there a second message is only noise.
//
// After every other failure the message is not sent again.
func retry(err error, try int, event string) (again, bool) {
	var refusal *notify.RateLimited
	if errors.As(err, &refusal) {
		return again{wait: max(refusal.After, 0)}, true
	}
	var unsent *notify.NotSent
	if errors.As(err, &unsent) {
		return again{pause: pause(unsentPause, try)}, true
	}
	var down *notify.Unavailable
	if errors.As(err, &down) {
		return again{pause: pause(downPause, try)}, true
	}
	var silent *notify.NoAnswer
	if errors.As(err, &silent) && event == "blocked" {
		return again{pause: pause(downPause, try), unanswered: true}, true
	}
	return again{}, false
}

// rest waits for d. It returns ctx's error if ctx ends first.
func (w *Watcher) rest(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if w.sleep != nil {
		return w.sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run follows every backend until ctx ends, reconnecting after errors.
func (w *Watcher) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, b := range w.Backends {
		wg.Add(1)
		go func(b herdr.Backend) {
			defer wg.Done()
			w.follow(ctx, b)
		}(b)
	}
	wg.Wait()
}

func (w *Watcher) follow(ctx context.Context, b herdr.Backend) {
	backoff := time.Second
	for ctx.Err() == nil {
		started := w.now()
		err := b.Watch(ctx, func(a herdr.Agent, initial bool) {
			ev, rev, changed := w.observe(a, initial)
			if changed && w.OnChange != nil {
				w.OnChange(a, rev)
			}
			if ev != "" {
				go w.Notify(ctx, b, a, ev, rev)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if w.now().Sub(started) > time.Minute {
			backoff = time.Second
		}
		w.lost(b.Name())
		w.logf("%s: %v; reconnecting in %s", b.Name(), err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}
