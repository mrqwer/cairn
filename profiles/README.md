# profiles

Example profiles only: anonymised, for people to copy and adjust. Each one mirrors the part of
`~/.config/cairn/` it sets; every file is optional.

| Example | For |
|---|---|
| `examples/minimal/` | one project, one shell. Start here. |
| `examples/solo-ai/` | one developer with AI agents: tasks in worktrees, PRs through `gh`, agent profiles, a small config hub |
| `examples/tmux-heavy/` | many projects, claude + codex + agy, a per-machine layer, and `tmux.conf.example` mapping Alt-key popups to cairn |
| `examples/devlog-owner/` | a power user with every layer: a notes vault with a note per project, modules set explicitly, two claude accounts, a laptop and a VPS profile, hub items per machine and per project. `cairn.toml` lists the layers |
| `examples/arch-nvidia-laptop/` | host sleep settings for an Arch laptop with an NVIDIA GPU, swap file, systemd-boot, GNOME |

Try one without touching your config, then install it without overwriting anything:

```
TRY=$(mktemp -d); mkdir -p $TRY/cairn && cp -r profiles/examples/solo-ai/. $TRY/cairn/
XDG_CONFIG_HOME=$TRY cairn config validate
XDG_CONFIG_HOME=$TRY cairn --socket try plan
cp -rn profiles/examples/solo-ai/. ~/.config/cairn/      # -n: never overwrites a file you have
```

Then edit each `projects/<id>.toml` root (`~/projects/<name>`); a root must exist.
`tmux.conf.example` is not read by cairn: copy the lines you want into your own `tmux.conf`.

`go test ./profiles/` loads every example with cairn's real loaders and runs `cairn plan` on a
private tmux socket. Moving from a hand-made tmux setup: [migration guide](../docs/guide/migration.md).

A real person's profile never lives in this repository. It lives in their own config directory
(`~/.config/cairn/`), optionally kept in their private dotfiles repo.
