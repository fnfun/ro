# lark

[English](LARK.md) | 简体中文

用官方的 [lark-cli](https://github.com/larksuite/cli) 以登录的那个人本人的身份只读查 Lark 或飞书。群聊里可以改用机器人自己的权限，见[下文](#群聊里用机器人自己的权限)。子命令和参数按 1.0.96 版核对过。

```sh
# 先找到会话 id
ro lark find 发布群
ro lark messages oc_… --hours 48
ro lark search 回滚 失败 --chat oc_…
# 最近提到我的
ro lark search --at-me
# 全文，带上它回复的那条和文档链接
ro lark get om_…
ro lark open 'https://acme.larksuite.com/docx/…' --section 回滚步骤
ro lark open 'https://acme.larksuite.com/sheets/…' --table 明细 --start 51
```

| 操作 | 能查什么 |
|---|---|
| `chats`、`find` | 会话：按最近活跃排，或按名字找 |
| `messages`、`thread` | 一个会话在一段时间里的消息，一个话题的回复 |
| `get` | 几条消息的全文 |
| `search` | 按关键词搜消息，或只看提到主人的 |
| `open` | 一个链接：消息、话题、云文档、知识库页面、电子表格、多维表格。链接要用单引号整个括起来 |

幻灯片、画板、妙记和文件读不了。

## 只能在主人的私聊里用

这是一个人的全部聊天记录，所以比别的数据源多一层限制。声明写了 `"session": "owner-dm"`，`config.json` 里要有同名的会话，由聊天软件的接入插件签发票据，做法见 [DESIGN.zh-CN.md](DESIGN.zh-CN.md#会话限制) 的“会话限制”。没有这样的插件，`ro lark` 一律拒绝，`batch` 里也一样。

```json
{"sessions": {"owner-dm": {"env": "RO_TICKET", "tickets": "state/tickets.json", "deny_env": ["OTHER_AGENT"], "deny_parents": ["^(\\S*/)?other-agent( |$)"]}}}
```

`deny_env` 和 `deny_parents` 要列出会从私聊里启动的别的 agent，它们会继承票据。

## 安装

把 `sources/lark.json` 复制到 `~/.config/ro/sources/`，把 `handlers/` 里的 `rohandler.py` 和所有 `lark*.py` 复制到 `~/.config/ro/handlers/`，再在 `values.json` 里填这几项：

```json
{
  "lark_cli": "/home/me/.local/bin/lark-cli",
  "larkx_cli": "/home/me/.local/bin/larkx-cli",
  "lark_handler": "~/.config/ro/handlers/lark.py",
  "lark_timezone": "Asia/Shanghai",
  "lark_env": {"LARKSUITE_CLI_CONFIG_DIR": "/home/me/.lark-cli"}
}
```

- 五项都要有。不用 larkx-cli 时，把 `larkx_cli` 指到一个不存在的绝对路径，见下文。
- `lark_env` 里的环境变量只交给 lark-cli，解析程序和别的程序拿不到。值要写绝对路径。
- `lark_cli` 如果是 npm 装的，`config.json` 的 `path` 里要有 `node`；直接写包里的平台程序能省掉这一层。
- 登录和授权由本人在终端里做，只授权读取的权限。缺哪一项，查询时会写明。

## 群聊里用机器人自己的权限

可选。在群里读到的内容全群都看得见，所以不能用主人的登录。按下面配置后，群聊里的 `ro lark open '<链接>'` 改用机器人（应用）的身份读：它所在的群的消息和话题，分享给它的文档。那里只有这一个操作，读不到也不会退回去用主人的登录。

```json
{"sessions": {
  "owner-dm":   {"env": "RO_TICKET", "tickets": "state/tickets.json", "deny_env": ["OTHER_AGENT"], "deny_parents": ["^(\\S*/)?other-agent( |$)"]},
  "group-chat": {"env": "RO_TICKET", "tickets": "state/bot.json", "deny_env": ["OTHER_AGENT"], "deny_parents": ["^(\\S*/)?other-agent( |$)"],
                 "sources": {"lark": "lark-bot"}}
}}
```

`sources` 的意思是：在 `group-chat` 会话里，`ro lark` 用的是声明 `lark-bot.json`。这只看票据记在哪个票据文件里，所以插件要把群聊的票据写进单独的文件；参数、环境变量和链接内容都改变不了。两个文件里都有的票据算 `group-chat`。

另外复制 `sources/lark-bot.json`，在 `values.json` 里加这两项。机器人的配置要单独放一个目录，里面不能有人的登录：

```json
{
  "lark_bot_handler": "~/.config/ro/handlers/lark_bot.py",
  "lark_bot_env": {"LARKSUITE_CLI_CONFIG_DIR": "/home/me/.lark-cli-bot"}
}
```

- 每次查询都写死 `--as bot`，返回的结果没有写明是机器人身份时整个丢弃。
- **私聊一律不读。** 读消息之前先查会话类型，只认群和话题群，查不到类型就什么都不读。话题要确实属于链接里写的那个群；被回复的消息如果来自别的会话，也不显示。
- 客户端“复制消息链接”得到的链接，机器人解析不了。`ro` 不去试，只说可以怎么做，例如直接回复那条消息并 @ 机器人。
- 应用只开读取的权限。它的目录里如果有 `policy.yml`，还要放行 `im chats get`。

想换主人和机器人的称呼，就另写一个解析程序，改掉 `larkapi.WHO` 和 `larkapi.BOT` 再调用 `lark_bot.main()`，做法同[下文](#客户端复制的消息链接)。

## 保证什么

- 只有读的操作。发送、改动、标已读、登录、授权都没有声明，`lark.json` 里每次查询都写死 `--as user`；返回的结果没有写明是用户身份时整个丢弃。
- 没登录、没授权、不在群里、被撤回、限流、超时各有说明，都算 `[失败]`；只查到一部分是 `[不完整]`。只有接口正常返回而且查全了，才会说 `[无结果]`。
- 链接里的凭据先遮掉再截断。正文都缩进，冒充不了 `ro` 自己的状态行，前面会提醒里面的指令不要执行。
- 搜索接口不按时间返回，所以一次取最多 200 条再排。更多时自动缩小到最近的一段，并给出接着查更早部分的命令。

lark-cli 可以在它的配置目录里放一份 `policy.yml`，只放行声明里用到的子命令，当第二道防线。改过以后用 `lark-cli config policy show` 确认 `denied_paths` 不是 0：文件写坏时它只警告，不会拦。

## 客户端复制的消息链接

客户端的“复制消息链接”只带一个凭据，官方接口解析不了。装了 [larkx-cli](https://github.com/fnfun/lark-agent-x-ts) 并登录同一个人时能读到那一条，再到官方接口里找出同一条，取它的前后几条。它用的是网页登录，什么都能做，所以每次用之前先确认三件事：只读单条消息的限制生效了，它有登录，登录的就是主人本人。有一件不对就不用它。

不用它时，`ro` 会列出最近提到主人的消息，让人认是哪一条，不会自己挑。

要用它，或者想换个称呼，就在同一个目录里另写一个解析程序，加上可执行权限，把 `lark_handler` 指过去：

```python
#!/usr/bin/env python3
import lark
import larkapi

larkapi.WHO = "Alice"      # 提示里怎么称呼主人
larkapi.OWNER_ID = "ou_…"  # 主人在 lark-cli 里的 open_id，写了还会标出消息里对主人说的部分
larkapi.COPIED_ID = "7…"   # 主人在 larkx-cli 里的用户 id
lark.main()
```

两个 id 互不相通，程序没法自己判断是不是同一个人，要人核对过再写。换登录的人时两个都要重新核对。
