// herdr-push sends herdr agent notifications to Telegram, Discord, Slack,
// ntfy, Bark or any webhook, from the herdr app (herdr-core) and the herdr TUI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"github.com/yatping/herdr-push/internal/config"
	"github.com/yatping/herdr-push/internal/herdr"
	"github.com/yatping/herdr-push/internal/notify"
	"github.com/yatping/herdr-push/internal/reply"
	"github.com/yatping/herdr-push/internal/watch"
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
  herdr-push init        write a starter config (` + "`~/.config/herdr-push/config.toml`" + `)
  herdr-push test        send a test notification to every service
  herdr-push watch       follow herdr and notify (the default)
  herdr-push version

Flags:
  -config <path>         config file (default: ~/.config/herdr-push/config.toml)
`

func main() {
	log.SetFlags(log.LstdFlags)
	fl := flag.NewFlagSet("herdr-push", flag.ExitOnError)
	fl.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	cfgPath := fl.String("config", config.DefaultPath(), "config file")
	args := os.Args[1:]
	cmd := "watch"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	_ = fl.Parse(args)

	var err error
	switch cmd {
	case "init":
		err = initConfig(*cfgPath)
	case "test":
		err = test(*cfgPath)
	case "watch":
		err = run(*cfgPath)
	case "version", "--version":
		fmt.Println("herdr-push", versionString())
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "herdr-push:", err)
		os.Exit(1)
	}
}

func initConfig(path string) error {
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
	fmt.Println("Wrote", path)
	fmt.Println("Uncomment a [[notify]] service, then run: herdr-push test")
	return nil
}

func load(path string) (*config.Config, error) {
	c, err := config.Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no config at %s; run `herdr-push init` first", path)
	}
	return c, err
}

func test(path string) error {
	c, err := load(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m := notify.Message{Event: "test", Title: "If you can read this, herdr-push can reach you here.", Time: time.Now().UTC().Format(time.RFC3339)}
	failed := 0
	for _, n := range c.Notify {
		nt := n.Notifier()
		if _, err := nt.Send(ctx, m); err != nil {
			fmt.Printf("✗ %s: %v\n", nt.Name(), err)
			failed++
		} else {
			fmt.Printf("✓ %s\n", nt.Name())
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

func run(path string) error {
	c, err := load(path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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
		nt := n.Notifier()
		w.Targets = append(w.Targets, watch.Target{Notifier: nt, Wants: func(ev string) bool { return n.Wants(ev, c.On) }})
		if n.Reply {
			bot := nt.(*notify.Telegram)
			replies = &reply.Telegram{
				Bot:          bot,
				AllowedUsers: n.Users,
				ScreenLines:  *c.ScreenLines,
				Logf:         log.Printf,
				Agents:       w.Agents,
				Lookup: func(key string) (herdr.Backend, herdr.Agent, bool) {
					a, ok := w.Agent(key)
					if !ok {
						return nil, a, false
					}
					b, ok := byName[a.Source]
					return b, a, ok
				},
			}
			w.OnSent = func(sent notify.Notifier, s notify.Sent, a herdr.Agent) {
				if sent != bot || s.ID == "" {
					return
				}
				if id, err := strconv.ParseInt(s.ID, 10, 64); err == nil {
					replies.Remember(id, a.Key())
				}
			}
		}
	}
	if replies != nil {
		log.Printf("telegram replies on for chat %s", replies.Bot.ChatID)
		go replies.Run(ctx)
	}
	w.Run(ctx)
	return nil
}
