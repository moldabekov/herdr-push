package topics

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/moldabekov/herdr-push/internal/notify"
)

// Clearer is what Clear needs of Telegram. *notify.Telegram is one.
type Clearer interface {
	DeleteTopic(ctx context.Context, thread int64) error
	RestoreTopics(ctx context.Context, before map[string]bool) error
}

// Cleared is what a Clear did.
type Cleared struct {
	Topics   int             // topics that were deleted, or were gone already
	Restored map[string]bool // settings of the bot, set back to these values
}

// Clear is the way back from topics: it deletes every topic the store
// holds, with all its messages, sets the settings of the bot that herdr-push
// changed back to what they were, and removes the state file. It says
// through logf what it does.
//
// It stops at the first topic it cannot delete. That topic and the ones
// after it stay in the store for the next try, and the settings of the bot
// stay as they are: what deleting a topic does once the bot has no topics,
// nobody has tried.
//
// A herdr-push that keeps topics for the same chat must not run meanwhile:
// it would make them again.
func Clear(ctx context.Context, bot Clearer, store *Store, logf func(format string, args ...any)) (Cleared, error) {
	var done Cleared
	if logf == nil {
		logf = func(string, ...any) {}
	}
	state, err := store.Load()
	if err != nil {
		return done, err
	}
	for len(state.Topics) > 0 {
		t := state.Topics[0]
		if err := remove(ctx, bot, t.Thread); err != nil {
			return done, fmt.Errorf("topics: %d deleted, %d left, the first of them %q: %w", done.Topics, len(state.Topics), t.Name, err)
		}
		state.Topics = state.Topics[1:]
		done.Topics++
		logf("deleted the topic %s", t.Name)
		if err := store.Save(state); err != nil {
			return done, err
		}
	}
	if len(state.Before) > 0 {
		settings := settingsText(state.Before)
		call, cancel := context.WithTimeout(ctx, callTimeout)
		err := bot.RestoreTopics(call, state.Before)
		cancel()
		if err != nil {
			return done, fmt.Errorf("topics: the settings of the bot could not be set back (%s): %w", settings, err)
		}
		done.Restored = state.Before
		logf("set back of the bot: %s", settings)
	}
	return done, store.Remove()
}

// settingsText lists settings and their values, in the order of their names.
func settingsText(settings map[string]bool) string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		parts = append(parts, fmt.Sprintf("%s = %v", name, settings[name]))
	}
	return strings.Join(parts, ", ")
}

// remove deletes one topic. A topic that is gone already is deleted. When
// Telegram says the bot asked too much, it waits as long as Telegram says
// and asks again.
func remove(ctx context.Context, bot Clearer, thread int64) error {
	for {
		call, cancel := context.WithTimeout(ctx, callTimeout)
		err := bot.DeleteTopic(call, thread)
		cancel()
		var limit *notify.RateLimited
		switch {
		case err == nil, errors.Is(err, notify.ErrNoTopic):
			return nil
		case !errors.As(err, &limit):
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(limit.After):
		}
	}
}
