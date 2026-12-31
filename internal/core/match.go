package core

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// call 是一次检查过的调用。
type call struct {
	src     *source
	name    string
	act     *action
	args    map[string][]string
	options map[string][]string
	flags   []string // 按给出的顺序，值已经和选项写在一起
	assumed []string // 没有写、由声明补上的选项
}

// resolve 把一行命令变成检查过的调用，所有没声明的东西都在这里拒绝。
func (a *app) resolve(words []string) (*call, error) {
	if len(words) == 0 {
		return nil, refuse("缺少数据源。可用的见 ro list")
	}
	s, err := a.source(a.choose(words[0]))
	if err != nil {
		return nil, err
	}
	if s.Session != "" {
		if err := a.inSession(s); err != nil {
			return nil, err
		}
	}
	for n := min(3, len(words)-1); n > 0; n-- {
		name := strings.Join(words[1:n+1], " ")
		if act := s.Actions[name]; act != nil && !act.Internal {
			return a.bind(s, name, words[n+1:])
		}
	}
	return nil, refuse("%s 没有允许这个操作。可用：%s", s.Name, strings.Join(s.public(), "、"))
}

// public 是 agent 能直接用的操作。
func (s *source) public() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(s.Actions)), func(k string) bool { return s.Actions[k].Internal })
}

// bind 按声明逐个检查参数和选项。解析程序请求的查询也走这里。
func (a *app) bind(s *source, name string, rest []string) (*call, error) {
	c := &call{src: s, name: name, act: s.Actions[name], args: map[string][]string{}, options: map[string][]string{}}
	for _, w := range rest {
		if !utf8.ValidString(w) || strings.ContainsRune(w, 0) {
			return nil, refuse("参数里有非法字节")
		}
	}
	before, after, err := c.readOptions(rest)
	if err != nil {
		return nil, err
	}
	for _, key := range slices.Sorted(maps.Keys(c.act.Options)) {
		opt := c.act.Options[key]
		if _, given := c.options[key]; given {
			continue
		}
		if opt.Required {
			return nil, refuse("%s 缺少选项 %s", c.title(), key)
		}
		if opt.Default != "" {
			c.add(key, opt.Default)
			c.assumed = append(c.assumed, key+" "+opt.Default)
		}
	}
	for _, g := range c.act.Args {
		if _, given := c.options[g.Unless]; given {
			continue
		}
		from := &before
		if g.After {
			from = &after
		}
		n := min(1, len(*from))
		if g.Many {
			n = len(*from)
		}
		if n == 0 && !g.Optional {
			return nil, refuse("%s 缺少参数 %s", c.title(), g.Name)
		}
		for _, v := range (*from)[:n] {
			real, ok := a.accept(c, g, v)
			if !ok && g.Enum != nil {
				return nil, refuse("%s：%s 不在 %s 的名单里。名单：%s", c.title(), v, g.Name, g.describe())
			}
			if !ok && c.act.Internal && g.unlisted(v) { // 目录是解析程序找到的，调用者换个写法也没用
				list := g.Within.ref[1:]
				return nil, refuse("%s 的参数 %s 要用目录 %s，它不在 values.json 的 %s 里。这是配置问题，要由主人把它或它的上级目录加进 %s", c.title(), g.Name, v, list, list)
			}
			if !ok {
				return nil, refuse("%s 的参数 %s 不允许这个值。允许：%s", c.title(), g.Name, c.allowed(g.describe()))
			}
			c.args[g.Name] = append(c.args[g.Name], real)
		}
		*from = (*from)[n:]
	}
	if len(before) > 0 {
		return nil, refuse("%s 多了参数 %s。用法：%s", c.title(), before[0], usage(s, name))
	}
	if len(after) > 0 {
		return nil, refuse("%s 的 -- 后面多了参数 %s。用法：%s", c.title(), after[0], usage(s, name))
	}
	return c, c.joinable()
}

// joinable 确认要拼进一个参数里的值不会改变那段文字的意思：底层程序会按空格拆开它，甚至交给 shell。
func (c *call) joinable() error {
	for _, p := range c.act.Argv {
		if !p.joined {
			continue
		}
		for _, m := range holder.FindAllStringSubmatch(strings.Join(p.words, " "), -1) {
			for _, v := range c.sent(m[1]) {
				if strings.ContainsFunc(v, unicode.IsSpace) || strings.ContainsAny(v, "'\"`$;|&<>\\(){}") {
					return refuse("%s 的参数 %s 里不能有空白、引号和 shell 符号", c.title(), m[1])
				}
			}
		}
	}
	return nil
}

func (c *call) title() string { return c.src.Name + " " + c.name }

var index = regexp.MustCompile(`\.[1-9][0-9]{0,2}\b`)

// find 认选项的名字和它的 alias。--Tag.1.Key 对应声明里的 --Tag.N.Key，每个编号各算一个选项。
func (act *action) find(word string) (string, *option) {
	if opt := act.Options[word]; opt != nil && !numbered.MatchString(word) {
		return word, opt
	}
	if name := index.ReplaceAllString(word, ".N"); name != word && act.Options[name] != nil {
		return word, act.Options[name]
	}
	for name, opt := range act.Options {
		if opt.Alias == word {
			return name, opt
		}
	}
	return "", nil
}

var digits = regexp.MustCompile(`\A-[0-9]{1,6}\z`)

// readOptions 取出选项，返回 -- 前后剩下的参数。
func (c *call) readOptions(rest []string) (before, after []string, err error) {
	i := 0
	// take 收一个选项。值可以和它写在一起（value 不是 nil），也可以是下一个词。
	take := func(shown string, value *string) error {
		key, opt := c.act.find(shown)
		if opt == nil {
			allowed := strings.Join(slices.Sorted(maps.Keys(c.act.Options)), " ")
			if allowed == "" {
				allowed = "没有"
			}
			return refuse("%s 不允许选项 %s。允许的选项：%s", c.title(), shown, allowed)
		}
		if value != nil && !opt.takes() {
			return refuse("%s 的选项 %s 不带值", c.title(), key)
		}
		if _, twice := c.options[key]; twice && !opt.Many {
			return refuse("%s 的选项 %s 只能写一次", c.title(), key)
		}
		if value == nil && opt.takes() && !opt.Bare {
			if i++; i >= len(rest) {
				return refuse("%s 的选项 %s 缺少值", c.title(), key)
			}
			value = &rest[i]
		}
		if value == nil {
			c.options[key] = append([]string{}, c.options[key]...)
			c.flags = append(c.flags, key)
			return nil
		}
		if !opt.allows(*value) {
			return refuse("%s 的选项 %s 不允许这个值。允许：%s", c.title(), key, c.allowed(opt.describe()))
		}
		c.add(key, *value)
		return nil
	}
	for ; i < len(rest); i++ {
		word := rest[i]
		if word == "--" {
			return before, rest[i+1:], nil
		}
		switch {
		case !strings.HasPrefix(word, "-") || word == "-":
			before = append(before, word)
		case c.act.Digits != "" && digits.MatchString(word):
			value := word[1:]
			err = take(c.act.Digits, &value)
		case strings.HasPrefix(word, "--"):
			if name, value, has := strings.Cut(word, "="); has {
				err = take(name, &value)
			} else {
				err = take(name, nil)
			}
		default:
			err = c.readShort([]rune(word)[1:], take)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	return before, nil, nil
}

// readShort 处理连写的短选项，要值的那个吃掉后面剩下的部分。
func (c *call) readShort(letters []rune, take func(string, *string) error) error {
	for j, letter := range letters {
		short, tail := "-"+string(letter), string(letters[j+1:])
		key, opt := c.act.find(short)
		// 长选项的短写可以不带值时，只有 -A=true 这样写才是给它值，-Ao 是 -A -o。
		if opt == nil || !opt.takes() || tail == "" || key != short && opt.Bare && tail[0] != '=' {
			if err := take(short, nil); err != nil {
				return err
			}
			continue
		}
		if key != short { // 长选项的短写，-n=web 等于 --namespace=web
			tail = strings.TrimPrefix(tail, "=")
		}
		return take(short, &tail)
	}
	return nil
}

// add 记下一个检查过的值，并和选项拼成一个词，底层程序就不会把值当成另一个选项。
func (c *call) add(key, value string) {
	c.options[key] = append(c.options[key], value)
	if _, opt := c.act.find(key); opt != nil {
		value = opt.Enum.real(value)
	}
	if strings.HasPrefix(key, "--") {
		key += "="
	}
	c.flags = append(c.flags, key+value)
}

// accept 检查一个参数值，返回真正交给底层程序的值。
func (a *app) accept(c *call, g *arg, v string) (string, bool) {
	if strings.HasPrefix(v, "-") {
		return "", false
	}
	switch g.Type {
	case "dir":
		return g.dir(a.expand(v))
	case "relpath", "pathspec":
		return v, c.inside(g, v)
	case "rev":
		return v, c.rev(g, v)
	}
	return v, g.allows(v)
}

// magic 是 git 路径前缀里不会改变起点的几种，如 :(exclude)a、:!a。
var magic = regexp.MustCompile(`\A:(?:\((?:exclude|icase|glob|literal)(?:,(?:exclude|icase|glob|literal))*\)|[!^])`)

// inside 只接受相对路径；写了 under 时，沿途的软链接也不能走出那个目录。
func (c *call) inside(g *arg, path string) bool {
	if g.Type == "pathspec" {
		path = magic.ReplaceAllString(path, "")
	}
	if path == "" || strings.ContainsAny(path[:1], "/:~-") || slices.Contains(strings.Split(path, "/"), "..") {
		return false
	}
	return g.Under == "" || within(existing(filepath.Join(c.args[g.Under][0], path)), c.args[g.Under][0])
}

// rev 是 git 的版本号写法，包括 a..b、HEAD:路径、:路径（暂存区）和 :/文字（按提交说明找）。
// 里面的路径同样不能走出仓库；整个词碰巧是个通向外面的软链接也不行，免得 git 把它当文件读。
func (c *call) rev(g *arg, v string) bool {
	if strings.ContainsFunc(v, unicode.IsControl) || strings.HasPrefix(v, ":(") {
		return false
	}
	v = prefix.ReplaceAllString(v, "")
	_, path, _ := strings.Cut(v, ":")
	return c.inside(g, v) && (path == "" || c.inside(g, path))
}

var prefix = regexp.MustCompile(`\A:(/|[0-3]:)?`)

func within(path, root string) bool { return path == root || strings.HasPrefix(path, root+"/") }

// existing 解析路径里已经存在的那一段的软链接。
func existing(path string) string {
	for rest := ""; ; {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return filepath.Join(real, rest)
		}
		if _, err := os.Lstat(path); err == nil {
			return "" // 有这个软链接，但不知道它通向哪里
		}
		rest = filepath.Join(filepath.Base(path), rest)
		path = filepath.Dir(path)
	}
}

// dir 先解析软链接再判断范围，所以范围内的软链接带不出去。相对路径从 within 的第一项算起。
func (g *arg) dir(v string) (string, bool) {
	if !filepath.IsAbs(v) {
		v = filepath.Join(g.Within.items[0], v)
	}
	real, err := filepath.EvalSymlinks(v)
	if err != nil {
		return "", false
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return "", false
	}
	for _, root := range g.Within.items {
		if root, err = filepath.EvalSymlinks(root); err == nil && within(real, root) && (g.Marker == "" || marked(real, root, g.Marker)) {
			return real, true
		}
	}
	return "", false
}

// unlisted 看一个目录是不是只差写进私有名单：名单里有它自己就能通过。
func (g *arg) unlisted(v string) bool {
	if g.Type != "dir" || g.Within.ref == "" || !filepath.IsAbs(v) {
		return false
	}
	listed := *g
	listed.Within = &list{items: []string{v}}
	_, ok := listed.dir(v)
	return ok
}

// marked 看这个目录，或它在允许范围内的上级，有没有标记文件（如 .git）。
func marked(dir, root, marker string) bool {
	for ; within(dir, root); dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
		if dir == root {
			break
		}
	}
	return false
}

// sent 是一个参数真正交给底层程序的值，名单是对照表时和调用者写的不一样。
func (c *call) sent(name string) []string {
	values := slices.Clone(c.args[name])
	for _, g := range c.act.Args {
		for i, v := range values {
			if g.Name == name {
				values[i] = g.Enum.real(v)
			}
		}
	}
	return values
}

// argv 是真正要启动的命令。
func (a *app) argv(c *call) []string {
	out := []string{c.act.Command}
	for _, p := range c.act.Argv {
		var words []string
		for _, word := range p.words {
			words = append(words, a.words(c, word)...)
		}
		if p.joined {
			words = []string{strings.Join(words, " ")}
		}
		out = append(out, words...)
	}
	return out
}

// words 换掉 argv 里一个词的占位。没有值的可选参数什么都不留下。
func (a *app) words(c *call, word string) []string {
	m := holder.FindStringSubmatch(word)
	switch {
	case word == "{options}":
		return c.flags
	case m != nil && m[0] == word && m[1][0] != '@':
		return c.sent(m[1])
	}
	return []string{holder.ReplaceAllStringFunc(word, func(h string) string {
		name := h[1 : len(h)-1]
		if name[0] == '@' {
			v, _ := a.value(name) // 读声明时已经确认存在
			return v
		}
		return c.sent(name)[0]
	})}
}
