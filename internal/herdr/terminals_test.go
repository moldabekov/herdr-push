package herdr

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The first line of `hc events --json` (hc 0.1.23) with what it says of each
// terminal: a tab of the window with an agent at work, a tab with a shell at
// its prompt, and a terminal that has finished.
const terminalList = `{"channel":null,"seq":10,"terminals":[` +
	`{"address":"t1","created_ms":1765000000001,"pid":11,"parent":null,"state":"live","labels":{"where":"api / 1","herdr.space":"s1","herdr.tab":"b1"},"foreground":{"name":"claude","pid":21,"cwd":"/w/api","argv":["claude"]},"status":{"app":"claude-code","state":"working"}},` +
	`{"address":"t2","created_ms":1765000000002,"pid":12,"parent":null,"state":"live","labels":{"where":"api / 2","herdr.space":"s1","herdr.tab":"b2"},"foreground":{"name":"zsh","pid":12,"cwd":"/w/web"},"status":null},` +
	`{"address":"t3","created_ms":1765000000003,"pid":13,"state":"finished","labels":{"where":"api / 3","herdr.tab":"b3"},"status":null}]}` + "\n"

// event is one line of the stream after the first.
func event(terminal, kind, data string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"event","params":{"seq":1,"terminal":%q,"type":%q,"data":%s}}`+"\n", terminal, kind, data)
}

// terminalLog records what a backend says of its terminals.
type terminalLog struct {
	sources []string
	listed  [][]Terminal
	seen    []Terminal
	ended   []string
}

func (l *terminalLog) Listed(source string, all []Terminal) {
	l.sources = append(l.sources, source)
	l.listed = append(l.listed, all)
}
func (l *terminalLog) Seen(t Terminal)              { l.seen = append(l.seen, t) }
func (l *terminalLog) Ended(source, address string) { l.ended = append(l.ended, source+"/"+address) }

// last returns the terminal that was seen last.
func (l *terminalLog) last(t *testing.T) Terminal {
	t.Helper()
	if len(l.seen) == 0 {
		t.Fatal("no terminal was seen")
	}
	return l.seen[len(l.seen)-1]
}

// followTerminals reads a stream to its end and returns what was said of
// its terminals.
func followTerminals(stream string) (*terminalLog, error) {
	l := &terminalLog{}
	c := &Core{Terminals: l}
	return l, c.follow(strings.NewReader(stream), func(Agent, bool) {})
}

func TestCoreListsEveryLiveTerminalWhenAStreamStarts(t *testing.T) {
	l, _ := followTerminals(terminalList)
	want := []Terminal{
		{Source: "core", Address: "t1", Created: 1765000000001, Where: "api / 1", Window: true, Program: "claude", Folder: "/w/api", App: "claude-code", State: "working"},
		{Source: "core", Address: "t2", Created: 1765000000002, Where: "api / 2", Window: true, Program: "zsh", Folder: "/w/web", OwnFront: true},
	}
	if len(l.listed) != 1 || l.sources[0] != "core" || !reflect.DeepEqual(l.listed[0], want) {
		t.Errorf("listed %q %+v\n  want once, for core: %+v", l.sources, l.listed, want)
	}
}

func TestAFirstLineWithoutTerminalsIsNoList(t *testing.T) {
	l, err := followTerminals(`{"channel":null,"seq":1}` + "\n")
	if err == nil || !strings.Contains(err.Error(), "no snapshot") {
		t.Errorf("follow = %v, want it to say that the first line is no snapshot", err)
	}
	if len(l.listed) != 0 {
		t.Errorf("a line without terminals was taken as a list: %+v", l.listed)
	}
	// A list that is there and empty is a list: no terminal is open.
	l, _ = followTerminals(`{"channel":null,"seq":1,"terminals":[]}` + "\n")
	if len(l.listed) != 1 || len(l.listed[0]) != 0 {
		t.Errorf("an empty list was not passed on as one: %+v", l.listed)
	}
}

func TestCoreTellsATerminalOfTheWindowFromOneAnAgentStarted(t *testing.T) {
	for _, c := range []struct {
		name, parent, labels string
		window               bool
	}{
		{"a tab of the window", `null`, `{"where":"api / 4","herdr.tab":"b4"}`, true},
		{"a tab, parent left out", ``, `{"where":"api / 4","herdr.tab":"b4"}`, true},
		{"started by an agent", `"t1"`, `{"where":"api / 1"}`, false},
		{"started by an agent, parent as a record", `{"address":"t1"}`, `{"where":"api / 1"}`, false},
		{"a tab that has a parent", `"t1"`, `{"where":"api / 4","herdr.tab":"b4"}`, false},
		{"no parent and no tab", `null`, `{"where":"api / 4"}`, false},
	} {
		parent := ""
		if c.parent != "" {
			parent = `"parent":` + c.parent + `,`
		}
		record := `{"address":"t4","created_ms":4,"pid":40,` + parent + `"state":"live","labels":` + c.labels + `,"status":null}`
		l, _ := followTerminals(terminalList + event("t4", "created", record))
		if got := l.last(t); got.Address != "t4" || got.Window != c.window {
			t.Errorf("%s: seen %+v, want t4 with Window %v", c.name, got, c.window)
		}
	}
}

func TestCoreSaysWhatRunsInFront(t *testing.T) {
	l, _ := followTerminals(terminalList +
		event("t2", "foreground", `{"name":"vim","pid":99,"cwd":"/w/api","argv":["vim"]}`))
	if got := l.last(t); got.Address != "t2" || got.Program != "vim" || got.Folder != "/w/api" || got.OwnFront {
		t.Errorf("seen %+v, want t2 with vim in front, in /w/api, not its own program", got)
	}
	l, _ = followTerminals(terminalList +
		event("t2", "foreground", `{"name":"vim","pid":99,"cwd":"/w/api"}`) +
		event("t2", "foreground", `{"name":"zsh","pid":12,"cwd":"/w/web"}`))
	if got := l.last(t); got.Program != "zsh" || !got.OwnFront {
		t.Errorf("seen %+v, want t2 with its own program, zsh, in front again", got)
	}
}

func TestATerminalWithoutAProcessIdHasNothingOfItsOwnInFront(t *testing.T) {
	record := `{"address":"t4","created_ms":4,"state":"live","labels":{"herdr.tab":"b4"},"foreground":{"name":"zsh"},"status":null}`
	l, _ := followTerminals(terminalList + event("t4", "created", record))
	if got := l.last(t); got.OwnFront {
		t.Errorf("seen %+v: two process ids that are both unknown are not the same program", got)
	}
}

func TestCoreTellsOfATerminalWhenItsStatusOrLabelsChange(t *testing.T) {
	l, _ := followTerminals(terminalList +
		event("t2", "status", `{"status":{"app":"pi","state":"blocked","kind":"permission"}}`))
	if got := l.last(t); got.Address != "t2" || got.App != "pi" || got.State != "blocked" {
		t.Errorf("after a status: seen %+v, want t2 with pi blocked", got)
	}
	l, _ = followTerminals(terminalList +
		event("t2", "labels", `{"labels":{"where":"web / 7","herdr.tab":"b2"}}`))
	if got := l.last(t); got.Address != "t2" || got.Where != "web / 7" || !got.Window {
		t.Errorf("after new labels: seen %+v, want t2 at web / 7, still a tab", got)
	}
	// A terminal comes without labels and gets them a moment later.
	l, _ = followTerminals(terminalList +
		event("t4", "created", `{"address":"t4","created_ms":4,"pid":40,"parent":null,"state":"live","labels":{},"status":null}`) +
		event("t4", "labels", `{"labels":{"where":"api / 4","herdr.tab":"b4"}}`))
	if n := len(l.seen); n != 2 || l.seen[0].Window || !l.seen[1].Window || l.seen[1].Created != 4 {
		t.Errorf("seen %+v, want t4 twice: first no tab, then a tab, the same terminal", l.seen)
	}
}

func TestCoreSaysNothingOfATerminalThatIsNotLive(t *testing.T) {
	l, _ := followTerminals(terminalList +
		event("t4", "created", `{"address":"t4","created_ms":4,"pid":40,"state":"finished","labels":{"herdr.tab":"b4"},"status":null}`) +
		event("t9", "status", `{"status":{"app":"pi","state":"working"}}`)) // one nobody told us of
	if len(l.seen) != 0 {
		t.Errorf("seen %+v, want nothing: one has finished, of the other only a status is known", l.seen)
	}
}

func TestCoreReportsATerminalThatFinishedOrWasRemovedAsEnded(t *testing.T) {
	l, _ := followTerminals(terminalList +
		event("t1", "finished", `{"reason":"exited","exit_code":0}`) +
		event("t1", "removed", `{}`) +
		event("t2", "removed", `{}`))
	if want := []string{"core/t1", "core/t1", "core/t2"}; !reflect.DeepEqual(l.ended, want) {
		t.Errorf("ended %q, want %q", l.ended, want)
	}
}

func TestCoreReportsNoTerminalsWhenNobodyListens(t *testing.T) {
	c := &Core{}
	agents := 0
	err := c.follow(strings.NewReader(terminalList+
		event("t2", "foreground", `{"name":"vim","pid":99}`)+
		event("t2", "status", `{"status":{"app":"pi","state":"working"}}`)+
		event("t1", "finished", `{}`)), func(Agent, bool) { agents++ })
	if err == nil || !strings.Contains(err.Error(), "stream ended") {
		t.Errorf("follow = %v, want the end of the stream", err)
	}
	// The three of the list, a status, and the agent that went with t1.
	if agents != 5 {
		t.Errorf("%d observations of agents, want 5 as before", agents)
	}
}

func TestATerminalIsNamedForGoodByItsAddressAndItsCreation(t *testing.T) {
	term := Terminal{Source: "core", Address: "t7", Created: 1765000000000}
	if got := term.ID(); got != "core/t7@1765000000000" {
		t.Errorf("ID = %q", got)
	}
	if a := (Agent{Source: "core", Address: "t7"}); term.Key() != a.Key() {
		t.Errorf("Key = %q, want what its agent has: %q", term.Key(), a.Key())
	}
}
