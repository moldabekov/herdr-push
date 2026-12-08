package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
