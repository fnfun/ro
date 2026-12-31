#!/usr/bin/env python3
"""按名字查 Go 的定义、引用、实现和调用关系。能请求 gopls 做什么由声明 gopls.json 写死。

gopls 只认行列号，所以先在源码里找到名字出现的每个位置，再逐个问它。一次调用里只开一个 gopls，查完就关。
"""
import fcntl
import glob
import json
import os
import pathlib
import re
import time
from urllib.parse import urlparse
from urllib.request import url2pathname

from rohandler import Failed, Incomplete, Refused, Stop, ask, run, serve
from workspace import verdict, workspace

MOST_DEFINITIONS = 20
SESSIONS = 2  # 一个 gopls 可能占 1 GB 以上内存，全机最多同时开这么多
SECONDS = 55  # 比声明里的限时早一点停，好说清楚原因
TOO_COMMON = "超过时限，没有查完。名字太常见时用 --file 选定义，或改用 ro git grep"
begun = time.monotonic()


def version(text):
    return tuple(int(x) for x in text.split("."))


def toolchain(repo):
    """选一个本机已有、满足 go.mod 的 Go 工具链，返回 (目录, go.mod 要求的版本)。不联网下载。"""
    try:
        with open(os.path.join(repo, "go.mod"), encoding="utf-8") as f:
            need = max(version(x) for x in re.findall(r"^(?:go |toolchain go)(\d+(?:\.\d+)*)", f.read(), re.M))
    except (OSError, ValueError):
        raise Refused("这个目录没有能读的 go.mod，请写 Go 模块的根目录")
    env = json.loads(run("_go"))
    found = {}
    for path in glob.glob(glob.escape(env["GOMODCACHE"]) + "/golang.org/toolchain@v0.0.1-go*") + [env["GOROOT"]]:
        try:
            with open(path + "/VERSION") as f:
                m = re.match(r"go(\d+(?:\.\d+)*)\s", f.readline())
        except OSError:
            continue
        if m and version(m.group(1)) >= need:
            found[version(m.group(1))] = path
    if not found:
        raise Failed("本机没有满足 go.mod（go %s）的 Go 工具链，不联网下载，所以用不了 gopls。改用 ro git grep" % ".".join(map(str, need)))
    return found[max(v for v in found if v[:2] == min(found)[:2])], need  # 次版本最接近的里面取最新


def session():
    """排队拿一个名额，进程结束时自动放掉。"""
    while True:
        for i in range(SESSIONS):
            slot = open("/tmp/ro-gopls-%d-%d.lock" % (os.getuid(), i), "a")
            try:
                fcntl.flock(slot, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return slot
            except OSError:
                slot.close()
        if time.monotonic() - begun > SECONDS - 5:
            raise Incomplete("一直在等别的 gopls 查询结束，超过时限，没有执行")
        time.sleep(0.2)


def packages(listing):
    """看 go list 的结果：依赖不全时查出来会漏，宁可不查。返回按系统或构建标签排除掉的文件。"""
    failure = str(listing) if isinstance(listing, Stop) else ""
    rows = [] if failure else [line.split("\t") for line in listing.splitlines()]
    missing = sorted({"%s（%s）" % (r[1], " ".join(r[2:])[:160]) for r in rows if r[0] == "ERR" and "build constraints exclude all Go files" not in r[2]})
    if failure or missing:
        more = "\n……共 %d 个" % len(missing) if len(missing) > 15 else ""
        raise Failed("依赖不全或模块加载不了，查出来会漏，所以没有执行。改用 ro git grep。\n" + "\n".join(missing[:15] or [failure]) + more)
    return {os.path.realpath(r[1]) for r in rows if r[0] == "IGN"}


def closed(line):
    """这一行开的括号是不是都在这一行里关上了。字符串和注释里的不算。"""
    code = re.sub(r'"(?:\\.|[^"\\])*"|`[^`]*`|\'(?:\\.|[^\'\\])+\'|/\*.*?\*/|//.*', "", line)
    return "`" not in code and sum(map(code.count, "([{")) == sum(map(code.count, ")]}"))


class Source:
    """工作区里的 Go 源码：找名字出现在哪里，并显示 gopls 指到的那一行。"""

    def __init__(self, repo):
        self.repo, self.cache = repo, {}

    def inside(self, path):
        return path.startswith(self.repo + "/")

    def lines(self, path):
        if path not in self.cache:
            real = os.path.realpath(path)
            if not self.inside(real):  # 软链接指到仓库外面的文件不读
                self.cache[path] = []
            else:
                with open(real, encoding="utf-8", errors="replace") as f:
                    self.cache[path] = f.read().split("\n")
        return self.cache[path]

    def find(self, names):
        """每个名字出现的位置：文件、行、列（LSP 按 UTF-16 数列）。"""
        found, word = {n: [] for n in names}, re.compile(r"(?<!\w)(?:%s)(?!\w)" % "|".join(names))
        for top, dirs, files in os.walk(self.repo):
            dirs[:] = [d for d in dirs if d[0] not in "._" and d not in ("vendor", "testdata", "node_modules") and not os.path.exists(os.path.join(top, d, "go.mod"))]
            for path in sorted(os.path.join(top, f) for f in files if f.endswith(".go")):
                for i, line in enumerate(self.lines(path)):
                    for m in word.finditer(line):
                        found[m.group()].append((path, i, len(line[:m.start()].encode("utf-16-le")) // 2))
        return found

    def text(self, place):
        lines = self.lines(place[0])
        return lines[place[1]] if place[1] < len(lines) else ""

    def called(self, place, name):
        """名字后面紧跟括号是调用，否则是当成值传来传去。"""
        return self.text(place).encode("utf-16-le")[place[2] * 2:].decode("utf-16-le", "replace")[len(name):].startswith("(")

    def show(self, place, scope=False):
        lines, where = self.lines(place[0]), ""
        for i in range(place[1], -1, -1) if scope and lines else ():
            m = re.match(r"func\s+(?:\([^)]*\)\s*)?(\w+)", lines[i])
            if m and i < place[1] and closed(lines[i]):  # 只有一行的函数，后面的行不在它里面
                break
            if m:
                where = "（在 %s 里）" % m.group(1)
                break
            if i < place[1] and lines[i].startswith("}"):
                break
        return "%s:%d%s %s" % (os.path.relpath(place[0], self.repo), place[1] + 1, where, self.text(place).strip()[:220])


class Gopls:
    def __init__(self, repo, chain):
        self.repo, self.chain = repo, chain

    def call(self, method, params):
        if time.monotonic() - begun > SECONDS:
            raise Incomplete(TOO_COMMON)
        code, out, err = ask("_gopls", self.repo, self.chain, method, json.dumps(params))
        if code < 0:
            raise Incomplete(TOO_COMMON) if "已中止" in err else Failed("gopls 意外退出：" + err[-600:])
        if err and code == 0:  # 项目加载有错时，查出来的不完整
            raise Failed("gopls 加载出错，结果不可信：" + err[:600])
        return json.loads(out or "null") if code == 0 else None

    def at(self, method, place, **more):
        where = {"textDocument": {"uri": pathlib.Path(place[0]).as_uri()}, "position": {"line": place[1], "character": place[2]}}
        return self.call(method, dict(where, **more)) or []


def place(x):
    span = x.get("range") or x.get("targetSelectionRange")
    return url2pathname(urlparse(x.get("uri") or x.get("targetUri")).path), span["start"]["line"], span["start"]["character"]


def item(x):
    return place({"uri": x["uri"], "range": x["selectionRange"]})


def calls(gopls, src, definition):
    items = gopls.at("textDocument/prepareCallHierarchy", definition)
    if not items:
        return ["  不是函数，没有调用层级；用 refs"]
    text = []
    for one in items:
        incoming = gopls.call("callHierarchy/incomingCalls", {"item": one}) or []
        outgoing = gopls.call("callHierarchy/outgoingCalls", {"item": one}) or []
        text += ["  被引用于 %s  %s" % (x["from"]["name"], src.show(place({"uri": x["from"]["uri"], "range": r}))) for x in incoming for r in x["fromRanges"]]
        local = [x["to"] for x in outgoing if src.inside(item(x["to"])[0])]
        text += ["  调用了 %s  %s" % (x["name"], src.show(item(x))) for x in local]
        if len(outgoing) > len(local):
            text.append("  另外调用了 %d 个标准库或依赖里的函数" % (len(outgoing) - len(local)))
    return text


def uses(gopls, src, action, name, definition, inside, tests):
    if action == "refs":
        got = gopls.at("textDocument/references", definition, context={"includeDeclaration": False})
    else:
        got = gopls.at("textDocument/implementation", definition)
    hits = sorted({place(x) for x in got} - ({definition} if action == "refs" else set()))
    shown = [h for h in hits if tests or not h[0].endswith("_test.go")]
    text = []
    for h in shown:
        kind = "实现" if action == "impl" else "定义" if h in inside else "调用" if src.called(h, name) else "非调用"
        text.append("  %s %s" % (kind, src.show(h, action == "refs") if src.inside(h[0]) else h[0]))
    if len(shown) < len(hits):
        text.append("  测试文件里还有 %d 处，加 --tests 显示" % (len(hits) - len(shown)))
    return text or ["  没有" + ("实现" if action == "impl" else "引用")]


def describe(gopls, src, action, name, found, excluded, options):
    if not found:
        return ["", "## %s：工作区的 Go 代码里没有这个名字" % name]
    definitions, unresolved = set(), []
    for spot in found:  # 每个出现的位置都问一遍，同名的函数、方法、接口方法和字段才不会漏
        got = [place(x) for x in gopls.at("textDocument/definition", spot)]
        definitions.update(got)
        if not got and not src.text(spot).lstrip().startswith("//"):
            unresolved.append(spot)
    inside = sorted(d for d in definitions if src.inside(d[0]))
    outside = sorted({d[0].split(gopls.chain + "/src/")[-1].split("/pkg/mod/")[-1] for d in definitions if d not in inside})
    chosen = [d for d in inside if options.get("--file", "") in os.path.relpath(d[0], src.repo)]
    text = ["", "## %s：%d 处定义" % (name, len(inside)) + ("，--file 选中 %d 处" % len(chosen) if "--file" in options else "")]
    for n, d in enumerate(chosen):
        text.append("定义 " + src.show(d))
        if action != "def" and n >= MOST_DEFINITIONS:
            text.append("  未查：定义太多，只查前 %d 处，用 --file 缩小" % MOST_DEFINITIONS)
        elif action == "calls":
            text += calls(gopls, src, d)
        elif action != "def":
            text += uses(gopls, src, action, name, d, inside, "--tests" in options)
    if outside:
        text.append("同名但定义在标准库或依赖里，未列引用：" + "、".join(outside[:5]) + ("等 %d 处" % len(outside) if len(outside) > 5 else ""))
    skipped = [p for p in unresolved if os.path.realpath(p[0]) in excluded]
    other = [p for p in unresolved if p not in skipped]
    if skipped:
        text += ["[注意] 以下 %d 处在按系统或构建标签排除的文件里，gopls 没有分析：" % len(skipped)] + ["  " + src.show(p, True) for p in skipped[:10]]
    if other:
        text += ["gopls 没有解析的文本出现 %d 处（多为字符串或行尾注释）：" % len(other)] + ["  " + src.show(p, True) for p in other[:5]]
    return text


def built_with(gopls, need):
    """gopls 自己用的 Go 太旧时，看不懂新语法。"""
    info = gopls.call("initialize", {}) or {}
    m = re.search(r'"GoVersion":\s*"go(\d+(?:\.\d+)*)', (info.get("serverInfo") or {}).get("version", ""))
    if m and version(m.group(1))[:2] < need[:2]:
        return ["[注意] gopls 由 go%s 构建，本仓库要求 go%s，用到新语法的地方可能漏" % (m.group(1), ".".join(map(str, need)))]
    return []


def handle(action, args, options):
    repo, names = args["repo"], list(dict.fromkeys(args["names"]))
    if len(names) > 5:
        raise Refused("一次最多查 5 个名字")
    chain, need = toolchain(repo)
    slot = session()
    (where, _, remote, _, problems), (listing,) = workspace(repo, ("_packages", repo, chain))
    text = ["[工作区] %s，%s" % (where, verdict(remote, problems))]
    try:
        excluded = packages(listing)
        src, gopls = Source(repo), Gopls(repo, chain)
        text += built_with(gopls, need)
        for name, found in src.find(names).items():
            text += describe(gopls, src, action, name, found, excluded, options)
    except Stop as problem:
        problem.text = "\n".join(text)
        raise
    finally:
        slot.close()
    return "\n".join(text), ""


serve(handle, many=("names",))
