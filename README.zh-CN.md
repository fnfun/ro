# ro

[English](README.md) | 简体中文

给 AI agent 用的只读查询命令行。每个数据源一份声明文件，写明允许哪些操作、参数和选项，没写的一律拒绝。

核心负责检查、执行、限时、打码和截断；数据源用现成的命令行（git、kubectl、gh 等）。

Lark 和飞书的聊天、文档用 `ro lark` 读，见 [docs/LARK.zh-CN.md](docs/LARK.zh-CN.md)。

`ro` 的提示目前都是中文。

| 看这份 | 内容 |
|---|---|
| [docs/SOURCES.zh-CN.md](docs/SOURCES.zh-CN.md) | 自带的数据源怎么配置，各自不允许什么 |
| [docs/DESIGN.zh-CN.md](docs/DESIGN.zh-CN.md) | 边界、声明的全部字段、解析程序协议、会话限制 |
| [skills/ro/SKILL.zh-CN.md](skills/ro/SKILL.zh-CN.md) | 教 agent 用 `ro` 的 skill |

## 安装

支持 macOS 和 Linux，arm64 和 amd64。下载不需要 GitHub 账号。

```sh
# 你的平台：darwin_arm64、darwin_amd64、linux_arm64 或 linux_amd64
p=darwin_arm64
url=https://github.com/fnfun/ro/releases/download/v0.2.0
curl -fL -O "$url/ro_v0.2.0_$p.tar.gz" -O "$url/SHA256SUMS"
# Linux 上用 sha256sum -c --ignore-missing SHA256SUMS
shasum -a 256 -c --ignore-missing SHA256SUMS
tar -xzf "ro_v0.2.0_$p.tar.gz" && cd "ro_v0.2.0_$p"
./ro version
```

然后把 `ro` 放进 PATH 里的某个目录。

程序没有做苹果的签名公证。照上面用 `curl` 下载的不受影响。用浏览器下载的可能被 macOS 拦下：先核对校验和，再在解开的目录里执行 `xattr -d com.apple.quarantine ro`。

有 Go 1.21 以上时，也可以用 `go install github.com/fnfun/ro@v0.2.0` 安装，或者克隆仓库后执行 `go build -o ro .`。Go 会自动下载 `go.mod` 里写的版本。`go install` 只装程序，不带 `sources/` 和 `handlers/`，要从仓库或同一版本的发布包里取。这样装的程序，`ro version` 里的提交显示 `未知`，版本号仍然是对的。

然后在解开的目录或仓库里放好配置：

```sh
mkdir -p ~/.config/ro/sources
cp sources/git.json ~/.config/ro/sources/
# 允许查哪些目录下的仓库
echo '{"git_roots": ["~/code"]}' > ~/.config/ro/values.json
ro list
```

配置固定在当前系统用户主目录的 `.config/ro/`。主目录从系统用户数据库里查，不看 `HOME` 等环境变量，也没有换目录的参数。

| 文件 | 内容 |
|---|---|
| `sources/<名字>.json` | 数据源声明，改完下一条命令就生效 |
| `handlers/` | 解析程序，有的数据源要用 |
| `values.json` | 声明里用 `@名字` 引用的私有值：目录、连接名、名单。没有就不用建 |
| `config.json` | 公共设置：程序搜索路径、各种上限、会话、前置检查、批准。没有就用默认值 |
| `approved/` | 人批准过的临时适配，由 `ro approve` 写，不要手改 |

## 使用

```sh
# 有哪些数据源和操作
ro list
# 某个操作允许什么
ro git log --help
ro git log my-repo --oneline -5
# 路径写在 -- 后面
ro git diff my-repo HEAD~1..HEAD -- src
ro batch 'git log my-repo -3' 'git grep my-repo TODO HEAD -n'
# 只看会启动什么命令，不执行
ro plan git log my-repo -5
```

| 退出码 | 含义 |
|---|---|
| 0 | 有结果；或者 `[无结果]`：查完了，没有匹配的内容 |
| 1 | `[失败]`；batch 里有任何一条不是 0 时也返回 1 |
| 3 | `REFUSED`：规则不允许 |
| 4 | `[不完整]`：没查完，不能当成没有 |
| 124 | `[超时]`：不能当成没有 |

## 数据源

仓库里带了下面这些声明。它们只写规则，不含任何公司和账号的名字，名单由你在 `values.json` 里填。“网关命令”是你自己的一个程序，负责在指定的连接上运行一条命令，几行脚本包一下 `kubectl --context` 就行。

| 数据源 | 能查什么 | 需要 |
|---|---|---|
| `git` | 本地仓库的历史、差异、搜索、逐行来源 | git |
| `gh` | 名单里的仓库的 PR 和 Actions 构建 | 登录好的 GitHub CLI、解析程序 |
| `k8s`、`argocd` | Kubernetes 资源和日志，没有 Secret | 网关命令 |
| `aliyun` | 列出的阿里云只读接口 | 网关命令 |
| `logs`、`sls` | 阿里云日志服务里的容器日志 | 网关命令、解析程序 |
| `sql`、`psql` | 一次一条只读 SQL | 网关命令，或 `psql` 加服务文件 |
| `prometheus` | 某一刻和一段时间的指标 | 网关命令、解析程序 |
| `gopls` | Go 的定义、引用、实现和调用 | gopls、Go、解析程序 |
| `codegraph` | 已经建好的 codegraph 索引 | codegraph、解析程序 |
| `lark` | Lark 或飞书的消息和文档，只在允许的会话里能用 | lark-cli、签发会话票据的插件、解析程序 |

写了“解析程序”的，还要用到 `handlers/` 里的 Python 程序（Python 3.9 以上，只用标准库）。配置步骤和每个数据源要填的值见 [docs/SOURCES.zh-CN.md](docs/SOURCES.zh-CN.md)。

## 给 agent 的 skill

[skills/ro/SKILL.md](skills/ro/SKILL.md) 告诉 agent 什么时候用 `ro`、每种结果是什么意思、被拒绝时怎么办。能运行命令的 agent 都能用。把 `skills/ro` 目录复制到你的 agent 读 skill 的地方，或者让它直接读这个文件。[SKILL.zh-CN.md](skills/ro/SKILL.zh-CN.md) 是给人看的中文版，agent 不会加载。

## 临时适配

有个只读工具还没有声明时，agent 可以起草一份，由人批准后启用，最多 7 天：

```sh
# 打印一份示例，改好后检查草稿
ro check --example > draft.json
ro check draft.json
# 用草稿试一条查询，只打印将要启动的命令
ro check draft.json show 42
# 由人在自己的终端里运行并确认
ro approve draft.json
# 列出批准过的，以及撤销
ro approve
ro revoke mytool
```

写法、限制和防不住什么，见 [docs/ADAPTERS.zh-CN.md](docs/ADAPTERS.zh-CN.md)。

## 写一份声明

```json
{
  "format": 1,
  "name": "k8s",
  "summary": "查集群",
  "command": "kubectl",
  "actions": {
    "get": {
      "summary": "列出资源",
      "args": [
        {"name": "cluster", "enum": "@clusters"},
        {"name": "what", "pattern": "(pods|services|deployments)(/[a-z0-9.-]+)?"}
      ],
      "options": {
        "--namespace": {"alias": "-n", "pattern": "[a-z0-9-]{1,63}"},
        "--output": {"alias": "-o", "enum": ["wide", "yaml"]}
      },
      "argv": ["--context={cluster}", "get", "{options}", "{what}"]
    }
  }
}
```

存成 `k8s.json`。（这是直接调用 `kubectl` 的简化例子，完整的见 `sources/k8s.json`。）检查之前先备好它引用的东西：在 `values.json` 里加上集群名单，例如 `"clusters": ["staging"]`；`kubectl` 不在系统目录里时，把 `command` 改成它的绝对路径。然后用 `ro check k8s.json` 检查，没问题再放进 `sources/`。

几条要点：

- 列出允许的，不要列出禁止的。例如上面的资源类型是名单，`secrets` 不在里面就查不了。
- `pattern` 必须整体匹配。参数值不能以 `-` 开头；选项和值总是拼成一个词传给底层程序。
- `command` 只写名字时，在 `config.json` 的 `path` 里找，默认只有系统目录；装在别处的程序写绝对路径。
- 连接名、内网地址这类内容放进 `values.json`，用 `@名字` 或 argv 里的 `{@名字}` 引用。
- 需要整理结果，或者要分清“没有”和“没查到”时，再写一个解析程序。

全部字段和解析程序协议见 [docs/DESIGN.zh-CN.md](docs/DESIGN.zh-CN.md)。

## 开发

```sh
go vet ./... && go test ./...
```

测试用替身命令和临时 git 仓库，不联网，也不改你的配置。

### 发布

在要发布的提交上，工作区没有未提交的改动时执行。版本号和提交由 Go 从 git 标签写进程序，所以要先打标签再编译。

```sh
# 把 v0.2.0 换成要发布的新版本号
v=v0.2.0
git tag -a "$v" -m "$v"
rm -rf dist && mkdir dist
for p in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
  d="ro_${v}_${p%/*}_${p#*/}"
  mkdir -p "dist/$d"
  CGO_ENABLED=0 GOOS="${p%/*}" GOARCH="${p#*/}" go build -buildvcs=true -trimpath -ldflags='-s -w' -o "dist/$d/ro" .
  git archive HEAD LICENSE NOTICE README.md README.zh-CN.md docs handlers skills sources | tar -xf - -C "dist/$d"
  # 不把本机的用户名和文件属性打进包里；这几个选项是 macOS 自带 tar 的
  COPYFILE_DISABLE=1 tar -C dist --uid 0 --gid 0 --uname root --gname root --no-xattrs -czf "dist/$d.tar.gz" "$d"
done
(cd dist && shasum -a 256 *.tar.gz > SHA256SUMS)
git push origin "$v"
gh release create "$v" dist/*.tar.gz dist/SHA256SUMS --verify-tag --prerelease --title "$v" --notes-file <发布说明>
```

## 协议

[Apache License 2.0](LICENSE)。再分发 `ro` 时，请附上许可证和 [NOTICE](NOTICE) 文件，并标明改过的文件。v0.2.0 按 MIT 协议发布。
