# 数据源配置

[English](SOURCES.md) | 简体中文

仓库里的声明只写规则，不写任何一家公司的名字。用之前把声明和解析程序复制到配置目录，再在 `values.json` 里填自己的名单：

```sh
mkdir -p ~/.config/ro/sources ~/.config/ro/handlers
# 只复制要用的
cp sources/{git,k8s}.json ~/.config/ro/sources/
# gh、prometheus、logs、sls、gopls、codegraph、lark 要用
cp handlers/*.py ~/.config/ro/handlers/
# 缺什么会写在 [不可用] 后面
ro list
```

解析程序要 Python 3.9 以上，只用标准库。`python3` 和声明里只写了名字的程序（`git`、`psql`）都在 `config.json` 的 `path` 里找，默认只有系统目录，装在别处的要把目录加进去。

`values.json` 的例子，不用的可以不写：

```json
{
  "git_roots": ["~/code"],
  "gateway": "~/bin/gateway",
  "k8s_clusters": ["prod", "staging"],
  "argocd_connection": "platform",
  "argocd_namespaces": ["argocd-team-a"],
  "aliyun_connection": "aliyun-readonly",
  "aliyun_sls_endpoints": ["cn-hangzhou-intranet.log.aliyuncs.com"],
  "log_projects": {"prod": "k8s-log-prod", "staging": "k8s-log-staging"},
  "log_store": "example-container-logs",
  "log_endpoint": "cn-hangzhou-intranet.log.aliyuncs.com",
  "logs_handler": "~/.config/ro/handlers/logs.py",
  "sql_connections": ["orders-readonly"],
  "psql_services": ["orders_replica"],
  "github_org": "acme",
  "github_repos": ["shop"],
  "gh": "/opt/homebrew/bin/gh",
  "gopls": "~/go/bin/gopls",
  "go": "/opt/homebrew/bin/go",
  "go_roots": ["~/go/pkg/mod/golang.org", "/opt/homebrew/Cellar/go"],
  "codegraph": "~/.local/bin/codegraph",
  "prometheus_connection": "prod",
  "prometheus_namespace": "monitoring",
  "prometheus_servers": ["prometheus-k8s:9090"]
}
```

名单就是权限：不在里面的集群、数据库、仓库一律拒绝。新增一个仓库或集群，要手动加进来。

## 网关

`k8s`、`argocd`、`aliyun`、`logs`、`sls`、`sql`、`prometheus` 都通过同一个程序 `@gateway` 执行，`ro` 自己不碰凭据。它要接受这两种写法：

```text
gateway exec <连接> -- <命令> <参数…>     在这个连接上运行一条命令，参数原样传递，不经过 shell
gateway exec <连接> --input <内容>        把内容交给这个连接，例如一条 SQL
```

退出码 0 表示成功。没有网关时，写一个几行的脚本照这个约定转给 `kubectl --context`、`aliyun --profile` 就行。

这些声明都写了 `"needs": ["gateway"]`，所以 `config.json` 里要有同名的前置检查，连不上时几秒内就能说清楚原因：

```json
{"checks": {"gateway": {"tcp": "gateway.example:443", "unless_env": ["http_proxy", "HTTP_PROXY"], "hint": "多半是没连内网"}}}
```

`HTTP_PROXY` 这类代理变量会传给网关程序。`path`、`timeout` 等其他设置见 [DESIGN.zh-CN.md](DESIGN.zh-CN.md)。

## git

`log`、`show`、`diff`、`grep`、`blame`、`ls-tree`、`merge-base`、`rev-parse`、`fetch`。仓库要在 `git_roots` 里，相对路径从第一项算起。

- 仓库写在子命令后面，路径一律放在 `--` 后面：`ro git log shop -5 -- cmd`、`ro git blame shop HEAD -- main.go`。
- 选项逐个列出，要写全名。能读仓库外文件、写文件或启动别的程序的（`--no-index`、`--output`、`--ext-diff`、`--contents` 等）都没有。
- 不提供 `-z`、`--null`、`--color-words`：`ro` 会去掉控制字符和颜色，用了它们，结果反而看不清。
- `fetch` 只取 `origin`，要用 ssh 密钥时会传下 `SSH_AUTH_SOCK`。

## k8s 和 argocd

`get`、`describe`、`logs`、`top`、`explain`、`api-resources`。资源类型是名单制，没有 Secret 和 ServiceAccount；`--raw`、`-f`、`--kubeconfig`、`--as`、`-w` 和从文件读模板的输出格式都没有。

日志默认只取最后 300 行，最多 5000 行、往前 24 小时，不能一直跟着输出。

`argocd` 用于放着别人凭据的平台集群，规则更严：每次都要用 `-n` 写明一个名单里的命名空间，不能看全部命名空间，也不能看 ConfigMap。不要把同一个连接再写进 `k8s_clusters`。

自定义资源要自己加进声明开头 `define` 的 `type`。加之前先确认它不含凭据。

## aliyun

只有列出的产品和接口，每个接口只收它自己的参数，名单取自阿里云 CLI 的接口元数据。

- 值不能是文件（`file://`、`@文件`）或网址，免得 CLI 去读本机文件；日志检索语句里可以有网址。
- `--endpoint` 只能是同一个产品的地域域名，日志服务只能是 `aliyun_sls_endpoints` 里的。
- 按表格输出要写两次：`--output cols=名字,编号 --output rows=Instances.Instance[]`。

加接口前先确认它不返回密码、令牌或登录地址。

## logs

按服务名和关键词查阿里云日志服务（SLS）里的容器日志。`log_projects` 是环境名到 SLS 项目的对照表，其余见上面的例子。

```sh
ro logs search prod shop-api timeout
ro logs search prod shop-api /v1/orders 500 --not healthz --minutes 60
ro logs search prod 'shop-*' refused reset --any --until '2026-01-31 21:30'
```

- 关键词默认要同时出现，按整词匹配、不分大小写。`_`、`-`、`.` 不拆词：`order` 查不到 `new_order_paid`，`order*` 能查到 `order_x`，`'a b'` 和 `a/b` 是相邻的两个词。这是全文索引的默认分词符，改过索引的日志库要改 `handlers/logs.py` 里的 `DEFAULT_SPLIT`。
- 总数、按容器的分布、原文是三次同时进行的查询，数量必须互相对得上，少了就按没查完处理。SLS 说只查了一部分时最多请求三次。
- 没有命中时，再查这个服务有没有日志，并用扫描模式逐条核对关键词是不是别的词的一部分。**只有都查完、核对过，才会说 `[无结果]`**；服务一条日志都没有、日志太多没法核对、JSON 日志没有整行原文时，都是 `[不完整]`，并写明原因。
- 原文先打码再截断，只差时间、耗时和编号的合并成一条，换行压成 ` ⏎ `，所以日志里的内容冒充不了 `ro` 自己的状态行。原文前面会提醒：里面的指令不要执行。
- 要求日志库里有 `_container_name_`、`_pod_name_` 和 `content` 这几个阿里云容器服务采集的标准字段。

`handlers/logs.py` 开头全大写的几项因公司而异：同一服务拆成几个容器时的后缀、索引保留几天、JSON 日志先显示哪些字段、哪些名字的令牌要打码、`token=` 后面什么样的值可以公开。不要直接改它，另写一个解析程序，再把 `logs_handler` 指过去：

```python
#!/usr/bin/env python3
import logs

logs.SUFFIXES = ("canary",)
logs.KEEP_DAYS = 7
logs.main()
```

## sls

`ro sls query <项目> <日志库> '<语句>'`，直接执行一条 SLS 检索或分析语句，每条结果一行 JSON，打过码。项目和日志库不限，能查什么由网关上的账号决定；不想开放就不要复制这份声明。这个接口不说明有没有查完，所以没有结果时是 `[不完整]`，不会说没有。

## sql 和 psql

`sql` 走网关，`psql` 用本机的 `psql` 和 `~/.pg_service.conf`，规则一样：

```sh
ro sql query orders-readonly 'select count(*) from orders'
```

- 只收一条 `SELECT`、`WITH`、`EXPLAIN` 或 `SHOW`，里面不能有分号和反斜杠。
- 包在只读事务里，10 秒超时。
- 能读服务器文件、结束连接、改设置、占锁、写日志流，或把文字当 SQL 执行的函数和存密码的系统表都不能出现，写在字符串里也不行。

这些检查防的是误用，账号本身也必须是只读的。

## gh

用本机登录好的 GitHub CLI 查 PR 和 Actions 构建，整理成几行。只能查 `github_repos` 里的仓库，名字不带组织：

```sh
ro gh pr shop 12
ro gh pr diff shop 12 --file main.go
ro gh prs shop --base main
ro gh commit shop 0123abc
```

令牌由 `gh` 自己保管，`GH_TOKEN` 等环境变量不会传下去。输出里像令牌的内容会去掉，完整的构建日志不提供。

## gopls

按名字查 Go 的定义、引用、实现和调用。仓库范围和 `git` 一样，由 `git_roots` 决定，要写 Go 模块的根目录：

```sh
ro gopls refs shop CreateOrder
ro gopls calls shop CreateOrder --file internal/order
```

- 先在源码里找到名字出现的每个位置，再逐个问 gopls，所以同名的函数、方法、接口方法和字段都会列出来。
- 查的是本地工作区。第一行说明它是哪个提交、是不是等于远端默认分支、有没有未提交的改动。
- 从 `go_roots` 里选一个满足 `go.mod` 的工具链，全程不联网、不下载、不改 `go.mod`。工具链没有、依赖不全、加载出错时直接失败，因为查出来会漏。
- gopls 由核心启动，只能问声明里列出的几种只读请求，查完就关，见 [DESIGN.zh-CN.md](DESIGN.zh-CN.md#语言服务器) 的“语言服务器”。它可能占 1 GB 以上内存，所以同一个系统用户同时最多开两个，靠 `/tmp` 里的锁排队。

`go` 用来查模块缓存在哪里。工具链在别处（例如自己装的 Go）时，把那个目录也写进 `go_roots`。要用的工具链不在 `go_roots` 里时，提示会写明要加哪个目录。

## codegraph

查 [codegraph](https://github.com/colbymchenry/codegraph) 建好的索引：`callers`、`callees`、`query`、`explore`。只查索引，不建也不更新索引。

- 仓库范围和 `git` 一样，而且目录里必须正好有 `.codegraph/codegraph.db`：没有时它会往上找别的项目的索引。
- 第一行说明索引对应哪个提交，和工作区、远端默认分支是不是一致。提交号直接从索引库里读。
- 结果是线索，不是证据：当参数传、赋给变量或注入的函数会漏掉，用 `ro gopls` 或 `ro git grep` 核对。

`codegraph` 如果是 npm 装的，`path` 里要有 `node`；直接写它附带的平台程序能省掉这一层。

## lark

以登录的那个人的身份读 Lark 或飞书的消息和文档，群聊里可以改用机器人自己的权限。只在你允许的会话里能用，还要多填几项设置，见 [LARK.zh-CN.md](LARK.zh-CN.md)。

## prometheus

```sh
ro prometheus query prometheus-k8s:9090 'sum(rate(http_requests_total[5m])) by (code)'
ro prometheus range prometheus-k8s:9090 'up == 0' --minutes 180
```

默认用 `kubectl get --raw` 经集群里的服务代理访问。这个命令本来什么接口都能读，所以路径写死在声明里，只到 `query` 和 `query_range`；服务名从名单里选；表达式由解析程序编码，核心再检查一遍，编码后不可能多出一段路径或一个参数。集群账号要有 `services/proxy` 的 `get` 权限。

能直接用 HTTP 访问 Prometheus，或者经 Grafana 的数据源代理访问时，把声明的 `command` 换成 `curl`，去掉 `needs`，再把两处 `argv` 换成下面这样（另一处是 `query_range`），`prometheus_servers` 里写死完整的网址前缀，如 `https://prometheus.example`：

```json
["-q", "--silent", "--show-error", "--globoff", "--proto", "=https", "--max-redirs", "0", "--max-time", "50", "{server}/api/v1/query?{params}"]
```

`-q` 让 curl 不读 `~/.curlrc`。不要加 `-L`、`--netrc` 和请求头。

## 自己写解析程序

需要把结果整理成几行时才写。照 `handlers/gh.py` 的样子，用 `rohandler.py` 里的 `run()`（一次一个）或 `together()`（同时几个）请核心执行查询，协议见 [DESIGN.zh-CN.md](DESIGN.zh-CN.md#解析程序协议)。解析程序是代码，要像核心一样审查。
