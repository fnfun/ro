package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// session 说明怎样认出一种会话。票据由外部的接入插件签发，核心只检查。
type session struct {
	Env         string   `json:"env"`          // 放票据的环境变量
	Tickets     string   `json:"tickets"`      // 票据文件：{"票据的 sha256": 到期的 Unix 秒数}
	DenyEnv     []string `json:"deny_env"`     // 有这些环境变量就不是本会话
	DenyParents []search `json:"deny_parents"` // 上级进程的命令行命中就不是本会话

	Sources map[string]string `json:"sources"` // 在本会话里，左边的数据源改用右边那份声明
}

func (s session) problem() error {
	if !envName.MatchString(s.Env) || s.Tickets == "" {
		return errors.New("要写 env 和 tickets")
	}
	// 票据会被子进程继承，所以“怎么认出别的代理”必须写明；确实不需要就写 []。
	if s.DenyEnv == nil || s.DenyParents == nil {
		return errors.New("要写 deny_env 和 deny_parents，不需要就写 []")
	}
	return nil
}

// separate 要求每份替换用的声明只替换一个数据源，否则说不清它是谁的。
func separate(sessions map[string]session) error {
	used := map[string]bool{}
	for _, s := range sessions {
		for from, to := range s.Sources {
			if !sourceName.MatchString(from) || !sourceName.MatchString(to) || used[to] {
				return fmt.Errorf("sources 里的 %s: %s 不对：名字写错了，或者 %s 已经替换了别的", from, to, to)
			}
			used[to] = true
		}
	}
	for _, s := range sessions {
		for from := range s.Sources {
			if used[from] {
				return fmt.Errorf("sources 里的 %s 自己就是替换别人用的", from)
			}
		}
	}
	return nil
}

// choose 说明这次该用哪份声明。只看票据在哪种会话的文件里，过期的也算：
// 过期的由后面的会话检查拒绝，不会退回去用原来那份。
func (a *app) choose(name string) string {
	for _, key := range slices.Sorted(maps.Keys(a.Sessions)) {
		s := a.Sessions[key]
		if other := s.Sources[name]; other != "" {
			if _, why := a.ticket(s); why == "" {
				return other
			}
		}
	}
	return name
}

// place 核对替换用的声明，并让它用被替换的名字：agent 只需要知道一个名字，照着提示写才不会错。
func (a *app) place(s *source) error {
	for key, sess := range a.Sessions {
		for from, to := range sess.Sources {
			if to != s.Name {
				continue
			}
			if s.Session != key { // 不写就谁都能用了
				return refuse("声明 %s 不可用：它在 %s 会话里替换 %s，session 要写 %s", to, key, from, key)
			}
			s.Name = from
			return nil
		}
	}
	return nil
}

func (a *app) isTicket(env string) bool {
	for _, s := range a.Sessions {
		if s.Env == env {
			return true
		}
	}
	return false
}

func (a *app) inSession(src *source) error {
	if why := a.outside(src.Session); why != "" {
		return refuse("%s 只能在 %s 会话里用：%s。不要换别的方式读", src.Name, src.Session, why)
	}
	return nil
}

// foreign 看现在是不是在这些环境变量或上级进程代表的程序里，返回原因。
func (a *app) foreign(env []string, commands []search) string {
	for _, k := range env {
		if _, found := os.LookupEnv(k); found {
			return "现在是在别的代理里（有环境变量 " + k + "）"
		}
	}
	if len(commands) == 0 {
		return ""
	}
	parents, err := a.parents()
	if err != nil {
		return "查不到上级进程，没法确认"
	}
	for _, command := range parents {
		for _, deny := range commands {
			if deny.MatchString(command) {
				return "现在是在别的代理里（看上级进程）"
			}
		}
	}
	return ""
}

// outside 说明为什么现在不在这种会话里；在就返回空。
func (a *app) outside(name string) string {
	s := a.Sessions[name]
	if why := a.foreign(s.DenyEnv, s.DenyParents); why != "" {
		return why
	}
	until, why := a.ticket(s)
	if why == "" && until <= float64(time.Now().Unix()) {
		why = "票据已过期，重新执行一次命令"
	}
	return why
}

// ticket 在票据文件里找现在这张票据，返回到期时间，或者为什么没有。
func (a *app) ticket(s session) (until float64, why string) {
	ticket := os.Getenv(s.Env)
	if ticket == "" {
		return 0, "这里没有会话票据"
	}
	path := s.Tickets
	if !filepath.IsAbs(path) {
		path = filepath.Join(a.Conf, path)
	}
	var tickets map[string]float64
	data, err := os.ReadFile(path)
	if err != nil || decode(data, &tickets) != nil {
		return 0, "票据文件读不了"
	}
	until, known := tickets[digest([]byte(ticket))]
	if !known {
		return 0, "票据不对"
	}
	return until, ""
}

// parentCommands 返回从父进程一直到最上层的命令行。链条断了就报错，由调用方按不通过处理。
func parentCommands() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "pid=,ppid=,command=")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return chain(string(out), os.Getpid())
}

func chain(table string, self int) ([]string, error) {
	type process struct {
		parent  int
		command string
	}
	all := map[int]process{}
	for line := range strings.Lines(table) {
		pid, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		ppid, command, _ := strings.Cut(strings.TrimSpace(rest), " ")
		id, err1 := strconv.Atoi(pid)
		parent, err2 := strconv.Atoi(ppid)
		if err1 == nil && err2 == nil {
			all[id] = process{parent, strings.TrimSpace(command)}
		}
	}
	var commands []string
	for pid := self; pid > 1; {
		p, found := all[pid]
		if !found {
			return nil, errors.New("上级进程的链条不完整")
		}
		delete(all, pid)
		if pid != self {
			commands = append(commands, p.command)
		}
		pid = p.parent
	}
	return commands, nil
}
