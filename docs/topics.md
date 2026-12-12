# Topics

A Telegram topic for every terminal of the herdr window. Back to the [README](../README.md).

With `layout = "topics"` the chat with your bot gets a topic for every terminal of the herdr window: every tab, and every pane of a tab that is split, on this machine and on the others herdr reaches.

```toml
[[notify]]
type = "telegram"
token = "${TELEGRAM_BOT_TOKEN}"
chat_id = "123456789"   # the chat you have with the bot
reply = true
layout = "topics"
```

A topic is named after its terminal, for example `⚠️ 1 · api / claude-code @mbp`:

- a mark for what its agent tells: ⚠️ it waits for you, ❌ an error, ⏳ at work, ✅ a finished turn. An agent that idles has no mark, and neither has a terminal without an agent.
- the tab, then the space. The tab comes first because it is what tells the topics of one space apart, and Telegram cuts the end of a long name in its list of topics: `shell · herdr-push check / zsh @mbp` and `htop · herdr-push check / htop @mbp` still differ where the list cuts them. A name too long for Telegram loses the end of the space first. While two terminals would read alike, say two panes of one tab that run the same program, each also has its address: `1 (t7) · api / zsh @mbp`. A terminal of which herdr knows no place has its address there.
- the agent, or else the program that runs in front, by the name herdr gives it. That name is the system's: Claude Code that herdr does not know as an agent is named by its version number.
- the machine: its host name up to the first dot. A terminal on another machine has the name herdr gives that machine: a tab on `vps` reads `1 · ops / bash @vps`.

The name follows the terminal. It changes once the terminal has read the same way for three seconds, so a quick command in a shell renames nothing, and a topic is renamed once in ten seconds at most.

**A notification arrives in the topic of its terminal.** What herdr-push tells about a terminal that has a topic goes into that topic, laid out as in the rich layout. A finished turn is written into the terminal's last message there, when nothing came after that message in the same topic: what is said in another topic does not count. A notification about a terminal without a topic arrives outside the topics, and Telegram shows it in the topic it calls General. What the bot answers you goes where you wrote or tapped.

You answer a notification as before: with a tap, or with a reply to it.

**`/read` needs no reply in a topic.** Written into a topic, it shows the screen of the terminal of that topic as it is now. Where an agent runs, that is the message a reply `/read` gives, with its buttons. So does a tap on Read under a message the bot no longer remembers, such as one from before herdr-push was started.

**In the topic of a terminal without an agent, `/read` shows that terminal:** a shell, or whatever runs in front, as **🖥 api / 2 · zsh**. This is the one screen that leaves your machine without a notification, and it does so only when you ask:

- only for the machines in `reply_machines`, and never with `screen_lines = 0`;
- it has Read, and no Input. What you write in the topic of such a terminal is refused, whatever it is, and the bot says that no agent runs there. The one thing that is typed into it is a command you listed to start, see below.

**The topic does not say which agent text is for.** Text, `/type` and `/keys` still take a reply to a notification, and a choice is still pressed only from the message that showed it.

When Telegram says that a topic does not exist, because someone deleted it, the message goes outside the topics that once, and the topic is made again.

Topics are made one second apart, in the order of their places: a window with 30 terminals has its topics after half a minute. Renames are a second apart too. When Telegram refuses a call because the bot asks too much, herdr-push waits as long as Telegram says. After any other failure it tries again, first after two seconds, then after longer, a minute at most. Messages do not wait for topics.

## Your chat and your bot

What it does to your chat and your bot:

- **It changes settings of the bot.** When it starts, herdr-push sets three of them as it needs them: topics in the chat with the bot on (`has_topics_enabled`), the list of topics at the side on (`has_topic_sidebar`), and the right of people to make and delete topics there off (`allows_users_to_create_topics`). Where people may make topics, the Telegram apps put every message you type outside a topic into a new topic of its own, and a reply to a notification would not arrive as one. herdr-push remembers what each setting was before. Telegram's terms for bot developers put a fee on purchases with Telegram Stars in a bot that has topics; herdr-push sells nothing.
- **It deletes topics, with every message in them.** That cannot be undone. A topic goes when its terminal has ended: herdr said that it finished or was removed, a list of all terminals came without it, or another terminal has its address. A lost connection to herdr deletes nothing.
- **A terminal on another machine keeps its topic when a list comes without it.** The link to that machine may be down, and what herdr lists then is not known. Such a topic goes only when herdr says that the terminal ended, or when another terminal has its address. So it can stay after a terminal that ended while herdr-push did not run, or while the link was down. The log names every terminal that is in no list. To remove such a topic, delete it as said below, or run `herdr-push topics clear` and start again.
- **It remembers its topics in a file:** `~/.local/state/herdr-push/topics-<bot id>-<chat id>.json`, or under `$XDG_STATE_HOME`, readable by you alone. Telegram cannot list the topics of a chat, so this file is all herdr-push knows of them. Without it, herdr-push makes every topic again, and the earlier ones stay until you delete them by hand.
- **You cannot delete a topic yourself** while people may not make topics. To remove one that herdr-push does not know, allow it for the moment in [@BotFather](https://t.me/BotFather), in the settings of the bot, delete the topic, and disallow it again. A topic of a terminal that you delete this way is made again when the terminal next changes its name, or when the next notification about it finds the topic gone.
- **A topic can exist twice.** When Telegram makes a topic and its answer does not arrive, herdr-push asks again and remembers the second one. The first stays until you delete it.
- **Telegram sees the names.** Where each terminal is, what runs in front of it, the name of your machine and the names herdr has for your other machines go to Telegram as soon as they change, for every tab, also with `screen_lines = 0`.

## Terminals without a topic

Not every terminal gets a topic:

- A terminal that an agent started for a job (`hc run`) has no tab in the window, and gets none.
- A terminal that herdr gives no creation time gets none, and the log says so: it could not be told from the next terminal at its address.
- The herdr TUI does not say which terminals there are. With the TUI alone, topics are off and the log says so.

## Turning topics off

**The way back.** Give the service another layout, or stop herdr-push, then run:

```sh
herdr-push topics clear
```

It deletes every topic herdr-push remembers, with its messages, sets the settings of the bot that herdr-push changed back to what they were, and removes the file. When a topic cannot be deleted, it stops there and leaves the settings as they are; run it again later. Do not run it next to a herdr-push that keeps topics for the same chat: that one would make them again.

## Start an agent in a shell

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

In a folder that Claude Code does not trust yet, it asks about the folder before anything else. herdr reports that as an agent that waits, so the question arrives as a notification like any other, and Input says that it asks something. Its choices have no numbers, and each has a button: tap **Yes, I trust this folder**, see [Telegram](telegram.md#reply-from-telegram).

What this cannot rule out:

- **A moment between the look and the keys.** A program that starts in the terminal in that moment gets the `ctrl+c` and the command line. The moment is as long as two calls of `hc`.
- **A half-typed line is lost.** `ctrl+c` discards what stood at the prompt, also what you typed there yourself.
- **herdr-push does not know what a command does.** It types what you listed, in the folder that shell is in, on that machine. List only what you would type into any of your shells without looking.
- **The message can stay.** Telegram deletes a message for a bot only within 48 hours of its sending. An older one stays when an agent comes up. Its buttons still check the terminal before they act.
- **Only the herdr app can be asked.** The look at the terminal is `hc get`. Topics need the herdr app already.
