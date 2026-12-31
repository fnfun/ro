package core

import (
	"encoding/json/v2"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTokensAreMasked(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	got := b.expect(b.run("demo", "links"), exitOK, "chat=9", "!abc123", "!secret99", "!frag77", "!split55", "!zzz9")
	if n := strings.Count(got.text, "[已隐去]"); n != 5 {
		t.Errorf("应该隐去 5 处，实际 %d 处：\n%s", n, got.text)
	}
	b.expect(b.run("demo", "fail"), exitFailed, "part", "7", "!qqq1")
	b.expect(b.run("batch", "demo echo x?token=leak3"), exitOK, "!leak3")      // 标题里会重复命令
	b.expect(b.run("demo", "ok", "x?token=leak4"), exitRefused, "!leak4")      // 拒绝提示里会重复参数
	b.expect(b.run("plan", "demo", "echo", "x?token=leak5"), exitOK, "!leak5") // plan 会打印整条命令
}

func TestOutputIsCleaned(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.expect(b.run("demo", "noise"), exitOK, "ared b\uFFFDc", "!\x1b", "!\a", "!\r")
	b.expect(b.run("demo", "echo", "a\u202Eb", "c\u009Bd"), exitOK, "<ab>", "<cd>")
}

// 截断要按字符、要说明，并且不能把“失败”“没查完”和错误原因一起截掉。
func TestTruncation(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	got := b.expect(b.run("demo", "big"), exitOK, "[已截断]")
	body, _, _ := strings.Cut(got.text, "[已截断]")
	if n := utf8.RuneCountInString(body); n > 401 || n < 200 || !utf8.ValidString(body) {
		t.Errorf("正文有 %d 个字符，上限是 400", n)
	}
	b.expect(b.run("demo", "bigfail"), exitFailed, "[已截断]", "真正的原因", "[失败]")
	b.expect(b.run("logs", "search", "svc-slow", "boom"), exitIncomplete, "[已截断]", "[不完整]", "数量偏少")
	b.expect(b.run("demo", "flood"), exitIncomplete, "[不完整]") // 原始输出超过核心肯读的量
	b.expect(b.run("logs", "flood"), exitIncomplete, "[不完整]") // 同样的事要告诉解析程序
}

// 几种结果状态不能混淆，退出码也要能区分。
func TestResultStates(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.expect(b.run("demo", "empty"), exitOK, "[无结果]")
	b.expect(b.run("logs", "search", "svc-a", "boom"), exitOK, "命中 2 条", "!leak1", "![不完整]")
	b.expect(b.run("logs", "search", "svc-quiet", "boom"), exitOK, "[无结果]", "120")
	b.expect(b.run("logs", "search", "svc-none", "boom"), exitIncomplete, "[不完整]", "![无结果]")
	b.expect(b.run("logs", "search", "svc-slow", "boom"), exitIncomplete, "[不完整]", "命中 5 条", "![无结果]")
	b.expect(b.run("logs", "search", "svc-broken", "boom"), exitFailed, "[失败]", "server error", "![无结果]")
}

func TestEnvironmentIsAllowlisted(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	got := b.expect(b.runEnv([]string{"DEMO_PASS=yes", "RO_TICKET=t", "SOME_API_KEY=k", "GIT_DIR=/x", "TZ=UTC"}, "demo", "env"), exitOK,
		"DEMO_PASS=yes", "TZ=UTC", "PATH=/usr/bin:/bin:/usr/sbin:/sbin\n", "HOME="+b.root+"\n", "!SOME_API_KEY", "!GIT_DIR", "!RO_TICKET", "!RO_TEST")
	if !strings.Contains(got.text, "DEMO_FIXED={first}\n") {
		t.Errorf("声明里写死的变量没有传到：\n%s", got.text)
	}
}

// 解析程序能请求的只有自己声明里的操作，参数照样检查；不守约定的一律算失败，不猜结果。
func TestHandlerIsConfined(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	ask := func(action string, args ...string) string {
		line, _ := json.Marshal(object{"type": "run", "action": action, "args": args})
		return "echo '" + string(line) + `'; read reply; echo '{"type":"done","status":"ok","text":"绕过了"}'`
	}
	finish := func(fields string) string { return `echo '{"type":"done",` + fields + `}'` }
	for name, c := range map[string]struct {
		body string
		code int
	}{
		"请求没声明的操作":    {ask("delete", "svc"), exitRefused},
		"参数不合规则":      {ask("_count", "SVC", "x"), exitRefused},
		"多塞选项":        {ask("_count", "svc", "x", "--all"), exitRefused},
		"请求另一个解析操作":   {ask("search", "svc", "x"), exitFailed},
		"一直请求不停":      {`while :; do echo '{"type":"run","action":"_count","args":["svc","x"]}'; read reply; done`, exitFailed},
		"不读回复就关掉输入":   {`exec 0<&-; echo '{"type":"run","action":"_count","args":["svc","x"]}'; sleep 0.3`, exitFailed},
		"乱输出":         {"echo hello; sleep 30", exitFailed},
		"直接退出":        {"exit 0", exitFailed},
		"没有的状态":       {finish(`"status":"great","text":"x"`), exitFailed},
		"没有状态":        {finish(`"text":"x"`), exitFailed},
		"字段拼错":        {finish(`"status":"ok","text":"x","note_":"没查完"`), exitFailed},
		"说有结果却没有内容":   {finish(`"status":"ok"`), exitFailed},
		"说没有命中却有内容":   {finish(`"status":"empty","text":"x"`), exitFailed},
		"没查完又不说原因":    {finish(`"status":"incomplete","text":"x"`), exitFailed},
		"守约定的写法能用":    {finish(`"status":"ok","text":"x?token=leak2"`), exitOK},
		"报错时带上它自己的说法": {"echo 我的报错 >&2; exit 1", exitFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			own := newBox(t)
			own.values["self"] = own.script("handler", "read call\n"+c.body)
			own.write("values.json", own.values)
			begin := time.Now()
			got := own.expect(own.run("logs", "search", "svc", "x"), c.code, "!绕过了", "!leak2")
			if strings.Contains(c.body, "我的报错") {
				own.expect(got, exitFailed, "我的报错")
			}
			if took := time.Since(begin); took > 8*time.Second {
				t.Errorf("已经能判断了，还等了 %v", took)
			}
		})
	}
	b.expect(b.run("metrics", "query", "other:9090", "up"), exitRefused)
}

// 只开了两个查询接口。agent 写不了路径，解析程序自己换路径也不行。
func TestNarrowRawAccess(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	base := "/api/v1/namespaces/monitoring/services/prom:9090/proxy/api/v1/"
	b.expect(b.run("metrics", "query", "prom:9090", `up{job="a/b"} > 0 & 1`, "--time", "1767000000"), exitOK,
		base+"query?query=up%7Bjob%3D%22a%2Fb%22%7D%20%3E%200%20%26%201&time=1767000000", "42")
	b.expect(b.run(w("metrics range prom:9090 up --start 1767000000 --end 1767003600")...), exitOK, base+"query_range?query=up&start=1767000000&end=1767003600&step=60s")
	b.expect(b.run(w("metrics query prom:9090 none")...), exitOK, "[无结果]")
	b.expect(b.run(w("metrics query prom:9090 bad")...), exitFailed, "parse error")
	b.refuse(w("metrics query ../secrets up"), w("metrics _get prom:9090 query query=up"), w("metrics query prom:9090 up --time 1&x=/"))
	for _, args := range [][]string{{"prom:9090", "admin/tsdb/delete_series", "query=a"}, {"prom:9090", "query", "query=a/../../secrets"},
		{"prom:9090", "query", "x"}, {"kubernetes:443", "query", "query=a"}} {
		line, _ := json.Marshal(object{"type": "run", "action": "_get", "args": args})
		b.values["self"] = b.script("evil", "read call\necho '"+string(line)+"'\nread reply")
		b.write("values.json", b.values)
		b.refuse(w("metrics query prom:9090 up"))
	}
}

func TestTimeoutKillsTheWholeGroup(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	begin := time.Now()
	b.expect(b.run("demo", "hang", mark(31)), exitTimeout, "[超时]", "![无结果]")
	if took := time.Since(begin); took < 2500*time.Millisecond || took > 10*time.Second {
		t.Errorf("限时 3 秒，实际 %v", took)
	}
	b.gone(mark(31))
}

// 主进程结束就算查完，不等它留下的后台进程，也不让它们留在机器上。
func TestLeftoversAreKilled(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.expect(b.run("demo", "leave", mark(32)), exitOK, "left")
	b.gone(mark(32))
	b.values["self"] = b.script("handler", "read call\nsleep "+mark(33)+` &
echo '{"type":"done","status":"ok","text":"x"}'
sleep `+mark(33))
	b.write("values.json", b.values)
	begin := time.Now()
	b.expect(b.run("logs", "search", "svc", "x"), exitOK)
	if took := time.Since(begin); took > 8*time.Second {
		t.Errorf("解析程序已经给出结果，还等了 %v", took)
	}
	b.gone(mark(33))
}

// 被中止，或者读输出的一方先走了，都不能留下底层程序。
func TestInterruptedRunLeavesNothing(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.Run("收到 SIGTERM", func(t *testing.T) {
		cmd := b.command(b.self, []string{"batch", "demo hang " + mark(34)})
		must(t, cmd.Start())
		if !eventually(func() bool { return alive(mark(34)) }) {
			t.Fatal("替身没有跑起来")
		}
		must(t, cmd.Process.Signal(syscall.SIGTERM))
		cmd.Wait()
		if code := cmd.ProcessState.ExitCode(); code != 128+int(syscall.SIGTERM) {
			t.Errorf("退出码是 %d", code)
		}
		b.gone(mark(34))
	})
	b.Run("输出管道关了", func(t *testing.T) {
		cmd := b.command(b.self, []string{"batch", "demo sleep 0.5", "demo hang " + mark(35)})
		pipe, err := cmd.StdoutPipe()
		must(t, err)
		must(t, cmd.Start())
		if !eventually(func() bool { return alive(mark(35)) }) {
			t.Fatal("替身没有跑起来")
		}
		pipe.Close()
		cmd.Wait()
		b.gone(mark(35))
	})
}

func TestBatchRunsInParallelAndInOrder(t *testing.T) {
	b := newBox(t)
	begin := time.Now()
	got := b.expect(b.run("batch", "demo sleep 0.9", "demo sleep 0.1", "demo sleep 0.6", "demo sleep 0.6", "demo sleep 0.6", "demo sleep 0.6"), exitOK)
	if took := time.Since(begin); took > 2800*time.Millisecond {
		t.Errorf("一共睡 3.4 秒，并行应该在 1 秒左右，实际 %v", took)
	}
	var order []string
	for _, m := range regexp.MustCompile(`slept (\S+)`).FindAllStringSubmatch(got.text, -1) {
		order = append(order, m[1])
	}
	if !slices.Equal(order, w("0.9 0.1 0.6 0.6 0.6 0.6")) {
		t.Errorf("没有按给出的顺序打印：%q", order)
	}
}

func TestBatchChecksEachItem(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	got := b.expect(b.run("batch", "demo ok", "k8s get cluster-a secrets", "batch 'demo ok'", "demo 'ok", `demo echo 'a  b' c\ d "e'f"`, "approve x", "demo empty", "logs search svc-none x"),
		exitFailed, "<a  b>\n<c d>\n<e'f>")
	var codes []string
	for _, m := range regexp.MustCompile(`exit=(\d+)`).FindAllStringSubmatch(got.text, -1) {
		codes = append(codes, m[1])
	}
	if !slices.Equal(codes, w("0 3 3 3 0 3 0 4")) {
		t.Errorf("每条的退出码不对：%q\n%s", codes, got.text)
	}
	b.refuse(w("batch"), append(w("batch"), slices.Repeat([]string{"demo ok"}, 13)...))

	cmd := b.command(b.self, w("batch"))
	cmd.Stdin = strings.NewReader("demo ok\n\n demo echo " + strings.Repeat("长", 30000) + " \n") // 一行很长也不能悄悄丢掉
	b.expect(b.finish(cmd), exitOK, "[2/2]", "长长长")
}

// 总时限到了，没轮到的也要明说，不能当成没有结果。
func TestBatchTimeLimit(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.config(object{"batch_seconds": 1, "batch_parallel": 1})
	got := b.expect(b.run("batch", "demo hang "+mark(36), "demo ok"), exitFailed, "![无结果]")
	if n := strings.Count(got.text, "exit=124"); n != 2 {
		t.Errorf("两条都应该是超时：\n%s", got.text)
	}
	b.gone(mark(36))
}

// 会话限制：票据、环境标记、上级进程，任何一项不对都不能用。
func TestSessionLimit(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	const ticket, hash = "0123456789abcdef", "9f9f5111f7b27a781f1f1ddde5ebc2dd2b796bfc7365c9c28b548e564176929f"
	save := func(left time.Duration) { b.write("state/tickets.json", object{hash: time.Now().Add(left).Unix()}) }
	ask := func(env ...string) output { return b.runEnv(env, "chat", "get", "om_1") }
	mine := "RO_TICKET=" + ticket

	b.expect(ask(mine), exitRefused) // 还没有票据文件
	save(time.Minute)
	b.expect(ask(mine), exitOK, "[message][get][--as][user][om_1]")
	b.expect(ask(), exitRefused)
	b.expect(ask("RO_TICKET=wrong"), exitRefused)
	b.expect(ask("RO_TICKET="+hash), exitRefused) // 文件里只有哈希，读到文件的人不能拿它当票据
	b.expect(ask(mine, "OTHER_AGENT="), exitRefused)
	b.expect(b.run("plan", "chat", "get", "om_1"), exitRefused)
	b.expect(b.run("batch", "chat get om_1", "demo ok"), exitFailed, "REFUSED")
	b.expect(b.runEnv([]string{mine}, "batch", "chat get om_1", "chat get om_2"), exitOK)

	// 别的代理从同一个会话里启动，会继承票据，只能靠上级进程认出来。
	agent, plain := b.script("other-agent", `"$@"; exit $?`), b.script("plain-shell", `"$@"; exit $?`)
	under := func(programs ...string) output {
		words := append(slices.Clone(programs[1:]), b.self, "chat", "get", "om_1")
		return b.finish(b.command(programs[0], words, mine))
	}
	b.expect(under(plain), exitOK)
	b.expect(under(agent), exitRefused)
	b.expect(under(agent, plain, plain), exitRefused)

	save(-time.Second)
	b.expect(ask(mine), exitRefused, "过期")
	b.write("state/tickets.json", `{"`+hash+`": 1, "`+hash+`": 99999999999}`)
	b.expect(ask(mine), exitRefused)
}

// 查不全上级进程时不能当成“上面没有别的代理”。
func TestBrokenProcessChain(t *testing.T) {
	t.Parallel()
	got, err := chain("  1  0 init\n 10  1 agent --x y\n 20 10 sh -c ro\n 30 20 ro\n", 30)
	if err != nil || !slices.Equal(got, []string{"sh -c ro", "agent --x y"}) {
		t.Errorf("得到 %q，%v", got, err)
	}
	for _, table := range []string{"", "1 0 init\n30 20 ro\n", "1 0 init\n20 30 a\n30 20 ro\n"} {
		if got, err := chain(table, 30); err == nil {
			t.Errorf("链条不完整应该报错，得到 %q", got)
		}
	}
}

// 前置检查：不通就不执行并说明原因；一次 batch 里只查一遍；规则不允许的不用等它。
func TestPreflight(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	touched := filepath.Join(b.root, "touched")
	b.write("sources/gate.json", object{"format": 1, "name": "gate", "command": "@demo", "needs": []string{"gateway"},
		"actions": object{"touch": object{"argv": []string{"touch", touched}}, "ok": object{"argv": []string{"ok"}}}})
	server, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	var visits atomic.Int32
	go func() {
		for {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			visits.Add(1)
			conn.Close()
		}
	}()
	gateway := object{"tcp": server.Addr().String(), "hint": "先连内网", "unless_env": []string{"GATE_PROXY"}}
	b.config(object{"checks": object{"gateway": gateway}})
	b.expect(b.run("batch", "gate ok", "gate ok", "gate ok", "gate ok"), exitOK)
	if !eventually(func() bool { return visits.Load() == 1 }) {
		t.Errorf("一次 batch 应该只查 1 遍，实际 %d 遍", visits.Load())
	}

	server.Close()
	gateway["tcp"] = "127.0.0.1:1" // 刚关掉的端口可能马上被别的进程占用，所以换一个没人监听的
	b.config(object{"checks": object{"gateway": gateway}})
	b.expect(b.run("gate", "touch"), exitFailed, "先连内网", "!127.0.0.1", "![无结果]")
	if _, err := os.Stat(touched); err == nil {
		t.Error("前置检查没过，底层程序却执行了")
	}
	b.expect(b.run("gate", "nope"), exitRefused)
	b.expect(b.run("demo", "ok"), exitOK)
	b.expect(b.runEnv([]string{"GATE_PROXY=http://x"}, "gate", "ok"), exitOK)
}
