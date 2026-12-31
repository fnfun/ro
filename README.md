# ro

English | [简体中文](README.zh-CN.md)

A read-only query CLI for AI agents. Each data source has one declaration file that lists the actions, arguments and options it allows. Anything not listed is refused.

The core handles validation, execution, time limits, redaction and truncation. The data sources themselves are existing command-line tools such as git, kubectl and gh.

Lark and Feishu chats and documents can be read with `ro lark`, see [docs/LARK.md](docs/LARK.md).

`ro` currently prints its messages in Chinese. This README shows them exactly as they appear, with an English explanation next to each.

| Read this | For |
|---|---|
| [docs/SOURCES.md](docs/SOURCES.md) | Setting up the included data sources, and what each one does not allow |
| [docs/DESIGN.md](docs/DESIGN.md) | Boundaries, declaration fields, the handler protocol and session limits |
| [skills/ro/SKILL.md](skills/ro/SKILL.md) | The skill that teaches an agent to use `ro` |

## Installation

Runs on macOS and Linux, on arm64 and amd64. Downloading does not need a GitHub account.

```sh
# your platform: darwin_arm64, darwin_amd64, linux_arm64 or linux_amd64
p=darwin_arm64
url=https://github.com/fnfun/ro/releases/download/v0.2.0
curl -fL -O "$url/ro_v0.2.0_$p.tar.gz" -O "$url/SHA256SUMS"
# on Linux: sha256sum -c --ignore-missing SHA256SUMS
shasum -a 256 -c --ignore-missing SHA256SUMS
tar -xzf "ro_v0.2.0_$p.tar.gz" && cd "ro_v0.2.0_$p"
./ro version
```

Then move `ro` to a directory on your PATH.

The binary is not signed or notarized by Apple. Downloads made with `curl` as above are not affected. If you download with a browser, macOS may block the program: check the checksum first, then run `xattr -d com.apple.quarantine ro` in the extracted directory.

With Go 1.21 or later you can also run `go install github.com/fnfun/ro@v0.2.0`, or clone the repository and run `go build -o ro .`. Go automatically downloads the version specified in `go.mod`. `go install` installs only the program, without `sources/` and `handlers/`, so take those from the repository or a release archive of the same version. A program installed this way shows its commit as `未知` (unknown) in `ro version`; the version number is still correct.

Then set up the configuration, in the extracted directory or the repository:

```sh
mkdir -p ~/.config/ro/sources
cp sources/git.json ~/.config/ro/sources/
# repositories under these directories can be queried
echo '{"git_roots": ["~/code"]}' > ~/.config/ro/values.json
ro list
```

The configuration always lives in `.config/ro/` under the current system user's home directory. The home directory is looked up in the system user database. `HOME` and other environment variables are ignored, and there is no flag to change the location.

| File | Contents |
|---|---|
| `sources/<name>.json` | Data source declarations. Changes take effect on the next command |
| `handlers/` | Handler programs, needed by some sources |
| `values.json` | Private values that declarations refer to as `@name`: directories, connection names, allowlists. Not needed if you have none |
| `config.json` | Shared settings: program search path, limits, sessions, preflight checks, approval. Defaults apply if it is missing |
| `approved/` | Temporary adapters a person has approved. Written by `ro approve`; do not edit |

## Usage

```sh
# list data sources and their actions
ro list
# show what an action allows
ro git log --help
ro git log my-repo --oneline -5
# paths go after --
ro git diff my-repo HEAD~1..HEAD -- src
ro batch 'git log my-repo -3' 'git grep my-repo TODO HEAD -n'
# show the command that would run, without running it
ro plan git log my-repo -5
```

| Exit code | Meaning |
|---|---|
| 0 | There are results, or `[无结果]` (no results): the query completed and nothing matched |
| 1 | `[失败]` (failed). `batch` also returns 1 if any of its queries exits with a non-zero code |
| 3 | `REFUSED`: not allowed by the rules |
| 4 | `[不完整]` (incomplete): the query did not cover everything, so do not read it as "nothing found" |
| 124 | `[超时]` (timed out): do not read it as "nothing found" |

## Data sources

The repository includes these declarations. They contain only rules, with no company or account names. You supply your own lists in `values.json`. A "gateway command" is a program of yours that runs one command on a named connection; a short script around `kubectl --context` is enough.

| Source | What it reads | Needs |
|---|---|---|
| `git` | Local repositories: history, diffs, search, blame | git |
| `gh` | Pull requests and Actions runs, for listed repositories | A logged-in GitHub CLI, handler |
| `k8s`, `argocd` | Kubernetes resources and logs, without Secrets | A gateway command |
| `aliyun` | A fixed list of Alibaba Cloud read APIs | A gateway command |
| `logs`, `sls` | Container logs in Alibaba Cloud Log Service | A gateway command, handler |
| `sql`, `psql` | One read-only SQL statement at a time | A gateway command, or `psql` with a service file |
| `prometheus` | Instant and range queries | A gateway command, handler |
| `gopls` | Go definitions, references, implementations, calls | gopls, Go, handler |
| `codegraph` | An existing codegraph index | codegraph, handler |
| `lark` | Lark or Feishu messages and documents, only in sessions you allow | lark-cli, a plugin that issues session tickets, handler |

"Handler" means the source also needs the Python programs in `handlers/` (Python 3.9 or later, standard library only). For the setup steps and the values each source needs, see [docs/SOURCES.md](docs/SOURCES.md).

## Skill for agents

[skills/ro/SKILL.md](skills/ro/SKILL.md) tells an agent when to use `ro`, what each result means and what to do when a query is refused. It works with any agent that can run commands. Copy the `skills/ro` directory to wherever your agent loads skills from, or have the agent read the file directly. [SKILL.zh-CN.md](skills/ro/SKILL.zh-CN.md) is a Chinese copy for people; agents do not load it.

## Temporary adapters

When a read-only tool has no declaration yet, an agent can draft one and a person can enable it for at most 7 days:

```sh
# print an example, then check the draft
ro check --example > draft.json
ro check draft.json
# try a query against the draft; this only prints the command
ro check draft.json show 42
# a person runs this in their own terminal and confirms
ro approve draft.json
# list what is approved, and revoke it
ro approve
ro revoke mytool
```

For the format, the limits and what this does not protect against, see [docs/ADAPTERS.md](docs/ADAPTERS.md).

## Writing a declaration

```json
{
  "format": 1,
  "name": "k8s",
  "summary": "Query clusters",
  "command": "kubectl",
  "actions": {
    "get": {
      "summary": "List resources",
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

Save this as `k8s.json`. (This is a shortened example that calls `kubectl` directly; the full version is `sources/k8s.json`.) Before checking it, set up what it refers to: add a list of clusters to `values.json`, for example `"clusters": ["staging"]`, and if `kubectl` is not in a system directory, change `command` to its absolute path. Then run `ro check k8s.json`, and once it passes, move the file into `sources/`.

Some guidelines:

- List what is allowed, not what is forbidden. The resource types above are an allowlist, so `secrets` cannot be queried because it is not on it.
- `pattern` must match the whole value. Argument values cannot start with `-`. An option and its value are always passed to the underlying program as a single word.
- If `command` is just a name, it is looked up in the `path` set in `config.json`, which covers only system directories by default. For programs installed elsewhere, use an absolute path.
- Put connection names, internal addresses and the like in `values.json`, and refer to them as `@name`, or as `{@name}` inside `argv`.
- Write a handler program only when you need to reshape the results or tell "nothing there" apart from "could not find out".

For all fields and the handler protocol, see [docs/DESIGN.md](docs/DESIGN.md).

## Development

```sh
go vet ./... && go test ./...
```

The tests use stub commands and temporary git repositories. They do not access the network or change your configuration.

### Releasing

Run this on the commit you want to release, with no uncommitted changes in the working tree. Go writes the version and commit into the binary from the git tag, so create the tag before building.

```sh
# replace v0.2.0 with the new version
v=v0.2.0
git tag -a "$v" -m "$v"
rm -rf dist && mkdir dist
for p in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
  d="ro_${v}_${p%/*}_${p#*/}"
  mkdir -p "dist/$d"
  CGO_ENABLED=0 GOOS="${p%/*}" GOARCH="${p#*/}" go build -buildvcs=true -trimpath -ldflags='-s -w' -o "dist/$d/ro" .
  git archive HEAD LICENSE NOTICE README.md README.zh-CN.md docs handlers skills sources | tar -xf - -C "dist/$d"
  # keep the local user name and file attributes out of the archive, using flags of the tar that ships with macOS
  COPYFILE_DISABLE=1 tar -C dist --uid 0 --gid 0 --uname root --gname root --no-xattrs -czf "dist/$d.tar.gz" "$d"
done
(cd dist && shasum -a 256 *.tar.gz > SHA256SUMS)
git push origin "$v"
gh release create "$v" dist/*.tar.gz dist/SHA256SUMS --verify-tag --prerelease --title "$v" --notes-file <release-notes>
```

## License

[Apache License 2.0](LICENSE). If you redistribute `ro`, include the license and the [NOTICE](NOTICE) file, and mark the files you changed. v0.2.0 was released under the MIT License.
