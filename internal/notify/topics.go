package notify

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The Bot API methods for topics and for the bot's own settings.
const (
	methodCreateTopic = "createForumTopic"
	methodEditTopic   = "editForumTopic"
	methodDeleteTopic = "deleteForumTopic"
	methodGetMe       = "getMe"
	methodSetSettings = "setMySettings"
)

// TopicNameMax is how many characters Telegram takes for a topic's name.
const TopicNameMax = 128

// ErrNoTopic says the topic a call named does not exist: it was deleted, or
// it never was one of this chat.
var ErrNoTopic = errors.New("telegram: that topic does not exist")

// noTopicSaid is how Telegram words that, in lower case: one wording for a
// call about the topic, one for a message sent into it.
var noTopicSaid = []string{"topic_id_invalid", "message thread not found"}

// topicErr marks a refusal that says the topic does not exist as ErrNoTopic.
// The refusal stays inside it.
func topicErr(err error) error {
	var refusal *Rejected
	if !errors.As(err, &refusal) {
		return err
	}
	said := strings.ToLower(refusal.Description)
	for _, s := range noTopicSaid {
		if strings.Contains(said, s) {
			return fmt.Errorf("%w: %w", ErrNoTopic, err)
		}
	}
	return err
}

// CreateTopic makes a topic in the chat and returns its thread.
//
// The calls about topics do not wait their turn as messages do, and a
// refusal for sending too much comes back as a *RateLimited: whoever keeps
// the topics waits it out. A rename that Telegram refuses must not hold a
// prompt back.
func (t *Telegram) CreateTopic(ctx context.Context, name string) (int64, error) {
	var res struct {
		Thread int64 `json:"message_thread_id"`
	}
	if err := t.Call(ctx, methodCreateTopic, map[string]any{"chat_id": t.ChatID, "name": name}, &res); err != nil {
		return 0, err
	}
	if res.Thread == 0 {
		return 0, fmt.Errorf("telegram %s: %w: the answer names no thread", methodCreateTopic, ErrUnreadable)
	}
	return res.Thread, nil
}

// RenameTopic gives the topic of a thread another name. See CreateTopic for
// how it waits; a topic that is gone is ErrNoTopic.
func (t *Telegram) RenameTopic(ctx context.Context, thread int64, name string) error {
	params := map[string]any{"chat_id": t.ChatID, "message_thread_id": thread, "name": name}
	return topicErr(t.Call(ctx, methodEditTopic, params, nil))
}

// DeleteTopic deletes the topic of a thread with every message in it. It
// cannot be undone. A topic that is gone already is ErrNoTopic.
func (t *Telegram) DeleteTopic(ctx context.Context, thread int64) error {
	params := map[string]any{"chat_id": t.ChatID, "message_thread_id": thread}
	return topicErr(t.Call(ctx, methodDeleteTopic, params, nil))
}

// topicSettings are the settings of the bot that topics need, in the order
// they are named in: topics in private chats, people who may make and delete
// topics themselves, and the list of topics at the side.
//
// People must be able to delete a topic: no call lists the topics of a chat,
// so one whose thread got lost can only be removed by hand.
var topicSettings = []string{"has_topics_enabled", "allows_users_to_create_topics", "has_topic_sidebar"}

// EnableTopics turns on what topics need of the bot and returns the names of
// the settings it changed. What is on already is left alone, and nothing is
// ever turned off.
func (t *Telegram) EnableTopics(ctx context.Context) ([]string, error) {
	var me map[string]any
	if err := t.Call(ctx, methodGetMe, map[string]any{}, &me); err != nil {
		return nil, err
	}
	want := map[string]any{}
	var changed []string
	for _, name := range topicSettings {
		if on, _ := me[name].(bool); !on {
			want[name] = true
			changed = append(changed, name)
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}
	if err := t.Call(ctx, methodSetSettings, want, nil); err != nil {
		return nil, err
	}
	return changed, nil
}

// IsTopicSetting reports whether name is one of the settings of the bot that
// topics need.
func IsTopicSetting(name string) bool { return slices.Contains(topicSettings, name) }

// DisableTopics turns settings of the bot off again that EnableTopics turned
// on. It takes no other setting.
func (t *Telegram) DisableTopics(ctx context.Context, settings []string) error {
	off := map[string]any{}
	for _, name := range settings {
		if !IsTopicSetting(name) {
			return fmt.Errorf("telegram: %q is no setting that topics need, so it is left alone", name)
		}
		off[name] = false
	}
	if len(off) == 0 {
		return nil
	}
	return t.Call(ctx, methodSetSettings, off, nil)
}

// BotID returns the id of the bot: the number its token starts with, which
// is no secret. It is "" for a token that does not start with one.
func (t *Telegram) BotID() string {
	id, _, found := strings.Cut(t.Token, ":")
	if !found || id == "" {
		return ""
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return id
}
