# Host guide: disk, backups, WIP snapshots

The `host` module is optional (on once you apply it, or with `[modules] host = true`; see
[modules.md](modules.md)). Besides sleep and hibernation, it keeps the disk from filling up,
backs up the directories you choose, and snapshots uncommitted work in your git repositories.
Nothing happens until you apply, and every change is a file cairn marks as its own.

```
cairn host plan            # every file, unit and enable, user-level and needs-root
cairn host plan --json     # the same; each action carries its policy (sleep, gpu, disk, backup, wip)
cairn host apply           # asks, then runs the root part through sudo once
cairn doctor host          # rows by area: policy, sleep, gpu, disk, backup, wip
cairn host uninstall       # removes every unit and drop-in, puts enables back as they were
```

The settings live in cairn's layered config (`~/.config/cairn/cairn.toml` or a profile) under
`[host.disk]`, `[host.backup]` and `[host.wip]`. `cairn config explain host.wip.roots` shows
where a value comes from. Every job command prints what it would do and acts only with `--run`.
The timers pass `--run`.

When you remove or rename a backup target, turn WIP off, empty the tmp list, or turn off a
journald, coredump or package-cache setting, the next `cairn host apply` disables and removes
what cairn had added for it (root files through the same sudo step). It is listed in
`cairn host plan` first.

## Disk

| Key | Default | What |
|---|---|---|
| `host.disk.journal.system_max_use` / `system_keep_free` | `1G` / `5G` | journald drop-in (root) |
| `host.disk.coredump.max_use` | `2G` | coredump drop-in (root) |
| `host.disk.package_cache.manage` / `keep` | `true` / `2` | pacman only: `paccache -rk2` and `-ruk0` through `paccache.timer` |
| `[[host.disk.cache]]` `name`, `path`, `max` | go-build 10G, pip 2G, npm 2G, yarn 2G, pnpm 5G, cargo 2G | trimmed oldest first down to 90% of `max` |
| `host.disk.containers.manage` | `false` | weekly container cleanup (docker, else podman); volumes never |
| `host.disk.containers.build_cache_age` | `14d` | build cache older than this is pruned (`until=336h`) |
| `host.disk.containers.prune_dangling` | `true` | dangling images are pruned |
| `host.disk.containers.prune_unused_images` / `unused_image_age` | `false` / `30d` | opt-in |
| `host.disk.trash.empty` / `age` | `false` / `30d` | opt-in |
| `[[host.disk.tmp]]` `path`, `age` | none | user tmpfiles rule |
| `host.disk.watch.warn` / `critical` / `interval` | `85%` / `95%` / `15min` | free-space watch, one notification per rise |
| `host.disk.watch.roots` | `[]` = the project roots, `~/.cache`, `~/Downloads`, `~/.local/share` | where growth is sampled once a day |

The units are `cairn-disk-clean.timer` (weekly) and `cairn-disk-watch.timer`.

```
cairn host disk-clean          # the plan: what each cache, prune and trash step would free
cairn host disk-clean --run    # do it now
cairn host disk-watch          # table of real filesystems and their use
```

Notes printed by `cairn host plan`:
- journald limits apply after a reboot or `sudo systemctl restart systemd-journald`.
- On apt and dnf the package cache is not cleaned automatically. The note gives the command.
- On pacman without pacman-contrib it says to install it.

A tmp path must be inside your home. Paths over `~/projects`, a workspace project root, the XDG
config, state or data directory, or the cache directory itself are refused, because a tmpfiles
rule ages out everything below it.

The tmp rules need systemd's own `systemd-tmpfiles-clean.timer` for your user. cairn does not
enable it; `cairn doctor host` prints the command.

## Backups

No target is configured by default. Each target has its own kind and schedule:

```toml
[[host.backup.target]]
name = "server"
kind = "snapshot"                                  # restic (default)
url = "sftp:backup@server:/srv/restic/laptop"

[[host.backup.target]]
name = "usb-disk"
kind = "mirror"                                    # rsync, plain files
url = "path:/run/media/$USER/backup/laptop"
roots = ["~/projects", "~/DevLog"]
```

| Key | Default | What |
|---|---|---|
| `host.backup.roots` | `[]` = project roots + the default set | what is backed up |
| `host.backup.excludes` | `[]` | added to the default excludes |
| `host.backup.git_ignore` | `true` | also exclude what `.gitignore` ignores |
| `host.backup.large_file` | `1G` | doctor lists larger files; they are not excluded |
| `host.backup.min_battery` | `30` | on battery, run only above this percentage |
| `host.backup.keep.hourly` / `daily` / `weekly` / `monthly` | `24` / `7` / `4` / `12` | restic `forget` after each run |
| target `interval` / `max_age` | `1h` / `3d` | schedule; doctor warns after `max_age` without a success |
| target `headless` | `false` | password in a 0600 file instead of the keyring |
| target `delete` | `false` | mirror only: rsync `--delete` |

URL schemes: `path:`, `sftp:`, `rest:`, `s3:`, `rclone:`. A URL with a password in it is refused.

A `path:` target under `/mnt`, `/media` or `/run/media` is a disk: it must be mounted. When its
directory is on the root filesystem (the disk is unplugged and only the empty mount point is
left), the run is skipped as `not mounted`, so the root filesystem never fills up instead. Any
other `path:` target is a local directory, such as `path:/home/you/backups`. It must already
exist, because a run never creates it; while it is missing, the run is skipped as `missing`.
Create it before `cairn host backup init`.

The default set is your project roots, `$XDG_CONFIG_HOME`, `$XDG_STATE_HOME/nvim`, `~/.claude`,
`~/.codex`, `~/.gemini` and cairn's state. `node_modules`, `target`, `.venv`, `dist`, `build`,
`__pycache__` and `.cache` are excluded. Credentials are always excluded and cannot be
re-included: `auth.json`, `.credentials.json`, `oauth_creds.json`, `credentials.json`, `*.key`,
`*.pem`, `*.p12`, SSH keys, `.netrc`, `.git-credentials`, `.pgpass` and cairn's `secrets/`.

```
cairn host backup init server      # store the password in the keyring, create the restic repository
cairn host backup test server      # reachable, and the repository opens
cairn host backup run              # the commands each target would run
cairn host backup run server --run # back up now
cairn host backup verify           # the check and sample-restore steps that would run
```

Units: `cairn-backup-t-<name>.timer` per target, `cairn-backup-m-<name>.service` for a disk
under `/run/media` or `/media` (runs when it is mounted), and the daily
`cairn-backup-verify.timer`. That timer runs `restic check --read-data-subset=5%` weekly and a
sample restore once a month.

An unplugged disk, a locked keyring or low battery is recorded as *skipped*, not failed. A timer
never asks for the keyring password. Runs missed while you were logged out are caught up after
login.

## WIP snapshots

Every 5 minutes, each git repository under the WIP roots with uncommitted changes gets a commit
on `refs/wip/<worktree>/<branch>`. Your branches, index, `HEAD` and working tree are never
touched, and nothing is pushed.

| Key | Default | What |
|---|---|---|
| `host.wip.enable` | `true` | |
| `host.wip.roots` | `[]` = the workspace project roots | where repositories are found |
| `host.wip.interval` | `5min` | `cairn-wip.timer` |
| `host.wip.max_file_size` | `20MB` | larger files are left out and named in the commit |
| `host.wip.expire` | `14d` | reflog entries older than this expire |
| `host.wip.size_cap` | `500MB` | new blobs per 14 days before doctor warns |
| `host.wip.max_repos` | `50` | |

```
cairn host wip-snapshot                    # which repositories would be snapshotted
cairn wip ls                             # snapshots of this repository, newest first
cairn wip ls --all                       # every repository under the roots
cairn wip show 1a2b3c4d5e6f                # what it changed against its HEAD
cairn wip restore 1a2b3c4d5e6f             # into a new branch wip/restore-<id>
cairn wip restore 1a2b3c4d5e6f src/a.go --worktree   # paths into the working tree; asks first
```

`--worktree` takes a fresh snapshot first and never touches the index. Only one WIP run works at a
time: a timer run that finds another one going is skipped, and `restore --worktree` asks you to try
again. A repository that is
mid-rebase or has `index.lock` held is skipped for that run. cairn never runs `git gc`; when the
cap is reached, doctor tells you how.

## What is never deleted

- Container volumes. Unused images and the trash only when you turn them on.
- Anything outside a declared cache or temp path. Symlinks are not followed, the walk stays on one
  filesystem, and `~`, `/` and the config directory are refused as cache paths.
- AI tool transcripts.
- On uninstall: `refs/wip/*` in your repositories, backup repositories and mirrors, cairn's state
  and event log, and units that were enabled before cairn enabled them (such as `paccache.timer`).
