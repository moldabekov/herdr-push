package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// TUI follows the herdr TUI server through its socket API.
//
// An agent-status subscription names one pane, so TUI subscribes to pane
// creation and closing for the whole session, plus the status of every pane it
// knows, and subscribes again when the set of panes changes.
type TUI struct {
	Socket string // socket path; empty resolves it like the herdr CLI does
}

func (t *TUI) Name() string { return "tui" }

// SocketPath resolves the socket: HERDR_SOCKET_PATH, then HERDR_SESSION, then
// the default session under the herdr config directory.
func (t *TUI) SocketPath() string {
	if t.Socket != "" {
		return t.Socket
	}
	if p := os.Getenv("HERDR_SOCKET_PATH"); p != "" {
		return p
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	dir = filepath.Join(dir, "herdr")
	if s := os.Getenv("HERDR_SESSION"); s != "" {
		return filepath.Join(dir, "sessions", s, "herdr.sock")
	}
	return filepath.Join(dir, "herdr.sock")
}

func (t *TUI) dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", t.SocketPath())
}

func (t *TUI) Available(ctx context.Context) bool {
	var res struct {
		Type string `json:"type"`
	}
	return t.call(ctx, "ping", map[string]any{}, &res) == nil
}

var reqID atomic.Uint64

type tuiResponse struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// call sends one request on its own connection and decodes the result.
func (t *TUI) call(ctx context.Context, method string, params any, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := t.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	id := fmt.Sprintf("hp_%d", reqID.Add(1))
	req, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return err
	}
	r := bufio.NewReader(conn)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	var resp tuiResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("%s: %s: %s", method, resp.Error.Code, resp.Error.Message)
	}
	if result != nil {
		return json.Unmarshal(resp.Result, result)
	}
	return nil
}

type tuiAgent struct {
	PaneID                string  `json:"pane_id"`
	WorkspaceID           string  `json:"workspace_id"`
	TabID                 string  `json:"tab_id"`
	AgentStatus           string  `json:"agent_status"`
	Agent                 *string `json:"agent"`
	DisplayAgent          *string `json:"display_agent"`
	Title                 *string `json:"title"`
	TerminalTitleStripped *string `json:"terminal_title_stripped"`
}

type tuiSnapshot struct {
	Workspaces []struct {
		WorkspaceID string `json:"workspace_id"`
		Label       string `json:"label"`
	} `json:"workspaces"`
	Tabs []struct {
		TabID string `json:"tab_id"`
		Label string `json:"label"`
	} `json:"tabs"`
	Panes  []tuiAgent `json:"panes"`
	Agents []tuiAgent `json:"agents"`
}

// tuiState is what Watch remembers between events.
type tuiState struct {
	workspaces map[string]string // id -> label
	tabs       map[string]string
	panes      map[string]tuiAgent
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (s *tuiState) agent(p tuiAgent) Agent {
	app := str(p.Agent)
	if d := str(p.DisplayAgent); d != "" {
		app = d
	}
	title := str(p.Title)
	if title == "" {
		title = str(p.TerminalTitleStripped)
	}
	where := s.workspaces[p.WorkspaceID]
	if tab := s.tabs[p.TabID]; tab != "" && where != "" {
		where += " / " + tab
	}
	state := p.AgentStatus
	if state == "unknown" {
		state = ""
	}
	return Agent{Source: "tui", Address: p.PaneID, App: app, Title: title, Where: where, State: state}
}

func (t *TUI) snapshot(ctx context.Context) (*tuiState, error) {
	var res struct {
		Snapshot tuiSnapshot `json:"snapshot"`
	}
	if err := t.call(ctx, "session.snapshot", map[string]any{}, &res); err != nil {
		return nil, err
	}
	st := &tuiState{workspaces: map[string]string{}, tabs: map[string]string{}, panes: map[string]tuiAgent{}}
	for _, w := range res.Snapshot.Workspaces {
		st.workspaces[w.WorkspaceID] = w.Label
	}
	for _, tb := range res.Snapshot.Tabs {
		st.tabs[tb.TabID] = tb.Label
	}
	for _, p := range res.Snapshot.Panes {
		st.panes[p.PaneID] = p
	}
	for _, a := range res.Snapshot.Agents { // agents carry the richer status
		st.panes[a.PaneID] = a
	}
	return st, nil
}

// errPanesChanged makes Watch subscribe again with the new set of panes.
var errPanesChanged = errors.New("panes changed")

func (t *TUI) Watch(ctx context.Context, obs Observer) error {
	for {
		err := t.watchOnce(ctx, obs)
		if !errors.Is(err, errPanesChanged) {
			return err
		}
	}
}

// watchOnce subscribes for the panes it finds and follows the stream until
// the pane set changes, the subscription is lost, or ctx ends.
func (t *TUI) watchOnce(ctx context.Context, obs Observer) error {
	conn, err := t.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	go func() { <-ctx.Done(); _ = conn.Close() }()

	// The pane list for the subscription comes from a snapshot. Once the
	// subscription is running, a second snapshot fills in any change that fell
	// between the two; a pane created in between arrives as pane_created.
	st, err := t.snapshot(ctx)
	if err != nil {
		return err
	}
	r, err := subscribe(conn, st)
	if err != nil {
		return err
	}
	// Reconcile with a fresh snapshot now that events are flowing.
	if fresh, err := t.snapshot(ctx); err == nil {
		st = fresh
	}
	for _, p := range st.panes {
		obs(st.agent(p), true)
	}
	return t.follow(r, st, obs)
}

// subscribe asks for the events of the panes in st, and returns the reader
// the events then come from.
func subscribe(conn net.Conn, st *tuiState) (*bufio.Reader, error) {
	ids := make([]string, 0, len(st.panes))
	for id := range st.panes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	subs := []map[string]any{{"type": "pane.created"}, {"type": "pane.closed"}, {"type": "pane.updated"}}
	for _, id := range ids {
		subs = append(subs, map[string]any{"type": "pane.agent_status_changed", "pane_id": id})
	}
	req, _ := json.Marshal(map[string]any{"id": "hp_sub", "method": "events.subscribe", "params": map[string]any{"subscriptions": subs}})
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(conn, 1<<20)
	ack, err := r.ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("events.subscribe: %w", err)
	}
	var resp tuiResponse
	if err := json.Unmarshal(ack, &resp); err != nil {
		return nil, fmt.Errorf("events.subscribe: %w", err)
	}
	if resp.Error != nil {
		if resp.Error.Code == "not_found" { // a pane closed between snapshot and subscribe
			return nil, errPanesChanged
		}
		return nil, fmt.Errorf("events.subscribe: %s: %s", resp.Error.Code, resp.Error.Message)
	}
	return r, nil
}

func (t *TUI) follow(r *bufio.Reader, st *tuiState, obs Observer) error {
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return fmt.Errorf("herdr events: %w", err)
		}
		var msg struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
			Error *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		if msg.Error != nil {
			return fmt.Errorf("herdr events: %s: %s", msg.Error.Code, msg.Error.Message)
		}
		if err := st.apply(strings.ReplaceAll(msg.Event, ".", "_"), msg.Data, obs); err != nil {
			return err
		}
	}
}

// apply takes one event of the stream. It returns errPanesChanged when the
// set of panes is another now: the subscription names each pane.
func (st *tuiState) apply(event string, data json.RawMessage, obs Observer) error {
	switch event {
	case "pane_agent_status_changed":
		var p tuiAgent
		if json.Unmarshal(data, &p) != nil || p.PaneID == "" {
			return nil
		}
		if old, ok := st.panes[p.PaneID]; ok && p.TabID == "" {
			p.TabID = old.TabID
		}
		st.panes[p.PaneID] = p
		obs(st.agent(p), false)
	case "pane_updated":
		var d struct {
			Pane tuiAgent `json:"pane"`
		}
		if json.Unmarshal(data, &d) == nil && d.Pane.PaneID != "" {
			old := st.panes[d.Pane.PaneID]
			if d.Pane.Title != nil || d.Pane.TerminalTitleStripped != nil {
				old.Title, old.TerminalTitleStripped = d.Pane.Title, d.Pane.TerminalTitleStripped
			}
			if d.Pane.TabID != "" {
				old.TabID, old.WorkspaceID, old.PaneID = d.Pane.TabID, d.Pane.WorkspaceID, d.Pane.PaneID
			}
			st.panes[d.Pane.PaneID] = old
		}
	case "pane_created", "pane_closed":
		var d struct {
			PaneID string `json:"pane_id"`
		}
		_ = json.Unmarshal(data, &d)
		if event == "pane_closed" {
			if p, ok := st.panes[d.PaneID]; ok {
				p.AgentStatus = ""
				obs(st.agent(p), false)
			}
		}
		return errPanesChanged
	}
	return nil
}

func (t *TUI) Read(ctx context.Context, address string, lines int) (string, error) {
	var res struct {
		Read struct {
			Text string `json:"text"`
		} `json:"read"`
	}
	params := map[string]any{"pane_id": address, "source": "recent", "lines": lines}
	if err := t.call(ctx, "pane.read", params, &res); err != nil {
		return "", err
	}
	return Tail(res.Read.Text, lines), nil
}

func (t *TUI) Send(ctx context.Context, address, text string, _ bool) error {
	return t.call(ctx, "pane.send_input", map[string]any{"pane_id": address, "text": text, "keys": []string{"enter"}}, nil)
}

func (t *TUI) Keys(ctx context.Context, address string, keys []string) error {
	return t.call(ctx, "pane.send_keys", map[string]any{"pane_id": address, "keys": keys}, nil)
}
