# Security

herdr-push presses keys and types text in your terminals from a Telegram chat. A flaw in it can let someone else do that, or send your screens where they should not go. Please report such a flaw privately.

## How to report

Open **Report a vulnerability** on the [Security tab](https://github.com/moldabekov/herdr-push/security/advisories/new) of this repository. Only the people who maintain the repository see the report. Please do not open a public issue or pull request for it.

Say what you did, what happened, and which version you ran (`herdr-push version`). A log helps. Take tokens, chat ids and what your screens show out of it first.

## What counts

- a key or a text that reaches another terminal, or another prompt, than the message showed
- a tap or a reply that is obeyed from someone the config does not allow, or on a machine that is not in `reply_machines`
- text typed into a shell, other than a command listed in `start`
- a screen, a token or a chat id that goes anywhere the documentation does not say it goes
- a way to make herdr-push run something it was not told to run

What [docs/telegram.md](docs/telegram.md#what-remains) lists under "What remains" is known, and not a vulnerability by itself: for example the moment between the check of a prompt and the key press. A way to make one of those matter more is.

## Versions

A fix goes into the newest release.
