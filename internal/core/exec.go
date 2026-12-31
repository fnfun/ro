package core

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"
)

const (
	rawLimit = 4 << 20                // 每路输出最多留这么多，多余的读掉不存
	lingerer = 500 * time.Millisecond // 主进程结束后，等同组其他进程交完输出的时间
	farewell = 2 * time.Second        // 最后一次查询被中止后，留给解析程序交结果的时间
)

var (
	errTimeout = errors.New("超时")
	errStart   = errors.New("程序启动不了")
)

// live 是正在跑的进程组。被中止时整组结束，之后也不再启动新的。
// 启动时拿读锁，互不等待；killAll 拿写锁，等正在启动的登记完再动手，一个都不会漏。
var live struct {
	sync.RWMutex
	closed bool
	groups sync.Map // 进程组号
}

func killAll() {
	live.Lock()
	defer live.Unlock()
	live.closed = true
	live.groups.Range(func(pid, _ any) bool {
		syscall.Kill(-pid.(int), syscall.SIGKILL)
		return true
	})
}

// job 是一个跑在自己进程组里的程序。
type job struct {
	*exec.Cmd
	timer *time.Timer
}

// start 启动程序，到点就结束整组进程。
func (a *app) start(cmd *exec.Cmd, env []string, end time.Time) (*job, error) {
	cmd.Env, cmd.Dir, cmd.WaitDelay = env, "/", lingerer
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	live.RLock()
	defer live.RUnlock()
	if live.closed {
		return nil, errors.New("正在退出")
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w：%w", errStart, err)
	}
	pid := cmd.Process.Pid
	live.groups.Store(pid, true)
	return &job{cmd, time.AfterFunc(time.Until(end), func() { syscall.Kill(-pid, syscall.SIGKILL) })}, nil
}

// wait 等主进程结束，再清掉同组里剩下的。返回是不是按时结束的。
func (j *job) wait() (intime bool) {
	j.Wait()
	intime = j.timer.Stop()
	syscall.Kill(-j.Process.Pid, syscall.SIGKILL)
	live.groups.Delete(j.Process.Pid)
	return intime
}

// env 只包含固定的几项和声明里写明的，调用者的其他环境变量都不传。顺序固定，servers 靠它认出同一个服务器。
func (a *app) env(s *source) []string {
	env := []string{"PATH=" + a.Path, "HOME=" + a.Home, "USER=" + a.User}
	for _, k := range append([]string{"LANG", "TZ", "TMPDIR"}, s.EnvPass...) {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(s.Env)) {
		env = append(env, k+"="+s.Env[k])
	}
	return env
}

// capped 只留前 rawLimit 字节。
type capped struct {
	buf []byte
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := min(rawLimit-len(c.buf), len(p))
	c.buf = append(c.buf, p[:room]...)
	c.cut = c.cut || room < len(p)
	return len(p), nil
}

// result 是底层程序的一次执行结果，也是发给解析程序的消息。
type result struct {
	Type      string `json:"type"`
	Exit      int    `json:"exit"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

// command 是一次检查过的调用要启动的程序和环境变量。
func (a *app) command(c *call) (*exec.Cmd, []string) {
	argv, env := a.argv(c), a.env(c.src)
	for _, k := range slices.Sorted(maps.Keys(c.act.own)) {
		env = append(env, k+"="+c.act.own[k])
	}
	for _, k := range slices.Sorted(maps.Keys(c.act.Env)) {
		env = append(env, k+"="+a.words(c, c.act.Env[k])[0]) // 同名时后面的算数
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	if c.src.real != "" {
		cmd.Path = c.src.real // 启动核对过的那个文件，argv[0] 仍是声明里的写法
	}
	return cmd, env
}

// limit 算出这个操作该在什么时候停。own 为真说明是它自己的限时：到点只算这一次没查成，解析程序还能接着用别的结果，
// 所以总要给解析程序留一点时间说完。
func (act *action) limit(end time.Time) (stop time.Time, own bool) {
	if act.Timeout == 0 {
		return end, false
	}
	stop = time.Now().Add(time.Duration(act.Timeout) * time.Second)
	if last := end.Add(-farewell); last.Before(stop) {
		stop = last
	}
	return stop, true
}

// late 是一次查询到了自己的限时。退出码是负数，解析程序会当成没查完。
func (act *action) late() *result {
	return &result{Type: "result", Exit: -1, Stderr: "超过时限，已中止，没有得到结果"}
}

func (a *app) execute(c *call, end time.Time) (*result, error) {
	if err := a.current(c.src); err != nil {
		return nil, err
	}
	cmd, env := a.command(c)
	var out, errOut capped
	cmd.Stdout, cmd.Stderr = &out, &errOut
	end, own := c.act.limit(end)
	j, err := a.start(cmd, env, end)
	if err != nil {
		return nil, err
	}
	if !j.wait() {
		if own {
			return c.act.late(), nil
		}
		return nil, errTimeout
	}
	return &result{"result", cmd.ProcessState.ExitCode(), text(out.buf), text(errOut.buf), out.cut || errOut.cut}, nil
}
