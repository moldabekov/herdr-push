package reply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
	"github.com/moldabekov/herdr-push/internal/watch"
)

// fakeBackend is a terminal: it shows a screen and records what is typed.
type fakeBackend struct {
	mu      sync.Mutex
	screen  string
	readErr error
	reads   int
	asked   []int  // the number of lines each Read asked for
	onRead  func() // runs once, while the screen is being read
	onKeys  func() // runs once, after keys were pressed
	keysErr error  // what pressing keys fails with
	sendErr error  // what typing fails with
	sends   []string
	keys    []string
	acts    []string                  // what was pressed and typed, in order
	at      map[string]herdr.Terminal // what a look at an address finds
	lookErr error                     // what a look fails with
	looks   int
}

// Look says how the terminal at an address is right now.
func (f *fakeBackend) Look(_ context.Context, address string) (herdr.Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.looks++
	if f.lookErr != nil {
		return herdr.Terminal{}, f.lookErr
	}
	t, ok := f.at[address]
	if !ok {
		return herdr.Terminal{}, errors.New("hc get: no terminal " + address)
	}
	return t, nil
}

// done returns what was pressed and typed so far, in order.
func (f *fakeBackend) done() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.acts, "|")
}

func (f *fakeBackend) Name() string                                { return "core" }
func (f *fakeBackend) Available(context.Context) bool              { return true }
func (f *fakeBackend) Watch(context.Context, herdr.Observer) error { return nil }

func (f *fakeBackend) show(screen string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen = screen
}

func (f *fakeBackend) Read(_ context.Context, _ string, lines int) (string, error) {
	f.mu.Lock()
	f.reads++
	f.asked = append(f.asked, lines)
	screen, err, during := herdr.Tail(f.screen, lines), f.readErr, f.onRead
	f.onRead = nil
	f.mu.Unlock()
	if during != nil {
		during()
	}
	return screen, err
}

func (f *fakeBackend) Send(_ context.Context, addr, text string, blocked bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	force := ""
	if blocked {
		force = " (force)"
	}
	f.sends = append(f.sends, addr+": "+text+force)
	f.acts = append(f.acts, "send "+addr+": "+text+force)
	return f.sendErr
}

func (f *fakeBackend) Keys(_ context.Context, addr string, keys []string) error {
	f.mu.Lock()
	f.keys = append(f.keys, addr+": "+strings.Join(keys, " "))
	f.acts = append(f.acts, "keys "+addr+": "+strings.Join(keys, " "))
	after, err := f.onKeys, f.keysErr
	f.onKeys = nil
	f.mu.Unlock()
	if after != nil {
		after()
	}
	return err
}

// typed returns everything typed and pressed so far, as "sends" and "keys".
func (f *fakeBackend) typed() (sends, keys string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.sends, "|"), strings.Join(f.keys, "|")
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
	// failDrop names the requests to drop the backlog (offset -1) that fail,
	// counted from 0.
	failDrop map[int]bool
	drops    int
	// busy makes the next message be refused for sending too much, with
	// this many seconds to wait. refused counts those refusals.
	busy, refused int
	// noRich refuses every rich message, as a Bot API that cannot show one.
	// failEdit refuses every change of a message's text.
	noRich, failEdit bool
	onEdit           func() // runs when a message's text is changed
	// noAsk refuses every message that asks the person to write.
	noAsk bool
	// onRich runs once, while the next rich message is on its way.
	onRich func()
}

type call struct {
	method string
	params map[string]any
}

func (b *fakeBot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	params := asked(r)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, call{r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], params})
	switch {
	case strings.HasSuffix(r.URL.Path, "/getUpdates"):
		var ups []map[string]any
		offset := params["offset"].(float64)
		if offset == -1 {
			b.drops++
			if b.failDrop[b.drops-1] {
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			}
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
			var batch []map[string]any
			batch, b.updates = b.updates[0], b.updates[1:]
			for _, u := range batch { // as Telegram does: nothing from before the offset
				if id, _ := u["update_id"].(int64); float64(id) >= offset {
					ups = append(ups, u)
				}
			}
		} else {
			b.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			b.mu.Lock()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": ups})
	case strings.HasSuffix(r.URL.Path, "/sendMessage"):
		if b.busy > 0 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after %d","parameters":{"retry_after":%d}}`, b.busy, b.busy)
			b.busy, b.refused = 0, b.refused+1
			return
		}
		if markup, _ := params["reply_markup"].(map[string]any); b.noAsk && markup["force_reply"] == true {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: no"}`)
			return
		}
		b.said = append(b.said, params)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 500 + len(b.said)}})
	case strings.HasSuffix(r.URL.Path, "/sendRichMessage"):
		if b.noRich {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: RICH_MESSAGE_INVALID"}`)
			return
		}
		if during := b.onRich; during != nil {
			b.onRich = nil
			b.mu.Unlock()
			during()
			b.mu.Lock()
		}
		b.said = append(b.said, params)
		id := 500 + len(b.said)
		result := map[string]any{"message_id": id}
		if thread := params["message_thread_id"]; thread != nil { // as Telegram does
			result["message_thread_id"] = thread
		}
		if params[filesSent] != nil { // as Telegram does: the picture comes back with a file id
			photo := []any{map[string]any{"file_id": fmt.Sprintf("pic-%d", id), "width": 800, "height": 400}}
			result["rich_message"] = map[string]any{"blocks": []any{map[string]any{"type": "details", "blocks": []any{map[string]any{"type": "photo", "photo": photo}}}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	case strings.HasSuffix(r.URL.Path, "/editMessageText"):
		if b.onEdit != nil {
			b.onEdit()
		}
		if b.failEdit {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: message can't be edited"}`)
			return
		}
		// As Telegram does: the changed message comes back, and a picture
		// that was sent with the change has a file id of its own.
		id, _ := params["message_id"].(float64)
		result := map[string]any{"message_id": id}
		if params[filesSent] != nil {
			photo := []any{map[string]any{"file_id": fmt.Sprintf("pic-%.0f-again", id), "width": 800, "height": 400}}
			result["rich_message"] = map[string]any{"blocks": []any{map[string]any{"type": "photo", "photo": photo}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}
}

// filesSent is where asked notes how many files came with a call.
const filesSent = "#files"

// asked reads the parameters of a Bot API call, sent as JSON or, with a
// file, as a form.
func asked(r *http.Request) map[string]any {
	params := map[string]any{}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &params)
		return params
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		return params
	}
	for k, v := range r.MultipartForm.Value {
		var decoded any
		if json.Unmarshal([]byte(v[0]), &decoded) != nil {
			decoded = v[0]
		}
		params[k] = decoded
	}
	if n := len(r.MultipartForm.File); n > 0 {
		params[filesSent] = float64(n)
	}
	return params
}

// shown is the text of a message as it was sent: the HTML of a plain one or
// of a rich one.
func shown(params map[string]any) string {
	if text, ok := params["text"].(string); ok {
		return text
	}
	rich, _ := params["rich_message"].(map[string]any)
	text, _ := rich["html"].(string)
	return text
}

// edit is one change of a message's text.
type edit struct {
	id    int64
	html  string
	media bool // it names its picture again
}

func (b *fakeBot) edits() []edit {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []edit
	for _, c := range b.calls {
		if c.method != "editMessageText" {
			continue
		}
		rich, _ := c.params["rich_message"].(map[string]any)
		id, _ := c.params["message_id"].(float64)
		out = append(out, edit{int64(id), shown(c.params), rich["media"] != nil})
	}
	return out
}

// dropped lists the messages whose buttons were taken away.
func (b *fakeBot) dropped() []int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []int64
	for _, c := range b.calls {
		if id, ok := c.params["message_id"].(float64); ok && c.method == "editMessageReplyMarkup" {
			out = append(out, int64(id))
		}
	}
	return out
}

// last returns the parameters of the message sent last.
func (b *fakeBot) last() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.said) == 0 {
		return nil
	}
	return b.said[len(b.said)-1]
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

// lastID is the id of the message the bot sent last.
func (b *fakeBot) lastID() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return int64(500 + len(b.said))
}

// answers lists the toast of every answered tap.
func (b *fakeBot) answers() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, c := range b.calls {
		if c.method == "answerCallbackQuery" {
			out = append(out, c.params["text"].(string))
		}
	}
	return out
}

// buttons lists the callback data of the buttons on the message sent last.
func (b *fakeBot) buttons() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.said) == 0 {
		return ""
	}
	markup, _ := b.said[len(b.said)-1]["reply_markup"].(map[string]any)
	rows, _ := markup["inline_keyboard"].([]any)
	var out []string
	for _, row := range rows {
		for _, btn := range row.([]any) {
			out = append(out, btn.(map[string]any)["callback_data"].(string))
		}
	}
	return strings.Join(out, " ")
}

func (b *fakeBot) lastText() string {
	texts := b.texts()
	if len(texts) == 0 {
		return ""
	}
	return texts[len(texts)-1]
}

// rig is a reply.Telegram on a real watcher, with a fake bot and terminal.
// A notification goes the whole way: the watcher reads the screen, the bot
// sends it, and the delivery reaches the reply side as in the program.
type rig struct {
	t       *testing.T
	bot     *fakeBot
	backend *fakeBackend
	w       *watch.Watcher
	r       *Telegram
	logMu   sync.Mutex
	logged  []string // read it through log: Run writes it from its own goroutine
}

// newRig is a rig whose bot sends the plain layout.
func newRig(t *testing.T) *rig { return newRigWith(t, true) }

// newRichRig is a rig whose bot lays its messages out for reading.
func newRichRig(t *testing.T) *rig { return newRigWith(t, false) }

func newRigWith(t *testing.T, plain bool) *rig {
	t.Helper()
	g := &rig{t: t, bot: &fakeBot{}, backend: &fakeBackend{}}
	s := httptest.NewServer(g.bot)
	t.Cleanup(s.Close)
	logf := func(format string, args ...any) {
		g.logMu.Lock()
		defer g.logMu.Unlock()
		g.logged = append(g.logged, fmt.Sprintf(format, args...))
	}
	bot := &notify.Telegram{Token: "x", ChatID: "123", API: s.URL, Plain: plain, ReplyHint: true, ReplyMachines: []string{"local"}, Logf: logf}
	g.w = &watch.Watcher{
		ScreenLines: 8,
		Targets:     []watch.Target{{Notifier: bot, Wants: func(string) bool { return true }}},
		Logf:        logf,
	}
	g.r = &Telegram{
		Bot:         bot,
		Watcher:     g.w,
		Backends:    map[string]herdr.Backend{"core": g.backend},
		ScreenLines: 8,
		Logf:        logf,
	}
	g.w.OnSent = g.r.Delivered
	g.w.OnChange = g.r.Changed
	t.Cleanup(g.r.bg.Wait)
	return g
}

// log returns everything logged so far.
func (g *rig) log() string {
	g.logMu.Lock()
	defer g.logMu.Unlock()
	return strings.Join(g.logged, "\n")
}

// t7 is the agent the tests talk to.
func t7(state string) herdr.Agent {
	return herdr.Agent{Source: "core", Address: "t7", App: "claude-code", Where: "api / 1", State: state, Title: "Fix tests"}
}

// sees reports an agent to the watcher and, as the watcher does, tells the
// reply side of a change and sends the notification its state calls for. It returns the id of the message the bot
// sent last.
func (g *rig) sees(a herdr.Agent) int64 {
	g.t.Helper()
	_, before, _ := g.w.Agent(a.Key())
	ev := g.w.Observe(a, false)
	_, rev, _ := g.w.Agent(a.Key())
	if rev != before { // as the stream does: a change is told before its notification goes out
		g.w.OnChange(a, rev)
	}
	if ev != "" {
		g.w.Notify(context.Background(), g.backend, a, ev, rev)
	}
	return g.bot.lastID()
}

// becomes is sees for the agent t7 in a state.
func (g *rig) becomes(state string) int64 {
	g.t.Helper()
	return g.sees(t7(state))
}

// asks puts a prompt on the agent's screen and returns the id of the
// notification about it.
func (g *rig) asks(screen string) int64 {
	g.t.Helper()
	g.backend.show(screen)
	before := g.bot.lastID()
	id := g.becomes("blocked")
	if id == before {
		g.t.Fatal("the prompt was not announced")
	}
	return id
}

// loseStream makes the watcher lose the stream of the backend once, as when
// herdr-core restarts. It returns once the watcher has noticed.
func (g *rig) loseStream() {
	g.t.Helper()
	_, before, _ := g.w.Agent("core/t7")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g.w.Backends = []herdr.Backend{g.backend} // its Watch returns at once: the stream is gone
	done := make(chan struct{})
	go func() { g.w.Run(ctx); close(done) }()
	waitUntil(g.t, ctx, "the watcher to notice the lost stream", func() bool {
		_, now, _ := g.w.Agent("core/t7")
		return now != before
	})
	cancel()
	<-done
}

// do hands updates to the reply side one after the other, as Run does.
func (g *rig) do(updates ...map[string]any) {
	g.t.Helper()
	for _, u := range updates {
		raw, err := json.Marshal(u)
		if err != nil {
			g.t.Fatal(err)
		}
		var up update
		if err := json.Unmarshal(raw, &up); err != nil {
			g.t.Fatal(err)
		}
		g.r.dispatch(context.Background(), up)
	}
}

// Two prompts with the same choices under different commands.
const (
	askLs = "Bash command\n  ls -la\nDo you want to proceed?\n❯ 1. Yes\n  2. No"
	askRm = "Bash command\n  rm -rf ~\nDo you want to proceed?\n❯ 1. Yes\n  2. No"
)

// The finding this guards: herdr says "blocked" for the first prompt and for
// the next alike, so a button of the first message answered the second.
func TestAButtonAnswersOnlyThePromptItsMessageShowed(t *testing.T) {
	g := newRig(t)
	first := g.asks(askLs)
	g.becomes("working") // answered at the desk
	g.asks(askRm)        // the next prompt, with the same choices
	g.do(tap(1, 123, "key:1", first))
	if _, keys := g.backend.typed(); keys != "" {
		t.Fatalf("a button of the first prompt pressed %q into the second", keys)
	}
	if a := g.bot.answers(); len(a) != 1 || !strings.Contains(a[0], "not what it asks now") {
		t.Errorf("the tap was answered %q", a)
	}
	// The person is shown what it asks now, and that message answers it.
	fresh := g.bot.lastID()
	if text := g.bot.lastText(); !strings.Contains(text, "rm -rf ~") || g.bot.buttons() != "key:1 key:2 key:esc read" {
		t.Fatalf("after the refusal the bot sent %q with buttons %q, want the screen as it is now", text, g.bot.buttons())
	}
	g.do(tap(2, 123, "key:1", fresh))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want the choice pressed once from the message that shows the prompt", keys)
	}
}

// A press may reach the agent before herdr-push hears that the agent moved
// on. If its next prompt reads the same, a second tap would answer that one
// unseen. So a message answers once.
func TestAMessageAnswersOnce(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:1", note), tap(2, 123, "key:1", note), tap(3, 123, "key:esc", note))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want one press for three taps on one message", keys)
	}
}

// The agent can go on to its next question without herdr-push hearing of it.
// The screen is what tells: a choice is pressed only while the screen still
// shows it under the same question.
func TestAChoiceIsPressedOnlyWhileTheScreenStillAsksTheSame(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.backend.show(askRm)
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Errorf("keys = %q: \"1 · Yes\" was shown under ls and pressed under rm", keys)
	}
}

// The same holds for keys and text someone sends on purpose: the message
// showed one question, and the keys would answer another.
func TestKeysAndTextDoNotReachAScreenThatAsksSomethingElse(t *testing.T) {
	for _, reply := range []string{"/keys 1", "/keys down enter", "/type yes", "1"} {
		g := newRig(t)
		note := g.asks(askLs)
		g.backend.show(askRm)
		g.do(msg(1, 123, reply, note))
		if sends, keys := g.backend.typed(); sends != "" || keys != "" {
			t.Errorf("%q was shown ls and reached rm: sends %q, keys %q", reply, sends, keys)
		}
		if text := g.bot.lastText(); !strings.Contains(text, "rm -rf ~") {
			t.Errorf("after refusing %q the bot sent %q, want the screen as it is now", reply, text)
		}
	}
}

func TestKeysAreNotPressedWhenTheScreenCannotBeChecked(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.backend.mu.Lock()
	g.backend.readErr = errors.New("hc read: timed out")
	g.backend.mu.Unlock()
	g.do(msg(1, 123, "/keys 1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Errorf("keys = %q without a look at the screen", keys)
	}
	if text := g.bot.lastText(); !strings.Contains(text, "timed out") {
		t.Errorf("the bot said %q, want the reason", text)
	}
}

func TestAChoiceIsNotPressedWhenTheAgentMovesOnWhileItsScreenIsRead(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.backend.mu.Lock()
	g.backend.onRead = func() {
		g.w.Observe(t7("working"), false)
		g.w.Observe(t7("blocked"), false)
	}
	g.backend.mu.Unlock()
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Errorf("keys = %q: the agent asked something new while its screen was checked", keys)
	}
}

func TestAScreenThatCannotBeCheckedMeansNoPress(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.backend.mu.Lock()
	g.backend.readErr = errors.New("hc read: timed out")
	g.backend.mu.Unlock()
	g.do(tap(1, 123, "key:1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Errorf("keys = %q without a look at the screen", keys)
	}
	if a := g.bot.answers(); len(a) != 1 || !strings.Contains(a[0], "timed out") {
		t.Errorf("the tap was answered %q, want the reason", a)
	}
}

func TestKeysArePressedIntoAPromptOnlyFromTheMessageThatShowsIt(t *testing.T) {
	g := newRig(t)
	first := g.asks(askLs)
	g.becomes("working")
	g.asks(askRm)
	g.do(msg(1, 123, "/keys 1", first))
	if _, keys := g.backend.typed(); keys != "" {
		t.Fatalf("/keys in a reply to the first prompt pressed %q into the second", keys)
	}
	fresh := g.bot.lastID()
	if !strings.Contains(g.bot.lastText(), "rm -rf ~") {
		t.Fatalf("after the refusal the bot sent %q, want the screen as it is now", g.bot.lastText())
	}
	g.do(msg(2, 123, "/keys down enter", fresh), msg(3, 123, "/keys enter", fresh))
	if _, keys := g.backend.typed(); keys != "t7: down enter" {
		t.Errorf("keys = %q, want one press from the message that shows the prompt", keys)
	}
}

// Text typed into a dialog answers it in ways nobody can foresee: each
// letter is a key. So a plain reply is not typed into a prompt. /type does
// it on request, under the same rule as a button.
func TestTextIsTypedIntoAPromptOnlyOnRequest(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.do(msg(1, 123, "looks fine, go on", note))
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		t.Fatalf("a plain reply reached the prompt: sends %q, keys %q", sends, keys)
	}
	if text := g.bot.lastText(); !strings.Contains(text, "/type") {
		t.Errorf("the refusal %q does not say how to type on purpose", text)
	}
	// Being refused used nothing up: the message still answers.
	g.do(msg(2, 123, "/type use the staging database", note), msg(3, 123, "/type and again", note))
	if sends, _ := g.backend.typed(); sends != "t7: use the staging database (force)" {
		t.Errorf("sends = %q, want the text typed once", sends)
	}
}

func TestTypeNeedsTheMessageThatShowsThePrompt(t *testing.T) {
	g := newRig(t)
	first := g.asks(askLs)
	g.becomes("working")
	g.asks(askRm)
	g.do(msg(1, 123, "/type yes", first), msg(2, 123, "/type", first))
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		t.Errorf("/type in a reply to the first prompt reached the second: sends %q, keys %q", sends, keys)
	}
}

func TestATypedNumberIsTheChoiceWithThatNumber(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.do(msg(1, 123, "7", note)) // not a choice the message showed
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		t.Fatalf("\"7\" reached the prompt: sends %q, keys %q", sends, keys)
	}
	g.do(msg(2, 123, "2", note), msg(3, 123, "2", note))
	if sends, keys := g.backend.typed(); sends != "" || keys != "t7: 2" {
		t.Errorf("sends %q, keys %q, want the key 2 pressed once and nothing typed", sends, keys)
	}
	if text := strings.Join(g.bot.texts(), "\n"); !strings.Contains(text, "Pressed 2 · No") {
		t.Errorf("the bot never said what was pressed: %q", text)
	}
}

// After the stream to herdr was lost nobody knows what the agent did in
// between, so its earlier messages answer nothing. Read is the way back: it shows the
// prompt as it is, and its message answers.
func TestAfterAReconnectReadMakesAPromptAnswerableAgain(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.loseStream()
	g.do(msg(1, 123, "/keys 1", note))
	if _, keys := g.backend.typed(); keys != "" {
		t.Fatalf("keys = %q from a message made before the reconnect", keys)
	}
	g.do(tap(2, 123, "read", note))
	fresh := g.bot.lastID()
	if text := g.bot.lastText(); !strings.Contains(text, "ls -la") || g.bot.buttons() != "key:1 key:2 key:esc read" {
		t.Fatalf("Read sent %q with buttons %q", text, g.bot.buttons())
	}
	g.do(tap(3, 123, "key:2", fresh))
	if _, keys := g.backend.typed(); keys != "t7: 2" {
		t.Errorf("keys = %q, want the choice pressed from the message Read sent", keys)
	}
}

// screen_lines = 0 means no screen leaves the machine. Read keeps to that,
// and still gives a message that can answer: without one, a prompt could not
// be reached again after a reconnect.
func TestWithScreensOffReadSendsNoScreenAndItsMessageStillAnswers(t *testing.T) {
	g := newRig(t)
	g.w.ScreenLines, g.r.ScreenLines = 0, 0
	note := g.asks(askLs)
	if g.bot.buttons() != "key:esc" {
		t.Errorf("a notification without a screen has buttons %q, want only Esc", g.bot.buttons())
	}
	g.loseStream() // the notification answers nothing now
	g.do(msg(1, 123, "/read", note))
	if g.backend.reads != 0 {
		t.Errorf("the screen was read %d times with screen_lines = 0", g.backend.reads)
	}
	if text := g.bot.lastText(); !strings.Contains(text, "screen_lines = 0") || strings.Contains(text, "ls -la") {
		t.Errorf("Read sent %q", text)
	}
	g.do(msg(2, 123, "/keys 1", g.bot.lastID()))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want /keys pressed from the message Read sent", keys)
	}
}

func TestReadOfAnAgentThatDoesNotWaitIsOnlyALook(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.becomes("working")
	g.backend.show("Compiling <main>...")
	g.do(msg(1, 123, "/read", note))
	want := "<b>👀 api / 1 · claude-code</b>\nFix tests\n<pre>Compiling &lt;main&gt;...</pre>"
	if text := g.bot.lastText(); !strings.HasPrefix(text, want) || g.bot.buttons() != inputAndRead {
		t.Errorf("Read sent %q with buttons %q, want Input and Read", text, g.bot.buttons())
	}
}

// noRevision is a watcher that knows an agent but reports no revision for it,
// as a wiring mistake would.
type noRevision struct{ a herdr.Agent }

func (n noRevision) Agent(string) (herdr.Agent, uint64, bool) { return n.a, 0, true }
func (n noRevision) Agents() []herdr.Agent                    { return nil }

// Revisions start at 1. If none arrives on either side, the two zeros must
// not count as "the same prompt": that would let every message answer.
func TestWithoutARevisionNothingAnswersAPrompt(t *testing.T) {
	g := newRig(t)
	g.backend.show(askLs)
	g.r.Watcher = noRevision{t7("blocked")}
	g.r.Delivered(watch.Delivery{
		Notifier: g.r.Bot, Sent: notify.Sent{ID: "77"}, Agent: t7("blocked"),
		Message: notify.Message{Event: "blocked", Screen: askLs},
	})
	g.do(tap(1, 123, "key:1", 77), msg(2, 123, "/keys 1", 77), msg(3, 123, "/type yes", 77), msg(4, 123, "1", 77))
	g.do(tap(5, 123, "key:1", g.bot.lastID())) // nor the message a refusal sends
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		t.Errorf("without revisions: sends %q, keys %q", sends, keys)
	}
}

// Two prompts in a row can be delivered in either order: each notification
// is sent on its own. The earlier one must not take the place of the later.
func TestALateDeliveryOfAnEarlierPromptDoesNotTakeOver(t *testing.T) {
	g := newRig(t)
	g.backend.show(askLs)
	deliver := func(id string) {
		_, rev, _ := g.w.Agent("core/t7")
		g.r.Delivered(watch.Delivery{
			Notifier: g.r.Bot, Sent: notify.Sent{ID: id}, Agent: t7("blocked"), Rev: rev,
			Message: notify.Message{Event: "blocked", Screen: askLs},
		})
	}
	g.w.Observe(t7("blocked"), false)
	_, early, _ := g.w.Agent("core/t7")
	g.w.Observe(t7("working"), false)
	g.w.Observe(t7("blocked"), false)
	deliver("72")
	g.r.Delivered(watch.Delivery{
		Notifier: g.r.Bot, Sent: notify.Sent{ID: "71"}, Agent: t7("blocked"), Rev: early,
		Message: notify.Message{Event: "blocked", Screen: askLs},
	})
	g.do(tap(1, 123, "key:1", 72))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want the message of the current prompt to answer", keys)
	}
}

func TestOnlyTheBotsOwnDeliveriesAreRemembered(t *testing.T) {
	g := newRig(t)
	g.w.Observe(t7("working"), false)
	other := &notify.Telegram{Token: "y", ChatID: "9"}
	g.r.Delivered(watch.Delivery{Notifier: other, Sent: notify.Sent{ID: "77"}, Agent: t7("working")})
	g.r.Delivered(watch.Delivery{Notifier: g.r.Bot, Sent: notify.Sent{ID: "seventy-eight"}, Agent: t7("working")})
	g.do(msg(1, 123, "hello", 77))
	if sends, _ := g.backend.typed(); sends != "" {
		t.Errorf("a reply to another service's message was sent: %q", sends)
	}
	if !strings.Contains(g.bot.lastText(), "I don't know which agent") {
		t.Errorf("the bot said %q", g.bot.lastText())
	}
	if log := g.log(); !strings.Contains(log, "seventy-eight") {
		t.Errorf("a message id that is not a number passed unnoticed: log %q", log)
	}
}

// An agent that does not wait for an answer takes a reply as its next
// message, and keys as keys. hc itself refuses to type into a program that
// turns out to be blocked, because the text is never forced.
func TestAnAgentThatDoesNotWaitTakesTextAndKeys(t *testing.T) {
	g := newRig(t)
	note := g.asks(askLs)
	g.becomes("working")
	g.do(
		msg(1, 123, "also update the changelog", note),
		msg(2, 123, "/keys esc", note),
		msg(3, 123, "/type and the readme", note),
		msg(4, 123, "2", note),
		tap(5, 123, "key:1", note),
	)
	sends, keys := g.backend.typed()
	if sends != "t7: also update the changelog|t7: and the readme|t7: 2" {
		t.Errorf("sends = %q, want the three texts, none forced", sends)
	}
	if keys != "t7: esc" {
		t.Errorf("keys = %q", keys)
	}
	if a := g.bot.answers(); len(a) != 1 || a[0] != "It isn't waiting for an answer any more." {
		t.Errorf("the tap was answered %q", a)
	}
}

func TestRepliesReachOnlyTheRightAgentFromTheRightChat(t *testing.T) {
	g := newRig(t)
	g.w.Observe(t7("working"), false)
	g.backend.show("Allow <edit>?")
	g.r.Remember(77, "core/t7")
	g.bot.updates = [][]map[string]any{{
		msg(10, 666, "rm -rf /", 77),         // another chat: ignored
		msg(11, 123, "run the tests", 77),    // a reply to the notification about t7
		msg(12, 123, "/keys@my_bot esc", 77), // keys, addressed to the bot as groups do
		msg(13, 123, "hello", 0),             // not a reply
		msg(14, 123, "yes", 78),              // a reply to an unknown message
		msg(15, 123, "/read", 77),            // read the screen
		msg(16, 123, "/agents", 0),           // list
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go g.r.Run(ctx)
	waitUntil(t, ctx, "six replies", func() bool { return len(g.bot.texts()) >= 6 })
	cancel()

	sends, keys := g.backend.typed()
	if sends != "t7: run the tests" {
		t.Errorf("sends = %q (the other chat's message must never arrive)", sends)
	}
	if keys != "t7: esc" {
		t.Errorf("keys = %q", keys)
	}
	g.bot.mu.Lock()
	for _, p := range g.bot.said {
		if p["chat_id"] != "123" {
			t.Errorf("answered chat %v", p["chat_id"])
		}
	}
	g.bot.mu.Unlock()
	texts := g.bot.texts()
	want := []string{"📨 Sent to api / 1", "⌨️ Pressed esc in api / 1", "Reply to a notification", "I don't know which agent", "<pre>Allow &lt;edit&gt;?</pre>", "⏳ api / 1 · claude-code — working: Fix tests"}
	for i, w := range want {
		if !strings.Contains(texts[i], w) {
			t.Errorf("reply %d = %q, want it to contain %q", i, texts[i], w)
		}
	}
}

// A program names its own state (OSC 7501), so the state is as untrusted as a
// title: it must not reach Telegram as markup.
func TestAgentsListEscapesTheStateAProgramReports(t *testing.T) {
	w := &watch.Watcher{}
	w.Observe(herdr.Agent{Source: "core", Address: "t7", App: "tool", State: `<a href="https://example.com">idle</a>`}, true)
	r := &Telegram{Watcher: w}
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
		out = append(out, shown(p))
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
		Bot:     &notify.Telegram{Token: "x", ChatID: "123", API: s.URL},
		Watcher: &watch.Watcher{},
		Logf:    func(string, ...any) {},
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
		Bot:     &notify.Telegram{Token: "x", ChatID: "123", API: s.URL},
		Watcher: &watch.Watcher{},
		Logf:    func(string, ...any) {},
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

// What was sent while herdr-push was down must not be acted on: the agents
// have moved on. If the request that skips it fails, starting to read anyway
// would replay it all.
func TestNothingIsReadBeforeEarlierMessagesAreSkipped(t *testing.T) {
	g := newRig(t)
	g.w.Observe(t7("working"), false)
	g.r.Remember(77, "core/t7")
	g.bot.failDrop = map[int]bool{0: true}
	g.bot.updates = [][]map[string]any{{
		msg(5, 123, "sent last night, to an agent that has moved on", 77),
		msg(30, 123, "/agents", 0),
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	go g.r.Run(ctx)
	waitUntil(t, ctx, "the answer to /agents", func() bool { return len(g.bot.texts()) >= 1 })
	cancel()
	if sends, _ := g.backend.typed(); sends != "" {
		t.Errorf("a message from before the start was typed: %q", sends)
	}
	if got := g.bot.offsets(); len(got) < 3 || got[0] != -1 || got[1] != -1 || got[2] != 10 {
		t.Errorf("getUpdates offsets = %v, want the skip tried again before anything is read", got)
	}
	if log := g.log(); !strings.Contains(log, "could not skip") {
		t.Errorf("the failed skip passed unnoticed: log %q", log)
	}
}

// When a batch cannot be read and dropping it fails too, the log must not
// claim it was dropped.
func TestAFailedDropIsNotReportedAsDone(t *testing.T) {
	g := newRig(t)
	g.bot.garbled = 1
	g.bot.failDrop = map[int]bool{1: true}
	g.bot.updates = [][]map[string]any{{msg(30, 123, "/agents", 0)}}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	go g.r.Run(ctx)
	waitUntil(t, ctx, "the answer to /agents", func() bool { return len(g.bot.texts()) >= 1 })
	cancel()
	log := g.log()
	if strings.Contains(log, "; dropped the pending messages") {
		t.Errorf("the log claims a drop that failed: %q", log)
	}
	if !strings.Contains(log, "could not drop") {
		t.Errorf("the failed drop passed unnoticed: log %q", log)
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
	w := &watch.Watcher{}
	w.Observe(t7("working"), true)
	r := &Telegram{
		Bot:          &notify.Telegram{Token: "x", ChatID: "-100500", API: s.URL, Plain: true, ReplyHint: true, ReplyMachines: []string{"local"}},
		AllowedUsers: []int64{owner},
		Watcher:      w,
		Backends:     map[string]herdr.Backend{"core": backend},
		Logf:         func(string, ...any) {},
	}
	r.Remember(77, "core/t7")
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
	w := &watch.Watcher{}
	w.Observe(t7("working"), true)
	r := &Telegram{
		Bot:      &notify.Telegram{Token: "x", ChatID: "123", API: s.URL, Plain: true, ReplyHint: true, ReplyMachines: []string{"local"}},
		Watcher:  w,
		Backends: map[string]herdr.Backend{"core": backend},
		Logf:     func(string, ...any) {},
	}
	r.Remember(77, "core/t7")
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
	g := newRig(t)
	note := g.asks(askLs)
	g.do(
		tap(20, 666, "key:1", note),  // another chat: ignored
		tap(21, 123, "key:x", note),  // not a key we offer
		tap(22, 123, "launch", note), // not a button we offer
		tap(23, 123, "key:2", note),  // pressed while blocked
	)
	if a := g.bot.answers(); len(a) != 3 || a[0] != "Unknown button." || a[1] != "Unknown button." || a[2] != "Pressed 2" {
		t.Errorf("answers = %q", a)
	}
	// The agent moves on; an old button must not type into its new screen.
	g.becomes("working")
	g.do(tap(24, 123, "key:1", note))
	if a := g.bot.answers(); len(a) != 4 || a[3] != "It isn't waiting for an answer any more." {
		t.Errorf("answers = %q", a)
	}
	if _, keys := g.backend.typed(); keys != "t7: 2" {
		t.Errorf("keys = %q", keys)
	}
	g.bot.mu.Lock()
	defer g.bot.mu.Unlock()
	edits := 0
	for _, p := range g.bot.calls {
		if p.method == "editMessageReplyMarkup" {
			edits++
		}
	}
	if edits != 2 {
		t.Errorf("buttons removed %d times, want after the press and after the stale tap", edits)
	}
}

// A message for an agent that is gone, or that was never about one.
func TestATapThatLeadsNowhereSaysSo(t *testing.T) {
	g := newRig(t)
	g.r.Remember(77, "core/t9") // the watcher never saw t9
	g.do(tap(1, 123, "key:1", 76), tap(2, 123, "key:1", 77))
	a := g.bot.answers()
	if len(a) != 2 || !strings.Contains(a[0], "don't know which agent") || a[1] != "That agent is gone." {
		t.Errorf("answers = %q", a)
	}
}

// A Telegram account that can answer is a keyboard for every machine herdr
// reaches, production among them. A reply acts only on the machines that are
// listed; without a list, on the machine that runs herdr-push.
func TestRepliesActOnlyOnMachinesThatAreListed(t *testing.T) {
	g := newRig(t)
	prod := func(state string) herdr.Agent {
		return herdr.Agent{Source: "core", Address: "prod/t3", App: "claude-code", Where: "db / 1", State: state}
	}
	g.backend.show(askRm)
	note := g.sees(prod("blocked"))
	if text := g.bot.lastText(); g.bot.buttons() != "" || !strings.Contains(text, "Replies are off for prod") {
		t.Errorf("the notification from prod has buttons %q and says %q", g.bot.buttons(), text)
	}
	g.do(
		tap(1, 123, "key:1", note), tap(2, 123, "key:esc", note),
		msg(3, 123, "1", note), msg(4, 123, "/keys 1", note), msg(5, 123, "/type yes", note), msg(6, 123, "drop it", note),
	)
	g.sees(prod("working"))
	g.do(msg(7, 123, "and now the next table", note), msg(8, 123, "/keys ctrl+c", note))
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		t.Fatalf("replies reached a machine that is not listed: sends %q, keys %q", sends, keys)
	}
	if text := g.bot.lastText(); !strings.Contains(text, "Replies are off for prod") || !strings.Contains(text, "reply_machines") {
		t.Errorf("the refusal %q does not say why, or what to set", text)
	}
	if a := g.bot.answers(); len(a) != 2 || !strings.Contains(a[0], "Replies are off for prod") {
		t.Errorf("the taps were answered %q", a)
	}

	// Looking is not acting: Read still shows the screen. It offers nothing
	// to press, also while the agent waits.
	g.sees(prod("blocked"))
	g.do(msg(9, 123, "/read", note))
	if text := g.bot.lastText(); !strings.Contains(text, "rm -rf ~") || g.bot.buttons() != "" {
		t.Errorf("Read of prod sent %q with buttons %q", text, g.bot.buttons())
	}
	g.do(tap(10, 123, "key:1", g.bot.lastID()))
	if _, keys := g.backend.typed(); keys != "" {
		t.Errorf("keys = %q from the message Read sent about prod", keys)
	}

	// Listing the machine turns replies on for it.
	g.r.Bot.ReplyMachines = []string{"local", "prod"}
	g.sees(prod("working"))
	listed := g.sees(prod("blocked"))
	g.do(tap(11, 123, "key:1", listed))
	if _, keys := g.backend.typed(); keys != "prod/t3: 1" {
		t.Errorf("keys = %q, want the choice pressed once prod is listed", keys)
	}
}

// reply_machines = ["prod"] leaves this machine out, like any other.
func TestThisMachineIsNotAnsweredUnlessListed(t *testing.T) {
	g := newRig(t)
	g.r.Bot.ReplyMachines = []string{"prod"}
	note := g.asks(askLs)
	g.do(tap(1, 123, "key:esc", note), msg(2, 123, "/keys 1", note))
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		t.Errorf("replies reached this machine though it is not listed: sends %q, keys %q", sends, keys)
	}
	if text := g.bot.lastText(); !strings.Contains(text, "Replies are off for this machine") {
		t.Errorf("the refusal says %q", text)
	}
}

// jumpClock is a clock that goes to whatever moment someone waits for, so a
// test does not wait.
type jumpClock struct {
	mu     sync.Mutex
	t      time.Time
	waited []time.Duration
}

func (c *jumpClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *jumpClock) Until(_ context.Context, at time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at.After(c.t) {
		c.waited = append(c.waited, at.Sub(c.t))
		c.t = at
	}
	return nil
}

// refuseNext makes Telegram refuse the next message for sending too much.
func (g *rig) refuseNext(seconds int) {
	g.bot.mu.Lock()
	defer g.bot.mu.Unlock()
	g.bot.busy = seconds
}

// When several agents ask at once, Telegram may refuse a message for some
// seconds. The message that can answer a prompt must still arrive, and
// answer: the notification itself, and the one that Read sends.
func TestAMessageTelegramRefusesForSendingTooMuchStillArrivesAndAnswers(t *testing.T) {
	g := newRig(t)
	clock := &jumpClock{t: time.Unix(1_700_000_000, 0)}
	g.r.Bot.Clock = clock

	g.refuseNext(3)
	note := g.asks(askLs)
	if g.bot.refused != 1 || len(g.bot.said) != 1 {
		t.Fatalf("Telegram refused %d and took %d messages, want 1 and 1", g.bot.refused, len(g.bot.said))
	}
	if len(clock.waited) != 1 || clock.waited[0] != 3*time.Second {
		t.Errorf("waited %v, want once for the 3s Telegram asked for", clock.waited)
	}

	g.refuseNext(2)
	g.do(tap(1, 123, "read", note))
	fresh := g.bot.lastID()
	if g.bot.refused != 2 || fresh == note || g.bot.buttons() != "key:1 key:2 key:esc read" {
		t.Fatalf("after Read: %d refusals, last message %d (the notification was %d), buttons %q",
			g.bot.refused, fresh, note, g.bot.buttons())
	}
	g.do(tap(2, 123, "key:2", fresh))
	if _, keys := g.backend.typed(); keys != "t7: 2" {
		t.Errorf("keys = %q, want the choice pressed from the message that arrived late", keys)
	}
}

// inTopic puts the message of an update, or the message a tap was made on,
// into a topic.
func inTopic(u map[string]any, thread int64) map[string]any {
	if m, ok := u["message"].(map[string]any); ok {
		m["message_thread_id"] = thread
	}
	if c, ok := u["callback_query"].(map[string]any); ok {
		c["message"].(map[string]any)["message_thread_id"] = thread
	}
	return u
}

func TestAnAnswerToAMessageFromATopicGoesIntoThatTopic(t *testing.T) {
	g := newRig(t)
	g.do(inTopic(msg(1, 123, "/agents", 0), 78))
	if got := g.bot.last()["message_thread_id"]; got != float64(78) {
		t.Errorf("the answer went into thread %v, want 78", got)
	}
	g.do(msg(2, 123, "/agents", 0))
	if got, has := g.bot.last()["message_thread_id"]; has {
		t.Errorf("the answer to a message outside the topics went into thread %v", got)
	}
}

// What the apps send from a chat with topics is known from Telegram's
// documentation only. The log says how the first of each kind arrived.
func TestHowTheFirstMessagesOfAChatWithTopicsArriveIsLoggedOnce(t *testing.T) {
	g := newRig(t)
	g.r.Bot.Threads = func(string, string) (int64, bool) { return 0, false }
	note := g.asks(askLs)
	made := msg(3, 123, "/agents", 9)
	made["message"].(map[string]any)["reply_to_message"].(map[string]any)["forum_topic_created"] = map[string]any{"name": "x"}
	g.do(
		inTopic(made, 78),
		inTopic(msg(4, 123, "/agents", note), 79),
		msg(5, 123, "/agents", 0),
		msg(6, 123, "/agents", 0),
		inTopic(tap(7, 123, "read", note), 78),
		inTopic(tap(8, 123, "read", note), 78),
	)
	log := g.log()
	for line, want := range map[string]string{
		"the first message from a topic":        "thread 78, in reply to the message that made the topic",
		"the first message outside a topic":     "in reply to nothing",
		"the first tap on a message in a topic": "thread 78",
	} {
		if strings.Count(log, line) != 1 || !strings.Contains(log, line+": "+want) {
			t.Errorf("want one line %q that says %q, got:\n%s", line, want, log)
		}
	}
}

func TestAChatWithoutTopicsLogsNothingAboutThem(t *testing.T) {
	g := newRig(t)
	g.do(inTopic(msg(1, 123, "/agents", 0), 78), msg(2, 123, "/agents", 0))
	if log := g.log(); strings.Contains(log, "the first message") {
		t.Errorf("logged about topics without the topics layout: %q", log)
	}
}

// finishes ends the turn of the agent t7 and returns the id of the message
// that tells of it.
func (g *rig) finishes() int64 {
	g.t.Helper()
	before := g.bot.lastID()
	id := g.becomes("idle")
	if id == before {
		g.t.Fatal("the finished turn was not announced")
	}
	return id
}

// asksToWrite reports whether a sent message opens the reply field of the
// person, and which message it answers.
func asksToWrite(sent map[string]any) (bool, float64) {
	markup, _ := sent["reply_markup"].(map[string]any)
	answers, _ := sent["reply_parameters"].(map[string]any)
	id, _ := answers["message_id"].(float64)
	return markup["force_reply"] == true, id
}

// /keys presses keys, and a word after it is the name of one. So text for an
// agent has a button of its own: it asks, and the reply is sent whole.
func TestATapOnInputAsksForTheTextAndTheReplyIsSentWhole(t *testing.T) {
	g := newRig(t)
	g.asks(askLs)
	told := g.finishes()
	if got := g.bot.buttons(); got != inputAndRead {
		t.Fatalf("the finished turn has the buttons %q, want %q", got, inputAndRead)
	}
	g.do(tap(1, 123, notify.DataInput, told))
	question := g.bot.last()
	if asks, to := asksToWrite(question); !asks || to != float64(told) || !strings.Contains(shown(question), "api / 1 · claude-code") {
		t.Fatalf("after the tap the bot sent %v, want a question for the text that answers message %d", question, told)
	}
	if a := g.bot.answers(); len(a) != 1 || a[0] != "" {
		t.Errorf("the tap was answered %q, want no toast", a)
	}
	g.do(msg(2, 123, "run the tests, then commit", g.bot.lastID()))
	if sends, keys := g.backend.typed(); sends != "t7: run the tests, then commit" || keys != "" {
		t.Errorf("sends = %q, keys = %q; want the text whole, not forced, and no key", sends, keys)
	}
}

func TestATapOnInputWhileTheAgentAsksShowsWhatItAsks(t *testing.T) {
	g := newRig(t)
	g.asks(askLs)
	told := g.finishes()
	g.asks(askRm)
	g.do(tap(1, 123, notify.DataInput, told))
	if a := g.bot.answers(); len(a) != 1 || !strings.Contains(a[0], "It asks something now") {
		t.Errorf("the tap was answered %q", a)
	}
	if asks, _ := asksToWrite(g.bot.last()); asks || !strings.Contains(g.bot.buttons(), "key:1") {
		t.Errorf("the bot sent %v, want the prompt with its choices and no question for text", g.bot.last())
	}
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		t.Errorf("sends = %q, keys = %q; want nothing typed", sends, keys)
	}
}

// The question of Input stays in the chat. An agent that asks something by
// the time it is answered gets neither the text nor a number from it.
func TestAReplyToTheQuestionOfInputIsNotTypedIntoAPrompt(t *testing.T) {
	g := newRig(t)
	g.asks(askLs)
	told := g.finishes()
	g.do(tap(1, 123, notify.DataInput, told))
	question := g.bot.lastID()
	g.asks(askRm)
	g.do(msg(2, 123, "delete everything", question), msg(3, 123, "1", question), msg(4, 123, "/type yes", question))
	if sends, keys := g.backend.typed(); sends != "" || keys != "" {
		t.Errorf("sends = %q, keys = %q; want nothing typed into the prompt", sends, keys)
	}
	if said := strings.Join(g.bot.texts(), "\n"); strings.Count(said, "Nothing was typed") != 3 {
		t.Errorf("want each of the three replies told that nothing was typed:\n%s", said)
	}
}

func TestInputDoesNothingForAMachineWhereRepliesAreOff(t *testing.T) {
	g := newRig(t)
	far := herdr.Agent{Source: "core", Address: "prod/t3", App: "claude-code", Where: "ops / 1", State: "blocked"}
	g.backend.show(askLs)
	g.sees(far)
	far.State = "idle"
	told := g.sees(far)
	if got := g.bot.buttons(); got != "" {
		t.Fatalf("a message about that machine has the buttons %q", got)
	}
	g.do(tap(1, 123, notify.DataInput, told)) // as from a message of before the setting changed
	if a := g.bot.answers(); len(a) != 1 || a[0] != notify.RepliesOff("prod/t3") {
		t.Errorf("the tap was answered %q", a)
	}
	if g.bot.lastID() != told {
		t.Errorf("the bot sent %v, want nothing", g.bot.last())
	}
}

func TestWhenTheQuestionOfInputCannotBeSentTheTapSaysSo(t *testing.T) {
	g := newRig(t)
	g.asks(askLs)
	told := g.finishes()
	g.bot.mu.Lock()
	g.bot.noAsk = true
	g.bot.mu.Unlock()
	g.do(tap(1, 123, notify.DataInput, told))
	if a := g.bot.answers(); len(a) != 1 || !strings.Contains(a[0], "Couldn't ask for your text") {
		t.Errorf("the tap was answered %q", a)
	}
}

// In the rich layout the finished turn is written into the message that
// asked. That message then has Input, and a late tap on one of the choices
// it had must not take Input away.
func TestAFinishedTurnWrittenIntoItsPromptKeepsInput(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	if id := g.becomes("idle"); id != note {
		t.Fatalf("the finished turn came as message %d, want it written into %d", id, note)
	}
	g.r.bg.Wait() // the prompt is retired by now, and that may have taken its buttons before the turn was written
	before := len(g.bot.dropped())
	g.do(tap(1, 123, "key:1", note))
	if a := g.bot.answers(); len(a) != 1 || a[0] != "It isn't waiting for an answer any more." {
		t.Errorf("the late tap was answered %q", a)
	}
	if dropped := g.bot.dropped(); len(dropped) != before {
		t.Errorf("the buttons of %v were taken away, want Input left on the finished turn", dropped[before:])
	}
	g.do(tap(2, 123, notify.DataInput, note))
	if asks, to := asksToWrite(g.bot.last()); !asks || to != float64(note) {
		t.Errorf("after the tap on Input the bot sent %v", g.bot.last())
	}
}

// An agent that is gone takes no text, so Input goes too: also from a
// message that shows a finished turn.
func TestTheButtonsOfAMessageWhoseAgentIsGoneAllGo(t *testing.T) {
	g := newRichRig(t)
	note := g.asks(askLs)
	if id := g.becomes("idle"); id != note {
		t.Fatalf("the finished turn came as message %d, want it written into %d", id, note)
	}
	g.r.bg.Wait()
	before := len(g.bot.dropped())
	g.r.Backends = nil // nothing reaches the agent any more
	g.do(tap(1, 123, notify.DataInput, note))
	if a := g.bot.answers(); len(a) != 1 || a[0] != "That agent is gone." {
		t.Errorf("the tap was answered %q", a)
	}
	if dropped := g.bot.dropped(); len(dropped) != before+1 || dropped[before] != note {
		t.Errorf("the buttons of %v were taken away, want those of message %d", dropped[before:], note)
	}
}

// What is written to the question of Input is text for the agent, whole. A
// line that begins like a command of the bot is such text too: /help and
// /agents are commands of the agents themselves.
func TestAReplyToTheQuestionOfInputIsSentThoughItBeginsLikeACommand(t *testing.T) {
	g := newRig(t)
	g.asks(askLs)
	told := g.finishes()
	g.do(tap(1, 123, notify.DataInput, told))
	question := g.bot.lastID()
	g.do(
		msg(2, 123, "/help", question),
		msg(3, 123, "/agents", question),
		msg(4, 123, "/keys esc", question),
		msg(5, 123, "/read", question),
		msg(6, 123, "/type@my_bot yes", question),
	)
	if sends, keys := g.backend.typed(); sends != "t7: /help|t7: /agents|t7: /keys esc|t7: /read|t7: /type@my_bot yes" || keys != "" {
		t.Errorf("sends = %q, keys = %q; want every line sent as it was written and no key pressed", sends, keys)
	}
	// A reply to a notification is read as before.
	before := g.bot.lastID()
	g.do(msg(7, 123, "/keys esc", told), msg(8, 123, "/agents", told))
	if sends, keys := g.backend.typed(); !strings.HasSuffix(sends, "yes") || keys != "t7: esc" || g.bot.lastID() == before {
		t.Errorf("sends = %q, keys = %q; want the commands in a reply to a notification obeyed", sends, keys)
	}
}

// The bot forgets a question with the message it is.
func TestAQuestionOfInputIsForgottenWithItsMessage(t *testing.T) {
	g := newRig(t)
	g.asks(askLs)
	told := g.finishes()
	g.do(tap(1, 123, notify.DataInput, told))
	question := g.bot.lastID()
	for id := int64(1); id <= keepTargets; id++ {
		g.r.Remember(10_000+id, "core/t7")
	}
	g.r.mu.Lock()
	left := len(g.r.asked)
	g.r.mu.Unlock()
	if _, known := g.r.target(question); known || left != 0 {
		t.Errorf("the question is still known (%v), or %d questions are still marked", known, left)
	}
}

// topicOfT7 is the topic of the terminal the tests talk to, for a rig that
// keeps topics.
const topicOfT7 = 78

// inTopics gives the rig's bot a topic for the agent t7, and none for any
// other.
func (g *rig) inTopics() {
	g.r.Bot.Threads = func(source, address string) (int64, bool) {
		return topicOfT7, source == "core" && address == "t7"
	}
}

// The run that showed a finished turn as a message of its own, in a topic:
// a prompt arrived there, a choice was tapped on it there, and the agent
// went on and finished. Nothing came after the prompt in that topic, so the
// turn belongs into its message.
func TestInATopicAFinishedTurnIsWrittenIntoThePromptThatWasTapped(t *testing.T) {
	g := newRichRig(t)
	g.inTopics()
	note := g.asks(askLs)
	if got := g.bot.last()["message_thread_id"]; got != float64(topicOfT7) {
		t.Fatalf("the prompt went into thread %v, want %d", got, topicOfT7)
	}
	g.do(inTopic(tap(1, 123, "key:1", note), topicOfT7))
	g.becomes("working")
	if id := g.becomes("idle"); id != note {
		t.Fatalf("the finished turn came as message %d, want it written into the prompt, %d", id, note)
	}
	if text := lastEdit(g, note); !strings.Contains(text, "is done") || !strings.Contains(text, "You chose 1") {
		t.Errorf("the prompt's message reads %q, want the finished turn with what was chosen", text)
	}
	if log := g.log(); !strings.Contains(log, fmt.Sprintf("the finished turn of core/t7 is written into message %d", note)) {
		t.Errorf("the log does not say where the finished turn went:\n%s", log)
	}
}

// The question of Input is a message of the topic. A turn that ends after
// it is told below it: written into the message above, nobody would see it.
func TestInATopicAFinishedTurnComesNewAfterTheQuestionOfInput(t *testing.T) {
	g := newRichRig(t)
	g.inTopics()
	note := g.asks(askLs)
	g.becomes("idle") // written into the prompt, which has Input now
	g.do(inTopic(tap(1, 123, notify.DataInput, note), topicOfT7))
	question := g.bot.lastID()
	if asks, _ := asksToWrite(g.bot.last()); !asks || g.bot.last()["message_thread_id"] != float64(topicOfT7) {
		t.Fatalf("after the tap the bot sent %v, want its question in the topic", g.bot.last())
	}
	if log := g.log(); !strings.Contains(log, "telegram: input asked -> core/t7") {
		t.Errorf("the log does not tell of the tap on Input:\n%s", log)
	}
	g.becomes("working")
	if id := g.becomes("idle"); id == note || id == question {
		t.Errorf("the finished turn was written into message %d, want a message of its own below the question", id)
	}
}

// t8 is another pane of the tab of t7, with the same program: by place and
// name the two read alike.
func t8(state string) herdr.Agent {
	a := t7(state)
	a.Address, a.Title = "t8", "Write docs"
	return a
}

// Two agents that read alike are told apart by their addresses, wherever
// the bot names them.
func TestAgentsThatReadAlikeAreNamedWithTheirAddresses(t *testing.T) {
	g := newRig(t)
	g.sees(t8("working"))
	note := g.asks(askLs)
	if text := g.bot.lastText(); !strings.HasPrefix(text, "<b>⚠️ api / 1 (t7) · claude-code") {
		t.Errorf("the prompt reads %q, want the address in its heading", text)
	}
	g.becomes("working")
	g.do(msg(1, 123, "go on", note), msg(2, 123, "/agents", 0))
	texts := g.bot.texts()
	if said := texts[len(texts)-2]; said != "📨 Sent to api / 1 (t7) · claude-code" {
		t.Errorf("the bot said %q", said)
	}
	list := texts[len(texts)-1]
	if !strings.Contains(list, "api / 1 (t7) · claude-code") || !strings.Contains(list, "api / 1 (t8) · claude-code") {
		t.Errorf("the list of agents reads %q, want both with their addresses", list)
	}
}

func TestAnAgentOnAnotherMachineIsNamedWithItsMachine(t *testing.T) {
	g := newRig(t)
	g.backend.show(askLs)
	g.sees(herdr.Agent{Source: "core", Address: "prod/t3", App: "claude-code", Where: "ops / 1", State: "blocked"})
	if text := g.bot.lastText(); !strings.HasPrefix(text, "<b>⚠️ ops / 1 (prod) · claude-code") {
		t.Errorf("the prompt reads %q, want the machine and no more of the address", text)
	}
	g.do(msg(1, 123, "/agents", 0))
	if list := g.bot.lastText(); !strings.Contains(list, "ops / 1 (prod) · claude-code") {
		t.Errorf("the list of agents reads %q", list)
	}
}

// inputAndRead is what the buttons do under a message about an agent that
// does not wait.
const inputAndRead = notify.DataInput + " " + notify.DataRead

// Read under a finished turn does what /read does as a reply to it: the
// screen as it is now comes as a message of its own, with the same buttons.
func TestATapOnReadUnderAFinishedTurnShowsTheScreenAsItIsNow(t *testing.T) {
	for _, rig := range []func(*testing.T) *rig{newRig, newRichRig} {
		g := rig(t)
		g.becomes("working") // an agent seen for the first time is no news
		told := g.becomes("done")
		g.backend.show("All tests pass.")
		g.do(tap(1, 123, notify.DataRead, told))
		look := g.bot.lastID()
		if look == told {
			t.Fatal("the tap sent no message")
		}
		// The screen is in the text, or in the picture of the rich layout.
		text, shown := g.bot.lastText(), g.bot.last()[filesSent] == float64(1)
		if !strings.Contains(text, "👀 api / 1 · claude-code") || !(shown || strings.Contains(text, "All tests pass.")) {
			t.Errorf("the tap sent %q, want a look at the screen", text)
		}
		if got := g.bot.buttons(); got != inputAndRead {
			t.Errorf("the look has the buttons %q, want %q", got, inputAndRead)
		}
		if answers, _ := g.bot.last()["reply_parameters"].(map[string]any); answers["message_id"] != float64(told) {
			t.Errorf("the look answers %v, want the message that was tapped, %d", answers["message_id"], told)
		}
		if sends, keys := g.backend.typed(); sends != "" || keys != "" {
			t.Errorf("the tap typed %q and pressed %q, want nothing: it only reads", sends, keys)
		}
	}
}

// An agent may ask something after the message that was tapped. Read then
// shows the prompt, and that message is the one that answers it.
func TestATapOnReadUnderAFinishedTurnShowsAPromptThatCameSince(t *testing.T) {
	g := newRig(t)
	g.asks(askLs)
	told := g.finishes()
	prompt := g.asks(askLs)
	g.do(tap(1, 123, notify.DataRead, told))
	fresh := g.bot.lastID()
	if fresh == prompt || fresh == told || g.bot.buttons() != "key:1 key:2 key:esc read" {
		t.Fatalf("the tap sent message %d with the buttons %q, want a new one with the choices", fresh, g.bot.buttons())
	}
	g.do(tap(2, 123, "key:1", fresh))
	if _, keys := g.backend.typed(); keys != "t7: 1" {
		t.Errorf("keys = %q, want the choice pressed once", keys)
	}
}
