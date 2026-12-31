package core

import (
	"bytes"
	"encoding"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Host 是运行环境。由 main 决定，不受命令行参数和环境变量影响。
type Host struct {
	Conf string // 配置目录
	Home string // 主目录，也传给底层程序
	User string
}

// config 是 config.json。每一项都可以不写。
type config struct {
	Path          string             `json:"path"`
	Timeout       int                `json:"timeout"`
	MaxOutput     int                `json:"max_output"`
	BatchItems    int                `json:"batch_items"`
	BatchParallel int                `json:"batch_parallel"`
	BatchSeconds  int                `json:"batch_seconds"`
	HandlerRuns   int                `json:"handler_runs"`
	Sessions      map[string]session `json:"sessions"`
	Checks        map[string]check   `json:"checks"`
	Approve       consent            `json:"approve"`
}

type app struct {
	Host
	config
	values  map[string]jsontext.Value // values.json：声明里用 @名字 引用的私有值
	sources sync.Map                  // 已经读过的声明，batch 里同一份只读一遍
	ready   map[string]func() error   // 前置检查，一次运行里每项只做一遍
	parents func() ([]string, error)  // 上级进程的命令行，一次运行里只查一遍
	draft   bool                      // 正在检查临时适配，不能用私有值
}

// refusal 表示规则不允许，和执行失败是两回事。
type refusal string

func (r refusal) Error() string { return string(r) }

func refuse(format string, a ...any) error { return refusal(fmt.Sprintf(format, a...)) }

func load(h Host) (*app, error) {
	a := &app{Host: h, config: config{
		Path: "/usr/bin:/bin:/usr/sbin:/sbin", Timeout: 60, MaxOutput: 16000,
		BatchItems: 12, BatchParallel: 6, BatchSeconds: 80, HandlerRuns: 20,
	}}
	for name, into := range map[string]any{"config.json": &a.config, "values.json": &a.values} {
		data, err := os.ReadFile(filepath.Join(h.Conf, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = written(data, into)
		}
		if err != nil {
			return nil, refuse("配置 %s 不可用，所有查询都停用：%v", name, err)
		}
	}
	if err := a.config.problem(); err != nil {
		return nil, refuse("配置 config.json 不可用，所有查询都停用：%v", err)
	}
	a.ready = map[string]func() error{}
	for name, c := range a.Checks {
		a.ready[name] = sync.OnceValue(func() error { return c.probe(name) })
	}
	a.parents = sync.OnceValues(parentCommands)
	return a, nil
}

func (c *config) problem() error {
	for name, n := range map[string]int{"timeout": c.Timeout, "max_output": c.MaxOutput, "batch_items": c.BatchItems,
		"batch_parallel": c.BatchParallel, "batch_seconds": c.BatchSeconds, "handler_runs": c.HandlerRuns} {
		if n <= 0 {
			return fmt.Errorf("%s 要大于 0", name)
		}
	}
	for _, dir := range filepath.SplitList(c.Path) {
		if !filepath.IsAbs(dir) {
			return errors.New("path 里只能写绝对路径")
		}
	}
	for name, s := range c.Sessions {
		if err := s.problem(); err != nil {
			return fmt.Errorf("会话 %s：%w", name, err)
		}
	}
	if err := separate(c.Sessions); err != nil {
		return err
	}
	for name, k := range c.Checks {
		if err := k.problem(); err != nil {
			return fmt.Errorf("前置检查 %s：%w", name, err)
		}
	}
	if _, ok := c.Sessions[c.Approve.Session]; c.Approve.Session != "" && !ok {
		return fmt.Errorf("approve：sessions 里没有会话 %s", c.Approve.Session)
	}
	if c.Approve.Session != "" && !c.Approve.WithoutTerminal {
		return errors.New("approve：session 只在 without_terminal 为 true 时有用")
	}
	return nil
}

// decode 严格解析：不认识的字段、重复字段、大小写不对、非法 UTF-8、多余内容都是错误。
func decode(data []byte, into any) error {
	err := json.Unmarshal(data, into, json.RejectUnknownMembers(true))
	var at jsontext.Pointer
	var sem *json.SemanticError
	var syn *jsontext.SyntacticError
	why := "格式不对"
	switch {
	case err == nil:
		return nil
	case errors.As(err, &sem):
		at = sem.JSONPointer
		if errors.Is(err, json.ErrUnknownName) {
			why = "不认识的字段"
		} else if want := shape(sem.GoType); want != "" {
			why = "要写成" + want
		} else if sem.Err != nil {
			why += "，" + sem.Err.Error()
		}
	case errors.As(err, &syn):
		at = syn.JSONPointer
		if errors.Is(err, jsontext.ErrDuplicateName) {
			why = "字段重复"
		} else {
			why = fmt.Sprintf("第 %d 行附近不是合法的 JSON", 1+bytes.Count(data[:min(int(syn.ByteOffset), len(data))], []byte("\n")))
		}
	}
	if at == "" {
		at = "整份内容"
	}
	return fmt.Errorf("%s %s", at, why)
}

// shape 用写 JSON 的人看得懂的话说明一个字段该是什么。
func shape(t reflect.Type) string {
	if t == nil {
		return ""
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if reflect.PointerTo(t).Implements(reflect.TypeFor[encoding.TextUnmarshaler]()) { // 正则
		return "带引号的文字"
	}
	switch t.Kind() {
	case reflect.Slice:
		return "数组 […]"
	case reflect.Map, reflect.Struct:
		return "对象 {…}"
	case reflect.String:
		return "带引号的文字"
	case reflect.Int:
		return "不带引号的整数"
	case reflect.Bool:
		return " true 或 false"
	}
	return ""
}

// written 解析人写的配置和声明。null 和空字符串会让限制悄悄失效（例如 "session": null），所以不接受。
func written(data []byte, into any) error {
	for d := jsontext.NewDecoder(bytes.NewReader(data)); ; {
		t, err := d.ReadToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return decode(data, into)
		}
		if k := t.Kind(); k == 'n' || k == '"' && t.String() == "" {
			return fmt.Errorf("%s 是空的，不需要就整个去掉", d.StackPointer())
		}
	}
	return decode(data, into)
}

// value 取出一个私有值；没有以 @ 开头就是字面值。
func (a *app) value(s string) (string, error) {
	if !strings.HasPrefix(s, "@") {
		return s, nil
	}
	if a.draft {
		return "", noPrivate(s)
	}
	var v string
	if json.Unmarshal(a.values[s[1:]], &v) != nil || v == "" {
		return "", fmt.Errorf("values.json 里没有字符串 %s", s[1:])
	}
	return v, nil
}

func noPrivate(ref string) error {
	return fmt.Errorf("临时适配不能引用私有值 @%s，把值直接写出来，名单写成数组", strings.TrimPrefix(ref, "@"))
}

// list 是字符串数组，或者用 "@名字" 引用私有值里的数组或对照表。
// 对照表的左边是调用者写的名字，右边是真正交给底层程序的值。
type list struct {
	ref   string
	items []string
	table map[string]string
}

// real 是真正交给底层程序的值。
func (l *list) real(v string) string {
	if l != nil && l.table != nil {
		return l.table[v]
	}
	return v
}

func (l *list) UnmarshalJSON(b []byte) error {
	if b[0] == '"' {
		return json.Unmarshal(b, &l.ref)
	}
	return json.Unmarshal(b, &l.items)
}

func (a *app) fill(l *list) (err error) {
	if l.ref != "" {
		if l.table, err = a.table(l.ref); err == nil {
			l.items = slices.Sorted(maps.Keys(l.table))
			return nil
		}
		l.items, err = a.array(l.ref)
		return err
	}
	if len(l.items) == 0 {
		return errors.New("名单是空的")
	}
	return nil
}

// table 取出一个私有对照表。
func (a *app) table(ref string) (map[string]string, error) {
	if a.draft {
		return nil, noPrivate(ref)
	}
	var t map[string]string
	if name, ok := strings.CutPrefix(ref, "@"); !ok || json.Unmarshal(a.values[name], &t) != nil || len(t) == 0 {
		return nil, fmt.Errorf("values.json 里没有对照表 %s", ref)
	}
	return t, nil
}

// array 取出一个私有数组。
func (a *app) array(ref string) (items []string, err error) {
	if a.draft {
		return nil, noPrivate(ref)
	}
	if name, ok := strings.CutPrefix(ref, "@"); !ok || json.Unmarshal(a.values[name], &items) != nil {
		return nil, fmt.Errorf("values.json 里没有数组 %s", ref)
	}
	if len(items) == 0 {
		return nil, errors.New("名单是空的")
	}
	return items, nil
}

// expand 把 ~/ 换成主目录。
func (a *app) expand(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(a.Home, rest)
	}
	return path
}

// program 找到要启动的程序。只写名字时在配置的 path 里找，不看调用者的 PATH。
func (a *app) program(s string) (string, error) {
	s, err := a.value(s)
	if err != nil {
		return "", err
	}
	if s = a.expand(s); filepath.IsAbs(s) {
		return s, nil
	}
	if strings.Contains(s, "/") {
		return "", errors.New("程序要写绝对路径，或者只写名字")
	}
	for _, dir := range filepath.SplitList(a.Path) {
		full := filepath.Join(dir, s)
		if info, err := os.Stat(full); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return full, nil
		}
	}
	return "", fmt.Errorf("在 path（%s）里找不到程序 %s", a.Path, s)
}

// search 是出现在任何位置都算命中的正则。
type search struct{ *regexp.Regexp }

func (s *search) UnmarshalText(b []byte) (err error) {
	s.Regexp, err = regexp.Compile(string(b))
	return err
}

// pattern 是声明里的一条正则。读声明时只记下原文，换掉里面的 {名字} 之后才编译。
type pattern struct {
	raw string
	*regexp.Regexp
}

func (p *pattern) UnmarshalText(b []byte) error {
	p.raw = string(b)
	return nil
}

// regex 换掉正则里的 {名字}（声明的 define）和 {@名字}（私有值，按原文匹配，数组是任意一个），再确认它能编译。
func (a *app) regex(raw string, define map[string]string) (string, error) {
	var problem error
	full := holder.ReplaceAllStringFunc(raw, func(h string) string {
		name := h[1 : len(h)-1]
		if part, ok := define[name]; ok {
			return "(?:" + part + ")"
		}
		if name[0] != '@' {
			problem = fmt.Errorf("define 里没有 %s", h)
			return h
		}
		var values []string
		if v, err := a.value(name); err == nil {
			values = []string{v}
		} else if values, err = a.array(name); err != nil {
			problem = err
		}
		for i, v := range values {
			values[i] = regexp.QuoteMeta(v)
		}
		return "(?:" + strings.Join(values, "|") + ")"
	})
	if problem != nil {
		return "", problem
	}
	_, err := regexp.Compile(full)
	return full, err
}
