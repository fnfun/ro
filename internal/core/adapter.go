package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// 临时适配是人批准后才启用的声明，写法见 docs/ADAPTERS.md。
// 检查草稿、批准、每次使用走的是同一个 vet，所以批准之后不会比批准时放宽。

const (
	longest    = 7 * 24 * time.Hour
	draftBytes = 32 << 10
	draftLines = 400 // 再长人就不会逐行看了
)

// draft 是一份通过了全部检查的临时适配。
type draft struct {
	*source
	text    []byte
	program *program
}

// approval 是批准记录，每份临时适配一个文件。声明存原文，之后改草稿文件不影响已经批准的。
type approval struct {
	Format        int    `json:"format"`
	SHA256        string `json:"sha256"`
	Program       string `json:"program"`
	ProgramSHA256 string `json:"program_sha256"`
	Approved      string `json:"approved"`
	How           string `json:"how"`
	Declaration   string `json:"declaration"`
}

// expired 是到期造成的拒绝。到期是正常结束，不像内容变了那样需要提醒。
type expired string

func (e expired) Error() string { return string(e) }
func (e expired) Unwrap() error { return refusal(e) }

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// vet 从头检查一份临时适配。
func (a *app) vet(data []byte) (*draft, error) {
	if err := legible(data); err != nil {
		return nil, err
	}
	s := &source{}
	if err := written(data, s); err != nil {
		return nil, err
	}
	if err := s.temporary(); err != nil {
		return nil, err
	}
	alone := &app{Host: a.Host, config: a.config, draft: true}
	if err := alone.checkSource(s, s.Name); err != nil {
		return nil, err
	}
	p, err := inspect(s.Command)
	if err != nil {
		return nil, fmt.Errorf("程序 %s %w", s.Command, err)
	}
	if err := a.allowed(p); err != nil {
		return nil, fmt.Errorf("程序 %s %w", s.Command, err)
	}
	if err := a.unclaimed(s.Name, p); err != nil {
		return nil, err
	}
	s.real, s.sum = p.path, digest(data)
	return &draft{s, data, p}, nil
}

// legible 要求人看到的就是全部内容（不合法的 UTF-8 由解析 JSON 时拒绝）：没有看不见的字符，没有藏在转义里的字符，也没有长到不会逐行看。
func legible(data []byte) error {
	if len(data) > draftBytes || bytes.Count(data, []byte("\n")) > draftLines {
		return fmt.Errorf("太长，最多 %d 行、%d KB。只留这次要用的操作", draftLines, draftBytes>>10)
	}
	line, escaped := 1, false
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		switch {
		case escaped && !strings.ContainsRune(`"\/`, r):
			return fmt.Errorf(`第 %d 行用了转义 \%c。字符串里只能用 \" 和 \\，别的字符直接写出来，人才看得见`, line, r)
		case r == '\n':
			line++
		case r != '\t' && !seen(r):
			return fmt.Errorf("第 %d 行有看不见或会打乱显示的字符 U+%04X，去掉它（空格用普通空格，换行只用 \\n）", line, r)
		}
		escaped = r == '\\' && !escaped
		i += size
	}
	return nil
}

// rightward 是从右往左写的文字，会让同一行里别的字符换位置。
var rightward = &unicode.RangeTable{
	R16: []unicode.Range16{{0x0590, 0x08ff, 1}, {0xfb1d, 0xfdff, 1}, {0xfe70, 0xfeff, 1}},
	R32: []unicode.Range32{{0x10800, 0x10fff, 1}, {0x1e800, 0x1efff, 1}},
}

// seen 说明一个字符在终端里是不是看得见，并且只占自己的位置。
func seen(r rune) bool {
	if r < utf8.RuneSelf {
		return ' ' <= r && r <= '~'
	}
	return unicode.IsGraphic(r) && !unicode.IsSpace(r) && !unicode.IsMark(r) && r != 0x2800 &&
		!unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, rightward)
}

// temporary 检查临时适配比正式声明多出来的限制。一次说完，免得改一处报一处。
func (s *source) temporary() error {
	var wrong []string
	add := func(bad bool, format string, v ...any) {
		if bad {
			wrong = append(wrong, fmt.Sprintf(format, v...))
		}
	}
	until, err := time.Parse(time.RFC3339, s.Expires)
	left := time.Until(until)
	switch {
	case s.Expires == "":
		add(true, "缺少 expires，写到期时间，最多 7 天，例如 %q", tomorrow())
	case err != nil:
		add(true, "expires 要写成带时区的时间，例如 %q", tomorrow())
	case left <= 0:
		add(true, "expires 已经过了（%s），例如改成 %q", s.Expires, tomorrow())
	default:
		add(left > longest, "expires 离现在超过 7 天，例如改成 %q", tomorrow())
	}
	add(!filepath.IsAbs(s.Command), "command 要写程序的绝对路径，例如 \"/usr/local/bin/mytool\"，不能只写名字，也不能用 ~ 或 @")
	add(s.Handler != "", "不能用 handler，只能直接调用一个程序")
	add(s.Session != "", "不能用 session")
	add(len(s.Env) > 0 || s.EnvFrom != "" || len(s.EnvPass) > 0, "不能用 env、env_from、env_pass，程序拿不到额外的环境变量")
	add(s.OwnMask, "不能用 own_mask，打码由 ro 来做")
	for _, key := range slices.Sorted(maps.Keys(s.Actions)) {
		act := s.Actions[key]
		add(act.Command != "" || len(act.Env) > 0, "操作 %s：不能写 command 和 env，整份声明只能用一个程序", key)
		add(act.LSP != "" || act.Internal || act.Handled || act.Timeout != 0,
			"操作 %s：不能写 lsp、internal、handled、timeout，它们只配合 handler 使用", key)
	}
	s.until = until
	switch len(wrong) {
	case 0:
		return nil
	case 1:
		return errors.New(wrong[0])
	}
	return fmt.Errorf("有 %d 处不符合临时适配的限制：\n- %s", len(wrong), strings.Join(wrong, "\n- "))
}

// program 是要启动的程序文件。
type program struct {
	written string // 声明里写的路径
	path    string // 软链接都解开以后的路径
	info    os.FileInfo
	sum     string
}

func inspect(path string) (*program, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("不存在。用 command -v <名字> 查它的绝对路径")
		}
		return nil, fmt.Errorf("读不了：%v", err)
	}
	if strings.ContainsFunc(path+real, func(r rune) bool { return !seen(r) }) {
		return nil, errors.New("的路径里有看不见的字符")
	}
	info, err := os.Stat(real)
	switch {
	case err != nil:
		return nil, fmt.Errorf("读不了：%v", err)
	case !info.Mode().IsRegular() || info.Mode()&0o111 == 0:
		return nil, errors.New("不是可以执行的文件")
	case info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0:
		return nil, errors.New("会以别的用户身份运行（setuid/setgid），不能用")
	}
	sum, err := digestFile(real)
	if err != nil {
		return nil, errors.New("的内容读不了，没法记下它的哈希")
	}
	return &program{path, real, info, sum}, nil
}

func digestFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// same 说明另一个路径是不是同一个程序，包括改了名的副本。大小一样却读不了的，按一样算。
func (p *program) same(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != p.info.Size() {
		return false
	}
	if os.SameFile(info, p.info) {
		return true
	}
	sum, err := digestFile(path)
	return err != nil || sum == p.sum
}

// omnipotent 是什么都能做的程序：限制它的参数也限制不了它能干什么，或者它本来就是用来改东西的。
var omnipotent = func() map[string]bool {
	all := map[string]bool{}
	for name := range strings.FieldsSeq(`
		sh bash zsh dash ash ksh mksh csh tcsh fish pwsh powershell elvish nu xonsh rbash busybox toybox coreutils
		python pypy pythonw ipython perl ruby irb node nodejs deno bun php lua luajit tclsh wish expect osascript swift
		java jshell groovy scala kotlin julia r rscript erl elixir iex ghci runghc racket guile sbcl clojure bb dotnet mono m4 awk gawk
		mawk nawk sed gsed ed ex vi vim nvim view rvim emacs nano less more man gdb lldb sqlite sqlite3 psql mysql
		env xargs find gfind fd parallel nohup nice timeout gtimeout time stdbuf setsid script sudo doas su chroot nsenter
		unshare arch setarch xcrun xcodebuild taskset ionice chrt flock runuser pkexec capsh fakeroot bwrap firejail
		ld-linux ld-linux-x86-64 ld-linux-aarch64 ld-musl-x86_64 ld-musl-aarch64 strace ltrace dtrace watch screen tmux at batch crontab launchctl systemctl systemd-run open caffeinate
		ssh scp sftp rsync curl wget wget2 httpie http https xh aria2c nc ncat netcat socat telnet ftp lftp openssl rclone
		mosh autossh
		go gofmt cargo rustc gcc g++ cc c++ clang tcc make gmake cmake ninja bazel gradle mvn ant npm npx pnpm yarn
		corepack bunx uv uvx pip pipx poetry gem bundle brew apt apt-get dnf yum apk pacman nix nix-shell port
		rm mv cp ln dd tee install truncate shred chmod chown chgrp mkdir rmdir touch kill pkill killall tar zip unzip
		mount umount diskutil defaults shutdown reboot halt`) {
		all[name] = true
	}
	return all
}()

// general 说明一个文件名是不是属于上面这些程序。python3.12、bash-5.2 这类带版本号的写法也算。
func general(path string) bool {
	name, _, _ := strings.Cut(strings.ToLower(filepath.Base(path)), ".")
	return omnipotent[name] || omnipotent[strings.TrimRight(name, "0123456789-_")]
}

// allowed 拒绝什么都能做的程序，用软链接或改了名的副本也一样。
func (a *app) allowed(p *program) error {
	const why = "是什么都能做、或用来改东西的程序，限制参数也管不住，不能用。换成专门做这件只读查询的命令行工具"
	for _, path := range []string{p.written, p.path} {
		if general(path) {
			return fmt.Errorf("（%s）%s", filepath.Base(path), why)
		}
	}
	if self, err := os.Executable(); err == nil && p.same(self) {
		return errors.New("就是 ro 自己")
	}
	dirs := append(filepath.SplitList(a.Path), "/bin", "/usr/bin", "/sbin", "/usr/sbin", "/usr/local/bin", "/opt/homebrew/bin")
	dirs = append(dirs, filepath.SplitList(os.Getenv("PATH"))...)
	slices.Sort(dirs)
	for _, dir := range slices.Compact(dirs) {
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if full := filepath.Join(dir, f.Name()); general(full) && p.same(full) {
				return fmt.Errorf("和 %s 内容相同，%s", full, why)
			}
		}
	}
	return nil
}

// unclaimed 要求不和正式数据源重名，也不用它们的程序，否则就能绕开正式声明里的限制。
func (a *app) unclaimed(name string, p *program) error {
	if _, err := os.Lstat(a.file(name)); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("已经有正式数据源 %s，换一个 name", name)
	}
	for _, other := range a.names() {
		// 只要知道它用哪些程序，不管整份声明能不能用；连 JSON 都不是就没法知道，按不允许处理。
		var s struct {
			Command string `json:"command"`
			Handler string `json:"handler"`
			Actions map[string]struct {
				Command string `json:"command"`
			} `json:"actions"`
		}
		data, err := os.ReadFile(a.file(other))
		if err != nil || json.Unmarshal(data, &s) != nil {
			return fmt.Errorf("正式数据源 %s 的声明读不了，没法确认有没有用同一个程序。先把它修好", other)
		}
		taken := fmt.Errorf("正式数据源 %s 已经在用程序 %s，请直接用 ro %s", other, p.written, other)
		if full, err := a.program(s.Handler); s.Handler != "" && err == nil && p.same(full) {
			return taken
		}
		commands := []string{s.Command}
		for _, act := range s.Actions {
			commands = append(commands, act.Command)
		}
		for _, command := range commands {
			full, err := a.program(command)
			if command == "" || err != nil {
				continue // 没装，或者私有值没配置，它自己也用不了
			}
			if base := filepath.Base(full); p.same(full) || base == filepath.Base(p.written) || base == filepath.Base(p.path) {
				return taken
			}
		}
	}
	return nil
}

func (a *app) approvals() string { return filepath.Join(a.Conf, "approved") }

func (a *app) record(name string) string { return filepath.Join(a.approvals(), name+".json") }

// adapters 是有批准记录的名字，不管还有没有效。
func (a *app) adapters() []string {
	files, _ := os.ReadDir(a.approvals())
	var names []string
	for _, f := range files {
		if name, ok := strings.CutSuffix(f.Name(), ".json"); ok && sourceName.MatchString(name) {
			names = append(names, name)
		}
	}
	return names
}

// private 要求文件是自己的，别的用户不能读写，否则里面的批准不算数。
func private(info os.FileInfo, path string) error {
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != os.Getuid() {
		return fmt.Errorf("%s 不属于当前用户", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s 的权限太宽，别的用户也能访问。确认没人动过，再执行 chmod go= %s", path, quote(path))
	}
	return nil
}

// drawer 检查放批准记录的目录。还没有时返回 fs.ErrNotExist。
func (a *app) drawer() error {
	info, err := os.Lstat(a.approvals())
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s 不是目录", a.approvals())
	}
	return private(info, a.approvals())
}

// recall 读出一份批准记录。没有时返回 fs.ErrNotExist。
func (a *app) recall(name string) (*approval, error) {
	if err := a.drawer(); err != nil {
		return nil, err
	}
	path := a.record(name)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	broken := fmt.Errorf("批准记录 %s 坏了", path)
	if err != nil {
		return nil, broken
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, broken
	}
	if err := private(info, path); err != nil {
		return nil, err
	}
	r := &approval{}
	data, err := io.ReadAll(io.LimitReader(f, 4*draftBytes))
	if err != nil || written(data, r) != nil || r.Format != 1 || digest([]byte(r.Declaration)) != r.SHA256 {
		return nil, broken
	}
	return r, nil
}

// adapter 取出一份批准过的临时适配，从头核对一遍。没有批准过时两个返回值都是空的。
func (a *app) adapter(name string) (*source, error) {
	r, err := a.recall(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var d *draft
	if err == nil {
		if until := r.expiry(); !until.After(time.Now()) {
			return nil, expired(fmt.Sprintf("临时适配 %s 已经在 %s 到期。还要用就改 expires，请人重新批准：ro approve <文件>", name, moment(until)))
		}
		d, err = a.vet([]byte(r.Declaration))
	}
	switch {
	case err != nil:
	case d.Name != name:
		err = errors.New("批准记录的文件名和里面的声明对不上")
	case d.program.path != r.Program || d.program.sum != r.ProgramSHA256:
		err = errors.New("程序文件在批准之后变了")
	}
	if err != nil {
		return nil, refuse("临时适配 %s 已失效：%v。还要用就请人重新批准：ro approve <文件>", name, err)
	}
	return d.source, nil
}

// expiry 是到期时间；读不出来时返回很久以后，留给 vet 去说明哪里不对。
func (r *approval) expiry() time.Time {
	var s struct {
		Expires string `json:"expires"`
	}
	json.Unmarshal([]byte(r.Declaration), &s)
	if t, err := time.Parse(time.RFC3339, s.Expires); err == nil {
		return t
	}
	return time.Now().Add(2 * longest)
}

func moment(t time.Time) string { return t.Local().Format("2006-01-02 15:04 -07:00") }

// current 在启动程序前再核对一次。batch 和前置检查可能让执行比读声明晚很多，这期间可能到期、被撤销，程序也可能被换掉。
func (a *app) current(s *source) error {
	if s.until.IsZero() {
		return nil
	}
	now, err := a.adapter(s.Name)
	if err != nil {
		return err
	}
	if now == nil || now.sum != s.sum {
		return refuse("临时适配 %s 刚刚被撤销或换掉了，没有执行", s.Name)
	}
	return nil
}
