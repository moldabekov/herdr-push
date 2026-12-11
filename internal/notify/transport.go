package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
)

// Rejected is a request the Bot API answered and refused for what it holds:
// a parameter it does not accept, a method it does not know, a chat it
// cannot post to. Sending the same again cannot work. Sending something
// else may.
type Rejected struct {
	Method      string
	Code        int // the Bot API error_code, e.g. 400
	Description string
}

func (e *Rejected) Error() string {
	return fmt.Sprintf("telegram %s: %s", e.Method, e.Description)
}

// rejected reads a Bot API answer that reports a failure, and returns a
// *Rejected when the failure is the request's own (a 4xx other than 429),
// and nil for every other answer.
func rejected(method string, answer []byte) error {
	var resp struct {
		OK          bool   `json:"ok"`
		Code        int    `json:"error_code"`
		Description string `json:"description"`
	}
	if json.Unmarshal(answer, &resp) != nil || resp.OK {
		return nil
	}
	if resp.Code < http.StatusBadRequest || resp.Code >= http.StatusInternalServerError || resp.Code == http.StatusTooManyRequests {
		return nil
	}
	return &Rejected{Method: method, Code: resp.Code, Description: resp.Description}
}

// Unavailable is the error of a request that Telegram answered with a
// failure of its own, an HTTP status of 500 or more: its servers were down
// or too busy. Most such requests did nothing. One may have arrived all the
// same, so whoever makes it again must accept that it arrives twice.
//
// Every call can fail with it, also one that must not be made twice, such
// as the making of a topic. It gives no leave to repeat a call: only the
// watcher does so, and only for a notification.
type Unavailable struct {
	Method string
	Status int
	Err    error
}

func (e *Unavailable) Error() string { return fmt.Sprintf("telegram %s: %v", e.Method, e.Err) }
func (e *Unavailable) Unwrap() error { return e.Err }

// NoAnswer is the error of a request to Telegram that left and got no
// answer: the time ran out, or the connection ended first. Nothing says
// whether it arrived. Whoever makes it again must accept that it arrives
// twice, and far more often than after Unavailable: over a link that
// carries requests and loses the answers, every one of them arrives.
//
// Like Unavailable it gives no leave to repeat a call.
type NoAnswer struct {
	Method string
	Err    error
}

func (e *NoAnswer) Error() string { return fmt.Sprintf("telegram %s: %v", e.Method, e.Err) }
func (e *NoAnswer) Unwrap() error { return e.Err }

// File goes along with a call. Parameters point at it as attach://Name.
type File struct {
	Name string
	Data []byte
}

// Call invokes a Bot API method and decodes its result. A request that
// Telegram refuses for sending too much fails with a *RateLimited, and one
// it refuses for what it holds with a *Rejected.
func (t *Telegram) Call(ctx context.Context, method string, params any, result any) error {
	return t.do(ctx, method, jsonBody(params), nil, result)
}

// CallFiles is Call with files, sent as multipart/form-data: a value that is
// a string goes as it is, every other value as JSON. Without files it is
// Call.
func (t *Telegram) CallFiles(ctx context.Context, method string, params map[string]any, files []File, result any) error {
	if len(files) == 0 {
		return t.Call(ctx, method, params, result)
	}
	body, contentType, err := form(params, files)
	if err != nil {
		return fmt.Errorf("telegram %s: %w", method, err)
	}
	return t.do(ctx, method, body, http.Header{"Content-Type": {contentType}}, result)
}

// form builds a multipart body of params and files.
func form(params map[string]any, files []File) (body []byte, contentType string, err error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		value, isText := params[k].(string)
		if !isText {
			value = string(jsonBody(params[k]))
		}
		if err := w.WriteField(k, value); err != nil {
			return nil, "", err
		}
	}
	for _, f := range files {
		header := textproto.MIMEHeader{}
		kind := http.DetectContentType(f.Data)
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.Name, f.Name+extension(kind)))
		header.Set("Content-Type", kind)
		part, err := w.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(f.Data); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// extension is the file name ending for a content type Telegram is sent.
func extension(contentType string) string {
	if contentType == "image/png" {
		return ".png"
	}
	return ""
}

// do posts one Bot API request and reads its answer.
func (t *Telegram) do(ctx context.Context, method string, body []byte, header http.Header, result any) error {
	out, err := postLimit(ctx, t.api()+"/bot"+t.Token+"/"+method, body, header, TelegramMaxResponse)
	if err != nil {
		if refusal := refused(method, out); refusal != nil {
			return refusal
		}
		if t.Token != "" && strings.Contains(err.Error(), t.Token) { // belt and braces
			return fmt.Errorf("telegram %s: %s", method, strings.ReplaceAll(err.Error(), t.Token, "<token>"))
		}
		var status *statusError
		if errors.As(err, &status) && status.code >= http.StatusInternalServerError {
			return &Unavailable{Method: method, Status: status.code, Err: err}
		}
		var silent *unanswered
		if errors.As(err, &silent) {
			return &NoAnswer{Method: method, Err: err}
		}
		return fmt.Errorf("telegram %s: %w", method, err)
	}
	var resp struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return fmt.Errorf("telegram %s: %w: %v", method, ErrUnreadable, err)
	}
	if !resp.OK {
		if refusal := refused(method, out); refusal != nil {
			return refusal
		}
		return fmt.Errorf("telegram %s: %s", method, resp.Description)
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(resp.Result, result); err != nil {
		return fmt.Errorf("telegram %s: %w: %v", method, ErrUnreadable, err)
	}
	return nil
}

// refused reads a Bot API answer that reports a failure: a *RateLimited, a
// *Rejected, or nil when it is neither.
func refused(method string, answer []byte) error {
	if refusal := limited(method, answer); refusal != nil {
		return refusal
	}
	return rejected(method, answer)
}
