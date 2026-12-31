package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"
)

// check 是执行前要先满足的条件，例如内网网关连得上。不满足就马上说清楚，不用等到超时。
type check struct {
	TCP       string   `json:"tcp"`        // 主机:端口
	Seconds   int      `json:"seconds"`    // 最多等多久，默认 3
	UnlessEnv []string `json:"unless_env"` // 设了这些环境变量（例如代理）就跳过，因为直连说明不了问题
	Hint      string   `json:"hint"`       // 连不上时给的提示
}

func (c check) problem() error {
	if _, port, err := net.SplitHostPort(c.TCP); err != nil || port == "" {
		return errors.New("tcp 要写成 主机:端口")
	}
	if c.Seconds < 0 || c.Seconds > 10 {
		return errors.New("seconds 要在 1 到 10 之间")
	}
	return nil
}

// probe 试两次，偶尔丢一个包不算连不上。提示里不写地址，它可能是内网信息。
func (c check) probe(name string) error {
	for _, k := range c.UnlessEnv {
		if os.Getenv(k) != "" {
			return nil
		}
	}
	total := time.Duration(c.Seconds) * time.Second
	if total == 0 {
		total = 3 * time.Second
	}
	var err error
	for try := range 2 {
		if try > 0 {
			time.Sleep(total / 10)
		}
		ctx, cancel := context.WithTimeout(context.Background(), total*4/10)
		var conn net.Conn
		conn, err = new(net.Dialer).DialContext(ctx, "tcp", c.TCP)
		cancel()
		if err == nil {
			conn.Close()
			return nil
		}
	}
	var dns *net.DNSError
	var slow net.Error
	var errno syscall.Errno
	why := "连接失败"
	switch {
	case errors.As(err, &slow) && slow.Timeout():
		why = "连接超时"
	case errors.As(err, &dns):
		why = "域名解析失败"
	case errors.As(err, &errno):
		why = "连接失败，" + errno.Error()
	}
	hint := c.Hint
	if hint != "" {
		hint += "。"
	}
	return fmt.Errorf("连不上 %s（%s）。%s这次没有查到任何数据。不要反复重试，也不要换别的方式绕过", name, why, hint)
}
