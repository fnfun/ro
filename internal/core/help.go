package core

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const manual = `ro 只执行声明过的只读查询，没声明的一律拒绝。

用法：
  ro list                        列出所有数据源和操作
  ro <数据源> <操作> [参数…]      执行一条查询
  ro <数据源> [操作] --help       看允许的参数和选项
  ro batch '<命令>' '<命令>' …    并行执行最多 %d 条，也可以从标准输入一行一条
  ro plan <数据源> <操作> …       只检查，打印将要启动的命令，不执行
  ro check <声明文件>             检查一份声明，正式的和临时的都行
  ro check <声明文件> <操作> …    用还没启用的声明试一条查询，只打印不执行
  ro check --example             打印一份临时适配的最小示例
  ro approve <声明文件>           由人确认后启用一份临时适配，最多 7 天；--help 看写法和限制
  ro approve                     列出批准过的临时适配和到期时间
  ro revoke <名字>…               撤销临时适配，马上生效
  ro version                     版本、提交和平台

结果状态和退出码：
  0    有结果；或者 [无结果]，查完了，没有匹配的内容
  1    [失败]
  3    REFUSED，规则不允许
  4    [不完整]，没查完，不能当成没有
  124  [超时]，不能当成没有
  batch 只要有一条不是 0，自己就返回 1，每条的退出码写在各自的标题里

配置目录：%s
数据源：%s
`

func (a *app) overview() string {
	all := a.names()
	for _, name := range a.adapters() {
		if _, err := a.adapter(name); err == nil && !slices.Contains(all, name) {
			all = append(all, name+"（临时）")
		}
	}
	names := strings.Join(all, "、")
	if names == "" {
		names = "还没有。把声明放进配置目录的 sources/"
	}
	return clean(fmt.Sprintf(manual, a.BatchItems, a.Conf, names))
}

// catalog 是 ro list：每个操作一行，全部从声明生成。
func (a *app) catalog() string {
	var b strings.Builder
	for _, name := range a.names() {
		if s, err := a.source(name); err != nil {
			fmt.Fprintf(&b, "%s  [不可用] %v\n", name, err)
		} else {
			b.WriteString(a.describe(s))
		}
	}
	for _, name := range a.adapters() {
		s, err := a.adapter(name)
		var over expired
		switch {
		case errors.As(err, &over): // 到期是正常结束，只在 ro approve 里列
		case err != nil:
			fmt.Fprintf(&b, "%s  [失效] %v\n", name, err)
		default:
			b.WriteString(a.describe(s))
		}
	}
	if b.Len() == 0 {
		fmt.Fprintf(&b, "还没有数据源。把声明放进 %s\n", a.file("<名字>"))
	}
	return clean(b.String())
}

func (a *app) describe(s *source) string {
	var b strings.Builder
	b.WriteString(s.Name)
	if s.Summary != "" {
		b.WriteString("  " + s.Summary)
	}
	if s.Session != "" {
		b.WriteString("（只能在 " + s.Session + " 会话里用）")
	}
	if !s.until.IsZero() {
		b.WriteString("（临时，" + moment(s.until) + " 到期）")
	}
	b.WriteString("\n")
	for _, key := range s.public() {
		fmt.Fprintf(&b, "  %s", usage(s, key))
		if opts := s.Actions[key].Options; len(opts) > 8 { // 有的操作有一百多个选项，全列出来反而看不到有哪些操作
			fmt.Fprintf(&b, "  选项 %d 个，见 --help", len(opts))
		} else if len(opts) > 0 {
			fmt.Fprintf(&b, "  选项 %s", strings.Join(slices.Sorted(maps.Keys(opts)), " "))
		}
		if about := s.Actions[key].Summary; about != "" {
			b.WriteString("  # " + about)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// usage 是一个操作的写法，如 git log <repo> [rev] [-- paths…]。
func usage(s *source, key string) string {
	line, dashes := s.Name+" "+key, false
	for _, after := range []bool{false, true} {
		for _, g := range s.Actions[key].Args {
			if g.After != after {
				continue
			}
			word := g.Name
			if g.Many {
				word += "…"
			}
			if after && !dashes {
				word, dashes = "-- "+word, true
			}
			if g.Optional || g.Unless != "" {
				line += " [" + word + "]"
			} else {
				line += " <" + word + ">"
			}
		}
	}
	return line
}

// help 说明一个数据源或一个操作。words 不是操作名时 found 为假，由调用方按普通查询处理。
func (a *app) help(name, key string) (text string, found bool, err error) {
	s, err := a.source(a.choose(name))
	if err != nil {
		return "", false, err
	}
	if key == "" {
		return a.describe(s), true, nil
	}
	act := s.Actions[key]
	if act == nil || act.Internal {
		return "", false, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "ro %s\n%s\n", usage(s, key), act.Summary)
	if !s.until.IsZero() {
		fmt.Fprintf(&b, "临时适配，%s 到期\n", moment(s.until))
	}
	for _, g := range act.Args {
		fmt.Fprintf(&b, "  %s  %s", g.Name, g.describe())
		if g.Unless != "" {
			fmt.Fprintf(&b, "；写了 %s 就不用写", g.Unless)
		}
		b.WriteString("\n")
	}
	for _, name := range slices.Sorted(maps.Keys(act.Options)) {
		opt := act.Options[name]
		if opt.Alias != "" {
			name += "，" + opt.Alias
		}
		if act.Digits != "" && act.Options[act.Digits] == opt {
			name += "，也可以直接写 -数字"
		}
		fmt.Fprintf(&b, "  %s  %s", name, opt.describe())
		if opt.Summary != "" {
			b.WriteString("  # " + opt.Summary)
		}
		b.WriteString("\n")
	}
	for _, part := range s.meanings(b.String()) {
		b.WriteString(part + "\n")
	}
	return b.String(), true, nil
}

// meanings 说明一段文字里的 {名字} 各是什么。
func (s *source) meanings(text string) (out []string) {
	for _, name := range slices.Sorted(maps.Keys(s.Define)) {
		if strings.Contains(text, "{"+name+"}") {
			out = append(out, fmt.Sprintf("其中 {%s} 是 %s", name, s.Define[name]))
		}
	}
	return out
}

// allowed 是拒绝时说的允许范围，只有一行。
func (c *call) allowed(about string) string {
	return strings.Join(append([]string{about}, c.src.meanings(about)...), "；")
}

func (r Rule) describe() string {
	about := "不带值"
	if r.Enum != nil {
		about = strings.Join(r.Enum.items, "、")
	}
	if r.Pattern != nil {
		about = "整体匹配 " + r.Pattern.raw
	}
	if r.Forbid != nil {
		about += "，且不含 " + r.Forbid.raw
	}
	if r.MaxAge != "" {
		about += "，最多往前 " + r.MaxAge
	}
	return about
}

func (g *arg) describe() string {
	about := ""
	switch g.Type {
	case "":
		about = g.Rule.describe()
	case "dir":
		about = strings.Join(g.Within.items, "、") + " 里的目录"
		if g.Marker != "" {
			about += "，要有 " + g.Marker
		}
	case "relpath", "pathspec", "rev":
		about = "相对路径，不能有 .."
		if g.Type == "rev" {
			about = "git 版本号，如 HEAD~1、a..b、HEAD:路径；里面的路径不能有 .."
		}
		if g.Under != "" {
			about += "，也不能经软链接离开 " + g.Under
		}
	}
	if g.Type != "dir" && g.Enum == nil {
		about += "，不能以 - 开头"
	}
	if g.Optional {
		about += "；可以不写"
	}
	return about
}

func (o *option) describe() string {
	about := o.Rule.describe()
	if o.Bare {
		about += "，也可以不带值"
	}
	if o.Many {
		about += "；可以写多次"
	}
	if o.Required {
		about += "；必须写"
	}
	if o.Default != "" {
		about += "；默认 " + o.Default
	}
	return about
}
