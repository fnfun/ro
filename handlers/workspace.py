"""说明仓库的工作区停在哪个提交、是不是远端默认分支的最新提交。查的是本地代码，不说清楚就会把旧代码当成现状。"""
import os

from rohandler import Stop, run, together

BRANCH = "origin/<默认分支>"


def workspace(repo, *more):
    """返回 (一行说明, 提交号, 远端默认分支, 远端提交号, 问题列表) 和 more 里那些查询的结果，它们是同时执行的。"""
    status, default, *rest = together(("_status", repo), ("_default", repo), *more)
    head, branch, dirty, problems = "", "", 0, []
    if isinstance(status, Stop):
        problems.append("工作区状态没查成")
    else:
        for line in status.splitlines():
            if line.startswith("# branch.oid "):
                head = line.split()[2]
            elif line.startswith("# branch.head "):
                branch = line.split(" ", 2)[2]
            elif not line.startswith("#"):
                dirty += 1
    tip, remote = "", BRANCH
    if not isinstance(default, Stop) and len(default.split()) == 2:
        tip, remote = default.split()
    else:
        problems.append("无法确定 origin 的默认分支")
    if tip and head and tip != head:
        try:
            ahead, behind = run("_distance", repo, head + "..." + tip).split()
        except (Stop, ValueError):
            ahead = behind = "?"
        problems.append("不等于 %s（%s），缺 %s 个提交，多 %s 个提交" % (remote, tip[:12], behind, ahead))
    if dirty:
        problems.append("有 %d 个文件未提交" % dirty)
    where = "%s 分支 %s，commit %s" % (os.path.basename(repo), "（游离 HEAD）" if branch in ("", "(detached)") else branch, head[:12] or "未知")
    return (where, head, remote, tip, problems), rest


def verdict(remote, problems):
    if problems:
        return "注意：%s。结果可能过期，改用 ro git grep 查 %s" % ("；".join(problems), remote)
    return "等于当前 %s" % remote
