package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Clock tells the time and waits for a moment to come.
type Clock interface {
	Now() time.Time
	// Until returns nil once at has come, or ctx's error if ctx ends first.
	Until(ctx context.Context, at time.Time) error
}

// SystemClock is the real time.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }

func (SystemClock) Until(ctx context.Context, at time.Time) error {
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RateLimited is the error of a request that Telegram refused because the
// bot sent too much. Nothing was delivered, and the same request may be made
// again once After has passed.
type RateLimited struct {
	Method string
	After  time.Duration
}

func (e *RateLimited) Error() string {
	return fmt.Sprintf("telegram %s: too many requests, retry after %s", e.Method, e.After)
}

// limited reads a Bot API answer that reports a failure, and returns a
// *RateLimited if it says how long to wait, and nil for every other answer.
func limited(method string, answer []byte) error {
	var resp struct {
		Parameters struct {
			RetryAfter int64 `json:"retry_after"`
		} `json:"parameters"`
	}
	if json.Unmarshal(answer, &resp) != nil || resp.Parameters.RetryAfter <= 0 {
		return nil
	}
	return &RateLimited{Method: method, After: time.Duration(resp.Parameters.RetryAfter) * time.Second}
}

const (
	// sendSpacing is the time between two messages that waited for the same
	// refusal. Telegram asks for at most one message a second in one chat.
	sendSpacing = time.Second
	// minSendTime is what a message that waited must have left of its
	// deadline to be sent.
	minSendTime = 5 * time.Second
	// sendTries is how often one message is tried before the refusal goes
	// back to the caller.
	sendTries = 3
)

// pace holds messages back after Telegram refused one for sending too much.
// The zero value holds nothing back, and nothing is held back before the
// first refusal: only the number in a refusal says what Telegram allows.
type pace struct {
	mu     sync.Mutex
	paused time.Time // Telegram refuses a message before this
	next   time.Time // the first moment that no waiting message has taken
}

// hold records that Telegram refuses messages for d from now.
func (p *pace) hold(now time.Time, d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if end := now.Add(d); end.After(p.paused) {
		p.paused = end
	}
	if p.next.Before(p.paused) {
		p.next = p.paused
	}
}

// slot returns the moment a message may leave, and takes that moment so that
// the next message gets a later one. It returns now when nothing is held
// back. It takes nothing when the moment is later than latest: the caller
// will not wait that long.
func (p *pace) slot(now, latest time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !now.Before(p.next) {
		return now
	}
	at := p.next
	if !at.After(latest) {
		p.next = at.Add(sendSpacing)
	}
	return at
}

// refuses reports whether Telegram is known to refuse a message at now.
func (p *pace) refuses(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return now.Before(p.paused)
}

func (t *Telegram) clock() Clock {
	if t.Clock != nil {
		return t.Clock
	}
	return SystemClock{}
}

// budget is how long a message may wait before it is sent: what its context
// has left, less the time to send it.
func budget(ctx context.Context) time.Duration {
	left := DefaultTimeout
	if deadline, ok := ctx.Deadline(); ok {
		left = time.Until(deadline)
	}
	return left - minSendTime
}

// turn waits until a message may leave. It returns a *RateLimited at once,
// without waiting, when that moment is later than the message can wait.
func (t *Telegram) turn(ctx context.Context, method string) error {
	clock := t.clock()
	for {
		now, most := clock.Now(), budget(ctx)
		at := t.pace.slot(now, now.Add(most))
		if !at.After(now) {
			return nil
		}
		if wait := at.Sub(now); wait > most {
			return &RateLimited{Method: method, After: wait}
		}
		if err := clock.Until(ctx, at); err != nil {
			return err
		}
		if !t.pace.refuses(clock.Now()) {
			return nil
		}
		// Telegram refused another message meanwhile, for longer: this
		// moment is no good any more.
	}
}

// The Bot API methods that post a message.
const (
	methodSendMessage = "sendMessage"
	methodSendRich    = "sendRichMessage"
	methodEditText    = "editMessageText"
	methodEditMarkup  = "editMessageReplyMarkup"
)

// send calls a method that posts a message. When Telegram refuses it for
// sending too much, it waits as long as Telegram says and tries again, and
// so does every other message through this bot. Calls that post nothing
// (an edit, an answer to a tap) go through Call and never wait.
func (t *Telegram) send(ctx context.Context, method string, params map[string]any, files []File, result any) error {
	var err error
	for range sendTries {
		if err = t.turn(ctx, method); err != nil {
			return err
		}
		err = t.CallFiles(ctx, method, params, files, result)
		var refusal *RateLimited
		if !errors.As(err, &refusal) {
			return err
		}
		t.pace.hold(t.clock().Now(), refusal.After)
	}
	return err
}
