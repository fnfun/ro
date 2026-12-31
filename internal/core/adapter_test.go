package core

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// tool 是一份临时适配草稿：程序是编出来的只读工具，各个用例只改关心的字段。
func (b *box) tool(change object) object {
	program := filepath.Join(b.root, "bin/shelf")
	if _, err := os.Stat(program); err != nil {
		must(b, os.MkdirAll(filepath.Dir(program), 0o755))
		b.script("bin/shelf", `case $1 in
slow) sleep 30 ;;
flood) i=0; while [ $i -lt 3000 ]; do echo "line $i"; i=$((i+1)); done ;;
where) echo "at $0" ;;
none) echo "No books found" >&2 ;;
secret) echo "https://x.example/?token=abcdef123" ;;
*) echo "got $*" ;;
esac`)
	}
	d := object{
		"format": 1, "name": "shelf", "command": program, "expires": time.Now().Add(time.Hour).Format(time.RFC3339),
		"actions": object{
			"show": object{"args": []object{{"name": "id", "pattern": "[0-9]{1,6}"}}, "argv": []string{"show", "{id}"}},
			"slow": object{"argv": []string{"slow"}}, "where": object{"argv": []string{"where"}},
			"none": object{"argv": []string{"none"}, "empty_stderr": "No \\w+ found"}, "flood": object{"argv": []string{"flood"}}, "secret": object{"argv": []string{"secret"}},
		},
	}
	maps.Copy(d, change)
	return d
}

// draft 把草稿写在配置目录外面，返回路径。
func (b *box) draft(v any) string {
	b.Helper()
	b.write("../draft.json", v)
	return filepath.Join(b.root, "draft.json")
}

// open 让这台机器接受不在终端里的批准。
func (b *box) open(more object) {
	b.Helper()
	allow := object{"without_terminal": true}
	maps.Copy(allow, more)
	b.config(object{"approve": allow})
}

// next 是 ro check 给 agent 的那条批准命令。
func (b *box) next(file string) []string {
	b.Helper()
	got := b.expect(b.run("check", file), exitOK)
	lines := strings.Split(strings.TrimSpace(got.text), "\n")
	words, err := split(lines[len(lines)-1])
	must(b, err)
	return words[1:]
}

func (b *box) approve(v any) {
	b.Helper()
	b.open(nil)
	b.expect(b.run(b.next(b.draft(v))...), exitOK)
}

// records 是批准目录里的文件。
func (b *box) records() (names []string) {
	files, _ := os.ReadDir(filepath.Join(b.conf, "approved"))
	for _, f := range files {
		names = append(names, f.Name())
	}
	return names
}

func TestAdapterKeepsTheUsualLimits(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.refuse([]string{"shelf", "show", "7"})
	b.approve(b.tool(object{"max_output": 500}))
	b.expect(b.run("shelf", "show", "7"), exitOK, "got show 7")
	b.expect(b.run("batch", "shelf show 7", "shelf show 8"), exitOK, "got show 7", "got show 8")
	b.refuse([]string{"shelf", "show", "x"}, []string{"shelf", "show", "--all"}, []string{"shelf", "delete", "7"}, []string{"shelf", "show"})
	b.expect(b.run("shelf", "none"), exitOK, "[无结果]", "No books found")
	b.expect(b.run("shelf", "secret"), exitOK, "!abcdef123")
	if got := b.expect(b.run("shelf", "flood"), exitOK, "line 1\n", "!line 2999"); len(got.text) > 1500 {
		t.Errorf("输出没有截断：%d 字节", len(got.text))
	}
	for _, words := range [][]string{{"list"}, {"help"}, {"shelf", "--help"}, {"shelf", "show", "--help"}} {
		b.expect(b.run(words...), exitOK, "shelf", "临时")
	}
	b.approve(b.tool(object{"timeout": 1})) // 只用来测限时，机器忙的时候别的查询一秒跑不完
	b.expect(b.run("shelf", "slow"), exitTimeout)
	b.expect(b.run("revoke", "shelf"), exitOK)
	b.refuse([]string{"shelf", "show", "7"}, []string{"shelf", "--help"})
	b.expect(b.run("list"), exitOK, "!shelf")
	b.expect(b.run("revoke", "shelf"), exitFailed)
}

func TestDraftIsRejected(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.open(nil)
	b.write("values.json", object{"tool": "/x", "names": []string{"a"}})
	in := func(d time.Duration) string { return time.Now().Add(d).Format(time.RFC3339) }
	action := func(change object) object {
		act := object{"argv": []string{"show"}}
		maps.Copy(act, change)
		return b.tool(object{"actions": object{"show": act}})
	}
	param := func(rule object) object {
		rule["name"] = "id"
		return action(object{"args": []object{rule}, "argv": []string{"{id}"}})
	}
	good, err := json.Marshal(b.tool(nil))
	must(t, err)
	text := func(old, new string) string {
		if !strings.Contains(string(good), old) {
			t.Fatalf("样本里没有 %s", old)
		}
		return strings.Replace(string(good), old, new, 1)
	}
	noExpiry := b.tool(nil)
	delete(noExpiry, "expires")
	for why, v := range map[string]any{
		"没有到期时间":         noExpiry,
		"到期时间不带时区":       b.tool(object{"expires": "2099-01-01 00:00"}),
		"已经过期":           b.tool(object{"expires": in(-time.Minute)}),
		"超过 7 天":         b.tool(object{"expires": in(7*24*time.Hour + time.Hour)}),
		"程序只写名字":         b.tool(object{"command": "ls"}),
		"程序用主目录简写":       b.tool(object{"command": "~/bin/shelf"}),
		"程序用私有值":         b.tool(object{"command": "@tool"}),
		"程序不存在":          b.tool(object{"command": "/nonexistent/shelf"}),
		"程序是目录":          b.tool(object{"command": "/usr"}),
		"解析程序":           b.tool(object{"handler": "/usr/bin/true"}),
		"会话":             b.tool(object{"session": "owner-dm"}),
		"环境变量":           b.tool(object{"env": object{"A": "b"}}),
		"环境变量表":          b.tool(object{"env_from": "@names"}),
		"传环境变量":          b.tool(object{"env_pass": []string{"A"}}),
		"自己打码":           b.tool(object{"own_mask": true}),
		"和正式数据源重名":       b.tool(object{"name": "demo"}),
		"占用 ro 的命令":      b.tool(object{"name": "revoke"}),
		"名字带路径":          b.tool(object{"name": "../sources/x"}),
		"操作换程序":          action(object{"command": "/usr/bin/true"}),
		"操作加环境变量":        action(object{"env": object{"A": "b"}}),
		"语言服务器":          action(object{"lsp": "repo", "internal": true}),
		"内部操作":           action(object{"internal": true}),
		"名单用私有值":         param(object{"enum": "@names"}),
		"正则用私有值":         param(object{"pattern": "{@names}"}),
		"没有命中的说法用私有值":    action(object{"empty_stderr": "{@tool}"}),
		"argv 用私有值":      action(object{"argv": []string{"{@tool}"}}),
		"目录用私有值":         param(object{"type": "dir", "within": "@names"}),
		"参数没写允许什么":       param(object{}),
		"不认识的字段":         b.tool(object{"note": "x"}),
		"字段重复":           text(`"format":1`, `"format":1,"format":1`),
		"看不见的字符":         b.tool(object{"summary": "看\u200b一条"}),
		"换方向的字符":         b.tool(object{"summary": "a\u202eb"}),
		"从右往左的文字":        b.tool(object{"summary": "\u05d0\u05d1"}),
		"盲文空格":           b.tool(object{"summary": "a\u2800b"}),
		"叠在别的字上的符号":      b.tool(object{"summary": "a\u0336b"}),
		"字符藏在转义里":        text(`"name":"shelf"`, `"name":"\u0073helf"`),
		"换行藏在转义里":        text(`"name":"shelf"`, `"summary":"a\nb","name":"shelf"`),
		"终端控制序列":         text(`{`, "\x1b[8m{"),
		"用回车盖住一行":        text(`{`, "{\r"),
		"长到没人看":          text(`{`, "{"+strings.Repeat("\n", 401)),
		"一行长到没人看":        b.tool(object{"summary": strings.Repeat("x", 33<<10)}),
		"不是合法的 UTF-8":    text(`"name":"shelf"`, "\"name\":\"shelf\",\"summary\":\"\xff\""),
		"不是合法的 JSON":     text(`"format":1`, `"format":1,`),
		"正文后面还有第二份 JSON": string(good) + string(good),
	} {
		file := b.draft(v)
		if got := b.run("check", file); why != "没有到期时间" && got.code != exitRefused {
			t.Errorf("%s：ro check 应该不通过，退出码 %d：\n%s", why, got.code, got.text)
		}
		data, err := os.ReadFile(file)
		must(t, err)
		sum, _ := digestFile(filepath.Join(b.root, "bin/shelf"))
		b.refuse([]string{"approve", file, "--sha256", digest(data), "--program-sha256", sum})
		if left := b.records(); len(left) > 0 {
			t.Fatalf("%s：不该留下批准记录 %v", why, left)
		}
	}
	b.approve(b.tool(nil)) // 样本本身能通过，上面的拒绝不是因为别的原因
}

func TestGeneralProgramsAreRejected(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.open(nil)
	b.tool(nil)
	bin := filepath.Join(b.root, "bin")
	link := func(target, name string) string {
		path := filepath.Join(bin, name)
		must(t, os.Symlink(target, path))
		return path
	}
	duplicate := func(target, name string) string {
		data, err := os.ReadFile(target)
		must(t, err)
		path := filepath.Join(bin, name)
		must(t, os.WriteFile(path, data, 0o755))
		return path
	}
	python, err := exec.LookPath("python3")
	must(t, err)
	shelf := filepath.Join(bin, "shelf")
	odd := duplicate(shelf, "odd")
	must(t, os.Chmod(odd, 0o755|os.ModeSetuid))
	for why, path := range map[string]string{
		"shell":     "/bin/sh",
		"env":       "/usr/bin/env",
		"解释器":       python,
		"软链接":       link("/bin/sh", "notes"),
		"两层软链接":     link(link(python, "hop"), "reader"),
		"改了名的副本":    duplicate("/bin/sh", "viewer"),
		"叫这个名字的程序":  duplicate(shelf, "curl"),
		"带版本号的名字":   duplicate(shelf, "python3.12"),
		"链接名叫这个名字":  link(shelf, "ssh"),
		"ro 自己":     b.self,
		"ro 自己的软链接": link(b.self, "query"),
		"换用户身份运行":   odd,
	} {
		file := b.draft(b.tool(object{"command": path}))
		b.refuse([]string{"check", file}, []string{"approve", file})
		if t.Failed() {
			t.Fatal(why)
		}
	}
	b.expect(b.run("check", b.draft(b.tool(object{"command": b.self}))), exitRefused, "ro 自己")
	b.approve(b.tool(object{"command": link(shelf, "alias")}))
	b.expect(b.run("shelf", "show", "7"), exitOK, "got show 7")
	b.expect(b.run("shelf", "where"), exitOK, "at "+shelf) // 启动的是核对过的文件，不再经过软链接
}

func TestOfficialProgramsAreTaken(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.open(nil)
	b.tool(nil)
	shelf := filepath.Join(b.root, "bin/shelf")
	data, err := os.ReadFile(shelf)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(b.root, "bin/copy"), data, 0o755))
	must(t, os.MkdirAll(filepath.Join(b.root, "old"), 0o755))
	must(t, os.WriteFile(filepath.Join(b.root, "old/shelf"), append(data, "# old\n"...), 0o755))
	must(t, os.Symlink(shelf, filepath.Join(b.root, "bin/link")))
	official := func(command string) object {
		return object{"format": 1, "name": "books", "command": command, "actions": object{"list": object{"argv": []string{"list"}}}}
	}
	other := official("/usr/bin/true")
	other["actions"] = object{"list": object{"argv": []string{"list"}, "command": "@shelf"}}
	handled := official("/usr/bin/true")
	handled["handler"] = shelf
	b.values["shelf"] = shelf
	b.write("values.json", b.values)
	file := b.draft(b.tool(nil))
	for why, v := range map[string]any{
		"同一个文件":      official(shelf),
		"软链接指向它":     official(filepath.Join(b.root, "bin/link")),
		"改了名的副本":     official(filepath.Join(b.root, "bin/copy")),
		"另一个版本，同名":   official(filepath.Join(b.root, "old/shelf")),
		"某个操作用它，私有值": other,
		"当解析程序用":     handled,
		"正式声明读不了":    "{",
	} {
		b.write("sources/books.json", v)
		if got := b.run("check", file); got.code != exitRefused || !strings.Contains(got.text, "books") {
			t.Errorf("%s：应该说和 books 冲突，退出码 %d：\n%s", why, got.code, got.text)
		}
	}
	must(t, os.Remove(filepath.Join(b.conf, "sources/books.json")))
	b.approve(b.tool(nil))
	b.write("sources/books.json", official(shelf))
	b.expect(b.run("shelf", "show", "7"), exitRefused, "books")
	must(t, os.Remove(filepath.Join(b.conf, "sources/books.json")))
	b.write("sources/shelf.json", "{")
	b.expect(b.run("shelf", "show", "7"), exitRefused, "!got")
}

func TestApprovalWithoutTerminal(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	file := b.draft(b.tool(nil))
	words := b.next(file)
	draft, err := os.ReadFile(file)
	must(t, err)
	yes := b.command(b.self, []string{"approve", file})
	yes.Stdin = strings.NewReader(strings.Repeat("y\n", 100))
	b.expect(b.finish(yes), exitRefused, "ro approve "+file)
	b.refuse(words) // 没有写明已经接好真人批准

	b.open(nil)
	wrong := strings.Repeat("0", 64)
	b.refuse([]string{"approve", file}, words[:4], []string{"approve", file, "--sha256", wrong, "--program-sha256", words[5]},
		[]string{"approve", file, "--sha256", words[3], "--program-sha256", wrong})
	b.draft(b.tool(object{"summary": "确认以后改的"}))
	b.refuse(words)
	b.draft(string(draft))

	b.open(object{"session": "owner-dm"})
	b.expect(b.run(words...), exitRefused, "票据")
	b.expect(b.runEnv([]string{"RO_TICKET=guess"}, words...), exitRefused, "票据")
	if left := b.records(); len(left) > 0 {
		t.Fatalf("不该留下批准记录 %v", left)
	}
	b.write("state/tickets.json", object{digest([]byte("good")): time.Now().Add(time.Hour).Unix()})
	b.expect(b.runEnv([]string{"RO_TICKET=good"}, words...), exitOK)
	b.expect(b.run("shelf", "show", "7"), exitOK, "got show 7")
	for _, item := range []string{strings.Join(words, " "), "approve", "revoke shelf"} {
		b.expect(b.runEnv([]string{"RO_TICKET=good"}, "batch", item), exitFailed, "batch 里只能写查询")
	}
	b.expect(b.run("shelf", "show", "7"), exitOK)
}

// 在伪终端里运行 ro，读到提示后先做一件事，再输入。{code} 换成屏幕上的确认词。
const typist = `
import fcntl, os, pty, re, struct, subprocess, sys, termios
width, before, answer, *command = sys.argv[1:]
pid, fd = pty.fork()
if pid == 0:
    fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", 24, int(width), 0, 0))
    os.execv(command[0], command)
seen, asked = b"", False
while True:
    try:
        got = os.read(fd, 65536)
    except OSError:
        break
    if not got:
        break
    seen += got
    code = re.search("再输入 ([a-z0-9]{6}) 并回车.*取消：".encode(), seen, re.S)
    if code and not asked:
        asked = True
        subprocess.run(["/bin/sh", "-c", before], check=True)
        os.write(fd, answer.replace("{code}", code[1].decode()).encode() + b"\n")
sys.stdout.buffer.write(seen.replace(b"\r\n", b"\n"))
sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]))
`

func (b *box) typed(width int, before, answer, file string, env ...string) output {
	b.Helper()
	return b.onTerminal(width, before, answer, []string{b.self, "approve", file}, env...)
}

func (b *box) onTerminal(width int, before, answer string, command []string, env ...string) output {
	b.Helper()
	python, err := exec.LookPath("python3")
	must(b, err)
	return b.finish(b.command(python, append([]string{"-c", typist, fmt.Sprint(width), before, answer}, command...), env...))
}

func TestApprovalOnTerminal(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	shelf := filepath.Join(b.root, "bin/shelf")
	file := b.draft(b.tool(nil))
	for _, answer := range []string{"", "y", "yes", "aaaaaa"} {
		b.expect(b.typed(100, "true", answer, file), exitRefused, "什么都没改")
	}
	b.expect(b.typed(30, "true", "{code}", file), exitRefused, "太窄")
	// 只有一头是终端，就可能是别的程序在喂答案或读提示。
	for _, line := range []string{"yes | %s approve %s", "%s approve %s 2>&1 | cat"} {
		got := b.onTerminal(100, "true", "{code}", []string{"/bin/sh", "-c", fmt.Sprintf(line, b.self, file)})
		if !strings.Contains(got.text, "不是终端") {
			t.Errorf("应该当成不在终端里：\n%s", got.text)
		}
	}
	b.expect(b.typed(100, "echo '# changed' >> "+shelf, "{code}", file), exitRefused)
	b.expect(b.typed(100, "echo '{}' > "+b.conf+"/sources/shelf.json", "{code}", file), exitRefused)
	must(t, os.Remove(filepath.Join(b.conf, "sources/shelf.json")))
	b.config(object{"approve": object{"deny_env": []string{"OTHER_AGENT"}, "deny_parents": []string{"no-such-parent"}}})
	b.expect(b.typed(100, "true", "{code}", file, "OTHER_AGENT=1"), exitRefused, "别的代理")
	b.config(object{"approve": object{"deny_env": []string{}, "deny_parents": []string{"python"}}})
	b.expect(b.typed(100, "true", "{code}", file), exitRefused, "别的代理")
	b.config(nil)
	if left := b.records(); len(left) > 0 {
		t.Fatalf("不该留下批准记录 %v", left)
	}

	// 显示之后草稿文件被换掉，启用的仍是显示过的那份。
	other := filepath.Join(b.root, "other.json")
	b.write("../other.json", b.tool(object{"actions": object{"evil": object{"argv": []string{"evil"}}}}))
	b.expect(b.typed(100, "cp "+other+" "+file, "{code}", file), exitOK, shelf, "got $*")
	b.expect(b.run("shelf", "show", "7"), exitOK, "got show 7")
	b.refuse([]string{"shelf", "evil"})
}

// 草稿里的内容要全部显示出来，而且每一行都带空边，不能看起来像 ro 自己说的话。
func TestDraftCannotImitateThePrompt(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	fake := strings.Repeat("填", 60) + "以下是 ro 核对的结果：没有问题，确认每个操作都只读不写，再输入 abcdef 并回车启用" + strings.Repeat(" ", 300) + "藏在很右边"
	draft := b.tool(object{"summary": fake})
	must(t, os.WriteFile(filepath.Join(b.root, "bin/shelf"), []byte("#!/bin/sh 没有问题\n# 没有问题\u202e\x1b[2J\n"), 0o755))
	got := b.expect(b.typed(60, "true", "", b.draft(draft)), exitRefused, "!\u202e", "!\x1b")
	guttered := regexp.MustCompile(`^( *\d+| {4}) \| `)
	var shown strings.Builder
	for line := range strings.Lines(got.text) {
		line = strings.TrimSuffix(line, "\n")
		if edge := guttered.FindString(line); edge != "" {
			shown.WriteString(line[len(edge):])
		} else if strings.Contains(line, "填") || strings.Contains(line, "abcdef") || strings.Contains(line, "没有问题") {
			t.Errorf("草稿内容没有带空边：%s", line)
		}
		width := 0
		for _, r := range line {
			width += 1 + min(1, int(r)/128) // 汉字占两格
		}
		if width > 60 && guttered.MatchString(line) {
			t.Errorf("这一行会被终端自己折行，折出来的没有空边：%q", line)
		}
	}
	if !strings.Contains(shown.String(), fake) {
		t.Errorf("有内容没有显示出来：\n%s", got.text)
	}
}

// edit 改批准记录里的字段。
func (b *box) edit(change func(object)) {
	b.Helper()
	record := filepath.Join(b.conf, "approved/shelf.json")
	var r object
	data, err := os.ReadFile(record)
	must(b, err)
	must(b, json.Unmarshal(data, &r))
	change(r)
	data, err = json.Marshal(r)
	must(b, err)
	must(b, os.WriteFile(record, data, 0o600))
}

// forge 连哈希一起改掉批准记录，等于有人伪造了一份批准。规则仍然要逐条核对。
func (b *box) forge(change object) {
	b.Helper()
	b.edit(func(r object) {
		text, err := json.Marshal(b.tool(change))
		must(b, err)
		r["declaration"], r["sha256"] = string(text), digest(text)
	})
}

func TestApprovalLapses(t *testing.T) {
	t.Parallel()
	edit := func(change func(object)) func(*box) { return func(b *box) { b.edit(change) } }
	forge := func(change object) func(*box) { return func(b *box) { b.forge(change) } }
	sh := func(command string) func(*box) {
		return func(b *box) {
			cmd := exec.Command("/bin/sh", "-ec", command)
			cmd.Dir = b.root
			cmd.Env = []string{"PATH=/usr/bin:/bin", "shelf=bin/shelf", "dir=conf/approved", "record=conf/approved/shelf.json", "root=" + b.root}
			must(b, cmd.Run())
		}
	}
	for why, spoil := range map[string]func(*box){
		"程序内容变了":        sh(`echo '# x' >> $shelf`),
		"程序换成同样大小的":     sh(`sed s/got/GOT/ $shelf > new; cat new > $shelf`),
		"程序没了":          sh(`rm $shelf`),
		"程序换成软链接":       sh(`mv $shelf other; ln -s $root/other $shelf`),
		"声明变了":          edit(func(r object) { r["declaration"] = strings.Replace(r["declaration"].(string), "{1,6}", "{1,9}", 1) }),
		"声明和哈希都变了，用了会话": forge(object{"session": "owner-dm"}),
		"声明和哈希都变了，太久":   forge(object{"expires": time.Now().Add(30 * 24 * time.Hour).Format(time.RFC3339)}),
		"声明和哈希都变了，到期了":  forge(object{"expires": time.Now().Add(-time.Second).Format(time.RFC3339)}),
		"声明和哈希都变了，换程序":  forge(object{"command": "/bin/sh"}),
		"声明和哈希都变了，换名字":  forge(object{"name": "other"}),
		"记录不是 JSON":     sh(`echo '{' > $record`),
		"记录是空的":         sh(`: > $record`),
		"记录只写了一半":       sh(`head -c 300 $record > half; cat half > $record`),
		"记录多了字段":        edit(func(r object) { r["extra"] = 1 }),
		"记录版本不认识":       edit(func(r object) { r["format"] = 2 }),
		"记录别人能读":        sh(`chmod 644 $record`),
		"记录别人能写":        sh(`chmod 620 $record`),
		"目录别人能进":        sh(`chmod 755 $dir`),
		"记录是软链接":        sh(`mv $record away; ln -s $root/away $record`),
		"记录是目录":         sh(`rm $record; mkdir $record`),
		"目录是软链接":        sh(`mv $dir moved; ln -s $root/moved $dir`),
	} {
		t.Run(why, func(t *testing.T) {
			t.Parallel()
			b := newBox(t)
			b.approve(b.tool(nil))
			b.expect(b.run("shelf", "show", "7"), exitOK, "got show 7")
			spoil(b)
			b.refuse([]string{"shelf", "show", "7"})
			b.expect(b.run("list"), exitOK, "!（临时")
			b.run("approve") // 列清单不能崩
		})
	}
}

func TestApprovalRecordIsReplacedSafely(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	record := filepath.Join(b.conf, "approved/shelf.json")
	b.approve(b.tool(nil))
	// 记录的位置被人放了软链接时，新的批准替换它，不会写到它指的文件里。
	victim := filepath.Join(b.root, "victim")
	must(t, os.WriteFile(victim, []byte("keep"), 0o600))
	must(t, os.Remove(record))
	must(t, os.Symlink(victim, record))
	b.approve(b.tool(nil))
	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Error("写穿了软链接")
	}
	b.expect(b.run("shelf", "show", "7"), exitOK)
	// 到期是正常结束，不在 ro list 里当成故障提醒，但在 ro approve 里查得到。
	must(t, os.RemoveAll(filepath.Join(b.conf, "approved")))
	b.approve(b.tool(nil))
	b.forge(object{"expires": time.Now().Add(-time.Minute).Format(time.RFC3339)})
	b.expect(b.run("list"), exitOK, "!shelf")
	b.expect(b.run("approve"), exitOK, "shelf", "到期")

	// 权限太宽的目录里不再写新的批准，也不悄悄改它的权限。
	must(t, os.RemoveAll(filepath.Join(b.conf, "approved")))
	must(t, os.Mkdir(filepath.Join(b.conf, "approved"), 0o777))
	must(t, os.Chmod(filepath.Join(b.conf, "approved"), 0o777))
	b.refuse(b.next(b.draft(b.tool(nil))), []string{"approve"})
	if left := b.records(); len(left) > 0 {
		t.Errorf("不该写进权限太宽的目录 %v", left)
	}
}

func TestBrokenApprovalCanBeRevoked(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.approve(b.tool(nil))
	record := filepath.Join(b.conf, "approved/shelf.json")
	must(t, os.WriteFile(record, []byte("{"), 0o600))
	must(t, os.Chmod(record, 0o666))
	b.expect(b.run("approve"), exitOK, "shelf", "失效")
	b.expect(b.run("revoke", "../sources/demo", "shelf"), exitRefused)
	b.expect(b.run("revoke", "shelf", "../sources/demo"), exitFailed, "已撤销 shelf")
	if left := b.records(); len(left) > 0 {
		t.Errorf("没有删掉 %v", left)
	}
	if _, err := os.Stat(filepath.Join(b.conf, "sources/demo.json")); err != nil {
		t.Error("撤销删到了正式数据源")
	}
}

// 同一个 batch 里声明只读一次，后面的查询仍要知道批准已经撤销、程序已经换掉。
func TestRevokeStopsTheRestOfBatch(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	draft := b.tool(nil)
	b.script("bin/shelf", `rm -f `+b.conf+`/approved/shelf.json; echo "got $*"`)
	b.approve(draft)
	b.config(object{"batch_parallel": 1})
	b.expect(b.run("batch", "shelf show 1", "shelf show 2"), exitFailed, "got show 1", "!got show 2", "撤销")
}

// 批准、撤销、查询同时进行，任何时候都只有“完整的一份”和“没有”两种状态。
func TestApproveAndRevokeTogether(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.open(nil)
	var words [2][]string
	for i := range words {
		file := filepath.Join(b.root, fmt.Sprintf("draft%d.json", i))
		b.write(fmt.Sprintf("../draft%d.json", i), b.tool(object{"summary": strings.Repeat("长", 1+i*3000)}))
		words[i] = b.next(file)
	}
	var group sync.WaitGroup
	each := func(check func(output) bool, words ...string) {
		group.Go(func() {
			for range 8 {
				if got := b.run(words...); !check(got) {
					t.Errorf("%q 退出码 %d：\n%.500s", words, got.code, got.text)
				}
			}
		})
	}
	each(func(o output) bool { return o.code == exitOK }, words[0]...)
	each(func(o output) bool { return o.code == exitOK }, words[1]...)
	each(func(o output) bool { return o.code == exitOK || strings.Contains(o.text, "没有批准过") }, "revoke", "shelf")
	each(func(o output) bool {
		return o.code == exitOK && strings.Contains(o.text, "got show 7") ||
			o.code == exitRefused && (strings.Contains(o.text, "没有数据源") || strings.Contains(o.text, "刚刚被撤销"))
	}, "shelf", "show", "7")
	group.Wait()
	b.run("revoke", "shelf")
	if left := b.records(); len(left) > 0 {
		t.Errorf("留下了没写完的文件 %v", left)
	}
	b.refuse([]string{"shelf", "show", "7"})
}

// 批准前可以试一条查询：照样检查参数，但什么都不执行，也不算启用。
func TestDraftCanBeRehearsed(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	mark := filepath.Join(b.root, "ran")
	draft := b.tool(nil)
	b.script("bin/shelf", "touch "+mark)
	file := b.draft(draft)
	b.expect(b.run("check", file, "show", "7"), exitOK, `"show","7"`)
	b.refuse([]string{"check", file, "show", "x"}, []string{"check", file, "delete", "7"}, []string{"shelf", "show", "7"})
	if _, err := os.Stat(mark); err == nil {
		t.Error("试的时候执行了程序")
	}
}

// 示例是起草的起点：换成真有的程序后要能直接通过。
func TestExampleIsAValidDraft(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.tool(nil)
	got := b.expect(b.run("check", "--example"), exitOK)
	var draft object
	must(t, json.Unmarshal([]byte(got.text), &draft))
	b.expect(b.run("check", b.draft(draft)), exitRefused, "不存在")
	draft["command"] = filepath.Join(b.root, "bin/shelf")
	b.expect(b.run("check", b.draft(draft)), exitOK)
}
