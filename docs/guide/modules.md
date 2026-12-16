# Modules and first run

cairn works with nothing set up: no config file, no `XDG_RUNTIME_DIR`, no tmux. Reading
(`cairn ls`, `cairn agent ls`, `cairn status`, `cairn doctor`, the TUI) works anywhere, on Linux and
macOS, over `ssh host cairn` too; only project windows need tmux 3.2 or newer.

```
cairn --version                 # the version (a go install or plain go build names its commit)
cairn doctor                    # core checks, and those of the modules that are on
cairn doctor --all              # every check, and "module <name>  on (set|detected|kept from v2)"
```

Optionally, `cairn init` asks four questions (repositories to pin, the tmux server, hooks, phone
push) and writes a short commented `cairn.toml`; it never touches a home that is set up already
(see [commands.md](commands.md#cairn-init)). Try cairn on made-up data first with `cairn system demo`.

## tmux server

Inside tmux, cairn uses the server it runs in. Outside tmux it uses, in this order: `--socket`,
`$CAIRN_TMUX_SOCKET`, `tmux.socket` in `cairn.toml` (`"cairn"` for its own server, `"default"` for
yours; `cairn init` sets it), else its own server on a home never used before and the default
server on one that was.

## Runtime directory

cairn keeps its sockets and the web token in `$XDG_RUNTIME_DIR/cairn`. Without an absolute
`XDG_RUNTIME_DIR` (macOS, ssh without a login session, `env -i`) it uses `$TMPDIR/cairn-<uid>`
(`/tmp/cairn-<uid>` without an existing `TMPDIR`): created 0700, tightened to 0700 if you own it, and refused when
it is a symlink, not a directory or another user's. Then remove it or set `XDG_RUNTIME_DIR`.

## Modules

Optional parts are modules: `host` (sleep, disk, backups, WIP), `notes` (DevLog notes), `hub`
(config hub), `knowledge`, `servers` and `nvim`. A module that is off keeps working when you call it,
but `cairn doctor` does not run its checks, `cairn system --help` does not list its commands and the
TUI palette leaves its entries out.

A module is on when `[modules]` in `~/.config/cairn/cairn.toml` sets it `true`, off when it sets it
`false`. Unset, it is on only when its own state exists:

| Module | Detected by |
|---|---|
| `host` | `/etc/cairn`, `/var/lib/cairn/host` or `~/.local/state/cairn/host` (left by `cairn host apply` or a sleep-check) |
| `notes` | a project with `note = …`, or the DevLog registry `~/DevLog/99_System/system/project_registry.json` |
| `hub` | `~/.config/cairn/hub/` |
| `knowledge` | `knowledge.root` set, or `~/.local/share/cairn/knowledge` (or the old `~/.local/state/cairn/records`) |
| `servers` | never detected: set it |
| `nvim` | the plugin installed (`~/.local/share/cairn/nvim`) |

**Upgrading from an earlier cairn.** The first command of this version writes
`~/.local/state/cairn/modules-baseline.json` once: `{"from":"v2"}` when cairn was used before (a
`history.jsonl`, a project file or the accounts registry), else `{"from":"fresh"}`. With `v2`, an unset
`host`, `hub`, `knowledge` or `nvim` stays on, as before ("kept from v2" in `cairn doctor --all`), so
nothing you saw disappears; set it `false` to drop it. `cairn.toml` is never written for this. A stamp
that cannot be read (no permission, a directory) is left as it is: the home is then judged from its files
and `cairn doctor` names the file. A damaged one (it reads but does not parse) is recovered: the value its
bytes still show (`"from":"v2"` survives a truncation), else `v2` when any sign of an earlier cairn exists
(history, a project file, the accounts registry, `cairn.toml`, a `cairn-up`/`cairn-tmux`/`cairn-web` user
unit) and `fresh` only when none does. It is rewritten, its bytes kept as
`modules-baseline.json.damaged-<time>` (never overwritten), and `cairn doctor` says so until you delete
those; an upgraded home keeps its modules. Its tmux server outside tmux: a stamp whose bytes still say
`fresh`, on a home with no other sign of use, keeps cairn's own server; a `fresh` inferred from nothing,
or beside an earlier damaged copy, keeps the default server.

`host` is linux-only: on macOS it is off, and `cairn host …` / `cairn wip …` say so.

```toml
[modules]
host = true     # always on
nvim = false    # off even though the plugin is installed
```

Or from the command line, without opening the file: `cairn settings modules.servers true`,
`cairn settings modules.nvim false`, `cairn settings modules.nvim --unset` (back to detection).

`cairn doctor <area>` runs that area's checks whether its module is on or not
(`host`, `confighub`, `knowledge`, `nvim`, `workspace`, `agents`).
