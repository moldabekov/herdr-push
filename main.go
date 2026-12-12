// herdr-push sends herdr agent notifications to Telegram, Discord, Slack,
// ntfy, Bark or any webhook, from the herdr app (herdr-core) and the herdr TUI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/moldabekov/herdr-push/internal/config"
	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
	"github.com/moldabekov/herdr-push/internal/reply"
	"github.com/moldabekov/herdr-push/internal/watch"
)

// version is set by the release build; `go install` builds read it from the
// module version instead.
var version = "dev"

func versionString() string {
	if version == "dev" {
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			return bi.Main.Version
		}
	}
	return version
}

const usage = `herdr-push: herdr agent notifications for Telegram, Discord, Slack, ntfy, Bark and webhooks

Usage:
  herdr-push init          write a starter config (` + "`~/.config/herdr-push/config.toml`" + `)
  herdr-push test          send a test notification to every service
  herdr-push watch         follow herdr and notify (the default)
  herdr-push topics clear  delete the Telegram topics herdr-push made, with their
                           messages, and set the bot's settings back
  herdr-push version

Flags:
  -config <path>           config file (default: ~/.config/herdr-push/config.toml)
`

// invocation is a command line, read.
type invocation struct {
	cmd    string // watch unless another is named
	sub    string // the command of a command: the clear of `topics clear`
	config string // the path of the config file
}

// parse reads a command line: a command, for topics its own command, then
// flags. A word that nothing takes is an error. Left alone it hides a
// mistake: flags are read up to the first word, so `-config x test` would
// watch, and `topics clear -config x` would clear what the default config
// names.
func parse(args []string) (invocation, error) {
	in := invocation{cmd: "watch"}
	word := func() string {
		if len(args) == 0 || args[0] == "" || args[0][0] == '-' {
			return ""
		}
		w := args[0]
		args = args[1:]
		return w
	}
	if w := word(); w != "" {
		in.cmd = w
	}
	if in.cmd == "topics" {
		in.sub = word()
	}
	fl := flag.NewFlagSet("herdr-push", flag.ContinueOnError)
	fl.SetOutput(io.Discard) // main says what went wrong
	fl.StringVar(&in.config, "config", config.DefaultPath(), "config file")
	if err := fl.Parse(args); err != nil {
		return in, err
	}
	if fl.NArg() > 0 {
		return in, fmt.Errorf("unexpected argument %q (flags follow the command)", fl.Arg(0))
	}
	return in, nil
}

func main() {
	log.SetFlags(log.LstdFlags)
	in, err := parse(os.Args[1:])
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(os.Stderr, usage)
		return
	case err != nil:
		fmt.Fprintf(os.Stderr, "herdr-push: %v\n\n%s", err, usage)
		os.Exit(2)
	}
	switch in.cmd {
	case "init":
		err = initConfig(in.config, os.Stdout)
	case "test":
		err = test(in.config, os.Stdout)
	case "watch":
		err = run(in.config)
	case "topics":
		err = topicsCmd(in.config, in.sub)
	case "version", "--version":
		fmt.Println("herdr-push", versionString())
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", in.cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "herdr-push:", err)
		os.Exit(1)
	}
}

// initConfig writes the starter config, and never over a file that is there.
func initConfig(path string, out io.Writer) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(config.Sample), 0o600); err != nil {
		return err
	}
	fmt.Fprintln(out, "Wrote", path)
	fmt.Fprintln(out, "Uncomment a [[notify]] service, then run: herdr-push test")
	return nil
}

func load(path string) (*config.Config, error) {
	c, err := config.Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no config at %s; run `herdr-push init` first", path)
	}
	return c, err
}

// telegramAPI is the Bot API that every Telegram service talks to:
// Telegram's own when it is empty. Only tests set it.
var telegramAPI string

// notifierOf is what sends the notifications of a service.
func notifierOf(n config.Notify) notify.Notifier {
	nt := n.Notifier()
	if bot, ok := nt.(*notify.Telegram); ok && telegramAPI != "" {
		bot.API = telegramAPI
	}
	return nt
}

// test sends a test notification to every service and says how each went.
func test(path string, out io.Writer) error {
	c, err := load(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m := notify.Message{Event: "test", Title: "If you can read this, herdr-push can reach you here.", Time: time.Now().UTC().Format(time.RFC3339)}
	failed := 0
	for _, n := range c.Notify {
		nt := notifierOf(n)
		if _, err := nt.Send(ctx, m); err != nil {
			fmt.Fprintf(out, "✗ %s: %v\n", nt.Name(), err)
			failed++
		} else {
			fmt.Fprintf(out, "✓ %s\n", nt.Name())
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d services failed", failed, len(c.Notify))
	}
	return nil
}

func backends(ctx context.Context, c *config.Config) ([]herdr.Backend, error) {
	all := []herdr.Backend{&herdr.Core{HC: c.HC}, &herdr.TUI{Socket: c.Socket}}
	var out []herdr.Backend
	for _, b := range all {
		switch {
		case c.Source == b.Name():
			out = append(out, b) // asked for: keep trying even if it is down now
		case c.Source == "auto" && b.Available(ctx):
			out = append(out, b)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("found neither the herdr app (hc) nor a running herdr TUI; start one, or set source")
	}
	return out, nil
}

// answering returns the reply side of a Telegram service that answers
// agents, and lets the watcher tell it what was sent and what changed.
func answering(n config.Notify, bot *notify.Telegram, w *watch.Watcher, byName map[string]herdr.Backend, screenLines int) *reply.Telegram {
	r := &reply.Telegram{
		Bot:          bot,
		Watcher:      w,
		Backends:     byName,
		AllowedUsers: n.Users,
		ScreenLines:  screenLines,
		Logf:         log.Printf,
	}
	w.OnSent = r.Delivered
	w.OnChange = r.Changed
	return r
}

// run follows herdr and notifies until it is interrupted.
func run(path string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return follow(ctx, path)
}

// follow follows herdr and notifies until ctx ends.
func follow(ctx context.Context, path string) error {
	c, err := load(path)
	if err != nil {
		return err
	}
	bs, err := backends(ctx, c)
	if err != nil {
		return err
	}
	byName := map[string]herdr.Backend{}
	for _, b := range bs {
		byName[b.Name()] = b
		log.Printf("following %s", b.Name())
	}

	w := &watch.Watcher{
		Backends:    bs,
		ScreenLines: *c.ScreenLines,
		Cooldown:    time.Duration(*c.Cooldown) * time.Second,
		MinWorking:  time.Duration(*c.MinWorking) * time.Second,
	}
	var replies *reply.Telegram
	for _, n := range c.Notify {
		n := n
		nt := notifierOf(n)
		w.Targets = append(w.Targets, watch.Target{Notifier: nt, Wants: func(ev string) bool { return n.Wants(ev, c.On) }})
		var answers *reply.Telegram
		if n.Reply {
			answers = answering(n, nt.(*notify.Telegram), w, byName, *c.ScreenLines)
			replies = answers
		}
		if n.Topics() {
			startTopics(ctx, n, nt.(*notify.Telegram), answers, bs)
		}
	}
	if replies != nil {
		log.Printf("telegram replies on for chat %s, acting on machines %v", replies.Bot.ChatID, []string(replies.Bot.ReplyMachines))
		go replies.Run(ctx)
	}
	w.Run(ctx)
	return nil
}
