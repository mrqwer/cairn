# Spec: nvim — cairn inside Neovim (minimal)

Status: **implemented** · Module dirs: `nvim/` (the Lua runtime dir, embedded in the binary),
`internal/nvim/` (install, doctor) · Depends on: engine (1), agents (2), knowledge (3) ·
Date: 2026-12-11

The owner did not pick a scope. The controller ruled a **minimal** scope: cairn reachable
from the user's own Neovim, nothing more. The IDE distribution in `nvim/README.md` (LSP, DAP,
remote work) stays an idea. Calls made without the owner are marked **Ruling:**.

## 1. Intent

A developer spends the day in Neovim. Today, to jump to a task, resume an agent or write a
note about the function under the cursor, they leave the editor for a shell. This module
puts those verbs one command away inside the editor they already configured, without
cairn touching that configuration.

## 2. Goals

1. `:Cairn projects`, `:Cairn tasks`, `:Cairn agents` pick a project, task or conversation
   with `vim.ui.select` (so Telescope, fzf-lua, snacks or the built-in list, whatever the
   user set) and jump: `:tcd` to the project root or task worktree; `cairn agents resume`
   for a conversation.
2. `require("cairn").statusline()` returns `<task> · <branch>` for the current buffer (or
   just the branch), cached and refreshed asynchronously, never blocking a redraw.
3. `:Cairn note` opens the note anchored to the current file, or creates one anchored to the
   file, the selected lines (`:'<,'>Cairn note`) or the symbol under the cursor
   (`:Cairn note sym`).
4. `:Cairn plan` and `:Cairn apply` run for the project of the current buffer and show the
   output in a scratch buffer.
   `:Cairn agent <tool>` runs `cairn agents new <tool>` in Neovim's directory (a new
   conversation in a window of its own in that directory's project).
5. `cairn doctor nvim` reports the Neovim version, whether the plugin is on a runtimepath and
   whether the `cairn` binary is found.
6. Install and removal are one explicit line each; cairn never writes to `~/.config/nvim`.

## 3. Non-goals and anti-goals

- Non-goal: the IDE distribution, LSP/DAP, remote work, `NVIM_APPNAME=cairn` (README goals;
  later projects).
- Non-goal: starting new conversations or tasks from Neovim (`cairn agents new`, `cairn task
  new` in a terminal). Editing notes beyond opening the file.
- Non-goal: default keymaps. The guide shows a few; the user binds what they want.
- Anti-goal: reading cairn's files from Lua. Every fact comes from `cairn ... --json`
  (principle 3, contracts at the edges).
- Anti-goal: a shell string. Every call is `vim.system({argv...})`.
- Anti-goal: a plugin-manager dependency (lazy.nvim is optional) or any plugin dependency.

## 4. Install

**Ruling:** a runtime directory shipped by cairn, not a confighub-managed block. The Lua
files are embedded in the binary (`nvim/lua/cairn/*.lua`, `go:embed`). `cairn nvim install`
writes them to `<Data>/cairn/nvim` (`~/.local/share/cairn/nvim`), a directory cairn owns
(principle 11: generate files in its own directories). The user adds one line:

```lua
{ dir = "~/.local/share/cairn/nvim", config = function() require("cairn").setup() end },  -- lazy.nvim
-- or without a plugin manager:
vim.opt.rtp:append("~/.local/share/cairn/nvim"); require("cairn").setup()
```

Why not confighub: a marker block would mean cairn writing inside the user's Lua config; a
lazy.nvim spec tree has no include mechanism a block could use safely, and the brief says
cairn never rewrites it. The runtime dir needs no write outside cairn's own directories.

- `cairn nvim install [--dry-run]` writes exactly the embedded files (atomic, mode 0644),
  prints each path and the line to add. Running it again updates an outdated copy.
- `cairn nvim uninstall [--dry-run]` removes exactly those files and then empty directories;
  any other file there is kept and listed. The user deletes their line.
- `cairn nvim path` prints the directory.
- A clone of the repository works too: `dir = "<clone>/nvim"`.

## 5. Design

### 5.1 Calls

Read-only queries go through `cli.run(args, opts, cb)` = `vim.system({cmd, ...args},
{text = true, stdin = opts.stdin, timeout = 10 s}, ...)`; `cb(ok, stdout, err)` runs on the main
loop (`vim.schedule`). Commands that change things or may start a tool (`apply`, `agents
resume`) run with `cli.term(args)`: a terminal job (`jobstart(argv, {term = true})`,
`termopen` before 0.11) in a new window, with no timeout. Every positional argument follows
`--`. `cli.json` decodes stdout with `vim.json.decode`. A non-zero exit or a
decode error goes to `vim.notify` at ERROR level with cairn's stderr. `setup({cmd = "cairn"})`
sets the binary (a path or a name looked up on `PATH`).

| Verb | argv |
|---|---|
| projects | `project ls --json` → `:tcd <root>` + `:edit <root>` |
| tasks | `task ls --json` (status `open` or `review`) → `:tcd <worktree or repo>` |
| agents | `agents ls --json` → `agents resume -- <id>` in a terminal window |
| context | `project which --json -- <file>` (new, §5.2) |
| note | `knowledge ls --anchor <abs file> --json --limit 200`; pick or "New note…" → ask a title and a first line → `knowledge add --project P --anchor "P:rel[#Ls-e][ sym=S]" --text-file - --json -- <title>` (stdin `# <title>\n\n<first line>\n`) → `knowledge show --path -- <ref>` (new) → `:edit` |
| plan / apply | `plan -- <project>` → scratch buffer; `apply -- <project>` in a terminal window |

**Ruling:** a new note asks for a first line, because `knowledge add` refuses a body that is
only the title heading ("empty note"); the user writes the rest in the opened file.

**Ruling:** `apply` runs without asking: without `--prune` it only adds and fixes windows and
never kills anything (workspace guide). `--prune` is not offered.

### 5.2 Go additions (only what Lua cannot get from existing `--json`)

- `cairn project which [PATH] [--json]` — which project, checkout and task contain PATH
  (default: the current directory). JSON:
  `{"path", "project", "root", "rel", "branch", "task": {"id","slug","title","status","branch"} | null}`.
  The project is the deepest active project root or task worktree containing the resolved
  path (`knowledge.ProjectOfDir`, as MCP scoping does). The task is the open/review task
  whose worktree contains the path, else a `here` task whose branch is checked out in the
  project root. `branch` is `git symbolic-ref --short HEAD` in `root` ("" when detached or
  not a repository). Outside every project: all fields empty, exit 0. A path that does not
  exist yet resolves through its nearest existing parent.
- `cairn knowledge show <note> --path` — prints the note's absolute file path only.
- `cairn nvim install|uninstall|path` (§4), `cairn doctor nvim` (§5.4).

### 5.3 Statusline

`statusline()` returns the cached string for the current buffer's directory and schedules a
refresh when the entry is missing or older than 5 s (one `project which` in flight per
directory). Autocmds on `BufEnter`, `FocusGained`, `DirChanged`, `BufWritePost` mark every
entry stale. A refresh clears the mark when it starts, so a mark set while it runs starts
another refresh when it ends. When a refresh changes the string, `redrawstatus`. The cache
holds at most 64 directories (then it starts over). A buffer that is not a file
uses the current directory. Errors leave "" (no notify from a statusline).

### 5.4 Doctor row

`setup()` writes `<State>/cairn/nvim/loaded.json` = `{"nvim": "0.13.0", "plugin": "<dir>",
"cairn": "<path or ''>"}` when it differs from what is there (atomic: temp file + rename);
otherwise it only sets the file time to now, so the time is the last load.
`cairn doctor nvim` (and plain `cairn doctor`) shows one row, `nvim`, "Neovim":

| Condition | Status | Fix |
|---|---|---|
| `nvim` not on PATH | skip | — |
| plugin neither installed nor ever loaded | skip ("optional") | `cairn nvim install` |
| installed copy differs from this binary | warn | `cairn nvim install` |
| nvim older than 0.10 | warn | upgrade Neovim |
| never loaded (no `loaded.json`, or its dir is gone) | warn | add the line of §4 |
| Neovim could not find `cairn` | warn | `setup({cmd = "/path/to/cairn"})` |
| `cairn` not on this PATH | warn | add its directory to PATH |
| otherwise | ok: `nvim 0.13.0 · plugin <dir> (loaded 2 h ago) · cairn <path>` | |

**Ruling:** doctor never runs the user's Neovim config (that may install plugins or prompt);
"on the runtimepath" means "the plugin's `setup()` ran and recorded where it lives".

## 6. Verification

- Go: `project which` on a project root, a task worktree, a `here` task, a symlinked path, a
  missing file, outside every project; `knowledge show --path`; install/uninstall round trip
  (dry run writes nothing, a foreign file is kept); every doctor row of §5.4 through seams;
  a golden JSON case `project_which`.
- Lua, headless: a Go test runs `nvim --headless --clean -u NONE` with `nvim/` on the
  runtimepath and a fake `cairn` script first on `PATH` that logs its argv (one record per
  call, arguments separated by `\x1f`) and answers from canned JSON. It skips when `nvim` is
  missing. It checks each verb's exact argv (a title with quotes, `;` and spaces arrives as one
  argument), the jump (`getcwd()`), the statusline text, the note flow (new and existing), the
  scratch buffer of plan/apply, an error exit being notified, and `loaded.json`.
- Manual: `cairn nvim install`, add the line to a scratch config with `NVIM_APPNAME`, run
  each `:Cairn` verb against a project on a private tmux socket, then `cairn doctor nvim`.
