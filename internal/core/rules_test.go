package core

import (
	"encoding/json/v2"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func w(line string) []string { return strings.Fields(line) }

// 没声明的操作、参数、选项、选项值都拒绝。
func TestUndeclaredIsRefused(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.refuse(w("nope x"), w("../sources/demo ok"), w("DEMO ok"), w("demo"), w("demo push"), w("demo ok extra"), w("demo ok -x"), w("demo ok --output=/tmp/x"),
		w("demo echo -x"), w("logs _count svc x"), w("k8s delete cluster-a pod"), w("k8s get cluster-b pods"), w("k8s logs cluster-a pod-1 -f"),
		w("k8s logs cluster-a pod-1 --tail=5000"), w("k8s get cluster-a pods -n a -n b"), w("k8s get cluster-a pods -n"), w("k8s get cluster-a pods -- x"),
		[]string{"k8s", "get", "cluster-a", "pods", "-n", "a;id"}, []string{"demo", "echo", "a\xffb"}, w("metrics range prom:9090 up"))
}

// 取密钥的几种写法，换哪种都要拒绝。
func TestSecretsAreRefused(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	path := "/api/v1/namespaces/x/secrets"
	b.refuse(w("k8s get cluster-a --raw "+path), w("k8s get cluster-a --raw="+path), w("k8s get cluster-a pods --raw "+path), w("k8s get cluster-a "+path),
		w("cloud kms GetSecretValue"), w("cloud kms GetSecretValue --SecretName x"), w("cloud ecs GetPasswordData"), w("cloud ecs DeleteInstance"))
	for _, what := range w("secrets secret/a Secrets pods,secrets secrets.v1. all configmaps") {
		b.refuse(w("k8s get cluster-a " + what))
	}
	b.has(b.plan(w("cloud ecs DescribeInstances --RegionId r-1")...), "ecs", "DescribeInstances", "--RegionId=r-1")
}

func TestSQLIsReadOnly(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.has(b.plan("sql", "query", "db-a", "select 1\n from t"), "BEGIN READ ONLY; SET LOCAL statement_timeout='10s'; select 1\n from t; COMMIT;")
	b.plan("sql", "query", "db-a", "SELECT offset_setvalue FROM t") // 名字里碰巧含有禁用的函数名
	b.refuse([]string{"sql", "query", "db-b", "select 1"})
	for _, q := range []string{"delete from t", "select 1; delete from t", "select 1; COMMIT; drop table t", `\copy t to 'x'`, "select pg_terminate_backend(1)",
		"SELECT PG_READ_FILE('x')", "with a as (select setval('s',1)) select 1", "selectx", "", "begin", "/**/delete from t"} {
		b.refuse([]string{"sql", "query", "db-a", q})
	}
}

// 长短写法、连写、默认值要得到同样的命令；拼不出确定含义的一律拒绝。
func TestOptionSpellings(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	want := b.plan(w("k8s get cluster-a pods --namespace=web --all-namespaces --output=wide")...)
	b.has(want, "--namespace=web", "--all-namespaces", "--output=wide", "pods")
	for _, same := range []string{"-n web -A -o wide", "-nweb -Aowide", "-n=web -Ao wide"} {
		if got := b.plan(w("k8s get cluster-a pods " + same)...); !slices.Equal(got, want) {
			t.Errorf("%s 得到 %q，应为 %q", same, got, want)
		}
	}
	b.has(b.plan(w("k8s logs cluster-a x")...), "--tail=300")
	if got := b.plan(w("k8s logs cluster-a x --tail 20")...); slices.Contains(got, "--tail=300") || !slices.Contains(got, "--tail=20") {
		t.Errorf("写了 --tail 就不该再用默认值：%q", got)
	}
	for _, bad := range []string{"-Aw", "-A=maybe", "-An", "-n a --namespace=b", "--names=x", "-é"} {
		b.refuse(w("k8s get cluster-a pods " + bad))
	}
}

// 参数原样到达底层程序，中途没有 shell；代入的值里就算有占位符也不会再展开。
func TestArgumentsAreLiteral(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	got := b.expect(b.run("demo", "echo", "a b", "$(id)", "`id`", ";id", "*", "", "中文", "é"), exitOK)
	if want := []string{"<a b>", "<$(id)>", "<`id`>", "<;id>", "<*>", "<>", "<中文>", "<é>"}; !slices.Equal(strings.Split(strings.TrimSpace(got.text), "\n"), want) {
		t.Errorf("得到 %q，应为 %q", got.text, want)
	}
	b.expect(b.run("demo", "pair", "{second}", "B"), exitOK, "<{second}/B>", "<x{first}>")
}

// 声明有任何一处不对，这个数据源整体不可用，别的不受影响。
func TestBrokenDeclaration(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	raw, err := os.ReadFile("testdata/sources/demo.json")
	must(t, err)
	var good object
	must(t, json.Unmarshal(raw, &good))
	with := func(more object) object {
		d := maps.Clone(good)
		maps.Copy(d, more)
		return d
	}
	one := func(act object) object { return with(object{"actions": object{"ok": act}}) }
	param := func(a object) object {
		maps.Copy(a, object{"name": "x"})
		return one(object{"args": []object{a}, "argv": []string{"{x}"}})
	}
	opt := func(name string, o object) object {
		return one(object{"argv": []string{"{options}"}, "options": object{name: o}})
	}
	text := func(old, new string) string {
		if !strings.Contains(string(raw), old) {
			t.Fatalf("样本里没有 %s", old)
		}
		return strings.Replace(string(raw), old, new, 1)
	}
	inner := func(more object) object {
		act := object{"internal": true, "argv": []string{"serve"}}
		maps.Copy(act, more)
		return with(object{"handler": "@self", "actions": object{"ok": object{"handled": true}, "_in": act}})
	}
	tree := object{"name": "d", "type": "dir", "within": []string{"/tmp"}}
	names, params := object{"name": "method", "enum": []string{"a"}}, object{"name": "params", "pattern": ".*"}
	dir, free := object{"name": "d", "type": "dir", "within": []string{"/tmp"}}, object{"name": "x", "pattern": ".*"}
	cases := map[string]any{
		"不是 JSON":          "{",
		"后面有多余内容":          string(raw) + "{}",
		"不认识的字段":           with(object{"typo": 1}),
		"字段重复":             text(`"timeout": 3`, `"timeout": 3, "timeout": 60`),
		"深处的字段重复":          text(`{"argv": ["ok"]}`, `{"argv": ["ok"], "argv": ["env"]}`),
		"操作重复":             text(`"ok": {`, `"ok": {"argv": ["env"]}, "ok": {`),
		"字段大小写不对":          text(`"timeout"`, `"Timeout"`),
		"会话写成 null":        with(object{"session": nil}),
		"会话写成空字符串":         with(object{"session": ""}),
		"没有这个会话":           with(object{"session": "nobody"}),
		"没有这个前置检查":         with(object{"needs": []string{"nothing"}}),
		"名字和文件名不同":         with(object{"name": "other"}),
		"格式版本不对":           with(object{"format": 2}),
		"没有操作":             with(object{"actions": object{}}),
		"超时超过上限":           with(object{"timeout": 61}),
		"输出超过上限":           with(object{"max_output": 99999}),
		"程序找不到":            with(object{"command": "no-such-program"}),
		"程序是相对路径":          with(object{"command": "bin/demo"}),
		"私有值没配置":           with(object{"command": "@missing"}),
		"正式声明写了有效期":        with(object{"expires": "2099-01-01T00:00:00Z"}),
		"让调用者决定 PATH":      with(object{"env_pass": []string{"PATH"}}),
		"把票据传下去":           with(object{"env_pass": []string{"RO_TICKET"}}),
		"参数没写允许什么":         param(object{}),
		"参数字段拼错":           param(object{"patern": ".*"}),
		"正则写错":             param(object{"pattern": "("}),
		"正则借括号逃出整体匹配":      param(object{"pattern": "a)|(?:b"}),
		"正则和名单都写了":         param(object{"pattern": "a", "enum": []string{"b"}}),
		"名单加禁止规则":          param(object{"enum": []string{"b"}, "forbid": "b"}),
		"名单是空的":            param(object{"enum": []string{}}),
		"目录没写范围":           param(object{"type": "dir"}),
		"类型不认识":            param(object{"type": "any"}),
		"路径的基准不存在":         param(object{"type": "relpath", "under": "nope"}),
		"argv 用了没声明的":      one(object{"argv": []string{"{y}"}}),
		"参数没用在 argv 里":     one(object{"args": []object{free}, "argv": []string{"ok"}}),
		"选项没用在 argv 里":     one(object{"options": object{"-n": object{}}, "argv": []string{"ok"}}),
		"没有 argv":          one(object{}),
		"多个值拼进一个词":         one(object{"args": []object{{"name": "x", "pattern": ".*", "many": true}}, "argv": []string{"a{x}"}}),
		"参数排在 many 后面":     one(object{"args": []object{{"name": "y", "pattern": ".*", "many": true}, free}, "argv": []string{"{x}", "{y}"}}),
		"必填排在可选后面":         one(object{"args": []object{{"name": "y", "pattern": ".*", "optional": true}, free}, "argv": []string{"{x}", "{y}"}}),
		"路径的基准可以不写":        one(object{"args": []object{with2(dir, "optional", true), {"name": "p", "type": "relpath", "under": "d", "after": true}}, "argv": []string{"{d}", "{p}"}}),
		"选项名不对":            opt("--", object{}),
		"正则引用了没定义的":        param(object{"pattern": "{nothing}"}),
		"正则引用了没配置的私有值":     param(object{"pattern": "{@nothing}"}),
		"define 借括号逃出整体匹配": with(object{"define": object{"x": "a)|(?:b"}}),
		"define 互相引用":      with(object{"define": object{"x": "a", "y": "{x}"}}),
		"时长上限没有配正则":        param(object{"enum": []string{"1h"}, "max_age": "24h"}),
		"时长上限写错":           param(object{"pattern": ".*", "max_age": "1 天"}),
		"没有这组共用选项":         one(object{"use": []string{"nothing"}, "argv": []string{"ok", "{options}"}}),
		"共用选项和自己的重名":       with(object{"option_sets": object{"s": object{"-n": object{}}}, "actions": object{"ok": object{"use": []string{"s"}, "options": object{"-n": object{"pattern": ".*"}}, "argv": []string{"{options}"}}}}),
		"共用选项写错":           with(object{"option_sets": object{"s": object{"-n": object{"pattern": "("}}}, "actions": object{"ok": object{"use": []string{"s"}, "argv": []string{"{options}"}}}}),
		"带编号的选项有默认值":       opt("--Tag.N.Key", object{"pattern": ".*", "default": "x"}),
		"没有命中的说法不是正则":      one(object{"argv": []string{"ok"}, "empty_stderr": "("}),
		"没有命中的说法交给解析程序":    with(object{"handler": "@self", "actions": object{"ok": object{"handled": true, "empty_stderr": "none"}}}),
		"同一个退出码两种意思":       one(object{"argv": []string{"ok"}, "empty_exit": []int{1}, "exits": object{"1": "有"}}),
		"选项拼进一个参数":         one(object{"options": object{"-n": object{}}, "argv": []any{[]string{"ok", "{options}"}}}),
		"默认值不合规则":          opt("--n", object{"pattern": "[0-9]", "default": "x"}),
		"自己打码却没有解析程序":      with(object{"own_mask": true}),
		"直接给 agent 的操作写限时": one(object{"argv": []string{"ok"}, "timeout": 1}),
		"操作的限时超过整份声明":      inner(object{"timeout": 4}),
		"操作的程序找不到":         inner(object{"command": "no-such-program"}),
		"交给解析程序的操作写了程序":    with(object{"handler": "@self", "actions": object{"ok": object{"handled": true, "command": "env"}}}),
		"操作的环境变量用了没声明的":    inner(object{"env": object{"A": "{y}"}}),
		"操作的环境变量用了可选参数":    inner(object{"env": object{"A": "{x}"}, "args": []object{with2(free, "optional", true)}}),
		"操作的环境变量用了选项":      inner(object{"env": object{"A": "{options}"}, "options": object{"-n": object{}}}),
		"路径的基准不是目录":        one(object{"args": []object{free, {"name": "p", "type": "relpath", "under": "x"}}, "argv": []string{"{x}", "{p}"}}),
		"操作的环境变量名不对":       inner(object{"env": object{"A=B": "x"}}),
		"语言服务器给 agent 直接用": one(object{"lsp": "d", "argv": []string{"serve"}, "args": []object{tree, names, params}}),
		"语言服务器没写目录":        inner(object{"lsp": "d", "args": []object{names, params}}),
		"语言服务器的目录不是目录":     inner(object{"lsp": "d", "args": []object{{"name": "d", "pattern": ".*"}, names, params}}),
		"语言服务器的方法不是名单":     inner(object{"lsp": "d", "args": []object{tree, {"name": "method", "pattern": ".*"}, params}}),
		"语言服务器没有 params":   inner(object{"lsp": "d", "args": []object{tree, names}}),
		"目录范围用了对照表":        param(object{"type": "dir", "within": "@places"}),
		"不带值却有默认值":         opt("--n", object{"default": "x"}),
	}
	b.values["places"] = object{"/tmp": "/etc"}
	b.write("values.json", b.values)
	for name, declaration := range cases {
		t.Run(name, func(t *testing.T) {
			b := &box{T: t, root: b.root, conf: b.conf, self: b.self}
			b.write("sources/demo.json", declaration)
			// 必须是声明本身不可用，不能是碰巧参数不对。
			b.expect(b.run("demo", "ok", "x"), exitRefused, "声明 demo 不可用")
		})
	}
	b.expect(b.run("plan", "k8s", "get", "cluster-a", "pods"), exitOK)
	b.expect(b.run("list"), exitOK, "demo  [不可用]", "k8s get")
	for _, act := range []object{{"timeout": 3, "command": "env", "env": object{"A": "{x}"}, "args": []object{free}}, {"lsp": "d", "args": []object{tree, names, params}}} {
		b.write("sources/demo.json", inner(act))
		b.expect(b.run("list"), exitOK, "!demo  [不可用]")
	}
	b.write("sources/demo.json", good)
	b.expect(b.run("demo", "ok"), exitOK) // 样本改之前是好的，上面的拒绝才有意义
}

// define 只是把同一条正则写一遍、用多处；代入以后仍然是整体匹配，私有值按原文匹配。
func TestSharedPatterns(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.values["org"], b.values["hosts"] = "a.b", []string{"x.y", "z"}
	b.write("values.json", b.values)
	b.write("sources/share.json", object{"format": 1, "name": "share", "command": "@args", "define": object{"kind": "pod|node"},
		"option_sets": object{"common": object{"--out": object{"pattern": "{kind}"}}},
		"actions": object{
			"get": object{"use": []string{"common"}, "args": []object{{"name": "a", "pattern": "{kind}(,{kind})*"}}, "argv": []string{"{options}", "{a}"}},
			"org": object{"args": []object{{"name": "a", "pattern": "{@org}/[a-z]{1,3}"}}, "argv": []string{"{a}"}},
			"at":  object{"args": []object{{"name": "a", "pattern": "[a-z@.]+", "forbid": "{@hosts}$"}}, "argv": []string{"{a}"}},
		}})
	b.has(b.plan(w("share get pod,node --out node")...), "pod,node", "--out=node")
	b.plan(w("share org a.b/xyz")...)
	b.plan(w("share at me@xoy")...)
	b.plan(w("share at me@x.yy")...) // 后面的 $ 对数组里每个值都算数
	b.refuse(w("share get pods"), w("share get xpod"), w("share get pod,"), w("share get pod --out nodes"), w("share org aXb/x"), w("share org a.b/wxyz"), w("share at me@x.y"), w("share at me@z"))
	for _, words := range []string{"share get pods", "share get pod --out nodes"} {
		b.expect(b.run(w(words)...), exitRefused, "{kind} 是 pod|node") // 不说明 {kind}，调用者看不懂该怎么改
	}
	b.expect(b.run("share", "get", "--help"), exitOK, "{kind} 是 pod|node")
}

func with2(o object, k string, v any) object {
	o = maps.Clone(o)
	o[k] = v
	return o
}

// 数据源不能占用 ro 自己的命令名，否则声明了也调用不到，还会混淆批准之类的命令。
func TestReservedNames(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	for _, name := range commands {
		path := filepath.Join(b.root, name+".json")
		raw, _ := json.Marshal(object{"format": 1, "name": name, "command": "@demo", "actions": object{"ok": object{"argv": []string{"ok"}}}})
		must(t, os.WriteFile(path, raw, 0o644))
		b.refuse([]string{"check", path})
	}
}

// 公共配置坏了，不知道哪些限制还算数，所以全部停用。
func TestBrokenConfigStopsEverything(t *testing.T) {
	t.Parallel()
	session := func(more object) object {
		s := object{"env": "RO_TICKET", "tickets": "t.json", "deny_env": []string{}, "deny_parents": []string{}}
		maps.Copy(s, more)
		maps.DeleteFunc(s, func(_ string, v any) bool { return v == nil })
		return object{"sessions": object{"s": s}}
	}
	for name, c := range map[string]any{
		"不认识的字段": object{"timeuot": 5}, "上限是 0": object{"timeout": 0}, "path 是相对路径": object{"path": "bin"},
		"会话没写怎么认别的代理": session(object{"deny_parents": nil}), "会话没写票据": session(object{"tickets": nil}), "前置检查没写端口": object{"checks": object{"x": object{"tcp": "host"}}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBox(t)
			b.write("config.json", c)
			b.refuse(w("demo ok"), w("list"))
		})
	}
	b := newBox(t)
	b.write("config.json", session(nil))
	b.write("sources/chat.json", "{")
	b.expect(b.run("demo", "ok"), exitOK)
	b.write("values.json", `{"demo": "/a", "demo": "/b"}`)
	b.refuse(w("demo ok"))
}

// 说明从声明生成：能用的都列出来，内部操作不露出来，参数和选项写明允许什么。
func TestHelpComesFromDeclarations(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.expect(b.run("list"), exitOK, "cloud ecs DescribeInstances", "--RegionId", "!_count", "chat get")
	b.expect(b.run("k8s", "--help"), exitOK, "k8s get", "k8s logs", "!cloud")
	b.expect(b.run("k8s", "logs", "--help"), exitOK, "cluster-a", "--tail", "300", "!--selector")
	b.expect(b.run("metrics", "_get", "--help"), exitRefused, "!query_range")
	b.expect(b.run("--help"), exitOK, b.conf, "k8s")
	b.expect(b.run("k8s", "logs", "cluster-a", "x", "--follow"), exitRefused, "--follow", "--tail") // 拒绝时要说清哪里不行、可以用什么
	b.expect(b.run("k8s", "exec"), exitRefused, "get", "logs")
	b.expect(b.run("logs", "nope"), exitRefused, "search", "!_count")
}

// check 能在安装前发现问题，并且不需要先放进配置目录。
func TestCheckCommand(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	b.expect(b.run("check", filepath.Join(b.conf, "sources/k8s.json")), exitOK, "k8s get")
	bad := filepath.Join(b.root, "bad.json")
	must(t, os.WriteFile(bad, []byte(`{"format": 1, "name": "bad", "comand": "x"}`), 0o644))
	b.expect(b.run("check", bad), exitRefused, "comand")
	b.refuse(w("check"), w("check /no/such.json"))
}
