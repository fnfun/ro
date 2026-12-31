"""lark.py 的一部分：读客户端里“复制链接”得到的消息链接。

这种链接只有一个凭据，官方接口解析不了。larkx-cli（https://github.com/fnfun/lark-agent-x-ts）用网页登录能读到，
但它什么都能做，所以用之前先确认三件事：它只被放行读单条消息，它有登录，登录的就是主人本人。
读到以后再到官方接口里找出同一条，取它的前后几条。用不了或没读到时，列出最近提到主人的消息供人认。
"""
import json
import re
import time
from difflib import SequenceMatcher

import larkapi as api
from larkapi import ask, fit, line, moment, say
from larkchat import EVERYONE, FULL, TALK, beside, body, for_owner, in_topic, matches, place, position, show
from rohandler import Failed, Incomplete, Stop, clock, together, zone

RULED = "全局规则(LARKX_ALLOW / LARKX_DENY)里的 deny *"  # 它按我们给的规则拒绝时说的话
SEEK = """不要用浏览器、Lark 客户端或别的工具打开这个链接。按手里的线索找：
  更早提到{who}的：ro lark search --at-me --hours 72
  知道群名：ro lark find <群名>，再 ro lark messages <oc_ id> --hours 24
  知道关键词：ro lark search <关键词> --hours 24
  都没有：只问{who}是哪个群、大概什么时间"""
CHOOSE = """[下一步] 链接指向的可能是上面任意一条，也可能都不是。不能因为某条最新就当成是它。
  {who}的话里有群名、时间、发送人、内容等线索，并且只对得上一条：ro lark get <om_ id>
  只说了“最后提到我的”不算对得上：给的链接常常是另一条
  对不上唯一一条：列出最可能的 2-4 条（时间、群名、开头）问{who}是哪条，先不要挑一条去查
  都对不上："""


def raw(*queries):
    """同时运行几次，返回 (退出码, 标准输出, 标准错误)，没查成的退出码是 -1。"""
    return [(-1, "", "") if isinstance(r, Stop) else r for r in together(*queries, read=lambda *r: r)]


def check():
    """现在能不能用 larkx-cli，返回 (主人的名字, 不能用的原因)。三次都只查本机，不联网。"""
    if not (api.OWNER_ID and api.COPIED_ID):
        return "", "没有设置怎么核对 larkx-cli 的登录人，所以没有用它"
    # 账号自己存的权限规则会盖过我们给的。运行一条规则以外的命令，看它是不是被我们的规则拒绝，就知道现在是哪份生效
    (code, out, err), (code2, accounts, _), (code3, status, _) = raw(("_copied_rules",), ("_copied_account",), ("_whoami",))
    if code == 127:
        return "", "本机没有 larkx-cli"
    if code != 126 or out.strip() or not err.strip().endswith(RULED):
        return "", "larkx-cli 没有按“只许读单条消息”的限制运行（账号可能存了自己的权限规则），所以没有用它"
    user, saved, me, name = "", None, "", ""
    try:
        account = next(x for x in json.loads(accounts) if x["name"] == "default")
        user, saved = str(account["user_id"] or ""), account["has_credentials"]
    except (ValueError, KeyError, TypeError, StopIteration):
        pass
    try:
        person = json.loads(status)["identities"]["user"] if code3 == 0 else {}
        me, name = str(person["openId"]), str(person.get("userName") or "")
    except (ValueError, KeyError, TypeError):
        pass
    if saved is False:
        return "", say("larkx-cli 还没有登录，要由{who}本人扫码登录，不要自己登录")
    if not me:
        return "", "查不到官方登录的是谁，没法核对 larkx-cli 的登录人，所以没有用它"
    if code2 != 0 or (me, user) != (api.OWNER_ID, api.COPIED_ID):
        return "", say("larkx-cli 登录的人和官方登录的{who}对不上，所以没有用它")
    return name, ""


def read(link):
    """链接指向的消息，返回 (消息, 没读到的原因)。它的报错从不原样显示，里面可能带着链接。"""
    owner, why = check()
    if why:
        return None, why
    code, out, err = raw(("_copied", link))[0]
    if code < 0:
        return None, "网络太慢，larkx-cli 没有在限时内返回"
    try:
        rows = json.loads(out)
    except ValueError:
        rows = None
    if code == 0 and isinstance(rows, list) and len(rows) > 1:
        return None, "这个链接里有 %d 条消息，目前只许按链接读单条" % len(rows)
    if code == 0 and isinstance(rows, list) and len(rows) == 1 and isinstance(rows[0], dict) and isinstance(rows[0].get("create_time"), int):
        return dict(rows[0], owner=owner), ""
    for sign, why in (
        (r"找不到消息|\b40[04] Client Error", "找不到这条消息：链接不完整或已失效，消息已删除，或者{who}看不到"),
        (r"AuthExpired|登录态已失效|\b401 Client Error", "larkx-cli 登录已过期，要由{who}本人重新扫码登录，不要自己登录"),
        (r"\b403 Client Error", "没权限：Lark 不让{who}读这条消息"),
        (r"(?i)网络|timed? ?out|Unable to connect|\b(?:429|5\d\d) (?:Client|Server) Error", "网络失败：larkx-cli 连不上 Lark 服务器，或服务器出错"),
    ):
        if re.search(sign, err) or code == 0 and rows == []:
            return None, say(why)
    return None, "larkx-cli 的权限规则不许读消息" if code == 126 else "larkx-cli 出错（退出码 %d）" % code


def letters(text):
    """只留文字，用来比较：两边对链接、图片和标记的写法不一样。"""
    text = re.sub(r"(?<!!)\[([^\]\n]*)\]\([^)\n]*\)", r"\1", str(text or ""))
    text = re.sub(r"!\[[^\]\n]*\]\([^)\n]*\)|https?://[^\s)\]]+|\[[^\]\n]{1,12}\]|<[^<>\n]*>", "", text)
    return re.sub(r"[\W_]", "", text)[:600]


def official(x):
    """官方接口里的同一条，返回 (消息, 没对上的原因)。两边的 id 不通，靠同一秒、同一个位置、同样的正文来认。"""
    t, spot = x["create_time"], x.get("position")
    data, bad = ask("_search", "--query=", "--page-limit=1", "--start=" + moment(t), "--end=" + moment(t + 1))
    if bad:
        return None, "官方接口没查成：" + bad.split("\n")[0]
    text, name = letters(x.get("content")), str(x.get("from_name") or "")

    def same(m):
        if (m.get("chat_type") == "p2p") != (x.get("chat_type_name") == "P2P") or m.get("deleted"):
            return False
        if not isinstance(spot, int) or spot < 1 or spot not in (position(m), place(m)):
            return False
        if not text:
            return bool(name) and name == str((m.get("sender") or {}).get("name") or "")
        blocks = SequenceMatcher(None, text, letters(m.get("content")), autojunk=False).get_matching_blocks()
        return sum(b.size for b in blocks) >= 0.9 * len(text)

    rows = [m for m in data.get("messages") or [] if same(m)]
    if len(rows) == 1:
        return rows[0], ""
    return None, "官方接口里%s" % ("有不止一条对得上的" if rows else "没有时间、位置和正文都对得上的")


def copied(link):
    x, why = read(link)
    if not x:
        candidates("链接指向的那条消息没有读到。原因：%s。" % why)
    m, why = official(x)
    if not m:
        alone(x, why)
    spot, topic, bad = x["position"], m.get("thread_id"), ""
    try:
        if topic and position(m) != spot:
            pool = in_topic(m.get("chat_id"), topic, spot)
            m = dict(m, **pool[spot])
        else:
            pool, bad = beside(m, spot)
            m = pool[spot]
    except Failed as problem:
        pool, bad = {spot: m}, str(problem)
    text = show(m, pool, spot)
    if bad:
        raise Incomplete("它前后的消息没有取全：" + bad.split("\n")[0], text)
    return text, ""


def alone(x, why):
    """只读到这一条，官方接口里没有对上。"""
    kind = {"P2P": "私聊", "GROUP": "群聊", "TOPIC_GROUP": "话题群"}.get(x.get("chat_type_name"), "会话")
    head = "%s %s  会话：%s（名字未知）" % (clock(x["create_time"], "%Y-%m-%d %H:%M:%S"), line(x.get("from_name"), 60) or "未知发送人", kind)
    text = "    [已撤回]" if x.get("recalled") else body({"content": x.get("content"), "msg_type": x.get("msg_type_name")}, FULL)
    mine = for_owner(x.get("content"), [x["owner"]] if x["owner"] else [], r"(?<![A-Za-z0-9.])@[^\s@，。、：:,]+", x.get("at_me") is True)
    raise Incomplete(
        say("没有上下文，只读到这一条：%s，所以没有它回复的那条、前后消息、群名和官方消息 id。不要猜上下文，需要就问{who}是哪个群" % why),
        fit("%s\n[链接] 指向下面这条，时间为 %s" % (TALK, zone()), [head + "\n" + text, mine]))


def candidates(why):
    """没读到时，列出最近一天提到主人的消息：给出的链接多半是其中一条。"""
    rows, data, span, bad = matches("", ["--is-at-me"], int(time.time()), 24)
    if bad:
        raise Failed(say("%s\n想顺带列出最近提到{who}的消息，也没查到：%s\n%s" % (why, bad, SEEK)))

    def named(m):
        return {x.get("id") for x in m.get("mentions") or [] if isinstance(x, dict)}

    def everyone(m):
        return bool(EVERYONE.search(str(m.get("content"))))

    # 没有 @所有人 却出现在这里，就是因为提到了主人，所以这些消息共同提到的人就是主人
    direct = [named(m) for m in rows if not everyone(m) and named(m)]
    owner = set.intersection(*direct) if direct else set()
    mine = [m for m in rows if not everyone(m) or named(m) & owner]

    def brief(m):
        text = "[已撤回]" if m.get("deleted") else line(m.get("content"), 2000)
        names = sorted((re.escape("@" + str(x["name"])) for x in m.get("mentions") or [] if isinstance(x, dict) and x.get("name")), key=len, reverse=True)
        text = re.sub(r"^(?:(?:%s)\s*)+" % "|".join(names + [r"<at\b[^>]*>(?:[^<]*</at>)?"]), "", text)
        sender = m.get("sender") if isinstance(m.get("sender"), dict) else {}
        chat = line(m.get("chat_name"), 40) or ("私聊" if m.get("chat_type") == "p2p" else "会话名未知")
        text = text[:60] + "……" if len(text) > 60 else text or "（只有 @，没有别的文字）"
        return "%s  %s  %s：%s [%s]" % (line(m.get("create_time")) or "时间未知", chat, line(sender.get("name") or sender.get("id") or "未知发送人", 30), text, line(m.get("message_id")))

    head = say("[候选] 最近 %d 小时提到{who}的消息 %d 条，从新到旧，时间为 %s" % (span, len(mine), zone()))
    if len(rows) > len(mine):
        head += "；另有 %d 条只是 @所有人，没有列" % (len(rows) - len(mine))
    if data.get("has_more"):
        head += "\n[注意] 没有取全，这里可能缺几条"
    if not mine:
        raise Failed(say("%s\n%s\n%s" % (why, head, SEEK)))
    text = fit(TALK + "\n" + head, [brief(m) for m in mine], less="被截掉的更早部分用 ro lark search --at-me --until 往前查")
    raise Incomplete(say(why + "\n" + CHOOSE + "\n" + SEEK), text)
