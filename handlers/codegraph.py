#!/usr/bin/env python3
"""查 codegraph 的索引，并在第一行说明索引对应哪个提交。能查什么由声明 codegraph.json 写死。"""
import json
import os
import re
import sqlite3

from rohandler import Refused, Stop, serve
from workspace import verdict, workspace


def indexed(repo):
    """索引是照哪个提交建的、当时有没有未提交的改动、建完没有。只读，不碰索引文件。"""
    path = os.path.join(repo, ".codegraph", "codegraph.db")
    pending = os.path.exists(path + "-wal") and os.path.getsize(path + "-wal")
    db = sqlite3.connect("file:%s?mode=ro%s" % (path.replace("%", "%25").replace("?", "%3f").replace("#", "%23"), "" if pending else "&immutable=1"), uri=True, timeout=2)
    try:
        got = dict(db.execute("select key, value from project_metadata where key in ('indexed_at_commit', 'indexed_dirty_paths', 'index_state')"))
    finally:
        db.close()
    return got.get("indexed_at_commit") or "", len(json.loads(got.get("indexed_dirty_paths") or "{}").get("paths", [])), got.get("index_state")


def index_note(repo, state):
    where, head, remote, tip, problems = state
    try:
        commit, dirty, finished = indexed(repo)
    except (sqlite3.Error, ValueError, AttributeError):
        commit, dirty, finished = "", 0, "complete"
    own = []
    if not re.fullmatch("[0-9a-f]{40,64}", commit):
        own.append("索引 commit 未知")
    elif head != commit:
        own.append("工作区已经是 %s，和索引不一致" % (head[:12] or "未知"))
    if dirty:
        own.append("建索引时有 %d 个文件未提交" % dirty)
    if finished != "complete":
        own.append("索引没有建完")
    return "[索引] %s，commit %s，%s" % (where.split("，")[0], commit[:12] or "未知", verdict(remote, own + problems))


def handle(action, args, options):
    repo, words = args["repo"], args["words"]
    # 目录里没有索引时，codegraph 会往上找别的项目的索引，所以必须正好在这里
    if not os.path.isfile(os.path.join(repo, ".codegraph", "codegraph.db")):
        raise Refused("这个目录没有 codegraph 索引，请写仓库的根目录")
    state, (found,) = workspace(repo, ("_ask", action, repo, *words, *("%s=%s" % x for x in options.items())))
    note = index_note(repo, state)
    if isinstance(found, Stop):
        found.text = note
        raise found
    return note + "\n" + found.strip("\n"), ""


serve(handle, many=("words",))
