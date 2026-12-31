package core

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// state 是一次查询的结果状态。
type state string

const (
	hit        state = "ok"         // 有结果
	empty      state = "empty"      // 查完了，没有命中
	incomplete state = "incomplete" // 没查完，不能当成没有
	failed     state = "failed"     // 失败
	refused    state = "refused"    // 规则不允许
	timeout    state = "timeout"    // 到时间中止
)

var exits = map[state]int{hit: 0, empty: 0, failed: 1, refused: 3, incomplete: 4, timeout: 124}

// answer 是一条命令的结果。
type answer struct {
	state  state
	body   string
	stderr string
	note   string // 说明，排在正文后面，不会被截断挤掉
	masked bool   // 解析程序已经自己打过码，核心只去控制字符
}

func fault(err error) answer {
	var r refusal
	switch {
	case errors.As(err, &r):
		return answer{state: refused, note: string(r)}
	case errors.Is(err, errTimeout):
		return answer{state: timeout, note: "到时间已中止，没有得到完整结果，不能当成没有。请缩小范围再查"}
	}
	return answer{state: failed, note: err.Error()}
}

const noteLimit = 2000

// render 是查询结果的唯一出口。先去控制字符、打码再截断，这样 token 不会被切成半截漏出去。
func (r answer) render(limit int) string {
	var out []string
	clean := clean
	if r.masked {
		clean = plain
	}
	body, stderr := clean(r.body), clean(r.stderr)
	if stderr != "" { // 错误信息至少保住四分之一的位置，不被很长的正文挤掉
		stderr = shorten(stderr, max(limit/4, limit-len([]rune(body))))
		limit -= len([]rune(stderr))
	}
	if body != "" {
		out = append(out, shorten(body, limit))
	}
	if stderr != "" {
		out = append(out, "[stderr]", stderr)
	}
	note := shorten(clean(r.note), noteLimit)
	switch r.state {
	case hit:
		if note != "" {
			out = append(out, note)
		}
	case empty:
		out = append(out, "[无结果] 查询正常完成，没有匹配的内容")
		if note != "" {
			out = append(out, note)
		}
	case incomplete:
		out = append(out, "[不完整] "+note)
	case failed:
		out = append(out, "[失败] "+note)
	case refused:
		out = append(out, "REFUSED: "+note)
	case timeout:
		out = append(out, "[超时] "+note)
	}
	return strings.Join(out, "\n")
}

var (
	linkToken = regexp.MustCompile(`(?i)((?:[?&;#]|%3F|%26)[\pL\pN_-]*token(?:=|%3D))[^ \t\r\n&"'<>()\[\]]+`)
	// 终端控制序列、控制字符，以及能让文字看起来和实际不一样的双向排版字符。
	control = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|[\x00-\x08\x0b-\x1f\x7f-\x{9f}\x{202a}-\x{202e}\x{2066}-\x{2069}]`)
)

func clean(s string) string { return linkToken.ReplaceAllString(plain(s), "${1}[已隐去]") }

func plain(s string) string { return control.ReplaceAllString(s, "") }

// text 把非法字节换成占位符。
func text(b []byte) string { return strings.ToValidUTF8(string(b), "\uFFFD") }

// shorten 按字符数截断，尽量停在行尾。
func shorten(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	head := string(r[:limit])
	if cut := strings.LastIndexByte(head, '\n'); cut > len(head)/2 {
		head = head[:cut]
	}
	return fmt.Sprintf("%s\n[已截断] 共 %d 字符，只显示前 %d；请缩小范围", head, len(r), len([]rune(head)))
}
