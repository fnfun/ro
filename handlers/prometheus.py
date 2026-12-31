#!/usr/bin/env python3
"""查 Prometheus：把 PromQL 编码成网址参数，把结果排成几行。能查哪个服务、哪个接口由声明 prometheus.json 写死。"""
import json
import time
from datetime import datetime
from urllib.parse import quote

from rohandler import Failed, Incomplete, run, serve

MOST_POINTS = 1000


def clock(seconds):
    return datetime.fromtimestamp(float(seconds)).astimezone().isoformat(" ", "seconds")


def ask(action, server, expr, **times):
    params = "&".join(["query=" + quote(expr, safe="")] + ["%s=%d" % x for x in times.items()])
    text = run(action, server, params)
    try:
        reply = json.loads(text)
    except ValueError:
        raise Failed("返回的不是 Prometheus 的结果，地址不对或需要登录：" + text.strip()[:200])
    if reply.get("status") != "success":
        raise Failed("Prometheus 报错：%s" % (reply.get("error") or text[:200]))
    if reply.get("warnings"):  # 例如上游有一部分数据没取到
        raise Incomplete("Prometheus 提醒结果可能不全：" + "；".join(reply["warnings"]))
    return reply["data"]


def name(metric):
    labels = ", ".join('%s="%s"' % x for x in sorted(metric.items()) if x[0] != "__name__")
    return "%s{%s}" % (metric.get("__name__", ""), labels)


def query(server, expr, options):
    data = ask("_query", server, expr, **({"time": int(options["--time"])} if "--time" in options else {}))
    result = data["result"]
    if data["resultType"] in ("scalar", "string"):
        return "%s  %s" % (clock(result[0]), result[1])
    if data["resultType"] == "matrix":  # 表达式自带时间窗，如 up[5m]
        return series(result)
    return "\n".join(["共 %d 条序列" % len(result)] + ["%s  %s  %s" % (name(x["metric"]), *stamped(x)) for x in result]) if result else ""


def stamped(x):
    at, value = x["value"] if "value" in x else (x["histogram"][0], json.dumps(x["histogram"][1]))
    return value, clock(at)


def series(result):
    if not result:
        return ""
    head, points = ["共 %d 条序列" % len(result)], []
    for x in result:
        values = x.get("values") or []
        numbers = [float(v) for _, v in values if v not in ("NaN", "+Inf", "-Inf")]
        if numbers:
            head.append("%s  最小 %g  最大 %g  平均 %g  最后 %s" % (name(x["metric"]), min(numbers), max(numbers), sum(numbers) / len(numbers), values[-1][1]))
        else:
            head.append("%s  没有普通数值" % name(x["metric"]))
        points += ["", name(x["metric"])] + ["  %s  %s" % (clock(at), v) for at, v in values]
    return "\n".join(head + points)  # 概要在前，太长被截断时也看得到每条序列


def span(server, expr, options):
    end, seconds = int(options.get("--end") or time.time()), int(options["--minutes"]) * 60
    step = int(options.get("--step") or max(15, seconds // 60))
    if seconds // step > MOST_POINTS:
        raise Failed("点太多了：每条序列最多 %d 个，请把 --step 调到至少 %d" % (MOST_POINTS, seconds // MOST_POINTS + 1))
    return series(ask("_query_range", server, expr, start=end - seconds, end=end, step=step)["result"])


def handle(action, args, options):
    text = (query if action == "query" else span)(args["server"], args["expr"], options)
    return text, "" if text else "表达式有效，但没有匹配的序列。先核对指标名和标签"


serve(handle)
