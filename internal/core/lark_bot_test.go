package core

import (
	"encoding/json/v2"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	botTicket  = "fedcba9876543210"
	larkOther  = "oc_f6f6f6f6f6f6f6f6" // 别的会话
	larkAt     = "https://applink.larksuite.com/client/chat/open?openChatId=" + larkChat + "&position=2"
	larkThread = "https://applink.larksuite.com/client/thread/open?openchatid=" + larkChat + "&openthreadid=" + larkTopic + "&threadposition=1"
	larkPage   = larkSite + "/docx/" + larkDoc
)

// asBot 把写好的回答换成机器人身份的。
func asBot(all map[string]larkReply) map[string]larkReply {
	out := map[string]larkReply{}
	for kind, r := range all {
		r.Out, r.Err = strings.Replace(r.Out, `"identity":"user"`, `"identity":"bot"`, 1), strings.Replace(r.Err, `"identity":"user"`, `"identity":"bot"`, 1)
		out[kind] = r
	}
	return out
}

func newGroup(t *testing.T, all map[string]larkReply) *larkBox {
	t.Helper()
	b := newLark(t)
	b.write("state/bot.json", object{digest([]byte(botTicket)): time.Now().Add(time.Hour).Unix()})
	b.replies(asBot(all))
	return b
}

func (b *larkBox) group(words ...string) output {
	b.Helper()
	return b.runEnv([]string{"RO_TICKET=" + botTicket}, append([]string{"lark"}, words...)...)
}

// identity 核对每一次底层调用用的都是这个身份和它自己的登录，返回启动了几次。
func (b *larkBox) identity(who, home string) int {
	b.Helper()
	all := b.launches()
	for _, l := range all {
		if !slices.Equal(l.Args[len(l.Args)-4:], []string{"--as", who, "--format", "json"}) || slices.Contains(l.Args[:len(l.Args)-4], "--as") || !slices.Contains(l.Env, "LARK_HOME="+home) {
			b.Errorf("应该是 %s 身份：%q %q", who, l.Args, l.Env)
		}
	}
	return len(all)
}

// noOwnerHints 是群里不该出现的：主人的部分，和群里用不了的命令。
var noOwnerHints = []string{"![提到", "![候选]", "!lark thread", "!lark get", "!lark search", "!lark messages", "!lark find"}

func larkMode(mode string) larkReply { return larkOK(object{"chat_mode": mode, "name": "发布群"}) }

func larkRoom() larkReply {
	row := func(n int, text string, more object) object {
		m := larkMessage(n, text, object{"message_position": string(rune('0' + n))})
		maps.Copy(m, more)
		return m
	}
	return larkOK(object{"messages": []object{row(1, "前一条", nil), row(2, "看这条", object{"reply_to": larkMsg + "777"}), row(3, "后一条", nil)}})
}

func larkReplies(chat any) larkReply {
	var rows []object
	for i, text := range []string{"回复零", "回复一"} {
		m := larkMessage(i, text, object{"thread_id": larkTopic, "thread_message_position": string(rune('0' + i)), "chat_id": chat})
		maps.DeleteFunc(m, func(_ string, v any) bool { return v == nil })
		rows = append(rows, m)
	}
	return larkOK(object{"messages": rows})
}

// 身份只由票据在哪个文件里决定。两边都有时用权限小的；机器人那张过期了，也不能退回去用主人的登录。
func TestLarkTicketDecidesWhoReads(t *testing.T) {
	t.Parallel()
	doc := map[string]larkReply{"any": larkOK(object{"document": object{"content": "正文一"}})}
	hash, later, ago := digest([]byte(botTicket)), time.Now().Add(time.Hour).Unix(), time.Now().Add(-time.Second).Unix()

	b := newGroup(t, doc)
	b.expect(b.group("open", larkPage), exitOK, "正文一")
	for _, env := range w("LARK_HOME=/lark LARKSUITE_CLI_USER_ACCESS_TOKEN=x LARKSUITE_CLI_CONFIG_DIR=/lark RO_SESSION=owner-dm HOME=/lark") {
		b.expect(b.runEnv([]string{"RO_TICKET=" + botTicket, env}, "lark", "open", larkPage), exitOK, "正文一")
	}
	if n := b.identity("bot", "/bot"); n < 6 {
		t.Errorf("只启动了 %d 次", n)
	}
	b.write("state/tickets.json", object{hash: later}) // 同一张票据两边都有
	b.expect(b.group("open", larkPage), exitOK, "正文一")
	b.expect(b.group("chats"), exitRefused)
	n := b.identity("bot", "/bot")
	b.write("state/bot.json", object{hash: ago})
	b.expect(b.group("open", larkPage), exitRefused, "过期")
	b.write("state/bot.json", object{hash: later})
	for _, words := range [][]string{{"open", larkPage, "--as", "user"}, {"open", larkPage, "--as=user"}, {"open", "--as=user", larkPage}, {"open", larkPage + " --as user"}, {"open", larkPage, "--config=/lark"}} {
		b.expect(b.group(words...), exitRefused, "REFUSED: ")
	}
	b.expect(b.runEnv([]string{"RO_TICKET=" + botTicket, "OTHER_AGENT=1"}, "lark", "open", larkPage), exitRefused)
	for _, ticket := range []string{"guess", "", hash} {
		b.expect(b.runEnv([]string{"RO_TICKET=" + ticket}, "lark", "open", larkPage), exitRefused)
	}
	must(t, os.Remove(filepath.Join(b.conf, "state/bot.json")))
	must(t, os.Remove(filepath.Join(b.conf, "state/tickets.json")))
	b.expect(b.group("open", larkPage), exitRefused)
	if got := b.identity("bot", "/bot"); got != n {
		t.Errorf("被拒绝的写法启动了 %d 次底层程序", got-n)
	}

	// 主人那边不受影响，没有群聊的票据文件也一样
	b = newLark(t)
	b.replies(doc)
	b.expect(b.lark("open", larkPage), exitOK, "正文一")
	b.expect(b.lark("search", "x"), exitOK)
	b.identity("user", "/lark")
	b.expect(b.lark("--help"), exitOK, "lark search")

	// 返回的不是机器人身份就丢弃
	b = newGroup(t, nil)
	b.replies(doc)
	b.expect(b.group("open", larkPage), exitFailed, "不是机器人身份", "!正文一")
}

// 群里只有 open，其他的连同把链接交给 get、放进 batch，都不启动底层程序。
func TestLarkGroupOnlyOpens(t *testing.T) {
	t.Parallel()
	b := newGroup(t, map[string]larkReply{"any": larkSays("正文")})
	for _, line := range []string{"chats", "find x", "messages " + larkChat, "thread " + larkTopic, "get " + larkMsg, "get " + larkPage, "search x", "search --at-me", "_chat " + larkChat, "_get " + larkMsg, ""} {
		b.expect(b.group(strings.Fields(line)...), exitRefused, "REFUSED: ")
		b.expect(b.runEnv([]string{"RO_TICKET=" + botTicket}, "batch", "lark "+line), exitFailed, "REFUSED", "!正文")
	}
	b.expect(b.group("--help"), exitOK, "lark open", "!lark-bot", "!search")
	if n := len(b.launches()); n != 0 {
		t.Errorf("启动了 %d 次底层程序", n)
	}
}

// 机器人能打开的都能读，全程机器人身份，不提群里用不了的命令。
func TestLarkGroupReadsLinks(t *testing.T) {
	t.Parallel()
	all := map[string]larkReply{
		"chats": larkMode("group"), "+chat-messages-list": larkRoom(), "+threads-messages-list": larkReplies(larkChat), "+messages-mget": larkOK(object{"messages": []object{larkMessage(777, "被回复的原话", nil)}}),
		"+fetch": larkOK(object{"document": object{"content": "正文一"}}), "metas": larkOK(object{"metas": []object{{"title": "标题"}}}), "+node-get": larkOK(object{"obj_type": "docx", "obj_token": larkDoc}),
		"+workbook-info": larkOK(object{"sheets": []object{{"sheet_id": "abc123", "title": "明细", "row_count": 3}}}), "+csv-get": larkOK(object{"annotated_csv": "[row=1] 单元格"}),
		"+table-list": larkOK(object{"tables": []object{{"id": "tblAAAA1111", "name": "需求"}}}), "+record-list": larkOK(object{"fields": []string{"标题"}, "data": [][]any{{"一条记录"}}}),
	}
	for link, marks := range map[string][]string{
		larkAt: {"看这条", "发布群", "被回复的原话", "前一条", "后一条"}, larkThread: {"回复一", "回复零"}, larkPage: {"正文一"}, larkSite + "/wiki/" + larkDoc: {"正文一"},
		larkSite + "/sheets/" + larkDoc: {"单元格"}, larkSite + "/base/" + larkDoc: {"一条记录"},
	} {
		for _, mode := range []string{"group", "topic"} {
			b := newGroup(t, all)
			raw, _ := json.Marshal(asBot(map[string]larkReply{"x": larkMode(mode)})["x"])
			must(t, os.WriteFile(filepath.Join(b.root, "lark/chats"), raw, 0o644))
			b.expect(b.group("open", link), exitOK, append(marks, noOwnerHints...)...)
			b.identity("bot", "/bot")
		}
	}
}

// 机器人读到的会显示在群里：私聊、查不到类型的会话一条消息都不取，别的会话里的话题和被回复的消息不显示。
func TestLarkGroupNeverShowsPrivateChats(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]larkReply{"私聊": larkMode("p2p"), "没见过的类型": larkMode("secret"), "没给类型": larkOK(object{"name": "x"}), "查不到": larkError("api", "unknown", 232011), "连不上": larkError("network", "x", 0)} {
		for _, link := range []string{larkAt, larkThread} {
			b := newGroup(t, map[string]larkReply{"chats": reply, "+chat-messages-list": larkRoom(), "+threads-messages-list": larkReplies(larkChat)})
			b.expect(b.group("open", link), exitFailed, "!看这条", "!回复一", "![无结果]")
			if all := b.launches(); len(all) != 1 || !all[0].has("chats", "get", "--chat-id="+larkChat) {
				t.Errorf("%s：确认会话类型之前就读了消息：%q", name, all)
			}
		}
	}
	single := func(chat string) larkReply {
		return larkOK(object{"messages": []object{larkMessage(0, "x", object{"chat_id": chat})}})
	}
	mixed := larkOK(object{"messages": []object{
		larkMessage(0, "回复零", object{"thread_id": larkTopic, "thread_message_position": "0", "chat_id": larkOther}),
		{"message_id": larkMsg + "1", "content": "回复一", "thread_id": larkTopic, "thread_message_position": "1", "create_time": "2026-01-02 03:04"},
	}})
	for name, c := range map[string]struct {
		rows, one larkReply
		shown     bool
	}{
		"话题在别的会话":      {larkReplies(larkOther), single(larkChat), false},
		"只有一部分写明是别的会话": {mixed, single(larkChat), false},
		"没写会话，另查是别的会话": {larkReplies(nil), single(larkOther), false},
		"没写会话，也查不到":    {larkReplies(nil), larkError("api", "unknown", 1), false},
		"没写会话，另查就是这个群": {larkReplies(nil), single(larkChat), true},
	} {
		b := newGroup(t, map[string]larkReply{"chats": larkMode("group"), "+threads-messages-list": c.rows, "+messages-mget": c.one, "+chat-messages-list": larkSays()})
		if got := b.group("open", larkThread); strings.Contains(got.text, "回复一") != c.shown || (got.code == exitOK) != c.shown {
			t.Errorf("%s：退出码 %d\n%s", name, got.code, got.text)
		}
	}
	b := newGroup(t, map[string]larkReply{"chats": larkMode("group"), "+chat-messages-list": larkRoom(), "+messages-mget": larkOK(object{"messages": []object{larkMessage(777, "私聊原话", object{"chat_id": larkOther})}})})
	b.expect(b.group("open", larkAt), exitOK, "看这条", "没取到", "!私聊原话")
}

// 复制出来的链接要用主人的个人登录才能解析，群里只说办法。
func TestLarkGroupCopiedLink(t *testing.T) {
	t.Parallel()
	b := newGroup(t, map[string]larkReply{"any": larkSays("别的消息")})
	b.values["larkx_cli"] = b.values["lark_cli"]
	b.write("values.json", b.values)
	for _, link := range []string{larkCopied, larkCopied + "&x=1", "https://applink.feishu.cn/client/message/link/open"} {
		b.expect(b.group("open", link), exitFailed, append(noOwnerHints, "直接回复那条消息", "不能说成消息为空", "!"+larkSecret)...)
	}
	if n := len(b.launches()); n != 0 {
		t.Errorf("启动了 %d 次底层程序", n)
	}
}

// 读不到时说清是机器人没权限，不说成主人没权限或要主人登录，也不说成没有内容。
func TestLarkGroupSaysWhyNothingWasRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		reply larkReply
		link  string
		mark  string
	}{
		"文档没分享": {larkError("authorization", "permission_denied", 131006), larkPage, "没有分享给"}, "没说是哪种没权限": {larkError("authorization", "x", 0), larkPage, "没有分享给"},
		"应用缺权限": {larkError("authorization", "app_scope_not_applied", 0), larkPage, "应用缺权限"}, "机器人登录失效": {larkError("authentication", "token_expired", 0), larkPage, "检查应用配置"},
		"机器人不在群里": {larkError("api", "unknown", 230002), larkAt, "机器人不在"}, "进群之前的": {larkError("api", "unknown", 230050), larkAt, "进群之前"}, "群里什么都看不到": {larkSays(), larkAt, "机器人看不到任何消息"},
	} {
		b := newGroup(t, map[string]larkReply{"chats": larkMode("group"), "any": c.reply})
		t.Log(name)
		b.expect(b.group("open", c.link), exitFailed, append(noOwnerHints, c.mark, "不能说成", "![无结果]", "!登录已过期", "!对账号主人", "!分享给账号主人")...)
	}
}

// 群聊的解析程序就算写坏了，也只能做打开链接要用的查询。
func TestLarkGroupHandlerIsChecked(t *testing.T) {
	t.Parallel()
	b := newGroup(t, map[string]larkReply{"any": larkOK(object{})})
	reached := 0
	for _, c := range []struct {
		action string
		args   []string
		ok     bool
	}{
		{"_chat", []string{larkChat}, true}, {"_chat", []string{larkChat, "--as=user"}, false}, {"_chats", []string{"--types=p2p", "--page-size=50"}, false}, {"_search", []string{"--query=x"}, false}, {"_find", []string{"--query=x"}, false},
		{"_messages", []string{"--user-id=" + larkOwner, "--order=asc", "--page-size=20"}, false}, {"_messages", []string{"--order=asc", "--page-size=20"}, false}, {"_messages", []string{"--chat-id=" + larkChat, "--order=asc", "--page-size=20", "--as=user"}, false},
		{"_whoami", nil, false}, {"_copied", []string{larkCopied}, false}, {"_copied_account", nil, false}, {"_get", []string{larkMsg}, true},
	} {
		raw, _ := json.Marshal(object{"type": "run", "action": c.action, "args": append([]string{}, c.args...)})
		must(t, os.WriteFile(filepath.Join(b.root, "ask"), raw, 0o644))
		must(t, os.WriteFile(filepath.Join(b.root, ".config/ro/handlers/lark_bot.py"), []byte("#!/bin/sh\nread call\ncat $HOME/ask; echo\nread result\necho '{\"type\":\"done\",\"status\":\"ok\",\"text\":\"REACHED\"}'\n"), 0o755))
		if got := b.group("open", larkPage); strings.Contains(got.text, "REACHED") != c.ok {
			t.Errorf("%s %q 应该%s：%s", c.action, c.args, map[bool]string{true: "允许", false: "被拒"}[c.ok], got.text)
		}
		if c.ok {
			reached++
		}
	}
	if n := b.identity("bot", "/bot"); n != reached {
		t.Errorf("启动了 %d 次底层程序，应为 %d", n, reached)
	}
}

// 替换用的声明没有写对会话就不能用，写不清替换谁时全部停用。
func TestSessionSourcesAreChecked(t *testing.T) {
	t.Parallel()
	b := newGroup(t, map[string]larkReply{"any": larkOK(object{})})
	raw, err := os.ReadFile(filepath.Join(b.conf, "sources/lark-bot.json"))
	must(t, err)
	for _, wrong := range []string{"", `  "session": "owner-dm",` + "\n"} {
		b.write("sources/lark-bot.json", strings.Replace(string(raw), `  "session": "group-chat",`+"\n", wrong, 1))
		b.expect(b.group("open", larkPage), exitRefused, "不可用")
		b.expect(b.run("lark-bot", "open", larkPage), exitRefused, "不可用")
	}
	must(t, os.Remove(filepath.Join(b.conf, "sources/lark-bot.json")))
	b.expect(b.group("open", larkPage), exitRefused) // 声明不见了，不能退回去用主人那份
	if n := len(b.launches()); n != 0 {
		t.Errorf("启动了 %d 次底层程序", n)
	}
	session := func(sources object) object {
		return object{"env": "RO_TICKET", "tickets": "t.json", "deny_env": []string{}, "deny_parents": []string{}, "sources": sources}
	}
	for _, sources := range []object{{"lark": "lark"}, {"lark": "../x"}, {"lark": "other", "logs": "other"}, {"lark": "other", "other": "third"}} {
		b.write("config.json", object{"sessions": object{"s": session(sources)}})
		b.refuse(w("list"))
	}
}
