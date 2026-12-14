# Modules and first run

cairn works with nothing set up: no config file, no `XDG_RUNTIME_DIR`, no tmux. Reading
(`cairn ls`, `cairn agent ls`, `cairn status`, `cairn doctor`, the TUI) works anywhere, on Linux and
macOS, over `ssh host cairn` too; only project windows need tmux 3.2 or newer.

```
cairn --version                 # the version (a go install or plain go build names its commit)
cairn doctor                    # core checks, and those of the modules that are on
cairn doctor --all              # every check, then "module <name>  on (set|detected)" per module on
```

## Runtime directory

cairn keeps its sockets and the web token in `$XDG_RUNTIME_DIR/cairn`. Without an absolute
`XDG_RUNTIME_DIR` (macOS, ssh without a login session, `env -i`) it uses `$TMPDIR/cairn-<uid>`
(`/tmp/cairn-<uid>` without `TMPDIR`): created 0700, tightened to 0700 if you own it, and refused when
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

```toml
[modules]
host = true     # always on
nvim = false    # off even though the plugin is installed
```

`cairn doctor <area>` runs that area's checks whether its module is on or not
(`host`, `confighub`, `knowledge`, `nvim`, `workspace`, `agents`).
