package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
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
	"github.com/moldabekov/herdr-push/internal/topics"
	"github.com/moldabekov/herdr-push/internal/watch"
)

// hermetic keeps a test away from the herdr, the config and the state of
// the machine it runs on, and returns a folder of its own.
func hermetic(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, filepath.Join(dir, strings.ToLower(name)))
	}
	t.Setenv("HERDR_SOCKET_PATH", filepath.Join(dir, "no-herdr.sock"))
	t.Setenv("HERDR_SESSION", "")
	return dir
}

// herdrApp writes a script that plays hc: `hc events` prints the lines and
// stays open, `hc read` prints theScreen, `hc server status` says that the
// server runs, and every other command fails.
func herdrApp(t *testing.T, lines ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake hc is a shell script")
	}
	dir := t.TempDir()
	events := filepath.Join(dir, "events")
	if err := os.WriteFile(events, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"events) cat '" + events + "'; exec sleep 60 ;;\n" +
		"read) printf '%s\\n' '" + theScreen + "' ;;\n" +
		"server) exit 0 ;;\n" +
		"*) exit 1 ;;\nesac\n"
	hc := filepath.Join(dir, "hc")
	if err := os.WriteFile(hc, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return hc
}

// theScreen is what the fake hc reads of every terminal.
const theScreen = "Allow this command? 1. Yes 2. No"

// hook is a webhook that records the events it is sent, and fails them all
// when it is down.
type hook struct {
	down   bool
	mu     sync.Mutex
	events []map[string]any
}

func (h *hook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var event map[string]any
	if err := json.NewDecoder(r.Body).Decode(&event); err == nil {
		h.mu.Lock()
		h.events = append(h.events, event)
		h.mu.Unlock()
	}
	if h.down {
		http.Error(w, "down", http.StatusInternalServerError)
	}
}

func (h *hook) got() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.events)
}

func newHook(t *testing.T, down bool) (*hook, string) {
	t.Helper()
	h := &hook{down: down}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return h, srv.URL
}

func writeConfig(t *testing.T, dir, text string) string {
	t.Helper()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// onlyTheFake points every Telegram service at a fake Bot API.
func onlyTheFake(t *testing.T) *botAPI {
	t.Helper()
	api := &botAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	telegramAPI = srv.URL
	t.Cleanup(func() { telegramAPI = "" })
	return api
}

func TestAReleaseSaysItsVersionAndAnyOtherBuildSaysDev(t *testing.T) {
	if got := versionString(); got != "dev" {
		t.Errorf("a test build, which has no version of its module, says %q, want dev", got)
	}
	before := version
	t.Cleanup(func() { version = before })
	version = "v1.2.3"
	if got := versionString(); got != "v1.2.3" {
		t.Errorf("a release build says %q, want v1.2.3", got)
	}
}

func TestInitWritesTheStarterConfigAndNeverOverwritesOne(t *testing.T) {
	path := filepath.Join(hermetic(t), "herdr-push", "config.toml")
	var out strings.Builder
	if err := initConfig(path, &out); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != config.Sample {
		t.Fatalf("init wrote %d bytes (%v), want the starter config", len(got), err)
	}
	if !strings.Contains(out.String(), "Wrote "+path) {
		t.Errorf("init said %q, want where it wrote", out.String())
	}
	if runtime.GOOS != "windows" {
		file, _ := os.Stat(path)
		folder, _ := os.Stat(filepath.Dir(path))
		if file.Mode().Perm() != 0o600 || folder.Mode().Perm() != 0o700 {
			t.Errorf("file %v, folder %v: the config can hold secrets, so only its owner may read it", file.Mode().Perm(), folder.Mode().Perm())
		}
	}
	const yours = "on = [\"blocked\"]\n"
	if err := os.WriteFile(path, []byte(yours), 0o600); err != nil {
		t.Fatal(err)
	}
	err := initConfig(path, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("init over a config: err = %v, want that it already exists", err)
	}
	if got, _ := os.ReadFile(path); string(got) != yours {
		t.Errorf("init changed a config that was there: it holds %q", got)
	}
}

func TestInitStopsWhereItCannotLook(t *testing.T) {
	dir := hermetic(t)
	file := filepath.Join(dir, "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := initConfig(filepath.Join(file, "config.toml"), io.Discard)
	if err == nil || strings.Contains(err.Error(), "already exists") {
		t.Errorf("init under a file: err = %v, want the error of the file system", err)
	}
}

func TestWithoutAConfigEveryCommandSaysToRunInit(t *testing.T) {
	path := filepath.Join(hermetic(t), "none.toml")
	for name, cmd := range map[string]func() error{
		"test":         func() error { return test(path, io.Discard) },
		"watch":        func() error { return follow(context.Background(), path) },
		"topics clear": func() error { return topicsCmd(path, "clear") },
	} {
		if err := cmd(); err == nil || !strings.Contains(err.Error(), "run `herdr-push init` first") {
			t.Errorf("%s: err = %v, want it to say to run init", name, err)
		}
	}
}

func TestTestSendsToEveryServiceAndCountsTheFailures(t *testing.T) {
	dir := hermetic(t)
	up, upURL := newHook(t, false)
	down, downURL := newHook(t, true)
	path := writeConfig(t, dir, `
[[notify]]
type = "webhook"
url = "`+upURL+`"

[[notify]]
type = "webhook"
url = "`+downURL+`"
`)
	var out strings.Builder
	err := test(path, &out)
	if err == nil || err.Error() != "1 of 2 services failed" {
		t.Errorf("err = %v, want that 1 of 2 services failed", err)
	}
	if !strings.Contains(out.String(), "✓ webhook\n") || !strings.Contains(out.String(), "✗ webhook: ") {
		t.Errorf("test said %q, want a line for each service", out.String())
	}
	for name, h := range map[string]*hook{"up": up, "down": down} {
		if got := h.got(); len(got) != 1 || got[0]["event"] != "test" {
			t.Errorf("the %s service was sent %v, want one test event", name, got)
		}
	}
}

func TestTheHerdrThatIsAskedForIsFollowedEvenWhileItIsDown(t *testing.T) {
	dir := hermetic(t)
	for _, source := range []string{"core", "tui"} {
		c := &config.Config{Source: source, HC: filepath.Join(dir, "no-hc"), Socket: filepath.Join(dir, "no.sock")}
		bs, err := backends(context.Background(), c)
		if err != nil || len(bs) != 1 || bs[0].Name() != source {
			t.Errorf("source %s: %v, %v; want that one, so that it is tried again", source, names(bs), err)
		}
	}
}

func TestAutoFollowsEveryHerdrThatRuns(t *testing.T) {
	dir := hermetic(t)
	c := &config.Config{Source: "auto", HC: herdrApp(t), Socket: filepath.Join(dir, "no.sock")}
	if bs, err := backends(context.Background(), c); err != nil || !slices.Equal(names(bs), []string{"core"}) {
		t.Errorf("the herdr app runs, the TUI does not: %v, %v; want core", names(bs), err)
	}
	c.HC = filepath.Join(dir, "no-hc")
	_, err := backends(context.Background(), c)
	if err == nil || !strings.Contains(err.Error(), "found neither the herdr app (hc) nor a running herdr TUI") {
		t.Errorf("neither runs: err = %v, want that it found neither", err)
	}
}

func names(bs []herdr.Backend) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Name())
	}
	return out
}

func TestTheReplySideHearsWhatTheWatcherSendsAndWhatChanges(t *testing.T) {
	n := config.Notify{Users: []int64{7, 8}}
	bot := &notify.Telegram{}
	w := &watch.Watcher{}
	byName := map[string]herdr.Backend{"core": &herdr.Core{}}
	r := answering(n, bot, w, byName, 12)
	if r.Bot != bot || r.Watcher != w || r.ScreenLines != 12 || !slices.Equal(r.AllowedUsers, n.Users) || r.Backends["core"] != byName["core"] {
		t.Errorf("the reply side is %+v, want the bot, the watcher, the backends, the users and the lines it was given", r)
	}
	if w.OnSent == nil || w.OnChange == nil {
		t.Error("the watcher does not tell the reply side what it sent and what changed")
	}
}

func TestWatchTellsTheServicesOfAnAgentThatWaits(t *testing.T) {
	dir := hermetic(t)
	h, url := newHook(t, false)
	waits := `{"channel":null,"seq":10,"terminals":[` +
		`{"address":"t1","created_ms":1765000000001,"pid":11,"parent":null,"state":"live","labels":{"where":"api / 1","herdr.space":"s1","herdr.tab":"b1"},` +
		`"foreground":{"name":"claude","pid":21,"cwd":"/w/api","argv":["claude"]},"status":{"app":"claude-code","state":"blocked","kind":"permission"}}]}`
	path := writeConfig(t, dir, `
source = "core"
hc = "`+herdrApp(t, waits)+`"
screen_lines = 3

[[notify]]
type = "webhook"
url = "`+url+`"
`)
	said := &logged{}
	before := log.Writer()
	log.SetOutput(said)
	t.Cleanup(func() { log.SetOutput(before) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- follow(ctx, path) }()

	deadline := time.Now().Add(15 * time.Second)
	for len(h.got()) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the webhook was told nothing of the agent that waits; log:\n%s", said)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := h.got()[0]; got["event"] != "blocked" || got["address"] != "t1" || got["screen"] != theScreen {
		t.Errorf("the webhook was told %v, want that the agent in t1 waits, with its screen", got)
	}
	cancel()
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("watch ended with %v, want no error when it is stopped", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not end when it was stopped")
	}
}

func TestWatchWithoutAHerdrSaysSo(t *testing.T) {
	dir := hermetic(t)
	_, url := newHook(t, false)
	path := writeConfig(t, dir, `
hc = "`+filepath.Join(dir, "no-hc")+`"
socket = "`+filepath.Join(dir, "no.sock")+`"

[[notify]]
type = "webhook"
url = "`+url+`"
`)
	err := follow(context.Background(), path)
	if err == nil || !strings.Contains(err.Error(), "found neither") {
		t.Errorf("err = %v, want that it found no herdr", err)
	}
}

const telegramConfig = `
[[notify]]
type = "telegram"
token = "123456:secret"
chat_id = "42"
`

func TestTopicsClearDeletesTheTopicsItRemembers(t *testing.T) {
	dir := hermetic(t)
	api := onlyTheFake(t)
	c, err := config.Load(writeConfig(t, dir, telegramConfig))
	if err != nil {
		t.Fatal(err)
	}
	store := &topics.Store{Path: topics.StatePath("123456", "42")}
	remembered := topics.State{Topics: []topics.Topic{{ID: "core/t1@1", Thread: firstThread, Name: "api / 1 · zsh @mbp"}}}
	if err := store.Save(remembered); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := clearTopics(context.Background(), c, &out); err != nil {
		t.Fatal(err)
	}
	if got := api.asked(); !slices.Contains(got, "deleteForumTopic 777") {
		t.Errorf("asked %q, want the topic deleted", got)
	}
	if !strings.Contains(out.String(), "chat 42:\n  deleted the topic api / 1 · zsh @mbp\n") {
		t.Errorf("topics clear said %q, want which topic of which chat it deleted", out.String())
	}
	if strings.Contains(out.String(), "nothing to clear") || strings.Contains(out.String(), "no telegram service") {
		t.Errorf("topics clear said %q after it deleted a topic", out.String())
	}
	if _, err := os.Stat(store.Path); !os.IsNotExist(err) {
		t.Errorf("the state file is still there (%v)", err)
	}
}

func TestTopicsClearWithNothingToClearAsksTelegramNothing(t *testing.T) {
	dir := hermetic(t)
	api := onlyTheFake(t)
	c, err := config.Load(writeConfig(t, dir, telegramConfig))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := clearTopics(context.Background(), c, &out); err != nil {
		t.Fatal(err)
	}
	if got := api.asked(); len(got) != 0 {
		t.Errorf("asked %q, want nothing", got)
	}
	if !strings.Contains(out.String(), "nothing to clear: herdr-push remembers no topic here") || strings.Contains(out.String(), "no telegram service") {
		t.Errorf("topics clear said %q, want that there was nothing to clear in the chat of its service", out.String())
	}
}

func TestTopicsClearSetsTheBotBackAlsoWhenNoTopicIsLeft(t *testing.T) {
	dir := hermetic(t)
	api := onlyTheFake(t)
	c, err := config.Load(writeConfig(t, dir, telegramConfig))
	if err != nil {
		t.Fatal(err)
	}
	store := &topics.Store{Path: topics.StatePath("123456", "42")}
	if err := store.Save(topics.State{Before: map[string]bool{"has_topics_enabled": false}}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := clearTopics(context.Background(), c, &out); err != nil {
		t.Fatal(err)
	}
	if got := api.asked(); !slices.Equal(got, []string{"setMySettings"}) {
		t.Errorf("asked %q, want the settings set back", got)
	}
	if !strings.Contains(out.String(), "set back of the bot: has_topics_enabled = false") || strings.Contains(out.String(), "nothing to clear") {
		t.Errorf("topics clear said %q, want what it set back", out.String())
	}
}

func TestTheTopicsClearCommandClearsTheChatsOfItsConfig(t *testing.T) {
	dir := hermetic(t)
	api := onlyTheFake(t)
	path := writeConfig(t, dir, telegramConfig)
	store := &topics.Store{Path: topics.StatePath("123456", "42")}
	if err := store.Save(topics.State{Topics: []topics.Topic{{ID: "core/t1@1", Thread: firstThread, Name: "api / 1"}}}); err != nil {
		t.Fatal(err)
	}
	if err := topicsCmd(path, "clear"); err != nil {
		t.Fatal(err)
	}
	if got := api.asked(); !slices.Equal(got, []string{"deleteForumTopic 777"}) {
		t.Errorf("asked %q, want the remembered topic deleted", got)
	}
}

func TestTopicsClearWithoutATelegramServiceSaysSo(t *testing.T) {
	dir := hermetic(t)
	_, url := newHook(t, false)
	c, err := config.Load(writeConfig(t, dir, "[[notify]]\ntype = \"webhook\"\nurl = \""+url+"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := clearTopics(context.Background(), c, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "The config has no telegram service.") {
		t.Errorf("topics clear said %q, want that there is no telegram service", out.String())
	}
}
