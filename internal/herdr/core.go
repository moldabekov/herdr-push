package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Core follows herdr-core, the runtime behind the herdr app, through hc.
type Core struct {
	HC string // path or name of the hc binary
}

func (c *Core) Name() string { return "core" }

func (c *Core) bin() string {
	if c.HC != "" {
		return c.HC
	}
	return "hc"
}

func (c *Core) Available(ctx context.Context) bool {
	if _, err := exec.LookPath(c.bin()); err != nil {
		return false
	}
	return exec.CommandContext(ctx, c.bin(), "server", "status").Run() == nil
}

// coreTerminal is the part of an hc Terminal record herdr-push uses.
type coreTerminal struct {
	Address    string            `json:"address"`
	Title      string            `json:"title"`
	State      string            `json:"state"`
	Labels     map[string]string `json:"labels"`
	Status     *coreStatus       `json:"status"`
	Foreground *struct {
		Name string `json:"name"`
	} `json:"foreground"`
}

type coreStatus struct {
	State string `json:"state"`
	Kind  string `json:"kind"`
	App   string `json:"app"`
	Title string `json:"title"`
	Msg   string `json:"msg"`
}

func (t coreTerminal) agent() Agent {
	a := Agent{Source: "core", Address: t.Address, Title: t.Title, Where: t.Labels["where"]}
	if s := t.Status; s != nil {
		a.State, a.Kind, a.App, a.Msg = s.State, s.Kind, s.App, s.Msg
		if s.Title != "" {
			a.Title = s.Title
		}
	}
	return a
}

type coreEvent struct {
	Method string `json:"method"`
	Params struct {
		Type     string          `json:"type"`
		Terminal string          `json:"terminal"`
		Data     json.RawMessage `json:"data"`
	} `json:"params"`
}

// errResync asks the caller to restart the stream to get a fresh snapshot.
var errResync = errors.New("hc events: missed events, resyncing")

func (c *Core) Watch(ctx context.Context, obs Observer) error {
	cmd := exec.CommandContext(ctx, c.bin(), "events", "--json")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = c.follow(out, obs)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// follow reads an `hc events --json` stream: a snapshot line, then one event
// per line.
func (c *Core) follow(r io.Reader, obs Observer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20) // the snapshot is one long line
	terms := map[string]*coreTerminal{}
	first := true
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		if first {
			first = false
			var snap struct {
				Terminals []coreTerminal `json:"terminals"`
			}
			if err := json.Unmarshal(line, &snap); err != nil {
				return fmt.Errorf("hc events: snapshot: %w", err)
			}
			for i := range snap.Terminals {
				t := snap.Terminals[i]
				terms[t.Address] = &t
				obs(t.agent(), true)
			}
			continue
		}
		var ev coreEvent
		if err := json.Unmarshal(line, &ev); err != nil || ev.Method != "event" {
			continue
		}
		if err := c.apply(terms, ev, obs); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("hc events: stream ended")
}

func (c *Core) apply(terms map[string]*coreTerminal, ev coreEvent, obs Observer) error {
	p := ev.Params
	switch p.Type {
	case "missed":
		return errResync
	case "created", "restarted":
		var t coreTerminal
		if json.Unmarshal(p.Data, &t) == nil && t.Address != "" {
			terms[t.Address] = &t
			obs(t.agent(), true)
		}
		return nil
	case "removed", "finished":
		if t := terms[p.Terminal]; t != nil {
			t.Status = nil
			obs(t.agent(), false)
		}
		delete(terms, p.Terminal)
		return nil
	}
	t := terms[p.Terminal]
	if t == nil {
		t = &coreTerminal{Address: p.Terminal, Labels: map[string]string{}}
		terms[p.Terminal] = t
	}
	t.update(p.Type, p.Data, obs)
	return nil
}

// update takes a change of one terminal: its status, title or labels. Only a
// new status is something to observe.
func (t *coreTerminal) update(kind string, data json.RawMessage, obs Observer) {
	switch kind {
	case "status":
		var d struct {
			Status *coreStatus `json:"status"`
		}
		if json.Unmarshal(data, &d) != nil {
			return
		}
		t.Status = d.Status
		obs(t.agent(), false)
	case "title":
		var d struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(data, &d) == nil {
			t.Title = d.Title
		}
	case "labels":
		var d struct {
			Labels map[string]string `json:"labels"`
		}
		if json.Unmarshal(data, &d) == nil && d.Labels != nil {
			t.Labels = d.Labels
		}
	}
}

// Every hc call puts "--" before the address and what follows it. hc then
// takes them as they are, however they begin: a reply of "-1" is text for
// the agent, not a flag for hc.

func (c *Core) Read(ctx context.Context, address string, lines int) (string, error) {
	out, err := exec.CommandContext(ctx, c.bin(), "read", "--lines", strconv.Itoa(lines), "--", address).Output()
	if err != nil {
		return "", cmdErr("hc read", err)
	}
	return Tail(withoutNote(string(out)), lines), nil
}

// hcNote starts a line that hc writes itself under a screen it read, such as
// "[hc] only its screen: it is blocked; history is not scrolled in this state".
const hcNote = "[hc] "

// withoutNote returns what hc read without the note hc adds as its last
// line. The same words further up belong to the screen and stay.
func withoutNote(out string) string {
	body := strings.TrimRight(out, " \t\r\n")
	start := strings.LastIndexByte(body, '\n') + 1
	if !strings.HasPrefix(body[start:], hcNote) {
		return out
	}
	return body[:start]
}

// asPerson runs hc as a person at a keyboard would. Inside an hc terminal,
// hc marks what it types with the sender (<hc from="t2">...</hc>), so an
// answer such as "1" would not reach a menu as 1.
func (c *Core) asPerson(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "HC_TERMINAL_ID=") && !strings.HasPrefix(kv, "HC_TERMINAL_SOCKET=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	return cmd
}

func (c *Core) Send(ctx context.Context, address, text string, blocked bool) error {
	args := []string{"send", "--", address, text}
	if blocked {
		args = []string{"send", "--force", "--", address, text}
	}
	if out, err := c.asPerson(ctx, args...).CombinedOutput(); err != nil {
		return cmdErr("hc send", withOutput(err, out))
	}
	return nil
}

func (c *Core) Keys(ctx context.Context, address string, keys []string) error {
	args := append([]string{"keys", "--", address}, keys...)
	if out, err := c.asPerson(ctx, args...).CombinedOutput(); err != nil {
		return cmdErr("hc keys", withOutput(err, out))
	}
	return nil
}

func withOutput(err error, out []byte) error {
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return fmt.Errorf("%w: %s", err, msg)
	}
	return err
}

func cmdErr(what string, err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return fmt.Errorf("%s: %s", what, strings.TrimSpace(string(ee.Stderr)))
	}
	return fmt.Errorf("%s: %w", what, err)
}
