# herdr-push

Get a message on your phone when a [herdr](https://herdr.dev) agent needs you or finishes, in the app you already use: **Telegram, Discord, Slack, ntfy, Bark**, or any webhook. With Telegram the chat is a remote as well: **tap a choice to answer the agent, give it its next task, read its terminal, start an agent in a shell**.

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

The herdr mobile app shows a banner only while it is open, because iOS closes SSH in the background. herdr-push runs next to your agents and pushes through a service your phone already listens to.

## What it does

- **It notifies** when an agent starts waiting for you, finishes a turn, or reports an error. Only changes notify, and a turn that took less than `min_working` seconds (default 30) stays quiet. See [docs/notifications.md](docs/notifications.md).
- **It shows what is asked.** A Telegram notification is laid out for a phone: what the agent wrote last, the command it wants to run or the change it wants to make, the question with its choices, and a picture of the screen. These parts are read out of a Claude Code screen. Any other agent gets a heading and the [picture](docs/images/screen.png). Nothing is guessed.
- **You answer from the chat.** With `reply = true` a prompt has a button for every numbered choice, plus Esc and Read. A finished turn has Input, which types your next message into the agent, and Read, which sends its screen as it is now. See [Reply from Telegram](#reply-from-telegram).
- **Every terminal has a topic.** With `layout = "topics"` the chat with your bot gets a topic for every tab and pane of the herdr window. A topic is named after the place of its terminal, the program in it and its machine, and marked with what its agent tells. A notification arrives in the topic of its terminal, and a topic goes when its terminal ends. See [Topics](#topics).
- **It starts agents.** With `start = ["claude"]` the topic of a terminal without an agent has a button that types that command into the shell there.
- **It knows your other machines.** Agents on machines that herdr-core manages notify like local ones, with the machine in the heading. A reply acts only on the machines you list.
- **It is one binary.** It runs next to herdr and needs nothing else: no server, no database, no open port. It only calls out, to herdr on your machine and to the services you set up.

## How it works

```
herdr app ── hc events --json ──┐
                                ├──▶ watch ──▶ notify ──▶ Telegram · Discord · Slack · ntfy · Bark · webhook
herdr TUI ── server socket ─────┘

a terminal   ◀── hc keys · hc send ── reply  ◀── taps and replies in the Telegram chat
the window   ── hc events --json ──▶ topics ──▶ one Telegram topic for every terminal
```

`herdr-push watch` is one process that runs for as long as you want notifications.

1. **It follows herdr.** For the herdr app it runs `hc events --json`; for the herdr TUI it subscribes on the server socket. Both tell the same things: which terminals there are, where each one is, what runs in it, and the status its agent reports. (`internal/herdr`)
2. **It decides what is news.** A change of status becomes `blocked`, `done` or `error`, or nothing. Left out are what was already on screen when herdr-push started, except an agent that already waits for you, a repeated `done` or `error` within `cooldown` seconds, and a turn shorter than `min_working`. (`internal/watch`)
3. **It reads the screen.** For a notification it takes the last lines of the agent's screen from herdr and cleans them up. A Claude Code screen is taken apart into what the agent said and what it asks. For Telegram the screen is also drawn as a picture, with a font that is inside the binary. (`internal/screen`, `internal/picture`, `internal/cells`)
4. **It sends.** Each service gets its notification on its own, so a slow one does not hold up the others. What did not arrive is sent again, by rules that depend on how the sending failed. (`internal/notify`)
5. **It takes answers.** With `reply = true` it asks Telegram for taps and replies. Each one is traced to the notification it answers, or to the topic it was sent in, and through that to one terminal. It is checked against the rules under [Reply from Telegram](#reply-from-telegram), and only then becomes `hc keys` or `hc send`. (`internal/reply`)
6. **It keeps the topics.** With `layout = "topics"` the same events say which terminals there are. herdr-push makes a topic for each, renames it when the terminal changes, and deletes it when the terminal ends. (`internal/topics`)

herdr-push keeps what it knows in memory, for example which notification was about which agent. It writes two files: the config that `herdr-push init` makes, and with topics the list of its topics, because Telegram cannot list them.

The calls it makes:

- **herdr app:** herdr-push follows `hc events --json`, which gives a snapshot and then one line per change. Agents report their state through OSC 7501. Replies go through `hc send` and `hc keys`. Only `/type` into an agent that waits uses `hc send --force`. The address and the text follow a `--`, so a reply that starts with a dash is text and not an option of `hc`.
- **herdr TUI:** herdr-push talks to the server socket (`~/.config/herdr/herdr.sock`, `HERDR_SESSION` or `HERDR_SOCKET_PATH`).
  - It subscribes to `pane.created` and `pane.closed`, plus `pane.agent_status_changed` for every pane. A status subscription names one pane, so it subscribes again when panes come and go, and reconciles with `session.snapshot`.
  - Replies use `pane.send_input` and `pane.send_keys`.

- **Topics:** the same stream of `hc events --json` says which terminals there are, what runs in front of each and when one ends. herdr-push keeps the topics with the Bot API calls `createForumTopic`, `editForumTopic` and `deleteForumTopic`, and reads and sets the bot's own settings with `getMe` and `setMySettings`.

Remote machines that herdr-core manages show up like local ones, with addresses such as `vps/t7`.

It has three dependencies beside the Go standard library: [BurntSushi/toml](https://github.com/BurntSushi/toml) reads the config, [golang.org/x/image](https://pkg.go.dev/golang.org/x/image) holds the font of the picture and draws it, and [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) holds the Unicode table that says how many cells a character takes.

## Install

**Download** the archive for your system from [Releases](https://github.com/moldabekov/herdr-push/releases): macOS, Linux or Windows, on amd64 or arm64. Check it against `checksums.txt`, unpack it, and put `herdr-push` on your `PATH`. The archives are built on the maintainer's machine, not by CI, and they are not signed or notarized: macOS can refuse to start a binary that came through a browser, and `xattr -d com.apple.quarantine herdr-push` lets it start.

**Go**: `go.mod` names Go 1.27.5, and Go 1.21 or newer fetches that toolchain by itself.

```sh
go install github.com/moldabekov/herdr-push@latest
```

**From source**, to run exactly the code you have read:

```sh
git clone https://github.com/moldabekov/herdr-push
cd herdr-push
make test && make install   # into ~/.local/bin; BINDIR=/some/folder for another place
```

herdr-push can type into your agents. If that matters to you, read the code and build it from source.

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

For Telegram:

1. Message [@BotFather](https://t.me/BotFather), send `/newbot`, and copy the token.
2. Send your new bot any message, then open `https://api.telegram.org/bot<token>/getUpdates` and copy `message.chat.id`.

```toml
[[notify]]
type = "telegram"
token = "${TELEGRAM_BOT_TOKEN}"
chat_id = "123456789"
reply = true            # optional: answer agents from the chat
# layout = "topics"     # a topic for every terminal; needs reply = true and the herdr app
# start = ["claude"]    # with topics: buttons that start an agent in a shell
```

The two commented lines turn on more. Read [Topics](#topics) before you take a `#` away: topics change settings of your bot and delete messages, and `start` lets the chat type a command into your shells. The other services are in [docs/services.md](docs/services.md).

## Configuration

The config is `~/.config/herdr-push/config.toml`, or the file that `-config <path>` names. `herdr-push init` writes a starter file with the usual keys in it, commented.

| Key | Default | What it sets |
| :-- | :-- | :-- |
| `on` | `["blocked", "done", "error"]` | which events notify. A service can have an `on` of its own |
| `source` | `"auto"` | which herdr to follow: `auto` (every one that is running), `core` (the herdr app) or `tui` |
| `min_working` | `30` | a finished turn notifies only when the agent worked on it for at least this many seconds. `0`: every turn |
| `cooldown` | `10` | for this many seconds a repeated `done` or `error` of the same agent is quiet |
| `screen_lines` | `8` | lines of the agent's screen in a notification. `0`: no screen is sent |
| `hc` | `hc` on your `PATH` | the `hc` binary of the herdr app |
| `socket` | the one herdr uses | the socket of the herdr TUI server |

A Telegram service has these beside `type = "telegram"`:

| Key | Default | What it sets |
| :-- | :-- | :-- |
| `token` | | the token of your bot, from [@BotFather](https://t.me/BotFather) |
| `chat_id` | | your chat with the bot, or a group |
| `reply` | `false` | `true`: agents can be answered from the chat |
| `reply_machines` | `["local"]` | where a reply may act: `"local"` is the machine that runs herdr-push; add others by name, or `"*"` for all |
| `allowed_users` | | the Telegram user ids that may answer. A group needs it |
| `layout` | `"rich"` | `"plain"`: text and the screen as it is, no picture. `"topics"`: rich, and a topic for every terminal |
| `start` | none | with topics: up to 8 commands, each with a button that types it into a shell |

A secret can come from the environment: `token = "${TELEGRAM_BOT_TOKEN}"`. herdr-push does not start with a variable that is not set, or with a key it does not know.

## Services

Several services can be on at once, and each can take its own events.

| Service | What you need | What you get |
| :-- | :-- | :-- |
| Telegram | a bot token and your chat id | notifications, answers, topics |
| Discord | a webhook URL of a channel | notifications |
| Slack | an incoming webhook | notifications |
| ntfy | a topic name, on ntfy.sh or your own server | notifications; `blocked` and `error` with high priority |
| Bark (iOS) | your device key | notifications; `blocked` and `error` as time-sensitive |
| Webhook | a URL | the event as JSON, signed with HMAC-SHA256 when you set a `secret` |

The config of each is in [docs/services.md](docs/services.md). When a notification is sent, when it is sent again and when it is given up is in [docs/notifications.md](docs/notifications.md).

## Reply from Telegram

With `reply = true` on the Telegram service you can answer agents from the chat.

| In the chat | What happens |
| :-- | :-- |
| a tap on `1 · Yes` | that key is pressed in the agent that asked. A reply with the number does the same |
| a tap on a choice without a number, such as `Yes, I trust this folder` | the cursor is moved there with the arrow keys, and Enter takes it once the screen shows the cursor on it |
| ⎋ Esc | Esc is pressed in the agent that asked |
| ✏️ Input | the bot asks for your text, and types what you answer into the agent, with Enter |
| 📄 Read, or a reply `/read` | the agent's screen as it is now comes as a new message |
| a reply to a notification | your text is typed into that agent, when it does not wait for an answer |
| a reply `/type your text` | text is typed into what the agent asks |
| a reply `/keys esc` | keys are pressed |
| `/agents` | the agents and their state |
| ▶ claude | with `start`: the command is typed into the shell of that topic |

A message says what became of its prompt: answered from here, with the choice you tapped; no longer asked; or not answered from here.

Replies are a remote keyboard, so herdr-push limits them:

- **Who.** Only the configured chat is read, and in it only the person it belongs to. A group needs `allowed_users`.
- **Where.** A reply acts only on the machines in `reply_machines`: the machine that runs herdr-push, unless you list others.
- **Which prompt.** A key is pressed only from the newest message that showed what the agent asks, once, and only when the screen, read again at that moment, still shows the same choices under the same lines. Otherwise nothing is pressed, and you get the screen as it is now, in a message that can answer.
- **Only where an agent runs.** Nothing is typed or pressed in a terminal without an agent: to a shell your text would be a command. The one exception is a command you listed in `start`, typed into a shell that sits at its prompt.
- **Only what you sent while it ran.** Messages sent while herdr-push was not running are skipped.

The checks do not cover everything. **Telegram sees** every notification, every screen and every reply. **Your Telegram account is the key**: whoever controls it, or the bot token, can do what you can do in a reply. Protect the account with two-step verification, and keep the token out of the config file. [docs/telegram.md](docs/telegram.md) has every rule in full, and under "What remains" what they cannot rule out. To report a flaw in them, see [SECURITY.md](SECURITY.md).

## Topics

With `layout = "topics"` the chat with your bot gets a topic for every terminal of the herdr window: every tab, and every pane of a tab that is split, on this machine and on the others herdr reaches. A topic reads `⚠️ 1 · api / claude-code @mbp`: a mark for what the agent tells, the tab, the space, the program, the machine. The tab comes first, so that Telegram, which cuts a long name in its list, still shows which tab of a space a topic is.

- A notification arrives in the topic of its terminal, and you answer it there.
- `/read` written into a topic shows the terminal of that topic, also where no agent runs.
- With `start`, the topic of a terminal without an agent has the buttons that start one.

Before you turn it on, know what it does: it changes three settings of the bot, and it deletes a topic, with every message in it, when the terminal of that topic ends. `herdr-push topics clear` deletes the topics it made and sets the bot's settings back. All of it is in [docs/topics.md](docs/topics.md).

## Keep it running

herdr-push sends nothing while it does not run. [docs/running.md](docs/running.md) has a launchd agent for macOS and a systemd user unit for Linux.

## Build

```sh
make            # ./herdr-push for this machine
make install    # into ~/.local/bin, or BINDIR=/some/folder
make check      # gofmt, go vet, the licence file and the tests with the race detector: what CI runs
make dist       # macOS, Linux and Windows on amd64 and arm64, into dist/, with checksums
make vuln       # govulncheck
make help       # every target
```

`make` builds for size and for the same result anywhere: no symbol table and no debug data (`-s -w`), no paths of the machine that built it (`-trimpath`), no build id, no C library (`CGO_ENABLED=0`). On an Apple Silicon Mac the binary is 8.2 MB, where a plain `go build` gives 12.1 MB. Two builds of one commit, in two folders, give the same bytes.

`go install` builds without these flags and gives 12.1 MB. `go install -trimpath -ldflags='-s -w' github.com/moldabekov/herdr-push@latest` gives a binary about as small as `make` does.

`make dist PACK=1` also packs the Linux binaries with [upx](https://upx.github.io), to about 3 MB. A packed binary unpacks itself into memory every time it starts, and some virus scanners distrust packed files. A packed macOS binary does not start, so those are left as they are.

How a release is made is in [RELEASING.md](RELEASING.md).

## Status

This is early. What each release changed is in [CHANGELOG.md](CHANGELOG.md). [docs/status.md](docs/status.md) tells part by part what ran against a live Telegram bot and a real herdr window, and what only tests cover. In short:

- **Ran live:** notifications in the rich layout and in topics; a tap on a choice, with the key reaching the terminal; Input; a finished turn written into the message of its prompt; topics made, renamed and deleted for a window of 30 terminals, 10 of them on other machines; the message with the start buttons, posted for the terminals without an agent and for no other; a tap on it that started `claude` in a shell, and one that was refused where `htop` ran; Input under the message that said what was started; a choice of Claude Code's question whether to trust a folder, a menu without numbers; topic names with the tab first.
- **Covered by tests only:** `/read` written into a topic; the refusal to type where no agent runs; sending again after Telegram's servers failed; the herdr TUI, which runs against a fake server that follows the published socket API.

The tests run the watcher, the notifier and the reply side together against a fake Telegram API and a fake terminal. They pass on macOS and Linux.

Not supported yet:

- the TUI on native Windows (named pipe)
- replies from Discord and Slack, which need a bot connection instead of a webhook

## Related

- [Ovis](https://github.com/devswha/ovis) and [herdr-mobile-relay](https://github.com/0cv/herdr-mobile-relay): full phone and web clients with push.
- [herdr-webhook-notify](https://github.com/zgxme/herdr-webhook-notify): webhook notifications as a herdr TUI plugin.
- [herdr-telegram-agents](https://github.com/permgps/herdr-telegram-agents): drive agents from Telegram topics, for the TUI.

## Credits

herdr-push was created by [@yatping](https://github.com/yatping). This repository is a fork of [yatping/herdr-push](https://github.com/yatping/herdr-push), taken at its release `v0.1.0`.

The original gave the project its shape: the two herdr backends, the six services, the config, and the reply from Telegram with a button for every choice. This fork added the rules for who may answer what and where, the layout with the picture of the screen, the sending again of what did not arrive, topics, Input, and starting an agent from a topic. Most files of the original were changed on the way. The git history has every change, beginning with the commits of the original.

## License

Apache-2.0, like the original. See [LICENSE](LICENSE) and [NOTICE](NOTICE). A binary also holds code of Go, of three modules and of the Go Mono font; their licences are in [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES).
