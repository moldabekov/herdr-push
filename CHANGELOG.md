# Changelog

## v0.2.0

The first release of this fork. It starts from [herdr-push v0.1.0](https://github.com/yatping/herdr-push/releases/tag/v0.1.0) by [@yatping](https://github.com/yatping).

### Replies from Telegram

- A key is pressed only from the newest message that showed what the agent asks, once, and only when the screen, read again at that moment, still shows the same choices. Otherwise you get the screen as it is now.
- A reply acts only on the machines in `reply_machines`: this machine unless you list others, or `"*"` for all. With `reply = true` a group chat needs `allowed_users`.
- A plain reply is not typed into a prompt with choices, where a `2` would pick the second choice. `/type` does that.
- A menu whose choices have no numbers, such as the question of Claude Code whether to trust a folder, has a button for each choice. A tap moves the cursor there one line at a time, and Enter goes down only when the screen shows the cursor on the tapped choice.
- Nothing is typed or pressed in a terminal where no agent runs.
- ✏️ Input under a message asks for your text and types it into the agent whole, as its next message. 📄 Read beside it sends the screen as it is now.
- A message says what became of its prompt: answered from here, with the choice you tapped; no longer asked; or not answered from here.

### Notifications

- A rich Telegram layout, for reading on a phone: what the agent wrote last, the command it wants to run or the change it wants to make, the question with its choices, and a picture of the screen. `layout = "plain"` gives text and the screen as it is.
- A finished turn is written into the agent's last message when nothing came after that message, and never over a newer prompt of the same agent.
- An agent is named by its space, its tab and its program. The address of its terminal is shown only where nothing else tells two agents apart.
- A notification is sent again when it never left the machine, and when Telegram's servers failed to take it. A prompt is sent until it arrives, for as long as its agent still asks it.
- The log says when a turn was written into a message and when Input was tapped.

### Topics

- `layout = "topics"`: a Telegram topic for every terminal of the herdr window, on this machine and on the others herdr reaches. A topic is renamed when its terminal changes and deleted when it ends. `herdr-push topics clear` undoes all of it.
- A topic is named tab first: `⚠️ 1 · api / claude-code @mbp`. Telegram cuts a long name in its list, and the tab is what tells the topics of one space apart.
- A notification arrives in the topic of its terminal, and is answered there.
- `/read` written into a topic shows the terminal of that topic, also a shell.
- `start = ["claude"]`: the topic of a terminal without an agent gets buttons that type one of the listed commands into its shell, after a fresh look shows that the shell sits at its prompt.

### Build and project

- The module is `github.com/moldabekov/herdr-push`, so `go install github.com/moldabekov/herdr-push@latest` installs this fork.
- Go 1.27.5 and the newest versions of the three dependencies.
- A Makefile: a stripped, static build that comes out the same anywhere; the checks that CI runs; builds for six platforms.
- A release has no Homebrew cask. Its archives hold `LICENSE`, `NOTICE`, `THIRD_PARTY_LICENSES`, the README and `docs/`.
- The README is an overview. The full rules are in `docs/`.
- `SECURITY.md`: flaws are reported privately, through the Security tab.

Each change, with its tests and what was run live: [the merged pull requests](https://github.com/moldabekov/herdr-push/pulls?q=is%3Apr+is%3Amerged).
