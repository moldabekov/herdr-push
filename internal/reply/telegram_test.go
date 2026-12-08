package reply

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yatping/herdr-push/internal/herdr"
	"github.com/yatping/herdr-push/internal/notify"
)

type fakeBackend struct {
	mu    sync.Mutex
	sends []string
	keys  []string
}

func (f *fakeBackend) Name() string                                { return "core" }
func (f *fakeBackend) Available(context.Context) bool              { return true }
func (f *fakeBackend) Watch(context.Context, herdr.Observer) error { return nil }
func (f *fakeBackend) Read(context.Context, string, int) (string, error) {
	return "Allow <edit>?", nil
}
func (f *fakeBackend) Send(_ context.Context, addr, text string, blocked bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	force := ""
	if blocked {
		force = " (force)"
	}
	f.sends = append(f.sends, addr+": "+text+force)
	return nil
}
func (f *fakeBackend) Keys(_ context.Context, addr string, keys []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, addr+": "+strings.Join(keys, " "))
	return nil
}

// fakeBot serves getUpdates from a queue and records sendMessage.
type fakeBot struct {
	mu      sync.Mutex
	updates [][]map[string]any
	said    []map[string]any
	calls   []call
	// The next polls for new updates fail: garbled answers them with a body
	// that is not JSON, broken with an HTTP 500.
	garbled, broken int
}

type call struct {
	method string
	params map[string]any
}

func (b *fakeBot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var params map[string]any
	_ = json.Unmarshal(body, &params)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, call{r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], params})
	switch {
	case strings.HasSuffix(r.URL.Path, "/getUpdates"):
		var ups []map[string]any
		if params["offset"].(float64) == -1 {
			ups = []map[string]any{{"update_id": 9}} // a stale update from before the start
		} else if b.garbled > 0 {
			b.garbled--
			_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":10,"message":{"text":"cut off he`)
			return
		} else if b.broken > 0 {
			b.broken--
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		} else if len(b.updates) > 0 {
			ups, b.updates = b.updates[0], b.updates[1:]
		} else {
			b.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			b.mu.Lock()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": ups})
	case strings.HasSuffix(r.URL.Path, "/sendMessage"):
		b.said = append(b.said, params)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 500 + len(b.said)}})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}
}

// msg is a message in a private chat: there the sender's id is the chat's id.
func msg(id int64, chat int64, text string, replyTo int64) map[string]any {
	return msgFrom(id, chat, chat, text, replyTo)
}

// msgFrom is a message from one user in any chat. from 0 leaves the sender out.
func msgFrom(id, chat, from int64, text string, replyTo int64) map[string]any {
	m := map[string]any{"message_id": id, "chat": map[string]any{"id": chat}, "text": text}
	if from != 0 {
		m["from"] = map[string]any{"id": from, "is_bot": false, "first_name": "P"}
	}
	if replyTo != 0 {
		m["reply_to_message"] = map[string]any{"message_id": replyTo, "chat": map[string]any{"id": chat}}
	}
	return map[string]any{"update_id": id, "message": m}
}

func TestRepliesReachOnlyTheRightAgentFromTheRightChat(t *testing.T) {
	bot := &fakeBot{updates: [][]map[string]any{{
		msg(10, 666, "rm -rf /", 77),  // another chat: ignored
		msg(11, 123, "1", 77),         // a reply to the notification about t7
		msg(12, 123, "/keys esc", 77), // keys
		msg(13, 123, "hello", 0),      // not a reply
		msg(14, 123, "yes", 78),       // a reply to an unknown message
		msg(15, 123, "/read", 77),     // read the screen
		msg(16, 123, "/agents", 0),    // list
	}}}
	s := httptest.NewServer(bot)
	defer s.Close()

	backend := &fakeBackend{}
	agent := herdr.Agent{Source: "core", Address: "t7", App: "claude-code", Where: "api / 1", State: "blocked", Title: "Fix tests"}
	r := &Telegram{
		Bot:    &notify.Telegram{Token: "x", ChatID: "123", API: s.URL},
		Agents: func() []herdr.Agent { return []herdr.Agent{agent} },
		Lookup: func(key string) (herdr.Backend, herdr.Agent, bool) {
			if key == agent.Key() {
				return backend, agent, true
			}
			return nil, herdr.Agent{}, false
		},
		Logf: func(string, ...any) {},
	}
	r.Remember(77, agent.Key())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go r.Run(ctx)
	for {
		bot.mu.Lock()
		n := len(bot.said)
		bot.mu.Unlock()
		if n >= 6 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("only %d replies were sent", n)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()

	backend.mu.Lock()
	defer backend.mu.Unlock()
	if strings.Join(backend.sends, "|") != "t7: 1 (force)" {
		t.Errorf("sends = %v (the other chat's message must never arrive)", backend.sends)
	}
	if strings.Join(backend.keys, "|") != "t7: esc" {
		t.Errorf("keys = %v", backend.keys)
	}
	bot.mu.Lock()
	defer bot.mu.Unlock()
	var texts []string
	for _, p := range bot.said {
		if p["chat_id"] != "123" {
			t.Errorf("answered chat %v", p["chat_id"])
		}
		texts = append(texts, p["text"].(string))
	}
	want := []string{"📨 Sent to api / 1 (t7)", "⌨️ Pressed esc in api / 1 (t7)", "Reply to a notification", "I don't know which agent", "<pre>Allow &lt;edit&gt;?</pre>", "⚠️ api / 1 (t7) · claude-code — blocked: Fix tests"}
	for i, w := range want {
		if !strings.Contains(texts[i], w) {
			t.Errorf("reply %d = %q, want it to contain %q", i, texts[i], w)
		}
	}
}

// A program names its own state (OSC 7501), so the state is as untrusted as a
// title: it must not reach Telegram as markup.
func TestAgentsListEscapesTheStateAProgramReports(t *testing.T) {
	r := &Telegram{Agents: func() []herdr.Agent {
		return []herdr.Agent{{Source: "core", Address: "t7", App: "tool", State: `<a href="https://example.com">idle</a>`}}
	}}
	got := r.list()
	if strings.Contains(got, "<a ") || !strings.Contains(got, "&lt;a href=") {
		t.Errorf("list = %q, want the state escaped", got)
	}
}

// offsets lists the offset of every getUpdates call so far.
func (b *fakeBot) offsets() []float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []float64
	for _, c := range b.calls {
		if c.method == "getUpdates" {
			out = append(out, c.params["offset"].(float64))
		}
	}
	return out
}

func (b *fakeBot) texts() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, p := range b.said {
		out = append(out, p["text"].(string))
	}
	return out
}

func waitUntil(t *testing.T, ctx context.Context, what string, ok func() bool) {
	t.Helper()
	for !ok() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func count(xs []float64, x float64) int {
	n := 0
	for _, v := range xs {
		if v == x {
			n++
		}
	}
	return n
}

// Anyone can write to a bot, so a batch of pending updates can be something
// this program cannot read. Asking for the same batch again would stop
// replies for good; dropping the backlog loses at most some answers.
func TestABatchThatCannotBeReadIsSkippedNotAskedForForever(t *testing.T) {
	bot := &fakeBot{garbled: 1, updates: [][]map[string]any{{msg(30, 123, "/agents", 0)}}}
	s := httptest.NewServer(bot)
	defer s.Close()
	r := &Telegram{
		Bot:    &notify.Telegram{Token: "x", ChatID: "123", API: s.URL},
		Agents: func() []herdr.Agent { return nil },
		Logf:   func(string, ...any) {},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go r.Run(ctx)
	waitUntil(t, ctx, "the answer to /agents", func() bool { return len(bot.texts()) >= 1 })
	cancel()
	if got := bot.texts()[0]; !strings.Contains(got, "No agents") {
		t.Errorf("answer = %q", got)
	}
	// -1 at the start, 10 garbled, -1 again to drop the backlog, then 10 on.
	if got := bot.offsets(); len(got) < 4 || got[0] != -1 || got[1] != 10 || got[2] != -1 || got[3] != 10 {
		t.Errorf("getUpdates offsets = %v, want the backlog dropped once after the garbled batch", got)
	}
}

// A failed request says nothing about the updates themselves: they must be
// asked for again, not dropped.
func TestAFailedPollIsRetriedWithoutDroppingUpdates(t *testing.T) {
	bot := &fakeBot{broken: 1, updates: [][]map[string]any{{msg(30, 123, "/agents", 0)}}}
	s := httptest.NewServer(bot)
	defer s.Close()
	r := &Telegram{
		Bot:    &notify.Telegram{Token: "x", ChatID: "123", API: s.URL},
		Agents: func() []herdr.Agent { return nil },
		Logf:   func(string, ...any) {},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	go r.Run(ctx)
	waitUntil(t, ctx, "the answer to /agents", func() bool { return len(bot.texts()) >= 1 })
	cancel()
	if got := bot.offsets(); count(got, -1) != 1 {
		t.Errorf("getUpdates offsets = %v, want the backlog dropped only at the start", got)
	}
}

func TestRememberForgetsTheOldest(t *testing.T) {
	r := &Telegram{}
	for i := int64(0); i < keepTargets+5; i++ {
		r.Remember(i, "k")
	}
	if _, ok := r.target(0); ok {
		t.Error("the oldest message was kept")
	}
	if _, ok := r.target(keepTargets + 4); !ok {
		t.Error("the newest message was dropped")
	}
}

// tap is a button press in a private chat, by the person the chat belongs to.
func tap(id int64, chat int64, data string, note int64) map[string]any {
	return tapFrom(id, chat, chat, data, note)
}

func tapFrom(id, chat, from int64, data string, note int64) map[string]any {
	return map[string]any{"update_id": id, "callback_query": map[string]any{
		"id": "cb" + string(rune('0'+id%10)), "data": data,
		"from":    map[string]any{"id": from, "is_bot": false, "first_name": "P"},
		"message": map[string]any{"message_id": note, "chat": map[string]any{"id": chat}},
	}}
}

// A chat id says where a message was posted, not who wrote it. In a group
// everyone posts in the same chat, so the sender is what must be checked.
func TestOnlyAnAllowedPersonCanAnswerInAGroup(t *testing.T) {
	const group, owner, guest = -100500, 42, 43
	anonymous := msgFrom(13, group, owner, "from the owner's id, but sent as the group", 77)
	anonymous["message"].(map[string]any)["sender_chat"] = map[string]any{"id": group, "type": "supergroup"}
	bot := &fakeBot{updates: [][]map[string]any{{
		msgFrom(10, group, guest, "guest text", 77),
		msgFrom(11, group, 0, "no sender", 77),
		tapFrom(12, group, guest, "key:esc", 77),
		anonymous,
		msgFrom(14, group, owner, "owner text", 77),
		tapFrom(15, group, owner, "key:esc", 77),
	}}}
	s := httptest.NewServer(bot)
	defer s.Close()
	backend := &fakeBackend{}
	agent := herdr.Agent{Source: "core", Address: "t7", App: "claude-code", Where: "api / 1", State: "working"}
	r := &Telegram{
		Bot:          &notify.Telegram{Token: "x", ChatID: "-100500", API: s.URL},
		AllowedUsers: []int64{owner},
		Lookup:       func(string) (herdr.Backend, herdr.Agent, bool) { return backend, agent, true },
		Agents:       func() []herdr.Agent { return nil },
		Logf:         func(string, ...any) {},
	}
	r.Remember(77, agent.Key())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go r.Run(ctx)
	answered := func() int {
		bot.mu.Lock()
		defer bot.mu.Unlock()
		n := 0
		for _, c := range bot.calls {
			if c.method == "answerCallbackQuery" {
				n++
			}
		}
		return n
	}
	waitUntil(t, ctx, "the owner's tap to be answered", func() bool { return answered() >= 1 })
	cancel()
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if got := strings.Join(backend.sends, "|"); got != "t7: owner text" {
		t.Errorf("sends = %q, want only the owner's text", got)
	}
	if answered() != 1 {
		t.Errorf("%d taps were answered, want only the owner's", answered())
	}
}

// With no list of users the chat must be a private one, where the only
// sender is the person the chat belongs to.
func TestInAPrivateChatTheSenderMustBeThePersonItBelongsTo(t *testing.T) {
	bot := &fakeBot{updates: [][]map[string]any{{
		msgFrom(10, 123, 0, "no sender", 77),
		msgFrom(11, 123, 999, "someone else's id", 77),
		msgFrom(12, 123, 123, "the person", 77),
	}}}
	s := httptest.NewServer(bot)
	defer s.Close()
	backend := &fakeBackend{}
	agent := herdr.Agent{Source: "core", Address: "t7", App: "claude-code", State: "working"}
	r := &Telegram{
		Bot:    &notify.Telegram{Token: "x", ChatID: "123", API: s.URL},
		Lookup: func(string) (herdr.Backend, herdr.Agent, bool) { return backend, agent, true },
		Agents: func() []herdr.Agent { return nil },
		Logf:   func(string, ...any) {},
	}
	r.Remember(77, agent.Key())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go r.Run(ctx)
	waitUntil(t, ctx, "the person's message", func() bool { return len(bot.texts()) >= 1 })
	cancel()
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if got := strings.Join(backend.sends, "|"); got != "t7: the person" {
		t.Errorf("sends = %q, want only the person's text", got)
	}
}

func TestButtonsPressKeysOnlyWhileTheAgentWaits(t *testing.T) {
	bot := &fakeBot{updates: [][]map[string]any{{
		tap(20, 666, "key:1", 77), // another chat: ignored
		tap(21, 123, "key:2", 77), // pressed while blocked
		tap(22, 123, "key:x", 77), // not a key we offer
	}}}
	s := httptest.NewServer(bot)
	defer s.Close()
	backend := &fakeBackend{}
	agent := herdr.Agent{Source: "core", Address: "t7", App: "claude-code", Where: "api / 1", State: "blocked"}
	var mu sync.Mutex
	r := &Telegram{
		Bot: &notify.Telegram{Token: "x", ChatID: "123", API: s.URL},
		Lookup: func(string) (herdr.Backend, herdr.Agent, bool) {
			mu.Lock()
			defer mu.Unlock()
			return backend, agent, true
		},
		Agents: func() []herdr.Agent { return nil },
		Logf:   func(string, ...any) {},
	}
	r.Remember(77, agent.Key())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go r.Run(ctx)

	waitFor := func(what string, ok func() bool) {
		for !ok() {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", what)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	answers := func() []string {
		bot.mu.Lock()
		defer bot.mu.Unlock()
		var out []string
		for _, p := range bot.calls {
			if p.method == "answerCallbackQuery" {
				out = append(out, p.params["text"].(string))
			}
		}
		return out
	}
	waitFor("two answers", func() bool { return len(answers()) >= 2 })
	if a := answers(); a[0] != "Pressed 2" || a[1] != "Unknown button." {
		t.Errorf("answers = %v", a)
	}

	// The agent moves on; an old button must not type into its new screen.
	mu.Lock()
	agent.State = "working"
	mu.Unlock()
	bot.mu.Lock()
	bot.updates = append(bot.updates, []map[string]any{tap(23, 123, "key:1", 77)})
	bot.mu.Unlock()
	waitFor("the stale tap", func() bool { return len(answers()) >= 3 })
	cancel()
	if a := answers(); a[2] != "It isn't waiting for an answer any more." {
		t.Errorf("stale answer = %q", a[2])
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if strings.Join(backend.keys, "|") != "t7: 2" {
		t.Errorf("keys = %v", backend.keys)
	}
	bot.mu.Lock()
	defer bot.mu.Unlock()
	edits := 0
	for _, p := range bot.calls {
		if p.method == "editMessageReplyMarkup" {
			edits++
		}
	}
	if edits != 2 {
		t.Errorf("buttons removed %d times, want after the press and after the stale tap", edits)
	}
}
