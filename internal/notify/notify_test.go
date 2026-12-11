package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type captured struct {
	path   string
	header http.Header
	body   []byte
}

func server(t *testing.T, respond string) (*httptest.Server, *[]captured) {
	t.Helper()
	var got []captured
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, captured{r.URL.Path, r.Header.Clone(), b})
		_, _ = io.WriteString(w, respond)
	}))
	t.Cleanup(s.Close)
	return s, &got
}

var blocked = Message{
	Event: "blocked", Source: "core", Address: "t7", App: "claude-code", Title: "Fix <tests>",
	Where: "api / 1", Kind: "permission", Msg: "Run rm -rf build?", Screen: "Allow?\n1. Yes\n2. No",
}

func TestHeadline(t *testing.T) {
	if got := blocked.Headline(); got != "⚠️ api / 1 (t7) · claude-code needs permission" {
		t.Errorf("blocked = %q", got)
	}
	// Two machines can carry the same space and tab label. The address is what
	// tells a prompt on a server from the same-named one on this computer.
	remote := blocked
	remote.Address = "vps/t3"
	if got := remote.Headline(); got != "⚠️ api / 1 (vps/t3) · claude-code needs permission" {
		t.Errorf("remote blocked = %q", got)
	}
	done := Message{Event: "done", Address: "t7"}
	if got := done.Headline(); got != "✅ t7 · agent is done" {
		t.Errorf("done = %q", got)
	}
	if got := blocked.Detail(); got != "Fix <tests> — Run rm -rf build?" {
		t.Errorf("detail = %q", got)
	}
}

func TestTelegramEscapesHTMLAndReturnsTheMessageID(t *testing.T) {
	s, got := server(t, `{"ok":true,"result":{"message_id":99}}`)
	tg := &Telegram{Token: "T0K", ChatID: "123", API: s.URL, Plain: true, ReplyHint: true, ReplyMachines: []string{"local"}}
	sent, err := tg.Send(context.Background(), blocked)
	if err != nil || sent.ID != "99" {
		t.Fatalf("Send = %+v, %v", sent, err)
	}
	c := (*got)[0]
	if c.path != "/botT0K/sendMessage" {
		t.Errorf("path = %s", c.path)
	}
	var body map[string]any
	_ = json.Unmarshal(c.body, &body)
	text := body["text"].(string)
	if body["chat_id"] != "123" || body["parse_mode"] != "HTML" {
		t.Errorf("body = %v", body)
	}
	for _, want := range []string{"Fix &lt;tests&gt;", "<pre>Allow?\n1. Yes\n2. No</pre>", "reply with its number", "/type"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q lacks %q", text, want)
		}
	}
}

func TestTelegramReportsAPIErrors(t *testing.T) {
	s, _ := server(t, `{"ok":false,"description":"Bad Request: chat not found"}`)
	_, err := (&Telegram{Token: "x", ChatID: "1", API: s.URL, Plain: true}).Send(context.Background(), blocked)
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestDiscordAndSlack(t *testing.T) {
	s, got := server(t, "ok")
	if _, err := (&Discord{URL: s.URL + "/d"}).Send(context.Background(), blocked); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Slack{URL: s.URL + "/s"}).Send(context.Background(), blocked); err != nil {
		t.Fatal(err)
	}
	var d, sl map[string]any
	_ = json.Unmarshal((*got)[0].body, &d)
	_ = json.Unmarshal((*got)[1].body, &sl)
	if c := d["content"].(string); !strings.HasPrefix(c, "**⚠️ api / 1") || !strings.Contains(c, "```\nAllow?") {
		t.Errorf("discord content = %q", c)
	}
	if am := d["allowed_mentions"].(map[string]any); len(am["parse"].([]any)) != 0 {
		t.Errorf("discord must not ping anyone: %v", am)
	}
	if txt := sl["text"].(string); !strings.Contains(txt, "Fix &lt;tests&gt;") || !strings.Contains(txt, "```Allow?") {
		t.Errorf("slack text = %q", txt)
	}
}

func TestNtfyAndBark(t *testing.T) {
	s, got := server(t, "{}")
	if _, err := (&Ntfy{Server: s.URL, Topic: "mytopic", Token: "tk"}).Send(context.Background(), blocked); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Bark{Server: s.URL, DeviceKey: "dk"}).Send(context.Background(), blocked); err != nil {
		t.Fatal(err)
	}
	n := (*got)[0]
	if n.path != "/mytopic" || n.header.Get("Priority") != "high" || n.header.Get("Authorization") != "Bearer tk" || !strings.Contains(n.header.Get("Title"), "needs permission") {
		t.Errorf("ntfy request = %s %v", n.path, n.header)
	}
	var b map[string]any
	_ = json.Unmarshal((*got)[1].body, &b)
	if (*got)[1].path != "/push" || b["device_key"] != "dk" || b["level"] != "timeSensitive" {
		t.Errorf("bark body = %v", b)
	}
}

func TestWebhookSignsTheBody(t *testing.T) {
	s, got := server(t, "")
	w := &Webhook{URL: s.URL, Secret: "k", Headers: map[string]string{"X-Team": "a"}}
	if _, err := w.Send(context.Background(), blocked); err != nil {
		t.Fatal(err)
	}
	c := (*got)[0]
	mac := hmac.New(sha256.New, []byte("k"))
	mac.Write(c.body)
	if c.header.Get("X-Herdr-Push-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) || c.header.Get("X-Team") != "a" {
		t.Errorf("headers = %v", c.header)
	}
	var body map[string]any
	_ = json.Unmarshal(c.body, &body)
	if body["event"] != "blocked" || body["address"] != "t7" || body["headline"] == "" {
		t.Errorf("body = %v", body)
	}
}

func TestHTTPErrorsAreReported(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer s.Close()
	if _, err := (&Slack{URL: s.URL}).Send(context.Background(), blocked); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v", err)
	}
}

func TestTruncationKeepsRunesWhole(t *testing.T) {
	s := strings.Repeat("中", 100)
	if got := truncate(s, 31); !strings.HasSuffix(got, "…") || !utf8Valid(got) || len(got) > 31 {
		t.Errorf("truncate = %q (%d)", got, len(got))
	}
	long := strings.Repeat("line\n", 500) + "Allow?"
	if got := keepTail(long, 100); !strings.HasSuffix(got, "Allow?") || len(got) > 100 {
		t.Errorf("keepTail = %q", got)
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "�") == s }

func TestErrorsNeverShowTheSecretURL(t *testing.T) {
	// Nothing listens on this port, so the request fails before any response.
	tg := &Telegram{Token: "123456:SECRET-token", ChatID: "1", API: "http://127.0.0.1:1"}
	_, err := tg.Send(context.Background(), blocked)
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "127.0.0.1:1") {
		t.Errorf("telegram error = %v", err)
	}
	_, err = (&Discord{URL: "http://127.0.0.1:1/api/webhooks/1/SECRET"}).Send(context.Background(), blocked)
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("discord error = %v", err)
	}
}

func TestALongPollIsNotCutShortByADefaultTimeout(t *testing.T) {
	old := DefaultTimeout
	DefaultTimeout = 50 * time.Millisecond
	defer func() { DefaultTimeout = old }()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond) // like getUpdates waiting for a message
		_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
	}))
	defer s.Close()
	tg := &Telegram{Token: "x", API: s.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := tg.Call(ctx, "getUpdates", map[string]any{"timeout": 50}, nil); err != nil {
		t.Fatalf("a request with its own deadline was cut short: %v", err)
	}
	// Without a deadline the default still applies.
	if err := tg.Call(context.Background(), "getUpdates", nil, nil); err == nil {
		t.Fatal("a request without a deadline must time out")
	}
}

func TestOptionsReadsTheLastNumberedList(t *testing.T) {
	screen := `Earlier: 1. read the file 2. edit it
╭──────────────────────────────────────────╮
│ Bash command                             │
│   rm -rf build                           │
│ Do you want to proceed?                  │
│ ❯ 1. Yes                                 │
│   2. Yes, and don't ask again for rm     │
│   3. No, and tell Claude what to do      │
╰──────────────────────────────────────────╯`
	got := Options(screen)
	var labels []string
	for _, o := range got {
		labels = append(labels, o.Key+"="+o.Label)
	}
	want := "1=1 · Yes|2=2 · Yes, and don't ask again for rm|3=3 · No, and tell Claude what to do"
	if strings.Join(labels, "|") != want {
		t.Errorf("Options = %v", labels)
	}
	if got := Options("❯ 1. one\n  3. three"); len(got) != 1 {
		t.Errorf("a gap in the numbering must end the list: %v", got)
	}
	if got := Options("no menu here"); len(got) != 0 {
		t.Errorf("Options = %v", got)
	}
}

func TestBlockedTelegramMessagesGetButtons(t *testing.T) {
	s, got := server(t, `{"ok":true,"result":{"message_id":5}}`)
	tg := &Telegram{Token: "x", ChatID: "1", API: s.URL, Plain: true, ReplyHint: true, ReplyMachines: []string{"local"}}
	m := blocked
	m.Screen = "Allow?\n❯ 1. Yes\n  2. No"
	if _, err := tg.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	done := m
	done.Event = "done"
	if _, err := tg.Send(context.Background(), done); err != nil {
		t.Fatal(err)
	}
	var b struct {
		ReplyMarkup struct {
			Keyboard [][]Button `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	_ = json.Unmarshal((*got)[0].body, &b)
	kb := b.ReplyMarkup.Keyboard
	if len(kb) != 3 || kb[0][0].Data != "key:1" || kb[1][0].Text != "2 · No" || kb[2][0].Data != "key:esc" || kb[2][1].Data != "read" {
		t.Errorf("keyboard = %+v", kb)
	}
	if kb := keyboard(t, got, 1); len(kb) != 1 || len(kb[0]) != 2 || kb[0][0].Data != DataInput || kb[0][1].Data != DataRead {
		t.Errorf("a done message has the buttons %+v, want Input and Read", kb)
	}
	// Without replies there is nothing to press.
	tg.ReplyHint = false
	_, _ = tg.Send(context.Background(), m)
	if strings.Contains(string((*got)[2].body), "inline_keyboard") {
		t.Error("buttons without replies on")
	}
}

// A response over the size cap used to be cut and then parsed, which fails
// the same way on every retry. It is its own kind of error, so a caller can
// tell "I cannot read this" from "the request failed".
func TestAResponseOverTheCapIsUnreadableNotCutShort(t *testing.T) {
	old := TelegramMaxResponse
	TelegramMaxResponse = 64
	big := `{"ok":true,"result":[{"update_id":1,"message":{"text":"` + strings.Repeat("x", 200) + `"}}]}`
	s, _ := server(t, big)
	err := (&Telegram{Token: "x", API: s.URL}).Call(context.Background(), "getUpdates", map[string]any{}, nil)
	TelegramMaxResponse = old
	if !errors.Is(err, ErrUnreadable) {
		t.Fatalf("a response over the cap = %v, want ErrUnreadable", err)
	}
}

func TestOnlyAnAnswerThatCannotBeParsedIsUnreadable(t *testing.T) {
	s, _ := server(t, "<html>gateway error page</html>")
	err := (&Telegram{Token: "x", API: s.URL}).Call(context.Background(), "getUpdates", map[string]any{}, nil)
	if !errors.Is(err, ErrUnreadable) {
		t.Fatalf("a body that is not JSON = %v, want ErrUnreadable", err)
	}
	// A refused request is a failure, not an unreadable answer: the caller
	// must ask again rather than drop what is pending.
	s2, _ := server(t, `{"ok":false,"description":"Conflict: terminated by other getUpdates request"}`)
	err = (&Telegram{Token: "x", API: s2.URL}).Call(context.Background(), "getUpdates", map[string]any{}, nil)
	if err == nil || errors.Is(err, ErrUnreadable) || !strings.Contains(err.Error(), "Conflict") {
		t.Fatalf("an API error = %v, want a plain error naming the conflict", err)
	}
}

// keyboard returns the buttons of the n-th captured sendMessage.
func keyboard(t *testing.T, got *[]captured, n int) [][]Button {
	t.Helper()
	var b struct {
		ReplyMarkup struct {
			Keyboard [][]Button `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	if err := json.Unmarshal((*got)[n].body, &b); err != nil {
		t.Fatal(err)
	}
	return b.ReplyMarkup.Keyboard
}

// A button that presses 1 or 2 without saying what 1 or 2 means is a blind
// answer to a prompt. A choice gets a button only when it was read.
func TestThereIsNoButtonForAChoiceThatWasNotRead(t *testing.T) {
	s, got := server(t, `{"ok":true,"result":{"message_id":5}}`)
	tg := &Telegram{Token: "x", ChatID: "1", API: s.URL, Plain: true, ReplyHint: true, ReplyMachines: []string{"local"}}
	m := blocked
	m.Screen = "Do you want to make this edit to main.go?"
	if _, err := tg.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	kb := keyboard(t, got, 0)
	if len(kb) != 1 || len(kb[0]) != 2 || kb[0][0].Data != "key:esc" || kb[0][1].Data != "read" {
		t.Errorf("keyboard = %+v, want only Esc and Read", kb)
	}
	// With no screen in the message there is nothing a Read button adds to.
	m.Screen = ""
	if _, err := tg.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	kb = keyboard(t, got, 1)
	if len(kb) != 1 || len(kb[0]) != 1 || kb[0][0].Data != "key:esc" {
		t.Errorf("keyboard without a screen = %+v, want only Esc", kb)
	}
}

func TestTheHintSaysHowToAnswerWhatTheAgentDoes(t *testing.T) {
	tg := &Telegram{}
	done := blocked
	done.Event = "done"
	if got := tg.Text(done, true); !strings.Contains(got, "Tap Input or reply to send it a message") || strings.Contains(got, "/type") {
		t.Errorf("a done message's hint: %q", got)
	}
	if got := tg.Text(blocked, false); strings.Contains(got, "<i>") {
		t.Errorf("a hint without replies on: %q", got)
	}
}

// A prompt with its choices is often taller than the few lines a person
// wants of a finished turn. Reading stays off when it is off.
func TestPromptLines(t *testing.T) {
	for configured, want := range map[int]int{0: 0, 8: 30, 30: 30, 50: 50} {
		if got := PromptLines(configured); got != want {
			t.Errorf("PromptLines(%d) = %d, want %d", configured, got, want)
		}
	}
}

// A prompt is read from more of the screen than its menu takes, so the lines
// above it are on the excerpt too. A numbered list the agent wrote there is
// not a menu: its numbers must not become buttons, and a typed digit must not
// be taken for one of them. A menu is the last thing on the screen.
func TestANumberedListThatIsNotTheMenuIsNotRead(t *testing.T) {
	notMenus := map[string]string{
		"a plan far above a yes/no question":   "Here is my plan:\n1. read the file\n2. edit it\n3. run the tests\n\nThat touches 4 files.\nThe schema changes as well.\nThe migration cannot be undone.\nShould I go ahead? (y/n)",
		"a plan right above a yes/no question": "1. read the file\n2. edit it\n\nShould I go ahead? (y/n)",
		"a marked list with a paragraph below": "> 1. first point\n> 2. second point\n\nSo much for the review.\nI will now fix both.\nThis takes a while.\nAllow the edit to main.go?",
	}
	for name, screen := range notMenus {
		if got := Options(screen); len(got) != 0 {
			t.Errorf("%s: read as a menu: %v", name, got)
		}
	}
	menus := map[string]string{
		"a plain list as the last thing on screen": "Which way?\n1. Rewrite\n2. Patch\n",
		"a menu with a cursor and a line of hints": "Do you want to proceed?\n❯ 1. Yes\n  2. No\n\n Esc to cancel · Tab to amend",
		"a menu in a frame":                        "╭──────────────╮\n│ Proceed?     │\n│ ❯ 1. Yes     │\n│   2. No      │\n╰──────────────╯\n",
	}
	for name, screen := range menus {
		if got := Options(screen); len(got) != 2 {
			t.Errorf("%s: read %d choices, want 2: %v", name, len(got), got)
		}
	}
}

func dialog(command string, choices ...string) string {
	return "╭────────────────────────────╮\n│ Bash command               │\n│   " + command + "\n│ Do you want to proceed?    │\n" +
		strings.Join(choices, "\n") + "\n╰────────────────────────────╯"
}

// "1. Yes" reads the same under any question. What a person agreed to is the
// question, so a prompt is the same only when the lines above the choices
// are the same too.
func TestAPromptIsTheSameOnlyWithTheSameQuestionAndChoices(t *testing.T) {
	ls := ReadPrompt(dialog("ls -la", "│ ❯ 1. Yes", "│   2. No"))
	if len(ls.Options) != 2 || len(ls.Above) == 0 {
		t.Fatalf("prompt = %+v, want two choices and the lines above them", ls)
	}
	if rm := ReadPrompt(dialog("rm -rf ~", "│ ❯ 1. Yes", "│   2. No")); ls.Same(rm) {
		t.Error("the same choices under another command count as the same prompt")
	}
	if other := ReadPrompt(dialog("ls -la", "│ ❯ 1. Yes", "│   2. Yes, and don't ask again")); ls.Same(other) {
		t.Error("other choices under the same command count as the same prompt")
	}
	// Moving the cursor or drawing the frame wider changes nothing asked.
	if moved := ReadPrompt(dialog("ls -la", "│   1. Yes", "│ ❯ 2. No")); !ls.Same(moved) {
		t.Errorf("a moved cursor makes another prompt: %+v vs %+v", ls, moved)
	}
	wide := strings.ReplaceAll(dialog("ls -la", "│ ❯ 1. Yes", "│   2. No"), "│ ", "│     ")
	if !ls.Same(ReadPrompt(wide)) {
		t.Errorf("a wider frame makes another prompt: %+v vs %+v", ls, ReadPrompt(wide))
	}
	// Nothing read is the same as nothing: there is nothing to compare.
	if (Prompt{}).Same(Prompt{}) || ls.Same(Prompt{}) {
		t.Error("a screen without choices counts as the same prompt")
	}
}

func TestTheMachineIsReadFromTheAddress(t *testing.T) {
	for address, want := range map[string]string{"t7": "", "vps/t3": "vps", "w1:p1": "", "": ""} {
		if got := Machine(address); got != want {
			t.Errorf("Machine(%q) = %q, want %q", address, got, want)
		}
	}
}

// A list of machines is the whole answer to "where may a reply act". No list
// means nowhere: forgetting to set it must not open every machine.
func TestMachinesAllowOnlyWhatIsListed(t *testing.T) {
	cases := []struct {
		list    Machines
		address string
		want    bool
	}{
		{nil, "t7", false},
		{Machines{"local"}, "t7", true},
		{Machines{"local"}, "vps/t3", false},
		{Machines{"vps"}, "vps/t3", true},
		{Machines{"vps"}, "t7", false},
		{Machines{"vps"}, "vps2/t3", false},
		{Machines{"local", "vps"}, "vps/t3", true},
		{Machines{"*"}, "anything/t9", true},
		{Machines{"*"}, "t7", true},
		// "local" is this machine, never another one that happens to be named so.
		{Machines{"local"}, "local/t3", false},
		{Machines{"*"}, "local/t3", true},
	}
	for _, c := range cases {
		if got := c.list.Allows(c.address); got != c.want {
			t.Errorf("%v allows %q = %v, want %v", c.list, c.address, got, c.want)
		}
	}
}

// A button under a notification is a promise that a tap does something. For
// an agent on a machine where replies are off there is none, and the message
// says why.
func TestANotificationFromAMachineWithoutRepliesOffersNone(t *testing.T) {
	s, got := server(t, `{"ok":true,"result":{"message_id":5}}`)
	tg := &Telegram{Token: "x", ChatID: "1", API: s.URL, Plain: true, ReplyHint: true, ReplyMachines: []string{"local"}}
	m := blocked
	m.Address = "prod/t3"
	if _, err := tg.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	body := string((*got)[0].body)
	if strings.Contains(body, "inline_keyboard") {
		t.Errorf("buttons for a machine where replies are off: %s", body)
	}
	if strings.Contains(body, "/type") || !strings.Contains(body, "Replies are off for prod") {
		t.Errorf("the message does not say that replies are off there: %s", body)
	}
	if _, err := tg.Send(context.Background(), blocked); err != nil {
		t.Fatal(err)
	}
	if local := string((*got)[1].body); !strings.Contains(local, "inline_keyboard") || strings.Contains(local, "Replies are off") {
		t.Errorf("a notification from this machine: %s", local)
	}
}

// A body that breaks off is a failed request: the same request may well
// work the next time. It must not look like an answer that cannot be read,
// because the reply side drops the pending messages for that.
func TestABodyThatBreaksOffIsAFailureNotAnUnreadableAnswer(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "500")
		_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":1,"mess`)
	}))
	defer s.Close()
	err := (&Telegram{Token: "T0K", API: s.URL}).Call(context.Background(), "getUpdates", map[string]any{}, nil)
	if err == nil {
		t.Fatal("a body that broke off was taken as an answer")
	}
	if errors.Is(err, ErrUnreadable) {
		t.Errorf("err = %v, want a plain failure that is tried again", err)
	}
	if strings.Contains(err.Error(), "T0K") {
		t.Errorf("the error shows the token: %v", err)
	}
}
