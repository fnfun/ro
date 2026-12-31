"""解析程序的公共部分：按 docs/DESIGN.md 的协议和 ro 核心对话。只用标准库，Python 3.9 起可用。

解析程序自己不启动任何程序，要查什么都用 run() 请核心执行，核心按声明再检查一遍。
"""
import datetime
import json
import re
import sys
import time

_hide = str

# 终端控制序列、控制字符和双向排版字符。换行、制表符和 \x85 留着，由各处自己决定怎么换行。
CONTROL = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x84\x86-\x9f\u202a-\u202e\u2066-\u2069]")


class Stop(Exception):
    """查不下去了。文字是给 agent 看的原因，text 是已经查到的部分。"""

    def __init__(self, note, text=""):
        super().__init__(note)
        self.text = text


class Failed(Stop):
    """失败。"""


class Incomplete(Stop):
    """没有查完，不能当成没有。"""


class Refused(Stop):
    """参数写法不对，没有执行任何查询。"""


def _send(message):
    sys.stdout.write(json.dumps(message) + "\n")  # 默认全部转成 ASCII，不受语言环境影响
    sys.stdout.flush()


def _receive():
    return json.loads(sys.stdin.buffer.readline())


def _query(action, args):
    return {"action": action, "args": [str(a) for a in args]}


def ask(action, *args):
    """请核心执行声明里的一个操作，返回 (退出码, 标准输出, 标准错误)。到时间中止的退出码是负数。"""
    _send(dict(_query(action, args), type="run"))
    return _result(_receive())


def _result(result):
    if result["truncated"]:
        raise Incomplete("原始输出太长，只读到开头一部分。请缩小范围再查")
    return result["exit"], result["stdout"], result["stderr"]


def _output(code, out, err):
    if code != 0:
        # 先打码再截断，免得密钥只剩半截，认不出来
        said = _hide(err.strip() or out.strip())[-400:]
        raise Failed("退出码 %d：%s" % (code, said or "没有说明原因"))
    return out


def run(action, *args):
    """同 ask，只返回标准输出，执行失败就报错。"""
    return _output(*ask(action, *args))


def together(*queries, read=_output):
    """同时执行几次查询，每个写成 (操作, 参数…)。按顺序返回标准输出，没查成的那一个是 Stop 对象，不影响别的。

    read 换成别的函数，就能自己处理每次的 (退出码, 标准输出, 标准错误)。
    """
    _send({"type": "runs", "runs": [_query(q[0], q[1:]) for q in queries]})
    out = []
    for result in [_receive() for _ in queries]:
        try:
            out.append(read(*_result(result)))
        except Stop as problem:
            out.append(problem)
    return out


def clock(t, form="%m-%d %H:%M:%S"):
    return time.strftime(form, time.localtime(t))


def zone():
    name = time.strftime("%z")
    return "UTC" + name[:3] + ":" + name[3:]


def until(text):
    """--until 对应的时刻，按本机时区。只写钟点时，取最近一个已经过去的。"""
    now, text = datetime.datetime.now(), text.replace("T", " ")
    try:
        t = datetime.datetime.strptime(text if "-" in text else now.strftime("%Y-%m-%d ") + text, "%Y-%m-%d %H:%M")
    except ValueError:
        raise Refused("--until %s 不是一个时间" % text)
    if t > now and "-" not in text:
        t -= datetime.timedelta(days=1)
    if t > now:
        raise Refused("--until 在未来")
    return int(t.timestamp())


def serve(handle, hide=str, many=()):
    """handle(操作, 参数, 选项) 返回 (正文, 说明)，正文为空表示查完了但没有。

    hide 去掉不该显示的内容。many 里的参数和选项给出全部的值，别的只给一个。
    """
    global _hide
    _hide = hide
    call = _receive()
    args = {k: v if k in many else v[0] for k, v in call["args"].items()}
    options = {k: v if k in many else v[0] if v else True for k, v in call["options"].items()}
    try:
        text, note = handle(call["action"], args, options)
        status = "ok" if text else "empty"
    except Stop as e:
        status, text, note = type(e).__name__.lower(), e.text, str(e)
    except (ValueError, KeyError, TypeError, AttributeError, IndexError) as e:
        status, text, note = "failed", "", "返回的内容和预期的格式不一样（%s：%s）" % (type(e).__name__, e)
    _send({"type": "done", "status": status, "text": hide(text), "note": hide(note)})
