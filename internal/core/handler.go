package core

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// request 是核心发给解析程序的第一行：agent 的这次调用，已经检查过。
type request struct {
	Type    string              `json:"type"`
	Action  string              `json:"action"`
	Args    map[string][]string `json:"args"`
	Options map[string][]string `json:"options"`
}

// reply 是解析程序发回来的一行：run 请核心执行一次查询，runs 是同时执行几次，done 给出最终结果。
type reply struct {
	Type string `json:"type"`
	query
	Runs   []query `json:"runs"`
	Status string  `json:"status"`
	Text   string  `json:"text"`
	Note   string  `json:"note"`
}

type query struct {
	Action string   `json:"action"`
	Args   []string `json:"args"`
}

var errBroken = errors.New("解析程序没有按约定返回")

// handle 启动解析程序并陪它跑完，最后连同它留下的进程一起结束。
func (a *app) handle(c *call, end time.Time) (answer, error) {
	cmd := exec.Command(c.src.Handler)
	in, err := cmd.StdinPipe()
	if err != nil {
		return answer{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return answer{}, err
	}
	var complaint capped
	cmd.Stderr = &complaint
	j, err := a.start(cmd, a.env(c.src), end)
	if err != nil {
		return answer{}, err
	}
	r, err := a.converse(c, in, out, end)
	in.Close()
	late := !time.Now().Before(end)
	if err == errBroken { // 等一下，好拿到它完整的报错
		time.AfterFunc(lingerer, func() { cmd.Process.Kill() })
	} else {
		cmd.Process.Kill()
	}
	j.wait()
	if err == errBroken {
		if late {
			return answer{}, errTimeout
		}
		if said := strings.TrimSpace(text(complaint.buf)); said != "" {
			err = fmt.Errorf("%w：%s", err, said)
		}
	}
	return r, err
}

// converse 逐行对话。解析程序要查什么都只能提请求，由核心按同一份声明检查后执行。
func (a *app) converse(c *call, in io.Writer, out io.Reader, end time.Time) (answer, error) {
	send := func(v any) { // 写失败说明对方已经退出，下面读的时候会发现
		if json.MarshalWrite(in, v) == nil {
			io.WriteString(in, "\n")
		}
	}
	send(request{"call", c.name, c.args, c.options})
	lines := bufio.NewReader(io.LimitReader(out, 2*rawLimit))
	open := servers{}
	defer open.close()
	for runs := 0; ; {
		line, err := lines.ReadBytes('\n')
		var m reply
		if err != nil || decode(line, &m) != nil {
			return answer{}, errBroken
		}
		if m.Type == "done" {
			return m.answer()
		}
		wanted := m.Runs
		if m.Type == "run" {
			wanted = []query{m.query}
		} else if m.Type != "runs" || len(wanted) == 0 {
			return answer{}, errBroken
		}
		calls := make([]*call, len(wanted))
		for i, q := range wanted { // 全部检查过才开始执行，有一个不允许就一个也不跑
			act := c.src.Actions[q.Action]
			if act != nil && act.Handled {
				return answer{}, errBroken
			}
			if act == nil {
				return answer{}, refuse("解析程序请求了没声明的操作 %s", q.Action)
			}
			if act.LSP == "" { // 对语言服务器的请求不启动新程序，由限时管
				runs++
			}
			if runs > a.HandlerRuns {
				return answer{}, errBroken
			}
			if calls[i], err = a.bind(c.src, q.Action, q.Args); err != nil {
				return answer{}, refuse("解析程序请求了不允许的查询：%v", err)
			}
		}
		results, err := a.together(calls, open, end)
		if err != nil {
			return answer{}, err
		}
		for _, r := range results {
			send(r)
		}
	}
}

// together 同时执行几次查询，结果按请求的顺序排。对语言服务器的请求按顺序一个个来。
func (a *app) together(calls []*call, open servers, end time.Time) ([]*result, error) {
	results, errs := make([]*result, len(calls)), make([]error, len(calls))
	slots := make(chan bool, a.BatchParallel)
	var all sync.WaitGroup
	for i, c := range calls {
		if c.act.LSP != "" {
			continue
		}
		all.Go(func() {
			slots <- true
			results[i], errs[i] = a.execute(c, end)
			if errors.Is(errs[i], errStart) { // 例如没有装，只算这一次没查成，解析程序可以换别的办法
				results[i], errs[i] = &result{Type: "result", Exit: 127, Stderr: errs[i].Error()}, nil
			}
			<-slots
		})
	}
	for i, c := range calls {
		if c.act.LSP != "" {
			results[i], errs[i] = a.consult(open, c, end)
		}
	}
	all.Wait()
	return results, errors.Join(errs...)
}

// answer 把 done 变成结果。说法自相矛盾（例如报 ok 却没有内容）按没有遵守约定处理，不猜。
func (m reply) answer() (answer, error) {
	r := answer{state: state(m.Status), body: strings.TrimRight(m.Text, "\n"), note: m.Note}
	valid := slices.Contains([]state{hit, empty, incomplete, failed, refused}, r.state)
	switch r.state {
	case hit:
		valid = r.body != ""
	case empty:
		valid = r.body == ""
	case incomplete, failed:
		valid = r.note != ""
	case refused: // 参数写法不对，例如组合起来没有意义，声明里的规则表达不了
		valid = r.note != "" && r.body == ""
	}
	if !valid {
		return answer{}, errBroken
	}
	return r, nil
}
