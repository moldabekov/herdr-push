package notify

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
)

// The topics of the tests: one for the terminal about tells of, and one for
// its neighbour.
const (
	topicOfT4 = 77
	topicOfT5 = 78
)

// inTopics gives the bot those two topics, and returns the list of the
// topics it reports as lost.
func inTopics(bot *Telegram) *[]int64 {
	var mu sync.Mutex
	lost := &[]int64{}
	bot.Threads = func(source, address string) (int64, bool) {
		switch source + "/" + address {
		case "core/t4":
			return topicOfT4, true
		case "core/t5":
			return topicOfT5, true
		}
		return 0, false
	}
	bot.Lost = func(thread int64) {
		mu.Lock()
		defer mu.Unlock()
		*lost = append(*lost, thread)
	}
	return lost
}

// neighbour is a prompt of the agent in the other topic.
func neighbour(t *testing.T) Message {
	m := about(t, "blocked", "bash")
	m.Address = "t5"
	return m
}

// goneOnce makes the Bot API refuse the first message of a kind because its
// topic does not exist, in the words Telegram has for that.
func goneOnce(api *richBot, method string) {
	chatting(api)
	api.mu.Lock()
	defer api.mu.Unlock()
	numbered, refused := api.reply, false
	api.reply = func(m string) (int, string) {
		if m == method && !refused {
			refused = true
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message thread not found"}`
		}
		return numbered(m)
	}
}

func TestANotificationGoesIntoTheTopicOfItsTerminal(t *testing.T) {
	for _, event := range []string{"blocked", "error", "done"} {
		for _, plain := range []bool{false, true} {
			bot, api := richly(t)
			bot.Plain = plain
			inTopics(bot)
			send(t, bot, about(t, event, "bash"))
			method := methodSendRich
			if plain {
				method = methodSendMessage
			}
			if got := api.last(method).params[paramThread]; got != float64(topicOfT4) {
				t.Errorf("%s, plain %v: sent into thread %v, want %d; asked %v", event, plain, got, topicOfT4, api.methods())
			}
		}
	}
}

func TestATerminalWithoutATopicNotifiesOutsideTheTopics(t *testing.T) {
	bot, api := richly(t)
	inTopics(bot)
	m := about(t, "blocked", "bash")
	m.Address = "t9"
	send(t, bot, m)
	if got, has := api.last(methodSendRich).params[paramThread]; has {
		t.Errorf("sent into thread %v, want no thread at all", got)
	}
	// So does every message of a bot that keeps no topics.
	bot, api = richly(t)
	send(t, bot, about(t, "blocked", "bash"))
	if got, has := api.last(methodSendRich).params[paramThread]; has {
		t.Errorf("without topics, sent into thread %v", got)
	}
}

// A topic holds the messages of one terminal. What is said elsewhere does
// not come after them.
func TestAFinishedTurnIsWrittenIntoTheLastMessageOfItsTopic(t *testing.T) {
	elsewhere := map[string]func(t *testing.T, bot *Telegram){
		"a prompt in another topic":              func(t *testing.T, bot *Telegram) { send(t, bot, neighbour(t)) },
		"a message of the person in another one": func(_ *testing.T, bot *Telegram) { bot.Saw(topicOfT5, 2) },
		"a message of the person outside them":   func(_ *testing.T, bot *Telegram) { bot.Saw(0, 2) },
	}
	for name, after := range elsewhere {
		t.Run(name, func(t *testing.T) {
			bot, api := richly(t)
			chatting(api)
			inTopics(bot)
			send(t, bot, about(t, "blocked", "bash"))
			after(t, bot)
			before := api.count(methodSendRich)
			send(t, bot, done(t))
			if c := api.last(methodEditText); c.params["message_id"] != float64(1) || api.count(methodSendRich) != before {
				t.Errorf("want message 1 changed and nothing new: %v", api.methods())
			}
		})
	}
}

func TestAMessageInTheSameTopicComesAfterTheAgents(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	inTopics(bot)
	send(t, bot, about(t, "blocked", "bash"))
	bot.Saw(topicOfT4, 2)
	send(t, bot, done(t))
	if api.count(methodEditText) != 0 || api.count(methodSendRich) != 2 {
		t.Errorf("want a new message and no change of an old one: %v", api.methods())
	}
	if got := api.last(methodSendRich).params[paramThread]; got != float64(topicOfT4) {
		t.Errorf("the finished turn went into thread %v, want %d", got, topicOfT4)
	}
}

// Telegram has the id 1 for the topic it calls General. That is the chat
// outside every topic, where the bot's own messages have no thread at all.
func TestTheTopicCalledGeneralIsTheChatOutsideTheTopics(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	send(t, bot, about(t, "blocked", "bash"))
	bot.Saw(1, 2)
	send(t, bot, done(t))
	if api.count(methodEditText) != 0 || api.count(methodSendRich) != 2 {
		t.Errorf("a message in General did not come after the agent's: %v", api.methods())
	}
}

func TestANotificationForATopicThatIsGoneGoesOutsideTheTopics(t *testing.T) {
	bot, api := richly(t)
	goneOnce(api, methodSendRich)
	lost := inTopics(bot)
	if sent := send(t, bot, about(t, "error", "bash")); sent.ID != "1" {
		t.Fatalf("sent %+v, want the message", sent)
	}
	if _, has := api.last(methodSendRich).params[paramThread]; has || !slices.Equal(*lost, []int64{topicOfT4}) || api.count(methodSendRich) != 2 {
		t.Errorf("asked %v, reported as lost %v; want a second try outside the topics and the topic reported", api.methods(), *lost)
	}
}

// A message is never dropped for want of a topic.
func TestAnAnswerIntoATopicThatIsGoneGoesOutsideTheTopics(t *testing.T) {
	for _, plain := range []bool{false, true} {
		bot, api := richly(t)
		bot.Plain = plain
		method := methodSendRich
		if plain {
			method = methodSendMessage
		}
		goneOnce(api, method)
		lost := inTopics(bot)
		bot.Saw(topicOfT4, 5) // what the person wrote there, and the bot now answers
		sent, err := bot.Post(context.Background(), about(t, "blocked", "bash"), 5)
		if err != nil || sent.ID != "1" {
			t.Fatalf("plain %v: Post = %+v, %v, want the message sent", plain, sent, err)
		}
		if !slices.Equal(*lost, []int64{topicOfT4}) {
			t.Errorf("plain %v: reported as lost %v, want the topic", plain, *lost)
		}
		if n := api.count(method); n != 2 || len(api.methods()) != 2 {
			t.Errorf("plain %v: asked %v, want the message twice and nothing else", plain, api.methods())
		}
		// The message it was to answer went with the topic.
		c := api.last(method)
		if _, has := c.params[paramThread]; has || c.params["reply_parameters"] != nil {
			t.Errorf("plain %v: the second try names thread %v and answers %v, want neither", plain, c.params[paramThread], c.params["reply_parameters"])
		}
	}
}

// Only Telegram saying that the topic is gone gives the topic up.
func TestAnotherRefusalInATopicKeepsTheTopic(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	api.mu.Lock()
	numbered := api.reply
	api.reply = func(m string) (int, string) {
		if m == methodSendRich {
			return http.StatusBadRequest, refusing("Bad Request: can't parse rich message")
		}
		return numbered(m)
	}
	api.mu.Unlock()
	lost := inTopics(bot)
	send(t, bot, about(t, "blocked", "bash"))
	if len(*lost) != 0 {
		t.Errorf("reported as lost %v, want nothing", *lost)
	}
	if got := api.last(methodSendMessage).params[paramThread]; got != float64(topicOfT4) {
		t.Errorf("the plain message went into thread %v, want %d: %v", got, topicOfT4, api.methods())
	}
}

func TestAnAnswerGoesWhereTheMessageItAnswersIs(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	inTopics(bot)
	send(t, bot, about(t, "blocked", "bash")) // message 1, in the topic of t4
	bot.Saw(topicOfT5, 50)                    // the person wrote in the topic of t5
	for _, c := range []struct {
		what    string
		replyTo int64
		want    any
	}{
		{"to the bot's message in a topic", 1, float64(topicOfT4)},
		{"to the person's message in a topic", 50, float64(topicOfT5)},
		{"to a message the bot does not know", 999, nil},
		{"to nothing", 0, nil},
	} {
		if _, err := bot.SendText(context.Background(), "x", c.replyTo); err != nil {
			t.Fatal(err)
		}
		if got := api.last(methodSendMessage).params[paramThread]; got != c.want {
			t.Errorf("an answer %s went into thread %v, want %v", c.what, got, c.want)
		}
	}
	// A screen the person asked for answers them where they asked, not in
	// the topic of the terminal it shows.
	if _, err := bot.Post(context.Background(), about(t, "look", "bash"), 50); err != nil {
		t.Fatal(err)
	}
	if got := api.last(methodSendRich).params[paramThread]; got != float64(topicOfT5) {
		t.Errorf("a screen sent as an answer went into thread %v, want %d", got, topicOfT5)
	}
}

func TestOnlyTheLastMessagesInTopicsAreRemembered(t *testing.T) {
	bot, _ := richly(t)
	for id := int64(1); id <= keepThreads+1; id++ {
		bot.Saw(topicOfT4, id)
	}
	if got := bot.chat.threadOf(1); got != 0 {
		t.Errorf("the oldest message is still known to be in thread %d", got)
	}
	if got := bot.chat.threadOf(keepThreads + 1); got != topicOfT4 {
		t.Errorf("the newest message is in thread %d, want %d", got, topicOfT4)
	}
	if n := len(bot.chat.threads); n != keepThreads {
		t.Errorf("%d messages are remembered, want %d", n, keepThreads)
	}
}

func TestALateUpdateInATopicDoesNotHideTheAgentsMessageThere(t *testing.T) {
	bot, api := richly(t)
	chatting(api)
	inTopics(bot)
	send(t, bot, about(t, "blocked", "bash"))
	send(t, bot, about(t, "blocked", "bash")) // message 2
	bot.Saw(topicOfT4, 1)                     // an update that comes late
	send(t, bot, done(t))
	if c := api.last(methodEditText); c.params["message_id"] != float64(2) {
		t.Errorf("message %v was changed, want 2: %v", c.params["message_id"], api.methods())
	}
}

// An answer to a message the bot does not remember names no topic, and
// Telegram puts it where that message is. Its answer says where that was.
func TestTheBotLearnsTheTopicTelegramPutAMessageIn(t *testing.T) {
	bot, api := richly(t)
	id := 8
	api.mu.Lock()
	api.reply = func(string) (int, string) {
		id++
		return http.StatusOK, fmt.Sprintf(`{"ok":true,"result":{"message_id":%d,"message_thread_id":%d}}`, id, topicOfT5)
	}
	api.mu.Unlock()
	if _, err := bot.SendText(context.Background(), "x", 5); err != nil {
		t.Fatal(err)
	}
	if got := bot.chat.threadOf(9); got != topicOfT5 {
		t.Errorf("the bot has its message in thread %d, want %d as Telegram said", got, topicOfT5)
	}
	if _, err := bot.Post(context.Background(), about(t, "look", "bash"), 5); err != nil {
		t.Fatal(err)
	}
	if last, tells := bot.chat.lastOf(topicOfT5, "core/t4"); last.id != 10 || !tells {
		t.Errorf("the last message of the topic is %d, want the rich one Telegram put there", last.id)
	}
}

func TestAnAnswerToAPlainMessageInATopicGoesIntoThatTopic(t *testing.T) {
	bot, api := richly(t)
	bot.Plain = true
	chatting(api)
	inTopics(bot)
	send(t, bot, about(t, "blocked", "bash")) // message 1
	if _, err := bot.SendText(context.Background(), "x", 1); err != nil {
		t.Fatal(err)
	}
	if got := api.last(methodSendMessage).params[paramThread]; got != float64(topicOfT4) {
		t.Errorf("the answer went into thread %v, want %d", got, topicOfT4)
	}
}
