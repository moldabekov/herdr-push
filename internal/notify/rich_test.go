package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moldabekov/herdr-push/internal/herdr"
)

// asked is one call a richBot got.
type asked struct {
	method string
	params map[string]any
	files  map[string]string
}

// richBot is a Bot API that records what it is asked. reply, when set,
// answers a call; otherwise every call works.
type richBot struct {
	mu    sync.Mutex
	calls []asked
	reply func(method string) (status int, body string)
	hang  chan struct{} // a sendRichMessage waits for this
}

// sentRich is what Telegram answers a rich message with a picture: the
// picture comes back in every size it is kept in.
const sentRich = `{"ok":true,"result":{"message_id":7,"rich_message":{"blocks":[{"type":"paragraph","text":"x"},` +
	`{"type":"details","summary":"Full screen","blocks":[{"type":"photo","photo":[` +
	`{"file_id":"small","width":90,"height":40},{"file_id":"big","width":1280,"height":560},{"file_id":"medium","width":320,"height":140}]}]}]}}}`

func (b *richBot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a := asked{method: r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], params: map[string]any{}, files: map[string]string{}}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := r.ParseMultipartForm(8 << 20); err == nil {
			for k, v := range r.MultipartForm.Value {
				var decoded any
				if json.Unmarshal([]byte(v[0]), &decoded) != nil {
					decoded = v[0]
				}
				a.params[k] = decoded
			}
			for k, hs := range r.MultipartForm.File {
				f, _ := hs[0].Open()
				data, _ := io.ReadAll(f)
				a.files[k] = string(data)
			}
		}
	} else {
		_ = json.NewDecoder(r.Body).Decode(&a.params)
	}
	b.mu.Lock()
	b.calls = append(b.calls, a)
	reply, hang := b.reply, b.hang
	b.mu.Unlock()
	if hang != nil && a.method == methodSendRich {
		<-hang
	}
	status, body := http.StatusOK, `{"ok":true,"result":{"message_id":8}}`
	if a.method == methodSendRich {
		body = sentRich
	}
	if reply != nil {
		if s, bd := reply(a.method); s != 0 {
			status, body = s, bd
		}
	}
	w.WriteHeader(status)
	_, _ = fmt.Fprint(w, body)
}

func (b *richBot) methods() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, c := range b.calls {
		out = append(out, c.method)
	}
	return out
}

func (b *richBot) last(method string) asked {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.calls) - 1; i >= 0; i-- {
		if b.calls[i].method == method {
			return b.calls[i]
		}
	}
	return asked{}
}

// richly returns a bot that answers for this machine, and its Bot API.
func richly(t *testing.T) (*Telegram, *richBot) {
	t.Helper()
	b := &richBot{}
	s := httptest.NewServer(b)
	t.Cleanup(s.Close)
	return &Telegram{Token: testToken, ChatID: "42", API: s.URL, ReplyHint: true, ReplyMachines: Machines{LocalMachine}, Logf: t.Logf}, b
}

// about returns a notification about one of the sample screens, as the
// watcher builds it: the whole screen, and the tail a prompt is read from.
func about(t *testing.T, event, name string) Message {
	t.Helper()
	full := sample(t, name)
	return Message{
		Event: event, Source: "core", Address: "t4", App: "claude-code", Title: "release work", Where: "api / 1",
		Kind: "permission", Msg: "approve Bash: rm -rf build/ && make release",
		Screen: herdr.Tail(full, MinPromptLines), Full: full,
	}
}

func page(l Layout) string { return l.Heading + l.Body }

// inOrder fails unless parts appear in text one after the other.
func inOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	at := 0
	for _, part := range parts {
		i := strings.Index(text[at:], part)
		if i < 0 {
			t.Fatalf("%q is missing, or not after what should come before it, in\n%s", part, text)
		}
		at += i + len(part)
	}
}

func TestAPermissionPromptIsLaidOutForReading(t *testing.T) {
	bot, _ := richly(t)
	l := bot.Layout(about(t, "blocked", "bash"), true)
	inOrder(t, page(l),
		"<h3>⚠️ api / 1 (t4) · claude-code needs permission</h3>",
		"<p>I&#39;m going to delete the untracked build/ directory, which holds the previous build output. Then I&#39;ll run make release to rebuild the project from scratch.</p>",
		`<pre><code class="language-bash">rm -rf build/ &amp;&amp; make release</code></pre>`,
		`<details><summary>Full screen</summary><img src="tg://photo?id=screen"/></details>`,
		"<p><b>Do you want to proceed?</b></p>",
		"<footer>",
	)
	if strings.Contains(page(l), "approve Bash") {
		t.Errorf("the message shows the command itself, so herdr's summary of it must not repeat it:\n%s", page(l))
	}
	if !strings.Contains(page(l), "<p>release work</p>") {
		t.Errorf("what the agent works on must stay:\n%s", page(l))
	}
	if len(l.Rows) != 5 || l.Rows[0][0].Data != "key:1" || l.Rows[3][0].Data != "key:4" || l.Rows[4][0].Data != "key:esc" {
		t.Errorf("rows %+v, want four choices, then Esc and Read", l.Rows)
	}
	if len(l.Photo) == 0 || l.Silent {
		t.Errorf("photo of %d bytes, silent %v; want a picture and a sound", len(l.Photo), l.Silent)
	}
	if !strings.HasPrefix(l.Heading, "<h3>") || strings.Contains(l.Body, "<h3>") {
		t.Errorf("the heading must be apart from the body: %q", l.Heading)
	}
}

func TestAnEditPromptShowsItsDiffAsItIs(t *testing.T) {
	bot, _ := richly(t)
	l := bot.Layout(about(t, "blocked", "edit"), true)
	inOrder(t, page(l), "<pre>1  package main\n", "4 +  println(&#34;hello, world&#34;)\n5  }</pre>", "<p><b>Do you want to make this edit to main.go?</b></p>")
	if strings.Contains(page(l), "language-") {
		t.Error("a diff is not shown as a shell command")
	}
}

func TestAQuestionShowsWhatEachChoiceMeans(t *testing.T) {
	bot, _ := richly(t)
	l := bot.Layout(about(t, "blocked", "question"), true)
	inOrder(t, page(l),
		"<p><b>Which database should the project use?</b></p>",
		"<ul><li><b>1 · Postgres</b> Full-featured, server-based relational database",
		"<li><b>2 · SQLite</b> Embedded, file-based database with no separate server, well suited to single-user or local use.</li>",
		"<li><b>3 · MySQL</b> Widely deployed",
		"</ul>",
	)
	if strings.Contains(page(l), "<b>4 · Type something else</b>") {
		t.Error("a choice without a note is on its button only")
	}
}

func TestAPromptWithoutReadableChoicesOpensItsPicture(t *testing.T) {
	bot, _ := richly(t)
	// The trust question without its cursor: nothing marks a choice, so
	// none can be read.
	m := about(t, "blocked", "trust")
	m.Screen, m.Full = strings.ReplaceAll(m.Screen, "❯", " "), strings.ReplaceAll(m.Full, "❯", " ")
	l := bot.Layout(m, true)
	if !strings.Contains(page(l), `<details open><summary>Full screen</summary>`) {
		t.Errorf("without buttons for its choices, the picture is all there is to go by, so it must be open:\n%s", page(l))
	}
	if len(l.Rows) != 1 || l.Rows[0][0].Data != "key:esc" || l.Rows[0][1].Data != "read" {
		t.Errorf("rows %+v, want only Esc and Read", l.Rows)
	}
	if !strings.Contains(page(l), "approve Bash") {
		t.Error("nothing in the message shows what is asked, so herdr's summary must stay")
	}
}

func TestTheTrustQuestionHasAButtonForEachChoice(t *testing.T) {
	bot, _ := richly(t)
	l := bot.Layout(about(t, "blocked", "trust"), true)
	var data []string
	for _, row := range l.Rows {
		for _, b := range row {
			data = append(data, b.Text+"|"+b.Data)
		}
	}
	want := []string{"No, exit|pick:1", "Yes, I trust this folder|pick:2", "⎋ Esc|key:esc", "📄 Read|read"}
	if !slices.Equal(data, want) {
		t.Errorf("buttons %q, want %q", data, want)
	}
	if strings.Contains(page(l), "reply with its number") {
		t.Errorf("the message asks for a number the screen does not show:\n%s", page(l))
	}
}

func TestAScreenNoReaderKnowsIsShownAsAPictureOnly(t *testing.T) {
	bot, _ := richly(t)
	m := about(t, "blocked", "bash")
	m.App = "codex"
	l := bot.Layout(m, true)
	if !strings.Contains(page(l), "<details open>") || strings.Contains(page(l), "<pre>") || strings.Contains(page(l), "going to delete") {
		t.Errorf("a screen no reader knows is shown as a picture and nothing is read out of it:\n%s", page(l))
	}
	if !strings.Contains(page(l), "approve Bash: rm -rf build/ &amp;&amp; make release") {
		t.Errorf("herdr's own summary must stay:\n%s", page(l))
	}
	// The choices are read the same way for every program, as before.
	if len(l.Rows) != 5 || !strings.Contains(page(l), "<p><b>Do you want to proceed?</b></p>") {
		t.Errorf("rows %+v", l.Rows)
	}
}

func TestAFinishedTurnArrivesSilentlyWithWhatWasSaid(t *testing.T) {
	bot, _ := richly(t)
	m := about(t, "done", "done")
	m.Kind, m.Msg = "", "main.go prints hello via println; two improvements suggested"
	l := bot.Layout(m, true)
	inOrder(t, page(l),
		"<h3>✅ api / 1 (t4) · claude-code is done</h3>",
		"<p>release work — main.go prints hello via println; two improvements suggested</p>",
		"<p>main.go is a minimal Go program.",
		"<ul><li>Use fmt.Println so the output goes to standard output and matches normal Go conventions.</li><li>Move the greeting",
		"</ul>",
		"<p>package main</p>",
		`<details><summary>Full screen</summary>`,
	)
	if !l.Silent || len(l.Rows) != 1 || len(l.Rows[0]) != 2 || l.Rows[0][0].Data != DataInput || l.Rows[0][1].Data != DataRead || len(l.Photo) == 0 {
		t.Errorf("silent %v, rows %+v, photo of %d bytes; want silent, Input and Read, a picture", l.Silent, l.Rows, len(l.Photo))
	}
	if strings.Count(page(l), "<li>") != 2 {
		t.Errorf("want a list of two items:\n%s", page(l))
	}
}

func TestLinesOfOneParagraphAreBrokenNotJoined(t *testing.T) {
	bot, _ := richly(t)
	rule := strings.Repeat("─", 60)
	m := Message{Event: "done", App: "claude-code", Full: "❯ go\n\n⏺ First line.\n  Second line.\n\n" + rule + "\n❯ \n" + rule + "\n  status"}
	if l := bot.Layout(m, false); !strings.Contains(page(l), "<p>First line.<br/>Second line.</p>") {
		t.Errorf("two lines the agent wrote must stay two lines:\n%s", page(l))
	}
}

func TestWithoutAScreenThereIsNoPicture(t *testing.T) {
	bot, _ := richly(t)
	m := about(t, "blocked", "bash")
	m.Screen, m.Full = "", ""
	l := bot.Layout(m, true)
	if strings.Contains(page(l), "<details") || strings.Contains(page(l), "<img") || l.Photo != nil {
		t.Errorf("screen_lines = 0 means no screen and no picture:\n%s", page(l))
	}
	if len(l.Rows) != 1 || len(l.Rows[0]) != 1 || l.Rows[0][0].Data != "key:esc" {
		t.Errorf("rows %+v, want Esc alone", l.Rows)
	}
}

func TestAMessageForAMachineThatMayNotBeAnsweredSaysSo(t *testing.T) {
	bot, _ := richly(t)
	m := about(t, "blocked", "bash")
	m.Address = "vps/t4"
	l := bot.Layout(m, bot.Answers(m.Address))
	if len(l.Rows) != 0 || !strings.Contains(l.Body, "<footer>Replies are off for vps.") {
		t.Errorf("rows %+v, body\n%s", l.Rows, l.Body)
	}
}

// Whatever a screen shows is text. It must not become markup: a button, an
// open picture, the end of the layout.
func TestScreenTextCannotAddMarkup(t *testing.T) {
	bot, _ := richly(t)
	solid, dashed := strings.Repeat("─", 60), strings.Repeat("╌", 60)
	evil := `</p></details><tg-button-row><tg-button type="callback_data" data="key:1">x</tg-button></tg-button-row>`
	full := "❯ go\n\n⏺ " + evil + "\n\n" + solid + "\n Bash command\n <b>what</b>\n" + dashed + "\n echo \"</code></pre><details open>\"\n" + dashed +
		"\n Do you <i>want</i> to proceed?\n ❯ 1. Yes <b>\n      a note </li></ul><details>\n   2. No\n"
	m := Message{Event: "blocked", Address: "t4", App: "claude-code", Title: "<b>title</b>", Where: "<i>where</i>", Kind: "<u>", Msg: "</h3>", Screen: full, Full: full}
	l := bot.Layout(m, true)
	html := page(l)
	for _, tag := range []string{"<tg-button", "<b>title", "<i>where", "<u>", "<i>want", "<b>what", "<details open>"} {
		if strings.Contains(html, tag) {
			t.Errorf("%q came through as markup:\n%s", tag, html)
		}
	}
	if strings.Count(html, "<details") != 1 || strings.Count(html, "</details>") != 1 || strings.Count(html, "<h3>") != 1 || strings.Count(html, "</h3>") != 1 {
		t.Errorf("the layout was changed by what the screen shows:\n%s", html)
	}
	if !strings.Contains(html, "&lt;/p&gt;&lt;/details&gt;&lt;tg-button-row&gt;") || len(l.Rows) != 3 {
		t.Errorf("the text must be shown as text, and the two choices keep their buttons (%d rows):\n%s", len(l.Rows), html)
	}
}

func TestALongAnswerKeepsItsEnd(t *testing.T) {
	bot, _ := richly(t)
	rule := strings.Repeat("─", 60)
	long := strings.Repeat("word ", 1000) + "the end."
	m := Message{Event: "done", App: "claude-code", Full: "❯ go\n\n⏺ An earlier paragraph.\n\n  " + long + "\n\n" + rule + "\n❯ \n" + rule + "\n  status"}
	l := bot.Layout(m, false)
	a := strings.Index(l.Body, "<p>…")
	if a < 0 || strings.Contains(l.Body, "An earlier paragraph") {
		t.Fatalf("a long answer loses its start and says so:\n%.300s", l.Body)
	}
	said := l.Body[a+len("<p>") : a+strings.Index(l.Body[a:], "</p>")]
	if n := len([]rune(said)); n > maxSaid+1 || !strings.HasSuffix(said, "the end.") {
		t.Errorf("kept %d characters ending %q; want at most %d and the end", n, said[max(0, len(said)-20):], maxSaid)
	}
}

func TestSeveralParagraphsAreCutAtAParagraph(t *testing.T) {
	bot, _ := richly(t)
	rule := strings.Repeat("─", 60)
	first, second := strings.Repeat("a", 900), strings.Repeat("b", 900)
	m := Message{Event: "done", App: "claude-code", Full: "❯ go\n\n⏺ " + first + "\n\n  " + second + "\n\n  The last one.\n\n" + rule + "\n❯ \n" + rule + "\n  status"}
	l := bot.Layout(m, false)
	if strings.Contains(l.Body, "aaa") || !strings.Contains(l.Body, "<p>…</p><p>"+second+"</p><p>The last one.</p>") {
		t.Errorf("want the paragraphs that fit, whole, and a mark that more came before:\n%.200s", l.Body)
	}
}

func TestALongCommandKeepsItsStart(t *testing.T) {
	bot, _ := richly(t)
	solid, dashed := strings.Repeat("─", 60), strings.Repeat("╌", 60)
	command := "start " + strings.Repeat("x", 3000)
	full := "❯ go\n\n" + solid + "\n Bash command\n" + dashed + "\n " + command + "\n" + dashed + "\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n"
	l := bot.Layout(Message{Event: "blocked", App: "claude-code", Screen: full, Full: full}, true)
	a, b := strings.Index(l.Body, `<code class="language-bash">`), strings.Index(l.Body, "</code>")
	if a < 0 || b < 0 {
		t.Fatalf("no command in\n%.300s", l.Body)
	}
	shown := l.Body[a+len(`<code class="language-bash">`) : b]
	if n := len([]rune(shown)); n > maxBody+1 || !strings.HasPrefix(shown, "start xxx") || !strings.HasSuffix(shown, "…") {
		t.Errorf("kept %d characters; want the first %d and a mark that it goes on", n, maxBody)
	}
}

func TestAPictureThatCannotBeDrawnLeavesTheMessageWhole(t *testing.T) {
	bot, _ := richly(t)
	var logged []string
	bot.Logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	bot.draw = func(string) ([]byte, error) { return nil, errors.New("no font") }
	l := bot.Layout(about(t, "blocked", "bash"), true)
	if strings.Contains(page(l), "<img") || strings.Contains(page(l), "<details") || l.Photo != nil {
		t.Errorf("a picture that was not drawn must not be named:\n%s", page(l))
	}
	if !strings.Contains(page(l), "<p><b>Do you want to proceed?</b></p>") || len(l.Rows) != 5 {
		t.Error("the rest of the message must stay")
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "no font") {
		t.Errorf("logged %q, want the reason", logged)
	}
}

func TestTheWholeScreenStaysOutOfAWebhook(t *testing.T) {
	out, err := json.Marshal(Message{Event: "done", Screen: "the short screen", Full: "the whole screen, secret"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "secret") || !strings.Contains(string(out), "the short screen") {
		t.Errorf("a webhook gets %s", out)
	}
}

func TestARichMessageCarriesItsPictureAndButtons(t *testing.T) {
	bot, api := richly(t)
	sent, err := bot.Post(context.Background(), about(t, "blocked", "bash"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := api.methods(); len(got) != 1 || got[0] != "sendRichMessage" {
		t.Fatalf("the bot was asked %v, want one sendRichMessage", got)
	}
	c := api.last("sendRichMessage")
	rich, _ := c.params["rich_message"].(map[string]any)
	html, _ := rich["html"].(string)
	media, _ := json.Marshal(rich["media"])
	if !strings.Contains(html, "<h3>⚠️") || rich["skip_entity_detection"] != true || string(media) != `[{"id":"screen","media":{"media":"attach://screen_file","type":"photo"}}]` {
		t.Errorf("rich_message: html %.60q, media %s", html, media)
	}
	if !strings.HasPrefix(c.files["screen_file"], "\x89PNG") {
		t.Error("the picture was not sent along")
	}
	keyboard, _ := json.Marshal(c.params["reply_markup"])
	if !strings.Contains(string(keyboard), `"callback_data":"key:1"`) || !strings.Contains(string(keyboard), `"style":"success"`) {
		t.Errorf("reply_markup %s", keyboard)
	}
	if c.params["chat_id"] != float64(42) && c.params["chat_id"] != "42" {
		t.Errorf("chat_id %v", c.params["chat_id"])
	}
	if _, silent := c.params["disable_notification"]; silent {
		t.Error("a prompt must ring")
	}
	if sent.ID != "7" || sent.Photo != "big" || !strings.Contains(sent.Body, "<p><b>Do you want to proceed?</b></p>") || strings.Contains(sent.Body, "<h3>") {
		t.Errorf("sent %+v", sent)
	}
}

func TestAFinishedTurnDoesNotRing(t *testing.T) {
	bot, api := richly(t)
	if _, err := bot.Post(context.Background(), about(t, "done", "done"), 0); err != nil {
		t.Fatal(err)
	}
	if c := api.last("sendRichMessage"); c.params["disable_notification"] != true {
		t.Errorf("disable_notification %v, want true", c.params["disable_notification"])
	}
}

func TestAReplyIsSentAsAReply(t *testing.T) {
	bot, api := richly(t)
	m := about(t, "blocked", "bash")
	m.Screen, m.Full = "", "" // no picture: the call goes as JSON
	if _, err := bot.Post(context.Background(), m, 99); err != nil {
		t.Fatal(err)
	}
	reply, _ := json.Marshal(api.last("sendRichMessage").params["reply_parameters"])
	if string(reply) != `{"allow_sending_without_reply":true,"message_id":99}` {
		t.Errorf("reply_parameters %s", reply)
	}
}

func TestWhenTelegramGivesNoPictureBackTheKeptBodyNamesNone(t *testing.T) {
	bot, api := richly(t)
	api.reply = func(method string) (int, string) { return http.StatusOK, `{"ok":true,"result":{"message_id":7}}` }
	sent, err := bot.Post(context.Background(), about(t, "blocked", "bash"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if sent.Photo != "" || strings.Contains(sent.Body, "<img") || strings.Contains(sent.Body, "<details") {
		t.Errorf("a body that names a picture nobody can name again cannot be edited: %+v", sent)
	}
}

const refusedRich = `{"ok":false,"error_code":400,"description":"Bad Request: RICH_MESSAGE_INVALID"}`

func TestARejectedRichMessageGoesOutPlain(t *testing.T) {
	bot, api := richly(t)
	api.reply = func(method string) (int, string) {
		if method == "sendRichMessage" {
			return http.StatusBadRequest, refusedRich
		}
		return 0, ""
	}
	sent, err := bot.Post(context.Background(), about(t, "blocked", "bash"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(api.methods(), " "); got != "sendRichMessage sendMessage" {
		t.Fatalf("the bot was asked %q", got)
	}
	plain := api.last("sendMessage")
	text, _ := plain.params["text"].(string)
	if plain.params["parse_mode"] != "HTML" || !strings.Contains(text, "<b>⚠️ api / 1 (t4) · claude-code needs permission</b>") || !strings.Contains(text, "<pre>") {
		t.Errorf("the plain message: %v", plain.params)
	}
	if sent.ID != "8" || sent.Body != "" || sent.Photo != "" {
		t.Errorf("sent %+v, want a plain message", sent)
	}
	// One refusal says nothing about the next message: rich is tried again.
	if _, err := bot.Post(context.Background(), about(t, "blocked", "bash"), 0); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(api.methods(), " "); got != "sendRichMessage sendMessage sendRichMessage sendMessage" {
		t.Errorf("the bot was asked %q", got)
	}
}

func TestABotWithoutRichMessagesIsNotAskedAgain(t *testing.T) {
	bot, api := richly(t)
	api.reply = func(method string) (int, string) {
		if method == "sendRichMessage" {
			return http.StatusNotFound, `{"ok":false,"error_code":404,"description":"Not Found: method not found"}`
		}
		return 0, ""
	}
	for range 2 {
		if _, err := bot.Post(context.Background(), about(t, "done", "done"), 0); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(api.methods(), " "); got != "sendRichMessage sendMessage sendMessage" {
		t.Errorf("the bot was asked %q; a Bot API without rich messages must be asked for one only once", got)
	}
	if c := api.last("sendMessage"); c.params["disable_notification"] != true {
		t.Error("a finished turn must not ring as a plain message either")
	}
}

func TestABotSetToPlainNeverTriesRich(t *testing.T) {
	bot, api := richly(t)
	bot.Plain = true
	if _, err := bot.Post(context.Background(), about(t, "blocked", "bash"), 0); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(api.methods(), " "); got != "sendMessage" {
		t.Errorf("the bot was asked %q", got)
	}
}

func TestATestMessageStaysPlain(t *testing.T) {
	bot, api := richly(t)
	if _, err := bot.Send(context.Background(), Message{Event: "test", Title: "hello"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(api.methods(), " "); got != "sendMessage" {
		t.Errorf("the bot was asked %q", got)
	}
}

// After a timeout nobody knows whether the message arrived. Sending the
// plain one on top could show the prompt twice.
func TestARichMessageThatTimesOutIsNotSentPlain(t *testing.T) {
	bot, api := richly(t)
	bot.draw = func(string) ([]byte, error) { return nil, nil } // drawing must not use up the time
	api.hang = make(chan struct{})
	defer close(api.hang)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := bot.Post(ctx, about(t, "blocked", "bash"), 0)
	if err == nil {
		t.Fatal("a message that timed out was reported as sent")
	}
	if got := strings.Join(api.methods(), " "); got != "sendRichMessage" {
		t.Errorf("the bot was asked %q, want the rich message alone", got)
	}
}

func TestARichMessageRefusedForSendingTooMuchIsNotSentPlain(t *testing.T) {
	bot, api := richly(t)
	api.reply = func(method string) (int, string) {
		return http.StatusTooManyRequests, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 600","parameters":{"retry_after":600}}`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := bot.Post(ctx, about(t, "blocked", "bash"), 0)
	var refusal *RateLimited
	if !errors.As(err, &refusal) {
		t.Fatalf("got %v, want the refusal", err)
	}
	if got := strings.Join(api.methods(), " "); got != "sendRichMessage" {
		t.Errorf("the bot was asked %q, want the rich message alone", got)
	}
}

func TestEditingARichMessageNamesItsPictureAgain(t *testing.T) {
	bot, api := richly(t)
	sent := Sent{ID: "7", Body: `<p>said</p><details><summary>Full screen</summary><img src="tg://photo?id=screen"/></details>`, Photo: "big"}
	if err := bot.EditRich(context.Background(), 7, Heading("✓ You chose 1 · Yes & <more>"), sent); err != nil {
		t.Fatal(err)
	}
	c := api.last("editMessageText")
	rich, _ := c.params["rich_message"].(map[string]any)
	media, _ := json.Marshal(rich["media"])
	if rich["html"] != "<h3>✓ You chose 1 · Yes &amp; &lt;more&gt;</h3>"+sent.Body || string(media) != `[{"id":"screen","media":{"media":"big","type":"photo"}}]` {
		t.Errorf("html %q, media %s", rich["html"], media)
	}
	if c.params["message_id"] != float64(7) || len(c.files) != 0 {
		t.Errorf("message_id %v with %d files", c.params["message_id"], len(c.files))
	}
	plain := Sent{ID: "9", Body: "<p>no picture</p>"}
	if err := bot.EditRich(context.Background(), 9, Heading("x"), plain); err != nil {
		t.Fatal(err)
	}
	if rich, _ := api.last("editMessageText").params["rich_message"].(map[string]any); rich["media"] != nil {
		t.Errorf("a message without a picture names none: %v", rich["media"])
	}
	if err := bot.EditRich(context.Background(), 9, Heading("x"), Sent{ID: "9"}); err == nil {
		t.Error("a plain message has no rich body to edit")
	}
}

// What is kept of a message is what an edit shows later, when the prompt
// was answered or is gone. How to answer it has no place there.
func TestTheKeptBodyLeavesOutHowToAnswer(t *testing.T) {
	bot, api := richly(t)
	sent, err := bot.Post(context.Background(), about(t, "blocked", "bash"), 0)
	if err != nil {
		t.Fatal(err)
	}
	rich, _ := api.last("sendRichMessage").params["rich_message"].(map[string]any)
	if html, _ := rich["html"].(string); !strings.Contains(html, "<footer>Tap a choice") {
		t.Fatalf("the message itself must say how to answer: %s", html)
	}
	if strings.Contains(sent.Body, "<footer>") || !strings.HasSuffix(sent.Body, "<p><b>Do you want to proceed?</b></p>") {
		t.Errorf("kept: %s", sent.Body)
	}
}

// Claude Code can show a panel beside its prompt, with a border down every
// line of the prompt. The message must read as if the panel were not there.
func TestAPromptBesideAPanelIsLaidOutLikeOneWithout(t *testing.T) {
	bot, _ := richly(t)
	m := about(t, "blocked", "panel-bash")
	m.Msg = "approve Bash: mkdir -p out && date > out/stamp.txt"
	l := bot.Layout(m, true)
	inOrder(t, page(l),
		`<pre><code class="language-bash">mkdir -p out &amp;&amp; date &gt; out/stamp.txt</code></pre>`,
		`<details><summary>Full screen</summary>`,
		"<p><b>Do you want to proceed?</b></p>",
	)
	if strings.Contains(page(l), "│") || strings.Contains(page(l), "files changed") {
		t.Errorf("the panel or its border is in the message:\n%s", page(l))
	}
	if len(l.Rows) != 5 || l.Rows[0][0].Text != "1 · Yes" || l.Rows[0][0].Style != "success" || l.Rows[3][0].Text != "4 · No" || l.Rows[3][0].Style != "danger" {
		t.Errorf("rows %+v", l.Rows)
	}
}

func TestAFinishedTurnBesideAPanelShowsWhatWasSaid(t *testing.T) {
	bot, _ := richly(t)
	m := about(t, "done", "panel-done")
	m.Kind, m.Msg = "", ""
	l := bot.Layout(m, true)
	want := "<p>You picked Postgres, so that is the database named in the project. The file still passes gofmt and go vet.</p>" +
		"<ul><li>Ran mkdir -p build &amp;&amp; date &gt; build/stamp.txt, creating build/stamp.txt</li><li>Added // Database: Postgres as line 1 of main.go</li></ul>"
	if !strings.Contains(l.Body, want) || strings.Contains(page(l), "│") {
		t.Errorf("body:\n%s", l.Body)
	}
}

// Opening or closing the panel between a notification and its answer must
// not make the answer be refused: the prompt is the same.
func TestAPromptReadsTheSameBesideAPanelAndWithoutIt(t *testing.T) {
	beside := sample(t, "panel-bash")
	var alone []string
	for _, line := range strings.Split(beside, "\n") {
		if r := []rune(line); len(r) > 110 && r[110] == '│' {
			line = strings.TrimRight(string(r[:110]), " ")
		}
		alone = append(alone, line)
	}
	p := ReadPrompt(herdr.Tail(beside, MinPromptLines))
	if len(p.Options) != 4 || p.Options[0].Label != "1 · Yes" || p.Options[3].Label != "4 · No" || p.Question() != "Do you want to proceed?" {
		t.Fatalf("read %+v", p)
	}
	if !p.Same(ReadPrompt(herdr.Tail(strings.Join(alone, "\n"), MinPromptLines))) {
		t.Error("the prompt reads differently without its panel")
	}
	if notes := Notes(herdr.Tail(beside, MinPromptLines)); strings.Contains(notes["2"], "│") {
		t.Errorf("a note carries the border: %q", notes["2"])
	}
}
