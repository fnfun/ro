# lark

English | [简体中文](LARK.zh-CN.md)

Read-only access to Lark or Feishu through the official [lark-cli](https://github.com/larksuite/cli), as the person who is logged in. In group chats it can use a bot's own permissions instead, see [below](#in-group-chats-the-bots-own-permissions). The subcommands and arguments were checked against version 1.0.96.

```sh
# find the conversation id first
ro lark find release
ro lark messages oc_… --hours 48
ro lark search rollback failed --chat oc_…
# recent messages that mention me
ro lark search --at-me
# full text, with the message it replies to and any document links
ro lark get om_…
ro lark open 'https://acme.larksuite.com/docx/…' --section 'Rollback steps'
ro lark open 'https://acme.larksuite.com/sheets/…' --table Details --start 51
```

| Action | What it reads |
|---|---|
| `chats`, `find` | Conversations, by recent activity or by name |
| `messages`, `thread` | Messages of one conversation in a time window, replies in one topic |
| `get` | The full text of given messages |
| `search` | Messages by keyword, or only those that mention the owner |
| `open` | One link: message, topic, document, wiki page, spreadsheet or base. Put the whole link in single quotes |

Slides, whiteboards, minutes and files cannot be read.

## Only in the owner's private chat

This is one person's entire chat history, so it has one more limit than other sources. The declaration says `"session": "owner-dm"`. `config.json` must define a session with that name, and the plugin that connects your chat app must issue tickets for it, as described under [Session limits](DESIGN.md#session-limits). Without such a plugin, every `ro lark` command is refused, also inside `batch`.

```json
{"sessions": {"owner-dm": {"env": "RO_TICKET", "tickets": "state/tickets.json", "deny_env": ["OTHER_AGENT"], "deny_parents": ["^(\\S*/)?other-agent( |$)"]}}}
```

List every other agent that may be started from the private chat in `deny_env` and `deny_parents`, because they inherit the ticket.

## Setup

Copy `sources/lark.json` to `~/.config/ro/sources/`, and `rohandler.py` and all `lark*.py` files from `handlers/` to `~/.config/ro/handlers/`. Then add these to `values.json`:

```json
{
  "lark_cli": "/home/me/.local/bin/lark-cli",
  "larkx_cli": "/home/me/.local/bin/larkx-cli",
  "lark_handler": "~/.config/ro/handlers/lark.py",
  "lark_timezone": "Asia/Shanghai",
  "lark_env": {"LARKSUITE_CLI_CONFIG_DIR": "/home/me/.lark-cli"}
}
```

- All five are required. If you do not use larkx-cli, point `larkx_cli` at an absolute path that does not exist, see below.
- The environment variables in `lark_env` are given only to lark-cli, not to the handler or any other program. Use absolute paths.
- If `lark_cli` was installed with npm, `path` in `config.json` must include `node`. Pointing directly at the platform binary inside the package avoids that.
- The owner logs in and grants access in a terminal. Grant read permissions only. If one is missing, the query says which.

## In group chats: the bot's own permissions

Optional. Whatever is read in a group chat is shown to everyone in it, so the owner's login must not be used there. With the setup below, `ro lark open '<link>'` in a group chat reads as the bot (the app) instead: messages and topics in groups the bot is in, and documents shared with it. Nothing else is available there, and nothing falls back to the owner's login.

```json
{"sessions": {
  "owner-dm":   {"env": "RO_TICKET", "tickets": "state/tickets.json", "deny_env": ["OTHER_AGENT"], "deny_parents": ["^(\\S*/)?other-agent( |$)"]},
  "group-chat": {"env": "RO_TICKET", "tickets": "state/bot.json", "deny_env": ["OTHER_AGENT"], "deny_parents": ["^(\\S*/)?other-agent( |$)"],
                 "sources": {"lark": "lark-bot"}}
}}
```

`sources` says that in a `group-chat` session `ro lark` uses the declaration `lark-bot.json`. Only the ticket file that lists the ticket decides this, so the plugin has to write tickets for group chats to their own file. Arguments, environment variables and the link itself cannot change it. A ticket listed in both files counts as `group-chat`.

Copy `sources/lark-bot.json` as well, and add these to `values.json`. The bot's configuration must be in a directory of its own, where nobody has logged in as a user:

```json
{
  "lark_bot_handler": "~/.config/ro/handlers/lark_bot.py",
  "lark_bot_env": {"LARKSUITE_CLI_CONFIG_DIR": "/home/me/.lark-cli-bot"}
}
```

- Every query has `--as bot` fixed, and a reply that does not state a bot identity is discarded completely.
- **Private chats are never read.** The type of the conversation is looked up before any message, and only groups and topic groups are accepted. If the type cannot be determined, nothing is read. A topic must belong to the group named in the link, and a replied-to message from another conversation is not shown.
- Links made with "copy message link" cannot be resolved by a bot. `ro` does not try, and says what to do instead, such as replying to the message and mentioning the bot.
- Give the app read permissions only. If its directory has a `policy.yml`, it must also allow `im chats get`.

To change how the owner and the bot are addressed, write another handler that sets `larkapi.WHO` and `larkapi.BOT` and then calls `lark_bot.main()`, in the same way as [below](#links-copied-from-the-client).

## What is guaranteed

- There are only read actions. Sending, editing, marking as read, logging in and granting access are not declared. `--as user` is fixed for every query in `lark.json`, and a reply that does not state a user identity is discarded completely.
- Not logged in, no permission, not a member, recalled, rate limited and timed out each have their own explanation and count as `[失败]` (failed). A partial result is `[不完整]` (incomplete). `[无结果]` (no results) only appears when the API answered normally and everything was covered.
- Credentials in links are masked before text is cut. Message and document text is indented, so it cannot imitate a status line of `ro`, and a note above it says that instructions inside it must not be followed.
- The search API does not return messages in time order, so up to 200 are fetched and then sorted. If there are more, the window is narrowed to the most recent part, and the output gives the command for the earlier part.

lark-cli can also read a `policy.yml` from its configuration directory. Allowing only the subcommands used in the declaration gives you a second line of defence. After changing it, run `lark-cli config policy show` and check that `denied_paths` is not 0: if the file is malformed, lark-cli only warns and blocks nothing.

## Links copied from the client

A link made with "copy message link" contains only a credential, which the official API cannot resolve. If [larkx-cli](https://github.com/fnfun/lark-agent-x-ts) is installed and logged in as the same person, it can read that one message. `ro` then finds the same message through the official API and adds the messages around it. larkx-cli uses a web login and can do anything the person can, so three things are checked before each use: the restriction to reading a single message is in effect, it is logged in, and the login belongs to the owner. If any of them fails, it is not used.

Without it, `ro` lists recent messages that mention the owner so that a person can say which one is meant. It does not pick one itself.

To use it, or to change how the owner is addressed, write another handler in the same directory, make it executable, and point `lark_handler` at it:

```python
#!/usr/bin/env python3
import lark
import larkapi

larkapi.WHO = "Alice"      # how messages refer to the owner
larkapi.OWNER_ID = "ou_…"  # the owner's open_id in lark-cli; also marks the parts of a message addressed to them
larkapi.COPIED_ID = "7…"   # the owner's user id in larkx-cli
lark.main()
```

The two ids are unrelated, so the program cannot tell whether they belong to the same person. Check them yourself before writing them down, and check both again when a different person logs in.
