package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/moldabekov/herdr-push/internal/config"
	"github.com/moldabekov/herdr-push/internal/herdr"
	"github.com/moldabekov/herdr-push/internal/notify"
	"github.com/moldabekov/herdr-push/internal/reply"
	"github.com/moldabekov/herdr-push/internal/topics"
)

// unnamedHost names a machine whose host name is not known.
const unnamedHost = "local"

// shortHost is how a machine is named in a topic: its host name up to the
// first dot.
func shortHost(name string, err error) string {
	if err != nil {
		return unnamedHost
	}
	if short, _, _ := strings.Cut(name, "."); short != "" {
		return short
	}
	return unnamedHost
}

// stateOf returns where the topics of a Telegram service's chat are kept.
func stateOf(n config.Notify, bot *notify.Telegram) *topics.Store {
	return &topics.Store{Path: topics.StatePath(bot.BotID(), n.ChatID)}
}

// startTopics keeps a topic for every terminal of the herdr window, in the
// chat of a service that asks for it. It has to run before the backends are
// followed: the keeper must hear the first list of terminals.
//
// The reply side of the service, when it has one, learns which terminal a
// topic is of.
//
// A failure here is logged, and herdr-push notifies on without topics.
func startTopics(ctx context.Context, n config.Notify, bot *notify.Telegram, replies *reply.Telegram, bs []herdr.Backend) {
	store := stateOf(n, bot)
	keeper, err := topics.Open(bot, store, shortHost(os.Hostname()), log.Printf)
	if err != nil {
		log.Printf("topics are off: %v; to start afresh, move the file away and delete its topics in Telegram by hand", err)
		return
	}
	keeper.Setup = bot.EnableTopics
	cores := 0
	for _, b := range bs {
		if core, ok := b.(*herdr.Core); ok {
			core.Terminals = keeper
			cores++
		}
	}
	if cores == 0 {
		log.Printf("topics are off: they need the herdr app (hc); the herdr TUI does not say which terminals there are")
		return
	}
	// What is told about a terminal goes into its topic from here on.
	bot.Threads, bot.Lost = keeper.Thread, keeper.Lost
	// The keeper is told also when nothing is started any more: then it
	// removes the messages with the start buttons that an earlier run left.
	keeper.Starter, keeper.Offers = bot, strings.Join(bot.Start, "\n")
	if replies != nil {
		replies.Topics = keeper
	}
	log.Printf("topics on for chat %s: one for every terminal of the herdr window, remembered in %s", n.ChatID, store.Path)
	if len(bot.Start) > 0 {
		log.Printf("topics: the topic of a terminal without an agent gets buttons that start %s there", strings.Join(bot.Start, ", "))
	}
	go keeper.Run(ctx)
}

// topicsCmd runs `herdr-push topics <sub>`.
func topicsCmd(path, sub string) error {
	switch sub {
	case "clear":
	case "":
		return errors.New("topics needs a command: herdr-push topics clear")
	default:
		return fmt.Errorf("topics: unknown command %q; there is herdr-push topics clear", sub)
	}
	c, err := load(path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return clearTopics(ctx, c, os.Stdout)
}

// clearTopics deletes the topics of every Telegram service of the config, and
// sets the settings of its bot back, saying what it does.
func clearTopics(ctx context.Context, c *config.Config, out io.Writer) error {
	fmt.Fprintln(out, "Stop a `herdr-push watch` that has layout = \"topics\" first, or give it another layout: it would make the topics again.")
	say := func(format string, args ...any) { fmt.Fprintf(out, "  "+format+"\n", args...) }
	services := 0
	for _, n := range c.Notify {
		bot, ok := notifierOf(n).(*notify.Telegram)
		if !ok {
			continue
		}
		services++
		fmt.Fprintf(out, "chat %s:\n", n.ChatID)
		done, err := topics.Clear(ctx, bot, stateOf(n, bot), say)
		if err != nil {
			return err
		}
		if done.Topics == 0 && len(done.Restored) == 0 {
			say("nothing to clear: herdr-push remembers no topic here")
		}
	}
	if services == 0 {
		fmt.Fprintln(out, "The config has no telegram service.")
	}
	return nil
}
