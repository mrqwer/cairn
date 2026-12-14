# Neovim guide

Use cairn from your own Neovim: jump to projects, tasks and agent conversations, see the task and
branch in the statusline, open the note about the code you are reading, run `sync --plan`/`sync`.
Needs Neovim 0.10 or newer and `cairn` on Neovim's `PATH`. cairn never edits your Neovim config.

## Install

1. `cairn system nvim install` writes the plugin to `~/.local/share/cairn/nvim` (only there) and prints
   the line to add. `--dry-run` shows the files first.
2. Add the line to your config. lazy.nvim, in any spec list:
   ```lua
   { dir = "~/.local/share/cairn/nvim", config = function() require("cairn").setup() end },
   ```
   Without a plugin manager, in `init.lua`:
   ```lua
   vim.opt.rtp:append(vim.fn.expand("~/.local/share/cairn/nvim")); require("cairn").setup()
   ```
3. Restart Neovim, then check: `cairn doctor nvim`.

After updating cairn, run `cairn system nvim install` again (`cairn doctor nvim` warns when the copy is old).
A clone of the cairn repository works too: `dir = "<clone>/nvim"`.

If Neovim does not see `cairn` on its `PATH`: `require("cairn").setup({ cmd = "/usr/local/bin/cairn" })`.

## Commands

| Command | What it does |
|---|---|
| `:Cairn projects` | pick a project; `:tcd` to its root |
| `:Cairn tasks` | pick an open or in-review task; `:tcd` to its worktree (or the repo) |
| `:Cairn agents` | pick a conversation; `cairn agent open` runs in a terminal window and jumps to its tmux pane |
| `:Cairn agent claude` | `cairn agent new claude` in Neovim's directory (also `codex`, `agy`, any tool): inside tmux the tool starts at once in a new `✻` window of the project and the client switches to it |
| `:Cairn note` | pick a note anchored to this file and open it, or "New note…" |
| `:'<,'>Cairn note` | the same; a new note is anchored to the selected lines |
| `:Cairn note sym` | the same; a new note is also anchored to the word under the cursor |
| `:Cairn plan` | `cairn sync <project> --plan` for the current buffer's project, in a scratch window (`q` closes) |
| `:Cairn apply` | `cairn sync <project>` in a terminal window; never `--prune`, so nothing is killed |

Pickers use `vim.ui.select`, so they look like whatever picker you set up (Telescope, fzf-lua,
snacks or the built-in list). A new note asks for a title and a first line, saves it with
`cairn note add` and opens the file; write the rest there.

Errors from cairn show up as a notification with cairn's message. `apply` and `agent open`
run in a terminal window (`q` closes it once the command is done) with no time limit; outside
tmux, `resume` may start the agent right there.

## Statusline

`require("cairn").statusline()` returns `fix-login · task/fix-login` in a task, the branch
elsewhere in a project, and nothing outside one. It never waits: the value is cached per
directory and refreshed in the background (on entering a buffer, saving, focus, `:cd`, and
every 5 s at most).

lualine:

```lua
sections = { lualine_c = { "filename", require("cairn").statusline } }
```

Plain statusline:

```lua
vim.o.statusline = "%f %{v:lua.require'cairn'.statusline()} %=%l:%c"
```

## Keymaps

None are set. For example:

```lua
vim.keymap.set("n", "<leader>cp", "<cmd>Cairn projects<cr>", { desc = "cairn projects" })
vim.keymap.set("n", "<leader>ct", "<cmd>Cairn tasks<cr>", { desc = "cairn tasks" })
vim.keymap.set("n", "<leader>ca", "<cmd>Cairn agents<cr>", { desc = "cairn agent" })
vim.keymap.set({ "n", "x" }, "<leader>cn", ":Cairn note<cr>", { desc = "cairn note" })
vim.keymap.set("n", "<leader>tu", "<cmd>Cairn agent claude<cr>", { desc = "new claude conversation" })
vim.keymap.set("n", "<leader>tc", "<cmd>Cairn agent codex<cr>", { desc = "new codex conversation" })
vim.keymap.set("n", "<leader>ti", "<cmd>Cairn agent agy<cr>", { desc = "new agy conversation" })
```

## Doctor

`cairn doctor nvim` (also part of `cairn doctor`) prints one row: the Neovim version, the plugin
directory and when it was last loaded, and the `cairn` binary Neovim found. `setup()` records
those in `~/.local/state/cairn/nvim/loaded.json` (rewritten only when they change; otherwise only its time moves, which is the "loaded" time); doctor never starts your Neovim config.

## Remove

1. Delete the line from your Neovim config.
2. `cairn system nvim uninstall` removes the plugin files (`--dry-run` first if you like). Files you put
   in that directory yourself are kept and listed.
