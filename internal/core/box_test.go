package core

import (
	"bufio"
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// 测试程序自己兼任被测的 ro 和解析程序替身，配置目录由测试直接交给 Run。
// 这个入口只在测试程序里有，正式程序没有任何办法换配置目录。
func TestMain(m *testing.M) {
	switch os.Getenv("RO_TEST_ROLE") {
	case "ro":
		h := Host{Conf: os.Getenv("RO_TEST_CONF"), Home: os.Getenv("RO_TEST_HOME"), User: "tester"}
		os.Exit(Run(h, os.Args[1:]))
	case "logs":
		logsHandler()
	case "metrics":
		metricsHandler()
	case "lsp":
		languageServer()
	case "lark":
		larkPrograms()
	default:
		os.Exit(m.Run())
	}
}

const (
	exitOK, exitFailed, exitRefused, exitIncomplete, exitTimeout = 0, 1, 3, 4, 124
)

type object = map[string]any

// box 是一套独立的配置和替身。
type box struct {
	*testing.T
	root, conf, self string
	values           object
}

func newBox(t *testing.T) *box {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	self, err := os.Executable()
	must(t, err)
	here, err := os.Getwd()
	must(t, err)
	b := &box{T: t, root: root, conf: filepath.Join(root, "conf"), self: self}
	must(t, os.CopyFS(filepath.Join(b.conf, "sources"), os.DirFS("testdata/sources")))
	b.values = object{
		"self": self, "demo_fixed": "{first}", "git_roots": []string{filepath.Join(root, "code")},
		"clusters": []string{"cluster-a"}, "databases": []string{"db-a"}, "prom_servers": []string{"prom:9090"}, "prom_cluster": "cluster-a",
	}
	for _, stub := range []string{"args", "demo", "logs", "prom"} {
		b.values[stub] = filepath.Join(here, "testdata/stubs", stub)
	}
	b.write("values.json", b.values)
	b.config(object{})
	return b
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// write 在配置目录里写一个文件。字符串原样写，其他写成 JSON。
func (b *box) write(name string, v any) {
	b.Helper()
	data, isText := v.(string)
	if !isText {
		raw, err := json.Marshal(v)
		must(b, err)
		data = string(raw)
	}
	path := filepath.Join(b.conf, name)
	must(b, os.MkdirAll(filepath.Dir(path), 0o755))
	must(b, os.WriteFile(path, []byte(data), 0o644))
}

// config 写 config.json，会话 owner-dm 和 group-chat 总是有，后一种里 lark 用机器人那份声明。
func (b *box) config(more object) {
	b.Helper()
	session := func(tickets string, sources object) object {
		return object{"env": "RO_TICKET", "tickets": tickets, "sources": sources, "deny_env": []string{"OTHER_AGENT"}, "deny_parents": []string{`^\S*sh \S*/other-agent( |$)`}}
	}
	c := object{"sessions": object{
		"owner-dm": session("state/tickets.json", object{}), "group-chat": session("state/bot.json", object{"lark": "lark-bot"}),
	}}
	maps.Copy(c, more)
	b.write("config.json", c)
}

// script 写一个可执行的 shell 脚本，返回它的路径。
func (b *box) script(name, body string) string {
	b.Helper()
	path := filepath.Join(b.root, name)
	must(b, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	return path
}

type output struct {
	code int
	text string // 标准输出加标准错误
}

func (b *box) command(program string, words []string, env ...string) *exec.Cmd {
	cmd := exec.Command(program, words...)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "LANG=en_US.UTF-8",
		"RO_TEST_ROLE=ro", "RO_TEST_CONF=" + b.conf, "RO_TEST_HOME=" + b.root}, env...)
	return cmd
}

func (b *box) finish(cmd *exec.Cmd) output {
	b.Helper()
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		b.Fatal(err)
	}
	return output{cmd.ProcessState.ExitCode(), out.String() + errOut.String()}
}

func (b *box) run(words ...string) output { b.Helper(); return b.finish(b.command(b.self, words)) }

func (b *box) runEnv(env []string, words ...string) output {
	b.Helper()
	return b.finish(b.command(b.self, words, env...))
}

// expect 核对退出码，以及输出里必须有和不能有的内容（不能有的以 ! 开头）。
func (b *box) expect(got output, code int, marks ...string) output {
	b.Helper()
	shown := got.text[:min(len(got.text), 2000)]
	if got.code != code {
		b.Fatalf("退出码是 %d，应为 %d：\n%s", got.code, code, shown)
	}
	for _, m := range marks {
		if banned, no := strings.CutPrefix(m, "!"); no == strings.Contains(got.text, strings.TrimPrefix(m, "!")) {
			b.Fatalf("输出里%s %q：\n%s", map[bool]string{true: "不该有", false: "应该有"}[no], banned, shown)
		}
	}
	return got
}

// refuse 核对这些命令全都被规则拒绝。
func (b *box) refuse(commands ...[]string) {
	b.Helper()
	for _, words := range commands {
		if got := b.run(words...); got.code != exitRefused || !strings.HasPrefix(got.text, "REFUSED: ") {
			b.Errorf("应该拒绝 %q，实际退出码 %d：\n%s", words, got.code, got.text)
		}
	}
}

// plan 返回将要启动的命令。
func (b *box) plan(words ...string) []string {
	b.Helper()
	got := b.expect(b.run(append([]string{"plan"}, words...)...), exitOK)
	var argv []string
	must(b, json.Unmarshal([]byte(got.text), &argv))
	return argv
}

func (b *box) has(argv []string, want ...string) {
	b.Helper()
	for _, w := range want {
		if !slices.Contains(argv, w) {
			b.Errorf("命令里应该有 %q：%q", w, argv)
		}
	}
}

// repo 建一个真 git 仓库 code/app：两次提交，外加指到仓库外面的软链接 out。
func (b *box) repo() string {
	b.Helper()
	dir := filepath.Join(b.root, "code/app")
	must(b, os.MkdirAll(dir, 0o755))
	must(b, os.WriteFile(filepath.Join(b.root, "outside.txt"), []byte("OUTSIDE\n"), 0o644))
	must(b, os.WriteFile(filepath.Join(b.root, "outside2.txt"), []byte("OUTSIDE 2\n"), 0o644))
	must(b, os.Symlink(b.root, filepath.Join(dir, "out")))
	b.git("init", "-q")
	for i, files := range []map[string]string{{"a.txt": "one\n"}, {"a.txt": "one\ntwo\n", "b.txt": "b\n"}} {
		for name, text := range files {
			must(b, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
			b.git("add", name)
		}
		b.git("commit", "-qm", []string{"first", "second"}[i])
	}
	return dir
}

func (b *box) git(words ...string) string {
	b.Helper()
	cmd := exec.Command("git", append([]string{"-C", filepath.Join(b.root, "code/app")}, words...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + b.root, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		b.Fatalf("git %q：%v\n%s", words, err, out)
	}
	return strings.TrimSpace(string(out))
}

// mark 是一个独一无二的睡眠秒数，用来在进程表里认出替身留下的子进程。
func mark(n int) string { return fmt.Sprintf("%d.%d", n, os.Getpid()) }

func alive(mark string) bool {
	return exec.Command("pgrep", "-f", "sleep "+mark).Run() == nil
}

// gone 确认替身的子进程都结束了。刚发出的结束信号要一点时间生效。
func (b *box) gone(mark string) {
	b.Helper()
	if !eventually(func() bool { return !alive(mark) }) {
		exec.Command("pkill", "-f", "sleep "+mark).Run()
		b.Error("还有子进程留着没结束")
	}
}

func eventually(ready func() bool) bool {
	for range 100 {
		if ready() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// —— 解析程序替身，按 docs/DESIGN.md 的协议写 ——

type talker struct{ in *bufio.Scanner }

func newTalker() (t talker, call request) {
	t = talker{bufio.NewScanner(os.Stdin)}
	t.in.Buffer(nil, 64<<20)
	t.read(&call)
	return t, call
}

func (t talker) read(into any) {
	t.in.Scan()
	if err := json.Unmarshal(t.in.Bytes(), into); err != nil {
		panic(err)
	}
}

func (t talker) run(action string, args ...string) (r result) {
	say(object{"type": "run", "action": action, "args": args})
	t.read(&r)
	return r
}

func say(v object) {
	line, _ := json.Marshal(v)
	fmt.Println(string(line))
}

func done(status, text, note string) {
	say(object{"type": "done", "status": status, "text": text, "note": note})
}

// logsHandler 先数命中再取原文；没有命中时再查这个服务有没有日志，分清“没有”和“没查到”。
func logsHandler() {
	t, call := newTalker()
	if call.Action == "flood" {
		if t.run("_flood").Truncated {
			done("incomplete", "", "原始输出被截断")
		} else {
			done("ok", "原始输出完整", "")
		}
		return
	}
	service, text, limit := call.Args["service"][0], call.Args["text"][0], "20"
	if v := call.Options["--limit"]; v != nil {
		limit = v[0]
	}
	hits := t.run("_count", service, text)
	if hits.Exit != 0 {
		done("failed", "", "日志服务报错："+strings.TrimSpace(hits.Stderr))
		return
	}
	count, state, _ := strings.Cut(strings.TrimSpace(hits.Stdout), " ")
	if count == "0" {
		if total, _, _ := strings.Cut(t.run("_count", service, "").Stdout, " "); total == "0" {
			done("incomplete", "", "这个服务在这段时间一条日志都没有，先核对服务名和时间")
		} else {
			done("empty", "", "这个服务共有 "+total+" 条日志")
		}
		return
	}
	lines := "命中 " + count + " 条\n" + t.run("_lines", service, text, limit).Stdout
	if state != "complete" {
		done("incomplete", lines+strings.Repeat("很长的正文\n", 5000), "日志没有查完，数量偏少")
		return
	}
	done("ok", lines, "")
}

// metricsHandler 把表达式编码成网址参数，请核心去查。
func metricsHandler() {
	t, call := newTalker()
	params, api := "query="+strings.ReplaceAll(url.QueryEscape(call.Args["expr"][0]), "+", "%20"), "query"
	if call.Action == "range" {
		api = "query_range"
	}
	for _, name := range []string{"--time", "--start", "--end", "--step"} {
		if v := call.Options[name]; v != nil {
			params += "&" + name[2:] + "=" + v[0]
		}
	}
	got := t.run("_get", call.Args["server"][0], api, params)
	var data struct {
		Status, Error string
		Data          struct{ Result []object }
	}
	err := json.Unmarshal([]byte(got.Stdout), &data, json.MatchCaseInsensitiveNames(true))
	switch {
	case err != nil || got.Exit != 0 || data.Status != "success":
		done("failed", "", "Prometheus 没有正常返回："+data.Error)
	case len(data.Data.Result) == 0:
		done("empty", "", "表达式有效，但没有匹配的序列")
	default:
		line, _ := json.Marshal(data.Data.Result)
		done("ok", string(line), "")
	}
}
