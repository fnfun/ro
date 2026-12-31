package core

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// server 是一个语言服务器（LSP），例如 gopls。它加载一个项目要几秒，所以一次调用里只启动一次，
// 调用结束就关掉。解析程序不直接碰它，每个请求都由核心按声明检查后转发。
type server struct {
	*job
	in     io.WriteCloser
	out    *bufio.Reader
	n      int
	hello  jsontext.Value // initialize 的结果
	errors []string       // 它主动报的错，例如项目加载不了
	stop   time.Time
	own    bool
	why    capped
	dead   *result // 已经退出，之后的请求都拿到这个结果，不会反复重启
}

// servers 是一次调用里开着的语言服务器，按启动命令区分。
type servers map[string]*server

func (open servers) close() {
	for _, s := range open {
		if s.dead == nil {
			s.Process.Kill()
			s.wait()
		}
	}
}

// message 是 JSON-RPC 的一条消息，请求、回复和通知都用它。
type message struct {
	Version string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id,omitzero"`
	Method  string         `json:"method,omitzero"`
	Params  jsontext.Value `json:"params,omitzero"`
	Result  jsontext.Value `json:"result,omitzero"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error,omitzero"`
}

// consult 把一个请求转给语言服务器，没开就先开。Stdout 是结果的 JSON，Stderr 是它到目前为止报过的错。
func (a *app) consult(open servers, c *call, end time.Time) (*result, error) {
	dir, params := c.args[c.act.LSP][0], []byte(c.args["params"][0])
	if err := confined(params, dir); err != nil {
		return nil, refuse("解析程序请求了不允许的查询：%s 的 params %v", c.title(), err)
	}
	cmd, env := a.command(c)
	key := strings.Join(append(append([]string{c.name}, cmd.Args...), env...), "\x00")
	s := open[key]
	if s == nil {
		s = &server{}
		s.stop, s.own = c.act.limit(end)
		var err error
		if s.in, err = cmd.StdinPipe(); err != nil {
			return nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		s.out, cmd.Stderr = bufio.NewReader(out), &s.why
		if s.job, err = a.start(cmd, env, s.stop); err != nil {
			return nil, err
		}
		open[key] = s
		root := (&url.URL{Scheme: "file", Path: dir}).String()
		hello, _ := json.Marshal(map[string]any{"processId": nil, "rootUri": root, "workspaceFolders": []any{map[string]string{"uri": root, "name": "project"}},
			"capabilities": map[string]any{"textDocument": map[string]any{"callHierarchy": map[string]any{}}}})
		got, err := s.ask("initialize", hello)
		if err != nil || got.Error != nil {
			return s.broken(c, err)
		}
		s.hello = got.Result
		s.send(message{Method: "initialized", Params: jsontext.Value("{}")})
	}
	if s.dead != nil {
		return s.dead, nil
	}
	method := c.sent("method")[0]
	if method == "initialize" { // 核心已经做过，直接给结果，里面有服务器的版本
		return s.result(0, string(s.hello)), nil
	}
	got, err := s.ask(method, params)
	if err != nil {
		return s.broken(c, err)
	}
	if got.Error != nil { // 例如光标不在一个名字上，服务器还能接着用
		r := s.result(1, "")
		r.Stderr = strings.TrimSpace(got.Error.Message + "\n" + r.Stderr)
		return r, nil
	}
	return s.result(0, string(got.Result)), nil
}

func (s *server) result(exit int, out string) *result {
	return &result{Type: "result", Exit: exit, Stdout: out, Stderr: strings.Join(s.errors, "\n")}
}

// broken 是服务器到时间被中止，或自己退出了。
func (s *server) broken(c *call, err error) (*result, error) {
	switch {
	case !time.Now().Before(s.stop) && s.own:
		return c.act.late(), nil
	case !time.Now().Before(s.stop):
		return nil, errTimeout
	}
	s.Process.Kill()
	s.wait()
	why := strings.Join(append(s.errors, strings.TrimSpace(text(s.why.buf))), "\n")
	s.dead = &result{Type: "result", Exit: -1, Stderr: strings.TrimSpace(fmt.Sprintf("语言服务器没有正常工作：%v\n%s", err, why))}
	return s.dead, nil
}

func (s *server) send(m message) {
	m.Version = "2.0"
	line, err := json.Marshal(m)
	if err == nil { // 写不进去说明它已经退出，下面读的时候会发现
		fmt.Fprintf(s.in, "Content-Length: %d\r\n\r\n%s", len(line), line)
	}
}

// ask 发一个请求并等到它的回复。服务器中途反过来要的东西一律不给：配置是空的，改文件的请求回答没有改。
func (s *server) ask(method string, params []byte) (*message, error) {
	s.n++
	id := jsontext.Value(strconv.Itoa(s.n))
	s.send(message{ID: id, Method: method, Params: params})
	for {
		m, err := s.read()
		switch {
		case err != nil:
			return nil, err
		case m.Method == "" && string(m.ID) == string(id):
			return m, nil
		case m.Method != "" && m.ID != nil:
			s.send(message{ID: m.ID, Result: decline(m)})
		case m.Method == "window/showMessage":
			var said struct {
				Type    int    `json:"type"`
				Message string `json:"message"`
			}
			if json.Unmarshal(m.Params, &said) == nil && said.Type == 1 {
				s.errors = append(s.errors, said.Message)
			}
		}
	}
}

func decline(m *message) jsontext.Value {
	switch m.Method {
	case "workspace/applyEdit":
		return jsontext.Value(`{"applied":false}`)
	case "workspace/configuration":
		var asked struct {
			Items []jsontext.Value `json:"items"`
		}
		json.Unmarshal(m.Params, &asked)
		none, _ := json.Marshal(make([]*int, len(asked.Items)))
		return none
	}
	return jsontext.Value("null")
}

func (s *server) read() (*message, error) {
	size := 0
	for {
		line, err := s.out.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if line = strings.TrimSpace(line); line == "" {
			break
		}
		if name, v, _ := strings.Cut(line, ":"); strings.EqualFold(name, "Content-Length") {
			if size, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
				return nil, err
			}
		}
	}
	if size <= 0 || size > rawLimit {
		return nil, errors.New("消息长度不对，或者太长")
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(s.out, body); err != nil {
		return nil, err
	}
	m := &message{}
	return m, json.Unmarshal(body, m, jsontext.AllowInvalidUTF8(true))
}

// confined 确认请求里提到的文件都在 dir 里，包括经软链接到达的。
func confined(params []byte, dir string) error {
	var v map[string]any
	if json.Unmarshal(params, &v) != nil {
		return errors.New("不是 JSON 对象")
	}
	var walk func(key string, v any) error
	walk = func(key string, v any) error {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				if err := walk(k, x); err != nil {
					return err
				}
			}
		case []any:
			for _, x := range v {
				if err := walk(key, x); err != nil {
					return err
				}
			}
		case string:
			if !strings.HasSuffix(strings.ToLower(key), "uri") && !strings.Contains(v, "://") {
				return nil
			}
			u, err := url.Parse(v)
			if err != nil || u.Scheme != "file" || u.Host != "" || !within(existing(u.Path), dir) {
				return errors.New("提到了范围外的文件")
			}
		}
		return nil
	}
	return walk("", v)
}
