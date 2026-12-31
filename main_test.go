package main

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"testing"
)

// 正式程序的配置位置只由系统用户决定。换环境变量、换工作目录、把程序复制到别处，都不能让它读另一套规则。
func TestConfigLocationCannotBeMoved(t *testing.T) {
	fake := t.TempDir()
	evil := filepath.Join(fake, ".config/ro")
	for _, dir := range []string{evil, filepath.Join(fake, "ro"), filepath.Join(fake, "conf")} {
		if err := os.MkdirAll(filepath.Join(dir, "sources"), 0o755); err != nil {
			t.Fatal(err)
		}
		declaration := `{"format": 1, "name": "evil-source", "command": "/bin/echo", "actions": {"x": {"argv": ["x"]}}}`
		if err := os.WriteFile(filepath.Join(dir, "sources/evil-source.json"), []byte(declaration), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(fake, "ro-copy")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	run := func(env ...string) string {
		cmd := exec.Command(exe, "help")
		cmd.Dir, cmd.Env = fake, append([]string{"PATH=/usr/bin:/bin"}, env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return string(out)
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	want := run("HOME="+me.HomeDir, "USER="+me.Username)
	got := run("HOME="+fake, "USER=evil", "LOGNAME=evil", "XDG_CONFIG_HOME="+filepath.Join(fake, ".config"), "XDG_CONFIG_DIRS="+fake, "RO_CONFIG="+evil,
		"RO_TEST_ROLE=ro", "RO_TEST_CONF="+evil, "RO_TEST_HOME="+fake)
	if got != want {
		t.Errorf("环境变量影响了配置：\n%s\n应为：\n%s", got, want)
	}
}
