package core

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// scripted 写一份带解析程序的声明 job，解析程序是一段 shell，读到的回复都写进 got。
func (b *box) scripted(body string, more object) {
	b.Helper()
	b.values["job"] = b.script("job", "read call\n"+body)
	b.write("values.json", b.values)
	d := object{"format": 1, "name": "job", "command": "@demo", "handler": "@job", "timeout": 8, "actions": object{
		"go":     object{"handled": true},
		"_sleep": object{"internal": true, "args": []object{{"name": "s", "pattern": "[0-9.]+"}}, "argv": []string{"sleep", "{s}"}},
		"_touch": object{"internal": true, "args": []object{{"name": "f", "pattern": "[a-z/A-Z0-9_.-]+"}}, "argv": []string{"touch", "{f}"}},
		"_env":   object{"internal": true, "command": "env", "env": object{"SHOP": "x-{v}", "LANG": "C"}, "args": []object{{"name": "v", "pattern": "[a-z]+"}}, "argv": []string{"-u", "NOTHING"}},
		"_short": object{"internal": true, "timeout": 1, "args": []object{{"name": "s", "pattern": "[0-9.]+"}}, "argv": []string{"sleep", "{s}"}},
		"_hang":  object{"internal": true, "timeout": 4, "args": []object{{"name": "s", "pattern": "[0-9.]+"}}, "argv": []string{"hang", "{s}"}},
	}}
	for k, v := range more {
		d[k] = v
	}
	b.write("sources/job.json", d)
}

func query1(action string, args ...string) object { return object{"action": action, "args": args} }

// asks 是解析程序里请核心查一批、再读回所有回复的几行 shell。
func asks(n int, queries ...object) string {
	line, _ := json.Marshal(object{"type": "runs", "runs": queries})
	return "echo '" + string(line) + "'\n" + strings.Repeat("read -r reply; printf '%s\\n' \"$reply\" >> $HOME/got\n", n)
}

const finished = `echo '{"type":"done","status":"ok","text":"完成"}'`

func (b *box) got() string {
	raw, _ := os.ReadFile(filepath.Join(b.root, "got"))
	return string(raw)
}

// 一批查询同时执行，回复按请求的顺序排。
func TestHandlerRunsTogether(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.scripted(asks(3, query1("_sleep", "1.5"), query1("_sleep", "1.3"), query1("_sleep", "1.4"))+finished, nil)
	begin := time.Now()
	b.expect(b.run("job", "go"), exitOK, "完成")
	if took := time.Since(begin); took > 3700*time.Millisecond {
		t.Errorf("应该同时执行，用了 %v", took)
	}
	if a, c, d := strings.Index(b.got(), "slept 1.5"), strings.Index(b.got(), "slept 1.3"), strings.Index(b.got(), "slept 1.4"); a < 0 || a > c || c > d {
		t.Errorf("回复的顺序不对：%s", b.got())
	}
}

// 一批里有一个不允许，就一个也不执行；次数上限按查询算，不能靠合成一批绕过。
func TestHandlerBatchIsCheckedFirst(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	mark := filepath.Join(b.root, "touched")
	many := make([]object, 21)
	for i := range many {
		many[i] = query1("_touch", mark)
	}
	for _, c := range []struct {
		queries []object
		code    int
	}{
		{[]object{query1("_touch", mark), query1("_touch", "a b")}, exitRefused},
		{[]object{query1("_touch", mark), query1("_delete")}, exitRefused},
		{[]object{query1("_touch", mark), query1("go")}, exitFailed},
		{[]object{}, exitFailed},
		{many, exitFailed},
	} {
		b.scripted(asks(1, c.queries...)+finished, nil)
		b.expect(b.run("job", "go"), c.code, "!完成")
		if _, err := os.Stat(mark); err == nil {
			t.Fatalf("%v 里允许的那一个被执行了", c.queries)
		}
	}
	b.scripted(asks(1, query1("_touch", mark))+finished, nil)
	b.expect(b.run("job", "go"), exitOK)
	if _, err := os.Stat(mark); err != nil {
		t.Error("允许的也没有执行，上面的检查没有意义")
	}
}

// 操作可以换程序、加环境变量，只在这个操作里生效。
func TestActionCommandAndEnvironment(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.scripted(asks(1, query1("_env", "ab"))+finished, object{"env": object{"SHOP": "source", "KEEP": "1"}})
	b.expect(b.run("job", "go"), exitOK)
	for _, want := range []string{"SHOP=x-ab", "LANG=C", "KEEP=1"} {
		if !strings.Contains(b.got(), want) {
			t.Errorf("环境变量里应该有 %s：%s", want, b.got())
		}
	}
	b.scripted(asks(1, query1("_env", "A;b"))+finished, nil)
	b.expect(b.run("job", "go"), exitRefused, "!完成")
}

// env_from 里的设置（例如登录信息放在哪里）只给数据源自己的程序，解析程序和换了程序的操作都拿不到。
func TestPrivateEnvironment(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.values["homes"] = object{"SHOP_HOME": "/private/shop"}
	b.scripted("env > $HOME/handler\n"+asks(2, query1("_env", "ab"), query1("_own"))+finished, object{"env_from": "@homes", "actions": object{
		"go":   object{"handled": true},
		"_env": object{"internal": true, "command": "env", "args": []object{{"name": "v", "pattern": "[a-z]+"}}, "argv": []string{"-u", "{v}"}},
		"_own": object{"internal": true, "argv": []string{"env"}},
	}})
	b.expect(b.run("job", "go"), exitOK, "完成")
	seen, err := os.ReadFile(filepath.Join(b.root, "handler"))
	must(t, err)
	replies := strings.Split(strings.TrimSpace(b.got()), "\n")
	if strings.Contains(string(seen), "SHOP_HOME") || strings.Contains(replies[0], "SHOP_HOME") || !strings.Contains(replies[1], "SHOP_HOME=/private/shop") {
		t.Errorf("解析程序：%s\n换了程序的操作：%s\n自己的程序：%s", seen, replies[0], replies[1])
	}
	for _, bad := range []any{nil, object{}, "text", object{"A B": "x"}} {
		b.values["homes"] = bad
		b.write("values.json", b.values)
		b.expect(b.run("job", "go"), exitRefused, "!完成")
	}
}

// 有一个程序启动不了（例如没有装），别的查询照常，解析程序也能接着说完。
func TestMissingProgramIsOneFailedQuery(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.scripted(asks(2, query1("_gone"), query1("_sleep", "0.1"))+finished, object{"actions": object{
		"go":     object{"handled": true},
		"_gone":  object{"internal": true, "command": "/nonexistent/program", "argv": []string{"x"}},
		"_sleep": object{"internal": true, "args": []object{{"name": "s", "pattern": "[0-9.]+"}}, "argv": []string{"sleep", "{s}"}},
	}})
	b.expect(b.run("job", "go"), exitOK, "完成")
	if !strings.Contains(b.got(), `"exit":127`) || !strings.Contains(b.got(), "slept 0.1") {
		t.Errorf("应该一个启动不了、一个有结果：%s", b.got())
	}
}

// 一次查询到了自己的限时，解析程序还能把别的结果说完，而且总留得出说的时间。
func TestActionTimeout(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		action, mark string
		seconds      int
	}{"自己的限时先到": {"_short", mark(41), 8}, "和整条命令的限时一样长": {"_hang", mark(42), 4}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBox(t)
			b.scripted(asks(2, query1(c.action, c.mark), query1("_sleep", "0.1"))+finished, object{"timeout": c.seconds})
			b.expect(b.run("job", "go"), exitOK, "完成")
			if !strings.Contains(b.got(), `"exit":-1`) || !strings.Contains(b.got(), "slept 0.1") {
				t.Errorf("应该一个没查成、一个有结果：%s", b.got())
			}
			b.gone(c.mark)
		})
	}
}

// 对照表：调用者写左边的名字，底层程序拿到右边的值，右边的值不能直接写。
func TestEnumTable(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.values["projects"] = object{"prod": "k8s-log-1", "test": "k8s-log-2"}
	b.write("values.json", b.values)
	declare := func(argv any) {
		b.write("sources/pick.json", object{"format": 1, "name": "pick", "command": "@args", "actions": object{"go": object{
			"args": []object{{"name": "env", "enum": "@projects"}}, "options": object{"--also": object{"enum": "@projects", "many": true}}, "argv": argv}}})
	}
	declare([]any{"{env}", "{options}"})
	argv := b.plan(w("pick go prod --also test --also=prod")...)
	b.has(argv, "k8s-log-1", "--also=k8s-log-2", "--also=k8s-log-1")
	got := b.expect(b.run(w("pick go other")...), exitRefused, "prod", "test", "!k8s-log")
	b.refuse(w("pick go k8s-log-1"), w("pick go prod --also k8s-log-2"))
	if strings.Contains(got.text, "声明") {
		t.Errorf("不是因为名字不在名单里被拒：%s", got.text)
	}
	// 拼进一行的检查看的是真正交出去的值
	declare([]any{[]string{"say", "{env}"}, "{options}"})
	b.values["projects"] = object{"prod": "a b; rm"}
	b.write("values.json", b.values)
	b.refuse(w("pick go prod"))
}

// 自己打码的解析程序，核心不再动它的正文，但控制字符还是要去掉；别的解析程序照常隐去。
func TestOwnMask(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	say := `printf '{"type":"done","status":"ok","text":"x?token=0xabc \\u001b[31m红\\u202e"}\n'`
	b.scripted(say, object{"own_mask": true})
	b.expect(b.run("job", "go"), exitOK, "x?token=0xabc 红", "!\x1b", "!\u202e")
	b.scripted(say, nil)
	b.expect(b.run("job", "go"), exitOK, "!0xabc")
	// 同一份声明里不经过解析程序的操作，仍然由核心打码
	b.scripted(say, object{"own_mask": true, "actions": object{"go": object{"handled": true}, "raw": object{"argv": []string{"links"}}}})
	b.expect(b.run("job", "raw"), exitOK, "chat=9", "!abc123")
}

// 解析程序可以说参数写法不对，但不能一边说拒绝一边给内容。
func TestHandlerRefusal(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.scripted(`echo '{"type":"done","status":"refused","note":"--not 只接受单个词"}'`, nil)
	b.expect(b.run("job", "go"), exitRefused, "REFUSED: --not 只接受单个词")
	for _, bad := range []string{`"status":"refused"`, `"status":"refused","note":"x","text":"y"`} {
		b.scripted(`echo '{"type":"done",`+bad+`}'`, nil)
		b.expect(b.run("job", "go"), exitFailed, "没有按约定返回")
	}
}

// —— 语言服务器 ——

// languageServer 是替身。收到的每个方法记进 $HOME/lsp.log，按方法名的后半段做出各种反应。
func languageServer() {
	in := bufio.NewReader(os.Stdin)
	log := func(line string) {
		f, _ := os.OpenFile(filepath.Join(os.Getenv("HOME"), "lsp.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		fmt.Fprintln(f, line)
		f.Close()
	}
	send := func(v object) {
		v["jsonrpc"] = "2.0"
		body, _ := json.Marshal(v)
		fmt.Printf("Content-Length: %d\r\n\r\n%s", len(body), body)
	}
	read := func() (m message) {
		size := 0
		for {
			line, err := in.ReadString('\n')
			if err != nil { // 没人说话了也不肯走
				exec.Command("sleep", os.Getenv("MARK")).Run()
				os.Exit(0)
			}
			if line = strings.TrimSpace(line); line == "" {
				break
			}
			size, _ = strconv.Atoi(strings.TrimPrefix(line, "Content-Length: "))
		}
		body := make([]byte, size)
		io.ReadFull(in, body)
		json.Unmarshal(body, &m)
		return m
	}
	log("start")
	for {
		m := read()
		log(m.Method)
		if m.ID == nil {
			continue
		}
		var params object
		json.Unmarshal(m.Params, &params)
		answer := object{"id": m.ID, "result": object{"serverInfo": object{"version": `{"GoVersion": "go1.2"}`}}}
		switch strings.TrimPrefix(m.Method, "test/") {
		case "edit":
			send(object{"id": 90, "method": "workspace/applyEdit", "params": object{}})
			edit := read()
			send(object{"id": "c", "method": "workspace/configuration", "params": object{"items": []object{{}, {}}}})
			answer["result"] = object{"edit": edit.Result, "config": read().Result}
		case "warn":
			send(object{"method": "window/showMessage", "params": object{"type": 1, "message": "加载不了"}})
			answer["result"] = nil
		case "error":
			delete(answer, "result")
			answer["error"] = object{"code": -1, "message": "no identifier"}
		case "crash":
			fmt.Fprintln(os.Stderr, "panic: 坏了")
			os.Exit(2)
		case "hang":
			exec.Command("sleep", os.Getenv("MARK")).Run()
		case "textDocument/definition", "textDocument/references", "textDocument/implementation":
			answer["result"] = goAnswer(m.Method, params)
		}
		send(answer)
	}
}

var servedBoxes atomic.Int32

// served 准备好语言服务器替身，返回它赖着不走时用的睡眠秒数。
func (b *box) served(body string, limit int) (seconds string) {
	b.Helper()
	seconds = mark(43) + strconv.Itoa(int(servedBoxes.Add(1)))
	b.repo()
	b.scripted(body, object{"timeout": 8, "command": "@self", "env": object{"RO_TEST_ROLE": "lsp", "MARK": seconds, "A": "1", "B": "2", "C": "3", "D": "4", "E": "5"}, // 变量多，顺序不固定时才认得出来
		"actions": object{
			"go": object{"handled": true, "args": []object{{"name": "repo", "type": "dir", "within": "@git_roots"}}},
			"_lsp": object{"internal": true, "lsp": "repo", "timeout": limit, "argv": []string{"serve", b.root}, "args": []object{
				{"name": "repo", "type": "dir", "within": "@git_roots"},
				{"name": "method", "enum": []string{"initialize", "test/echo", "test/edit", "test/warn", "test/error", "test/crash", "test/hang"}},
				{"name": "params", "pattern": `\{.*\}`}}},
		}})
	return seconds
}

func (b *box) lspLog() string {
	raw, _ := os.ReadFile(filepath.Join(b.root, "lsp.log"))
	return string(raw)
}

func (b *box) lsp(method, params string) object { return query1("_lsp", "app", method, params) }

// 语言服务器读得到整个项目，所以只能问名单里的方法，提到的文件都要在这个项目里。
func TestLanguageServerIsConfined(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		method, params string // params 里的 ROOT 是仓库的上两层目录
		code           int
	}{
		{"test/echo", `{"textDocument":{"uri":"file:///etc/passwd"}}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"file://ROOT/outside.txt"}}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"file://ROOT/code/app/../../outside.txt"}}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"file://ROOT/code/app/%2e%2e/%2e%2e/outside.txt"}}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"file://ROOT/code/app/out/outside.txt"}}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"file://ROOT/code/app-other/x"}}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"/etc/passwd"}}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"file://hostROOT/code/app/a.txt"}}`, exitRefused},
		{"test/echo", `{"item":{"x":[{"targetUri":"file:///etc/passwd"}]}}`, exitRefused},
		{"test/echo", `{"any":"https://example.com/x"}`, exitRefused},
		{"test/echo", `{"item":{"targetUri":"/etc/passwd"}}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"remote://ROOT/code/app/a.txt"}}`, exitRefused},
		{"test/rename", `{}`, exitRefused},
		{"test/echo", `{"textDocument":{"uri":"file://ROOT/code/app/a.txt"}}`, exitOK},
		{"test/echo", `{"textDocument":{"uri":"file://ROOT/code/app/new.txt"},"position":{"line":1}}`, exitOK},
	} {
		t.Run(c.method+c.params, func(t *testing.T) {
			t.Parallel()
			b := newBox(t)
			b.served(asks(1, b.lsp(c.method, strings.ReplaceAll(c.params, "ROOT", b.root)))+finished, 5)
			b.expect(b.run("job", "go", "app"), c.code)
			if c.code == exitRefused && b.lspLog() != "" {
				t.Error("拒绝之前已经启动了服务器")
			}
		})
	}
}

// 一次调用里的请求都用同一个服务器；它要改文件时回答没有改；它报过的错每次都带着。
func TestLanguageServerConversation(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.served(asks(4, b.lsp("initialize", "{}"), b.lsp("test/edit", "{}"), b.lsp("test/warn", "{}"), b.lsp("test/error", "{}"))+asks(1, b.lsp("test/echo", "{}"))+finished, 5)
	b.expect(b.run("job", "go", "app"), exitOK, "完成")
	replies := strings.Split(strings.TrimSpace(b.got()), "\n")
	if len(replies) != 5 {
		t.Fatalf("应该有 5 个回复：%q", replies)
	}
	for i, c := range []struct {
		exit int
		mark string
	}{{0, "GoVersion"}, {0, `\"applied\":false`}, {0, "加载不了"}, {1, "no identifier"}, {0, "加载不了"}} {
		var r result
		must(t, json.Unmarshal([]byte(replies[i]), &r))
		if r.Exit != c.exit || !strings.Contains(replies[i], c.mark) {
			t.Errorf("第 %d 个回复应该是退出码 %d、有 %s：%s", i+1, c.exit, c.mark, replies[i])
		}
	}
	if !strings.Contains(replies[1], `[null,null]`) {
		t.Errorf("服务器要两项配置，应该回两个空的：%s", replies[1])
	}
	if n := strings.Count(b.lspLog(), "start"); n != 1 {
		t.Errorf("启动了 %d 个服务器", n)
	}
}

// 崩了就是失败，不反复重启；卡住了到时间中止；都不留下进程。
func TestLanguageServerFailures(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.served(asks(2, b.lsp("test/crash", "{}"), b.lsp("test/echo", "{}"))+finished, 5)
	b.expect(b.run("job", "go", "app"), exitOK)
	if got := b.got(); strings.Count(got, `"exit":-1`) != 2 || !strings.Contains(got, "坏了") || strings.Count(b.lspLog(), "start") != 1 {
		t.Errorf("崩溃后应该都失败、写明原因、不重启：%s\n%s", got, b.lspLog())
	}
	hung := newBox(t)
	seconds := hung.served(asks(1, hung.lsp("test/hang", "{}"))+finished, 1)
	begin := time.Now()
	hung.expect(hung.run("job", "go", "app"), exitOK)
	if took := time.Since(begin); took > 4*time.Second || !strings.Contains(hung.got(), `"exit":-1`) {
		t.Errorf("限时 1 秒，用了 %v：%s", took, hung.got())
	}
	hung.gone(seconds)
	left := newBox(t) // 解析程序说完就结束，不去关服务器
	seconds = left.served(asks(1, left.lsp("initialize", "{}"))+finished, 5)
	left.expect(left.run("job", "go", "app"), exitOK)
	left.gone(seconds)
}
