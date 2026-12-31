// Package core 是 ro 的核心：读声明、检查、执行、清理输出。边界和约定见 docs/DESIGN.md。
package core

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Run 执行一次命令，返回退出码。
func Run(h Host, words []string) int {
	if len(words) == 1 && (words[0] == "version" || words[0] == "--version") {
		emit(os.Stdout, version()) // 配置坏了也要能看
		return 0
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	// 接住 SIGPIPE 但不理会：解析程序不读输入就退出时也会收到，不该因此中止别的查询。
	// 自己的输出写不出去由 emit 处理。
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	go func() {
		sig := <-stop
		killAll()
		os.Exit(128 + int(sig.(syscall.Signal)))
	}()
	a, err := load(h)
	if err != nil {
		return show(fault(err), noteLimit)
	}
	if len(words) == 0 {
		words = []string{"help"}
	}
	rest := words[1:]
	switch words[0] {
	case "help", "--help", "-h":
		emit(os.Stdout, a.overview())
	case "list":
		if len(rest) > 0 {
			return show(fault(refuse("ro list 不带参数。看一个数据源的细节用 ro <数据源> --help")), noteLimit)
		}
		emit(os.Stdout, a.catalog())
	case "batch":
		return a.batch(rest)
	case "plan":
		return show(a.plan(rest), a.MaxOutput)
	case "check":
		return show(a.check(rest), 1<<20) // 最后几行是下一步的命令，不能截掉
	case "approve":
		return show(a.approve(rest), a.MaxOutput)
	case "revoke":
		return show(a.revoke(rest), a.MaxOutput)
	default:
		r, limit := a.run(words, time.Now().Add(time.Hour))
		return show(r, limit)
	}
	return 0
}

// version 取自 Go 编译时写进程序的信息：标签、提交，以及有没有未提交的改动。
func version() string {
	info, found := debug.ReadBuildInfo()
	if !found {
		return "ro 版本未知\n"
	}
	commit := "未知"
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			commit = s.Value
		}
	}
	return fmt.Sprintf("ro %s\n提交 %s\n%s %s/%s\n", info.Main.Version, commit, info.GoVersion, runtime.GOOS, runtime.GOARCH)
}

// show 打印结果。拒绝走标准错误，其余走标准输出。
func show(r answer, limit int) int {
	to := os.Stdout
	if r.state == refused {
		to = os.Stderr
	}
	emit(to, r.render(limit)+"\n")
	return exits[r.state]
}

// emit 打印一段内容。读的一方已经走了（如 `ro … | head`）就结束所有底层程序再退出。
func emit(to *os.File, s string) {
	if _, err := to.WriteString(s); err != nil {
		killAll()
		os.Exit(128 + int(syscall.SIGPIPE))
	}
}

// run 执行一条查询，返回结果和这个数据源的输出上限。
func (a *app) run(words []string, end time.Time) (answer, int) {
	if n := len(words); n > 1 && words[n-1] == "--help" {
		if text, found, err := a.help(words[0], strings.Join(words[1:n-1], " ")); err != nil {
			return fault(err), noteLimit
		} else if found {
			return answer{state: hit, body: text}, a.MaxOutput
		}
	}
	c, err := a.resolve(words)
	if err != nil {
		return fault(err), noteLimit
	}
	if own := time.Now().Add(time.Duration(c.src.Timeout) * time.Second); own.Before(end) {
		end = own
	}
	for _, need := range c.src.Needs {
		if err := a.ready[need](); err != nil {
			return fault(err), noteLimit
		}
	}
	perform := a.direct
	if c.act.Handled {
		perform = a.handle
	}
	r, err := perform(c, end)
	if err != nil {
		r = fault(err)
	} else {
		r.masked = c.src.OwnMask && c.act.Handled
	}
	return r, c.src.MaxOutput
}

// direct 执行一次底层程序，原样返回它的输出。
func (a *app) direct(c *call, end time.Time) (answer, error) {
	r, err := a.execute(c, end)
	if err != nil {
		return answer{}, err
	}
	out := answer{state: hit, body: strings.TrimRight(r.Stdout, "\n"), stderr: strings.TrimRight(r.Stderr, "\n")}
	silent := out.body == "" && out.stderr == ""
	meaning := c.act.Exits[r.Exit]
	switch {
	case silent && slices.Contains(c.act.EmptyExit, r.Exit):
		out.state = empty
	case silent && meaning != "":
		out.body = meaning
	case meaning != "" && r.Exit != 0 && !r.Truncated:
		out.note = meaning
	case r.Exit < 0:
		out.state, out.note = failed, "程序被信号结束"
	case r.Exit != 0:
		out.state, out.note = failed, fmt.Sprintf("退出码 %d", r.Exit)
	case r.Truncated:
		out.state, out.note = incomplete, "原始输出太长，只读了开头一部分。请缩小范围再查"
	case silent:
		out.state = empty
	case out.body == "" && c.act.EmptyErr != nil && c.act.EmptyErr.MatchString(out.stderr): // 程序正常结束，只说了一句没有
		out.state, out.note, out.stderr = empty, out.stderr, ""
	}
	if len(c.assumed) > 0 { // 例如默认只取最后几百行，不说清楚就会被当成全部
		out.note = strings.TrimPrefix(out.note+"\n[默认] 没有写，自动加上了 "+strings.Join(c.assumed, "、"), "\n")
	}
	return out, nil
}

// plan 只检查，打印将要启动的命令，不执行。
func (a *app) plan(words []string) answer {
	c, err := a.resolve(words)
	if err != nil {
		return fault(err)
	}
	argv := []string{c.src.Handler}
	if !c.act.Handled {
		argv = a.argv(c)
	}
	line, err := json.Marshal(argv)
	if err != nil {
		return fault(err)
	}
	return answer{state: hit, body: string(line)}
}
