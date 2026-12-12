# Telegram

What a Telegram notification shows, how you answer one, and what an answer can and cannot do. Setting up the bot is in [services.md](services.md#telegram). Back to the [README](../README.md).

## What a notification shows

A Telegram notification is laid out for reading on a phone:

- a heading: which agent, and what happened
- what the agent wrote last, as text
- for a prompt: the command it wants to run or the change it wants to make, as code; then the question, and what each choice means where the screen says so
- **Full screen**: a picture of the agent's screen, folded away. It is open when nothing else on the message shows what is asked.

![The picture of a Claude Code screen that asks whether to run a command, as a notification carries it](images/screen.png)

A prompt and an error ring, and each is a message of its own. A finished turn makes no sound.

When the agent's last message is still the last one in the chat, the finished turn is written into that message: heading, text and picture are replaced, and its buttons go. A choice you tapped on it stays at the end of the message, see "Reply from Telegram". When anything came after that message, from the bot or from anyone in the chat, the finished turn is a new message: a changed message stays where it is, and nobody would look for news there. If Telegram refuses the change, for example because you deleted the message, the turn is a new message too.

herdr-push goes by the messages it sent and the ones it received. With `reply = false` it receives none, so it does not know of what you wrote in the chat yourself. Two herdr-push that share one chat do not know of each other's messages. After a restart it knows of no earlier message: a finished turn is only written into a message that was sent since. The plain layout never changes a message.

herdr-push reads these parts out of the screen, and it only knows how Claude Code draws one. For every other agent, and for a Claude Code screen it does not recognise, the message has the heading, herdr's own line about the agent and the picture, opened. Nothing is guessed. The buttons under a prompt do not depend on this: they are read the same way for every agent, see "Reply from Telegram".

The picture is 80 cells wide. Longer lines are wrapped, so a wide terminal stays readable on a phone. A character takes the cells a terminal gives it: two for Chinese, Japanese and Korean writing and most emoji. The picture's font has no shapes for those. Each is drawn as `?` in its two cells, so the columns of the screen still line up.

When Telegram refuses a message in this layout, the same notification goes out in the plain one: text, and the screen as it is. `layout = "plain"` sends every notification that way, with `screen_lines` lines of the screen and no picture. Use it if your Telegram app shows the rich layout badly.

Telegram refuses messages from a bot that sends too many at once: it allows about one a second in one chat, and 20 a minute in a group. When that happens, herdr-push waits as long as Telegram says and sends the message then. Messages that wait together leave one second apart. A notification is given up when Telegram asks for more than two minutes of waiting in all, or keeps refusing it; the log says which notification. A prompt that arrives late this way may be about a question the agent no longer asks: its buttons then press nothing, and tapping one sends you the current screen.

## Reply from Telegram

With `reply = true` on the Telegram service you can answer agents from the chat.

**When an agent asks something** (a `blocked` notification), the message has a button for every numbered choice that was read from its screen (`1 · Yes`, `2 · No`, …), plus **Esc** and **Read**. A tap presses that key in the agent. Replying to the message with the number does the same. There is no button for a choice that could not be read: you get Esc and Read, and `/keys` below.

**A menu whose choices have no numbers**, such as the question of Claude Code whether to trust a folder (`❯ No, exit` / `Yes, I trust this folder`), has a button for each choice as well. There a tap cannot press a number. It moves the cursor with the arrow keys instead, one line at a time, and reads the screen after each move. Enter takes whatever the cursor is on, so it is pressed only when the screen shows the cursor on the choice you tapped, under the same lines that the message showed. When the cursor does not move, or does not get to that choice, nothing is taken, and the message says that it was not answered. A reply with a number picks nothing in such a menu. Only a menu that is read narrowly counts: the last line with `❯`, and two to nine lines right above and below it whose text starts where the text of the cursor's line does, with at most three lines of hints under them.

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

**Nothing is typed where no agent runs.** An agent that exits leaves its terminal behind, with a shell in it, and to a shell your text would be a command. So a reply to what that agent told before types nothing and presses nothing, Input asks for nothing, and the bot says that no agent runs there. `/read` and Read still show the terminal, as **🖥 api / 1 · terminal**. That message has Read, and no Input: it answers nothing, also not once an agent runs there again. With `start` in the config it also has the buttons that start an agent, see [Topics](topics.md).

Anywhere, `/agents` lists agents and their state.

## What a reply can and cannot do

Replies are a remote keyboard, so herdr-push limits them.

**Who.** Only the configured `chat_id` is read, and in it only the right person:

- In a private chat with the bot, the sender must be the person the chat belongs to.
- In a group, set `allowed_users` to the Telegram user ids that may answer. herdr-push does not start with `reply = true` on a group without it. Messages posted in the name of the group (anonymous admins) are ignored.

**Where an agent runs.** Nothing is typed or pressed in a terminal whose agent has exited, or that never had one, see above.

**Where.** A reply acts only on the machines in `reply_machines`. Left out, that is `["local"]`: the machine that runs herdr-push. Add others by the name a message shows in brackets, which is the first part of their address (`prod` for `prod/t3`), or `"*"` for all. Agents on other machines still notify; their messages have no buttons and say that replies are off there. `/read` works for them.

**Which prompt.** herdr says "blocked" for one prompt and for the next alike. So while an agent waits, herdr-push presses a key only when all of this holds:

- The message is the newest one that showed what the agent asks, and the agent's status has not changed since.
- That message has not answered yet. Each message answers once.
- If the message showed numbered choices: the screen, read again at that moment, still shows the same choices under the same six lines above them. For a menu without numbers this holds before every move of the cursor, and the agent's status has not changed meanwhile. A panel that Claude Code shows at the right of its transcript does not count: it is left out of the lines a prompt is read from, so a diff that scrolls there does not make an answer fail.

Otherwise nothing is pressed, and you get the screen as it is now, in a message that can answer. `/read` gives you such a message at any time, for example after herdr-push lost its connection to herdr: nobody knows what an agent did in between, so messages from before answer nothing.

**When.** Messages sent while herdr-push was not running are skipped, so an old answer can't reach an agent that has moved on. The link between a notification and its agent is kept in memory for the last 1,000 messages; after a restart, agents that wait are announced again.

## What remains

- **Telegram sees it.** Notifications, screens and your replies pass through Telegram. With `layout = "topics"`, so do the names of the topics, see [Topics](topics.md). Bot chats are not end-to-end encrypted. In the rich layout Telegram gets more of a screen than `screen_lines`: what the agent wrote last, and a picture of up to 60 lines. Use `screen_lines = 0` if screens must not leave the machine; buttons for choices then go away, because they come from the screen.
- **Your Telegram account is the key.** Whoever controls it, or the bot token, can do what you can do in a reply, and with `start` can run the commands you listed in your shells. Protect the account with two-step verification, keep the token out of the config file (`token = "${TELEGRAM_BOT_TOKEN}"`), and list only the machines you want to answer from a phone.
- **There is a moment between the check and the key press.** `hc keys` has no "only if it still asks this" option, so an agent that changes its prompt in that moment gets the key. The checks above make that moment short; they cannot remove it.
- **Enter takes what the cursor is on.** In a menu without numbers, Enter goes down once the screen showed the cursor on your choice. A menu that comes up in the moment after that look, or a key that is pressed at the desk then, gets the Enter, and Enter takes whatever is marked there. The arrows that moved the cursor before a check failed stay pressed; they choose nothing.
- **Six lines are not everything.** Two prompts with the same choices and the same six lines above them look the same to herdr-push. A prompt without numbered choices cannot be compared with the screen at all; for it, the first two checks are all there is.
- **Text and keys to an agent that does not wait.** The checks above are for an agent that waits. For one that does not, by what herdr-push knows, a reply is typed and `/keys` are pressed without them. If the agent started to ask something a moment ago, `hc send` still refuses the text, because it is never forced. `/keys` has no such safeguard, and neither has text through the herdr TUI: both can land in that new prompt.
- **A reported failure can still land.** herdr-push gives `hc` 15 seconds; `hc send` may hold text longer than that for a draft in the terminal. If a reply says it failed, look before you send it again.
