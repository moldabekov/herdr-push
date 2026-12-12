// Package config loads herdr-push's TOML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/moldabekov/herdr-push/internal/notify"
)

// Config is the whole file.
type Config struct {
	// On lists the events that notify: blocked, done, error.
	On []string `toml:"on"`
	// Source picks the herdr runtime: auto (every one that is running),
	// core (the herdr app) or tui.
	Source string `toml:"source"`
	// ScreenLines is how many lines of the agent's screen a notification
	// shows; 0 shows none.
	ScreenLines *int `toml:"screen_lines"`
	// Cooldown is the shortest time, in seconds, between two notifications of
	// the same event for the same agent.
	Cooldown *int `toml:"cooldown"`
	// MinWorking is how long, in seconds, an agent must have worked on a turn
	// for its end to notify, so quick answers stay quiet. 0 notifies every turn.
	MinWorking *int `toml:"min_working"`
	// HC is the hc binary for herdr-core; Socket the herdr TUI socket.
	HC     string `toml:"hc"`
	Socket string `toml:"socket"`

	Notify []Notify `toml:"notify"`
}

// Notify is one [[notify]] table.
type Notify struct {
	Type string   `toml:"type"` // telegram, discord, slack, ntfy, bark, webhook
	On   []string `toml:"on"`   // overrides the top-level on for this service

	// telegram
	Token  string `toml:"token"`
	ChatID string `toml:"chat_id"`
	Reply  bool   `toml:"reply"` // answer agents by replying to a notification
	// AllowedUsers lists the Telegram user ids that may answer. A group chat
	// needs it; a private chat does not. Users holds them once checked.
	AllowedUsers []string `toml:"allowed_users"`
	Users        []int64  `toml:"-"`
	// ReplyMachines lists the machines whose agents may be answered: "local"
	// for the one that runs herdr-push, others by name, "*" for all.
	ReplyMachines []string `toml:"reply_machines"`
	// Layout is how a notification looks: "rich" (laid out for reading,
	// with a picture of the screen) unless it says "plain". "topics" is the
	// rich layout, and a topic for every terminal of the herdr window.
	Layout string `toml:"layout"`
	// Start lists the commands that start an agent in a shell, from the
	// topic of that shell: each is typed there as it stands. It needs
	// layout = "topics". Left out: nothing is typed into a shell.
	Start []string `toml:"start"`

	// discord, slack, webhook
	URL     string            `toml:"url"`
	Headers map[string]string `toml:"headers"`
	Secret  string            `toml:"secret"`

	// ntfy, bark
	Server    string `toml:"server"`
	Topic     string `toml:"topic"`
	DeviceKey string `toml:"device_key"`
}

// DefaultPath is ~/.config/herdr-push/config.toml, or under XDG_CONFIG_HOME.
func DefaultPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "herdr-push", "config.toml")
}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expand replaces ${NAME} with the environment variable, so secrets can stay
// out of the file.
func expand(s string) (string, error) {
	var missing []string
	out := envRef.ReplaceAllStringFunc(s, func(ref string) string {
		name := envRef.FindStringSubmatch(ref)[1]
		v, ok := os.LookupEnv(name)
		if !ok {
			missing = append(missing, name)
		}
		return v
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("environment variable %s is not set", strings.Join(missing, ", "))
	}
	return out, nil
}

// Load reads and checks a config file.
func Load(path string) (*Config, error) {
	var c Config
	md, err := toml.DecodeFile(path, &c)
	if err != nil {
		return nil, err
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("%s: unknown keys: %s", path, strings.Join(keys, ", "))
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

var events = map[string]bool{"blocked": true, "done": true, "error": true}

func checkOn(on []string) error {
	for _, e := range on {
		if !events[e] {
			return fmt.Errorf("on: unknown event %q (use blocked, done, error)", e)
		}
	}
	return nil
}

func (c *Config) check() error {
	if err := c.defaults(); err != nil {
		return err
	}
	if len(c.Notify) == 0 {
		return errors.New("no [[notify]] service configured")
	}
	replies := 0
	for i := range c.Notify {
		n := &c.Notify[i]
		if err := n.resolve(); err != nil {
			return fmt.Errorf("notify %d (%s): %w", i+1, n.Type, err)
		}
		if required[n.Type] == nil {
			return fmt.Errorf("notify %d: unknown type %q (use telegram, discord, slack, ntfy, bark, webhook)", i+1, n.Type)
		}
		if err := n.complete(); err != nil {
			return fmt.Errorf("notify %d (%s): %w", i+1, n.Type, err)
		}
		if n.Reply {
			replies++
		}
	}
	if replies > 1 {
		return errors.New("reply = true can be set on one telegram service only")
	}
	return nil
}

// defaults fills in what the file leaves out, and checks the settings that
// are for every service.
func (c *Config) defaults() error {
	if c.On == nil {
		c.On = []string{"blocked", "done", "error"}
	}
	if err := checkOn(c.On); err != nil {
		return err
	}
	switch c.Source {
	case "":
		c.Source = "auto"
	case "auto", "core", "tui":
	default:
		return fmt.Errorf("source: %q is not auto, core or tui", c.Source)
	}
	if c.ScreenLines == nil {
		n := 8
		c.ScreenLines = &n
	}
	if c.Cooldown == nil {
		n := 10
		c.Cooldown = &n
	}
	if c.MinWorking == nil {
		n := 30
		c.MinWorking = &n
	}
	if *c.MinWorking < 0 || *c.Cooldown < 0 || *c.ScreenLines < 0 {
		return errors.New("min_working, cooldown and screen_lines cannot be negative")
	}
	return nil
}

// required are the settings each type of service cannot do without.
var required = map[string][]string{
	"telegram": {"token", "chat_id"}, "discord": {"url"}, "slack": {"url"},
	"webhook": {"url"}, "ntfy": {"topic"}, "bark": {"device_key"},
}

// resolve fills in what a service's settings take from the environment, and
// checks its events.
func (n *Notify) resolve() error {
	for _, f := range []*string{&n.Token, &n.ChatID, &n.URL, &n.Secret, &n.Server, &n.Topic, &n.DeviceKey} {
		v, err := expand(*f)
		if err != nil {
			return err
		}
		*f = v
	}
	for k, v := range n.Headers {
		ev, err := expand(v)
		if err != nil {
			return fmt.Errorf("header %s: %w", k, err)
		}
		n.Headers[k] = ev
	}
	return checkOn(n.On)
}

// complete checks that a service of a known type has what it needs.
func (n *Notify) complete() error {
	values := map[string]string{"token": n.Token, "chat_id": n.ChatID, "url": n.URL, "topic": n.Topic, "device_key": n.DeviceKey}
	for _, k := range required[n.Type] {
		if values[k] == "" {
			return fmt.Errorf("%s is required", k)
		}
	}
	if err := n.checkReply(); err != nil {
		return err
	}
	if err := n.checkLayout(); err != nil {
		return err
	}
	return n.checkStart()
}

// checkReply checks the settings that decide who may answer agents.
func (n *Notify) checkReply() error {
	if !n.Reply {
		if len(n.AllowedUsers) > 0 {
			return errors.New("allowed_users needs reply = true")
		}
		if n.ReplyMachines != nil {
			return errors.New("reply_machines needs reply = true")
		}
		return nil
	}
	if n.Type != "telegram" {
		return errors.New("reply is only supported for telegram")
	}
	n.Users = nil
	for _, u := range n.AllowedUsers {
		id, err := strconv.ParseInt(strings.TrimSpace(u), 10, 64)
		if err != nil || id <= 0 {
			return fmt.Errorf("allowed_users: %q is not a Telegram user id (a positive number)", u)
		}
		n.Users = append(n.Users, id)
	}
	// A private chat's id is a positive number: the id of the one person in
	// it. Anything else is a group or a channel, where the chat id lets in
	// everyone who can post there.
	if id, err := strconv.ParseInt(n.ChatID, 10, 64); (err != nil || id <= 0) && len(n.Users) == 0 {
		return errors.New("reply in a group needs allowed_users: the Telegram user ids that may answer agents")
	}
	return n.checkMachines()
}

// The layouts of a Telegram notification.
const (
	layoutRich   = "rich"
	layoutPlain  = "plain"
	layoutTopics = "topics"
)

// checkLayout checks how a service's notifications are to look.
func (n *Notify) checkLayout() error {
	switch {
	case n.Layout == "":
		return nil
	case n.Type != "telegram":
		return errors.New("layout is only for telegram")
	case n.Layout == layoutRich, n.Layout == layoutPlain:
		return nil
	case n.Layout != layoutTopics:
		return fmt.Errorf("layout: %q is not rich, plain or topics", n.Layout)
	case !n.Reply:
		return errors.New(`layout = "topics" needs reply = true`)
	}
	// A bot has topics in the chat one person has with it. That chat's id
	// is the person's: a positive number.
	if id, err := strconv.ParseInt(n.ChatID, 10, 64); err != nil || id <= 0 {
		return errors.New(`layout = "topics" is for a private chat with the bot: chat_id must be your own id, a positive number`)
	}
	return nil
}

// maxStart is how many commands a service may list to start: each is a
// button under one message.
const maxStart = 8

// checkStart checks the commands that may be started in a shell. One is
// typed into a shell as it stands and comes back from Telegram in a button,
// so it is one line, and short enough for a button.
func (n *Notify) checkStart() error {
	switch {
	case len(n.Start) == 0:
		return nil
	case !n.Topics():
		return errors.New(`start needs layout = "topics": a command is started from the topic of its shell`)
	case len(n.Start) > maxStart:
		return fmt.Errorf("start: %d commands, at most %d fit under a message", len(n.Start), maxStart)
	}
	for i, command := range n.Start {
		switch {
		case strings.TrimSpace(command) == "":
			return errors.New("start: an entry is empty")
		case strings.ContainsFunc(command, unicode.IsControl):
			return fmt.Errorf("start: %q must be one line without control characters", command)
		case len(command) > notify.MaxStart:
			return fmt.Errorf("start: %q is too long: a command has at most %d bytes, to fit a button", command, notify.MaxStart)
		case slices.Contains(n.Start[:i], command):
			return fmt.Errorf("start: %q is listed twice", command)
		}
	}
	return nil
}

// Topics reports whether the service keeps a topic for every terminal of
// the herdr window.
func (n Notify) Topics() bool { return n.Type == "telegram" && n.Layout == layoutTopics }

// checkMachines checks where replies may act. Left out, that is the machine
// that runs herdr-push and no other: a Telegram account that can answer is a
// keyboard for every machine herdr reaches.
func (n *Notify) checkMachines() error {
	if n.ReplyMachines == nil {
		n.ReplyMachines = []string{notify.LocalMachine}
		return nil
	}
	if len(n.ReplyMachines) == 0 {
		return errors.New(`reply_machines is empty, so replies would act nowhere; leave it out for ["local"], or set reply = false`)
	}
	for _, m := range n.ReplyMachines {
		if m == "" || strings.ContainsAny(m, "/ \t\r\n") {
			return fmt.Errorf("reply_machines: %q is not a machine name (for the address prod/t3, the name is prod)", m)
		}
	}
	return nil
}

// Notifier builds the notifier for one [[notify]] table.
func (n Notify) Notifier() notify.Notifier {
	switch n.Type {
	case "telegram":
		return &notify.Telegram{
			Token: n.Token, ChatID: n.ChatID, ReplyHint: n.Reply, ReplyMachines: n.ReplyMachines,
			Plain: n.Layout == layoutPlain, Start: n.Start,
		}
	case "discord":
		return &notify.Discord{URL: n.URL}
	case "slack":
		return &notify.Slack{URL: n.URL}
	case "ntfy":
		return &notify.Ntfy{Server: n.Server, Topic: n.Topic, Token: n.Token}
	case "bark":
		return &notify.Bark{Server: n.Server, DeviceKey: n.DeviceKey}
	default:
		return &notify.Webhook{URL: n.URL, Headers: n.Headers, Secret: n.Secret}
	}
}

// Wants reports whether this service takes the event.
func (n Notify) Wants(event string, global []string) bool {
	on := n.On
	if on == nil {
		on = global
	}
	for _, e := range on {
		if e == event {
			return true
		}
	}
	return event == "test"
}

// Sample is the file `herdr-push init` writes.
const Sample = `# herdr-push: notifications from herdr agents.
# Secrets can come from the environment: token = "${TELEGRAM_BOT_TOKEN}".

# Which changes notify: blocked (waiting for you), done (finished a turn), error.
on = ["blocked", "done", "error"]

# Which herdr to follow: auto (every one that is running), core (the herdr app)
# or tui (the herdr TUI).
source = "auto"

# A finished turn notifies only when the agent worked on it for at least this
# many seconds, so quick answers stay quiet. 0 = every turn. blocked always notifies.
min_working = 30

# Lines of the agent's screen to include, so you can see what it asks. 0 = none.
# The screen can contain code and secrets: keep it low for services you share.
# Telegram gets more than screen_lines, unless this is 0. In its rich layout:
# what the agent wrote last, and a picture of its screen (60 lines at most).
# With reply = true: at least 30 lines of a prompt, so that its choices can
# be shown as buttons. Every other service gets screen_lines and no more.
screen_lines = 8

# Uncomment the services you use. Several can be on at once.

# [[notify]]
# type = "telegram"
# token = "${TELEGRAM_BOT_TOKEN}"   # from @BotFather
# chat_id = "123456789"             # your chat with the bot; see the README
# reply = false                     # true: reply to a notification to answer that agent
# reply_machines = ["local"]        # where a reply may act: this machine; add others by name, or "*"
# allowed_users = ["123456789"]     # needed in a group chat: the Telegram user ids that may answer
# layout = "rich"                   # "plain": text and screen_lines lines of the screen, no picture
#                                   # "topics": rich, and a topic for every terminal of the herdr
#                                   # window; needs reply = true, see "Topics" in the README
# start = ["claude"]                # with topics: buttons that start an agent in a shell, each
#                                   # command typed there as it stands; left out: none

# [[notify]]
# type = "discord"
# url = "${DISCORD_WEBHOOK_URL}"    # channel settings > Integrations > Webhooks

# [[notify]]
# type = "slack"
# url = "${SLACK_WEBHOOK_URL}"      # an incoming webhook

# [[notify]]
# type = "ntfy"
# topic = "herdr-change-me-to-something-random"
# # server = "https://ntfy.sh"     # or your own ntfy server
# # token = "${NTFY_TOKEN}"        # for protected topics

# [[notify]]
# type = "bark"
# device_key = "${BARK_DEVICE_KEY}"
# # server = "https://api.day.app"

# [[notify]]
# type = "webhook"
# url = "https://example.com/herdr"
# secret = "${WEBHOOK_SECRET}"     # signs the body: X-Herdr-Push-Signature: sha256=<hex>
# on = ["blocked"]                 # any service can narrow the events it gets
`
