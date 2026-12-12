package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/moldabekov/herdr-push/internal/notify"
)

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadExpandsSecretsAndFillsDefaults(t *testing.T) {
	t.Setenv("HP_TOKEN", "123:abc")
	c, err := Load(write(t, `
[[notify]]
type = "telegram"
token = "${HP_TOKEN}"
chat_id = "42"
reply = true

[[notify]]
type = "ntfy"
topic = "x"
on = ["blocked"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Notify[0].Token != "123:abc" || c.Source != "auto" || *c.ScreenLines != 8 || *c.Cooldown != 10 {
		t.Errorf("config = %+v", c)
	}
	if strings.Join(c.On, ",") != "blocked,done,error" {
		t.Errorf("on = %v", c.On)
	}
	if !c.Notify[1].Wants("blocked", c.On) || c.Notify[1].Wants("done", c.On) || !c.Notify[1].Wants("test", c.On) {
		t.Error("per-service on is not honoured")
	}
}

func TestLoadRejectsMistakes(t *testing.T) {
	cases := map[string]string{
		"no [[notify]]":               `on = ["done"]`,
		"unknown type":                "[[notify]]\ntype = \"pager\"",
		"url is required":             "[[notify]]\ntype = \"slack\"",
		"unknown keys":                "[[notify]]\ntype = \"slack\"\nurl = \"x\"\nchanel = \"y\"",
		"unknown event":               "on = [\"finished\"]\n[[notify]]\ntype = \"slack\"\nurl = \"x\"",
		"only supported for telegram": "[[notify]]\ntype = \"slack\"\nurl = \"x\"\nreply = true",
		"HP_UNSET":                    "[[notify]]\ntype = \"slack\"\nurl = \"${HP_UNSET}\"",
		"not auto, core or tui":       "source = \"both\"\n[[notify]]\ntype = \"slack\"\nurl = \"x\"",
	}
	for want, content := range cases {
		if _, err := Load(write(t, content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want it to mention %q", content, err, want)
		}
	}
}

func TestTheSampleLoadsOnceAServiceIsUncommented(t *testing.T) {
	sample := strings.Replace(Sample, "# [[notify]]\n# type = \"discord\"\n# url = \"${DISCORD_WEBHOOK_URL}\"", "[[notify]]\ntype = \"discord\"\nurl = \"https://example.com/d\"", 1)
	if sample == Sample {
		t.Fatal("the sample's discord block changed; update this test")
	}
	c, err := Load(write(t, sample))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Notify) != 1 || c.Notify[0].Type != "discord" {
		t.Errorf("notify = %+v", c.Notify)
	}
}

const telegramReply = "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nreply = true\n"

// Replies are a keyboard for the person's machines. In a group the chat id
// lets everyone in, so the config must name who may answer.
func TestRepliesInAGroupNeedAListOfUsers(t *testing.T) {
	if _, err := Load(write(t, telegramReply+"chat_id = \"-100500\"\n")); err == nil || !strings.Contains(err.Error(), "allowed_users") {
		t.Errorf("a group chat without allowed_users: err = %v", err)
	}
	if _, err := Load(write(t, telegramReply+"chat_id = \"@mychannel\"\n")); err == nil || !strings.Contains(err.Error(), "allowed_users") {
		t.Errorf("a chat named by username without allowed_users: err = %v", err)
	}
	c, err := Load(write(t, telegramReply+"chat_id = \"-100500\"\nallowed_users = [\"42\", \"43\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Notify[0].Users; len(got) != 2 || got[0] != 42 || got[1] != 43 {
		t.Errorf("users = %v, want 42 and 43", got)
	}
	// A private chat needs no list: its id is the one person's id.
	if _, err := Load(write(t, telegramReply+"chat_id = \"123\"\n")); err != nil {
		t.Errorf("a private chat: %v", err)
	}
}

func TestAllowedUsersMistakesAreRejected(t *testing.T) {
	cases := map[string]string{
		"is not a Telegram user id": telegramReply + "chat_id = \"123\"\nallowed_users = [\"alice\"]\n",
		"needs reply = true":        "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\nallowed_users = [\"42\"]\n",
	}
	for want, content := range cases {
		if _, err := Load(write(t, content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want it to mention %q", content, err, want)
		}
	}
}

// A Telegram account that can answer is a keyboard for every machine herdr
// reaches. Unless told otherwise, that is this machine only.
func TestRepliesActOnThisMachineUnlessOthersAreListed(t *testing.T) {
	c, err := Load(write(t, telegramReply+"chat_id = \"123\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	bot := c.Notify[0].Notifier().(*notify.Telegram)
	if !bot.Answers("t7") || bot.Answers("prod/t3") {
		t.Errorf("by default: answers t7 = %v, prod/t3 = %v; want this machine only", bot.Answers("t7"), bot.Answers("prod/t3"))
	}
	c, err = Load(write(t, telegramReply+"chat_id = \"123\"\nreply_machines = [\"staging\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	bot = c.Notify[0].Notifier().(*notify.Telegram)
	if bot.Answers("t7") || !bot.Answers("staging/t3") || bot.Answers("prod/t3") {
		t.Errorf("with reply_machines = [staging]: t7 = %v, staging/t3 = %v, prod/t3 = %v", bot.Answers("t7"), bot.Answers("staging/t3"), bot.Answers("prod/t3"))
	}
	// Without reply = true nothing answers anywhere.
	c, err = Load(write(t, "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if bot = c.Notify[0].Notifier().(*notify.Telegram); bot.Answers("t7") {
		t.Error("a bot without reply = true answers")
	}
}

func TestReplyMachinesMistakesAreRejected(t *testing.T) {
	private := telegramReply + "chat_id = \"123\"\n"
	cases := map[string]string{
		"needs reply = true":      "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\nreply_machines = [\"local\"]\n",
		"reply_machines is empty": private + "reply_machines = []\n",
		"is not a machine name":   private + "reply_machines = [\"vps/t3\"]\n",
	}
	for want, content := range cases {
		if _, err := Load(write(t, content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want it to mention %q", content, err, want)
		}
	}
	if _, err := Load(write(t, private+"reply_machines = [\"*\"]\n")); err != nil {
		t.Errorf("reply_machines = [\"*\"]: %v", err)
	}
}

func TestTheSampleNamesTheSettingsThatDecideWhoMayAnswer(t *testing.T) {
	for _, key := range []string{"# reply = false", "# reply_machines = [\"local\"]", "# allowed_users = ["} {
		if !strings.Contains(Sample, key) {
			t.Errorf("the sample config does not mention %q", key)
		}
	}
}

// A Telegram notification is laid out for reading unless the plain one is
// asked for: the way out when an app shows the rich layout badly.
func TestTheTelegramLayoutIsRichUnlessPlainIsAsked(t *testing.T) {
	telegram := "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\n"
	for layout, plain := range map[string]bool{"": false, "layout = \"rich\"\n": false, "layout = \"plain\"\n": true} {
		c, err := Load(write(t, telegram+layout))
		if err != nil {
			t.Fatalf("%q: %v", layout, err)
		}
		bot := c.Notify[0].Notifier().(*notify.Telegram)
		if bot.Plain != plain || bot.Full() == plain {
			t.Errorf("%q: plain = %v, takes the whole screen = %v", layout, bot.Plain, bot.Full())
		}
	}
}

func TestLayoutMistakesAreRejected(t *testing.T) {
	cases := map[string]string{
		"is not rich, plain or topics": "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\nlayout = \"fancy\"\n",
		"layout is only for telegram":  "[[notify]]\ntype = \"slack\"\nurl = \"x\"\nlayout = \"plain\"\n",
	}
	for want, content := range cases {
		if _, err := Load(write(t, content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want it to mention %q", content, err, want)
		}
	}
}

// The topics layout keeps a topic for every terminal. It is the rich layout
// otherwise, and only for a chat that one person has with the bot.
func TestTheTopicsLayoutIsForAPrivateChatWithReplies(t *testing.T) {
	telegram := "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\nreply = true\n"
	for layout, topics := range map[string]bool{"": false, "layout = \"rich\"\n": false, "layout = \"plain\"\n": false, "layout = \"topics\"\n": true} {
		c, err := Load(write(t, telegram+layout))
		if err != nil {
			t.Fatalf("%q: %v", layout, err)
		}
		if got := c.Notify[0].Topics(); got != topics {
			t.Errorf("%q: Topics() = %v, want %v", layout, got, topics)
		}
		if bot := c.Notify[0].Notifier().(*notify.Telegram); topics && bot.Plain {
			t.Errorf("%q: the notifications are plain, want them laid out as in the rich layout", layout)
		}
	}
	slack := Notify{Type: "slack", Layout: "topics"}
	if slack.Topics() {
		t.Error("a slack service keeps topics")
	}
}

func TestTopicsLayoutMistakesAreRejected(t *testing.T) {
	cases := map[string]string{
		"needs reply = true":          "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\nlayout = \"topics\"\n",
		"a private chat with the bot": "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"-100123\"\nreply = true\nallowed_users = [\"5\"]\nlayout = \"topics\"\n",
		"layout is only for telegram": "[[notify]]\ntype = \"slack\"\nurl = \"x\"\nlayout = \"topics\"\n",
	}
	for want, content := range cases {
		if _, err := Load(write(t, content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want it to mention %q", content, err, want)
		}
	}
	// A chat that is named, not numbered, is a channel.
	named := "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"@somechannel\"\nreply = true\nallowed_users = [\"5\"]\nlayout = \"topics\"\n"
	if _, err := Load(write(t, named)); err == nil || !strings.Contains(err.Error(), "a private chat with the bot") {
		t.Errorf("a named chat: err = %v, want it refused", err)
	}
}

func TestTheSampleNamesTheTopicsLayout(t *testing.T) {
	if !strings.Contains(Sample, `"topics": `) {
		t.Error("the sample config does not mention the topics layout")
	}
}

func TestTheSampleSaysWhatTelegramGetsOfAScreen(t *testing.T) {
	for _, words := range []string{"# layout = \"rich\"", "a picture of its screen", "more than screen_lines"} {
		if !strings.Contains(Sample, words) {
			t.Errorf("the sample config does not mention %q", words)
		}
	}
}

// A telegram service with topics.
const topicsService = "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\nreply = true\nlayout = \"topics\"\n"

// start lists the commands a person may start in a shell from its topic.
// Left out, there are none: nothing is typed into a shell.
func TestStartListsTheCommandsThatStartAnAgent(t *testing.T) {
	c, err := Load(write(t, topicsService+"start = [\"claude\", \"codex --full-auto\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"claude", "codex --full-auto"}
	if got := c.Notify[0].Start; !slices.Equal(got, want) {
		t.Errorf("Start = %q, want %q", got, want)
	}
	if bot := c.Notify[0].Notifier().(*notify.Telegram); !slices.Equal(bot.Start, want) {
		t.Errorf("the bot starts %q, want %q", bot.Start, want)
	}
	if c, err = Load(write(t, topicsService)); err != nil {
		t.Fatal(err)
	}
	if bot := c.Notify[0].Notifier().(*notify.Telegram); len(c.Notify[0].Start) != 0 || len(bot.Start) != 0 {
		t.Errorf("without start the service starts %q and the bot %q, want nothing", c.Notify[0].Start, bot.Start)
	}
}

// A command is typed into a shell as it stands, and travels to Telegram and
// back in a button. So it is one line, and short enough for a button.
func TestStartMistakesAreRejected(t *testing.T) {
	longest := strings.Repeat("a", notify.MaxStart)
	if _, err := Load(write(t, topicsService+"start = [\""+longest+"\"]\n")); err != nil {
		t.Errorf("a command of %d bytes: %v", notify.MaxStart, err)
	}
	nine := "start = [\"a1\", \"a2\", \"a3\", \"a4\", \"a5\", \"a6\", \"a7\", \"a8\", \"a9\"]\n"
	telegram := "[[notify]]\ntype = \"telegram\"\ntoken = \"t\"\nchat_id = \"123\"\nreply = true\n"
	cases := map[string]string{
		topicsService + "start = [\"\"]\n":                                  "an entry is empty",
		topicsService + "start = [\"claude\", \"  \"]\n":                    "an entry is empty",
		topicsService + "start = [\"claude\\nrm -rf x\"]\n":                 "one line without control characters",
		topicsService + "start = [\"claude\\u0007\"]\n":                     "one line without control characters",
		topicsService + "start = [\"claude\\u001b[31m\"]\n":                 "one line without control characters",
		topicsService + nine:                                                "at most 8",
		topicsService + "start = [\"" + longest + "a\"]\n":                  "too long",
		topicsService + "start = [\"claude\", \"claude\"]\n":                "listed twice",
		telegram + "start = [\"claude\"]\n":                                 `start needs layout = "topics"`,
		telegram + "layout = \"rich\"\nstart = [\"claude\"]\n":              `start needs layout = "topics"`,
		"[[notify]]\ntype = \"slack\"\nurl = \"x\"\nstart = [\"claude\"]\n": `start needs layout = "topics"`,
	}
	for content, want := range cases {
		if _, err := Load(write(t, content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want it to mention %q", content, err, want)
		}
	}
}

func TestTheSampleNamesStart(t *testing.T) {
	if !strings.Contains(Sample, `# start = ["claude"]`) {
		t.Error("the sample config does not show start")
	}
}
