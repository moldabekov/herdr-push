// Package herdr reads agent status from herdr and talks back to agents.
//
// Two backends implement Backend: Core follows herdr-core (the herdr app)
// through `hc events`, and TUI follows the herdr TUI server through its socket
// API. Both report the same Agent shape.
package herdr

import (
	"context"
	"strings"
)

// Agent is what a backend knows about one terminal or pane.
type Agent struct {
	Source  string // "core" or "tui"
	Address string // hc terminal address (t7, vps/t7) or TUI pane id (w1:p1)
	App     string // the agent program, e.g. claude-code, when known
	Title   string // what the agent is working on, when known
	Where   string // the space/workspace and tab, e.g. "api / 1"
	State   string // idle, working, blocked, done, error; empty when none
	Kind    string // for blocked: permission, question or auth, when said
	Msg     string // the agent's own status message, when said
}

// Key identifies an agent across backends.
func (a Agent) Key() string { return a.Source + "/" + a.Address }

// Name is a short label for the agent: its app, else "agent".
func (a Agent) Name() string {
	if a.App != "" {
		return a.App
	}
	return "agent"
}

// Observer receives the current state of an agent. initial is true for states
// read from a snapshot (at start or after a reconnect) rather than seen
// changing, so they never notify by themselves.
type Observer func(a Agent, initial bool)

// Backend is one herdr runtime.
type Backend interface {
	Name() string
	// Available reports whether the runtime is installed and reachable.
	Available(ctx context.Context) bool
	// Watch calls obs for every status it sees until ctx ends or the stream
	// fails. Callers restart it after an error.
	Watch(ctx context.Context, obs Observer) error
	// Read returns about the last lines lines of the agent's screen.
	Read(ctx context.Context, address string, lines int) (string, error)
	// Send types text into the agent and presses Enter. blocked says the agent
	// is waiting on a dialog, so the text is meant to answer it.
	Send(ctx context.Context, address, text string, blocked bool) error
	// Keys presses keys such as enter, esc, up, ctrl+c.
	Keys(ctx context.Context, address string, keys []string) error
}

// Tail keeps the last n non-blank lines of text, without trailing spaces.
func Tail(text string, n int) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var kept []string
	for i := len(lines) - 1; i >= 0 && len(kept) < n; i-- {
		line := strings.TrimRight(lines[i], " \t")
		if strings.TrimSpace(line) == "" {
			if len(kept) == 0 {
				continue // skip the blank bottom of the screen
			}
		}
		kept = append(kept, line)
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return strings.Join(kept, "\n")
}
