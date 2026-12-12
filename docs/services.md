# Services

The config of each service. Back to the [README](../README.md).

Several services can be on at once, and each can take its own events (`on = ["blocked"]`). Secrets can come from the environment: `token = "${TELEGRAM_BOT_TOKEN}"`.

## Telegram

1. Message [@BotFather](https://t.me/BotFather), send `/newbot`, and copy the token.
2. Send your new bot any message, then open `https://api.telegram.org/bot<token>/getUpdates` and copy `message.chat.id`.

```toml
[[notify]]
type = "telegram"
token = "${TELEGRAM_BOT_TOKEN}"
chat_id = "123456789"
reply = true                    # optional, see telegram.md
# reply_machines = ["local"]    # where a reply may act; this machine unless you list others
# allowed_users = ["123456789"] # needed when chat_id is a group
# layout = "plain"              # text and the screen as it is, see telegram.md
# layout = "topics"             # a topic for every terminal, see topics.md
# start = ["claude"]            # with topics: buttons that start an agent in a shell
```

What a notification shows and how you answer one is in [telegram.md](telegram.md). Topics are in [topics.md](topics.md).

## Discord

Go to channel settings → Integrations → Webhooks → New Webhook, then copy the URL.

```toml
[[notify]]
type = "discord"
url = "${DISCORD_WEBHOOK_URL}"
```

## Slack

Create an app with an [incoming webhook](https://api.slack.com/messaging/webhooks) for a channel.

```toml
[[notify]]
type = "slack"
url = "${SLACK_WEBHOOK_URL}"
```

## ntfy

Install the [ntfy app](https://ntfy.sh) and subscribe to a topic. On the public server anyone who knows the topic name can read it, so pick a long random one, or use your own server.

```toml
[[notify]]
type = "ntfy"
topic = "herdr-7f3c9a1e5b2d"
# server = "https://ntfy.example.com"
# token = "${NTFY_TOKEN}"
```

`blocked` and `error` are sent with high priority.

## Bark (iOS)

Install [Bark](https://github.com/Finb/Bark) and copy your device key.

```toml
[[notify]]
type = "bark"
device_key = "${BARK_DEVICE_KEY}"
# server = "https://api.day.app"
```

`blocked` and `error` are sent as time-sensitive.

## Webhook

herdr-push POSTs the event as JSON: `event`, `headline`, `detail`, `source`, `address`, `app`, `title`, `where`, `kind`, `msg`, `screen` and `time`. The `headline` names the agent as a message does, so the terminal's address is mostly not in it; take that from `address`. With `secret` set, the body is signed with HMAC-SHA256 in `X-Herdr-Push-Signature: sha256=<hex>`.

```toml
[[notify]]
type = "webhook"
url = "https://example.com/herdr"
secret = "${WEBHOOK_SECRET}"
headers = { Authorization = "Bearer ${HOOK_TOKEN}" }
```
