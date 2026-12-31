package core

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// batch 并行执行多条查询，按给出的顺序打印。每条和单独执行走同一套检查。
func (a *app) batch(items []string) int {
	if len(items) == 0 {
		var err error
		if items, err = readItems(); err != nil {
			return show(fault(err), noteLimit)
		}
	}
	if len(items) == 0 || len(items) > a.BatchItems {
		return show(fault(refuse("batch 一次 1 到 %d 条，写成 ro batch '<命令>' '<命令>'，或从标准输入一行一条", a.BatchItems)), noteLimit)
	}
	type outcome struct {
		code int
		took time.Duration
		out  string
	}
	end := time.Now().Add(time.Duration(a.BatchSeconds) * time.Second)
	slots, outcomes := make(chan bool, a.BatchParallel), make([]chan outcome, len(items))
	for i := range items {
		outcomes[i] = make(chan outcome, 1)
	}
	go func() {
		for i, item := range items {
			slots <- true
			go func() {
				defer func() { <-slots }()
				begin := time.Now()
				r, limit := a.one(item, end)
				outcomes[i] <- outcome{exits[r.state], time.Since(begin), r.render(limit)}
			}()
		}
	}()
	code := 0
	for i, item := range items {
		r := <-outcomes[i]
		if r.code != 0 {
			code = 1
		}
		title := clean(strings.Join(strings.Fields(item), " "))
		emit(os.Stdout, fmt.Sprintf("=== [%d/%d] exit=%d %.1fs | %s\n%s\n", i+1, len(items), r.code, r.took.Seconds(), title, r.out))
	}
	return code
}

// readItems 从标准输入读命令，一行一条。
func readItems() ([]string, error) {
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		return nil, nil // 终端里没给命令，不要干等
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(os.Stdin, limit+1))
	if err != nil || len(data) > limit {
		return nil, refuse("标准输入读不了或太长")
	}
	var items []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); line != "" {
			items = append(items, line)
		}
	}
	return items, nil
}

func (a *app) one(item string, end time.Time) (answer, int) {
	words, err := split(item)
	if err != nil {
		return fault(refuse("命令的引号不完整")), noteLimit
	}
	if len(words) > 0 && slices.Contains(commands, words[0]) {
		return fault(refuse("batch 里只能写查询，不能用 %s", words[0])), noteLimit
	}
	if !time.Now().Before(end) {
		return fault(errTimeout), noteLimit
	}
	return a.run(words, end)
}

// split 按 shell 的引号规则分词，不做任何展开。
func split(s string) ([]string, error) {
	var words []string
	var word strings.Builder
	var quote rune
	open, escaped := false, false
	for _, r := range s {
		switch {
		case escaped:
			if quote == '"' && r != '"' && r != '\\' {
				word.WriteByte('\\')
			}
			word.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped, open = true, true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, open = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if open {
				words = append(words, word.String())
				word.Reset()
				open = false
			}
		default:
			word.WriteRune(r)
			open = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("引号不完整")
	}
	if open {
		words = append(words, word.String())
	}
	return words, nil
}
