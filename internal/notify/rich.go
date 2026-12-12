package notify

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/moldabekov/herdr-push/internal/picture"
	"github.com/moldabekov/herdr-push/internal/screen"
)

// The rich layout: a notification laid out for reading on a phone, in
// Telegram's rich message format. What the agent said is text, what it wants
// to run is code, the screen itself is a picture behind "Full screen".
//
// Everything that comes from a screen, an agent or herdr is escaped. The
// choices and their buttons come from ReadPrompt and Buttons, as in the
// plain layout: a reader of screens adds what to show, never what to press.

// Fuller is a Notifier that shows more of a screen than screen_lines says.
// The watcher hands it the whole screen in Message.Full.
type Fuller interface{ Full() bool }

// FullLines is how many lines the whole screen is read with.
const FullLines = 120

// Full reports whether the bot lays its messages out richly, and so wants
// the whole screen.
func (t *Telegram) Full() bool { return !t.Plain && !t.plainOnly.Load() }

const (
	photoID   = "screen"      // names the picture inside a rich message
	photoFile = "screen_file" // the form field the picture is sent in
	summary   = "Full screen"
	ellipsis  = "…"

	maxDetail = 300  // characters of herdr's own line, of a question, of a note
	maxSaid   = 1500 // characters of what the agent said
	maxBody   = 1200 // characters of a command or a diff
)

// Layout is one notification in Telegram's rich format.
type Layout struct {
	Heading string // "<h3>…</h3>"
	Body    string // everything under the heading
	Rows    [][]Button
	Photo   []byte // the picture of the screen; nil without one
	Silent  bool   // sent without a sound

	picture string // the part of Body that shows the picture
	footer  string // the end of Body, which says how to answer
	agent   string // the agent it tells about
	rev     uint64 // the status of that agent it tells, see Message.Rev
	thread  int64  // the topic it goes into; mainThread for none
}

// Heading returns text as the heading of a rich message.
func Heading(text string) string { return "<h3>" + html.EscapeString(text) + "</h3>" }

func (t *Telegram) logf(format string, args ...any) {
	if t.Logf != nil {
		t.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// Layout lays a notification out. answers says whether a reply to it may act
// on the agent. It never fails: a picture that cannot be drawn is left out.
func (t *Telegram) Layout(m Message, answers bool) Layout {
	asks := m.Event == "blocked"
	var p Prompt
	if asks {
		p = ReadPrompt(m.Screen)
	}
	var v screen.View
	if m.Full != "" {
		v = screen.Read(m.App, m.Full, asks)
	}
	l := Layout{Heading: Heading(m.Headline()), Silent: m.Event == "done", agent: agentOf(m), rev: m.Rev}
	question := richQuestion(m, p, asks)
	// A message that shows what is asked need not repeat herdr's line about it.
	shown := asks && v.Known && (v.Body != "" || question != "")
	l.picture, l.Photo = t.richPicture(v, !v.Known || asks && len(p.Options) == 0)
	l.footer = t.richFooter(m, answers)
	l.Body = richDetail(m, shown) + richSaid(v) + richBody(v) + l.picture + question + l.footer
	l.Rows = rowsOf(m, answers)
	return l
}

func paragraph(text string) string { return "<p>" + text + "</p>" }

// cut returns the first n characters of s, and a mark when there are more.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + ellipsis
	}
	return s
}

// richDetail is herdr's own line: what the agent works on and its message.
func richDetail(m Message, shown bool) string {
	detail := m.Detail()
	if shown {
		detail = m.Title
	}
	if detail == "" {
		return ""
	}
	return paragraph(html.EscapeString(cut(detail, maxDetail)))
}

// richSaid is what the agent wrote last, as far as it fits: its end.
func richSaid(v screen.View) string {
	if !v.Known {
		return ""
	}
	var b strings.Builder
	blocks, whole := lastBlocks(v.Said, maxSaid)
	if !whole {
		b.WriteString(paragraph(ellipsis))
	}
	for _, block := range blocks {
		lines := make([]string, len(block.Lines))
		for i, line := range block.Lines {
			lines[i] = html.EscapeString(line)
		}
		if block.List {
			b.WriteString("<ul><li>" + strings.Join(lines, "</li><li>") + "</li></ul>")
			continue
		}
		b.WriteString(paragraph(strings.Join(lines, "<br/>")))
	}
	return b.String()
}

func size(b screen.Block) int {
	n := 0
	for _, line := range b.Lines {
		n += len([]rune(line))
	}
	return n
}

// lastBlocks returns the last blocks that hold at most limit characters, and
// whether those are all. A last block that is longer by itself is cut at its
// start, and marked there.
func lastBlocks(blocks []screen.Block, limit int) (kept []screen.Block, whole bool) {
	total := 0
	for i := len(blocks) - 1; i >= 0; i-- {
		total += size(blocks[i])
		if total <= limit {
			continue
		}
		if i == len(blocks)-1 {
			return []screen.Block{lastLines(blocks[i], limit)}, true // it carries its own mark
		}
		return blocks[i+1:], false
	}
	return blocks, true
}

// lastLines returns a block with only its last lines, limit characters at
// most, marked at the start.
func lastLines(b screen.Block, limit int) screen.Block {
	out := screen.Block{List: b.List}
	for i := len(b.Lines) - 1; i >= 0 && limit > 0; i-- {
		line := []rune(b.Lines[i])
		if len(line) > limit {
			line = line[len(line)-limit:]
		}
		limit -= len(line)
		out.Lines = append([]string{string(line)}, out.Lines...)
	}
	if len(out.Lines) > 0 {
		out.Lines[0] = ellipsis + out.Lines[0]
	}
	return out
}

// richBody is what a dialog is about: the command it would run, the change
// it would make.
func richBody(v screen.View) string {
	if !v.Known || v.Body == "" {
		return ""
	}
	body := html.EscapeString(cut(v.Body, maxBody))
	if v.Lang != "" {
		return `<pre><code class="language-` + html.EscapeString(v.Lang) + `">` + body + "</code></pre>"
	}
	return "<pre>" + body + "</pre>"
}

// richPicture draws the screen and returns the block that shows it, folded
// unless open. Without a screen, or when it cannot be drawn, there is none.
func (t *Telegram) richPicture(v screen.View, open bool) (block string, photo []byte) {
	if v.Rest == "" {
		return "", nil
	}
	draw := t.draw
	if draw == nil {
		draw = picture.PNG
	}
	photo, err := draw(v.Rest)
	if err != nil {
		t.logf("telegram: the screen could not be drawn, so the message goes without its picture: %v", err)
		return "", nil
	}
	if photo == nil {
		return "", nil
	}
	tag := "<details>"
	if open {
		tag = "<details open>"
	}
	return tag + "<summary>" + summary + `</summary><img src="tg://photo?id=` + photoID + `"/></details>`, photo
}

// richQuestion is what a prompt asks, and what its choices mean where the
// screen says so.
func richQuestion(m Message, p Prompt, asks bool) string {
	if !asks {
		return ""
	}
	var b strings.Builder
	if q := p.Question(); q != "" {
		b.WriteString(paragraph("<b>" + html.EscapeString(cut(q, maxDetail)) + "</b>"))
	}
	notes := Notes(m.Screen)
	var items []string
	for _, o := range p.Options {
		if note := notes[o.Key]; note != "" {
			items = append(items, "<li><b>"+html.EscapeString(o.Label)+"</b> "+html.EscapeString(cut(note, maxDetail))+"</li>")
		}
	}
	if len(items) > 0 {
		b.WriteString("<ul>" + strings.Join(items, "") + "</ul>")
	}
	return b.String()
}

// richFooter says how to answer, or why that is off.
func (t *Telegram) richFooter(m Message, answers bool) string {
	hint := ""
	switch {
	case m.Event == "test":
	case m.Event == EventTerminal:
		hint = terminalHint(m, answers)
	case answers && m.Event == "blocked":
		hint = promptHint(m)
	case answers:
		hint = hintOther
	case t.ReplyHint:
		hint = RepliesOff(m.Address)
	}
	if hint == "" {
		return ""
	}
	return "<footer>" + html.EscapeString(hint) + "</footer>"
}

// media names the picture of a rich message: a file sent along
// (attach://name) or one Telegram already holds (its file id).
func media(source string) []any {
	return []any{map[string]any{"id": photoID, "media": map[string]any{"type": "photo", "media": source}}}
}

// request returns a layout as the Bot API takes a rich message, and the
// picture that goes with it.
func (l Layout) request() (map[string]any, []File) {
	rich := map[string]any{"html": l.Heading + l.Body, "skip_entity_detection": true}
	if l.Photo == nil {
		return rich, nil
	}
	rich["media"] = media("attach://" + photoFile)
	return rich, []File{{Name: photoFile, Data: l.Photo}}
}

// kept returns what is kept of a message that shows a layout, given the
// rich message Telegram answered with.
//
// It is what an edit shows once the message was answered or is no longer
// asked: how to answer has no place there.
func (l Layout) kept(id int64, answer json.RawMessage) Sent {
	sent := Sent{ID: strconv.FormatInt(id, 10), Body: strings.TrimSuffix(l.Body, l.footer), Photo: largestPhoto(answer)}
	if sent.Photo == "" {
		// An edit must name the picture again. Without its file id it
		// cannot, so the body that is kept for an edit shows none.
		sent.Body = strings.Replace(sent.Body, l.picture, "", 1)
	}
	return sent
}

// SendRich posts a rich message, optionally as a reply. What it returns
// holds what a later edit of the message needs.
func (t *Telegram) SendRich(ctx context.Context, l Layout, replyTo int64) (Sent, error) {
	rich, files := l.request()
	params := map[string]any{"chat_id": t.ChatID, "rich_message": rich}
	if replyTo != 0 {
		params["reply_parameters"] = map[string]any{"message_id": replyTo, "allow_sending_without_reply": true}
	}
	if len(l.Rows) > 0 {
		params["reply_markup"] = map[string]any{"inline_keyboard": l.Rows}
	}
	if l.Silent {
		params["disable_notification"] = true
	}
	var res posted
	thread, err := t.deliver(ctx, methodSendRich, params, files, &res, l.thread)
	if err != nil {
		return Sent{}, err
	}
	t.chat.add(cmp.Or(res.Thread, thread), res.MessageID, l.agent, l.rev)
	return l.kept(res.MessageID, res.Rich), nil
}

// largestPhoto finds the picture in the rich message Telegram sent back and
// returns the file id of its largest size, or "" when there is none.
func largestPhoto(rich json.RawMessage) string {
	var doc any
	if len(rich) == 0 || json.Unmarshal(rich, &doc) != nil {
		return ""
	}
	id, _ := largest(doc)
	return id
}

func largest(node any) (id string, area float64) {
	switch n := node.(type) {
	case []any:
		for _, child := range n {
			if cid, carea := largest(child); carea > area {
				id, area = cid, carea
			}
		}
	case map[string]any:
		if fid, ok := n["file_id"].(string); ok {
			w, _ := n["width"].(float64)
			h, _ := n["height"].(float64)
			return fid, max(w*h, 1)
		}
		for _, child := range n {
			if cid, carea := largest(child); carea > area {
				id, area = cid, carea
			}
		}
	}
	return id, area
}

// EditRich gives a rich message a new heading and keeps the rest of it.
func (t *Telegram) EditRich(ctx context.Context, messageID int64, heading string, s Sent) error {
	if s.Body == "" {
		return errors.New("telegram editMessageText: not a rich message")
	}
	t.edits.Lock()
	defer t.edits.Unlock()
	if t.chat.wasRewritten(messageID) {
		return ErrRewritten
	}
	rich := map[string]any{"html": heading + s.Body, "skip_entity_detection": true}
	if s.Photo != "" {
		rich["media"] = media(s.Photo)
	}
	return t.Call(ctx, methodEditText, map[string]any{"chat_id": t.ChatID, "message_id": messageID, "rich_message": rich}, nil)
}

// Post sends a notification, optionally as a reply: laid out richly, and
// plain when Telegram refuses that.
//
// Only a refusal leads to the plain message. After a timeout, or a refusal
// for sending too much, the rich one may still arrive, and a plain one on
// top would show a prompt twice.
func (t *Telegram) Post(ctx context.Context, m Message, replyTo int64) (Sent, error) {
	answers := t.Answers(m.Address)
	if m.Event != "test" && t.Full() {
		l := t.Layout(m, answers)
		l.thread = t.place(m, replyTo)
		sent, err := t.SendRich(ctx, l, replyTo)
		var refusal *Rejected
		if !errors.As(err, &refusal) {
			return sent, err
		}
		if refusal.Code == http.StatusNotFound {
			t.plainOnly.Store(true) // this Bot API has no rich messages
		}
		t.logf("telegram: the rich message was refused, sending it plain: %v", err)
	}
	return t.postPlain(ctx, m, answers, replyTo)
}
