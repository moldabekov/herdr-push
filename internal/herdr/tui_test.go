package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTUI is a herdr TUI socket that answers the methods herdr-push uses.
type fakeTUI struct {
	t    *testing.T
	path string

	mu       sync.Mutex
	panes    []map[string]any
	subs     [][]any             // the subscriptions of each events.subscribe
	requests []map[string]any    // every other request
	events   chan map[string]any // pushed to the current subscriber
}

func newFakeTUI(t *testing.T) *fakeTUI {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hp") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &fakeTUI{t: t, path: filepath.Join(dir, "herdr.sock"), events: make(chan map[string]any, 16)}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f
}

func (f *fakeTUI) setPanes(panes ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.panes = panes
}

func (f *fakeTUI) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	var req map[string]any
	if json.Unmarshal(line, &req) != nil {
		return
	}
	reply := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = conn.Write(append(b, '\n'))
	}
	id := req["id"]
	params, _ := req["params"].(map[string]any)
	f.mu.Lock()
	switch req["method"] {
	case "session.snapshot":
		snap := map[string]any{
			"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "api"}},
			"tabs":       []any{map[string]any{"tab_id": "w1:t1", "label": "main"}},
			"panes":      f.panes, "agents": f.panes,
		}
		f.mu.Unlock()
		reply(map[string]any{"id": id, "result": map[string]any{"type": "session_snapshot", "snapshot": snap}})
		return
	case "events.subscribe":
		subs, _ := params["subscriptions"].([]any)
		f.subs = append(f.subs, subs)
		f.mu.Unlock()
		reply(map[string]any{"id": id, "result": map[string]any{"type": "subscription_started"}})
		for {
			select {
			case ev := <-f.events:
				reply(ev)
				if ev["event"] == "pane_created" {
					return // herdr-push resubscribes; end this stream like a closed connection
				}
			case <-time.After(5 * time.Second):
				return
			}
		}
	case "pane.read":
		f.requests = append(f.requests, req)
		f.mu.Unlock()
		reply(map[string]any{"id": id, "result": map[string]any{"type": "pane_read", "read": map[string]any{"text": "old\nAllow edit?\n1. Yes\n2. No\n\n"}}})
		return
	default:
		f.requests = append(f.requests, req)
		f.mu.Unlock()
		reply(map[string]any{"id": id, "result": map[string]any{"type": "ok"}})
	}
}

func pane(id, status string) map[string]any {
	return map[string]any{"pane_id": id, "workspace_id": "w1", "tab_id": "w1:t1", "agent_status": status, "agent": "claude", "title": "Fix tests", "terminal_id": "x", "focused": false, "revision": 1}
}

func TestTUIFollowsStatusAndResubscribesForNewPanes(t *testing.T) {
	f := newFakeTUI(t)
	f.setPanes(pane("w1:p1", "working"))
	tui := &TUI{Socket: f.path}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan seen, 16)
	go func() { _ = tui.Watch(ctx, func(a Agent, initial bool) { got <- seen{a, initial} }) }()

	next := func() seen {
		select {
		case s := <-got:
			return s
		case <-ctx.Done():
			t.Fatal("timed out waiting for an observation")
		}
		return seen{}
	}
	if s := next(); s.a.Address != "w1:p1" || s.a.State != "working" || !s.initial || s.a.Where != "api / main" {
		t.Fatalf("first observation = %+v (initial %v)", s.a, s.initial)
	}
	f.events <- map[string]any{"event": "pane_agent_status_changed", "data": map[string]any{"type": "pane_agent_status_changed", "pane_id": "w1:p1", "workspace_id": "w1", "agent_status": "blocked", "agent": "claude"}}
	if s := next(); s.a.State != "blocked" || s.initial || s.a.App != "claude" || s.a.Where != "api / main" {
		t.Fatalf("status change = %+v (initial %v)", s.a, s.initial)
	}

	// A new pane: herdr-push subscribes again, now naming both panes.
	f.setPanes(pane("w1:p1", "blocked"), pane("w1:p2", "idle"))
	f.events <- map[string]any{"event": "pane_created", "data": map[string]any{"type": "pane_created", "pane": pane("w1:p2", "idle")}}
	deadline := time.After(5 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.subs)
		var last []any
		if n > 0 {
			last = f.subs[n-1]
		}
		f.mu.Unlock()
		if n >= 2 {
			names := map[string]bool{}
			for _, s := range last {
				m := s.(map[string]any)
				if m["type"] == "pane.agent_status_changed" {
					names[m["pane_id"].(string)] = true
				}
			}
			if !names["w1:p1"] || !names["w1:p2"] {
				t.Fatalf("second subscription = %v, want status for w1:p1 and w1:p2", last)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("herdr-push did not subscribe again after pane_created")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestTUIReadSendAndKeys(t *testing.T) {
	f := newFakeTUI(t)
	tui := &TUI{Socket: f.path}
	ctx := context.Background()
	if !tui.Available(ctx) {
		t.Fatal("Available = false for a running socket")
	}
	screen, err := tui.Read(ctx, "w1:p1", 3)
	if err != nil || screen != "Allow edit?\n1. Yes\n2. No" {
		t.Fatalf("Read = %q, %v", screen, err)
	}
	if err := tui.Send(ctx, "w1:p1", "1", true); err != nil {
		t.Fatal(err)
	}
	if err := tui.Keys(ctx, "w1:p1", []string{"esc"}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var methods []string
	for _, r := range f.requests {
		methods = append(methods, r["method"].(string))
	}
	if strings.Join(methods, ",") != "ping,pane.read,pane.send_input,pane.send_keys" {
		t.Fatalf("methods = %v", methods)
	}
	send := f.requests[2]["params"].(map[string]any)
	if send["text"] != "1" || send["keys"].([]any)[0] != "enter" || send["pane_id"] != "w1:p1" {
		t.Errorf("send_input params = %v", send)
	}
}

func TestTUIUnavailableWithoutASocket(t *testing.T) {
	tui := &TUI{Socket: "/tmp/herdr-push-does-not-exist.sock"}
	if tui.Available(context.Background()) {
		t.Fatal("Available = true with no socket")
	}
}

func TestSocketPathFollowsTheHerdrCLI(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	t.Setenv("XDG_CONFIG_HOME", "/cfg")
	t.Setenv("HERDR_SESSION", "")
	if got := (&TUI{}).SocketPath(); got != "/cfg/herdr/herdr.sock" {
		t.Errorf("default = %s", got)
	}
	t.Setenv("HERDR_SESSION", "work")
	if got := (&TUI{}).SocketPath(); got != "/cfg/herdr/sessions/work/herdr.sock" {
		t.Errorf("session = %s", got)
	}
	t.Setenv("HERDR_SOCKET_PATH", "/x.sock")
	if got := (&TUI{}).SocketPath(); got != "/x.sock" {
		t.Errorf("override = %s", got)
	}
}

// What the stream says about a pane between two snapshots: a new title is
// kept for the next status, and a pane that closes is seen without a status
// before the subscription is made again.
func TestTUITakesTitlesAndClosedPanesFromTheStream(t *testing.T) {
	st := &tuiState{
		workspaces: map[string]string{"w1": "api"},
		tabs:       map[string]string{"w1:1": "1"},
		panes:      map[string]tuiAgent{"w1:p1": {PaneID: "w1:p1", WorkspaceID: "w1", TabID: "w1:1", AgentStatus: "working"}},
	}
	var got []Agent
	obs := func(a Agent, _ bool) { got = append(got, a) }

	if err := st.apply("pane_updated", []byte(`{"pane":{"pane_id":"w1:p1","title":"Fix the build"}}`), obs); err != nil {
		t.Fatalf("a new title: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("a new title alone was reported: %+v", got)
	}
	if err := st.apply("pane_agent_status_changed", []byte(`{"pane_id":"w1:p1","workspace_id":"w1","agent_status":"blocked"}`), obs); err != nil {
		t.Fatalf("a new status: %v", err)
	}
	if len(got) != 1 || got[0].State != "blocked" || got[0].Where != "api / 1" {
		t.Fatalf("after the status: %+v, want it blocked in api / 1 (the tab it had)", got)
	}
	if err := st.apply("pane_agent_status_changed", []byte(`not json`), obs); err != nil || len(got) != 1 {
		t.Errorf("an event that cannot be read: %v, %d reports", err, len(got))
	}
	if err := st.apply("pane_closed", []byte(`{"pane_id":"w1:p1"}`), obs); !errors.Is(err, errPanesChanged) {
		t.Errorf("a closed pane: %v, want the subscription to be made again", err)
	}
	if len(got) != 2 || got[1].State != "" {
		t.Errorf("the closed pane was last seen as %+v, want it without a status", got[len(got)-1])
	}
	if err := st.apply("pane_created", []byte(`{"pane_id":"w1:p2"}`), obs); !errors.Is(err, errPanesChanged) {
		t.Errorf("a new pane: %v, want the subscription to be made again", err)
	}
}
