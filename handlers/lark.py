#!/usr/bin/env python3
"""以主人本人的身份只读查 Lark 或飞书。能请求什么由声明 lark.json 写死，读到的内容都只当线索。

larkapi.py 是查询和清理，larkchat.py 是聊天，larkcopy.py 是客户端复制的消息链接，larkdoc.py 是文档和表格。
lark_bot.py 是群聊里用机器人身份读的那一份，另有声明。
怎么称呼主人、他的 id 因人而异：另写一个解析程序，import larkapi 改掉那几项，再调用 lark.main()。
"""
import re
from urllib.parse import parse_qs, quote, unquote, urlparse

import larkapi as api
import larkchat
import larkcopy
import larkdoc
from larkapi import CHAT, SITE, TOPIC, hint, say
from rohandler import Failed, Refused, serve

COPIED = "/client/message/link/open"
ONLY_OWNER = """没有读到：这是在客户端里“复制消息链接”得到的链接，只有{who}的个人登录才能解析，群里不能用，所以这条消息没有读。不能说成消息为空。
可以这样做：
  消息就在本群：直接回复那条消息并 @{bot}，它会收到被回复的原文
  消息在别的群：把那条消息转发到本群，再回复它并 @{bot}，或者把文字贴过来
  或者由{who}在私聊里把链接发给{bot}"""


def open_link(link, options):
    """所有链接的入口，链接的种类决定怎么读。"""
    link = re.sub("[\u3000-\u9fff\uff00-\uffef].*", "", link)  # 复制时连着的中文
    if len(link) > 2000 or re.search(r"\s", link):
        raise Refused("要一个完整的 https 链接，用单引号整个括起来")
    try:
        p = urlparse(link)
        host, query = p.netloc.lower(), {k.lower().replace("_", ""): v for k, v in parse_qs(p.query).items()}
    except ValueError:
        raise Refused("链接格式不对")
    if not re.fullmatch(r"applink\." + SITE, host):
        return larkdoc.document(link, options)
    if options:
        raise Refused("消息链接不带选项")
    path = p.path.rstrip("/")
    if path == COPIED and api.is_bot():
        raise Failed(say(ONLY_OWNER))
    if path == COPIED:
        token = [unquote(x[6:]) for x in p.query.split("&") if x.startswith("token=")]
        if len(token) != 1 or not re.fullmatch(r"[A-Za-z0-9_+/-]{8,256}={0,2}", token[0]):
            raise Refused("消息链接里的凭据缺失或不完整。请对方重新复制，用单引号整个括起来")
        return larkcopy.copied("https://%s%s?token=%s" % (host, COPIED, quote(token[0], safe="")))

    def one(pattern, *names):
        """几个名字里只有一个值，而且写法对，才算数。"""
        found = {v for n in names for v in query.get(n, [])}
        return min(found) if len(found) == 1 and re.fullmatch(pattern, min(found)) else ""

    chat = one(CHAT, "openchatid", "chatid")
    if path == "/client/thread/open":
        topic, spot = one(TOPIC, "openthreadid", "threadid"), one(r"-1|[0-9]{1,6}", "threadposition")
        if chat and topic and spot:
            return larkchat.by_position(chat, topic, int(spot))
        raise Refused("话题链接里缺会话、话题或位置。链接要用单引号整个括起来" + (hint("；看整个话题用 lark thread " + topic) if topic else ""))
    if path != "/client/chat/open":
        raise Refused("这种 Lark 链接不是消息链接")
    spot = one(r"[0-9]{1,9}", "position")
    if chat and spot:
        return larkchat.by_position(chat, "", int(spot))
    if chat:
        raise Refused("链接里只有会话没有消息位置（漏了单引号时 & 后面会丢）。" + (hint("看这个会话用 lark messages " + chat) or "群里只能读单条消息的链接"))
    raise Refused("链接里没有可用的会话 id")


def handle(action, args, options):
    if action == "open":
        return open_link(args["link"], options)
    if action == "get":
        ids = args["ids"]
        return open_link(ids[0], {}) if len(ids) == 1 and "://" in ids[0] else larkchat.get(ids)
    if action == "chats":
        return larkchat.chats(options)
    if action == "find":
        return larkchat.find(args["name"], options)
    if action == "thread":
        return larkchat.thread(args["topic"], options)
    if action == "messages":
        return larkchat.messages(args["chat"], options)
    return larkchat.search(args.get("words", []), options)


def main():
    serve(handle, many=("ids", "name", "words"))


if __name__ == "__main__":
    main()
