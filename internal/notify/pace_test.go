package notify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock is a clock that a test moves. With hold unset, waiting for a
// moment moves the clock there. With hold set, Until blocks until the test
// moves the clock, so the test can see who waits for what.
type fakeClock struct {
	mu    sync.Mutex
	t     time.Time
	hold  bool
	asked []time.Duration // how far ahead each Until asked for
	wake  chan struct{}
}

func newClock() *fakeClock {
	return &fakeClock{t: time.Unix(1_700_000_000, 0), wake: make(chan struct{})}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) moveLocked(to time.Time) {
	if to.After(c.t) {
		c.t = to
		close(c.wake)
		c.wake = make(chan struct{})
	}
}

func (c *fakeClock) Until(ctx context.Context, at time.Time) error {
	c.mu.Lock()
	c.asked = append(c.asked, at.Sub(c.t))
	if !c.hold {
		c.moveLocked(at)
	}
	for c.t.Before(at) {
		wake := c.wake
		c.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
		c.mu.Lock()
	}
	c.mu.Unlock()
	return nil
}

// forward moves the clock and wakes whoever waited for a moment up to then.
func (c *fakeClock) forward(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.moveLocked(c.t.Add(d))
}

// waits returns how far ahead each Until asked for, shortest first.
func (c *fakeClock) waits() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := slices.Clone(c.asked)
	slices.Sort(out)
	return out
}

// busyBot is a Bot API that says the bot sends too much. Once it has said
// "retry after n", it refuses every message until its clock is n seconds on.
type busyBot struct {
	mu     sync.Mutex
	clock  *fakeClock
	trip   int // the next message is refused for this many seconds
	always int // every message is refused for this many seconds
	until  time.Time
	sends  int      // messages it was asked to send
	early  int      // of those, how many came after it said to wait
	other  []string // other methods called
	nextID int64
}

func refuse(w http.ResponseWriter, seconds int) {
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after %d","parameters":{"retry_after":%d}}`, seconds, seconds)
}

func (b *busyBot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	b.mu.Lock()
	defer b.mu.Unlock()
	if !strings.HasPrefix(method, "send") { // every send posts a message
		b.other = append(b.other, method)
		_, _ = fmt.Fprint(w, `{"ok":true,"result":true}`)
		return
	}
	b.sends++
	now := b.clock.Now()
	switch {
	case b.always > 0:
		refuse(w, b.always)
	case b.trip > 0:
		b.until = now.Add(time.Duration(b.trip) * time.Second)
		refuse(w, b.trip)
		b.trip = 0
	case now.Before(b.until):
		b.early++
		refuse(w, int(b.until.Sub(now)/time.Second)+1)
	default:
		b.nextID++
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, b.nextID)
	}
}

func (b *busyBot) count() (sends, early int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sends, b.early
}

// busy starts a busyBot and a Telegram that talks to it on the bot's clock.
func busy(t *testing.T, b *busyBot) *Telegram {
	t.Helper()
	b.clock = newClock()
	s := httptest.NewServer(b)
	t.Cleanup(s.Close)
	return &Telegram{Token: "T0K", ChatID: "42", API: s.URL, Clock: b.clock}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Telegram says how long to wait when the bot sends too much. A caller must
// be able to tell that refusal from every other failure: nothing was
// delivered, and the same request will work later.
func TestARefusalForSendingTooMuchSaysHowLongToWait(t *testing.T) {
	answer := ""
	status := http.StatusTooManyRequests
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, answer)
	}))
	defer s.Close()
	bot := &Telegram{Token: "T0K", API: s.URL}

	answer = `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 7","parameters":{"retry_after":7}}`
	err := bot.Call(context.Background(), "getUpdates", map[string]any{}, nil)
	var limited *RateLimited
	if !errors.As(err, &limited) {
		t.Fatalf("err = %v, want a *RateLimited", err)
	}
	if limited.After != 7*time.Second || limited.Method != "getUpdates" {
		t.Errorf("got %+v, want 7s for getUpdates", limited)
	}
	if strings.Contains(err.Error(), "T0K") {
		t.Errorf("the error shows the token: %v", err)
	}

	// The same refusal with HTTP 200, as "ok": false.
	status = http.StatusOK
	if err := bot.Call(context.Background(), "getUpdates", map[string]any{}, nil); !errors.As(err, &limited) {
		t.Errorf("err = %v, want a *RateLimited whatever the HTTP status", err)
	}

	// Without the number of seconds there is nothing to wait for: an
	// ordinary failure.
	status = http.StatusTooManyRequests
	answer = `{"ok":false,"error_code":429,"description":"Too Many Requests"}`
	err = bot.Call(context.Background(), "getUpdates", map[string]any{}, nil)
	if err == nil || errors.As(err, &limited) {
		t.Errorf("err = %v, want a failure that is not a *RateLimited", err)
	}
}

// A notification that Telegram refuses for a few seconds must not be lost:
// several agents that ask at once are exactly when it happens.
func TestAMessageRefusedForSendingTooMuchIsSentAfterTheWait(t *testing.T) {
	b := &busyBot{trip: 3}
	bot := busy(t, b)
	id, err := bot.SendText(context.Background(), "hello", 0)
	if err != nil || id != 1 {
		t.Fatalf("SendText = %d, %v; want message 1", id, err)
	}
	if sends, early := b.count(); sends != 2 || early != 0 {
		t.Errorf("the bot got %d requests, %d of them too early; want 2 and 0", sends, early)
	}
	if got := b.clock.waits(); !slices.Equal(got, []time.Duration{3 * time.Second}) {
		t.Errorf("waited %v, want once for 3s", got)
	}
}

// One refusal holds back every message through that bot, and those that wait
// leave one after the other. Ten prompts that all slept the same time and
// woke together would only be refused again.
func TestMessagesThatWaitLeaveOneAfterTheOther(t *testing.T) {
	b := &busyBot{trip: 5}
	bot := busy(t, b)
	b.clock.hold = true
	errs := make(chan error, 3)
	send := func() {
		_, err := bot.SendText(context.Background(), "hello", 0)
		errs <- err
	}
	go send()
	eventually(t, "the refused message to wait", func() bool { return len(b.clock.waits()) == 1 })
	go send()
	go send()
	eventually(t, "the other two to wait", func() bool { return len(b.clock.waits()) == 3 })
	if sends, _ := b.count(); sends != 1 {
		t.Errorf("the bot got %d requests while it had said to wait, want only the first", sends)
	}
	want := []time.Duration{5 * time.Second, 6 * time.Second, 7 * time.Second}
	if got := b.clock.waits(); !slices.Equal(got, want) {
		t.Errorf("they wait %v, want %v: one after the other", got, want)
	}
	b.clock.forward(7 * time.Second)
	for range 3 {
		if err := <-errs; err != nil {
			t.Errorf("a message was not delivered: %v", err)
		}
	}
	if sends, early := b.count(); sends != 4 || early != 0 {
		t.Errorf("the bot got %d requests, %d of them too early; want 4 and 0", sends, early)
	}
}

// A wait that does not fit into the time the caller has is returned at once,
// so the caller can serve others and come back. And while the bot is known
// to refuse, it is not asked at all.
func TestAWaitThatDoesNotFitIsReturnedAtOnce(t *testing.T) {
	b := &busyBot{trip: 60}
	bot := busy(t, b)
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_, err := bot.SendText(ctx, "hello", 0)
		cancel()
		var limited *RateLimited
		if !errors.As(err, &limited) || limited.After != 60*time.Second {
			t.Fatalf("err = %v, want a *RateLimited for 60s", err)
		}
	}
	if sends, _ := b.count(); sends != 1 {
		t.Errorf("the bot got %d requests, want 1: the second came while it was known to refuse", sends)
	}
	if got := b.clock.waits(); len(got) != 0 {
		t.Errorf("waited %v, want no waiting", got)
	}
}

// Only messages wait. Taking the buttons off a message comes right before a
// key is pressed, and the poll for replies holds a request for a long time:
// neither may be held back or hold a message back.
func TestOnlyMessagesAreHeldBack(t *testing.T) {
	b := &busyBot{trip: 60}
	bot := busy(t, b)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := bot.SendText(ctx, "hello", 0); err == nil {
		t.Fatal("a refused message was reported as sent")
	}
	for _, method := range []string{"editMessageReplyMarkup", "answerCallbackQuery", "getUpdates"} {
		if err := bot.Call(ctx, method, map[string]any{}, nil); err != nil {
			t.Errorf("%s while messages wait: %v", method, err)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.other) != 3 {
		t.Errorf("the bot got %v, want all three calls", b.other)
	}
	if got := b.clock.waits(); len(got) != 0 {
		t.Errorf("waited %v, want no waiting", got)
	}
}

// Whoever waits must stop when its context ends.
func TestAMessageThatWaitsStopsWhenItsContextEnds(t *testing.T) {
	b := &busyBot{trip: 5}
	bot := busy(t, b)
	b.clock.hold = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := bot.SendText(ctx, "hello", 0)
		done <- err
	}()
	eventually(t, "the refused message to wait", func() bool { return len(b.clock.waits()) == 1 })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the message kept waiting after its context ended")
	}
	if sends, _ := b.count(); sends != 1 {
		t.Errorf("the bot got %d requests, want 1", sends)
	}
}

// A bot that refuses again and again is not asked for ever: after a few
// tries the caller gets the refusal and decides.
func TestABotThatKeepsRefusingIsNotAskedForEver(t *testing.T) {
	b := &busyBot{always: 1}
	bot := busy(t, b)
	done := make(chan error, 1)
	go func() {
		_, err := bot.SendText(context.Background(), "hello", 0)
		done <- err
	}()
	select {
	case err := <-done:
		var limited *RateLimited
		if !errors.As(err, &limited) {
			t.Errorf("err = %v, want a *RateLimited", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the bot is still being asked")
	}
	if sends, _ := b.count(); sends != 3 {
		t.Errorf("the bot was asked %d times, want 3", sends)
	}
}

func TestTheSystemClockWaitsForTheMomentOrTheContext(t *testing.T) {
	var c SystemClock
	start := time.Now()
	if err := c.Until(context.Background(), start.Add(40*time.Millisecond)); err != nil {
		t.Fatalf("Until: %v", err)
	}
	if waited := time.Since(start); waited < 40*time.Millisecond {
		t.Errorf("returned after %s, before the moment had come", waited)
	}
	if err := c.Until(context.Background(), start); err != nil {
		t.Errorf("a moment that has passed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Until(ctx, time.Now().Add(time.Hour)); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if now := c.Now(); now.Before(start) {
		t.Errorf("Now = %v, before the test started at %v", now, start)
	}
}
