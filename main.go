// ro 是给 AI agent 用的只读查询命令行。每个数据源一份声明，没声明的一律拒绝。
package main

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/fnfun/ro/internal/core"
)

func main() {
	// 配置位置只认系统用户数据库里的主目录。HOME 能被调用者改，而且标准库查不到用户时会退回去读它，所以先清掉。
	os.Unsetenv("HOME")
	os.Unsetenv("USER")
	me, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil || !filepath.IsAbs(me.HomeDir) {
		fmt.Fprintln(os.Stderr, "[失败] 系统里查不到当前用户的主目录，不知道该读哪份配置")
		os.Exit(1)
	}
	os.Exit(core.Run(core.Host{
		Conf: filepath.Join(me.HomeDir, ".config", "ro"),
		Home: me.HomeDir,
		User: me.Username,
	}, os.Args[1:]))
}
