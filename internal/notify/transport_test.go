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

// A handshake that stalls must be given up while the send still has time
// left: the message then goes again on a new connection.
func TestAStalledHandshakeIsGivenUpBeforeASendRunsOutOfTime(t *testing.T) {
	tr, ok := Client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the client's transport is %T, want one with a time for the handshake", Client.Transport)
	}
	if tr.TLSHandshakeTimeout <= 0 || tr.TLSHandshakeTimeout > DefaultTimeout/2 {
		t.Errorf("a handshake gets %s of the %s a request has", tr.TLSHandshakeTimeout, DefaultTimeout)
	}
}
