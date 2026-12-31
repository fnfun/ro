package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitBox 用正式发布的 git 声明和一个真仓库。
func gitBox(t *testing.T) (*box, string) {
	b := newBox(t)
	raw, err := os.ReadFile("../../sources/git.json")
	must(t, err)
	b.write("sources/git.json", string(raw))
	return b, b.repo()
}

func TestGitQueries(t *testing.T) {
	t.Parallel()
	b, _ := gitBox(t)
	b.expect(b.run(w("git log app --oneline -n 1")...), exitOK, "second", "!first")
	b.expect(b.run(w("git log app --oneline -1")...), exitOK, "second", "!first")
	b.expect(b.run(w("git log app --oneline -- b.txt")...), exitOK, "second", "!first")
	b.expect(b.run(w("git diff app HEAD~1..HEAD -- a.txt")...), exitOK, "+two", "!b.txt")
	b.expect(b.run(w("git grep app two HEAD -n")...), exitOK, "HEAD:a.txt:2:two")
	b.expect(b.run("git", "grep", "app", "-nie", "TWO", "HEAD"), exitOK, "HEAD:a.txt:2:two")
	b.expect(b.run(w("git grep app zzz HEAD")...), exitOK, "[无结果]")
	b.expect(b.run(w("git grep app zzz nope")...), exitFailed, "[失败]", "![无结果]")
	b.refuse(w("git push app"), w("git log app --output=/tmp/x"), w("git log app --ext-diff"), w("git log app -nX"), w("git grep app -O two HEAD"),
		[]string{"git", "log", "app", "-n", "5;id"})
}

func TestGitSubcommands(t *testing.T) {
	t.Parallel()
	b, _ := gitBox(t)
	head := b.git("rev-parse", "HEAD")
	b.expect(b.run(w("git show app HEAD:b.txt")...), exitOK, "b")
	b.expect(b.run(w("git show app HEAD --stat --format=%h%s -- b.txt")...), exitOK, "second", "b.txt", "!a.txt")
	b.expect(b.run(w("git show app :/first")...), exitOK, "first", "+one")
	b.expect(b.run(w("git log app -L 2,2:a.txt -s --oneline")...), exitOK, "second", "!first")
	b.expect(b.run(w("git log app -L :nothing:a.txt")...), exitFailed, "no match")
	b.expect(b.run(w("git log app HEAD~1..HEAD --oneline")...), exitOK, "second", "!first")
	b.expect(b.run(w("git blame app -L 2,2 HEAD -- a.txt")...), exitOK, "two", "!one")
	b.expect(b.run(w("git blame app -- a.txt")...), exitOK, "one", "two")
	b.expect(b.run(w("git ls-tree app HEAD~1 -r --name-only")...), exitOK, "a.txt", "!b.txt")
	b.expect(b.run(w("git rev-parse app HEAD")...), exitOK, head)
	b.expect(b.run(w("git rev-parse app --verify -q nope")...), exitOK, "没有这个版本")
	b.expect(b.run(w("git merge-base app HEAD HEAD~1")...), exitOK, b.git("rev-parse", "HEAD~1"))
	b.expect(b.run("git", "grep", "app", "-e", "one", "--or", "-e", "two", "--", "a.txt"), exitOK, "one", "two")
	b.expect(b.run(w("git grep app two")...), exitOK, "a.txt:two") // 不写版本时搜工作区
	b.expect(b.run(w("git grep app one -1")...), exitOK, "a.txt-two")

	origin := filepath.Join(b.root, "origin")
	b.git("clone", "-q", "--bare", ".", origin)
	b.git("remote", "add", "origin", origin)
	b.expect(b.run(w("git fetch app")...), exitOK, "new branch")
	b.expect(b.run(w("git fetch app")...), exitOK, "最新")
}

// 这些命令成功时可能什么都不输出，结果全在退出码里。说成“没有匹配”或“失败”都会让人得出相反的结论。
func TestGitAnswersGivenByExitCode(t *testing.T) {
	t.Parallel()
	b, _ := gitBox(t)
	for line, want := range map[string]string{
		"merge-base app --is-ancestor HEAD~1 HEAD": "退出码 0：是祖先", "merge-base app --is-ancestor HEAD HEAD~1": "退出码 1：不是祖先",
		"diff app HEAD HEAD": "退出码 0：没有差异", "diff app --quiet HEAD~1 HEAD": "退出码 1：有差异", "grep app -q two": "有匹配",
	} {
		b.expect(b.run(append([]string{"git"}, w(line)...)...), exitOK, want, "![无结果]", "![失败]")
	}
	b.expect(b.run(w("git diff app --exit-code HEAD~1 HEAD")...), exitOK, "+two", "退出码 1：有差异")
	b.expect(b.run(w("git merge-base app --is-ancestor nope HEAD")...), exitFailed, "nope")
}

// 仓库外的文件读不到：绝对路径、..、软链接、--no-index 都不行。
func TestGitStaysInsideTheRepository(t *testing.T) {
	t.Parallel()
	b, repo := gitBox(t)
	outside := filepath.Join(b.root, "outside.txt")
	other := filepath.Join(b.root, "private")
	must(t, exec.Command("git", "init", "-q", other).Run())
	must(t, os.Symlink(other, filepath.Join(b.root, "code/escape")))
	must(t, os.Symlink("/nonexistent/x", filepath.Join(repo, "dangling")))
	must(t, os.Mkdir(filepath.Join(b.root, "code/plain"), 0o755))
	b.refuse(w("git diff app "+outside+" "+outside), w("git diff app HEAD -- "+outside), w("git diff app --no-index a b"), w("git diff app ../../outside.txt ../../outside2.txt"),
		w("git diff app HEAD -- ../../outside.txt"), w("git diff "+b.root+" HEAD"), w("git diff app/../.. HEAD"), w("git diff escape HEAD"), w("git log plain"), w("git log app/a.txt"))
	for _, p := range w("out out/x gone/../a.txt /etc/hosts ~/x :/x :!/etc :(exclude)../x :(top)a.txt ://x dangling/x") {
		b.refuse([]string{"git", "log", "app", "--", p})
	}
	// 写在版本号位置的也一样，版本号里带的路径也不能走出去。
	must(t, os.Mkdir(filepath.Join(repo, "sub"), 0o755))
	for _, v := range w("sub/../../../outside.txt out/outside.txt out HEAD:../x HEAD:/etc/hosts HEAD:out/outside.txt HEAD~1..HEAD:../../x :../x ://etc/hosts :/../x :0:../x ~/x /etc/hosts :(top)../x") {
		b.refuse([]string{"git", "diff", "app", v, "a.txt"}, []string{"git", "show", "app", v}, []string{"git", "grep", "app", "x", v}, []string{"git", "rev-parse", "app", v}, []string{"git", "ls-tree", "app", v}, []string{"git", "blame", "app", v, "--", "a.txt"})
	}
	for _, o := range []string{"-L1,1:" + outside, "-L1,1:../../outside.txt", "-L1,1:sub/../../x", "-L:f:~/x", "-O" + outside, "--output=" + outside, "--contents=" + outside, "-S", "--no-index", "--textconv", "--stdin", "--show-signature", "--format", "--ext"} {
		b.refuse([]string{"git", "log", "app", o}, []string{"git", "show", "app", o})
	}
	b.refuse([]string{"git", "blame", "app", "--contents", outside, "--", "a.txt"}, []string{"git", "blame", "app", "--ignore-revs-file=" + outside, "--", "a.txt"}, w("git blame app -- out/outside.txt"), w("git blame app -- "+outside), w("git blame app a.txt"),
		[]string{"git", "grep", "app", "-f", outside}, w("git grep app --untracked x"), w("git grep app --no-index x"), w("git grep app x -- out"), w("git rev-parse app --git-path x"), w("git ls-tree app HEAD -- ../.."),
		w("git merge-base app /etc/hosts HEAD"), w("git fetch app --upload-pack=x"), w("git fetch app /tmp/x"), w("git cat-file app -p HEAD"), w("git config app -l"))
	b.expect(b.run(w("git log app -- a.txt :!b.txt :(exclude)b.txt *.go gone/x")...), exitOK)
	b.expect(b.run("git", "log", repo), exitOK)
	b.expect(b.run("batch", "git log ~/code/app"), exitOK)
}

// 仓库自己的配置能指定外部程序，查历史时不能把它们跑起来。
func TestGitRunsNoConfiguredPrograms(t *testing.T) {
	t.Parallel()
	b, repo := gitBox(t)
	ran := filepath.Join(b.root, "ran")
	hook := b.script("hook", "echo ran >> "+ran)
	for _, key := range []string{"diff.external", "diff.x.textconv", "diff.x.command", "gpg.program", "core.pager", "pager.log", "pager.diff", "pager.grep", "core.fsmonitor"} {
		b.git("config", key, hook)
	}
	b.git("config", "log.showSignature", "true")
	must(t, os.WriteFile(filepath.Join(repo, ".git/info/attributes"), []byte("*.txt diff=x\n"), 0o644))
	commit := strings.Replace(b.git("cat-file", "commit", "HEAD"), "\n\n", "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n\n", 1)
	file := filepath.Join(b.root, "commit")
	must(t, os.WriteFile(file, []byte(commit+"\n"), 0o644))
	b.git("update-ref", "HEAD", b.git("hash-object", "-t", "commit", "-w", file))
	for _, name := range []string{"reference-transaction", "pre-auto-gc"} {
		must(t, os.WriteFile(filepath.Join(repo, ".git/hooks", name), []byte("#!/bin/sh\n"+hook+"\n"), 0o755))
	}
	os.Remove(ran) // 上面几条 git 命令自己可能触发

	b.expect(b.run(w("git log app -p")...), exitOK, "+two")
	b.expect(b.run(w("git diff app HEAD~1..HEAD")...), exitOK, "+two")
	b.expect(b.run(w("git grep app two HEAD")...), exitOK)
	b.expect(b.run(w("git show app -p")...), exitOK, "+two")
	must(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\ntwo\nthree\n"), 0o644)) // 下面几条要读工作区
	b.expect(b.run(w("git diff app")...), exitOK, "+three")
	b.expect(b.run(w("git grep app three")...), exitOK, "a.txt")
	b.expect(b.run(w("git blame app -- a.txt")...), exitOK, "three")
	b.git("config", "remote.origin.url", ".")
	b.git("config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	b.expect(b.run(w("git fetch app")...), exitOK, "new branch")
	if _, err := os.Stat(ran); err == nil {
		t.Error("仓库配置里的程序被执行了")
	}
	b.git("log", "-p", "-1")
	if _, err := os.Stat(ran); err != nil {
		t.Error("样本不成立：直接用 git 也没有触发这些程序")
	}
}
