// Package notify sends agent notifications to chat and push services.
package notify

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Message is one notification about one agent.
type Message struct {
	Event   string `json:"event"`   // blocked, done or error
	Source  string `json:"source"`  // core or tui
	Address string `json:"address"` // terminal or pane address
	App     string `json:"app"`
	Title   string `json:"title"`
	Where   string `json:"where"`
	Kind    string `json:"kind,omitempty"` // permission, question or auth
	Msg     string `json:"msg,omitempty"`
	Screen  string `json:"screen,omitempty"` // the last lines of the agent's screen
	Time    string `json:"time"`
	// Full is the whole screen. Only a service that asks for it gets it,
	// see Fuller, and it never leaves in a webhook.
	Full string `json:"-"`
	// Started is when the turn began that the event belongs to; zero when
	// nobody saw it begin. It never leaves in a webhook.
	Started time.Time `json:"-"`
	// Alone says that no other agent reads as this one does, see Alone. Its
	// address is then left out of what a person is shown. Whoever builds
	// the message says so. Unsaid, the address shows: two prompts must not
	// read alike by an oversight. It never leaves in a webhook, which has
	// the address in a field of its own.
	Alone bool `json:"-"`
	// Start lists the commands that may be started in the terminal the
	// message shows, see EventTerminal. It never leaves in a webhook.
	Start []string `json:"-"`
	// Rev names the status of the agent that the message tells, see
	// watch.Watcher.Agent: a later status of one agent has a higher one.
	// Zero when whoever built the message knows none. It never leaves in a
	// webhook.
	Rev uint64 `json:"-"`
}

// EventTerminal is the event of a message that shows the screen of a
// terminal in which no agent runs. Nothing sends one unasked.
const EventTerminal = "terminal"

// Place names where an agent runs: its space and tab, then what tells it
// apart there, in brackets: an address, or a machine. What that is, the
// caller decides, see Subject.
func Place(where, address string) string {
	switch {
	case where == "":
		return address
	case address == "":
		return where
	}
	return where + " (" + address + ")"
}

// Headline is the first line of a notification, e.g.
// "⚠️ api / 1 · claude-code needs you". It names the agent by its Subject.
func (m Message) Headline() string {
	who := m.Subject()
	switch m.Event {
	case "blocked":
		need := "needs you"
		if m.Kind != "" {
			need = "needs " + m.Kind
		}
		return fmt.Sprintf("⚠️ %s %s", who, need)
	case "error":
		return fmt.Sprintf("❌ %s hit an error", who)
	case "test":
		return "🔔 herdr-push test"
	case "look":
		return fmt.Sprintf("👀 %s", who)
	case EventTerminal:
		return fmt.Sprintf("🖥 %s", who)
	default:
		return fmt.Sprintf("✅ %s is done", who)
	}
}

// Detail is the line under the headline: what the agent works on and said.
func (m Message) Detail() string {
	var parts []string
	if m.Title != "" {
		parts = append(parts, m.Title)
	}
	if m.Msg != "" && m.Msg != m.Title {
		parts = append(parts, m.Msg)
	}
	return strings.Join(parts, " — ")
}

// Sent identifies a delivered message, for services that can receive replies.
type Sent struct {
	ID string // e.g. the Telegram message id
	// Body is a rich Telegram message without its heading and without the
	// line that says how to answer, kept to edit the message later. It is
	// empty for a plain one.
	Body string
	// Photo is the file id of the message's picture, when it has one.
	Photo string
}

// Notifier delivers messages to one service.
type Notifier interface {
	Name() string
	Send(ctx context.Context, m Message) (Sent, error)
}

// Answerer is a Notifier whose messages can be answered: a reply to one can
// act on the agent it is about. Telegram with replies on is one.
type Answerer interface {
	// Answers reports whether a reply may act on the agent at address.
	Answers(address string) bool
}

// Client is the HTTP client notifiers use. It has no timeout of its own:
// each request takes its deadline from its context, because a Telegram long
// poll waits far longer than a notification should.
var Client = &http.Client{}

// NotSent is the error of a request that never left: no connection was
// made, or it failed before any of the request was written to it. Nothing
// arrived, so the same request may be made again without arriving twice.
type NotSent struct{ Err error }

func (e *NotSent) Error() string { return e.Err.Error() }
func (e *NotSent) Unwrap() error { return e.Err }

// DefaultTimeout bounds a request whose context has no deadline.
var DefaultTimeout = 15 * time.Second

// ErrUnreadable marks an answer that arrived but cannot be used: larger than
// the cap, or not the JSON the service promises. Asking again gets the same
// answer, so a caller must not simply retry.
var ErrUnreadable = errors.New("unreadable response")

// TelegramMaxResponse caps a Bot API response. A full batch of 100 updates
// stays far below it.
var TelegramMaxResponse = 16 << 20

// post sends body to target. Errors never contain target's path or query:
// Telegram puts the bot token in the path, and Discord and Slack webhook URLs
// are secrets themselves.
func post(ctx context.Context, target string, body []byte, header http.Header) ([]byte, error) {
	return postLimit(ctx, target, body, header, 1<<20)
}

// postLimit is post with a cap on the response size. A larger response is
// ErrUnreadable: cutting it would hand the caller half a document.
func postLimit(ctx context.Context, target string, body []byte, header http.Header, limit int) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultTimeout)
		defer cancel()
	}
	host := hostOf(target)
	// Once its headers are written, a request may have arrived.
	var left atomic.Bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { left.Store(true) }}
	req, err := newPost(httptrace.WithClientTrace(ctx, trace), target, body, header)
	if err != nil {
		return nil, fmt.Errorf("bad URL for %s", host)
	}
	resp, err := Client.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err // drop the URL that url.Error prints
		}
		err = fmt.Errorf("%s: %w", host, err)
		if !left.Load() {
			return nil, &NotSent{Err: err}
		}
		return nil, &unanswered{err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if resp.StatusCode/100 != 2 {
		return out, &statusError{code: resp.StatusCode, text: strings.TrimSpace(truncate(string(out), 300))}
	}
	if err != nil {
		// The body broke off. That is a failed request, not an answer that
		// cannot be read: asking again may well work.
		return nil, fmt.Errorf("%s: the response broke off: %w", host, err)
	}
	if len(out) > limit {
		return nil, fmt.Errorf("%s: %w: larger than %d bytes", host, ErrUnreadable, limit)
	}
	return out, nil
}

// statusError is the error of a request that was answered with an HTTP
// status that is no success. It keeps the status for a caller that knows
// what the status means at its service: the body cannot be relied on to say
// it, since a gateway answers with a page of its own.
type statusError struct {
	code int
	text string // the start of the body
}

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.code, e.text) }

// unanswered is the error of a request that left and got no answer at all:
// the time ran out, or the connection ended first. Whether it arrived is
// not known. An answer that broke off halfway is not this: there the
// service did answer, and its status said how.
type unanswered struct{ err error }

func (e *unanswered) Error() string { return e.err.Error() }
func (e *unanswered) Unwrap() error { return e.err }

// hostOf names the host of a URL for an error message, without the rest.
func hostOf(target string) string {
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		return u.Host
	}
	return "the service"
}

// newPost builds a POST of body with header. A body without a content type
// is JSON.
func newPost(ctx context.Context, target string, body []byte, header http.Header) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func jsonBody(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// truncate cuts s to at most n bytes on a rune boundary, marking the cut.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("…")
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// keepTail cuts s from the front so the last lines, where the question is, survive.
func keepTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	start := len(s) - (n - len("…\n"))
	for start < len(s) && !utf8Start(s[start]) {
		start++
	}
	if i := strings.IndexByte(s[start:], '\n'); i >= 0 && i < 200 {
		start += i + 1
	}
	return "…\n" + s[start:]
}

func fence(s string) string { return strings.ReplaceAll(s, "```", "``\u200b`") }

// Telegram sends through a bot to one chat.
type Telegram struct {
	Token  string
	ChatID string
	API    string // https://api.telegram.org unless set (for tests)
	// ReplyHint adds a line saying how to answer, when replies are on.
	ReplyHint bool
	// ReplyMachines lists the machines whose agents may be answered. Empty
	// means none.
	ReplyMachines Machines
	// Start lists the commands a person may start in a shell from its
	// topic, each as it is typed there. Empty: none.
	Start []string
	// Clock is the real time unless set (for tests).
	Clock Clock
	// Plain sends every message in the plain layout, never the rich one.
	Plain bool
	// Logf takes what the bot has to say; log.Printf unless set.
	Logf func(format string, args ...any)
	// Threads, when set, returns the topic of the terminal at an address:
	// with the topics layout, (*topics.Keeper).Thread. A notification about
	// a terminal that has a topic is sent into it.
	Threads func(source, address string) (int64, bool)
	// Lost, when set, hears of a topic that Telegram says is gone.
	Lost func(thread int64)

	pace      pace                         // holds messages back after Telegram refused one
	chat      chat                         // which message is the last one, and what became of the others
	edits     sync.Mutex                   // held while a message is changed, so that changes arrive in order
	plainOnly atomic.Bool                  // this Bot API was found to have no rich messages
	draw      func(string) ([]byte, error) // picture.PNG unless set (for tests)
}

// Machines lists the machines whose agents may be answered: LocalMachine for
// the one that runs herdr-push, others by the name herdr gives them, and
// AnyMachine for all.
type Machines []string

const (
	LocalMachine = "local"
	AnyMachine   = "*"
)

// Machine returns the machine an agent's address is on: "vps" for "vps/t3",
// and "" for an agent on the machine that runs herdr-push.
func Machine(address string) string {
	if m, _, remote := strings.Cut(address, "/"); remote {
		return m
	}
	return ""
}

// Allows reports whether an agent at address may be answered. An empty list
// allows nothing, so a list that was never set opens no machine.
// LocalMachine stands for this machine only, not for another one that
// happens to have that name.
func (ms Machines) Allows(address string) bool {
	m := Machine(address)
	for _, listed := range ms {
		switch {
		case listed == AnyMachine:
			return true
		case listed == LocalMachine:
			if m == "" {
				return true
			}
		case listed == m:
			return true
		}
	}
	return false
}

// RepliesOff is what a person is told about an agent that may not be
// answered.
func RepliesOff(address string) string {
	if m := Machine(address); m != "" {
		return "Replies are off for " + m + ". To answer its agents from here, add \"" + m + "\" to reply_machines in the config."
	}
	return "Replies are off for this machine. To answer its agents from here, add \"" + LocalMachine + "\" to reply_machines in the config."
}

// Answers reports whether a reply may act on the agent at address.
func (t *Telegram) Answers(address string) bool {
	return t.ReplyHint && t.ReplyMachines.Allows(address)
}

func (t *Telegram) Name() string { return "telegram" }

func (t *Telegram) api() string {
	if t.API != "" {
		return strings.TrimRight(t.API, "/")
	}
	return "https://api.telegram.org"
}

// Text renders a message as Telegram HTML.
func (t *Telegram) Text(m Message, reply bool) string {
	var b strings.Builder
	b.WriteString("<b>" + html.EscapeString(m.Headline()) + "</b>")
	if d := m.Detail(); d != "" {
		b.WriteString("\n" + html.EscapeString(truncate(d, 300)))
	}
	if m.Screen != "" {
		b.WriteString("\n<pre>" + html.EscapeString(keepTail(m.Screen, 3000)) + "</pre>")
	}
	switch {
	case m.Event == EventTerminal:
		b.WriteString("\n<i>" + terminalHint(m, reply) + "</i>")
	case !reply || m.Event == "test":
	case m.Event == "blocked":
		b.WriteString("\n<i>" + promptHint(m) + "</i>")
	default:
		b.WriteString("\n<i>" + hintOther + "</i>")
	}
	return b.String()
}

// The line under a notification that says how to answer it.
const (
	hintPrompt = "Tap a choice or reply with its number · /type your text · /keys esc · /read"
	// Under a menu whose choices have no numbers: a reply with a number
	// picks nothing there.
	hintMenu  = "Tap a choice · /type your text · /keys esc · /read"
	hintOther = "Tap Input or reply to send it a message · /keys esc · /read"
	// Under the screen of a terminal in which no agent runs.
	hintTerminal = "No agent runs here, so nothing is typed into it · /read"
	hintStart    = "No agent runs here. ▶ starts one · /read"
)

// promptHint is the line under a prompt that says how to answer it.
func promptHint(m Message) string {
	if ReadPrompt(m.Screen).Arrows {
		return hintMenu
	}
	return hintPrompt
}

// SendText posts HTML text, optionally as a reply, and returns the message id.
func (t *Telegram) SendText(ctx context.Context, text string, replyTo int64) (int64, error) {
	return t.SendWithButtons(ctx, text, replyTo, nil)
}

// Button is one inline keyboard button. Data comes back in a callback query.
type Button struct {
	Text  string `json:"text"`
	Data  string `json:"callback_data"`
	Style string `json:"style,omitempty"` // success, primary or danger; none when empty
}

// SendWithButtons posts HTML text with rows of inline buttons. An answer
// goes where the message it answers is, see place.
func (t *Telegram) SendWithButtons(ctx context.Context, text string, replyTo int64, rows [][]Button) (int64, error) {
	return t.sendPlain(ctx, plain{text: text, replyTo: replyTo, thread: t.place(Message{}, replyTo), rows: rows})
}

// placeholderMax is how many characters Telegram takes for the words an
// empty reply field shows.
const placeholderMax = 64

// Ask posts HTML text that asks the person to write. Their app opens its
// reply field on that message, with the placeholder in it while it is
// empty: what they write next is a reply to it. Nothing here waits for
// that reply, and nothing is remembered of the question but the message.
func (t *Telegram) Ask(ctx context.Context, text string, replyTo int64, placeholder string) (int64, error) {
	return t.sendPlain(ctx, plain{
		text: text, replyTo: replyTo, thread: t.place(Message{}, replyTo),
		asks: true, placeholder: cut(placeholder, placeholderMax-len([]rune(ellipsis))),
	})
}

// plain is a message in HTML text.
type plain struct {
	text    string
	replyTo int64 // the message it answers; 0 for none
	thread  int64 // the topic it goes into; mainThread for none
	rows    [][]Button
	silent  bool // posted without a sound
	stays   bool // posted into its topic or not at all, see PostStart
	// asks opens the reply field of the person, with placeholder in it.
	// Such a message has no buttons: Telegram takes one or the other.
	asks        bool
	placeholder string
}

// markup returns what stands under the message, or nil.
func (p plain) markup() map[string]any {
	switch {
	case p.asks && p.placeholder != "":
		return map[string]any{"force_reply": true, "input_field_placeholder": p.placeholder}
	case p.asks:
		return map[string]any{"force_reply": true}
	case len(p.rows) > 0:
		return map[string]any{"inline_keyboard": p.rows}
	}
	return nil
}

// sendPlain posts a plain message and returns its id.
func (t *Telegram) sendPlain(ctx context.Context, p plain) (int64, error) {
	params := map[string]any{"chat_id": t.ChatID, "text": p.text, "parse_mode": "HTML", "link_preview_options": map[string]any{"is_disabled": true}}
	if p.replyTo != 0 {
		params["reply_parameters"] = map[string]any{"message_id": p.replyTo, "allow_sending_without_reply": true}
	}
	if markup := p.markup(); markup != nil {
		params["reply_markup"] = markup
	}
	if p.silent {
		params["disable_notification"] = true
	}
	var res posted
	thread, err := p.thread, error(nil)
	if p.stays {
		params[paramThread] = p.thread
		err = topicErr(t.send(ctx, methodSendMessage, params, nil, &res))
	} else {
		thread, err = t.deliver(ctx, methodSendMessage, params, nil, &res, p.thread)
	}
	if err != nil {
		return 0, err
	}
	t.chat.add(cmp.Or(res.Thread, thread), res.MessageID, "", 0)
	return res.MessageID, nil
}

// posted is what Telegram answers a message with. It names the topic the
// message is in, also where the bot named none and Telegram chose it: an
// answer goes where the message it answers is.
type posted struct {
	MessageID int64           `json:"message_id"`
	Thread    int64           `json:"message_thread_id"`
	Rich      json.RawMessage `json:"rich_message"`
}

// MinPromptLines is how many lines of a screen that shows a prompt are read
// at least, for a service that can answer it: enough for the question and
// all its choices.
const MinPromptLines = 30

// PromptLines is how many lines to read of a screen that shows a prompt, for
// a screen_lines setting. Zero means reading is off, and it stays off.
func PromptLines(configured int) int {
	if configured <= 0 {
		return 0
	}
	return max(configured, MinPromptLines)
}

// What a tap on Input and a tap on Read send back.
const (
	DataInput = "input"
	DataRead  = "read"
)

// DataStart begins what a tap on a start button sends back: the command to
// start follows it, as it stands in the config.
const DataStart = "start:"

// dataMax is how many bytes Telegram takes for what a button sends back.
const dataMax = 64

// MaxStart is how many bytes a command to start may have, to fit a button.
const MaxStart = dataMax - len(DataStart)

// readButton reads the screen of the agent again, as /read does.
func readButton() Button { return Button{Text: "📄 Read", Data: DataRead} }

// inputButton is the button that asks the person for text to send an agent.
func inputButton() Button { return Button{Text: "✏️ Input", Data: DataInput} }

// takesText is the buttons of a message about an agent that takes text, in
// one row: Input, which asks the person for the text to send it, and Read
// when the message shows a screen. Without a screen in the message, screens
// are not read here and Read could only say so.
func takesText(m Message) [][]Button {
	row := []Button{inputButton()}
	if m.Screen != "" {
		row = append(row, readButton())
	}
	return [][]Button{row}
}

// StartRows is the buttons that start a command in a shell, one in a row.
// What a tap sends back is the command itself, so that a button from before
// the config changed cannot start another command than it names.
func StartRows(commands []string) [][]Button {
	var rows [][]Button
	for _, command := range commands {
		rows = append(rows, []Button{{Text: "▶ " + command, Data: DataStart + command}})
	}
	return rows
}

// startMessage is what the message with the start buttons says, and
// startedMessage what the one says that tells of a start.
const (
	startMessage   = "No agent runs in this terminal. ▶ starts one in its shell, when the shell is at its prompt."
	startedMessage = "▶ <code>%s</code> was typed into the shell of <b>%s</b>.\nOnce the agent is up, ✏️ Input gives it its first task. 📄 Read shows the terminal."
)

// PostStart posts the message with the start buttons into a topic, without
// a sound, and returns its id. It is for the topic of a terminal in which
// no agent runs: there it is the way to start one. Like every message of
// the bot it counts as the last one of its topic.
//
// Its buttons find their terminal by the topic, so it is posted there or
// not at all: a topic that is gone is ErrNoTopic.
func (t *Telegram) PostStart(ctx context.Context, thread int64) (int64, error) {
	switch {
	case len(t.Start) == 0:
		return 0, errors.New("telegram: no commands to start (start in the config)")
	case thread == mainThread:
		return 0, errors.New("telegram: the message with the start buttons belongs in a topic")
	}
	rows := append(StartRows(t.Start), []Button{readButton()})
	return t.sendPlain(ctx, plain{text: startMessage, thread: thread, rows: rows, silent: true, stays: true})
}

// Started posts, into a topic, that a command was typed into the shell of
// its terminal, and returns the id of that message.
//
// Its buttons are those of a message about an agent that takes text. The
// agent that comes up has told nothing yet, so there is no message to
// answer it by: Input under this one is where its first task goes.
func (t *Telegram) Started(ctx context.Context, thread int64, command, where string) (int64, error) {
	text := fmt.Sprintf(startedMessage, html.EscapeString(command), html.EscapeString(where))
	return t.sendPlain(ctx, plain{text: text, thread: thread, rows: [][]Button{{inputButton(), readButton()}}})
}

// Starts reports whether a start button may act on the terminal at address:
// there is something to start, and replies act there.
func (t *Telegram) Starts(address string) bool {
	return len(t.Start) > 0 && t.Answers(address)
}

// DeleteMessage deletes a message of the chat.
func (t *Telegram) DeleteMessage(ctx context.Context, messageID int64) error {
	return t.Call(ctx, "deleteMessage", map[string]any{"chat_id": t.ChatID, "message_id": messageID}, nil)
}

// terminalRows is the buttons under the screen of a terminal in which no
// agent runs: one for each command that may be started there, and Read,
// which shows the screen again. Nothing else is typed into such a terminal,
// so there is no Input. Starting is acting, and has its buttons only where
// replies act. Looking is not, so Read is there also where they are off.
func terminalRows(m Message, answers bool) [][]Button {
	var rows [][]Button
	if answers {
		rows = StartRows(m.Start)
	}
	if m.Screen != "" {
		rows = append(rows, []Button{readButton()})
	}
	return rows
}

// terminalHint is the line under the screen of a terminal in which no agent
// runs.
func terminalHint(m Message, answers bool) string {
	if answers && len(m.Start) > 0 {
		return hintStart
	}
	return hintTerminal
}

// rowsOf returns the buttons of a notification, when a reply may act on its
// agent: the choices of a prompt, and Input under every other message.
//
// A prompt has no Input. Text that is typed into a prompt with choices may
// press one of them, so there it stays a command, /type.
func rowsOf(m Message, answers bool) [][]Button {
	switch {
	case m.Event == EventTerminal:
		return terminalRows(m, answers)
	case !answers || m.Event == "test":
		return nil
	case m.Event == "blocked":
		return Buttons(m)
	}
	return takesText(m)
}

// Buttons for a blocked agent: one per numbered option read from its screen,
// then Esc, and Read when the message shows a screen. A tap presses that key.
//
// A choice that could not be read gets no button: a person must see what a
// key means before pressing it.
func Buttons(m Message) [][]Button {
	var rows [][]Button
	yes := false
	p := ReadPrompt(m.Screen)
	for _, o := range p.Options {
		colour := style(o, yes)
		yes = yes || colour == styleYes
		data := "key:" + o.Key
		if p.Arrows {
			data = o.Key
		}
		rows = append(rows, []Button{{Text: truncate(o.Label, 40), Data: data, Style: colour}})
	}
	last := []Button{{Text: "⎋ Esc", Data: "key:esc"}}
	if m.Screen != "" {
		last = append(last, readButton())
	}
	return append(rows, last)
}

// Option is one numbered choice an agent offers, such as "1. Yes".
type Option struct {
	Key   string // the digit to press
	Label string // "1 · Yes"
}

// Prompt is what a screen asks, as far as it can be read: the numbered
// choices at its bottom and the lines right above them, where the question
// is.
type Prompt struct {
	Options []Option
	Above   []string // the lines above the choices, nearest first, without frames
	// Arrows says that the choices have no numbers: the arrow keys move a
	// cursor onto one, and Enter takes the one it is on. The key of such a
	// choice is DataPick and its place, never a digit.
	Arrows bool
	// Cursor is the place of the choice the cursor is on, from 0, in a menu
	// without numbers.
	Cursor int
}

// DataPick starts the data of a button for a choice without a number,
// followed by its place, from 1: "pick:2".
const DataPick = "pick:"

// Same reports whether two screens ask the same thing: the same choices under
// the same lines. "1. Yes" reads the same under any question, so the choices
// alone do not tell. A screen without choices is the same as nothing. Where
// the cursor of a menu without numbers is does not count: it moves while one
// of its choices is picked.
func (p Prompt) Same(q Prompt) bool {
	return len(p.Options) > 0 && p.Arrows == q.Arrows && slices.Equal(p.Options, q.Options) && slices.Equal(p.Above, q.Above)
}

const (
	// maxBelow is how many lines of text may follow a menu: a wrapped last
	// choice and a line of key hints. With more, the numbered list is
	// something the agent wrote earlier and not what it asks now.
	maxBelow = 3
	// aboveLines is how many lines above the choices are kept as the question.
	aboveLines = 6
)

// optionLine matches one choice: an optional cursor, a digit, the label.
var optionLine = regexp.MustCompile(`^[\s│|]*(?:([❯›>▶→*])\s*)?([1-9])[.)]\s+(.+?)[\s│|]*$`)

// bare returns a line without its frame and spacing. It is empty for a line
// that only draws a frame.
func bare(line string) string {
	return strings.TrimFunc(line, func(r rune) bool {
		return unicode.IsSpace(r) || r >= 0x2500 && r <= 0x257F || strings.ContainsRune("|+-=_", r)
	})
}

// lastList finds the last run of lines numbered 1, 2, 3... in order, at most
// 9. It returns the choices, the index of the first and the last of their
// lines, and whether one of them carries a cursor.
func lastList(lines []string) (opts []Option, first, last int, cursor bool) {
	for i, line := range lines {
		m := optionLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n := m[2]
		switch {
		case n == "1":
			opts, first, cursor = nil, i, false // a new list starts; keep only the last one
		case len(opts) == 0 || n != string(rune('1'+len(opts))):
			continue // not the next number of the current list
		}
		opts = append(opts, Option{Key: n, Label: n + " · " + strings.TrimSpace(m[3])})
		last, cursor = i, cursor || m[1] != ""
	}
	return opts, first, last, cursor
}

// ReadPrompt reads what a screen asks. A numbered list is a menu only when
// it is the last thing on the screen: nothing but a frame may follow it, or,
// when a cursor marks one of its lines, a few lines of hints. A list further
// up is the agent's own text, and its numbers are not choices.
//
// A screen without such a list may end in a menu without numbers, see
// arrowMenu.
func ReadPrompt(screen string) Prompt {
	lines := strings.Split(screen, "\n")
	if p := numberedMenu(lines); len(p.Options) > 0 {
		return p
	}
	return arrowMenu(lines)
}

// numberedMenu reads the numbered menu at the end of a screen, see ReadPrompt.
func numberedMenu(lines []string) Prompt {
	opts, first, last, cursor := lastList(lines)
	if len(opts) == 0 {
		return Prompt{}
	}
	below := 0
	for _, line := range lines[last+1:] {
		if bare(line) != "" {
			below++
		}
	}
	if below > maxBelow || below > 0 && !cursor {
		return Prompt{}
	}
	return Prompt{Options: opts, Above: linesAbove(lines, first)}
}

// linesAbove returns the lines of text above line first, nearest first, at
// most aboveLines of them, without frames.
func linesAbove(lines []string, first int) []string {
	var above []string
	for i := first - 1; i >= 0 && len(above) < aboveLines; i-- {
		if b := bare(lines[i]); b != "" {
			above = append(above, b)
		}
	}
	return above
}

// Options finds the numbered choices a screen offers, see ReadPrompt.
func Options(screen string) []Option { return ReadPrompt(screen).Options }

// Send sends a notification, see Post. A finished turn is written into the
// agent's last message when nothing came after it, see finish. Only a rich
// message is one that can be written into.
func (t *Telegram) Send(ctx context.Context, m Message) (Sent, error) {
	if m.Event == "done" {
		if sent, told, err := t.finish(ctx, m); told {
			return sent, err
		}
	}
	return t.Post(ctx, m, 0)
}

// postPlain sends a notification in the plain layout: HTML text with the
// screen as it is. A finished turn arrives without a sound.
func (t *Telegram) postPlain(ctx context.Context, m Message, answers bool, replyTo int64) (Sent, error) {
	rows := rowsOf(m, answers)
	text := t.Text(m, answers)
	if t.ReplyHint && !answers && m.Event != "test" && m.Event != EventTerminal {
		// Without this line, a message with no buttons looks like a bug.
		text += "\n<i>" + html.EscapeString(RepliesOff(m.Address)) + "</i>"
	}
	id, err := t.sendPlain(ctx, plain{text: text, replyTo: replyTo, thread: t.place(m, replyTo), rows: rows, silent: m.Event == "done"})
	if err != nil {
		return Sent{}, err
	}
	return Sent{ID: strconv.FormatInt(id, 10)}, nil
}

// Discord posts to a channel webhook.
type Discord struct{ URL string }

func (d *Discord) Name() string { return "discord" }

func (d *Discord) Send(ctx context.Context, m Message) (Sent, error) {
	var b strings.Builder
	b.WriteString("**" + m.Headline() + "**")
	if det := m.Detail(); det != "" {
		b.WriteString("\n" + truncate(det, 300))
	}
	if m.Screen != "" {
		b.WriteString("\n```\n" + fence(keepTail(m.Screen, 1500)) + "\n```")
	}
	body := map[string]any{"content": truncate(b.String(), 2000), "username": "herdr", "allowed_mentions": map[string]any{"parse": []string{}}}
	_, err := post(ctx, d.URL, jsonBody(body), nil)
	return Sent{}, err
}

// Slack posts to an incoming webhook.
type Slack struct{ URL string }

func (s *Slack) Name() string { return "slack" }

func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func (s *Slack) Send(ctx context.Context, m Message) (Sent, error) {
	text := "*" + slackEscape(m.Headline()) + "*"
	if det := m.Detail(); det != "" {
		text += "\n" + slackEscape(truncate(det, 300))
	}
	if m.Screen != "" {
		text += "\n```" + slackEscape(fence(keepTail(m.Screen, 2500))) + "```"
	}
	_, err := post(ctx, s.URL, jsonBody(map[string]any{"text": text}), nil)
	return Sent{}, err
}

// Ntfy publishes to an ntfy topic.
type Ntfy struct {
	Server string // https://ntfy.sh unless set
	Topic  string
	Token  string // access token for protected topics
}

func (n *Ntfy) Name() string { return "ntfy" }

func (n *Ntfy) Send(ctx context.Context, m Message) (Sent, error) {
	server := n.Server
	if server == "" {
		server = "https://ntfy.sh"
	}
	body := m.Detail()
	if m.Screen != "" {
		if body != "" {
			body += "\n\n"
		}
		body += keepTail(m.Screen, 2000)
	}
	if body == "" {
		body = m.Headline()
	}
	h := http.Header{}
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Title", m.Headline())
	switch m.Event {
	case "blocked":
		h.Set("Priority", "high")
	case "error":
		h.Set("Priority", "high")
	}
	if n.Token != "" {
		h.Set("Authorization", "Bearer "+n.Token)
	}
	_, err := post(ctx, strings.TrimRight(server, "/")+"/"+n.Topic, []byte(body), h)
	return Sent{}, err
}

// Bark pushes to an iPhone through a Bark server.
type Bark struct {
	Server    string // https://api.day.app unless set
	DeviceKey string
}

func (b *Bark) Name() string { return "bark" }

func (b *Bark) Send(ctx context.Context, m Message) (Sent, error) {
	server := b.Server
	if server == "" {
		server = "https://api.day.app"
	}
	body := m.Detail()
	if m.Screen != "" {
		if body != "" {
			body += "\n"
		}
		body += keepTail(m.Screen, 1000)
	}
	level := "active"
	if m.Event == "blocked" || m.Event == "error" {
		level = "timeSensitive"
	}
	params := map[string]any{"device_key": b.DeviceKey, "title": m.Headline(), "body": body, "group": "herdr", "level": level}
	_, err := post(ctx, strings.TrimRight(server, "/")+"/push", jsonBody(params), nil)
	return Sent{}, err
}

// Webhook posts the message as JSON to any URL, signed when a secret is set.
type Webhook struct {
	URL     string
	Headers map[string]string
	Secret  string // HMAC-SHA256 key; the hex digest goes in X-Herdr-Push-Signature
}

func (w *Webhook) Name() string { return "webhook" }

func (w *Webhook) Send(ctx context.Context, m Message) (Sent, error) {
	payload := map[string]any{"headline": m.Headline(), "detail": m.Detail()}
	raw, _ := json.Marshal(m)
	_ = json.Unmarshal(raw, &payload)
	body := jsonBody(payload)
	h := http.Header{}
	for k, v := range w.Headers {
		h.Set(k, v)
	}
	if w.Secret != "" {
		mac := hmac.New(sha256.New, []byte(w.Secret))
		mac.Write(body)
		h.Set("X-Herdr-Push-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	_, err := post(ctx, w.URL, body, h)
	return Sent{}, err
}
