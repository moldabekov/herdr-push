package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moldabekov/herdr-push/internal/config"
	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
	"github.com/moldabekov/herdr-push/internal/reply"
	"github.com/moldabekov/herdr-push/internal/topics"
)

// firstThread is the topic the first createForumTopic of a botAPI makes;
// each one after it gets the next number.
const firstThread = 777

// botAPI is a Bot API that takes every call about topics and records it.
type botAPI struct {
	mu     sync.Mutex
	calls  []string
	topics int // topics that were made
}

func (b *botAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := path.Base(r.URL.Path)
	var params map[string]any
	_ = json.NewDecoder(r.Body).Decode(&params)
	call := method
	if name, ok := params["name"].(string); ok {
		call += " " + name
	} else if thread, ok := params["message_thread_id"].(float64); ok {
		call += fmt.Sprintf(" %d", int64(thread))
	}
	b.mu.Lock()
	b.calls = append(b.calls, call)
	thread := firstThread + b.topics
	if method == "createForumTopic" {
		b.topics++
	}
	b.mu.Unlock()
	switch method {
	case "getMe":
		fmt.Fprint(w, `{"ok":true,"result":{"id":1,"is_bot":true}}`)
	case "createForumTopic":
		fmt.Fprintf(w, `{"ok":true,"result":{"message_thread_id":%d,"name":"x"}}`, thread)
	case "sendRichMessage", "sendMessage":
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
	default:
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	}
}

func (b *botAPI) asked() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

// logged collects what is logged while a test runs.
type logged struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logged) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// topicsRig is what startTopics needs: a Bot API, a service that asks for
// topics, a state folder of its own, and the log.
type topicsRig struct {
	api *botAPI
	bot *notify.Telegram
	n   config.Notify
	log *logged
}

func newTopicsRig(t *testing.T) *topicsRig {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	g := &topicsRig{api: &botAPI{}, log: &logged{}}
	srv := httptest.NewServer(g.api)
	t.Cleanup(srv.Close)
	g.bot = &notify.Telegram{Token: "123456:secret", ChatID: "42", API: srv.URL}
	g.n = config.Notify{Type: "telegram", ChatID: "42", Reply: true, Layout: "topics"}
	before := log.Writer()
	log.SetOutput(g.log)
	t.Cleanup(func() { log.SetOutput(before) })
	return g
}

// fakeHC returns a script that plays hc: it prints the lines of an event
// stream, pauses where a part says "sleep <seconds>", and then stays open.
func fakeHC(t *testing.T, parts ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake hc is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n"
	for i, part := range parts {
		if strings.HasPrefix(part, "sleep ") {
			script += part + "\n"
			continue
		}
		file := filepath.Join(dir, fmt.Sprintf("line%d", i))
		if err := os.WriteFile(file, []byte(part+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		script += "cat '" + file + "'\n"
	}
	script += "exec sleep 60\n"
	hc := filepath.Join(dir, "hc")
	if err := os.WriteFile(hc, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return hc
}

func hcEvent(terminal, kind, data string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"event","params":{"seq":1,"terminal":%q,"type":%q,"data":%s}}`, terminal, kind, data)
}

// A tab of the window, a terminal that an agent started from it, and a tab
// on another machine.
const threeTerminals = `{"channel":null,"seq":10,"terminals":[` +
	`{"address":"t1","created_ms":1765000000001,"pid":11,"parent":null,"state":"live","labels":{"where":"api / 1","herdr.space":"s1","herdr.tab":"b1"},"foreground":{"name":"zsh","pid":11,"cwd":"/w/api"},"status":null},` +
	`{"address":"t2","created_ms":1765000000002,"pid":12,"parent":"t1","state":"live","labels":{"where":"api / 1"},"foreground":{"name":"go","pid":22,"cwd":"/w/api"},"status":null},` +
	`{"address":"vps/t3","created_ms":1765000000003,"pid":13,"parent":null,"state":"live","labels":{"where":"ops / 1","herdr.space":"s2","herdr.tab":"b2"},"foreground":{"name":"bash","pid":13,"cwd":"/srv"},"status":null}]}`

// The two halves together: what the herdr app says of its terminals becomes
// calls to Telegram.
func TestTopicsFollowTheTerminalsOfTheHerdrApp(t *testing.T) {
	g := newTopicsRig(t)
	core := &herdr.Core{HC: fakeHC(t,
		threeTerminals,
		"sleep 2.5", // the topics of the two tabs are made meanwhile
		hcEvent("t2", "labels", `{"labels":{"where":"api / 1","herdr.tab":"b1"}}`),
		hcEvent("t1", "foreground", `{"name":"make","pid":31,"cwd":"/w/api","argv":["make"]}`),
		"sleep 0.3",
		hcEvent("t1", "finished", `{"exit_code":0,"finished_ms":1765000009000}`),
	)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTopics(ctx, g.n, g.bot, nil, []herdr.Backend{core})
	go func() { _ = core.Watch(ctx, func(herdr.Agent, bool) {}) }()

	deadline := time.Now().Add(20 * time.Second)
	for !slices.Contains(g.api.asked(), fmt.Sprintf("deleteForumTopic %d", firstThread)) {
		if time.Now().After(deadline) {
			t.Fatalf("the topic of the finished terminal was never deleted; asked %q\nlog:\n%s", g.api.asked(), g.log)
		}
		time.Sleep(20 * time.Millisecond)
	}
	want := []string{
		"getMe", "setMySettings",
		"createForumTopic 1 · api / zsh @" + shortHost(os.Hostname()),
		"createForumTopic 1 · ops / bash @vps",
		fmt.Sprintf("deleteForumTopic %d", firstThread),
	}
	if got := g.api.asked(); !slices.Equal(got, want) {
		t.Errorf("asked %q\n want %q", got, want)
	}
	// The state file is where the README says, and holds what is left.
	store := &topics.Store{Path: filepath.Join(os.Getenv("XDG_STATE_HOME"), "herdr-push", "topics-123456-42.json")}
	var state topics.State
	for deadline := time.Now().Add(5 * time.Second); len(state.Topics) != 1 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var err error
		if state, err = store.Load(); err != nil {
			t.Fatal(err)
		}
	}
	left := []topics.Topic{{ID: "core/vps/t3@1765000000003", Thread: firstThread + 1, Name: "1 · ops / bash @vps"}}
	if !slices.Equal(state.Topics, left) || len(state.Before) != 3 {
		t.Errorf("the state file holds %+v, want the topic of the tab on the other machine and what the three settings were before", state)
	}
	if _, err := os.Stat(store.Path); err != nil {
		t.Errorf("no state file at %s: %v", store.Path, err)
	}
}

// The keeper and the bot together: what is told about a terminal goes into
// the topic the keeper made for it, and a topic the bot finds gone is made
// again.
func TestANotificationGoesIntoTheTopicOfItsTerminal(t *testing.T) {
	g := newTopicsRig(t)
	core := &herdr.Core{HC: fakeHC(t, threeTerminals, "sleep 20")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTopics(ctx, g.n, g.bot, nil, []herdr.Backend{core})
	go func() { _ = core.Watch(ctx, func(herdr.Agent, bool) {}) }()
	if g.bot.Threads == nil || g.bot.Lost == nil {
		t.Fatal("the bot was not told of the topics")
	}
	topic := func(again bool) func() bool {
		return func() bool { got, ok := g.bot.Threads("core", "t1"); return ok && (got != firstThread) == again }
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s never happened; asked %q\nlog:\n%s", what, g.api.asked(), g.log)
			}
		}
	}
	wait("the topic of the tab", topic(false))
	prompt := notify.Message{Event: "blocked", Source: "core", Address: "t1", App: "claude-code", Where: "api / 1"}
	if _, err := g.bot.Send(ctx, prompt); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("sendRichMessage %d", firstThread); !slices.Contains(g.api.asked(), want) {
		t.Errorf("asked %q, want %q", g.api.asked(), want)
	}
	// Telegram says the topic is gone: the keeper makes another.
	g.bot.Lost(firstThread)
	wait("another topic for the tab", topic(true))
}

func TestTopicsAreOffWithoutTheHerdrApp(t *testing.T) {
	g := newTopicsRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTopics(ctx, g.n, g.bot, nil, []herdr.Backend{&herdr.TUI{}})
	time.Sleep(300 * time.Millisecond)
	if asked := g.api.asked(); len(asked) != 0 {
		t.Errorf("asked %q of Telegram though no backend lists terminals", asked)
	}
	if !strings.Contains(g.log.String(), "topics are off") {
		t.Errorf("the log does not say that topics are off: %q", g.log)
	}
}

func TestTopicsAreOffWhenTheStateFileCannotBeRead(t *testing.T) {
	g := newTopicsRig(t)
	file := topics.StatePath("123456", "42")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("topics!"), 0o600); err != nil {
		t.Fatal(err)
	}
	core := &herdr.Core{HC: "hc"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTopics(ctx, g.n, g.bot, nil, []herdr.Backend{core})
	time.Sleep(300 * time.Millisecond)
	if asked := g.api.asked(); len(asked) != 0 || core.Terminals != nil {
		t.Errorf("topics were started on a state file nobody can read: asked %q", asked)
	}
	// The log says which file, and how to go on.
	for _, words := range []string{"topics are off", file, "move the file away"} {
		if !strings.Contains(g.log.String(), words) {
			t.Errorf("the log does not say %q: %q", words, g.log)
		}
	}
}

// The reply side is told of the topics too: what is asked in a topic is
// asked of the terminal that lives there.
func TestTheReplySideLearnsTheTerminalOfATopic(t *testing.T) {
	g := newTopicsRig(t)
	core := &herdr.Core{HC: fakeHC(t, threeTerminals, "sleep 20")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	replies := &reply.Telegram{Bot: g.bot}
	startTopics(ctx, g.n, g.bot, replies, []herdr.Backend{core})
	go func() { _ = core.Watch(ctx, func(herdr.Agent, bool) {}) }()
	if replies.Topics == nil {
		t.Fatal("the reply side was not told of the topics")
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if term, ok := replies.Topics.TerminalOf(firstThread); ok {
			if term.Key() != "core/t1" || term.Program != "zsh" {
				t.Errorf("topic %d names %+v, want the tab core/t1", firstThread, term)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the topic of the tab never named its terminal; asked %q\nlog:\n%s", g.api.asked(), g.log)
		}
	}
}

// Without topics the reply side reads nothing by a thread.
func TestTheReplySideLearnsOfNoTopicsThatAreOff(t *testing.T) {
	g := newTopicsRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	replies := &reply.Telegram{Bot: g.bot}
	startTopics(ctx, g.n, g.bot, replies, []herdr.Backend{&herdr.TUI{}})
	if replies.Topics != nil {
		t.Error("the reply side was told of topics that are off")
	}
}

// The whole way: with commands to start, the topic of a tab without an
// agent gets the message with the start buttons. The tab on a machine
// replies are off for gets none.
func TestTheTopicOfATabWithoutAnAgentGetsTheStartButtons(t *testing.T) {
	g := newTopicsRig(t)
	g.bot.Start = []string{"claude", "codex"}
	g.bot.ReplyHint, g.bot.ReplyMachines = true, notify.Machines{notify.LocalMachine}
	core := &herdr.Core{HC: fakeHC(t, threeTerminals, "sleep 30")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	replies := &reply.Telegram{Bot: g.bot}
	startTopics(ctx, g.n, g.bot, replies, []herdr.Backend{core})
	go func() { _ = core.Watch(ctx, func(herdr.Agent, bool) {}) }()
	keeper, ok := replies.Topics.(*topics.Keeper)
	if !ok || keeper.Starter == nil || keeper.Offers != "claude\ncodex" {
		t.Fatalf("the keeper was not told what may be started: %+v", replies.Topics)
	}
	here, there := fmt.Sprintf("sendMessage %d", firstThread), fmt.Sprintf("sendMessage %d", firstThread+1)
	for deadline := time.Now().Add(20 * time.Second); !slices.Contains(g.api.asked(), here); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the topic of the tab never got its start buttons; asked %q\nlog:\n%s", g.api.asked(), g.log)
		}
	}
	time.Sleep(1500 * time.Millisecond) // a message for the other tab would have been due by now
	if asked := g.api.asked(); slices.Contains(asked, there) {
		t.Errorf("the tab on a machine replies are off for got start buttons: asked %q", asked)
	}
	if !strings.Contains(g.log.String(), "buttons that start claude, codex") {
		t.Errorf("the log does not say what may be started:\n%s", g.log)
	}
}
