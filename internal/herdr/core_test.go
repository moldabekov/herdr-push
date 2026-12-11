package herdr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// The shape of `hc events --json` (hc 0.1.22): a snapshot line, then events.
const coreStream = `{"channel":null,"seq":10,"terminals":[{"address":"t1","title":"Claude Code","state":"live","labels":{"where":"api / 1"},"status":{"app":"claude-code","state":"working","msg":"Writing main.go"}},{"address":"t2","title":"","state":"live","labels":{"where":"web / 2"},"status":null}]}
{"jsonrpc":"2.0","method":"event","params":{"seq":11,"terminal":"t1","type":"status","data":{"records":{},"reported":true,"status":{"app":"claude-code","state":"blocked","kind":"permission","msg":"Run rm -rf build?"}}}}
{"jsonrpc":"2.0","method":"event","params":{"seq":12,"terminal":"t1","type":"title","data":{"title":"Fix the build"}}}
{"jsonrpc":"2.0","method":"event","params":{"seq":13,"terminal":"t1","type":"status","data":{"status":{"app":"claude-code","state":"done"}}}}
{"jsonrpc":"2.0","method":"event","params":{"seq":14,"type":"heartbeat"}}
{"jsonrpc":"2.0","method":"event","params":{"seq":15,"terminal":"t3","type":"created","data":{"address":"t3","title":"","state":"live","labels":{"where":"api / 2"},"status":null}}}
{"jsonrpc":"2.0","method":"event","params":{"seq":16,"terminal":"t3","type":"labels","data":{"labels":{"where":"api / 3"}}}}
{"jsonrpc":"2.0","method":"event","params":{"seq":17,"terminal":"t3","type":"status","data":{"status":{"app":"pi","state":"working"}}}}
{"jsonrpc":"2.0","method":"event","params":{"seq":18,"terminal":"t1","type":"status","data":{"status":null}}}
{"jsonrpc":"2.0","method":"event","params":{"seq":19,"terminal":"t1","type":"finished","data":{"reason":"exited","exit_code":0}}}
`

type seen struct {
	a       Agent
	initial bool
}

func TestCoreFollowsTheEventStream(t *testing.T) {
	var got []seen
	c := &Core{}
	err := c.follow(strings.NewReader(coreStream), func(a Agent, initial bool) { got = append(got, seen{a, initial}) })
	if err == nil || !strings.Contains(err.Error(), "stream ended") {
		t.Fatalf("follow = %v, want the end of the stream reported", err)
	}
	want := []struct {
		addr, state, where, title, kind string
		initial                         bool
	}{
		{"t1", "working", "api / 1", "Claude Code", "", true},
		{"t2", "", "web / 2", "", "", true},
		{"t1", "blocked", "api / 1", "Claude Code", "permission", false},
		{"t1", "done", "api / 1", "Fix the build", "", false},
		{"t3", "", "api / 2", "", "", true},
		{"t3", "working", "api / 3", "", "", false},
		{"t1", "", "api / 1", "Fix the build", "", false},
		{"t1", "", "api / 1", "Fix the build", "", false}, // finished
	}
	if len(got) != len(want) {
		t.Fatalf("got %d observations, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.a.Address != w.addr || g.a.State != w.state || g.a.Where != w.where || g.a.Title != w.title || g.a.Kind != w.kind || g.initial != w.initial || g.a.Source != "core" {
			t.Errorf("observation %d = %+v (initial %v), want %+v", i, g.a, g.initial, w)
		}
	}
	if got[2].a.Msg != "Run rm -rf build?" || got[2].a.App != "claude-code" {
		t.Errorf("blocked observation lost the message or app: %+v", got[2].a)
	}
}

func TestCoreResyncsAfterMissedEvents(t *testing.T) {
	stream := `{"terminals":[]}
{"jsonrpc":"2.0","method":"event","params":{"seq":5,"type":"missed","data":{}}}
`
	err := (&Core{}).follow(strings.NewReader(stream), func(Agent, bool) {})
	if !errors.Is(err, errResync) {
		t.Fatalf("follow = %v, want a resync", err)
	}
}

func TestTailKeepsTheLastNonBlankLines(t *testing.T) {
	screen := "one\ntwo  \n\nthree\n\n\n   \n"
	if got := Tail(screen, 3); got != "two\n\nthree" {
		t.Errorf("Tail = %q", got)
	}
	if got := Tail("a\r\nb", 5); got != "a\nb" {
		t.Errorf("Tail with CRLF = %q", got)
	}
}

func TestCoreTypesAsAPersonNotAsTheTerminalItRunsIn(t *testing.T) {
	t.Setenv("HC_TERMINAL_ID", "t2")
	t.Setenv("HC_TERMINAL_SOCKET", "/tmp/x")
	t.Setenv("HC_SCOPE", "keep-me")
	cmd := (&Core{}).asPerson(context.Background(), "send", "t7", "1")
	env := strings.Join(cmd.Env, "\n")
	if strings.Contains(env, "HC_TERMINAL_ID=") || strings.Contains(env, "HC_TERMINAL_SOCKET=") {
		t.Errorf("hc would tag the reply with its sender: %s", env)
	}
	if !strings.Contains(env, "HC_SCOPE=keep-me") {
		t.Error("other hc settings must be kept")
	}
}

// fakeHC stands in for the hc binary: a script that records the arguments of
// each call. calls returns them, one slice per call.
func fakeHC(t *testing.T) (bin string, calls func() [][]string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in hc is a shell script")
	}
	bin = filepath.Join(t.TempDir(), "hc")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done >> \"$0.calls\"\nprintf '<end>\\n' >> \"$0.calls\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, func() [][]string {
		raw, err := os.ReadFile(bin + ".calls")
		if err != nil {
			t.Fatalf("the stand-in hc was never called: %v", err)
		}
		var out [][]string
		var cur []string
		for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
			if line == "<end>" {
				out, cur = append(out, cur), nil
				continue
			}
			cur = append(cur, line)
		}
		return out
	}
}

// What a person writes in Telegram is text for the agent. Without "--", hc
// reads a leading dash as one of its own flags: "-1" fails as an unknown
// argument, and "--wait" or "--json" changes what hc does.
func TestCoreGivesHCWhatAPersonWroteAsTextNotAsFlags(t *testing.T) {
	bin, calls := fakeHC(t)
	c := &Core{HC: bin}
	ctx := context.Background()
	if err := c.Send(ctx, "t7", "-1", false); err != nil {
		t.Fatal(err)
	}
	if err := c.Send(ctx, "t7", "--wait", true); err != nil {
		t.Fatal(err)
	}
	if err := c.Keys(ctx, "vps/t3", []string{"--json", "enter"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(ctx, "t7", 5); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"send", "--", "t7", "-1"},
		{"send", "--force", "--", "t7", "--wait"},
		{"keys", "--", "vps/t3", "--json", "enter"},
		{"read", "--lines", "5", "--", "t7"},
	}
	if got := calls(); !reflect.DeepEqual(got, want) {
		t.Errorf("hc was called with\n%q\nwant\n%q", got, want)
	}
}

// When a terminal waits for an answer, hc ends what it read with a note of
// its own. That is hc talking, not the agent's screen.
func TestTheNoteHcAddsToABlockedScreenIsLeftOut(t *testing.T) {
	const note = "[hc] only its screen: it is blocked; history is not scrolled in this state"
	cases := []struct{ name, in, want string }{
		{"a note at the end", "a\nb\n" + note + "\n", "a\nb\n"},
		{"a note before the blank end of the screen", "a\n" + note + "\n\n  \n", "a\n"},
		{"no note", "a\nb\n", "a\nb\n"},
		{"the same words further up are the agent's", "a\n" + note + "\nb\n", "a\n" + note + "\nb\n"},
		{"nothing", "", ""},
	}
	for _, c := range cases {
		if got := withoutNote(c.in); got != c.want {
			t.Errorf("%s: withoutNote(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestCoreReadsAScreenWithoutTheNoteOfHC(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in hc is a shell script")
	}
	bin := filepath.Join(t.TempDir(), "hc")
	script := "#!/bin/sh\nprintf ' Do you want to proceed?\\n > 1. Yes\\n   2. No\\n[hc] only its screen: it is blocked; history is not scrolled in this state\\n'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := (&Core{HC: bin}).Read(context.Background(), "t7", 30)
	if err != nil {
		t.Fatal(err)
	}
	if want := " Do you want to proceed?\n > 1. Yes\n   2. No"; got != want {
		t.Errorf("Read = %q, want %q", got, want)
	}
}

// script writes a stand-in for hc that runs body, and returns its path.
func script(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in hc is a shell script")
	}
	bin := filepath.Join(t.TempDir(), "hc")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// When hc refuses, what it said is the error a person gets to read.
func TestCoreSaysWhatHCSaidWhenItFails(t *testing.T) {
	c := &Core{HC: script(t, `echo 'no terminal "t9"' >&2; exit 1`)}
	ctx := context.Background()
	if _, err := c.Read(ctx, "t9", 5); err == nil || err.Error() != `hc read: no terminal "t9"` {
		t.Errorf("Read: %v", err)
	}
	for what, err := range map[string]error{
		"hc keys": c.Keys(ctx, "t9", []string{"esc"}),
		"hc send": c.Send(ctx, "t9", "hello", false),
	} {
		if err == nil || !strings.HasPrefix(err.Error(), what+": ") || !strings.HasSuffix(err.Error(), `no terminal "t9"`) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestCoreSaysSoWhenHCCannotBeRun(t *testing.T) {
	c := &Core{HC: filepath.Join(t.TempDir(), "no-such-hc")}
	if err := c.Keys(context.Background(), "t1", []string{"esc"}); err == nil || !strings.HasPrefix(err.Error(), "hc keys: ") {
		t.Errorf("Keys: %v", err)
	}
	if _, err := c.Read(context.Background(), "t1", 5); err == nil || !strings.HasPrefix(err.Error(), "hc read: ") {
		t.Errorf("Read: %v", err)
	}
}

func TestCoreIsAvailableOnlyWhenItsServerAnswers(t *testing.T) {
	ctx := context.Background()
	if (&Core{HC: filepath.Join(t.TempDir(), "no-such-hc")}).Available(ctx) {
		t.Error("available without an hc")
	}
	if (&Core{HC: script(t, "exit 1")}).Available(ctx) {
		t.Error("available although hc says its server is not running")
	}
	bin, calls := fakeHC(t)
	if !(&Core{HC: bin}).Available(ctx) {
		t.Error("not available although hc answers")
	}
	if got := calls(); len(got) != 1 || !reflect.DeepEqual(got[0], []string{"server", "status"}) {
		t.Errorf("hc was asked %v, want server status", got)
	}
}

func TestCoreWatchFollowsWhatHCPrints(t *testing.T) {
	bin := script(t, `printf '%s\n' "$@" > "$0.args"; cat "$0.stream"`)
	if err := os.WriteFile(bin+".stream", []byte(coreStream), 0o600); err != nil {
		t.Fatal(err)
	}
	var got []seen
	err := (&Core{HC: bin}).Watch(context.Background(), func(a Agent, initial bool) { got = append(got, seen{a, initial}) })
	if err == nil || !strings.Contains(err.Error(), "stream ended") {
		t.Errorf("Watch ended with %v, want it to say the stream ended", err)
	}
	if len(got) < 3 || !got[0].initial || got[0].a.Address != "t1" || got[2].a.State != "blocked" {
		t.Errorf("saw %+v", got)
	}
	if args, _ := os.ReadFile(bin + ".args"); string(args) != "events\n--json\n" {
		t.Errorf("hc was started with %q", args)
	}
}

func TestCoreWatchEndsWithItsContext(t *testing.T) {
	bin := script(t, `cat "$0.stream"; exec sleep 30`)
	snapshot, _, _ := strings.Cut(coreStream, "\n")
	if err := os.WriteFile(bin+".stream", []byte(snapshot+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := (&Core{HC: bin}).Watch(ctx, func(Agent, bool) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Watch ended with %v, want the context's error", err)
	}
}

func TestCoreWatchSaysSoWhenHCCannotBeStarted(t *testing.T) {
	err := (&Core{HC: filepath.Join(t.TempDir(), "no-such-hc")}).Watch(context.Background(), func(Agent, bool) {})
	if err == nil {
		t.Error("Watch of an hc that is not there returned no error")
	}
}

func TestAnAgentIsNamedByItsAppAndKeyedByItsSource(t *testing.T) {
	a := Agent{Source: "core", Address: "vps/t7"}
	if a.Key() != "core/vps/t7" || a.Name() != "agent" {
		t.Errorf("key %q, name %q", a.Key(), a.Name())
	}
	a.App = "claude-code"
	if a.Name() != "claude-code" {
		t.Errorf("name %q", a.Name())
	}
	if (&Core{}).Name() != "core" || (&TUI{}).Name() != "tui" {
		t.Error("a backend's name is its source")
	}
}

// looksAt returns a Core whose hc answers `hc get` with out, and where the
// arguments it was given are written.
func looksAt(t *testing.T, out string) (*Core, string) {
	t.Helper()
	bin := script(t, `printf '%s\n' "$@" > "$0.args"; cat "$0.out"`)
	if err := os.WriteFile(bin+".out", []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Core{HC: bin}, bin + ".args"
}

const shellAtItsPrompt = `{"address":"t7","created_ms":1765000000007,"pid":11,"parent":null,"state":"live",` +
	`"labels":{"where":"api / 1","herdr.tab":"b1"},"foreground":{"name":"zsh","pid":11,"cwd":"/w/api"},"status":null}`

// A look says how one terminal is right now. What the stream told of it may
// be a moment old, and a moment is enough for a program to start there.
func TestCoreLooksAtOneTerminal(t *testing.T) {
	c, args := looksAt(t, shellAtItsPrompt)
	got, err := c.Look(context.Background(), "t7")
	if err != nil {
		t.Fatal(err)
	}
	want := Terminal{Source: "core", Address: "t7", Created: 1765000000007, Where: "api / 1", Window: true, Program: "zsh", Folder: "/w/api", OwnFront: true}
	if got != want {
		t.Errorf("Look = %+v\n  want %+v", got, want)
	}
	if asked, _ := os.ReadFile(args); string(asked) != "get\n--json\n--\nt7\n" {
		t.Errorf("hc was asked %q", asked)
	}
}

func TestALookTellsOfTheAgentAndOfWhatRunsInFront(t *testing.T) {
	c, _ := looksAt(t, `{"address":"vps/t3","created_ms":5,"pid":11,"state":"live","labels":{"where":"ops / 1","herdr.tab":"b2"},`+
		`"foreground":{"name":"claude","pid":44,"cwd":"/srv"},"status":{"state":"working","app":"claude-code"}}`)
	got, err := c.Look(context.Background(), "vps/t3")
	if err != nil {
		t.Fatal(err)
	}
	if got.App != "claude-code" || got.State != "working" || got.OwnFront || got.Program != "claude" || got.ID() != "core/vps/t3@5" {
		t.Errorf("Look = %+v, want the agent, its state and the program in front", got)
	}
}

// Whatever leaves it unsure how the terminal is, is an error: who asks
// wants to type into it next.
func TestALookThatIsNotSureFails(t *testing.T) {
	cases := map[string]string{
		"does not run":   strings.Replace(shellAtItsPrompt, `"state":"live"`, `"state":"finished"`, 1),
		"got \"t8\"":     strings.Replace(shellAtItsPrompt, `"address":"t7"`, `"address":"t8"`, 1),
		"cannot be read": `Terminal t7`,
	}
	for want, out := range cases {
		c, _ := looksAt(t, out)
		if got, err := c.Look(context.Background(), "t7"); err == nil || !strings.Contains(err.Error(), want) || got != (Terminal{}) {
			t.Errorf("%s: Look = %+v, %v; want an error that says %q", out, got, err, want)
		}
	}
	c := &Core{HC: script(t, `echo 'no terminal "t7"' >&2; exit 1`)}
	if _, err := c.Look(context.Background(), "t7"); err == nil || err.Error() != `hc get: no terminal "t7"` {
		t.Errorf("a refusal of hc: %v", err)
	}
}

// Only the herdr app can look at a terminal this way.
func TestOnlyTheCoreLooks(t *testing.T) {
	if _, ok := Backend(&Core{}).(Looker); !ok {
		t.Error("the core cannot look at a terminal")
	}
	if _, ok := Backend(&TUI{}).(Looker); ok {
		t.Error("the TUI says it can look at a terminal")
	}
}
