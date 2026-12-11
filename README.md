# herdr-push

Get a message on your phone when a [herdr](https://herdr.dev) agent needs you or finishes, in the app you already use: **Telegram, Discord, Slack, ntfy, Bark**, or any webhook. With Telegram, **reply to the message to answer the agent**.

It works with both herdr runtimes:

- **the herdr app** (herdr-core, `hc`)
- **the herdr TUI** (`herdr` server)

```
⚠️ api / 1 · claude-code needs permission
Fix the flaky login test — Run rm -rf build?
┌──────────────────────────────┐
│ Allow this command?          │
│ ❯ 1. Yes                     │
│   2. No                      │
└──────────────────────────────┘
Tap a choice or reply with its number · /type your text · /keys esc · /read
[ 1 · Yes ]
[ 2 · No ]
[ ⎋ Esc ] [ 📄 Read ]
```

A message names its agent by the space, the tab and the program. An agent on another machine also has that machine in brackets: `ops / 1 (vps) · claude-code`. The address of the terminal, `t7` or `vps/t7`, is left out, because the herdr window does not show it. It appears only where nothing else tells two agents apart: while two agents on one machine have the same place and the same program, say in two panes of one tab, each has its whole address, `api / 1 (t7) · claude-code`, and an agent of which herdr knows no place is named by its address alone.

The herdr mobile app shows a banner only while it is open, because iOS closes SSH in the background. herdr-push runs next to your agents and pushes through a service your phone already listens to.

## Install

**Homebrew** (macOS, Linux):

```sh
brew install --cask yatping/tap/herdr-push
```

**Download** a binary for macOS, Linux or Windows from [Releases](https://github.com/yatping/herdr-push/releases), unpack it, and put `herdr-push` on your `PATH`.

**Go** 1.26 or newer:

```sh
go install github.com/yatping/herdr-push@latest
```

**From source**, to run exactly the code you have read:

```sh
git clone https://github.com/yatping/herdr-push
cd herdr-push
go test ./... && go build -o ~/.local/bin/herdr-push .
```

herdr-push is one binary with no runtime dependencies.

The reply rules in this README (who may answer, on which machines, which prompt) are not in a release yet. Until one has them, Homebrew, the download and `go install …@latest` give you the older behaviour: build the branch that contains this README, from your checkout of it.

The release archives and the Homebrew cask are not built by this repository's CI, and they are not signed or notarized. The cask removes the macOS quarantine flag so the binary starts. herdr-push can type into your agents, so if that matters to you, build it from source.

`go install` puts it in `$(go env GOPATH)/bin` (usually `~/go/bin`). If your shell says `command not found`, add that folder to your `PATH`, or link it next to `hc`:

```sh
ln -s ~/go/bin/herdr-push ~/.local/bin/herdr-push
```

## Quick start

```sh
herdr-push init      # writes ~/.config/herdr-push/config.toml
$EDITOR ~/.config/herdr-push/config.toml   # uncomment a service
herdr-push test      # sends a test message to every service
herdr-push           # follows herdr and notifies
```

By default herdr-push follows every herdr it finds running (`source = "auto"`). Set `source = "core"` or `source = "tui"` to pick one.

## What notifies

| Event | When |
| :-- | :-- |
| `blocked` | an agent starts waiting for you: a permission, a question, a login |
| `done` | an agent finishes a turn. herdr reports a turn finished in the pane you are looking at as `idle` instead of `done`, so `working → idle` counts too |
| `error` | an agent reports an error |

Only changes notify. Starting herdr-push does not replay what is already on screen, with one exception: an agent that already waits for you is announced, because without a notification there is nothing to answer.

Every prompt notifies, also the second one a few seconds after the first, and a new question from an agent that never stopped waiting. A repeated `done` or `error` for the same agent is quiet for `cooldown` seconds (default 10). A finished turn notifies only when the agent worked on it for at least `min_working` seconds (default 30, waiting for you included), so quick answers you watched come in stay quiet. Set `min_working = 0` to hear about every turn.

Each notification includes the last `screen_lines` lines of the agent's screen (default 8), so you can see what it did. Set `screen_lines = 0` to send no screen at all, for example for services you share with others: the screen can show code or secrets.

One service gets more than `screen_lines`, unless that is 0: Telegram.

- In its rich layout (the default) it gets what the agent wrote last and a picture of the agent's screen, 60 lines at most. See "What a notification shows" below.
- With `reply = true` it gets at least 30 lines of a prompt it can answer, so the question and all its choices are on the message.

Every other service gets `screen_lines` and no more. So does Telegram with `layout = "plain"` and without `reply = true`.

After the connection to herdr was interrupted, herdr-push compares the new state with what it knew and tells you what changed in between.

Each service gets its notification on its own: a service that is slow does not hold up the others.

A notification that never left your machine is sent again: there was no connection, or it broke before the message was on it. That can happen when a laptop wakes up or changes networks. It goes again after 2, 4 and 8 seconds, then it is given up, and the log says so.

A notification that Telegram's own servers failed to take is sent again too: Telegram answered with an HTTP status of 500 or more, such as `502 Bad Gateway`. It goes again after 10, 20 and 40 seconds, then it is given up.

**A prompt is not given up while its agent still asks it.** In both cases above a prompt is sent again and again, a minute apart at most, until it arrives. The sending ends when the agent goes on, because someone answered at the desk or it asks something else, and when Telegram refuses the message itself. The log says after four sends that it keeps going, then nothing until the prompt arrived or the sending ended. A finished turn and an error are given up as said above. Such a message has most likely not arrived. Now and then it has, and is then in the chat twice: the first copy is unknown to the bot, so its buttons and a reply to it only get the answer that the bot does not know which agent it was about. This holds for Telegram only; a webhook or another service that answers this way is not sent to again.

A finished turn that arrives late this way is not written over what its agent has told since. When the newest message of the agent tells something newer, a prompt above all, the old turn is not told at all, and the log says so: the prompt keeps its choices.

A notification to Telegram that left and got no answer, because the time ran out or the connection ended, may have arrived as well as not. A prompt is sent again all the same, after 10 and 20 seconds, but three sends at most may end this way: over a connection that carries requests and loses the answers, each of them puts one more copy of the prompt into the chat. A finished turn or an error is not sent again after such a failure.

What this does not cover: herdr-push that does not run sends nothing, and tells of a prompt only when it next starts and the agent still waits. A prompt that Telegram refuses for what it holds is not sent again. When herdr-push loses its connection to herdr while a prompt is on its way, the sending ends, because what the agent asks afterwards is not known to be the same.

## Services

Several services can be on at once, and each can take its own events (`on = ["blocked"]`). Secrets can come from the environment: `token = "${TELEGRAM_BOT_TOKEN}"`.

### Telegram

1. Message [@BotFather](https://t.me/BotFather), send `/newbot`, and copy the token.
2. Send your new bot any message, then open `https://api.telegram.org/bot<token>/getUpdates` and copy `message.chat.id`.

```toml
[[notify]]
type = "telegram"
token = "${TELEGRAM_BOT_TOKEN}"
chat_id = "123456789"
reply = true                    # optional, see "Reply from Telegram"
# reply_machines = ["local"]    # where a reply may act; this machine unless you list others
# allowed_users = ["123456789"] # needed when chat_id is a group
# layout = "plain"              # text and the screen as it is, see below
# layout = "topics"             # a topic for every terminal, see "Topics"
# start = ["claude"]            # with topics: buttons that start an agent in a shell
```

#### What a notification shows

A Telegram notification is laid out for reading on a phone:

- a heading: which agent, and what happened
- what the agent wrote last, as text
- for a prompt: the command it wants to run or the change it wants to make, as code; then the question, and what each choice means where the screen says so
- **Full screen**: a picture of the agent's screen, folded away. It is open when nothing else on the message shows what is asked.

A prompt and an error ring, and each is a message of its own. A finished turn makes no sound.

When the agent's last message is still the last one in the chat, the finished turn is written into that message: heading, text and picture are replaced, and its buttons go. A choice you tapped on it stays at the end of the message, see "Reply from Telegram". When anything came after that message, from the bot or from anyone in the chat, the finished turn is a new message: a changed message stays where it is, and nobody would look for news there. If Telegram refuses the change, for example because you deleted the message, the turn is a new message too.

herdr-push goes by the messages it sent and the ones it received. With `reply = false` it receives none, so it does not know of what you wrote in the chat yourself. Two herdr-push that share one chat do not know of each other's messages. After a restart it knows of no earlier message: a finished turn is only written into a message that was sent since. The plain layout never changes a message.

herdr-push reads these parts out of the screen, and it only knows how Claude Code draws one. For every other agent, and for a Claude Code screen it does not recognise, the message has the heading, herdr's own line about the agent and the picture, opened. Nothing is guessed. The buttons under a prompt do not depend on this: they are read the same way for every agent, see "Reply from Telegram".

The picture is 80 cells wide. Longer lines are wrapped, so a wide terminal stays readable on a phone. A character takes the cells a terminal gives it: two for Chinese, Japanese and Korean writing and most emoji. The picture's font has no shapes for those. Each is drawn as `?` in its two cells, so the columns of the screen still line up.

When Telegram refuses a message in this layout, the same notification goes out in the plain one: text, and the screen as it is. `layout = "plain"` sends every notification that way, with `screen_lines` lines of the screen and no picture. Use it if your Telegram app shows the rich layout badly.

Telegram refuses messages from a bot that sends too many at once: it allows about one a second in one chat, and 20 a minute in a group. When that happens, herdr-push waits as long as Telegram says and sends the message then. Messages that wait together leave one second apart. A notification is given up when Telegram asks for more than two minutes of waiting in all, or keeps refusing it; the log says which notification. A prompt that arrives late this way may be about a question the agent no longer asks: its buttons then press nothing, and tapping one sends you the current screen.

### Discord

Go to channel settings → Integrations → Webhooks → New Webhook, then copy the URL.

```toml
[[notify]]
type = "discord"
url = "${DISCORD_WEBHOOK_URL}"
```

### Slack

Create an app with an [incoming webhook](https://api.slack.com/messaging/webhooks) for a channel.

```toml
[[notify]]
type = "slack"
url = "${SLACK_WEBHOOK_URL}"
```

### ntfy

Install the [ntfy app](https://ntfy.sh) and subscribe to a topic. On the public server anyone who knows the topic name can read it, so pick a long random one, or use your own server.

```toml
[[notify]]
type = "ntfy"
topic = "herdr-7f3c9a1e5b2d"
# server = "https://ntfy.example.com"
# token = "${NTFY_TOKEN}"
```

`blocked` and `error` are sent with high priority.

### Bark (iOS)

Install [Bark](https://github.com/Finb/Bark) and copy your device key.

```toml
[[notify]]
type = "bark"
device_key = "${BARK_DEVICE_KEY}"
# server = "https://api.day.app"
```

`blocked` and `error` are sent as time-sensitive.

### Webhook

herdr-push POSTs the event as JSON: `event`, `headline`, `detail`, `source`, `address`, `app`, `title`, `where`, `kind`, `msg`, `screen` and `time`. The `headline` names the agent as a message does, so the terminal's address is mostly not in it; take that from `address`. With `secret` set, the body is signed with HMAC-SHA256 in `X-Herdr-Push-Signature: sha256=<hex>`.

```toml
[[notify]]
type = "webhook"
url = "https://example.com/herdr"
secret = "${WEBHOOK_SECRET}"
headers = { Authorization = "Bearer ${HOOK_TOKEN}" }
```

## Reply from Telegram

With `reply = true` on the Telegram service you can answer agents from the chat.

**When an agent asks something** (a `blocked` notification), the message has a button for every numbered choice that was read from its screen (`1 · Yes`, `2 · No`, …), plus **Esc** and **Read**. A tap presses that key in the agent. Replying to the message with the number does the same. There is no button for a choice that could not be read: you get Esc and Read, and `/keys` below.

The message says what became of its prompt. After you answer from Telegram, its heading changes to **✓ … answered from here**. When the answer was a choice, tapped or typed as its number, the message says which one at its end, under what was asked: **✓ You chose 1 · Yes**. When the agent goes on without an answer from Telegram, for example because you answered at the keyboard, the message loses its buttons and reads **◽ … no longer asked**. When `/read` sends a newer message for the same prompt, the older one loses its buttons and reads **◽ … see the newer message**. When an answer could not be delivered, the message reads **◽ … not answered from here · reply /read**. It does not say that nothing was pressed: a press that was reported as failed can still have arrived, so look at the screen before you answer again. A message in the plain layout has no heading to change: a tap is confirmed by a message there.

When the message then becomes the finished turn, its heading tells of that turn, and the line with what you tapped stays at its end. Only a tap is kept this way, and only for the turn it was made in. A turn that herdr-push did not see begin, because the agent was already at work when the watcher started or while the stream was down, gets no such line: the choice could be an earlier turn's.

The log names every tap on Input (`input asked -> …`), every text and key that was sent, and every finished turn that was written into a message instead of being sent: such a change makes no sound, so the log is where to see it.

**When an agent does not wait for anything**, its notifications have the button **✏️ Input**: a finished turn, an error, a screen that `/read` sent. Tap it, and the bot asks for your text with a message that opens the reply field of your app. What you write there is typed into the agent whole and sent with Enter, as its next message. That holds for a line that begins with a slash too: `/help` there is the agent's command, not the bot's. A reply to any of its notifications does the same without the button, except that the bot's own commands, listed below, are obeyed there.

Beside it is **📄 Read**, which does what a reply `/read` does: the agent's screen as it is now comes as a new message. If the agent asks something by then, that message shows the prompt with its choices. A message that shows no screen has no Read: with `screen_lines = 0` there is nothing to send.

The bot keeps nothing in mind between the tap and your text: your text reaches the agent because it is a reply to the bot's question, and a message that is no reply reaches nobody. If the agent started to ask something meanwhile, the text is not typed, and you get what it asks instead. A tap on Input while the agent asks does the same.

**A message that shows what an agent asks has no Input.** Text that is typed into a prompt with choices can press one of them: a `2` at its start picks the second. There it stays a command, `/type`.

In a reply:

- `/type your text` types text into what the agent asks and presses Enter. A plain reply is not typed into a prompt: each letter would be a key press in a dialog.
- `/keys esc`, `/keys down enter` or `/keys ctrl+c` press keys. Each word is the name of one key. For text, use Input or a plain reply.
- `/read` shows the agent's screen now, in the same layout as a notification. You can reply to that message as to a notification.

**Nothing is typed where no agent runs.** An agent that exits leaves its terminal behind, with a shell in it, and to a shell your text would be a command. So a reply to what that agent told before types nothing and presses nothing, Input asks for nothing, and the bot says that no agent runs there. `/read` and Read still show the terminal, as **🖥 api / 1 · terminal**. That message has Read, and no Input: it answers nothing, also not once an agent runs there again. With `start` in the config it also has the buttons that start an agent, see "Topics".

Anywhere, `/agents` lists agents and their state.

### What a reply can and cannot do

Replies are a remote keyboard, so herdr-push limits them.

**Who.** Only the configured `chat_id` is read, and in it only the right person:

- In a private chat with the bot, the sender must be the person the chat belongs to.
- In a group, set `allowed_users` to the Telegram user ids that may answer. herdr-push does not start with `reply = true` on a group without it. Messages posted in the name of the group (anonymous admins) are ignored.

**Where an agent runs.** Nothing is typed or pressed in a terminal whose agent has exited, or that never had one, see above.

**Where.** A reply acts only on the machines in `reply_machines`. Left out, that is `["local"]`: the machine that runs herdr-push. Add others by the name a message shows in brackets, which is the first part of their address (`prod` for `prod/t3`), or `"*"` for all. Agents on other machines still notify; their messages have no buttons and say that replies are off there. `/read` works for them.

**Which prompt.** herdr says "blocked" for one prompt and for the next alike. So while an agent waits, herdr-push presses a key only when all of this holds:

- The message is the newest one that showed what the agent asks, and the agent's status has not changed since.
- That message has not answered yet. Each message answers once.
- If the message showed numbered choices: the screen, read again at that moment, still shows the same choices under the same six lines above them. A panel that Claude Code shows at the right of its transcript does not count: it is left out of the lines a prompt is read from, so a diff that scrolls there does not make an answer fail.

Otherwise nothing is pressed, and you get the screen as it is now, in a message that can answer. `/read` gives you such a message at any time, for example after herdr-push lost its connection to herdr: nobody knows what an agent did in between, so messages from before answer nothing.

**When.** Messages sent while herdr-push was not running are skipped, so an old answer can't reach an agent that has moved on. The link between a notification and its agent is kept in memory for the last 1,000 messages; after a restart, agents that wait are announced again.

### What remains

- **Telegram sees it.** Notifications, screens and your replies pass through Telegram. With `layout = "topics"`, so do the names of the topics, see "Topics". Bot chats are not end-to-end encrypted. In the rich layout Telegram gets more of a screen than `screen_lines`: what the agent wrote last, and a picture of up to 60 lines. Use `screen_lines = 0` if screens must not leave the machine; buttons for choices then go away, because they come from the screen.
- **Your Telegram account is the key.** Whoever controls it, or the bot token, can do what you can do in a reply, and with `start` can run the commands you listed in your shells. Protect the account with two-step verification, keep the token out of the config file (`token = "${TELEGRAM_BOT_TOKEN}"`), and list only the machines you want to answer from a phone.
- **There is a moment between the check and the key press.** `hc keys` has no "only if it still asks this" option, so an agent that changes its prompt in that moment gets the key. The checks above make that moment short; they cannot remove it.
- **Six lines are not everything.** Two prompts with the same choices and the same six lines above them look the same to herdr-push. A prompt without numbered choices cannot be compared with the screen at all; for it, the first two checks are all there is.
- **Text and keys to an agent that does not wait.** The checks above are for an agent that waits. For one that does not, by what herdr-push knows, a reply is typed and `/keys` are pressed without them. If the agent started to ask something a moment ago, `hc send` still refuses the text, because it is never forced. `/keys` has no such safeguard, and neither has text through the herdr TUI: both can land in that new prompt.
- **A reported failure can still land.** herdr-push gives `hc` 15 seconds; `hc send` may hold text longer than that for a draft in the terminal. If a reply says it failed, look before you send it again.

## Topics

With `layout = "topics"` the chat with your bot gets a topic for every terminal of the herdr window: every tab, and every pane of a tab that is split, on this machine and on the others herdr reaches.

```toml
[[notify]]
type = "telegram"
token = "${TELEGRAM_BOT_TOKEN}"
chat_id = "123456789"   # the chat you have with the bot
reply = true
layout = "topics"
```

A topic is named after its terminal, for example `⚠️ api / 1 · claude-code @mbp`:

- a mark for what its agent tells: ⚠️ it waits for you, ❌ an error, ⏳ at work, ✅ a finished turn. An agent that idles has no mark, and neither has a terminal without an agent.
- the space and the tab. While two terminals would read alike, say two panes of one tab that run the same program, each also has its address: `api / 1 (t7) · zsh @mbp`. A terminal of which herdr knows no place has its address there.
- the agent, or else the program that runs in front, by the name herdr gives it. That name is the system's: Claude Code that herdr does not know as an agent is named by its version number.
- the machine: its host name up to the first dot. A terminal on another machine has the name herdr gives that machine: a tab on `vps` reads `ops / 1 · bash @vps`.

The name follows the terminal. It changes once the terminal has read the same way for three seconds, so a quick command in a shell renames nothing, and a topic is renamed once in ten seconds at most.

**A notification arrives in the topic of its terminal.** What herdr-push tells about a terminal that has a topic goes into that topic, laid out as in the rich layout. A finished turn is written into the terminal's last message there, when nothing came after that message in the same topic: what is said in another topic does not count. A notification about a terminal without a topic arrives outside the topics, and Telegram shows it in the topic it calls General. What the bot answers you goes where you wrote or tapped.

You answer a notification as before: with a tap, or with a reply to it.

**`/read` needs no reply in a topic.** Written into a topic, it shows the screen of the terminal of that topic as it is now. Where an agent runs, that is the message a reply `/read` gives, with its buttons. So does a tap on Read under a message the bot no longer remembers, such as one from before herdr-push was started.

**In the topic of a terminal without an agent, `/read` shows that terminal:** a shell, or whatever runs in front, as **🖥 api / 2 · zsh**. This is the one screen that leaves your machine without a notification, and it does so only when you ask:

- only for the machines in `reply_machines`, and never with `screen_lines = 0`;
- it has Read, and no Input. What you write in the topic of such a terminal is refused, whatever it is, and the bot says that no agent runs there. The one thing that is typed into it is a command you listed to start, see below.

**The topic does not say which agent text is for.** Text, `/type` and `/keys` still take a reply to a notification, and a choice is still pressed only from the message that showed it.

### Start an agent in a shell

With `start`, a terminal without an agent can get one from Telegram:

```toml
layout = "topics"
start = ["claude"]   # up to 8 command lines, each typed as it stands
```

The topic of a terminal without an agent then holds a message with a button for each command, **▶ claude**. It is posted without a sound once the terminal has read the same way for three seconds. It goes when an agent runs there, and comes back when the agent has exited. The screen that `/read` shows of such a terminal has the same buttons. A terminal on a machine that is not in `reply_machines` gets none.

A tap types the command into the shell of that terminal, with Enter, and it runs there as you. So the tap is refused, and tells you why, unless all of this holds:

- the command stands in `start` exactly as the button carries it. A button from before you changed the list starts nothing that is not on the list now.
- the terminal is the one of the topic you tapped in, it is on a machine in `reply_machines`, and herdr-push knows of no agent in it.
- herdr, asked at that moment, says that it is the same terminal still, that a shell sits at its prompt in front (`zsh`, `bash`, `fish`, `sh`, `dash`, `ksh` or `nu`), and that nothing reports a status there. A tap starts nothing where `htop` or a build runs.
- no command was started in that terminal in the last ten seconds. A shell takes a moment to put a program in front, and a second tap in that moment would type into the program that is coming up.

Then `ctrl+c` clears the line of the shell, so that the command is not added to something half typed, and the command is typed. It is never forced. When `ctrl+c` fails, nothing is typed.

The bot then says what was typed, in a message with Input and Read. An agent that has just come up has told nothing, so there is no notification to answer it by: this message is where its first task goes. Input asks for your text once the agent is up, and says to try again until then. Read shows the terminal, for example when the shell did not find the command.

In a folder that Claude Code does not trust yet, it asks about the folder before anything else. herdr reports that as an agent that waits, so the question arrives as a notification like any other, and Input says that it asks something.

What this cannot rule out:

- **A moment between the look and the keys.** A program that starts in the terminal in that moment gets the `ctrl+c` and the command line. The moment is as long as two calls of `hc`.
- **A half-typed line is lost.** `ctrl+c` discards what stood at the prompt, also what you typed there yourself.
- **herdr-push does not know what a command does.** It types what you listed, in the folder that shell is in, on that machine. List only what you would type into any of your shells without looking.
- **The message can stay.** Telegram deletes a message for a bot only within 48 hours of its sending. An older one stays when an agent comes up. Its buttons still check the terminal before they act.
- **Only the herdr app can be asked.** The look at the terminal is `hc get`. Topics need the herdr app already.

When Telegram says that a topic does not exist, because someone deleted it, the message goes outside the topics that once, and the topic is made again.

What it does to your chat and your bot:

- **It changes settings of the bot.** When it starts, herdr-push sets three of them as it needs them: topics in the chat with the bot on (`has_topics_enabled`), the list of topics at the side on (`has_topic_sidebar`), and the right of people to make and delete topics there off (`allows_users_to_create_topics`). Where people may make topics, the Telegram apps put every message you type outside a topic into a new topic of its own, and a reply to a notification would not arrive as one. herdr-push remembers what each setting was before. Telegram's terms for bot developers put a fee on purchases with Telegram Stars in a bot that has topics; herdr-push sells nothing.
- **It deletes topics, with every message in them.** That cannot be undone. A topic goes when its terminal has ended: herdr said that it finished or was removed, a list of all terminals came without it, or another terminal has its address. A lost connection to herdr deletes nothing.
- **A terminal on another machine keeps its topic when a list comes without it.** The link to that machine may be down, and what herdr lists then is not known. Such a topic goes only when herdr says that the terminal ended, or when another terminal has its address. So it can stay after a terminal that ended while herdr-push did not run, or while the link was down. The log names every terminal that is in no list. To remove such a topic, delete it as said below, or run `herdr-push topics clear` and start again.
- **It remembers its topics in a file:** `~/.local/state/herdr-push/topics-<bot id>-<chat id>.json`, or under `$XDG_STATE_HOME`, readable by you alone. Telegram cannot list the topics of a chat, so this file is all herdr-push knows of them. Without it, herdr-push makes every topic again, and the earlier ones stay until you delete them by hand.
- **You cannot delete a topic yourself** while people may not make topics. To remove one that herdr-push does not know, allow it for the moment in [@BotFather](https://t.me/BotFather), in the settings of the bot, delete the topic, and disallow it again. A topic of a terminal that you delete this way is made again when the terminal next changes its name, or when the next notification about it finds the topic gone.
- **A topic can exist twice.** When Telegram makes a topic and its answer does not arrive, herdr-push asks again and remembers the second one. The first stays until you delete it.
- **Telegram sees the names.** Where each terminal is, what runs in front of it, the name of your machine and the names herdr has for your other machines go to Telegram as soon as they change, for every tab, also with `screen_lines = 0`.

Not every terminal gets a topic:

- A terminal that an agent started for a job (`hc run`) has no tab in the window, and gets none.
- A terminal that herdr gives no creation time gets none, and the log says so: it could not be told from the next terminal at its address.
- The herdr TUI does not say which terminals there are. With the TUI alone, topics are off and the log says so.

Topics are made one second apart, in the order of their places: a window with 30 terminals has its topics after half a minute. Renames are a second apart too. When Telegram refuses a call because the bot asks too much, herdr-push waits as long as Telegram says. After any other failure it tries again, first after two seconds, then after longer, a minute at most. Messages do not wait for topics.

**The way back.** Give the service another layout, or stop herdr-push, then run:

```sh
herdr-push topics clear
```

It deletes every topic herdr-push remembers, with its messages, sets the settings of the bot that herdr-push changed back to what they were, and removes the file. When a topic cannot be deleted, it stops there and leaves the settings as they are; run it again later. Do not run it next to a herdr-push that keeps topics for the same chat: that one would make them again.

## Keep it running

**macOS (launchd).** Save this as `~/Library/LaunchAgents/dev.herdr-push.plist`, then run `launchctl load ~/Library/LaunchAgents/dev.herdr-push.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>dev.herdr-push</string>
  <key>ProgramArguments</key><array><string>/opt/homebrew/bin/herdr-push</string></array>
  <key>EnvironmentVariables</key><dict>
    <key>PATH</key><string>/Users/YOU/.local/bin:/usr/bin:/bin</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardErrorPath</key><string>/Users/YOU/Library/Logs/herdr-push.log</string>
</dict></plist>
```

Use the path `command -v herdr-push` prints. `PATH` must include the folder where `hc` lives (the herdr app installer puts it in `~/.local/bin`). The log names agents and what was pressed, so it goes to your own `~/Library/Logs`, not to `/tmp`, which every user of the machine can read and write.

**Linux (systemd user unit).** Save this as `~/.config/systemd/user/herdr-push.service`, then run `systemctl --user enable --now herdr-push`:

```ini
[Unit]
Description=herdr-push

[Service]
ExecStart=/home/linuxbrew/.linuxbrew/bin/herdr-push
Environment=PATH=%h/.local/bin:/usr/bin:/bin
Restart=always

[Install]
WantedBy=default.target
```

## How it works

- **herdr app:** herdr-push follows `hc events --json`, which gives a snapshot and then one line per change. Agents report their state through OSC 7501. Replies go through `hc send` and `hc keys`. Only `/type` into an agent that waits uses `hc send --force`. The address and the text follow a `--`, so a reply that starts with a dash is text and not an option of `hc`.
- **herdr TUI:** herdr-push talks to the server socket (`~/.config/herdr/herdr.sock`, `HERDR_SESSION` or `HERDR_SOCKET_PATH`).
  - It subscribes to `pane.created` and `pane.closed`, plus `pane.agent_status_changed` for every pane. A status subscription names one pane, so it subscribes again when panes come and go, and reconciles with `session.snapshot`.
  - Replies use `pane.send_input` and `pane.send_keys`.

- **Topics:** the same stream of `hc events --json` says which terminals there are, what runs in front of each and when one ends. herdr-push keeps the topics with the Bot API calls `createForumTopic`, `editForumTopic` and `deleteForumTopic`, and reads and sets the bot's own settings with `getMe` and `setMySettings`.

Remote machines that herdr-core manages show up like local ones, with addresses such as `vps/t7`.

## Status

This is early. The herdr app path was tested end to end against herdr-core 0.1.22: an agent that blocks, gets an answer through a reply, and finishes. The rules in "What a reply can and cannot do" came after that. They are covered by tests that run the watcher, the notifier and the reply side together against a fake Telegram API and a fake terminal, and have not yet been run against a live bot. The TUI path is tested against a fake server that follows the published herdr socket API (protocol 22). Reports from TUI users are very welcome.

The rich Telegram layout was sent to a live bot and its parts were read from Claude Code 2.1 screens at 80 and 200 columns, with and without a side panel. Telegram accepted the program's own requests for a rich prompt, for taking its buttons away and for changing its heading with the picture kept. Those requests were sent with curl, not by a running herdr-push. A tap on a rich message was then answered end to end by a running herdr-push against a live bot: the key reached the terminal and the heading changed. For a finished turn that is written into a message, Telegram accepted the program's own request: the message took the new text and a newly uploaded picture, kept the line that says what was chosen, and lost its buttons. That request was sent with curl too. A running herdr-push then did it against a live bot: after a tap the message said at its end what was chosen, and when the agent finished, the same message took the heading of the finished turn and kept that line. By the log no new message was sent for the turn. In an earlier run the agent finished the moment it was answered; the fix for what that showed is covered by a test and was not run live again. Other agents get the picture only. How many cells a character takes was measured on the terminal of hc 0.1.23, and where Claude Code breaks a line of wide characters was not measured: another terminal may count some characters differently, and a side panel is then not left out of that screen. The `screen_lines` lines that the plain layout and the other services show are without the side panel only when five of them or more have its border; herdr-push does not read more of a screen to find out.

Topics: what Telegram answers to the calls was first read with a script against a live bot. The part of herdr-push that keeps the topics then ran against a live bot with two made-up terminals. It set the three settings, made both topics, renamed one when its terminal changed, deleted the other when its terminal ended, and made a topic again that had been deleted by hand; `Clear` then deleted what was left, set the settings back and removed the file. Telegram kept the right of people to make topics off when the same call turned topics on; left to itself, turning topics on turns that right on too. The part that reads the terminals from `hc events` ran against a real herdr with a few dozen terminals: it counted them, and it reported a terminal that was started, changed and ended meanwhile. The two parts first ran together in a test, with a script in the place of `hc` and a recording Bot API. Then `herdr-push watch` kept topics for a real window with a few dozen terminals: it set the three settings, made a topic for every terminal on its own machine within the first minute, kept those topics across a restart, and after the restart made the topics for the tabs of other machines, named after those machines. A notification with buttons went out while topics were on. In a Telegram app the list of topics showed, and notifications that were in no topic were answered in the view the app calls All, also one about an agent on another machine. Notifications in the topic of their terminal: a script sent a rich message, a plain one, and one with a button into a topic of a live bot, and Telegram put each there; it put an answer that named no topic into the topic of the message it answered; and it refused a message for a deleted topic with the words herdr-push looks for. A running herdr-push then sent a prompt of an agent into the topic of its terminal. A choice was tapped on it in a Telegram app, inside that topic: the tap arrived with the thread of that topic, and the key reached the terminal. On the same start, the names of 28 of 30 topics lost their address within a minute, and the two that kept it were twins. The renames left no line of their own in the topics. A finished turn was then written into the message of its prompt in a topic, and so was the turn after it: in the app, the message that had been sent as the prompt showed the finished turn, with Input under it. The log did not say that such a turn was written and not sent; it does now. A reply written inside a topic arrived as a reply, with the thread of that topic. A message there that is no reply, and a topic that is found gone, were not seen in a run. Input: a script sent a message that opens the reply field into a topic of a live bot, and Telegram took it. Input was then tapped in a Telegram app, on a finished turn inside a topic: the bot's question arrived there as a reply to that turn, the app took what was written as a reply to the question, and by the log the text reached the terminal whole. What herdr reports of the terminals of another machine when the link to it drops is not known either, which is why a list without such a terminal deletes nothing. A terminal on another machine that ends while the link to it is down has not been seen in a run. Later the same herdr-push ran for a window of 30 terminals, 10 of them on other machines: the number of topics it remembered went from 30 to 29 and back to 30 while it ran, and then matched the terminals of the window one to one. A topic leaves that count only when Telegram took its deletion; the log has no line for that, so no single deletion was watched. Then a tab of another machine was closed in the window on purpose. About a minute later its topic was gone from the ones herdr-push remembers, nothing else had changed, and the 29 topics that were left matched the 29 terminals of the window one to one. Whether the Telegram app still showed the topic was not looked at.

Names without the address of the terminal, and Read beside Input, were seen in a Telegram app on a finished turn in a topic. Sending a notification again after Telegram's servers failed to take it or gave no answer, a prompt that is sent until it arrives, and the refusal of a finished turn that is older than what the chat shows are covered by tests only: after the one failure that led to them, none has happened in a run. `/read` in a topic without a reply, the screen of a terminal without an agent, and the refusal to type where no agent runs are covered by tests only so far. So is starting an agent from a topic. Its order of keys was tried by hand with `hc` in shells made for that: a line that was half typed was discarded and the command ran. `claude` typed that way was in front of its shell, by what herdr reported, between one and three seconds later. Nothing was typed to it after that, and herdr reported its status within five seconds: `idle` in a folder Claude Code trusted, `blocked` in a new folder, where it first asks whether to trust the folder. A running herdr-push then posted the message with the start buttons into the topics of the four terminals without an agent of a window with 21 terminals, and into no other. A tap on a start button against a live bot has not been seen yet.

Not supported yet:

- the TUI on native Windows (named pipe)
- replies from Discord and Slack, which need a bot connection instead of a webhook

## Related

- [Ovis](https://github.com/devswha/ovis) and [herdr-mobile-relay](https://github.com/0cv/herdr-mobile-relay): full phone and web clients with push.
- [herdr-webhook-notify](https://github.com/zgxme/herdr-webhook-notify): webhook notifications as a herdr TUI plugin.
- [herdr-telegram-agents](https://github.com/permgps/herdr-telegram-agents): drive agents from Telegram topics, for the TUI.

## License

Apache-2.0
