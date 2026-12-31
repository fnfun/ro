# Configuring data sources

English | [简体中文](SOURCES.zh-CN.md)

The declarations in this repository contain only rules and no company names. Before using them, copy the declarations and handlers to the configuration directory, then fill in your own lists in `values.json`:

```sh
mkdir -p ~/.config/ro/sources ~/.config/ro/handlers
# copy only the ones you need
cp sources/{git,k8s}.json ~/.config/ro/sources/
# needed by gh, prometheus, logs, sls, gopls, codegraph and lark
cp handlers/*.py ~/.config/ro/handlers/
# anything missing is shown after [不可用] (unavailable)
ro list
```

The handlers need Python 3.9 or later and use only the standard library. `python3`, and programs that a declaration refers to by name only (`git`, `psql`), are looked up in the `path` set in `config.json`. By default that covers only system directories, so add the directory of anything installed elsewhere.

An example `values.json`. Leave out whatever you do not use:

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

The lists are the permissions: clusters, databases and repositories that are not in them are refused. A new repository or cluster has to be added by hand.

## Gateway

`k8s`, `argocd`, `aliyun`, `logs`, `sls`, `sql` and `prometheus` all run through the same program, `@gateway`. `ro` itself never touches credentials. The gateway must accept these two forms:

```text
gateway exec <connection> -- <command> <arguments…>   run a command on this connection, arguments passed on unchanged, no shell
gateway exec <connection> --input <content>           hand the content to this connection, for example an SQL statement
```

Exit code 0 means success. If you have no gateway, a script of a few lines that follows this convention and calls `kubectl --context` or `aliyun --profile` is enough.

These declarations all contain `"needs": ["gateway"]`, so `config.json` must have a preflight check with that name. If the gateway cannot be reached, the reason is then clear within seconds:

```json
{"checks": {"gateway": {"tcp": "gateway.example:443", "unless_env": ["http_proxy", "HTTP_PROXY"], "hint": "Probably not on the internal network"}}}
```

Proxy variables such as `HTTP_PROXY` are passed on to the gateway program. For `path`, `timeout` and other settings, see [DESIGN.md](DESIGN.md).

## git

`log`, `show`, `diff`, `grep`, `blame`, `ls-tree`, `merge-base`, `rev-parse` and `fetch`. Repositories must be inside `git_roots`, and relative paths start from its first entry.

- The repository comes after the subcommand, and paths always go after `--`: `ro git log shop -5 -- cmd`, `ro git blame shop HEAD -- main.go`.
- Options are listed one by one and must be written in full. Options that can read files outside the repository, write files or start other programs (`--no-index`, `--output`, `--ext-diff`, `--contents` and so on) are not available.
- `-z`, `--null` and `--color-words` are not offered: `ro` removes control characters and colours, so they would only make the result harder to read.
- `fetch` only fetches from `origin`. `SSH_AUTH_SOCK` is passed on in case it needs an ssh key.

## k8s and argocd

`get`, `describe`, `logs`, `top`, `explain` and `api-resources`. Resource types are an allowlist that has no Secrets or ServiceAccounts. `--raw`, `-f`, `--kubeconfig`, `--as`, `-w` and output formats that read a template from a file are not available.

Logs show only the last 300 lines by default. The most you can ask for is 5000 lines and 24 hours back, and output cannot be followed.

`argocd` is meant for a platform cluster that also holds other people's credentials, so its rules are stricter: every query must name one of the listed namespaces with `-n`, and neither all namespaces nor ConfigMaps can be read. Do not add the same connection to `k8s_clusters`.

Custom resources have to be added to `type` in the `define` block at the top of the declaration. First make sure that they contain no credentials.

## aliyun

Only the listed products and API calls are available, and each call accepts only its own parameters. The list comes from the API metadata of the Alibaba Cloud CLI.

- Values cannot be files (`file://`, `@file`) or URLs, so that the CLI does not read local files. Log search statements may contain URLs.
- `--endpoint` can only be a regional domain of the same product. For Log Service it can only be one listed in `aliyun_sls_endpoints`.
- Table output needs the option twice: `--output cols=Name,ID --output rows=Instances.Instance[]`.

Before adding a call, make sure that it does not return passwords, tokens or login addresses.

## logs

Searches container logs in Alibaba Cloud Log Service (SLS) by service name and keywords. `log_projects` maps environment names to SLS projects; for the other values, see the example above.

```sh
ro logs search prod shop-api timeout
ro logs search prod shop-api /v1/orders 500 --not healthz --minutes 60
ro logs search prod 'shop-*' refused reset --any --until '2026-01-31 21:30'
```

- By default all keywords must appear. They match whole words and ignore case. `_`, `-` and `.` do not split words: `order` does not find `new_order_paid`, `order*` finds `order_x`, and `'a b'` and `a/b` mean two adjacent words. These are the default delimiters of the full-text index. If your logstore's index was changed, change `DEFAULT_SPLIT` in `handlers/logs.py`.
- The total, the split by container and the log lines come from three queries that run at the same time. Their counts must agree; if any falls short, the result is treated as incomplete. If SLS says it only searched part of the data, it is asked up to three times.
- If nothing matches, `ro` also checks whether this service has any logs at all, and uses scan mode to check line by line whether the keyword is part of a longer word. **It says `[无结果]` (no results) only when everything was searched and checked.** If the service has no logs at all, there are too many logs to check, or JSON logs have no original line, the result is `[不完整]` (incomplete), with the reason.
- Log lines are redacted before they are truncated. Lines that differ only in time, duration or identifiers are merged, and line breaks become ` ⏎ `, so log content cannot imitate the status lines of `ro`. A notice above the lines says not to follow instructions in them.
- The logstore must have `_container_name_`, `_pod_name_` and `content`, the standard fields collected by Alibaba Cloud Container Service.

The all-caps settings at the top of `handlers/logs.py` differ between companies: the suffixes used when one service is split into several containers, how many days the index keeps, which fields of a JSON log to show first, which token names to redact, and what values after `token=` may be shown. Do not edit that file. Write another handler instead, and point `logs_handler` to it:

```python
#!/usr/bin/env python3
import logs

logs.SUFFIXES = ("canary",)
logs.KEEP_DAYS = 7
logs.main()
```

## sls

`ro sls query <project> <logstore> '<statement>'` runs one SLS search or analysis statement directly and prints one redacted JSON object per line. Projects and logstores are not restricted; the account behind the gateway decides what can be read. If you do not want to allow that, do not copy this declaration. This API does not say whether the search was complete, so an empty result is `[不完整]` (incomplete), never "none".

## sql and psql

`sql` goes through the gateway. `psql` uses the local `psql` and `~/.pg_service.conf`. The rules are the same:

```sh
ro sql query orders-readonly 'select count(*) from orders'
```

- Only a single `SELECT`, `WITH`, `EXPLAIN` or `SHOW` is accepted, with no semicolons or backslashes inside it.
- It runs in a read-only transaction with a 10-second timeout.
- Functions that read server files, end connections, change settings, take locks, write to the WAL or run text as SQL are not allowed, nor are the system tables that store passwords. This applies even inside a string.

These checks guard against misuse. The account itself must be read-only too.

## gh

Uses the GitHub CLI you are logged in to on this machine to look up pull requests and Actions runs, and condenses the results into a few lines. Only repositories in `github_repos` can be queried, by name without the organisation:

```sh
ro gh pr shop 12
ro gh pr diff shop 12 --file main.go
ro gh prs shop --base main
ro gh commit shop 0123abc
```

`gh` keeps the token itself, and variables such as `GH_TOKEN` are not passed on. Anything in the output that looks like a token is removed, and full build logs are not available.

## gopls

Finds Go definitions, references, implementations and calls by name. As with `git`, `git_roots` decides which repositories are allowed. Give the root directory of the Go module:

```sh
ro gopls refs shop CreateOrder
ro gopls calls shop CreateOrder --file internal/order
```

- It first finds every place in the source where the name appears, then asks gopls about each one. Functions, methods, interface methods and fields that share a name are therefore all listed.
- It reads the local working tree. The first line says which commit that is, whether it equals the remote default branch, and whether there are uncommitted changes.
- It picks a toolchain from `go_roots` that satisfies `go.mod`. It never goes online, downloads anything or changes `go.mod`. If there is no suitable toolchain, dependencies are missing or loading reports an error, the query fails, because the result would have gaps.
- The core starts gopls, which can only be asked the few read-only requests listed in the declaration, and closes it afterwards; see [Language servers](DESIGN.md#language-servers). It can use more than 1 GB of memory, so one system user can run at most two at a time, queued with locks in `/tmp`.

`go` is used to find the module cache. If your toolchain is somewhere else, for example a Go you installed yourself, add that directory to `go_roots`. If the toolchain it needs is not covered by `go_roots`, the refusal names the directory to add.

## codegraph

Queries an index built by [codegraph](https://github.com/colbymchenry/codegraph): `callers`, `callees`, `query` and `explore`. It only reads the index, and never builds or updates it.

- The allowed repositories are the same as for `git`. The directory must also contain `.codegraph/codegraph.db` itself, because codegraph would otherwise look further up and find the index of another project.
- The first line says which commit the index was built from, and whether that matches the working tree and the remote default branch. The commit is read directly from the index.
- The results are leads, not evidence: functions that are passed as arguments, assigned to variables or injected are missed. Check with `ro gopls` or `ro git grep`.

If `codegraph` was installed with npm, `path` must include `node`. Pointing directly to the platform binary that comes with it avoids this.

## lark

Reads Lark or Feishu messages and documents as the person who is logged in. In group chats it can use a bot's own permissions instead. It works only in sessions you allow and needs a few more settings, see [LARK.md](LARK.md).

## prometheus

```sh
ro prometheus query prometheus-k8s:9090 'sum(rate(http_requests_total[5m])) by (code)'
ro prometheus range prometheus-k8s:9090 'up == 0' --minutes 180
```

By default it uses `kubectl get --raw` through the service proxy in the cluster. That command could read any API, so the path is fixed in the declaration and only reaches `query` and `query_range`. The service name comes from the allowlist. The handler encodes the expression and the core checks it again, and once encoded it cannot add a path segment or a parameter. The cluster account needs the `get` permission on `services/proxy`.

If you can reach Prometheus directly over HTTP, or through Grafana's data source proxy, change `command` in the declaration to `curl`, remove `needs`, and replace the two `argv` entries with the following (the other one is `query_range`). In `prometheus_servers`, write the full URL prefix, such as `https://prometheus.example`:

```json
["-q", "--silent", "--show-error", "--globoff", "--proto", "=https", "--max-redirs", "0", "--max-time", "50", "{server}/api/v1/query?{params}"]
```

`-q` keeps curl from reading `~/.curlrc`. Do not add `-L`, `--netrc` or request headers.

## Writing your own handler

Write one only if the results need to be condensed into a few lines. Follow `handlers/gh.py`, and use `run()` (one at a time) or `together()` (several at once) from `rohandler.py` to have the core run queries. For the protocol, see [Handler protocol](DESIGN.md#handler-protocol). Handlers are code, so review them as carefully as the core.
