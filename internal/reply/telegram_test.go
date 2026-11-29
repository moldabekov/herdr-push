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
}

func (b *fakeBot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var params map[string]any
	_ = json.Unmarshal(body, &params)
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/getUpdates"):
		var ups []map[string]any
		if params["offset"].(float64) == -1 {
			ups = []map[string]any{{"update_id": 9}} // a stale update from before the start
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
	}
}

func msg(id int64, chat int64, text string, replyTo int64) map[string]any {
	m := map[string]any{"message_id": id, "chat": map[string]any{"id": chat}, "text": text}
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
	want := []string{"📨 Sent to api / 1", "⌨️ Pressed esc", "Reply to a notification", "I don't know which agent", "<pre>Allow &lt;edit&gt;?</pre>", "⚠️ api / 1 · claude-code — blocked: Fix tests"}
	for i, w := range want {
		if !strings.Contains(texts[i], w) {
			t.Errorf("reply %d = %q, want it to contain %q", i, texts[i], w)
		}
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
