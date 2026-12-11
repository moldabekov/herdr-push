// Package herdr reads agent status from herdr and talks back to agents.
//
// Two backends implement Backend: Core follows herdr-core (the herdr app)
// through `hc events`, and TUI follows the herdr TUI server through its socket
// API. Both report the same Agent shape.
package herdr

import (
	"context"
	"strconv"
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

// Terminal is one terminal of a herdr runtime, whether an agent runs in it
// or not.
type Terminal struct {
	Source  string // "core"
	Address string // t7, vps/t7
	// Created is when the terminal was made, in milliseconds. An address can
	// be given to another terminal later; with Created it names one terminal
	// for good. 0 when the runtime did not say.
	Created int64
	Where   string // its space and tab, e.g. "api / 1"
	// Window says it is a tab of the herdr window, and not a terminal that an
	// agent started for a job of its own.
	Window  bool
	Program string // what runs in front, e.g. zsh, vim, claude
	Folder  string // the folder of what runs in front
	// OwnFront says the terminal's own program is in front: nothing that was
	// started from it still runs. For a shell that is "at its prompt". For a
	// terminal that was started with a script it is the script.
	OwnFront bool
	App      string // the agent that reports a status, when one does
	State    string // that agent's state; empty when none
}

// Key identifies the terminal across backends, as Agent.Key does its agent.
func (t Terminal) Key() string { return t.Source + "/" + t.Address }

// ID names one terminal for good, see Created.
func (t Terminal) ID() string { return t.Key() + "@" + strconv.FormatInt(t.Created, 10) }

// TerminalObserver hears of the terminals of a backend. The calls come from
// the goroutine that follows the stream, which waits for each: they must
// return quickly.
type TerminalObserver interface {
	// Listed gives every live terminal of a source at once, when a stream
	// starts. A terminal that was known before and is not listed has ended.
	Listed(source string, all []Terminal)
	// Seen gives one terminal that is new or has changed.
	Seen(t Terminal)
	// Ended says the terminal at an address finished or was removed.
	Ended(source, address string)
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

// Looker is a backend that can say how one terminal is right now. What a
// stream told of a terminal may be a moment old.
type Looker interface {
	// Look returns the terminal at an address as it is now. Whatever leaves
	// that unsure is an error, also a terminal that does not run.
	Look(ctx context.Context, address string) (Terminal, error)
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
