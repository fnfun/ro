package core

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// source 是一份数据源声明。字段含义见 docs/DESIGN.md。
type source struct {
	Format     int                `json:"format"`
	Name       string             `json:"name"`
	Summary    string             `json:"summary"`
	Command    string             `json:"command"`
	Handler    string             `json:"handler"`
	Session    string             `json:"session"`
	Needs      []string           `json:"needs"`
	Timeout    int                `json:"timeout"`
	MaxOutput  int                `json:"max_output"`
	Env        map[string]string  `json:"env"`
	EnvFrom    string             `json:"env_from"`
	EnvPass    []string           `json:"env_pass"`
	OwnMask    bool               `json:"own_mask"`
	Expires    string             `json:"expires"`
	Define     map[string]string  `json:"define"`
	OptionSets map[string]options `json:"option_sets"`
	Actions    map[string]*action `json:"actions"`

	own map[string]string // env_from 指向的那几个环境变量

	// 只有临时适配才有
	until time.Time
	real  string // 核对过哈希的程序文件，软链接已解开
	sum   string // 声明的哈希
}

type options = map[string]*option

type action struct {
	Summary   string            `json:"summary"`
	Args      []*arg            `json:"args"`
	Options   options           `json:"options"`
	Use       []string          `json:"use"`
	Command   string            `json:"command"`
	Env       map[string]string `json:"env"`
	Timeout   int               `json:"timeout"`
	Argv      []part            `json:"argv"`
	LSP       string            `json:"lsp"`
	EmptyExit []int             `json:"empty_exit"`
	EmptyErr  *pattern          `json:"empty_stderr"`
	Exits     map[int]string    `json:"exits"`
	Digits    string            `json:"digits"`
	Internal  bool              `json:"internal"`
	Handled   bool              `json:"handled"`

	own map[string]string // 数据源的 env_from，只给 command 那个程序
}

// part 是 argv 的一项。声明里写成数组的，用空格拼成一个参数交给底层程序。
type part struct {
	words  []string
	joined bool
	env    bool // 其实是一个环境变量的值，和 argv 用同样的规则检查
}

func (p *part) UnmarshalJSON(b []byte) error {
	if p.joined = b[0] == '['; p.joined {
		return json.Unmarshal(b, &p.words)
	}
	p.words = make([]string, 1)
	return json.Unmarshal(b, &p.words[0])
}

// Rule 写明允许什么值：正则整体匹配（可以再加禁止出现的内容和最多往前多久），或者名单。
type Rule struct {
	Pattern *pattern `json:"pattern"`
	Forbid  *pattern `json:"forbid"`
	Enum    *list    `json:"enum"`
	MaxAge  string   `json:"max_age"`
}

type arg struct {
	Rule
	Name     string `json:"name"`
	Type     string `json:"type"`
	Within   *list  `json:"within"`
	Marker   string `json:"marker"`
	Under    string `json:"under"`
	Optional bool   `json:"optional"`
	Many     bool   `json:"many"`
	After    bool   `json:"after"`
	Unless   string `json:"unless"`
}

type option struct {
	Rule
	Summary  string `json:"summary"`
	Alias    string `json:"alias"`
	Many     bool   `json:"many"`
	Bare     bool   `json:"bare"`
	Required bool   `json:"required"`
	Default  string `json:"default"`
}

func (r Rule) takes() bool { return r.Pattern != nil || r.Enum != nil }

func (r Rule) allows(v string) bool {
	if r.Enum != nil {
		return slices.Contains(r.Enum.items, v)
	}
	return r.Pattern.MatchString(v) && (r.Forbid == nil || !r.Forbid.MatchString(v)) && (r.MaxAge == "" || recent(v, r.MaxAge))
}

// recent 看一段时长（40m、1h30m）或一个时间点（RFC 3339）是不是没有超出上限。
// 时长为 0 在很多程序里表示不限，所以不算。
func recent(v, limit string) bool {
	most, _ := time.ParseDuration(limit) // 读声明时已经确认能解析
	if d, err := time.ParseDuration(v); err == nil {
		return d > 0 && d <= most
	}
	t, err := time.Parse(time.RFC3339, v)
	return err == nil && time.Since(t) <= most
}

func (a *app) checkRule(s *source, r Rule) error {
	if r.Pattern != nil && r.Enum != nil || (r.Forbid != nil || r.MaxAge != "") && r.Pattern == nil {
		return errors.New("pattern 和 enum 只能写一个，forbid 和 max_age 要配 pattern")
	}
	if r.Enum != nil {
		return a.fill(r.Enum)
	}
	if d, err := time.ParseDuration(r.MaxAge); r.MaxAge != "" && (err != nil || d <= 0) {
		return errors.New("max_age 要写成 24h、30m 这样的时长")
	}
	for _, p := range []*pattern{r.Pattern, r.Forbid} {
		if p == nil {
			continue
		}
		full, err := a.regex(p.raw, s.Define)
		if err != nil {
			return err
		}
		if p == r.Pattern {
			full = `\A(?:` + full + `)\z`
		}
		if p.Regexp, err = regexp.Compile(full); err != nil {
			return err
		}
	}
	return nil
}

var (
	sourceName = regexp.MustCompile(`\A[a-z][a-z0-9-]{0,30}\z`)
	actionName = regexp.MustCompile(`\A[A-Za-z_][A-Za-z0-9_-]*( [A-Za-z0-9_-]+){0,2}\z`)
	argName    = regexp.MustCompile(`\A[a-z][a-z0-9_]*\z`)
	optionName = regexp.MustCompile(`\A(-[A-Za-z]|--[A-Za-z][A-Za-z0-9_.-]*)\z`)
	envName    = regexp.MustCompile(`\A[A-Za-z_][A-Za-z0-9_]*\z`)
	holder     = regexp.MustCompile(`\{(@?[a-z][a-z0-9_]*)\}`)
	numbered   = regexp.MustCompile(`\.N\b`) // 选项名里的 .N 代表 .1、.2……
	// 这些变量能决定启动哪个程序、加载哪些代码，不能由调用者说了算。
	unsafeEnv = regexp.MustCompile(`\A(PATH|HOME|USER|LD_.*|DYLD_.*)\z`)
	// ro 自己的命令，数据源不能占用。
	commands = []string{"list", "help", "batch", "plan", "check", "approve", "revoke", "version"}
)

// source 只读这一次要用的声明，坏掉的声明不影响别的数据源。
func (a *app) source(name string) (*source, error) {
	read, _ := a.sources.LoadOrStore(name, sync.OnceValues(func() (*source, error) {
		s, err := a.read(name)
		if err == nil {
			err = a.place(s)
		}
		return s, err
	}))
	return read.(func() (*source, error))()
}

func (a *app) read(name string) (*source, error) {
	missing := refuse("没有数据源 %s。可用的见 ro list", name)
	if !sourceName.MatchString(name) {
		return nil, missing
	}
	data, err := os.ReadFile(a.file(name))
	if errors.Is(err, fs.ErrNotExist) {
		if s, err := a.adapter(name); s != nil || err != nil {
			return s, err
		}
		return nil, missing
	}
	if err != nil {
		return nil, refuse("声明 %s 读不了", name)
	}
	return a.parse(data, name)
}

func (a *app) file(name string) string { return filepath.Join(a.Conf, "sources", name+".json") }

func (a *app) names() []string {
	files, _ := os.ReadDir(filepath.Join(a.Conf, "sources"))
	var names []string
	for _, f := range files {
		if name, ok := strings.CutSuffix(f.Name(), ".json"); ok {
			names = append(names, name)
		}
	}
	return names
}

// parse 严格检查一份声明。有任何一处不对，整个数据源不可用。
func (a *app) parse(data []byte, name string) (*source, error) {
	s := &source{}
	err := written(data, s)
	if err == nil {
		err = a.checkSource(s, name)
	}
	if err != nil {
		return nil, refuse("声明 %s 不可用：%v", name, err)
	}
	return s, nil
}

func (a *app) checkSource(s *source, name string) (err error) {
	switch {
	case s.Format != 1:
		return errors.New("format 要写 1")
	case s.Name != name:
		return fmt.Errorf("name 写的是 %q，要和文件名 %s.json 一样", s.Name, name)
	case !sourceName.MatchString(name):
		return fmt.Errorf("name %q 不对，要用小写字母开头，只含小写字母、数字和 -，最多 31 个字符", name)
	case slices.Contains(commands, name):
		return fmt.Errorf("name 不能用 %s，它是 ro 自己的命令", name)
	case s.Command == "":
		return errors.New("缺少 command，写要启动的程序")
	case len(s.Actions) == 0:
		return errors.New("缺少 actions，至少写一个操作")
	case s.Expires != "" && !a.draft:
		return errors.New("正式声明不能写 expires，它只用于临时适配")
	case s.Timeout < 0 || s.Timeout > a.Timeout || s.MaxOutput < 0 || s.MaxOutput > a.MaxOutput:
		return fmt.Errorf("timeout 最大 %d，max_output 最大 %d", a.Timeout, a.MaxOutput)
	}
	if s.Timeout == 0 {
		s.Timeout = a.Timeout
	}
	if s.MaxOutput == 0 {
		s.MaxOutput = a.MaxOutput
	}
	if s.Command, err = a.program(s.Command); err != nil {
		return err
	}
	if s.Handler != "" {
		if s.Handler, err = a.program(s.Handler); err != nil {
			return err
		}
	}
	if s.OwnMask && s.Handler == "" {
		return errors.New("own_mask 只用于有解析程序的数据源")
	}
	if _, ok := a.Sessions[s.Session]; s.Session != "" && !ok {
		return fmt.Errorf("config.json 里没有会话 %s", s.Session)
	}
	for _, need := range s.Needs {
		if _, ok := a.Checks[need]; !ok {
			return fmt.Errorf("config.json 里没有前置检查 %s", need)
		}
	}
	for k, v := range s.Env {
		if s.Env[k], err = a.value(v); err != nil {
			return err
		}
		if !envName.MatchString(k) {
			return fmt.Errorf("环境变量名 %s 不对", k)
		}
	}
	if s.EnvFrom != "" {
		if s.own, err = a.table(s.EnvFrom); err != nil {
			return err
		}
		for k := range s.own {
			if !envName.MatchString(k) {
				return fmt.Errorf("环境变量名 %s 不对", k)
			}
		}
	}
	for _, k := range s.EnvPass {
		if !envName.MatchString(k) || unsafeEnv.MatchString(k) || a.isTicket(k) {
			return fmt.Errorf("环境变量 %s 不能从调用者那里传下去", k)
		}
	}
	for name, raw := range s.Define {
		if !argName.MatchString(name) {
			return fmt.Errorf("define 的名字 %q 不对", name)
		}
		if s.Define[name], err = a.regex(raw, nil); err != nil { // 不能引用别的 define，免得绕圈
			return fmt.Errorf("define %s：%w", name, err)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(s.Actions)) {
		if err := a.checkAction(s, key, s.Actions[key]); err != nil {
			return fmt.Errorf("操作 %s：%w", key, err)
		}
	}
	return nil
}

func (a *app) checkAction(s *source, key string, act *action) error {
	switch {
	case !actionName.MatchString(key):
		return errors.New("名字最多三个词，只能用字母、数字、- 和 _")
	case act.Handled == (len(act.Argv) > 0):
		return errors.New("argv 和 handled 要正好写一个")
	case act.Handled && (s.Handler == "" || act.Internal || len(act.EmptyExit) > 0 || act.EmptyErr != nil || len(act.Exits) > 0):
		return errors.New("handled 要有 handler，并且不能和 internal、empty_exit、empty_stderr、exits 一起用")
	}
	if err := a.checkLaunch(s, act); err != nil {
		return err
	}
	for _, code := range act.EmptyExit {
		if act.Exits[code] != "" {
			return fmt.Errorf("退出码 %d 在 empty_exit 和 exits 里都有", code)
		}
	}
	if err := a.checkRule(s, Rule{Pattern: act.EmptyErr}); err != nil {
		return fmt.Errorf("empty_stderr：%w", err)
	}
	if err := act.include(s); err != nil {
		return err
	}
	for name, opt := range act.Options {
		if err := a.checkOption(s, act, name, opt); err != nil {
			return fmt.Errorf("选项 %s：%w", name, err)
		}
	}
	if opt := act.Options[act.Digits]; act.Digits != "" && (opt == nil || !opt.takes()) {
		return errors.New("digits 要指向一个带值的选项")
	}
	known := map[string]*arg{}
	last := map[bool]*arg{} // -- 前后各自的上一个参数
	for _, g := range act.Args {
		if known[g.Name] != nil || !argName.MatchString(g.Name) || g.Name == "options" {
			return fmt.Errorf("参数名 %q 重复或不对", g.Name)
		}
		if err := a.checkArg(s, act, known, g); err != nil {
			return fmt.Errorf("参数 %s：%w", g.Name, err)
		}
		// 值按顺序分配，这两种写法会让后面的参数拿错值。
		if prev := last[g.After]; prev != nil && (prev.Many || prev.Optional && !g.Optional) {
			return fmt.Errorf("参数 %s：不能排在 many 参数后面，必填的不能排在可选的后面", g.Name)
		}
		known[g.Name], last[g.After] = g, g
	}
	return a.checkArgv(act, known)
}

// checkLaunch 检查一个操作自己的程序、环境变量和限时。
func (a *app) checkLaunch(s *source, act *action) (err error) {
	switch {
	case act.Handled && (act.Command != "" || len(act.Env) > 0 || act.LSP != ""):
		return errors.New("handled 的操作不启动底层程序，不能写 command、env 和 lsp")
	case act.Timeout != 0 && (!act.Internal || act.Timeout < 0 || act.Timeout > s.Timeout):
		return fmt.Errorf("timeout 只用于 internal 的操作，最大 %d", s.Timeout)
	case act.LSP != "" && (!act.Internal || len(act.Options) > 0 || len(act.Use) > 0):
		return errors.New("lsp 只用于 internal 的操作，不能有选项")
	}
	if act.Command == "" {
		act.Command, act.own = s.Command, s.own
	} else if act.Command, err = a.program(act.Command); err != nil {
		return err
	}
	for k, v := range act.Env {
		if !envName.MatchString(k) {
			return fmt.Errorf("环境变量名 %s 不对", k)
		}
		if act.Env[k], err = a.value(v); err != nil {
			return err
		}
	}
	return nil
}

// include 把 use 点名的几组共用选项并进来。
func (act *action) include(s *source) error {
	for _, name := range act.Use {
		set := s.OptionSets[name]
		if len(set) == 0 {
			return fmt.Errorf("option_sets 里没有 %s", name)
		}
		for key, opt := range set {
			if act.Options[key] != nil {
				return fmt.Errorf("选项 %s 在 %s 里已经有了", key, name)
			}
			if act.Options == nil {
				act.Options = options{}
			}
			act.Options[key] = opt
		}
	}
	return nil
}

func (a *app) checkOption(s *source, act *action, name string, opt *option) error {
	if !optionName.MatchString(name) {
		return errors.New("名字不对")
	}
	if opt.Alias != "" {
		if !optionName.MatchString(opt.Alias) || act.Options[opt.Alias] != nil {
			return errors.New("alias 不对或和别的选项重名")
		}
		for other, o := range act.Options {
			if other != name && o.Alias == opt.Alias {
				return errors.New("alias 和别的选项重名")
			}
		}
	}
	if err := a.checkRule(s, opt.Rule); err != nil {
		return err
	}
	if numbered.MatchString(name) && (opt.Alias != "" || opt.Required || opt.Default != "") {
		return errors.New("名字里带 .N 的选项不能写 alias、required 或 default")
	}
	if !opt.takes() && (opt.Bare || opt.Default != "") {
		return errors.New("不带值的选项不能写 bare 或 default")
	}
	if opt.Default != "" && (opt.Required || !opt.allows(opt.Default)) {
		return errors.New("default 不符合自己的规则，或者和 required 一起写了")
	}
	return nil
}

func (a *app) checkArg(s *source, act *action, known map[string]*arg, g *arg) error {
	if err := a.checkRule(s, g.Rule); err != nil {
		return err
	}
	path := g.Type == "relpath" || g.Type == "pathspec" || g.Type == "rev"
	switch {
	case g.Type == "" && !g.takes(), g.Type != "" && g.takes(), g.Type != "" && g.Type != "dir" && !path:
		return errors.New("要写明允许什么：pattern、enum、type 三选一，type 只有 dir、relpath、pathspec、rev")
	case (g.Type == "dir") != (g.Within != nil), g.Marker != "" && g.Type != "dir":
		return errors.New("within 和 marker 只用于 dir，dir 必须写 within")
	case g.Under != "" && !path:
		return errors.New("under 只用于 relpath、pathspec 和 rev")
	case g.Unless != "" && act.Options[g.Unless] == nil:
		return errors.New("unless 指向的选项不存在")
	}
	if g.Within != nil {
		if err := a.fill(g.Within); err != nil {
			return err
		}
		if g.Within.table != nil {
			return errors.New("within 不能用对照表")
		}
		for i, root := range g.Within.items {
			if g.Within.items[i] = a.expand(root); !filepath.IsAbs(g.Within.items[i]) {
				return errors.New("within 里要写绝对路径")
			}
		}
	}
	if g.Under != "" {
		// 运行时要拿它的值当基准，所以它必须总有且只有一个值。
		if dir := known[g.Under]; dir == nil || dir.Type != "dir" || dir.Optional || dir.Many || dir.Unless != "" {
			return errors.New("under 要指向前面一个必填的 dir 参数")
		}
	}
	return nil
}

// checkArgv 要求 argv 和参数一一对得上：用了没声明的会漏检查，声明了没用到的会被悄悄忽略。
func (a *app) checkArgv(act *action, known map[string]*arg) error {
	if act.Handled {
		return nil
	}
	used := map[string]bool{}
	if act.LSP != "" {
		dir, method, params := known[act.LSP], known["method"], known["params"]
		if dir == nil || dir.Type != "dir" || method == nil || method.Enum == nil || params == nil || len(act.Args) < 3 {
			return errors.New("lsp 要指向一个 dir 参数，另外要有名单形式的 method 和 params 两个参数")
		}
		for _, g := range act.Args {
			if g.Optional || g.Many || g.Unless != "" {
				return errors.New("lsp 操作的参数都要必填，而且只有一个值")
			}
		}
		used[act.LSP], used["method"], used["params"] = true, true, true
	}
	parts := slices.Clone(act.Argv)
	for _, v := range act.Env {
		parts = append(parts, part{words: []string{v}, joined: true, env: true})
	}
	for _, p := range parts {
		for _, word := range p.words {
			for _, m := range holder.FindAllStringSubmatch(word, -1) {
				name, alone := m[1], m[0] == word
				used[name] = true
				if strings.HasPrefix(name, "@") {
					if _, err := a.value(name); err != nil {
						return err
					}
				} else if g := known[name]; g == nil && name != "options" {
					return fmt.Errorf("argv 用了没声明的 %s", m[0])
				} else if !alone && (g == nil || g.Many || g.Optional || g.Unless != "") {
					return fmt.Errorf("%s 可能没有值或有多个值，要单独占 argv 的一项", m[0])
				} else if g == nil && p.joined {
					return errors.New("{options} 不能拼进一个参数里")
				} else if p.env && (g.Many || g.Optional || g.Unless != "") {
					return fmt.Errorf("环境变量里的 %s 要总有一个值", m[0])
				} else if act.LSP != "" && (name == "method" || name == "params") {
					return errors.New("method 和 params 是发给语言服务器的内容，不能用在 argv 和 env 里")
				}
			}
		}
	}
	for name := range known {
		if !used[name] {
			return fmt.Errorf("参数 %s 没有用在 argv 里", name)
		}
	}
	if len(act.Options) > 0 && !used["options"] {
		return errors.New("声明了选项，但 argv 里没有 {options}")
	}
	return nil
}
