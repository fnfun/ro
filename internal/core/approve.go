package core

import (
	"crypto/rand"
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
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"
)

// consent 是 config.json 里关于批准的设置。
type consent struct {
	// 这台机器上已经接好别的真人批准，不在终端里也接受带哈希的批准。
	WithoutTerminal bool   `json:"without_terminal"`
	Session         string `json:"session"` // 不在终端里批准时，还要有这种会话的票据
	// 在终端里批准时，用来认出 agent 开的伪终端，写法同 sessions。
	DenyEnv     []string `json:"deny_env"`
	DenyParents []search `json:"deny_parents"`
}

const guide = `ro approve <声明文件>   由人确认后，临时启用一份声明，最多 7 天

起草：
  1. ro check --example > draft.json   得到一份最小示例，照着改
  2. ro check draft.json               说清楚哪里不对；通过后给出下一步的命令
  3. ro check draft.json show 42       试一条查询，只打印将要启动的命令，不执行
  4. 请人在自己的终端里运行 ro approve <文件>，看完全文再确认
  5. ro list 里会标明（临时）；用完 ro revoke <名字>

最少要写：
  format   固定写 1
  name     数据源名字，小写字母、数字和 -，不能和正式数据源重名
  expires  到期时间，带时区，离现在最多 7 天，如 %q
  command  程序的绝对路径
  actions  允许的操作。每个操作的 argv 是交给程序的参数，{名字} 换成 args 里的参数，{options} 换成 options 里的选项
  每个参数都要写明允许什么：pattern（整体匹配的正则）、enum（名单），或 type；选项不带值就写 {}

限制：
  不能用 handler、session、env、env_from、env_pass、own_mask、lsp、internal 和私有值（@名字）
  不能用 shell、解释器、ssh、curl 这类什么都能做的程序，也不能用正式数据源已经在用的程序
  不能有看不见的字符，最多 %d 行
  启用后声明和程序文件有任何变化、到期或被撤销，马上失效

不在终端里时默认不接受批准。config.json 写明已经接好真人批准（approve.without_terminal）后，才接受
  ro approve <文件> --sha256 <声明的哈希> --program-sha256 <程序的哈希>
两个哈希都由 ro check 给出。完整说明见 https://github.com/fnfun/ro/blob/main/docs/ADAPTERS.zh-CN.md
`

func usageOfApprove() answer {
	return answer{state: hit, body: strings.TrimSpace(fmt.Sprintf(guide, tomorrow(), draftLines))}
}

func tomorrow() string { return time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339) }

const example = `{
  "format": 1,
  "name": "mytool",
  "summary": "一句话说明查什么",
  "expires": %q,
  "command": "/usr/local/bin/mytool",
  "actions": {
    "show": {
      "summary": "看一条记录",
      "args": [{"name": "id", "pattern": "[0-9]{1,12}"}],
      "options": {
        "--format": {"enum": ["text", "json"], "default": "text"},
        "--verbose": {}
      },
      "argv": ["show", "{options}", "--", "{id}"]
    }
  }
}`

// check 检查一份还没启用的声明。写了 expires 的按临时适配检查。后面还有词时，当成一条查询试一下，只打印不执行。
func (a *app) check(words []string) answer {
	if len(words) == 1 && words[0] == "--example" {
		return answer{state: hit, body: fmt.Sprintf(example, tomorrow())}
	}
	if len(words) == 1 && words[0] == "--help" {
		return usageOfApprove()
	}
	if len(words) == 0 || strings.HasPrefix(words[0], "-") {
		return fault(refuse("用法：ro check <声明文件> [<操作> 参数…]，或者 ro check --example 看示例"))
	}
	data, err := readDraft(words[0])
	if err != nil {
		return fault(err)
	}
	var peek struct {
		Expires any `json:"expires"`
	}
	if json.Unmarshal(data, &peek); peek.Expires == nil {
		name, _ := strings.CutSuffix(filepath.Base(words[0]), ".json")
		s, err := a.parse(data, name)
		if err != nil {
			return fault(err)
		}
		if len(words) > 1 {
			return a.rehearse(s, words[1:])
		}
		return answer{state: hit, body: "声明没有问题。这是按正式数据源检查的，由人放进 " + a.file("<名字>") +
			" 才生效。\n要做成临时适配，加上 expires 再检查一次。\n" + a.describe(s)}
	}
	d, err := a.vet(data)
	if err != nil {
		return fault(refuse("草稿还不能用：%v", err))
	}
	if len(words) > 1 {
		return a.rehearse(d.source, words[1:])
	}
	return answer{state: hit, body: "草稿没有问题，还没有启用。\n" + a.facts(d) +
		"\n\n先试几条该允许和该拒绝的，只打印将要启动的命令，不执行：\n  ro check " + quote(full(words[0])) + " <操作> 参数…" +
		"\n\n下一步，请人在自己的终端里运行：\n  ro approve " + quote(full(words[0])) +
		"\n已经接好真人批准的 agent 运行：\n  " + d.command(words[0])}
}

// rehearse 用还没启用的声明检查一条查询。
func (a *app) rehearse(s *source, words []string) answer {
	a.sources.Store(s.Name, func() (*source, error) { return s, nil })
	return a.plan(append([]string{s.Name}, words...))
}

func (d *draft) command(file string) string {
	return fmt.Sprintf("ro approve %s --sha256 %s --program-sha256 %s", quote(full(file)), d.sum, d.program.sum)
}

func readDraft(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, refuse("声明文件 %s 读不了：没有这个文件，或者没有权限", path)
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, refuse("声明文件 %s 不是普通文件，或者太大", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, refuse("声明文件 %s 读不了", path)
	}
	return data, nil
}

func full(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

var plainWord = regexp.MustCompile(`\A[\pL\pN_@%+=:,./-]+\z`)

// quote 让一个词能原样粘贴进 shell。
func quote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// facts 是 ro 自己核对出来的事实，不含声明里的说明文字。
func (a *app) facts(d *draft) string {
	lines := []string{"名字      " + d.Name}
	if old, err := a.recall(d.Name); err == nil && old.SHA256 == d.sum {
		lines[0] += "（同样的内容已经批准过）"
	} else if !errors.Is(err, fs.ErrNotExist) {
		lines[0] += "（会替换已有的同名临时适配）"
	}
	lines = append(lines, "程序      "+quote(d.program.written))
	if d.program.path != d.program.written {
		lines = append(lines, "实际文件  "+quote(d.program.path))
	}
	lines = append(lines, "程序哈希  "+d.program.sum, "声明哈希  "+d.sum,
		"到期      "+moment(d.until)+"，还有 "+remaining(d.until), "允许的操作")
	for _, key := range slices.Sorted(maps.Keys(d.Actions)) {
		line := "  ro " + usage(d.source, key)
		for i, name := range slices.Sorted(maps.Keys(d.Actions[key].Options)) {
			if i == 0 {
				line += "  选项"
			}
			line += " " + name
			if d.Actions[key].Options[name].Required {
				line += "（必须写）"
			}
		}
		lines = append(lines, line)
	}
	if by, _ := d.program.script(); by != "" {
		lines = append(lines, "注意：这是脚本，由 "+by+" 执行。只核对这一个文件，它再调用或加载的别的文件不核对")
	}
	return strings.Join(lines, "\n")
}

func remaining(t time.Time) string {
	left := time.Until(t).Round(time.Minute)
	if days := int(left.Hours()) / 24; days > 0 {
		return fmt.Sprintf("%d 天 %d 小时", days, int(left.Hours())%24)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", int(left.Hours()), int(left.Minutes())%60)
}

const (
	scriptBytes = 16 << 10
	scriptLines = 200
)

var interpreter = regexp.MustCompile(`\A/[A-Za-z0-9_./+-]{1,100}( [A-Za-z0-9_./+-]{1,40})?\z`)

// script 看程序是不是脚本，返回解释器那一行和全文。太长或不是文本时没有全文。
func (p *program) script() (by, body string) {
	f, err := os.Open(p.path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	data := make([]byte, scriptBytes+1)
	n, _ := f.ReadAt(data, 0)
	data = data[:n]
	if !strings.HasPrefix(string(data), "#!") {
		return "", ""
	}
	first, _, _ := strings.Cut(string(data[2:]), "\n")
	if by = strings.TrimSpace(first); !interpreter.MatchString(by) { // 这行字由脚本作者决定，不能混进 ro 自己的话里
		by = "写法不寻常的解释器"
	}
	if n > scriptBytes || !utf8.Valid(data) || strings.Count(string(data), "\n") > scriptLines {
		return by, ""
	}
	return by, string(data)
}

// revealed 把看不见的字符写成 <U+200B> 这样。
func revealed(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || seen(r) {
			b.WriteRune(r)
		} else if r == '\t' {
			b.WriteString("    ")
		} else {
			fmt.Fprintf(&b, "<U+%04X>", r)
		}
	}
	return b.String()
}

// margin 给每一行加上行号，按终端宽度折行，折出来的行也留空边。
// 顶格的只有 ro 自己的话，所以别人写的内容冒充不了 ro 的提示。
func margin(text string, width int) string {
	var b strings.Builder
	for i, line := range strings.Split(strings.TrimSuffix(revealed(text), "\n"), "\n") {
		fmt.Fprintf(&b, "%4d | ", i+1)
		used := 7
		for _, r := range line {
			size := 1
			if r >= utf8.RuneSelf { // 不同终端对这些字符的宽度算法不一样，一律按宽的算
				size = 2
			}
			if used+size >= width {
				b.WriteString("\n     | ")
				used = 7
			}
			b.WriteRune(r)
			used += size
		}
		b.WriteString("\n")
	}
	return b.String()
}

// terminal 说明一个文件是不是终端，以及有多宽。
func terminal(f *os.File) (width int, yes bool) {
	var size struct{ rows, cols, x, y uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size)))
	if errno != 0 {
		return 0, false
	}
	if size.cols == 0 {
		return 80, true
	}
	return int(size.cols), true
}

func (a *app) approve(words []string) answer {
	if len(words) == 0 {
		return a.approved()
	}
	if words[0] == "--help" {
		return usageOfApprove()
	}
	file, given, err := approveWords(words)
	if err != nil {
		return fault(err)
	}
	data, err := readDraft(file)
	if err != nil {
		return fault(err)
	}
	d, err := a.vet(data) // 之后只用这份内容，不再读文件
	if err != nil {
		return fault(refuse("没有启用，草稿还不能用：%v", err))
	}
	for _, h := range [][2]string{{given["--sha256"], d.sum}, {given["--program-sha256"], d.program.sum}} {
		if h[0] != "" && h[0] != h[1] {
			return fault(refuse("没有启用：哈希对不上，声明或程序和确认时看到的不一样。重新执行 ro check，再请人确认"))
		}
	}
	how := "terminal"
	if width, yes := terminal(os.Stdout); yes && onTerminal() {
		err = a.ask(d, width)
	} else {
		how = "sha256"
		err = a.vouched(file, given)
	}
	if err != nil {
		return fault(err)
	}
	// 确认要花时间，程序可能在这期间换掉，也可能刚装上同名的正式数据源。
	again, err := a.vet(d.text)
	if err != nil {
		return fault(refuse("没有启用：%v", err))
	}
	if again.program.path != d.program.path || again.program.sum != d.program.sum {
		return fault(refuse("没有启用：确认期间程序文件变了，重新来一次"))
	}
	if err := a.save(d, how); err != nil {
		return fault(refuse("没有启用：%v", err))
	}
	return answer{state: hit, body: fmt.Sprintf("已启用临时适配 %s，%s 到期。看用法：ro %s --help；撤销：ro revoke %s", d.Name, moment(d.until), d.Name, d.Name)}
}

func onTerminal() bool {
	_, yes := terminal(os.Stdin)
	return yes
}

func approveWords(words []string) (file string, given map[string]string, err error) {
	wrong := refuse("用法：ro approve <声明文件> [--sha256 <声明的哈希> --program-sha256 <程序的哈希>]")
	given = map[string]string{}
	for i := 0; i < len(words); i++ {
		name, value, joined := strings.Cut(words[i], "=")
		if name != "--sha256" && name != "--program-sha256" {
			if file != "" || strings.HasPrefix(words[i], "-") {
				return "", nil, wrong
			}
			file = words[i]
			continue
		}
		if !joined && i+1 < len(words) {
			i++
			value = words[i]
		}
		if value == "" || given[name] != "" {
			return "", nil, wrong
		}
		given[name] = strings.ToLower(value)
	}
	if file == "" {
		return "", nil, wrong
	}
	return file, given, nil
}

// vouched 处理不在终端里的批准。ro 分不清命令是不是真的有人看过，所以默认不接受。
func (a *app) vouched(file string, given map[string]string) error {
	if !a.Approve.WithoutTerminal {
		return refuse("没有启用：这里不是终端，没有人能确认。请人在自己的终端里运行：ro approve %s\n"+
			"不要用伪终端或别的办法代替人确认。如果这个 agent 能让真人批准命令，由人在 config.json 里打开 approve.without_terminal，见 ro approve --help", quote(full(file)))
	}
	if a.Approve.Session != "" {
		if why := a.outside(a.Approve.Session); why != "" {
			return refuse("没有启用：这条命令没有经过真人批准（%s）", why)
		}
	}
	if len(given) != 2 {
		return refuse("没有启用：不在终端里要写明批准的是哪一份，--sha256 和 --program-sha256 都要有。用 ro check %s 给出的命令", quote(file))
	}
	return nil
}

// ask 在终端里把全部内容给人看，要求照着输入一个随机的词。
func (a *app) ask(d *draft, width int) error {
	if why := a.foreign(a.Approve.DenyEnv, a.Approve.DenyParents); why != "" {
		return refuse("没有启用：%s。请人在自己的终端里运行", why)
	}
	if width < 40 {
		return refuse("没有启用：终端太窄，看不清内容。拉宽到 40 列以上再来")
	}
	var b strings.Builder
	lines := strings.Count(strings.TrimSuffix(string(d.text), "\n"), "\n") + 1
	fmt.Fprintf(&b, "要临时启用的声明，共 %d 行，带行号的都是草稿原文：\n\n%s\n", lines, margin(string(d.text), width))
	if by, body := d.program.script(); body != "" {
		fmt.Fprintf(&b, "程序是一个脚本，全文如下：\n\n%s\n", margin(body, width))
	} else if by != "" {
		b.WriteString("程序是一个脚本，太长或不是文本，没有显示。先自己看过它再确认。\n\n")
	}
	code := strings.ToLower(rand.Text()[:6])
	fmt.Fprintf(&b, "以下是 ro 核对的结果：\n%s\n\n确认每个操作都只读不写，再输入 %s 并回车启用。输入别的或直接回车就取消：", a.facts(d), code)
	emit(os.Stdout, b.String())
	if typed, err := line(os.Stdin); err != nil || strings.TrimSpace(typed) != code {
		return refuse("没有启用，什么都没改")
	}
	return nil
}

// line 读一行。逐字节读，不多拿后面的内容。
func line(f *os.File) (string, error) {
	var got []byte
	for one := make([]byte, 1); len(got) < 200; {
		n, err := f.Read(one)
		if n == 1 && one[0] == '\n' {
			return string(got), nil
		}
		if err != nil {
			return "", err
		}
		got = append(got, one[:n]...)
	}
	return "", errors.New("太长")
}

// save 写下批准记录。先写临时文件再改名，和别的批准、撤销同时进行时也不会留下半份。
func (a *app) save(d *draft, how string) error {
	if err := os.MkdirAll(a.approvals(), 0o700); err != nil {
		return err
	}
	if err := a.drawer(); err != nil {
		return err
	}
	data, err := json.Marshal(approval{
		Format: 1, SHA256: d.sum, Program: d.program.path, ProgramSHA256: d.program.sum,
		Approved: time.Now().Format(time.RFC3339), How: how, Declaration: string(d.text),
	})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(a.approvals(), ".new-*") // 权限是 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), a.record(d.Name))
}

// approved 列出批准过的临时适配，失效和到期的也列，并说明原因。
func (a *app) approved() answer {
	if err := a.drawer(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fault(refuse("批准过的临时适配都不能用：%v", err))
	}
	var b strings.Builder
	for _, name := range a.adapters() {
		s, err := a.adapter(name)
		if err != nil {
			fmt.Fprintf(&b, "%s  [失效] %v\n", name, err)
			continue
		}
		fmt.Fprintf(&b, "%s  %s 到期，还有 %s  程序 %s  声明哈希 %s", name, moment(s.until), remaining(s.until), s.real, s.sum)
		if r, err := a.recall(name); err == nil {
			fmt.Fprintf(&b, "  %s %s", r.Approved, map[string]string{"terminal": "在终端里批准", "sha256": "凭哈希批准"}[r.How])
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return answer{state: hit, body: "没有批准过的临时适配。怎么写：ro approve --help"}
	}
	return answer{state: hit, body: b.String() + "撤销：ro revoke <名字>"}
}

// revoke 删掉批准记录。记录坏了、权限不对也能删，所以不先读它。
func (a *app) revoke(words []string) answer {
	if len(words) == 0 || !sourceName.MatchString(words[0]) {
		return fault(refuse("用法：ro revoke <名字>…。批准过的见 ro approve"))
	}
	var did, not []string
	for _, name := range words {
		err := fs.ErrNotExist
		if sourceName.MatchString(name) {
			err = os.Remove(a.record(name))
		}
		switch {
		case err == nil:
			did = append(did, name)
		case errors.Is(err, fs.ErrNotExist):
			not = append(not, "没有批准过 "+name)
		default:
			not = append(not, fmt.Sprintf("%s 撤销不了：%v", name, err))
		}
	}
	r := answer{state: hit}
	if len(did) > 0 {
		r.body = "已撤销 " + strings.Join(did, "、") + "。正在执行的查询不会中断"
	}
	if len(not) > 0 {
		r.state, r.note = failed, strings.Join(not, "；")
	}
	return r
}
