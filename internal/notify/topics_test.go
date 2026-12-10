package notify

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// answers is what a richBot answers by method: a status and a body.
type answers map[string]struct {
	status int
	body   string
}

// answer makes the Bot API answer the methods of as; every other call works.
func (b *richBot) answer(as answers) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reply = func(method string) (int, string) {
		if a, ok := as[method]; ok {
			return a.status, a.body
		}
		return 0, ""
	}
}

const worked = `{"ok":true,"result":true}`

// refusing is the body of a request the Bot API refuses.
func refusing(description string) string {
	return `{"ok":false,"error_code":400,"description":"` + description + `"}`
}

func TestATopicIsCreatedInTheChat(t *testing.T) {
	bot, api := richly(t)
	api.answer(answers{methodCreateTopic: {http.StatusOK, `{"ok":true,"result":{"message_thread_id":906685,"name":"x","icon_color":7322096}}`}})
	thread, err := bot.CreateTopic(context.Background(), "api / 1 (t7) · zsh @mbp")
	if err != nil || thread != 906685 {
		t.Fatalf("CreateTopic = %d, %v, want thread 906685", thread, err)
	}
	want := map[string]any{"chat_id": "42", "name": "api / 1 (t7) · zsh @mbp"}
	if got := api.last(methodCreateTopic).params; !reflect.DeepEqual(got, want) {
		t.Errorf("asked %v, want %v", got, want)
	}
}

func TestATopicWithoutAThreadInTheAnswerIsAnError(t *testing.T) {
	bot, api := richly(t)
	api.answer(answers{methodCreateTopic: {http.StatusOK, `{"ok":true,"result":{"name":"x"}}`}})
	if thread, err := bot.CreateTopic(context.Background(), "x"); err == nil || !errors.Is(err, ErrUnreadable) {
		t.Errorf("CreateTopic = %d, %v, want an answer that cannot be read", thread, err)
	}
}

func TestATopicIsRenamedByItsThread(t *testing.T) {
	bot, api := richly(t)
	api.answer(answers{methodEditTopic: {http.StatusOK, worked}})
	if err := bot.RenameTopic(context.Background(), 906685, "⚠️ api / 1 (t7) · pi @mbp"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"chat_id": "42", "message_thread_id": float64(906685), "name": "⚠️ api / 1 (t7) · pi @mbp"}
	if got := api.last(methodEditTopic).params; !reflect.DeepEqual(got, want) {
		t.Errorf("asked %v, want %v", got, want)
	}
}

func TestATopicIsDeletedByItsThread(t *testing.T) {
	bot, api := richly(t)
	api.answer(answers{methodDeleteTopic: {http.StatusOK, worked}})
	if err := bot.DeleteTopic(context.Background(), 906685); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"chat_id": "42", "message_thread_id": float64(906685)}
	if got := api.last(methodDeleteTopic).params; !reflect.DeepEqual(got, want) {
		t.Errorf("asked %v, want %v", got, want)
	}
}

func TestATopicThatIsGoneIsToldApartFromOtherRefusals(t *testing.T) {
	calls := map[string]func(*Telegram) error{
		methodEditTopic:   func(b *Telegram) error { return b.RenameTopic(context.Background(), 5, "x") },
		methodDeleteTopic: func(b *Telegram) error { return b.DeleteTopic(context.Background(), 5) },
	}
	for method, call := range calls {
		for said, gone := range map[string]bool{
			"Bad Request: TOPIC_ID_INVALID":         true,
			"Bad Request: message thread not found": true,
			"Bad Request: chat not found":           false,
		} {
			bot, api := richly(t)
			api.answer(answers{method: {http.StatusBadRequest, refusing(said)}})
			err := call(bot)
			var refusal *Rejected
			if !errors.As(err, &refusal) {
				t.Errorf("%s, %q: %v, want the refusal kept", method, said, err)
			}
			if errors.Is(err, ErrNoTopic) != gone {
				t.Errorf("%s, %q: says the topic is gone = %v, want %v", method, said, !gone, gone)
			}
		}
	}
}

func TestATopicCallRefusedForSendingTooMuchSaysForHowLong(t *testing.T) {
	bot, api := richly(t)
	clock := newClock()
	bot.Clock = clock
	api.answer(answers{methodCreateTopic: {http.StatusTooManyRequests, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 3","parameters":{"retry_after":3}}`}})
	_, err := bot.CreateTopic(context.Background(), "x")
	var refusal *RateLimited
	if !errors.As(err, &refusal) || refusal.After != 3*time.Second {
		t.Fatalf("CreateTopic = %v, want a refusal for 3s", err)
	}
	if n := api.count(methodCreateTopic); n != 1 {
		t.Errorf("asked %d times, want once: whoever keeps the topics waits, not this call", n)
	}
	// A message is not held back by it: a refused topic must not delay a prompt.
	if _, err := bot.SendText(context.Background(), "hello", 0); err != nil {
		t.Fatal(err)
	}
	if waits := clock.waits(); len(waits) != 0 {
		t.Errorf("the message waited %v after a topic was refused", waits)
	}
}

// me is what getMe answers about the bot's topics.
func me(enabled, users, sidebar bool) string {
	b := map[bool]string{true: "true", false: "false"}
	return `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"b","has_topics_enabled":` + b[enabled] +
		`,"allows_users_to_create_topics":` + b[users] + `,"has_topic_sidebar":` + b[sidebar] + `}}`
}

// The three settings, as herdr-push wants them: topics and the list at the
// side on, and nobody but the bot making topics. Where people may make
// topics, the apps put every message typed outside a topic into a new one.
func TestEnableTopicsSetsWhatIsNotAsTopicsNeedIt(t *testing.T) {
	for _, c := range []struct {
		what        string
		me          string
		set, before map[string]any
	}{
		{
			"a bot without topics: turning the mode on would let people make topics, so that is set in the same call",
			`{"ok":true,"result":{"id":1,"is_bot":true}}`,
			map[string]any{"has_topics_enabled": true, "allows_users_to_create_topics": false, "has_topic_sidebar": true},
			map[string]any{"has_topics_enabled": false, "allows_users_to_create_topics": false, "has_topic_sidebar": false},
		},
		{
			"topics on, people may make them, no list at the side",
			me(true, true, false),
			map[string]any{"allows_users_to_create_topics": false, "has_topic_sidebar": true},
			map[string]any{"allows_users_to_create_topics": true, "has_topic_sidebar": false},
		},
		{
			"only the list at the side is missing",
			me(true, false, false),
			map[string]any{"has_topic_sidebar": true},
			map[string]any{"has_topic_sidebar": false},
		},
	} {
		bot, api := richly(t)
		api.answer(answers{methodGetMe: {http.StatusOK, c.me}, methodSetSettings: {http.StatusOK, worked}})
		before, err := bot.EnableTopics(context.Background())
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		got := map[string]any{}
		for name, was := range before {
			got[name] = was
		}
		if !reflect.DeepEqual(got, c.before) {
			t.Errorf("%s: says it changed %v, want %v (each with what it was)", c.what, got, c.before)
		}
		if set := api.last(methodSetSettings).params; !reflect.DeepEqual(set, c.set) {
			t.Errorf("%s: set %v, want exactly %v", c.what, set, c.set)
		}
	}
}

func TestEnableTopicsChangesNothingWhenAllIsAsNeeded(t *testing.T) {
	bot, api := richly(t)
	api.answer(answers{methodGetMe: {http.StatusOK, me(true, false, true)}})
	before, err := bot.EnableTopics(context.Background())
	if err != nil || len(before) != 0 {
		t.Errorf("changed %v, %v, want nothing", before, err)
	}
	if n := api.count(methodSetSettings); n != 0 {
		t.Errorf("the settings were set %d times, want never", n)
	}
}

func TestEnableTopicsSaysWhatFailed(t *testing.T) {
	bot, api := richly(t)
	api.answer(answers{methodGetMe: {http.StatusUnauthorized, `{"ok":false,"error_code":401,"description":"Unauthorized"}`}})
	if _, err := bot.EnableTopics(context.Background()); err == nil || !strings.Contains(err.Error(), methodGetMe) {
		t.Errorf("EnableTopics = %v, want what getMe said", err)
	}
	if n := api.count(methodSetSettings); n != 0 {
		t.Errorf("the settings were set though they could not be read")
	}

	bot, api = richly(t)
	api.answer(answers{methodGetMe: {http.StatusOK, me(false, false, false)}, methodSetSettings: {http.StatusBadRequest, refusing("Bad Request: method not found")}})
	before, err := bot.EnableTopics(context.Background())
	if err == nil || !strings.Contains(err.Error(), methodSetSettings) || len(before) != 0 {
		t.Errorf("EnableTopics = %v, %v, want the refusal of setMySettings and nothing changed", before, err)
	}
}

func TestRestoreTopicsSetsEachSettingToWhatItWas(t *testing.T) {
	bot, api := richly(t)
	api.answer(answers{methodSetSettings: {http.StatusOK, worked}})
	err := bot.RestoreTopics(context.Background(), map[string]bool{"has_topics_enabled": false, "allows_users_to_create_topics": true})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"has_topics_enabled": false, "allows_users_to_create_topics": true}
	if got := api.last(methodSetSettings).params; !reflect.DeepEqual(got, want) {
		t.Errorf("set %v, want exactly %v", got, want)
	}
}

func TestRestoreTopicsTouchesNoSettingThatIsNotForTopics(t *testing.T) {
	bot, api := richly(t)
	err := bot.RestoreTopics(context.Background(), map[string]bool{"has_topics_enabled": false, "can_join_groups": false})
	if err == nil || !strings.Contains(err.Error(), "can_join_groups") {
		t.Errorf("RestoreTopics = %v, want a refusal that names the setting", err)
	}
	if n := api.count(methodSetSettings); n != 0 {
		t.Errorf("the settings were set %d times, want never", n)
	}
}

func TestRestoreTopicsWithNothingToRestoreAsksNothing(t *testing.T) {
	bot, api := richly(t)
	if err := bot.RestoreTopics(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if n := api.count(methodSetSettings); n != 0 {
		t.Errorf("the settings were set %d times, want never", n)
	}
}

func TestOnlyTheThreeSettingsOfTopicsAreTopicSettings(t *testing.T) {
	for name, want := range map[string]bool{
		"has_topics_enabled": true, "allows_users_to_create_topics": true, "has_topic_sidebar": true,
		"can_join_groups": false, "": false, "HAS_TOPICS_ENABLED": false,
	} {
		if got := IsTopicSetting(name); got != want {
			t.Errorf("IsTopicSetting(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestBotIDIsTheNumberATokenStartsWith(t *testing.T) {
	for token, want := range map[string]string{
		"12345:AAsecret": "12345", "12345": "", "abc:AAsecret": "", ":AAsecret": "", "": "", "12 45:AAsecret": "",
	} {
		if got := (&Telegram{Token: token}).BotID(); got != want {
			t.Errorf("BotID of a token like %q = %q, want %q", token, got, want)
		}
	}
}
