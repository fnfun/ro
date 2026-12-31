"""lark.py 的聊天部分：会话、消息、话题、搜索，以及按位置找到链接指向的那条。"""
import re
import shlex
import time

import larkapi as api
from larkapi import CHAT, HINT, MESSAGE, NO_MESSAGE, SITE, ask, asks, fit, indent, late, line, minute, moment, say, shorten, when
from rohandler import Failed, Incomplete, Refused, until, zone

BODY, FULL = 1200, 6000  # 一条消息最多显示多少字符：和别的消息一起列出时，单独读时
AROUND = 3  # 打开链接时，前后各带几条
PAGES = 4  # 搜索一次最多取几页，每页 50 条
MONTH, WEEK = 720, 168  # --hours 的上限，后一个用于在所有会话里搜索
TALK = HINT % "聊天"
DOCUMENT = re.compile(r"https://[\w.-]+\." + SITE + r"/(?:docx?|wiki|sheets|base|slides|mindnotes|file|minutes|drive)/[^\s)\]>\"'|\u3000-\u9fff\uff00-\uffef]+")
EVERYONE = re.compile(r"@(?:所有人|_all\b|all\b|everyone\b)", re.I)


def position(message, key="message_position"):
    """消息在会话或话题里的位置，没有就是 None。话题里的回复在会话里没有位置。"""
    try:
        return int(message.get(key))
    except (TypeError, ValueError):
        return None


def place(message):
    """消息在话题里的位置，首条是 -1。"""
    return position(message, "thread_message_position")


# 显示 ---------------------------------------------------------------------


def body(message, most, pad="    "):
    """正文，缩进后显示。"""
    text = "[已撤回]" if message.get("deleted") else api.clean(message.get("content")).strip() or "[%s，没有文字内容]" % line(message.get("msg_type") or "未知类型")
    return indent(shorten(text, most, "" if most == FULL else api.hint("，全文用 lark get " + line(message.get("message_id")))), pad)


def sender(message):
    s = message.get("sender") if isinstance(message.get("sender"), dict) else {}
    name = line(s.get("name") or s.get("id") or ("系统" if message.get("msg_type") == "system" else "未知发送人"))
    return name + ("（机器人）" if s.get("sender_type") == "app" else "")


def title(message):
    return "%s %s%s [%s]" % (line(message.get("create_time")) or "时间未知", sender(message), "（已编辑）" if message.get("updated") else "", line(message.get("message_id")))


def entry(message, most=BODY, where=False):
    out = [title(message)]
    if where:
        name = message.get("chat_name") or ("私聊" if message.get("chat_type") == "p2p" else "")
        out[0] += "  会话：%s %s" % (line(name), line(message.get("chat_id")))
    out.append(body(message, most))
    replies, topic = message.get("thread_replies") or [], line(message.get("thread_id"))
    if topic and message.get("thread_replies_error"):
        out.append("    话题 %s：回复没取到%s" % (topic, api.hint("，用 lark thread 再查")))
    elif topic and "thread_replies" not in message:
        out.append("    话题 " + topic + api.hint("，全部回复用 lark thread " + topic))
    elif topic:
        more = "，下面是其中最后 3 条" + api.hint("，全部用 lark thread " + topic) if len(replies) > 3 else ""
        out.append("    话题 %s：%d%s 条回复%s" % (topic, len(replies), "+" if message.get("thread_has_more") else "", more))
    elif message.get("reply_to"):
        out.append("    回复 " + line(message["reply_to"]))
    for r in replies[-3:]:
        out += ["    └ " + title(r), body(r, 300, " " * 8)]
    return "\n".join(out)


def chat_line(chat):
    kind = {"p2p": "私聊", "topic": "话题群", "group": "群聊", "default": "群聊"}.get(str(chat.get("chat_mode")).lower(), "会话")
    other = "  对方 " + line(chat["p2p_target_id"]) if chat.get("p2p_target_id") else ""
    return "%s %s %s%s%s" % (line(chat.get("chat_id")), kind, line(chat.get("name")) or "（没有名称）", "（外部）" if chat.get("external") else "", other)


# 查询 ---------------------------------------------------------------------


def listing(chat, *more):
    return "_messages", "--chat-id=" + chat, *more, "--page-size=50"


def before(chat, reply):
    """找话题首条的查询。话题里只列回复，首条要到会话里、第一条回复之前去找。"""
    return listing(chat, "--order=desc", "--end=" + moment(when(reply) + 59))


def of_topic(rows, topic):
    return next((m for m in rows if m.get("thread_id") == topic), None)


def whole(rows, room=18):
    """单独读的消息：全文、它回复的那条（话题里的带首条和前两条）、两边的文档链接。room 是还能查几次。"""
    have = {m.get("message_id"): m for m in rows}
    want = list(dict.fromkeys(m["reply_to"] for m in rows if re.fullmatch(MESSAGE, str(m.get("reply_to"))) and m["reply_to"] not in have))
    # 同一个话题的回复，接口只放在其中一条消息里
    topics = {m["thread_id"]: m["thread_replies"] for m in rows if m.get("thread_id") and m.get("thread_replies")}
    inside = {m["thread_id"]: m.get("chat_id") for m in rows if m.get("thread_id") and (place(m) or 0) >= 0}
    seek = [(t, c) for t, c in inside.items() if re.fullmatch(CHAT, str(c)) and t in topics][:room - 1]
    queries = [before(c, topics[t][0]) for t, c in seek] + ([("_get", ",".join(want[:50]))] if want else [])
    found = asks(*queries) if queries else []
    heads = {t: of_topic(data.get("messages") or [], t) for (t, _), (data, _) in zip(seek, found)}
    if want:
        # 机器人读的内容会显示在群里，被回复的那条来自别的会话就当没取到
        have.update({m.get("message_id"): m for m in found[-1][0].get("messages") or [] if not api.is_bot() or m.get("chat_id") == rows[0]["chat_id"]})
    out = []
    for m in rows:
        topic, above = m.get("thread_id"), []
        if topic in inside:
            spot = place(m)
            above = [("话题首条", heads.get(topic))]
            above += [("话题里它前面的", x) for x in topics.get(topic, []) if spot is not None and spot - 2 <= (place(x) or 0) < spot]
            m = {k: v for k, v in m.items() if k != "thread_replies"}
        elif m.get("reply_to"):
            above = [("回复的是", have.get(m["reply_to"]))]
        text = [entry({k: v for k, v in m.items() if k != "reply_to"}, FULL, True)]
        for label, x in above:
            if x:
                text += ["    %s：%s" % (label, title(x)), body(x, BODY, " " * 8)]
            else:
                text.append(say("    %s：没取到（已删除、对{reader}不可见或接口出错），不要猜它的内容" % label))
        links = list(dict.fromkeys(api.mask(u) for x in [m] + [x for _, x in above if x] for u in DOCUMENT.findall(api.plain(x.get("content")))))
        if links:
            text.append("    文档链接（要看内容用 ro lark open '<链接>'）：")
            text += ["        " + u[:500] for u in links[:10]] + (["        ……共 %d 个" % len(links)] if len(links) > 10 else [])
        out.append("\n".join(text))
    return out


class Query:
    """这次命令的写法，用来给出能直接用的下一页命令。"""

    def __init__(self, action, words, options):
        self.action, self.words, self.options = action, list(words), options

    def again(self, *extra):
        keep = []
        for k, v in self.options.items():
            if k in ("--page", "--hours", "--until") or k == "--limit" and v == "20":
                continue
            keep.append(k if v is True else "%s=%s" % (k, v))
        return "ro " + shlex.join(["lark", self.action, *self.words, *keep, *extra])

    def page(self, data, make, stamp=""):
        """这一页的结果，带上下一页的命令。翻页标记里有时间范围，所以翻页时窗口不会移动。make 收下最后一行，返回正文。"""
        if not data.get("has_more"):
            return make(""), ""
        if not re.fullmatch(r"[\w=+/.|:~-]+", str(data.get("page_token") or ""), re.A):
            raise Incomplete("接口说还有更多，但没给出能用的翻页标记", make(""))
        return make("[还有下一页] " + self.again("--page=%s%s" % (stamp, data["page_token"]))), ""

    def window(self, most):
        """(结束时刻, 往前几小时, 翻页标记)。"""
        o = self.options
        if "--page" in o:
            if "--hours" in o or "--until" in o:
                raise Refused("--page 已经带着时间范围，不要再写 --hours、--until")
            stop, hours, token = o["--page"].split("-", 2)
            stop, hours = int(stop), int(hours)
        else:
            stop, hours, token = until(o["--until"]) if "--until" in o else int(time.time()), int(o.get("--hours", 24)), ""
        if not 1 <= hours <= most:
            raise Refused("--hours 最多 %d%s；更早的时段用 --until 往前移" % (most, "" if most == MONTH else "（没写 --chat 时）"))
        return stop, hours, token


def between(stop, hours):
    return "--start=" + moment(stop - hours * 3600), "--end=" + moment(stop)


def shown(stop, hours):
    return "%s 至 %s（%s）" % (minute(stop - hours * 3600), minute(stop), zone())


def chats(options):
    query = Query("chats", (), options)
    token = ["--page-token=" + options["--page"]] if "--page" in options else []
    data, bad = ask("_chats", "--types=" + options.get("--type", "group,p2p"), "--page-size=" + options["--limit"], *token)
    if bad:
        raise Failed(bad)
    rows = [chat_line(c) for c in data.get("chats") or []]
    if not rows and not data.get("has_more"):
        return "", "没有会话"
    return query.page(data, lambda tail: fit("[会话] 按最近活跃排序，这一页 %d 个" % len(rows), rows, tail))


def find(words, options):
    name = " ".join(words).strip()
    if not 1 <= len(name) <= 50:
        raise Refused("要一个 50 字以内的名字")
    (found, bad), (people, bad2) = asks(("_find", "--query=" + name, "--page-size=" + options["--limit"]), ("_chats", "--types=p2p", "--page-size=100"))
    if bad and bad2:
        raise Failed(bad)
    rows = [chat_line(c) for c in found.get("chats") or []]
    rows += [chat_line(c) for c in people.get("chats") or [] if name.lower() in str(c.get("name") or "").lower()]
    lack, notes = [], []
    if bad:
        lack.append("群聊部分没查到：" + bad)
    elif found.get("has_more"):
        notes.append("匹配的群不止这些，把名字写得更完整")
    if bad2:
        lack.append("私聊部分没查到：" + bad2)
    elif people.get("has_more"):
        notes.append("私聊只比对了最近活跃的 100 个")
    head = "[会话] 名字含“%s”的有 %d 个" % (line(name), len(rows))
    text = fit(head, rows, "\n".join("[注意] " + x for x in notes)) if rows or lack else ""
    if lack:
        raise Incomplete("\n".join(lack), text)
    if not rows and notes:
        raise Incomplete("没找到名字含“%s”的会话，但没有查全：%s" % (line(name), "；".join(notes)))
    return text, "" if rows else "没有名字含“%s”的会话。换个写法，或用 lark chats 看最近活跃的" % line(name)


def get(ids):
    ids = list(dict.fromkeys(ids))
    if len(ids) > 20 or not all(re.fullmatch(MESSAGE, x) for x in ids):
        raise Refused("lark get 要 1-20 个消息 id（om_ 开头），或者只写一个链接")
    data, bad = ask("_get", ",".join(ids))
    if bad:
        raise Failed(bad)
    rows = data.get("messages") or []
    lost = [x for x in ids if x not in {m.get("message_id") for m in rows}]
    why = say("%s 没取到：已删除、对{who}不可见或 id 不对，不能说成没有这条消息" % "、".join(lost))
    if not rows:
        raise Failed(why)
    text = fit("%s\n[消息] 要 %d 条，取到 %d 条，时间为 %s" % (TALK, len(ids), len(rows), zone()), whole(rows))
    if lost:
        raise Incomplete(why, text)
    return text, ""


def thread(topic, options):
    newest = "--newest" in options
    token = ["--page-token=" + options["--page"]] if "--page" in options else []
    data, bad = ask("_thread", topic, "--order=" + ("desc" if newest else "asc"), "--page-size=" + options["--limit"], *token)
    if bad:
        raise Failed(bad)
    rows = data.get("messages") or []
    if not rows and not data.get("has_more"):
        return "", "接口正常返回，但这个话题没有内容"
    rows = rows[::-1] if newest else rows
    head = "%s\n[话题] %s，这一页 %d 条，%s，时间为 %s" % (TALK, line(data.get("thread_id")) or topic, len(rows), "最新的一页" if newest else "从最早的开始", zone())
    query = Query("thread", [topic], options)
    return query.page(data, lambda tail: fit(head, [entry(m) for m in rows], tail, newest))


def messages(chat, options):
    query, oldest = Query("messages", [chat], options), "--oldest" in options
    stop, hours, token = query.window(MONTH)
    who = ("--chat-id=" if chat.startswith("oc_") else "--user-id=") + chat
    data, bad = ask("_messages", who, "--order=" + ("asc" if oldest else "desc"), "--page-size=" + options["--limit"], *between(stop, hours), *(["--page-token=" + token] if token else []))
    if bad:
        raise Failed(bad)
    rows = data.get("messages") or []
    if not rows and not data.get("has_more"):
        return "", "%s，%s：接口正常返回，这段时间没有新消息；更早开始的话题里可能有新回复，不在此列" % (chat, shown(stop, hours))
    rows = rows if oldest else rows[::-1]
    head = "%s\n[会话] %s，%s，这一页 %d 条，%s" % (TALK, chat, shown(stop, hours), len(rows), "从最早的开始" if oldest else "最近的一页")
    return query.page(data, lambda tail: fit(head, [entry(m) for m in rows], tail, not oldest), "%d-%d-" % (stop, hours))


def matches(words, narrow, stop, hours):
    """时间范围里的全部匹配，从新到旧：(消息, 接口的回答, 实际查了几小时, 没查到的原因)。

    接口返回的顺序不按时间，只看第一页会漏掉最新的，所以一次取几页再排。太多时缩小时间范围，让最近的那一段是全的。
    """
    def fetch(span):
        data, bad = ask("_search", "--query=" + words, "--page-limit=%d" % PAGES, *narrow, *between(stop, span))
        if not bad and data.get("message_ids"):
            ids = " ".join(line(x) for x in data["message_ids"])[:1500]
            bad = "搜到 %d 条，但没取到正文，不能据此下结论。用 lark get 取：%s" % (len(data["message_ids"]), ids)
        return data, bad

    data, bad = fetch(hours)
    if bad:
        return [], {}, hours, bad
    span = hours
    while data.get("has_more") and span > 1 and not late(15):
        smaller, bad = fetch(max(1, span // 4))
        if bad or not smaller.get("messages"):
            break
        data, span = smaller, max(1, span // 4)
    rows = sorted(data.get("messages") or [], key=lambda m: (str(m.get("create_time")), position(m) or 0), reverse=True)
    return rows, data, span, ""


def search(words, options):
    words, mine = " ".join(words).strip(), "--at-me" in options
    if not words and not mine:
        raise Refused(say("lark search 要关键词；只看提到{who}的消息用 --at-me"))
    if len(words) > 100:
        raise Refused("lark search 要 100 字以内的关键词")
    query = Query("search", [words] if words else [], options)
    stop, hours, skip = query.window(MONTH if "--chat" in options else WEEK)
    skip, limit = int(skip or 0), int(options["--limit"])
    narrow = [flag + "=" + options[k] for k, flag in (("--chat", "--chat-id"), ("--from", "--sender"), ("--type", "--chat-type")) if k in options]
    rows, data, span, bad = matches(words, narrow + ["--is-at-me"] * mine, stop, hours)
    if bad:
        raise Failed(bad)
    lack = []
    if span < hours:
        rest = query.again("--hours=%d" % (hours - span), "--until=" + minute(stop - span * 3600 + 59))
        lack.append("%d 小时内结果太多，只查了最近 %d 小时。更早的：%s" % (hours, span, rest))
    if data.get("has_more"):
        lack.append("没有取全（超过 %d 条），接口不按时间返回，第一条可能不是最新一条。减小 --hours 或加 --chat 再查" % len(rows))
    what = "、".join([say("提到{who}的")] * mine + ["“%s”" % line(words)] * bool(words))
    head = "[搜索] %s，%s，%s" % (what, "会话 " + options["--chat"] if "--chat" in options else say("{who}能看到的所有会话"), shown(stop, span))
    notice = "\n[Lark 提示] " + line(data["notice"], 300) if data.get("notice") else ""
    if not rows:
        if lack:
            raise Incomplete("\n".join(lack), head + notice)
        return "", "%s：接口正常返回，没有匹配%s%s" % (head, "；放大 --hours 再查" if mine else "；换个词再试，不等于没人说过", notice)

    def tail(printed):
        left = len(rows) - skip - printed
        return "[还有下一页] 还剩 %d 条：%s" % (left, query.again("--page=%d-%d-%d" % (stop, span, skip + printed))) if left > 0 else ""

    head = "%s\n%s，按时间从新到旧，共 %d 条，这里从第 %d 条开始%s%s" % (TALK, head, len(rows), skip + 1, "，含 @所有人 的" if mine else "", notice)
    text = fit(head, [entry(m, BODY, True) for m in rows[skip:skip + limit]], tail)
    if lack:
        raise Incomplete("\n".join(lack), text)
    return text, ""


# 按位置找 -----------------------------------------------------------------


def group(chat):
    """会话的名字。机器人读到的会显示在群里，所以读消息前先查会话类型：只读群，私聊、查不到类型的都不读。"""
    data, bad = ask("_chat", chat)
    if bad:
        raise Failed(bad)
    if data.get("chat_mode") == "p2p":
        raise Failed(say("不能读：链接指向的是私聊，私聊内容不能带到群里，所以没有读。需要就由{who}在私聊里问{bot}。"))
    if data.get("chat_mode") not in ("group", "topic"):
        raise Failed(say(api.OUTSIDE) + NO_MESSAGE)
    return data.get("name")


def belongs(rows, chat):
    """话题里的消息是不是都在这个会话里。链接里会话和话题是分开写的，可能拿群的 id 配私聊里的话题。"""
    home = {m.get("chat_id") for m in rows}
    if None in home:
        home |= {m.get("chat_id") for m in ask("_get", str(rows[0].get("message_id")))[0].get("messages") or []}
    return home - {None} == {chat}


def at(chat, spot):
    """会话里某个位置的消息和它前后的，返回位置到消息的字典。

    接口只能按时间筛，但位置随时间增长，所以估一个时间，看它之前的 50 条，再修正。
    """
    pool = {}

    def look(*more):
        data, bad = ask(*listing(chat, *more))
        if bad:
            raise Failed(bad)
        got = {position(m): m for m in data.get("messages") or [] if (position(m) or 0) > 0}
        pool.update(got)
        return sorted(got)

    seen = look("--order=desc")
    if not seen:
        raise Failed(say("这个会话里{reader}看不到任何消息。") + NO_MESSAGE)
    top, high, low = seen[-1], seen[0], None
    if spot > top:
        raise Failed("链接指向的位置比会话里最新的消息还靠后，链接可能不对。" + NO_MESSAGE)
    dawn = 1451577600  # 2016 年初，那时还没有飞书
    pace = max(1, (when(pool[top]) - when(pool[high])) / max(1, top - high))  # 平均多少秒一条
    for tries in range(1, 15):
        if spot >= high or spot in pool or late(8):
            break
        newest = when(pool[high])
        if low is None:
            t = max(dawn, newest - max(600, (high - spot - 25) * pace * 1.2))
        elif newest - low[1] <= 60:
            look("--order=asc", "--start=" + moment(low[1]))
            break
        else:
            share = 0.5 if tries % 3 == 0 else min(0.98, max(0.02, (spot + 25 - low[0]) / max(1, high - low[0])))
            t = low[1] + (newest - low[1]) * share
        got = look("--order=desc", "--end=" + moment(int(t)))
        if not got or spot > got[-1]:
            if low is None and t <= dawn:
                break
            low = (got[-1] if got else 0, int(t))
        elif spot >= got[0]:
            break
        else:
            pace = max(1, (newest - when(pool[got[0]])) / max(1, high - got[0]))
            high = got[0]
    if spot not in pool:
        raise Failed(say("没找到链接指向的那条：已撤回、对{reader}不可见%s，或时间太久。" % ("（例如它进群之前发的）" if api.is_bot() else "")) + NO_MESSAGE)
    if spot > 1 and spot - 1 not in pool:
        look("--order=desc", "--end=" + moment(when(pool[spot]) + 59))
    if spot < top and spot + 1 not in pool:
        look("--order=asc", "--start=" + moment(when(pool[spot])))
    return pool


def in_topic(chat, topic, spot):
    """话题里某个位置的消息和它前后的，-1 是话题的首条。"""
    pages = max(0, spot) // 50 + 1
    if pages > 10:
        raise Failed("话题里的位置超过 500，太靠后。" + api.hint("用 ro lark thread %s --newest 看最近的回复。" % topic) + NO_MESSAGE)
    data, bad = ask("_thread", topic, "--order=asc", "--page-size=50", *(["--page-all", "--page-limit=%d" % pages] if pages > 1 else []))
    if bad:
        raise Failed(bad)
    rows = data.get("messages") or []
    if api.is_bot() and rows and not belongs(rows, chat):
        raise Failed("不能读：这个话题不属于链接里写的那个群，所以没有显示。" + NO_MESSAGE)
    pool = {place(m): dict(m, chat_id=chat, thread_id=topic) for m in rows if place(m) is not None}
    if spot == -1 and rows:
        root = of_topic(ask(*before(chat, rows[0]))[0].get("messages") or [], topic)
        if root:
            pool[-1] = root
    if spot not in pool:
        raise Failed(say("没找到链接指向的那条：已撤回、对{reader}不可见，或链接不对。" + api.hint("看整个话题用 ro lark thread %s。" % topic)) + NO_MESSAGE)
    if spot >= 0:
        pool[spot]["thread_replies"] = rows
    return pool


def beside(message, spot):
    """时间已知的一条消息和它前后的，返回 (位置到消息的字典, 没取全的原因)。"""
    chat, t = message["chat_id"], when(message)
    both = asks(listing(chat, "--order=desc", "--end=" + moment(t + 59)), listing(chat, "--order=asc", "--start=" + moment(t)))
    pool = {position(m): m for data, _ in both for m in data.get("messages") or [] if (position(m) or 0) > 0}
    pool[spot] = dict(message, **pool.get(spot, {}))
    return pool, next((bad for _, bad in both if bad), "")


# 提到主人的部分 -----------------------------------------------------------


def called(text, names, others):
    """消息里每次提到主人时，交代给他的那一段：从那一行开始，到提到别人为止。提到之后没有内容的，算在它前面的话上。"""
    owner = r"(?<![A-Za-z0-9.])@(?:%s)(?![A-Za-z0-9_])" % "|".join(re.escape(n) for n in names)
    groups = []  # 挨着的几个提到算一处：[开头, 结尾, 有没有主人]
    for x in re.finditer(owner + "|" + others, text):
        mine = bool(re.match(owner, x.group()))
        if groups and not re.search(r"[^\s、,，和&]", text[groups[-1][1]:x.start()]):
            groups[-1][1] = x.end()
            groups[-1][2] |= mine
        else:
            groups.append([x.start(), x.end(), mine])
    out = []
    for i, (start, stop, mine) in enumerate(groups):
        if not mine:
            continue
        floor, end, row = groups[i - 1][1] if i else 0, len(text), text.rfind("\n", 0, start) + 1
        if i + 1 < len(groups):
            end = groups[i + 1][0]
            if "\n" in text[stop:end]:
                end = max(stop, text.rfind("\n", 0, end) + 1)
        if re.search(r"\w", text[stop:end]):
            begin = row if row >= floor else start
        else:
            begin = max(row, floor) if i and re.search(r"\w", text[max(row, floor):start]) else floor
        out.append(text[begin:end].strip())
    return out


def for_owner(content, names, others, named):
    """说明消息里哪些是对主人说的。names 是消息里主人的名字，named 是有没有提到他（包括 @所有人）。"""
    tag, text = say("[提到{who}] "), api.clean(content)
    parts = called(text, names, others) if names else []
    if not parts:
        return tag + say("这条只有 @所有人，没有单独提到{who}" if named and EVERYONE.search(text) else "这条提到了{who}，但没定位到是正文哪一处" if named else "这条里没有提到{who}")

    def block(s):
        return indent(s if len(s) <= 800 else s[:800] + "……（这部分较长，其余看上面全文）", " " * 8)

    if len(parts) == 1:
        return tag + "只有 1 处，也就是最后一处：\n" + block(parts[0])
    each = ["    第 %d 处%s：\n%s" % (i, "（最后一处）" if i == len(parts) else "", block(s)) for i, s in enumerate(parts, 1)]
    return "\n".join([tag + "共 %d 处，按正文顺序，最后一处是第 %d 处：" % (len(parts), len(parts))] + each)


def show(message, pool, spot, note=""):
    """链接指向的那条排在最前，然后是它回复的、文档链接、提到主人的部分、前后几条。"""
    near = [pool[i] for i in sorted(pool) if i != spot and abs(i - spot) <= AROUND]
    parts = whole([message], room=2)
    if api.OWNER_ID:
        people = [x for x in message.get("mentions") or [] if isinstance(x, dict) and x.get("name")]
        names = list(dict.fromkeys(str(x["name"]) for x in people if x.get("id") == api.OWNER_ID))
        others = sorted({str(x["name"]) for x in people} - set(names), key=len, reverse=True)
        others = "|".join(["@" + re.escape(n) for n in others] + ["(?i:%s)" % EVERYONE.pattern])
        parts.append(for_owner(message.get("content"), names, others, bool(names or EVERYONE.search(str(message.get("content"))))))
    less = {"less": "每条群消息都有自己的链接，要看哪条就打开哪条的"} if api.is_bot() else {}
    if near:
        parts.append("[前后] 它前后最多各 %d 条，按时间顺序" % AROUND)
    return fit("%s\n[链接] 指向下面第一条，时间为 %s" % (TALK, zone()), parts + [entry(m) for m in near], note, **less)


def by_position(chat, topic, spot):
    """打开带会话和位置的链接。"""
    known = {"chat_id": chat}
    if api.is_bot():
        known["chat_name"] = group(chat)
    pool = in_topic(chat, topic, spot) if topic else at(chat, spot)
    return show(dict(pool[spot], **known), pool, spot, "[注意] 这条在话题里，只列了话题内的前后回复" if topic else ""), ""
