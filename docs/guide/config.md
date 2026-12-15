# Config hub guide

One place for your AI tools' settings: context, MCP servers, skills, hooks. cairn renders them into
Claude Code, Codex and agy in each tool's own format, changes only the bytes it wrote, and every
change can be undone.

| You want to | You do | What happens |
|---|---|---|
| Start | `cairn config init` | empty hub in `~/.config/cairn/hub/`; no tool file touched |
| Keep what you have | `cairn config adopt` | lists what each tool has; chosen items are copied into the hub; tool files unchanged |
| Add an MCP server everywhere | edit `hub.toml`, `cairn config apply` | plan per tool, trust prompt for the command, then written |
| See what is out of line | `cairn config status` | per item and tool: in sync, pending, edited, untrusted, skipped |
| Change your mind | `cairn undo` | the last config apply is reverted target by target |

## What each tool has (read-only)

`cairn config ls` needs no hub: it reads each tool's own directory and prints one row per memory file
(CLAUDE.md, AGENTS.md, GEMINI.md), skill, slash command, plugin, MCP server and cairn hook, one
column per tool (claude, codex, agy; an account only when it has an item of its own, one main lacks or has
with other content; accounts share main's by link). ✓ present, ✗ absent, ≠ same name with other content. MCP servers show program,
transport and environment variable *names*, never values. `--project <id|dir>` adds the project's own
items (claude's local-scope MCP servers of `~/.claude.json` included) and flags drift: an item one tool has and another could have but lacks, and CLAUDE.md vs
AGENTS.md differing in over 30% of lines. `--json` lists every path.

`cairn config memory [<project>]` lists the memory files every conversation there loads, from `~` down
to the project root (from `/` when it is outside `~`): lines, ≈ tokens (chars/4) and the total per
tool; a file over 200 lines is flagged. Neither command runs or writes anything; open a file with
`$EDITOR <path>`. The web shows both on its Harness page.

## The hub

`~/.config/cairn/hub/hub.toml` plus files next to it (`context/`, `rules/`, `skills/<id>/`,
`commands/`, `agents/`, `snippets/`). cairn creates the hub directories 0700 and its files 0600;
`managed.json` and `trust.json` (below `~/.local/state/cairn/confighub/`) are 0600 too.

```toml
version = 1
[context.base]                 # file context/base.md; one managed block in each CLAUDE.md
tools = ["claude"]
[skill.review]                 # skills/review/SKILL.md, copied verbatim
[mcp.github]
command = "github-mcp-server"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" }, LOG = "warn" }
[mcp.cairn-knowledge]          # give your agents the knowledge notes
command = "cairn"
args = ["knowledge", "mcp"]
[hook.claude.notify]
event = "Notification"
command = ["notify-send", "claude needs you"]
[setting.codex]
model_reasoning_effort = "high"
```

Kinds: `context`, `rule`, `mcp`, `skill`, `command`, `agent` (portable); `hook`, `setting`,
`plugin`, `snippet` (per tool). `tools` defaults to `confighub.tools` in `cairn.toml`.

**Layers**, later wins per whole item (`disabled = true` removes one): the user hub, the profile
(`profiles/<profile>/hub/`), the project override `hub/projects/<project>.toml` (its files below
`hub/projects/<project>/`), and a repo's `.cairn.toml [hub]` proposal. Project and repo items render
into that project only. `cairn config show --effective` and `cairn config explain hub.mcp.github`
say which layer and file an item comes from.

## Secrets

Never put a value in the hub: validation refuses a literal token. Use `{ env = "NAME" }` or
`{ secret_cmd = ["pass", "show", "docs"], prefix = "Bearer " }`, only in `env` and `headers`. Such a
server is rendered as `cairn config exec --tool <tool> <item> -- <command> <args>`, which resolves
the values at launch and starts the server; no value reaches a file, argv or output. For Codex the
entry's `env_vars` also pass through what the wrapper needs (`HOME`, `PATH`, `XDG_*`,
`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, agent sockets). The wrapper names cairn's absolute path: after
cairn moves or is upgraded to a new path, those entries show `pending` once; run `cairn config apply`.

## Trust

Executable items (MCP servers with a `command`, hooks, plugins, snippets, settings such as Claude
`statusLine.command` or `env`, Codex `notify`) are written only once you approved their exact
content per tool: answer the `apply` prompt on a terminal, or run `cairn config trust <item>`. Any
change asks again. `--yes` never approves: in scripts these items stay `untrusted` and apply exits 4.
`cairn config trust ls` lists approvals, `cairn config untrust <item>` revokes them.

A repo's `.cairn.toml [hub]` items are `proposed` until `cairn config trust <item> --from-repo`
(the whole file is shown). For a non-executable item that approves the repo file itself, in the
store `cairn task` uses for its setup command: approving a task's setup command also lets the
repo's non-executable items render, and confighub has no untrust for it (edit the file).

## Status and its fixes

| State | Means | Fix |
|---|---|---|
| `in-sync` / `pending` | matches / apply will write it | `cairn config apply` |
| `edited` / `missing` | you changed or removed cairn's bytes | keep yours: `cairn config adopt --from <path>`; take the hub's: `apply --overwrite <path>` |
| `conflict` | the path or key exists and is not cairn's | `cairn config adopt`, or rename the item |
| `released` | cairn's text is there with no record (after `config release`, or a copied block) | nothing is written; delete the block's marker lines to manage it again |
| `untrusted` / `proposed` | not approved at this content / from a repo | `cairn config trust <item> [--from-repo]` |
| `symlinked` | a link below the tool directory | add its root to `confighub.follow_roots` |
| `unsupported`, `malformed`, `read-only`, `too-large`, `base-missing`, `outside-roots` | skipped, never repaired | the fix printed beside it; `cairn config doctor` |

`config diff` shows the plan, `status --exit-code` and `diff --exit-code` exit 3 on any difference.
`cairn config drift` shows where context differs between tools (information only).

## Adopt and capture back

`cairn config adopt` lists what each tool has, with a verdict per item; `--show tool:kind.id`
prints one, redacted. Accept on a terminal, or `--item tool:kind.id ... --yes` (executables are then
adopted `untrusted`). No tool file is written, and `config diff` is empty afterwards. Not adopted: an
MCP server that already uses env references (`${VAR}`, `env_vars`): declare it in `hub.toml` by hand
as above and apply; a Claude hook element without a `matcher` key. After a hand edit,
`cairn config adopt --from <path>` makes the present content the source.

## Undo

`cairn undo` reverts the last event; a config apply, adopt or trust is reverted entry by entry, so
an unrelated key the tool changed meanwhile survives. It never restores executable content that is
not approved at that exact content now. Undoing `config untrust` (or a `config rm` that revoked an
approval) approves again: it names the approvals, asks on a terminal, refuses without one, and
prints each one it gave back. A `history restore` of JSON/TOML entries is final (it cannot be undone
in turn; an undo can). Native targets (`claude mcp add-json`, plugins) have no snapshots, so redo
and `history restore` leave them alone: apply the hub again.

An apply that writes a running tool's files warns that the tool may rewrite them. The running tools
are found in `/proc` on Linux; on macOS with `ps`, by program name or, for a tool run by an
interpreter (node, python, bun, deno, ruby, perl), by its script's name (a script path holding a space
is not recognised).

## Dotfiles, tmux and Neovim

A tool directory that is itself a symlink (`~/.claude -> ~/dotfiles/claude`) just works. A link
below it is written only when its target lies under a follow root, in `cairn.toml`:

```toml
[confighub]
follow_roots = ["~/dotfiles"]
```

cairn then writes the real file there (the change shows in that repo's `git status`). Follow roots
never apply inside a project: a link there stays `symlinked`.

Snippets: create `~/.config/cairn/nvim/` and put `pcall(dofile, vim.fn.expand("~/.config/cairn/nvim/hub.lua"))`
in `init.lua`; for tmux (unverified target, see below) put `source-file -q ~/.config/cairn/tmux/hub.conf`
in `tmux.conf`.

## Unverified targets

These ship disabled until checked against a real install: Claude rules, commands, agents, plugins,
user MCP (`claude mcp add-json`) and project `.mcp.json`; Codex `AGENTS.md` (user and project),
prompts and plugins; agy `GEMINI.md`, project MCP, hooks and plugins; the tmux snippet. Status shows
them `unsupported` and `cairn config doctor` lists them. To enable one after checking it, copy the
built-in descriptor (`internal/confighub/targets/<tool>.toml` in the source) to
`~/.config/cairn/hub/targets/<tool>.toml` and set `enabled = true` on that target. The file replaces
the built-in by tool name; `status`, `diff`, `apply` and `doctor` warn what it changes. It can add
`exec_keys`, never remove a built-in one, and an executable item whose target, shape or native
command it changes needs a new approval.
