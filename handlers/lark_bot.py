#!/usr/bin/env python3
"""群聊里按链接读 Lark 或飞书，用机器人自己的身份。能请求什么由声明 lark-bot.json 写死：只有打开链接要用的那几种查询。

读法和 lark.py 相同，这里只换身份和没读到时的说法。想换称呼，就另写一个解析程序，
import larkapi 改掉 WHO 和 BOT，再调用 lark_bot.main()。
"""
import lark
import larkapi as api
from rohandler import serve

ASK = "或者由{who}在私聊里问{bot}。"
DENIED = "没权限：这份文档没有分享给{bot}。可以把文档分享给它，" + ASK
DOWN = "机器人身份现在用不了，要由{who}检查应用配置。不要换别的方式读。"
SCOPE = "应用缺权限：{bot}的应用没有开通读这类内容的权限。要不要开由{who}决定，不要自己申请；" + ASK
GONE = "找不到链接指向的会话、话题或消息：可能已删除，也可能是链接不完整。"

api.IDENTITY = "bot"
api.OUTSIDE = "机器人不在那个会话里：可能是它没进的群，也可能是别人的私聊。是群就可以把{bot}拉进去，" + ASK
api.CODES.update({number: DENIED for number, why in api.CODES.items() if why == api.DENIED})
api.CODES.update(dict.fromkeys((230002, 232011), api.OUTSIDE))
api.CODES.update(dict.fromkeys((230001, 10019, 99992356), GONE))
api.CODES.update({
    230027: "应用缺权限：{bot}的应用没有读这类会话的权限，或者这是外部群。" + ASK[2:],
    230050: "看不到：这条消息对机器人不可见，可能是它进群之前发的。",
    230073: "看不到：这个话题对机器人不可见，可能是它进群之前的话题。",
    1254302: "没权限：多维表格开了高级权限，机器人看不到这部分。" + ASK[2:],
    3380002: "找不到或没权限，接口没有区分：文档可能已删除、链接不完整，或者没有分享给{bot}。可以把文档分享给它，" + ASK,
})
api.KINDS.update({kind: DOWN for kind, why in api.KINDS.items() if why == api.EXPIRED})
api.KINDS.update(dict.fromkeys(("token_missing", "not_configured", "invalid_config"), DOWN))
api.KINDS.update(dict.fromkeys(("app_scope_not_applied", "missing_scope", "token_scope_insufficient"), SCOPE), not_found=GONE)
api.DOCUMENT_KINDS.update(permission_denied=DENIED, access_denied=DENIED)


def main():
    serve(lambda action, args, options: lark.open_link(args["link"], options))


if __name__ == "__main__":
    main()
