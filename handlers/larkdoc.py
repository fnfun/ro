"""lark.py 的文档部分：云文档、知识库页面、电子表格、多维表格。"""
import html
import json
import re
import shlex
from urllib.parse import parse_qs, urlparse

import larkapi as api
from larkapi import CODES, HINT, NO_DOCUMENT, SITE, TOKEN, ask, asks, clean, fit, line, minute, say
from rohandler import Failed, Refused, zone

PART = 12000  # 云文档一页多少字符。接口取电子表格时的上限写在声明里，比这个小一点
KINDS = {"docx": "云文档", "sheet": "电子表格", "bitable": "多维表格"}
PATHS = {"docx": "docx", "wiki": "wiki", "sheets": "sheet", "base": "bitable", "bitable": "bitable"}
UNREAD = {
    "doc": "旧版文档", "docs": "旧版文档", "slides": "幻灯片", "mindnote": "思维笔记", "mindnotes": "思维笔记", "file": "云盘文件", "minutes": "妙记",
    "board": "画板", "whiteboard": "画板", "drive": "云盘文件或文件夹", "folder": "云盘文件夹", "share": "分享出来的表单或视图", "app": "应用页面",
}
OPTIONS = {"docx": ("--section", "--keyword", "--page"), "sheet": ("--table", "--start", "--rows")}
OPTIONS["bitable"] = OPTIONS["sheet"]


def unread(kind):
    raise Failed(say("读不了：这是%s，ro 只能读云文档、知识库页面、电子表格和多维表格。没有读到任何内容，不要用浏览器或别的工具打开；需要内容就请%s发文字版" % (kind, "对方" if api.is_bot() else "{who}")))


def document(link, options):
    """打开一个文档链接。"""
    p = urlparse(link)
    host, parts = p.netloc.lower(), [x for x in p.path.split("/") if x]
    if not re.fullmatch(r"(?:[a-z0-9-]+\.)+" + SITE, host):
        raise Refused("不是 Lark 或飞书的链接。ro 不读其他网页")
    if parts and parts[0] in UNREAD:
        unread(UNREAD[parts[0]])
    if len(parts) != 2 or parts[0] not in PATHS or not re.fullmatch(TOKEN, parts[1]):
        raise Refused("不认识这种 Lark 链接。能读：消息、话题、云文档、知识库页面、电子表格、多维表格")
    query = {k: v[0] for k, v in parse_qs(p.query).items() if k in ("sheet", "table", "view") and re.fullmatch(r"[A-Za-z0-9_-]{1,64}", v[0])}
    # 只留认识的部分，后面给出的命令都用它，不会带上原链接里的凭据
    link = "https://%s/%s/%s" % (host, parts[0], parts[1]) + ("?" + "&".join("%s=%s" % x for x in query.items()) if query else "")
    kind, token, known = PATHS[parts[0]], parts[1], None
    if kind == "wiki":
        node, bad = ask("_node", token)
        if bad:
            raise Failed(bad)
        kind, token = str(node.get("obj_type")), str(node.get("obj_token"))
        if kind not in KINDS:
            unread("知识库里的" + UNREAD.get(kind, "其他类型"))
        if not re.fullmatch(TOKEN, token):
            raise Failed("知识库没有给出这一页对应的文档。" + NO_DOCUMENT)
        known = {"title": node.get("title"), "latest_modify_time": node.get("obj_edit_time")}, ""
    for name in options:
        if name not in OPTIONS[kind]:
            raise Refused("%s不支持 %s，可用 %s" % (KINDS[kind], name, "、".join(OPTIONS[kind])))
    page = Page(kind, token, link, known, options)
    if kind == "docx":
        return page.docx(host, p.fragment if re.fullmatch(TOKEN, p.fragment) else "")
    return page.sheet(query) if kind == "sheet" else page.base(query)


class Page:
    def __init__(self, kind, token, link, known, options):
        self.kind, self.token, self.link, self.known, self.options = kind, token, link, known, options

    def fetch(self, *queries):
        """查内容，同时查标题和最后修改时间。返回 (标题行, 各次的结果)。取不到标题时内容照样能看，只写明原因。"""
        got = asks(*queries, *([] if self.known else [("_meta", self.kind, self.token)]))
        meta, bad = self.known or got.pop()
        if not self.known:
            if meta.get("metas"):
                meta = meta["metas"][0]
            else:
                bad = bad or next((say(CODES.get(x.get("code"), "")) for x in meta.get("failed_list") or []), "") or "接口没有给出"
                meta = {}
        changed = str(meta.get("latest_modify_time") or "")
        if re.fullmatch(r"[0-9]{9,11}", changed):
            changed = "%s（%s）" % (minute(int(changed)), zone())
        else:
            changed = "没取到" + ("，" + bad.replace(NO_DOCUMENT, "") if bad else "")
        return "[%s] %s\n最后更新：%s" % (KINDS[self.kind], line(meta.get("title")) or "（没有取到标题）", changed), got

    def again(self, *options):
        return "ro " + shlex.join(["lark", "open", self.link, *options])

    # 云文档 ---------------------------------------------------------------

    def docx(self, host, anchor):
        o = self.options
        section, keyword, page = o.get("--section"), o.get("--keyword"), int(o.get("--page", 1))
        if section and keyword:
            raise Refused("--section 和 --keyword 只能用一个")
        if section:
            return self.section(" ".join(section.split()), host, page)
        if keyword:
            query, what, keep = ("_doc_keyword", self.token, "--keyword=" + keyword), "含“%s”的部分，带前后各一段" % line(keyword), ["--keyword=" + keyword]
        elif anchor:
            query, what, keep = ("_doc_part", self.token, "range" if anchor.startswith("share-") else "section", anchor), "链接指向的部分，看全文去掉链接里 # 后面的内容", []
            self.link += "#" + anchor
        else:
            query, what, keep = ("_doc", self.token), "全文", []
        plan = [("_outline", self.token)] if not (keyword or anchor or page > 1) else []
        title, (content, *rest) = self.fetch(query, *plan)
        if content[1]:
            raise Failed(content[1] + ("\n  链接里 # 后面的位置可能已经不在了，去掉它再查一次可以看全文" if anchor and not keyword else ""))
        outline = []
        if rest:
            rows, bad = headings(rest[0])
            if rows:
                outline = ["[目录] 只看一节加 --section=<标题或方括号里的 id>"] + listed(rows)
            else:
                outline = ["[目录] " + ("没取到：" + bad.replace(NO_DOCUMENT, "") if bad else "没有标题")]
        return self.pages(title, outline, content[0], host, what, keep, page)

    def section(self, want, host, page):
        title, (plan,) = self.fetch(("_outline", self.token))
        rows, bad = headings(plan)
        if bad:
            raise Failed(bad)
        hit = [r for r in rows if r[1] == want] or [r for r in rows if r[2].lower() == want.lower()] or [r for r in rows if want.lower() in r[2].lower()]
        if len(hit) != 1:
            why = "有 %d 个章节都叫" % len(hit) if hit else "目录里没有章节"
            raise Failed("%s“%s”，用方括号里的 id 再查一次：\n%s" % (why, line(want), "\n".join(listed(hit or rows, 1500)) or "  （这份文档没有标题，改用 --keyword 或不带选项）"))
        data, bad = ask("_doc_part", self.token, "section", hit[0][1])
        if bad:
            raise Failed(bad)
        return self.pages(title, [], data, host, "章节“%s”" % hit[0][2], ["--section=" + hit[0][1]], page)

    def pages(self, title, outline, data, host, what, keep, page):
        text = markdown(data, host)
        if text is None:
            raise Failed("返回里没有正文字段。" + NO_DOCUMENT)
        if not text.strip():
            if "--keyword" in self.options:
                return "", "%s\n%s：接口正常返回，没有匹配；换个词，或不带 --keyword 看全文" % (title, what)
            return "\n".join([title, *outline, "[正文] %s：接口正常返回，但没有文字，可能只有图片或内嵌组件" % what]), ""
        parts, size = [[]], 0
        for row in text.split("\n"):
            for x in [row[i:i + 1500] for i in range(0, len(row), 1500)] or [""]:
                if size + len(x) + 3 > PART and parts[-1]:
                    parts.append([])
                    size = 0
                parts[-1].append("  " + x)
                size += len(x) + 3
        if page > len(parts):
            raise Failed("--page 超出范围：这部分一共 %d 页" % len(parts))
        out = [title, HINT % "文档", *outline]
        out.append("[正文] %s，共 %d 字符%s，每行缩进两格" % (what, len(text), "，第 %d/%d 页" % (page, len(parts)) if len(parts) > 1 else ""))
        out += parts[page - 1]
        if page < len(parts):
            out.append("[已截断] 后面还有 %d 页没显示。下一页：%s\n只要一部分就加 --section 或 --keyword" % (len(parts) - page, self.again(*keep, "--page=%d" % (page + 1))))
        return "\n".join(out), ""

    # 表格 -----------------------------------------------------------------

    def sheet(self, query):
        title, ((data, bad),) = self.fetch(("_workbook", self.token))
        if bad:
            raise Failed(bad)
        sheets = {str(x.get("sheet_id")): x for x in data.get("sheets") or [] if isinstance(x, dict)}

        def grid(i):
            return sheets[i].get("resource_type") in (None, "", "sheet")

        def hidden(i):
            return bool(sheets[i].get("hidden") or sheets[i].get("is_hidden"))

        def label(i, name):
            x = sheets[i]
            return "  %s [%s] %s 行 × %s 列%s%s" % (name, line(i), line(x.get("row_count", "?")), line(x.get("column_count", "?")), "，隐藏" if hidden(i) else "", "" if grid(i) else "，不是普通表格，读不了")

        names = [(i, line(x.get("title") or x.get("sheet_name"), 80)) for i, x in sheets.items()]
        labels = short([label(*n) for n in names])
        chosen = names if "--table" in self.options or "sheet" in query else sorted((n for n in names if grid(n[0])), key=lambda n: hidden(n[0]))
        sheet, name = pick(chosen, self.options.get("--table"), query.get("sheet"), "子表", labels)
        if not grid(sheet) or not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_-]{0,63}", sheet):
            raise Failed("子表“%s”不是普通表格（内嵌的多维表格或别的类型），读不了。" % name + NO_DOCUMENT)
        first, count = int(self.options.get("--start", 1)), int(self.options.get("--rows", 50))
        size = sheets[sheet].get("row_count") if isinstance(sheets[sheet].get("row_count"), int) else None
        if size is not None and first > size:
            raise Failed("--start 超出范围：子表“%s”只有 %d 行" % (name, size))
        last = min(first + count - 1, size or 10 ** 9)
        data, bad = ask("_rows", self.token, sheet, first, last)
        if bad:
            raise Failed(bad)
        if not isinstance(data.get("annotated_csv"), str):
            raise Failed("返回里没有表格内容。" + NO_DOCUMENT)
        text = clean(data["annotated_csv"])
        rows = [x for x in text.split("\n") if x.strip() and not re.fullmatch(r"\[row=\d+\][ ,]*", x)]
        if data.get("has_more"):  # 接口按字符数截断过
            last = max([first] + [int(x) for x in re.findall(r"(?m)^\[row=(\d+)\]", text)])
        out = [title, HINT % "表格", "[子表] 共 %d 个" % len(names), *labels]
        out.append("[内容] 子表“%s”，只取了第 %d-%d 行%s，空行不列，每行缩进两格" % (name, first, last, "（这个子表共 %d 行，含空行）" % size if size else ""))
        if data.get("warning_message"):
            out.append("[Lark 提示] " + line(data["warning_message"], 300))
        room, kept = api.LIMIT - 900 - sum(len(x) + 1 for x in out), []
        for x in rows:
            room -= len(x) + 3
            if room < 0:
                break
            kept.append("  " + x)
        if len(kept) < len(rows):
            # 一行可能占好几行文字，只留整行：退到第一个没放下的行的开头
            while kept and not rows[len(kept)].startswith("[row="):
                kept.pop()
            last = max(first, int(re.match(r"\[row=(\d+)\]", rows[len(kept)]).group(1)) - 1) if kept else first
            out.append("[已截断] 字数到上限，只显示到第 %d 行" % last if kept else "[已截断] 第 %d 行太长，没有显示" % first)
        out += kept or ([] if rows else ["  （接口正常返回，这些行是空的）"])
        if last < (size or 0) or size is None and data.get("has_more"):
            out.append("[还有更多行] " + self.again("--table=" + sheet, "--start=%d" % (last + 1), "--rows=%d" % count))
        return "\n".join(out), ""

    def base(self, query):
        title, ((data, bad),) = self.fetch(("_tables", self.token))
        if bad:
            raise Failed(bad)
        names = [(str(x.get("id") or x.get("table_id")), line(x.get("name"), 80)) for x in data.get("tables") or [] if isinstance(x, dict)]
        labels, total = short(["  %s [%s]" % (name, line(i)) for i, name in names]), data.get("total") or len(names)
        table, name = pick(names, self.options.get("--table"), query.get("table"), "数据表", labels)
        if not re.fullmatch(r"\w{4,64}", table, re.A):
            raise Failed("数据表 id 不对。" + NO_DOCUMENT)
        first, count = int(self.options.get("--start", 1)), int(self.options.get("--rows", 20))
        view = query["view"] if table == query.get("table") and re.fullmatch(r"vew\w{4,40}", query.get("view", ""), re.A) else ""
        data, bad = ask("_records", self.token, table, *(["--view-id=" + view] if view else []), "--limit=%d" % count, "--offset=%d" % (first - 1))
        if bad:
            raise Failed(bad)
        fields, rows = data.get("fields"), data.get("data")
        if not isinstance(fields, list) or not isinstance(rows, list):
            raise Failed("返回里没有记录内容。" + NO_DOCUMENT)
        entries = []
        for n, row in enumerate(rows, first):
            cells = [(line(f, 80), cell(v)) for f, v in zip(fields, row if isinstance(row, list) else [])]
            entries.append("\n".join(["[第 %d 条]" % n] + ["  %s：%s" % (f, v.replace("\n", "\n      ")) for f, v in cells if v]))
        if rows:
            what = "只取了第 %d-%d 条，后面%s" % (first, first + len(rows) - 1, "还有" if data.get("has_more") else "没有了")
        else:
            what = "接口正常返回，" + ("这个表没有记录" if first == 1 else "第 %d 条之后没有记录" % first)
        out = [title, HINT % "表格", "[数据表] 共 %s 个" % line(total), *labels]
        out.append("[内容] 数据表“%s”，%s%s，空字段不列" % (name, what, "，按链接里的视图筛选和排序" if view else ""))
        if data.get("ignored_fields"):
            out.append("[注意] 有 %d 个字段接口没给出内容" % len(data["ignored_fields"]))

        def tail(printed):
            if not data.get("has_more") and printed >= len(rows):
                return ""
            return "[还有更多条] " + self.again("--table=" + table, "--start=%d" % (first + max(1, printed)), "--rows=%d" % count)

        return fit("\n".join(out), entries, tail, less="减小 --rows，或用下面的命令接着看"), ""


def headings(plan):
    """目录里的标题，返回 ([(级别, id, 文字)], 没取到的原因)。"""
    data, bad = plan
    text = str((data.get("document") or {}).get("content") or "")
    rows = [(int(n), i, line(html.unescape(re.sub(r"<[^>]+>", "", t)))) for n, i, t in re.findall(r'(?is)<h([1-9])\b[^>]*?\bid="([^"]+)"[^>]*>(.*?)</h\1>', text) if re.fullmatch(TOKEN, i)]
    if not bad and not rows and re.search(r"<h[1-9]", text):
        bad = "目录的格式不认识。" + NO_DOCUMENT
    return rows, bad


def listed(rows, room=2600):
    """目录，标题太多时只列得下的那些。"""
    out = ["  %s%s [%s]" % ("  " * (n - 1), t[:80] or "（空标题）", i) for n, i, t in rows]
    most = max(1, min(60, room // max(map(len, out), default=1)))
    return out[:most] + (["  ……共 %d 个标题，只列前 %d 个" % (len(rows), most)] if len(rows) > most else [])


def short(labels):
    return labels[:40] + (["  ……只列前 40 个，共 %d 个" % len(labels)] if len(labels) > 40 else [])


def markdown(data, host):
    """云文档的正文。图片和附件换成简短的标记，不带下载地址；内嵌的表格换成读它的命令。代码块原样留着。"""
    text = (data.get("document") or {}).get("content") if isinstance(data.get("document"), dict) else None
    if not isinstance(text, str):
        return None

    def mark(m):
        tag, at = m.group(1).lower(), dict(re.findall(r'([\w-]+)="([^"]*)"', m.group(2)))
        if tag in ("sheet", "bitable") and re.fullmatch(TOKEN, at.get("token", "")):
            path, key = ("sheets", "sheet") if tag == "sheet" else ("base", "table")
            part = at.get(key + "-id", "")
            part = "?%s=%s" % (key, part) if re.fullmatch(r"[A-Za-z0-9_-]{1,64}", part) else ""
            return "[内嵌%s，读它用 ro lark open 'https://%s/%s/%s%s']" % (KINDS[tag], host, path, at["token"], part)
        name = line(html.unescape(at.get("name") or at.get("caption") or ""), 80)
        kind = {"img": "图片", "source": "附件", "whiteboard": "画板", "sheet": "内嵌电子表格", "bitable": "内嵌多维表格"}[tag]
        return "[%s%s，读不了]" % (kind, " " + name if name else "")

    def tidy(s):
        s = re.sub(r"</?fragment\b[^>]*>|(?is:<colgroup\b.*?</colgroup>)", "", s)
        s = re.sub(r"(?is)<(img|source|whiteboard|sheet|bitable)\b([^>]*?)(?:/>|>(?:.*?</\1>)?)", mark, s)
        s = re.sub(r"<(t[dh])\b([^>]*)>", lambda m: "<%s%s>" % (m.group(1), "".join(re.findall(r' (?:row|col)span="\d+"', m.group(2)))), s)
        s = re.sub(r"</tr>(?!\n)", "</tr>\n", s)
        return re.sub(r"!\[([^\]\n]*)\]\([^)\s]*\)", lambda m: "[图片%s，读不了]" % (" " + m.group(1) if m.group(1) else ""), s)

    blocks = re.split(r"(?ms)(^[ \t]*```.*?^[ \t]*```)", text)
    return clean("".join(x if i % 2 else tidy(x) for i, x in enumerate(blocks))).strip("\n")


def pick(rows, want, linked, what, labels):
    """要读的那个表：先看命令里写的，再看链接里的，都没有就用第一个。rows 是 [(id, 名字)]。"""
    if want:
        hit = [r for r in rows if r[0] == want] or [r for r in rows if r[1] == want] or [r for r in rows if want.lower() in r[1].lower()]
        why = "有 %d 个%s对得上" % (len(hit), what) if hit else "没有对得上的" + what
    elif linked:
        hit, why = [r for r in rows if r[0] == linked], "链接指向的不是能读的%s，可能是仪表盘、表单，或已删除" % what
    else:
        hit, why = rows[:1], "里面没有能读的" + what
    if len(hit) == 1:
        return hit[0]
    raise Failed("%s。没有读内容，用 --table=<名字或 id> 选一个：\n%s" % (why, "\n".join(labels) or "  （没有）"))


def cell(v):
    """记录里一个字段的值，写成简短的文字。"""
    if isinstance(v, list):
        text = "、".join(cell(x) for x in v)
    elif isinstance(v, dict):
        text = next((str(v[k]) for k in ("name", "text", "title", "link", "url") if v.get(k)), "") or json.dumps(v, ensure_ascii=False)
    else:
        text = {None: "", True: "是", False: "否"}[v] if v is None or isinstance(v, bool) else str(v)
    return api.shorten(clean(text).strip(), 600)
