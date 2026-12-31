# Design

English | [简体中文](DESIGN.zh-CN.md)

## Boundaries

`ro` guards against misuse: an agent that writes the wrong command, misunderstands a request, or does a little more than it was asked. It turns "what may be queried" into a declaration that people can read and change.

**It cannot stop an agent that can run arbitrary commands as the same system user.** Such an agent can:

- Skip `ro` and run the underlying program directly.
- Change the declarations and settings in `~/.config/ro/`, or replace the `ro` program itself.
- Read a session ticket, or detach itself from its parent process, and so get around session limits.

The real safeguards are read-only accounts and running the agent as a separate system user or in a sandbox. `ro` also cannot protect against the following:

- A declaration that allows too much. The core does not know whether a command is really read-only, only whether it is declared.
- A malicious handler. Handlers are code that runs with the same permissions as `ro`, so they can start other programs themselves. Review them as carefully as the core.
- Underlying programs that leave their process group by becoming daemons. `ro` cannot clean those up, and it has no chance to clean up anything if it is killed with `SIGKILL`.
- Clean filters. When git reads the working tree (`diff` with fewer than two revisions, `grep` or `blame` without a revision), it runs the clean filters set in the repository's configuration, such as LFS. This does not happen when only commits are read.
- `git fetch`. It connects to the remote set in the repository's configuration, which can name an ssh command and a credential helper. It is the only git action that writes anything, and it only updates the local remote-tracking branches.
- Secrets the core does not recognise. The core only redacts forms like `token=` in links. Sensitive content in log text is up to the handler, which also only knows the common forms.
- Handlers that read files directly. `gopls` reads Go source, and `codegraph` reads the commit recorded in its index. The core has already checked the directory, and source files that are symlinks to somewhere outside it are not read, but that last part depends on the handler following the rules.

## Flow

```text
ro <source> <action> …
  1. Read the declaration of this source. Any mistake in it → the whole source is unavailable
  2. Check the session, action, arguments and options. Not declared → refused
  3. Run the preflight checks. Not passed → failed, nothing is run
  4. Run the underlying program, or start the handler. Every query a handler makes goes back through the argument checks in step 2 and is run by the core
  5. Remove control characters → redact → truncate → add the status line → print
```

| Behaviour | Ensured by |
|---|---|
| Actions, arguments and options that are not declared are refused | Core |
| A mistake in a declaration disables that source; a mistake in `config.json` or `values.json` disables everything | Core |
| No shell is involved, and an option and its value are passed as one word | Core |
| Only `PATH`, `HOME`, `USER`, `LANG`, `TZ`, `TMPDIR` and the environment variables named in the declaration are passed on. The core sets the first three itself and ignores the caller's values | Core |
| Time limits, and cleaning up the whole process group on exit, timeout or interruption | Core |
| Directories and paths cannot leave their range through `..` or symlinks | Core, if the declaration uses `dir` with `under` |
| Removing control characters, and truncating with a note | Core, for all output |
| Redaction | Core, or the handler if the declaration sets `own_mask` |
| Telling "no match", "incomplete" and "failed" apart | Core, with fixed states. If it takes several queries to tell, the handler decides |
| Use only within a certain session | Core checks it; an external integration plugin issues the tickets |
| A statement or API call that is really read-only | The declaration, plus read-only transactions and read-only accounts underneath |

## Configuration location

The location is always `<home directory>/.config/ro/`, with the home directory looked up in the system user database. A caller can change environment variables and arguments, so neither can move it, and `XDG_CONFIG_HOME` is not read either. If the user cannot be found, `ro` exits with an error instead of falling back to `HOME`.

The tests need a different directory. For that, the test binary doubles as the `ro` under test and passes the directory straight to `core.Run`. The entry point of the real program, `main.go`, has no switch for it.

Every top-level entry in `config.json` can be left out. The numbers and the `path` below are the defaults. There are no `sessions`, `checks` or `approve` by default; for `approve`, see [Approval](ADAPTERS.md#approval):

```json
{
  "path": "/usr/bin:/bin:/usr/sbin:/sbin",
  "timeout": 60, "max_output": 16000,
  "batch_items": 12, "batch_parallel": 6, "batch_seconds": 80, "handler_runs": 20,
  "sessions": {"owner-dm": {"env": "RO_TICKET", "tickets": "state/tickets.json", "deny_env": ["OTHER_AGENT"], "deny_parents": ["^(\\S*/)?other-agent( |$)"]}},
  "checks": {"gateway": {"tcp": "gateway.example:443", "seconds": 3, "unless_env": ["HTTPS_PROXY"], "hint": "Probably not on the internal network"}}
}
```

## Declaration format

Declarations are strict JSON. Unknown fields, duplicate fields, wrong letter case, missing fields, `null` and empty strings are all errors. Regular expressions use Go's RE2 syntax: matching time grows linearly with length, `\w` and `\d` match ASCII only, and a repeat count can be at most 1000.

**Data source**

| Field | Meaning |
|---|---|
| `format` | Always 1 |
| `name` | Same as the file name |
| `summary` | One sentence of description |
| `command` | The underlying program: an absolute path, `~/…`, `@private_value`, or just a name (looked up in `path`) |
| `handler` | The handler program, written the same way |
| `session` | Which session is required; a name from `sessions` in `config.json` |
| `needs` | Which preflight checks are required; names from `checks` in `config.json` |
| `timeout`, `max_output` | Seconds and characters, at most the limits in `config.json` |
| `env` | Fixed environment variables. A value can be `@private_value` |
| `env_from` | `@private_value`, pointing to a table `{"VARIABLE": "value"}`. Only the program in `command` gets these variables; the handler and actions with their own `command` do not. Use it to tell the program where its login information is, without putting the variable names in a public declaration |
| `env_pass` | Environment variables passed on unchanged from the caller. Cannot be `PATH`, `HOME`, `USER`, `LD_*`, `DYLD_*` or a ticket |
| `own_mask` | `true` means the handler does its own redaction, and the core only removes control characters from what it returns. For cases where the core's rule would hide too much, such as logs where `token=` is often followed by a public identifier |
| `define` | Names for common patterns. Patterns in the declaration can refer to them as `{name}`, so the same list is not copied around and then missed in one place. Definitions cannot refer to each other |
| `option_sets` | Groups of shared options. An action pulls them in with `use` |
| `actions` | Actions, with names of one to three words. Longer names are matched first |
| `expires` | Expiry time, only for [temporary adapters](ADAPTERS.md). A regular declaration that has it is unavailable |

A pattern can also contain `{@name}` to refer to a private value, which is matched literally. If the private value is an array, any one of its items matches.

**Action**: `summary`, `args`, `options`, and:

| Field | Meaning |
|---|---|
| `argv` | Arguments for the underlying program. `{name}` becomes the argument, `{options}` the checked options, and `{@name}` a private value. Every argument and option must be used. If an item is an array, its words are joined with spaces into one argument, and optional arguments without a value are left out. Values joined this way cannot contain whitespace, quotes or shell symbols |
| `use` | Which `option_sets` to include. Their names cannot clash with the action's own options |
| `handled` | Leave it to the handler. Use either this or `argv` |
| `internal` | Agents cannot use it directly; only the handler can request it |
| `command`, `env` | Use another underlying program for this action, or add environment variables, written as above. A value in `env` can also use `{name}`, if that argument always has exactly one value |
| `timeout` | Only for `internal` actions: the most seconds this one query may take. When it runs out, only this query counts as unanswered (exit code -1), and the handler can still use its other results. To leave time to report, the query is stopped at the latest 2 seconds before the whole command would time out |
| `lsp` | Only for `internal` actions: `command` is a language server, see below |
| `empty_exit` | If there is no output and the exit code is in this list, it counts as "no match" |
| `empty_stderr` | A regular expression. If the exit code is 0, there is no standard output and all of standard error matches it, it counts as "no match", and the message is added after the status line. If standard error says anything else as well, the output is shown as usual |
| `exits` | What an exit code means, for example `{"0": "is an ancestor", "1": "is not an ancestor"}`. Without output, the text becomes the result, so that it is not reported as "no match". With output and a non-zero code, the text is added after it, and it does not count as a failure |
| `digits` | Which option a form like `-5` stands for |

**Argument**, taking values in order:

| Field | Meaning |
|---|---|
| `name` | Lowercase letters, digits and `_` |
| `pattern`, `forbid` | A regular expression that must match the whole value; a regular expression that must not appear in it |
| `max_age` | Used with `pattern`: the value is a duration (`40m`, `1h30m`) or a point in time (RFC 3339) that goes back at most this far, such as `24h`. A duration of 0 often means "no limit", so it is refused |
| `enum` | An allowlist, or `@private_value`. The private value can be an array, or a lookup table such as `{"prod": "log-project-1"}`: the caller writes the name on the left, and the underlying program gets the value on the right |
| `type` | `dir`: must be inside a directory listed in `within`, and `marker` requires a certain marker file; `relpath`: a relative path; `pathspec`: the same, plus git prefixes such as `:!` and `:(exclude)`; `rev`: a git revision such as `a..b` or `HEAD:path`, where the path must also stay in range |
| `under` | Which `dir` argument the path is relative to. Symlinks along the way cannot leave it either |
| `optional`, `many` | May be left out; takes all remaining values |
| `after` | Takes the words after `--` |
| `unless` | This argument is not needed if the named option is given |

Exactly one of `pattern`, `enum` and `type` is required.

**Option**: also uses `pattern`, `forbid`, `max_age` and `enum`. With none of them, it is a switch without a value. There are also `summary`, `alias` (short form), `many`, `required`, `default` and `bare` (the value may be left out).

- If an option has a `default` and the caller did not write it, a note after the result says what was added. Otherwise, getting only the last few hundred lines could be mistaken for getting everything.
- If a long option may be written without a value, its short form takes one only as `-A=true`. `-Ao wide` means `-A -o wide`.
- `.N` in a name stands for a number: `--Tag.N.Key` allows `--Tag.1.Key`, `--Tag.2.Key` and so on, each counting as its own option.

## Handler protocol

A handler is started once per call, with the same environment variables and time limit as the underlying program. Standard input and output carry one JSON object per line, and its fields are checked just as strictly:

```text
core → handler  {"type":"call","action":"search","args":{"service":["api"],"text":["boom"]},"options":{"--limit":["5"]}}
handler → core  {"type":"run","action":"_count","args":["api","boom"]}
core → handler  {"type":"result","exit":0,"stdout":"…","stderr":"","truncated":false}
handler → core  {"type":"done","status":"ok","text":"…","note":""}
```

- `{"type":"runs","runs":[{"action":…,"args":…},…]}` asks the core to run several queries at once. The core replies with the same number of `result` lines in the same order. All of them are checked first, and if one is not allowed, none are run. At most `batch_parallel` run at the same time.
- A handler can query as often as it needs, up to `handler_runs` in total. Each entry in `runs` counts as one. `args` is written the way it would be on the command line, including options. A handler can only request actions in its own declaration that have an `argv`.
- Exit code -1 means the query was stopped at the time limit, and 127 means the program could not be started, for example because it is not installed (the reason is in `stderr`). Either way only this one query went unanswered, so the handler can try something else or report what it already has.
- `truncated` being true means that the original output was over 4 MiB and only the beginning is there. It cannot be used to say that something is absent.
- `status`: `ok` must have `text`; `empty` must not have `text`; `incomplete` and `failed` must give the reason in `note`; `refused` is for arguments that are wrong in a way the rules in the declaration cannot express, and must have `note` but no `text`. A result that contradicts itself is treated as a failure.
- If a handler requests a query that is not allowed, the whole call is treated as refused.

## Language servers

A language server such as `gopls` takes seconds to load a project, and can then answer many questions in a row, so it should not be started once per question. It can also do anything, such as renaming, editing files and running commands, so a handler should not talk to it directly either. Instead, the core starts it and forwards the requests:

```json
"_gopls": {
  "internal": true, "lsp": "repo", "command": "@gopls", "argv": ["serve"], "timeout": 55,
  "args": [
    {"name": "repo", "type": "dir", "within": "@git_roots", "marker": ".git"},
    {"name": "method", "enum": ["initialize", "textDocument/references"]},
    {"name": "params", "pattern": "\\{.*\\}"}
  ]
}
```

- `lsp` names the `dir` argument that is the project directory. There must also be a `method` with an allowlist, and `params`, a JSON object.
- The handler makes each request with an ordinary `run`. The core checks the arguments and the method name against the declaration, then makes sure that every file mentioned in `params` (every field whose name ends in `uri`, and every value containing `://`) is inside the project directory, symlinks included. Only then does it forward the request.
- The server is started and the handshake done on the first request. `initialize` simply returns the result of that handshake. Within one call, requests with the same start command and environment variables share one server.
- If the server asks for a file to be edited, the core answers that it was not. If it asks for settings, the core answers that there are none. Errors it reports are included in the `stderr` of every reply.
- When this `ro` call ends, the server and the processes it started end too. Nothing stays running, and `ro` keeps no cache of its own. Repeated queries get faster only through the language server's own cache in the home directory.
- If the server exits or runs out of time, it is not restarted, and every later request gets exit code -1. These requests do not count towards `handler_runs`; the time limit covers them.

## Session limits

The core knows nothing about any chat application. It only checks tickets:

1. Before running a command in an allowed session, the integration plugin generates a random ticket, puts it in an agreed environment variable, and writes its SHA-256 and expiry time to the ticket file: `{"<sha256 in hex>": <Unix seconds>}`. The file must be replaced by renaming. Tickets should be short-lived, and expired ones removed.
2. The declaration uses `session` to say which session it needs. The core checks that the ticket exists and has not expired.
3. Child processes inherit the ticket, so other agents started from the same session must be excluded as well: `deny_env` lists their environment variables, and `deny_parents` holds regular expressions that are matched against the command lines of the parent processes. Anchor them at the start (`^`), so that a command that merely has the word in its arguments is not caught. Both must be present; write `[]` if they are really not needed.

A session can also say `"sources": {"lark": "lark-bot"}`: in this session, `ro lark` uses the declaration `lark-bot.json`. This gives two kinds of session the same command with different permissions, see [LARK.md](LARK.md#in-group-chats-the-bots-own-permissions).

- The choice depends only on which session's ticket file lists the ticket. An expired ticket still counts and is then refused, so it never falls back to the original declaration. If both files list it, the replacement is used.
- The replacement must state this session in its own `session`, otherwise it is unavailable. It is shown under the name it replaces, and one declaration can replace only one source.

If any of the three cannot be determined (the file cannot be read, or the parent processes cannot all be found), the query is not allowed. Parent processes are looked up with the system's own `ps`. On minimal systems whose `ps` does not support the required arguments, sources of this kind cannot be used.

## Temporary adapters and approval

An agent can draft a declaration that a person then enables for at most 7 days. How to write one, all the limits, and what this cannot protect against are in [ADAPTERS.md](ADAPTERS.md). These are the design decisions behind it:

- **Same format, same checks.** A temporary adapter is an ordinary declaration with extra limits, and argument checks, time limits, redaction and truncation are the same. `ro check`, `ro approve` and every later use run the same code, so nothing becomes looser after approval.
- **Approval is a command of `ro` itself** and does not depend on any agent or chat application. How each agent connects belongs in its own integration notes or a small plugin, not in the core.
- **What was shown is what gets enabled.** The approved text is stored in `approved/` together with the hashes of the declaration and the program. The draft file is not read again, and any change makes the approval void.
- **If nobody can confirm, it is not enabled.** `ro` cannot tell whether an agent has really asked a person, so it accepts approval from outside a terminal only if `config.json` states that human approval has been set up on this machine. That can also require a session ticket, which the integration issues only after a person has agreed.
- **Regular declarations come first.** A temporary adapter cannot share a name with a regular data source or use its program, otherwise it could get around the limits written there.
