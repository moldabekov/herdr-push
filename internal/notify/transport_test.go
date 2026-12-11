package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testToken = "123456:secret-token"

// answering returns a bot whose Bot API answers every call with status and
// body.
func answering(t *testing.T, status int, body string) *Telegram {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return &Telegram{Token: testToken, ChatID: "42", API: s.URL}
}

func TestARequestTelegramRefusesForWhatItHoldsIsARejection(t *testing.T) {
	const refusal = `{"ok":false,"error_code":400,"description":"Bad Request: RICH_MESSAGE_PHOTO_INVALID"}`
	for _, status := range []int{http.StatusBadRequest, http.StatusOK} {
		err := answering(t, status, refusal).Call(context.Background(), "sendRichMessage", map[string]any{}, nil)
		var rej *Rejected
		if !errors.As(err, &rej) {
			t.Fatalf("HTTP %d: got %v, want a rejection", status, err)
		}
		if rej.Code != 400 || rej.Description != "Bad Request: RICH_MESSAGE_PHOTO_INVALID" || rej.Method != "sendRichMessage" {
			t.Errorf("HTTP %d: rejection %+v", status, rej)
		}
		if got, want := err.Error(), "telegram sendRichMessage: Bad Request: RICH_MESSAGE_PHOTO_INVALID"; got != want {
			t.Errorf("HTTP %d: error %q, want %q", status, got, want)
		}
	}
}

func TestAMethodTelegramDoesNotKnowIsARejectionWithItsCode(t *testing.T) {
	err := answering(t, http.StatusNotFound, `{"ok":false,"error_code":404,"description":"Not Found: method not found"}`).
		Call(context.Background(), "sendRichMessage", map[string]any{}, nil)
	var rej *Rejected
	if !errors.As(err, &rej) || rej.Code != http.StatusNotFound {
		t.Errorf("got %v, want a rejection with code 404", err)
	}
}

func TestOnlyAnAnswerThatRefusesIsARejection(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"sending too much", http.StatusTooManyRequests, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 5","parameters":{"retry_after":5}}`},
		{"a failure of Telegram's own", http.StatusBadGateway, `{"ok":false,"error_code":502,"description":"Bad Gateway"}`},
		{"an answer that is no JSON", http.StatusBadRequest, `<html>nope</html>`},
	}
	for _, c := range cases {
		err := answering(t, c.status, c.body).Call(context.Background(), "sendRichMessage", map[string]any{}, nil)
		var rej *Rejected
		if err == nil || errors.As(err, &rej) {
			t.Errorf("%s: got %v, want an error that is no rejection", c.name, err)
		}
	}
}

func TestATimeoutIsNotARejection(t *testing.T) {
	gate := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-gate }))
	defer s.Close()
	defer close(gate)
	bot := &Telegram{Token: testToken, ChatID: "42", API: s.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := bot.CallFiles(ctx, "sendRichMessage", map[string]any{"chat_id": "42"}, []File{{Name: "f", Data: []byte("x")}}, nil)
	var rej *Rejected
	if err == nil || errors.As(err, &rej) {
		t.Fatalf("got %v, want an error that is no rejection", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("the error shows the token: %v", err)
	}
}

func TestFilesGoAsFormDataWithTheOtherValuesAsJSON(t *testing.T) {
	var form map[string]string
	var file, fileType, path string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("the request is not form data: %v", err)
			return
		}
		form = map[string]string{}
		for k, v := range r.MultipartForm.Value {
			form[k] = v[0]
		}
		if hs := r.MultipartForm.File["screen_file"]; len(hs) == 1 {
			f, _ := hs[0].Open()
			data, _ := io.ReadAll(f)
			file, fileType = string(data), hs[0].Header.Get("Content-Type")
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":7}}`)
	}))
	defer s.Close()
	bot := &Telegram{Token: testToken, ChatID: "42", API: s.URL}
	png := "\x89PNG\r\n\x1a\n rest of the picture"
	params := map[string]any{
		"chat_id":              "42",
		"disable_notification": true,
		"rich_message":         map[string]any{"html": "<p>a & b</p>", "media": []any{map[string]any{"id": "screen"}}},
	}
	var res struct {
		MessageID int64 `json:"message_id"`
	}
	if err := bot.CallFiles(context.Background(), "sendRichMessage", params, []File{{Name: "screen_file", Data: []byte(png)}}, &res); err != nil {
		t.Fatal(err)
	}
	if res.MessageID != 7 || !strings.HasSuffix(path, "/bot"+testToken+"/sendRichMessage") {
		t.Errorf("message id %d from %s", res.MessageID, path)
	}
	if form["chat_id"] != "42" || form["disable_notification"] != "true" {
		t.Errorf("plain values must go as they are: %q", form)
	}
	var rich struct {
		HTML string `json:"html"`
	}
	if err := json.Unmarshal([]byte(form["rich_message"]), &rich); err != nil || rich.HTML != "<p>a & b</p>" {
		t.Errorf("rich_message must go as JSON, got %q (%v)", form["rich_message"], err)
	}
	if file != png || fileType != "image/png" {
		t.Errorf("the file arrived as %q of type %q", file, fileType)
	}
}

func TestWithoutFilesACallGoesAsJSON(t *testing.T) {
	var contentType string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		_, _ = fmt.Fprint(w, `{"ok":true,"result":true}`)
	}))
	defer s.Close()
	bot := &Telegram{Token: testToken, ChatID: "42", API: s.URL}
	if err := bot.CallFiles(context.Background(), "editMessageText", map[string]any{"chat_id": "42"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if contentType != "application/json" {
		t.Errorf("content type %q, want JSON", contentType)
	}
}

// Every method that posts a message counts against what Telegram allows, so
// every one waits after a refusal, not only sendMessage.
func TestARichMessageWaitsItsTurnToo(t *testing.T) {
	b := &busyBot{trip: 3}
	bot := busy(t, b)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var res struct {
		MessageID int64 `json:"message_id"`
	}
	if err := bot.send(ctx, "sendRichMessage", map[string]any{"chat_id": "42"}, nil, &res); err != nil {
		t.Fatalf("a refused rich message was not sent after the wait: %v", err)
	}
	if sends, early := b.count(); sends != 2 || early != 0 || res.MessageID == 0 {
		t.Errorf("the bot saw %d sends, %d of them early; message id %d", sends, early, res.MessageID)
	}
	if got := b.clock.waits(); len(got) != 1 || got[0] != 3*time.Second {
		t.Errorf("waited %v, want once for 3s", got)
	}
	if err := bot.Call(ctx, "editMessageText", map[string]any{}, nil); err != nil {
		t.Errorf("an edit must not wait: %v", err)
	}
}

func TestARefusedRichMessageNamesItsMethod(t *testing.T) {
	b := &busyBot{always: 600}
	bot := busy(t, b)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	err := bot.send(ctx, "sendRichMessage", map[string]any{}, nil, nil)
	var refusal *RateLimited
	if !errors.As(err, &refusal) || refusal.Method != "sendRichMessage" {
		t.Errorf("got %v, want a refusal that names sendRichMessage", err)
	}
}

// A message can be lost on the way to Telegram before any of it was sent:
// no connection, or a connection that never got as far as carrying it.
// Nothing arrived then, so the same message may go out again, and the
// error says so.
func TestARequestThatNeverLeftSaysSo(t *testing.T) {
	// A port nobody listens on.
	err := (&Telegram{Token: testToken, ChatID: "1", API: "http://127.0.0.1:1"}).Call(context.Background(), "sendMessage", map[string]any{}, nil)
	var unsent *NotSent
	if !errors.As(err, &unsent) {
		t.Errorf("no connection: %v is not reported as a request that never left", err)
	}
	if err != nil && strings.Contains(err.Error(), testToken) {
		t.Errorf("the error shows the token: %v", err)
	}
	// A server that accepts the connection and never answers the handshake,
	// as a route that loses packets does.
	silent, lerr := net.Listen("tcp", "127.0.0.1:0")
	if lerr != nil {
		t.Fatal(lerr)
	}
	defer func() { _ = silent.Close() }()
	go func() {
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	err = (&Telegram{Token: testToken, ChatID: "1", API: "https://" + silent.Addr().String()}).Call(ctx, "sendMessage", map[string]any{}, nil)
	if !errors.As(err, &unsent) {
		t.Errorf("a handshake that never ends: %v is not reported as a request that never left", err)
	}
}

// Once a request is on its way nobody knows whether it arrived. Sending it
// again could show a prompt twice.
func TestARequestThatLeftIsNotSaidToBeUnsent(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done() // it arrived, and no answer comes
	}))
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	err := (&Telegram{Token: testToken, ChatID: "1", API: s.URL}).Call(ctx, "sendMessage", map[string]any{"text": "x"}, nil)
	var unsent *NotSent
	if err == nil || errors.As(err, &unsent) {
		t.Errorf("got %v; a request that left must fail without saying it never left", err)
	}
}

// Telegram answers with a status of 500 and up when its own servers fail.
// The error says so in a type, whatever the body is: a gateway in front of
// the Bot API answers with a page of its own.
func TestAFailureOfTelegramsOwnIsUnavailable(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
	}{
		{http.StatusInternalServerError, `{"ok":false,"error_code":500,"description":"Internal Server Error"}`},
		{http.StatusBadGateway, `{"ok":false,"error_code":502,"description":"Bad Gateway"}`},
		{http.StatusBadGateway, `<html><body><h1>502 Bad Gateway</h1></body></html>`},
		{http.StatusServiceUnavailable, ``},
		{http.StatusGatewayTimeout, `<html>504 Gateway Time-out</html>`},
	} {
		err := answering(t, c.status, c.body).Call(context.Background(), "sendRichMessage", map[string]any{}, nil)
		var down *Unavailable
		if !errors.As(err, &down) || down.Status != c.status || down.Method != "sendRichMessage" {
			t.Errorf("%d %q: got %v, want Unavailable with that status and method", c.status, c.body, err)
			continue
		}
		// The log reads as it did before the error had a type.
		if want := fmt.Sprintf("telegram sendRichMessage: HTTP %d: %s", c.status, c.body); err.Error() != want {
			t.Errorf("%d: the error reads %q, want %q", c.status, err, want)
		}
		if strings.Contains(err.Error(), testToken) {
			t.Errorf("the error shows the token: %v", err)
		}
	}
}

// Every other answer tells something about the request itself, or nothing
// at all. None of them is a failure of Telegram's servers.
func TestAnAnswerBelow500IsNotUnavailable(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
	}{
		{http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message thread not found"}`},
		{http.StatusBadRequest, `<html>nope</html>`},
		{http.StatusNotFound, `{"ok":false,"error_code":404,"description":"Not Found"}`},
		{http.StatusTooManyRequests, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 5","parameters":{"retry_after":5}}`},
		{http.StatusOK, `{"ok":false,"error_code":400,"description":"Bad Request"}`},
		{http.StatusOK, `not json`},
	} {
		err := answering(t, c.status, c.body).Call(context.Background(), "sendRichMessage", map[string]any{}, nil)
		var down *Unavailable
		if err == nil || errors.As(err, &down) {
			t.Errorf("%d %q: got %v, want an error that is not Unavailable", c.status, c.body, err)
		}
	}
}

// The type is Telegram's. What a 502 of another service means for a message
// sent twice is not known here, so it stays an error like any other.
func TestAFailureOfAnotherServiceIsNotUnavailable(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer s.Close()
	for _, n := range []Notifier{&Webhook{URL: s.URL}, &Discord{URL: s.URL}, &Slack{URL: s.URL}, &Ntfy{Server: s.URL, Topic: "t"}} {
		_, err := n.Send(context.Background(), blocked)
		var down *Unavailable
		if err == nil || errors.As(err, &down) {
			t.Errorf("%s: got %v, want an error that is not Unavailable", n.Name(), err)
		}
		if err != nil && !strings.Contains(err.Error(), "HTTP 502") {
			t.Errorf("%s: the error reads %q, want it to name the status", n.Name(), err)
		}
	}
}

// hangsUp is a Bot API that takes a request whole and ends the connection
// without a word: what a person sees of a link that carries requests and
// loses the answers.
func hangsUp(t *testing.T) (*Telegram, *atomic.Int32) {
	t.Helper()
	taken := &atomic.Int32{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		taken.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("the connection cannot be taken over: %v", err)
			return
		}
		_ = conn.Close()
	}))
	t.Cleanup(s.Close)
	return &Telegram{Token: testToken, ChatID: "42", API: s.URL}, taken
}

// A request that left and got no answer may have arrived as well as not.
// The error says so in a type, for whoever decides what to do about it.
func TestARequestThatLeftAndGotNoAnswerIsNoAnswer(t *testing.T) {
	bot, taken := hangsUp(t)
	err := bot.Call(context.Background(), "sendRichMessage", map[string]any{}, nil)
	var silent *NoAnswer
	if !errors.As(err, &silent) || silent.Method != "sendRichMessage" || taken.Load() != 1 {
		t.Fatalf("got %v after %d requests, want NoAnswer for the one request", err, taken.Load())
	}
	var unsent *NotSent
	if errors.As(err, &unsent) {
		t.Errorf("the request arrived, and the error says it never left: %v", err)
	}
	if !strings.HasPrefix(err.Error(), "telegram sendRichMessage: 127.0.0.1") || strings.Contains(err.Error(), testToken) {
		t.Errorf("the error reads %q, want the method and the host, and no token", err)
	}
}

func TestARequestThatRanOutOfTimeAfterItLeftIsNoAnswer(t *testing.T) {
	gate := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-gate }))
	defer s.Close()
	defer close(gate)
	bot := &Telegram{Token: testToken, ChatID: "42", API: s.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := bot.Call(ctx, "sendRichMessage", map[string]any{"chat_id": "42"}, nil)
	var silent *NoAnswer
	if !errors.As(err, &silent) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v, want NoAnswer that wraps the deadline", err)
	}
}

// Nothing else is NoAnswer: a request that never left arrived nowhere, and
// an answer, whatever it says, is an answer.
func TestOnlyARequestWithoutAnAnswerIsNoAnswer(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	bots := map[string]*Telegram{
		"never left":        {Token: testToken, ChatID: "42", API: closed.URL},
		"a refusal":         answering(t, http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request"}`),
		"sending too much":  answering(t, http.StatusTooManyRequests, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":5}}`),
		"a failure of its":  answering(t, http.StatusBadGateway, `bad gateway`),
		"an unreadable one": answering(t, http.StatusOK, `not json`),
	}
	for name, bot := range bots {
		err := bot.Call(context.Background(), "sendRichMessage", map[string]any{}, nil)
		var silent *NoAnswer
		if err == nil || errors.As(err, &silent) {
			t.Errorf("%s: got %v, want an error that is not NoAnswer", name, err)
		}
	}
}

// The type is Telegram's, as Unavailable is.
func TestAnotherServiceThatDoesNotAnswerIsNotNoAnswer(t *testing.T) {
	bot, _ := hangsUp(t)
	for _, n := range []Notifier{&Webhook{URL: bot.API}, &Discord{URL: bot.API}, &Ntfy{Server: bot.API, Topic: "t"}} {
		_, err := n.Send(context.Background(), blocked)
		var silent *NoAnswer
		if err == nil || errors.As(err, &silent) {
			t.Errorf("%s: got %v, want an error that is not NoAnswer", n.Name(), err)
		}
	}
}

// An answer that breaks off halfway is an answer: Telegram took the request
// and said so with its status. Sending that message again would show it
// twice for certain, so this failure is not NoAnswer.
func TestAnAnswerThatBreaksOffIsNotNoAnswer(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "500")
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_`)
	}))
	defer s.Close()
	err := (&Telegram{Token: testToken, ChatID: "42", API: s.URL}).Call(context.Background(), "sendRichMessage", map[string]any{}, nil)
	var silent *NoAnswer
	if err == nil || errors.As(err, &silent) {
		t.Errorf("got %v, want an error that is not NoAnswer", err)
	}
}
