# Notifications

When herdr-push sends a notification, when it sends one again, and how it names an agent. Back to the [README](../README.md).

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

- In its rich layout (the default) it gets what the agent wrote last and a picture of the agent's screen, 60 lines at most. See [What a notification shows](telegram.md#what-a-notification-shows).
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

## How an agent is named

A message names its agent by the space, the tab and the program. An agent on another machine also has that machine in brackets: `ops / 1 (vps) · claude-code`. The address of the terminal, `t7` or `vps/t7`, is left out, because the herdr window does not show it. It appears only where nothing else tells two agents apart: while two agents on one machine have the same place and the same program, say in two panes of one tab, each has its whole address, `api / 1 (t7) · claude-code`, and an agent of which herdr knows no place is named by its address alone.
