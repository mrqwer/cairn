# Upgrading to v4

v4 keeps what cairn is for (conversations, sessions and projects) and removes the parts that were
not. Your conversations, accounts, projects, tasks and settings carry over as they are.

## What was removed

| Removed | v3 commands | What to use instead |
|---|---|---|
| Host module (sleep and hibernate policy, WIP snapshots, disk clean-up, backups) | `cairn host …`, `cairn system init --host` | your distribution's own tools; see [below](#if-you-used-cairn-host-apply) for what it installed |
| Config hub (one source of truth for each tool's config files) | `cairn config adopt\|apply\|diff\|drift\|exec\|release\|rm\|trust\|untrust` | edit the tools' own files; `cairn config ls` still shows what each tool has (read-only) |
| Knowledge notes (Markdown notes anchored to code) | `cairn note confirm`, `cairn note mcp`, `cairn task record` | the project board: `cairn todo` and `cairn note` ([board.md](board.md)) |
| Neovim plugin and the `nvim/` runtime | `cairn system nvim`, the Lua plugin | `cairn ui` in a tmux popup |
| Module switches | `[modules]` in cairn.toml | nothing: what is left is always on |
| A separate note file per project (the `note` project key, a notes-vault registry, today's MUST count in the strip) | `N` / `cairn open <p> --note` opened that file | the project's board notes: `cairn note <p>`; `N` and `--note` now open those |

## Old configs keep loading

A `cairn.toml` or profile that still has `[host]`, `[knowledge]`, `[confighub]` or `[modules]`
loads: those sections are ignored, and `cairn doctor` shows one "Removed settings" note naming them
so you can delete them when convenient. Nothing in your own files is deleted by the upgrade; files
the removed modules kept (their state and data directories) stay where they were, and the same
doctor note names them.

A project file that still sets `note = "…"` loads too: the key is ignored and `cairn doctor
workspace` shows one "Removed project keys" note naming the projects.

## If you used `cairn host apply`

`cairn host apply` installed systemd units and root drop-ins that v4 can no longer manage. Before
upgrading, run with v3.1.0:

```
cairn host uninstall
```

Already upgraded? `cairn doctor` shows a "Host module leftovers" row (Linux) whenever any of them
is still there, with the exact commands that remove them: `systemctl --user disable --now` for the
user units (`cairn-wip.*`, `cairn-disk-clean.*`, `cairn-host-notify.*`,
`cairn-host-boot-check.service`), `rm` of their unit files, and `sudo rm` of `/var/lib/cairn/host`
and the sleep hooks in `/etc/systemd/system/systemd-hibernate.service.d/50-cairn.conf` and
`/etc/systemd/system/systemd-suspend-then-hibernate.service.d/50-cairn.conf`. Other `50-cairn.conf`
drop-ins it wrote (logind, sleep, journald, coredump, paccache, UPower) only hold settings; delete
them by hand if you no longer want those settings.
