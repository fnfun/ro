# Temporary adapters

English | [简体中文](ADAPTERS.zh-CN.md)

Sometimes you need a read-only command-line tool right now and `ro` has no declaration for it. An agent can draft one, a person reads all of it and approves it, and it stays enabled for at most 7 days. It stops working as soon as it expires, is revoked, or the declaration or the program changes in any way.

For something you need permanently, have a person write a regular data source in `~/.config/ro/sources/`.

## Steps

```sh
# 1. print a minimal example to start from
ro check --example > draft.json
# 2. check it; once it passes, this prints the command for the next step
ro check draft.json
# 3. try a few queries that should be allowed and a few that should not; this only prints the command, nothing runs
ro check draft.json show 42
# 4. a person runs this in their own terminal, reads everything and types the code shown on screen
ro approve draft.json
# 5. use it; ro list marks it as temporary (临时) and shows when it expires
ro mytool --help
ro mytool show 42
```

| Command | What it does |
|---|---|
| `ro approve` | Lists approved adapters with their expiry time, and why any of them no longer work |
| `ro revoke <name>…` | Revokes adapters. Later queries are refused at once; a running one is not interrupted. Needs no confirmation |
| `ro approve --help` | A summary of the format and the limits |

## Writing a draft

```json
{
  "format": 1,
  "name": "mytool",
  "summary": "What it looks up, in one sentence",
  "expires": "2030-01-02T03:04:05Z",
  "command": "/usr/local/bin/mytool",
  "actions": {
    "show": {
      "summary": "Show one record",
      "args": [{"name": "id", "pattern": "[0-9]{1,12}"}],
      "options": {
        "--format": {"enum": ["text", "json"], "default": "text"},
        "--verbose": {}
      },
      "argv": ["show", "{options}", "--", "{id}"]
    }
  }
}
```

`ro mytool show 42 --verbose` runs `/usr/local/bin/mytool show --verbose --format=text -- 42`. No shell is involved; each item is passed to the program as is, and a long option and its value are joined with `=` into one item.

| What | How |
|---|---|
| Program | `command` is an absolute path; find it with `command -v mytool`. One declaration can use only one program |
| Actions | Each key in `actions` is one to three words, such as `"show"` or `"item list"`. Include only subcommands you have confirmed to be read-only |
| Fixed words | Write them directly in `argv`. The caller cannot change them |
| Arguments | Declare them in order in `args` and refer to them in `argv` as `{name}`. Every one must be used. Names use lowercase letters, digits and `_` |
| Allowed values | `pattern` is an RE2 regular expression that must match the whole value; write backslashes as `\\`. `enum` is a list. `forbid` is a regular expression that rejects a value if it matches anywhere, and needs a `pattern`. Arguments and options both work this way. An argument value cannot start with `-` |
| How far back | `{"pattern": "[0-9]{1,4}[mh]", "max_age": "24h"}`. The value is a duration (`40m`, `6h`) or an RFC 3339 time. Works for arguments and options |
| Optional or repeated | `"optional": true`; `"many": true` takes everything that is left. Such an argument must be an `argv` item on its own |
| Options | Declare them in `options` and put one `"{options}"` in `argv`. Give a `pattern` or `enum` if the option takes a value, or `{}` if it is a switch. `summary`, `default`, `required`, `many` and `alias` (short form, including the `-`, such as `"-n"`) are also available |
| Paths | Do not let paths through with a `pattern`. Limit the directory with `{"name": "dir", "type": "dir", "within": ["/data/reports"]}`, then take a file inside it with `{"name": "file", "type": "relpath", "under": "dir"}`. `under` only checks the path; join the two yourself in `argv` as `"{dir}/{file}"`. The caller writes the directory each time, and `ro` checks that no symlink leads out of it. To keep the directory out of the query, use only the `relpath` argument and write `"/data/reports/{file}"` in `argv`; this blocks `..` but does not check symlinks |
| Nothing found | Some tools exit with a non-zero code when nothing matches. List that code in `"empty_exit": [1]` and `ro` will not report a failure. If the tool exits with 0 and only prints a message such as `No records found` to standard error, put a regular expression for the whole message in `"empty_stderr"` |

The program runs in `/`, and its only environment variables are `PATH`, `HOME`, `USER`, `LANG`, `TZ` and `TMPDIR`.

The draft can have any file name and location; the `name` inside it is what counts. For the other declaration fields, see [DESIGN.md](DESIGN.md).

## Limits

- `expires` is required, with a time zone, at most 7 days from now.
- `handler`, `session`, `env`, `env_from`, `env_pass` and `own_mask` are not allowed. Actions cannot have `command`, `env`, `lsp`, `internal`, `handled` or `timeout`. Private values (`@name`) cannot be used.
- Programs that can do anything, or that exist to change things, are not allowed: shells, interpreters, editors, launchers such as `env` and `xargs`, network tools such as `ssh` and `curl`, package managers and build tools, and file-changing tools such as `rm` and `tee`. A symlink to one of them or a renamed copy is not allowed either.
- Programs that run as another user (setuid, setgid) are not allowed, nor is `ro` itself.
- It cannot have the same name as a regular data source or use its program, including another version with the same file name.
- At most 400 lines and 32 KB. No invisible characters, combining marks or right-to-left text, and the only escapes allowed in strings are `\"`, `\\` and `\/`. This way, what a person sees is all there is.

On macOS, the commands in `/usr/bin` that come with Xcode (`git`, `make`, `python3` and others) share one program file, so none of them can be used. On systems that use busybox, such as Alpine, none of the commands busybox provides can be used.

Once approved, an adapter gets exactly the same argument checks, time limits, redaction and truncation as a regular data source.

## Approval

**In a terminal.** `ro approve <file>` shows, in this order:

1. The whole declaration. Every line is numbered, and `ro` wraps long lines itself and indents the rest. Only text from `ro` itself starts at the left edge.
2. If the program is a script, the whole script, or a note that it is too long to show.
3. What `ro` verified: the file that will really run, both hashes, the expiry time, the allowed actions, and whether this replaces an existing adapter.

It is enabled only after the person types the random code shown on screen. What gets enabled is exactly what was shown; the file is not read again, and later edits to the draft do not affect what was approved. If the program changes while waiting for the answer, nothing is enabled.

**Outside a terminal.** Refused by default, and an answer sent through a pipe does not count. `ro` cannot tell whether a person really saw the command, so a person has to state in `config.json` that this machine has another form of human approval in place:

```json
"approve": {
  "without_terminal": true,
  "session": "approval",
  "deny_env": ["SOME_AGENT"],
  "deny_parents": ["^(\\S*/)?some-agent( |$)"]
}
```

| Field | Meaning |
|---|---|
| `without_terminal` | Accept approvals outside a terminal. The command must have both `--sha256` (declaration) and `--program-sha256` (program). `ro check` prints both, and any mismatch is refused |
| `session` | Recommended. The approval command must also carry a valid ticket for this kind of session, one of those in `sessions`. The integration issues a ticket for that one command, and only after a person has agreed. An approval command that an agent runs on its own is then not accepted |
| `deny_env`, `deny_parents` | For approval in a terminal: if one of these variables is set, or the command line of a parent process matches, `ro` assumes an agent opened the terminal and refuses. Same format as in `sessions` |

With `without_terminal` but no `session`, any program that can run `ro` can approve a draft by itself, so human approval depends entirely on that other layer.

## Checked on every use

Approvals are stored in `~/.config/ro/approved/<name>.json`. Everything is checked again before each run. In any of these cases the query is refused, with the reason:

- The adapter expired or was revoked.
- The hash of the declaration or the program file changed, or a symlink now points to another file. An upgraded tool also needs a new approval.
- A regular data source now has the same name or uses the same program, or a regular declaration cannot be read, so this cannot be ruled out.
- The record is damaged, does not belong to the current user, or can be accessed by other users (the directory must be 0700 and the file 0600).

## What this does and does not protect against

It protects against enabling something nobody confirmed; swapping the declaration or the program after confirmation; hiding content with invisible characters, escapes or very long lines, or imitating a prompt from `ro`; and getting around the banned programs with a symlink or a renamed copy.

It does not protect against:

- **An agent that can drive a pseudo-terminal.** It can read the code on screen and type it. `deny_env` and `deny_parents` catch most cases, but an agent can clear environment variables and detach from its parent process. Use the agent's own permission settings to keep it from running `ro approve`.
- **A program that can write to `~/.config/ro/`.** It can forge an approval, or simply add a regular declaration or edit `config.json`. The limits on temporary adapters are still checked one by one, but human confirmation no longer means anything.
- **What the program itself does.** `ro` only limits arguments. It does not know whether a subcommand is really read-only; a person has to check that before confirming.
- **Other files the program uses.** Only the main program file is checked, not shared libraries, its configuration, or files that a script calls or loads.
- **General-purpose programs it cannot recognize.** A shell copy whose content was modified, or an interpreter that was both renamed and installed in an unusual place.
- **The instant between the check and the start.** A program with write access could replace the file in between.
