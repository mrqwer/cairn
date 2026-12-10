# Host D/B/W (disk hygiene, backups, WIP snapshots) — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every growing thing on the disk gets a limit and a cleanup that runs on its own, low space is reported before it hurts, configured targets are backed up (restic `snapshot` or rsync `mirror`) on a schedule with automatic verification, every repository under the declared roots gets a WIP snapshot every 5 minutes without its branches, index or working tree being touched, and `cairn doctor host` shows all of it with the fix command for each problem.

**Architecture:** Three new policy packages beside `internal/host/sleep`: `internal/host/disk`, `internal/host/backup`, `internal/host/wip`. Each one has two halves. The first is a pure `Actions(...) []plan.Action` that `host.DesiredActions`/`host.UserActions` merge into the existing plan → apply → uninstall pipeline: drop-ins, cairn user units and timers, enabling `paccache.timer`, all recorded in the inventories. The second is a job the timers run (`cairn host disk-clean|disk-watch`, `cairn host backup run|verify`, `cairn host wip-snapshot`). Jobs run as the user, shell out through `execx.Runner`, append to a user event log `<State>/host/events.jsonl` (`events.Log`), and print a plan unless `--run` is given. Doctor checks read only that log and the state files, with one bounded probe at most. Root changes (journald, coredump, paccache drop-ins) come only from `host.Builder.Build` on the root side, through the allowlist and the `apply-root` path the sleep module already uses.

**Tech Stack:** Go 1.25 (module `github.com/mrqwer/cairn`), `go-toml/v2`, `cobra`, `golang.org/x/sys/unix` (`Statfs`), stdlib `net/http` (REST reachability), `math/rand/v2`. Existing `internal/{config,plan,inventory,doctor,events,execx,fsx,xdg,detect,workspace}`, `internal/host/{sleep,gpu}`. External tools are only ever run, never linked: `systemctl`, `docker`/`podman`, `restic`, `rsync`, `ssh`, `secret-tool`, `gdbus`, `git`, `notify-send`.

**Spec:** `docs/specs/host.md` §6, §7, §8, with §9 (doctor rows), §10 (config), §11 (profile), §12 (verification) and the §13 owner decisions. Patterns to follow: §4 (plan/apply, privilege model), §4.1 (classes of change), §4.2 (shared foundation). Sleep (§5) is built and must not change behaviour. House style: `docs/superpowers/plans/2026-12-05-confighub.md`.

## Global Constraints

- No new dependencies. `go.mod` keeps exactly `go-toml/v2`, `cobra` and `x/sys` as direct requirements. Go 1.25.
- **Plan first, always.** `cairn host plan` shows every new file, unit and enable, grouped into user-level and needs-root. Every job command (`disk-clean`, `backup run`, `backup verify`, `wip-snapshot`, `wip restore`) prints what it would do by default and acts only with `--run` (the timers pass `--run`) or after a confirmation on a terminal. `wip restore --worktree` requires a confirmation or `--yes`.
- **Never destructive by default (§3, §6).** Container volumes are never pruned. Images unused for 30 days are opt-in (`prune_unused_images = false`). Trash emptying is opt-in (`trash.empty = false`). Deletion happens only inside a declared cache or temp path: symlinks are not followed, the walk stays on one device (`st_dev`), and the declared path itself is never removed. Mirror `--delete` is off by default. AI tool transcripts are never touched.
- **Root.** The root side regenerates only the disk drop-ins: `/etc/systemd/journald.conf.d/50-cairn.conf`, `/etc/systemd/coredump.conf.d/50-cairn.conf`, `/etc/systemd/system/paccache.service.d/50-cairn.conf`, and enabling `paccache.timer`. They go through `plan.CheckRootAction` and `apply-root`; nothing else runs as root. `plan.NewRootRequest` zeroes `Host.Backup` and `Host.WIP`, so backup URLs and roots never reach root or `/var/lib/cairn/host/config.json`.
- **WIP never alters the user's repository state:** no write to `.git/index`, `HEAD`, `refs/heads/*`, `refs/tags/*` or the working tree. Every git call has `GIT_OPTIONAL_LOCKS=0`, so `git status` does not refresh the real index. Trees are built in a temporary index (`GIT_INDEX_FILE` under `$XDG_RUNTIME_DIR/cairn/wip/`). Only `refs/wip/<worktree>/<branch>` and its reflog are written. Nothing is ever pushed.
- **Secrets:** the restic password is never on argv, in an environment variable value, in config or in a log. It comes from `RESTIC_PASSWORD_COMMAND=secret-tool lookup service cairn-backup target <name>` (keyring) or from `RESTIC_PASSWORD_FILE=<Config>/secrets/backup-<name>` (headless opt-in, the file must be mode 0600 and owned by the user). A URL with a password in it (`user:pass@`) is a validation error. The repository is passed as `RESTIC_REPOSITORY`, never on argv.
- **Credentials are never backed up** (default excludes, always added, cannot be removed): `auth.json`, `.credentials.json`, `oauth_creds.json`, `credentials.json`, `*.key`, `*.pem`, `*.p12`, `id_rsa`, `id_ecdsa`, `id_ed25519`, `.netrc`, `.git-credentials`, `.pgpass`, `<Config>/secrets/`.
- **Tests:** temp dirs only. `HOME` and every `XDG_*` variable are `t.Setenv`'d to `t.TempDir()` paths. System files go through `fsx.Root{Dir: t.TempDir()}`. External commands run through `execx.FakeRunner`, or through fake binaries in a `t.TempDir()` first on `PATH`. No test runs real `systemctl`, `journalctl`, `docker`, `restic`, `rsync`, `ssh` or `secret-tool`, and no test reads the real disk's `/proc/self/mounts` (it goes through a seam). WIP tests use real `git` on temporary repositories with `GIT_CONFIG_GLOBAL=/dev/null` and `GIT_CONFIG_NOSYSTEM=1`, and skip when `git` is absent.
- **Tools are detected at runtime** (`exec.LookPath` through an injectable `LookPath func(string) (string, error)`). A missing `restic`, `rsync`, `docker`/`podman`, `secret-tool` or `paccache` never fails `plan` or `apply`. It produces a doctor row naming the package to install, and the affected job records `skipped`.
- Spec values used verbatim: journald `SystemMaxUse=1G`, `SystemKeepFree=5G`; coredump `MaxUse=2G`; package cache keeps 2; build cache `until=336h` weekly; unused images 30 days (opt-in); watch 85% / 95%; backup hourly, `--keep-hourly 24 --keep-daily 7 --keep-weekly 4 --keep-monthly 12`, runs on AC or above 30% battery, `max_age` 3 days, weekly `restic check --read-data-subset=5%`, monthly sample restore; WIP every 5 min, file cap 20 MB, reflog `--expire=14.days`, 500 MB of new blobs per 14 days.
- File header for every generated file: `fsx.Header(<policy>)`, with policy `disk`, `backup` or `wip`. Managed files are recorded in the inventories as `inventory.DropIn`, enables as `inventory.UnitEnable`, so `cairn host uninstall` removes them through the existing `UninstallPlan` without new code paths.
- Commit messages describe the change only, plain text, no trailer. Do not push. Public repo: no personal names, hosts or paths in code, fixtures or tests (`/home/u`, `backup@server` are fine as placeholders).

## Review Focus

1. **WIP while git is busy, or on odd repository states** (a rebase in progress, `index.lock` held, unborn branch, detached HEAD, linked worktree, submodule, file deleted but tracked, file > 20 MB, filename with a newline). Expected: the repo is skipped or snapshotted correctly, and the real index, `HEAD` and working tree stay byte-identical. Task 10: `TestSnapshotLeavesIndexHeadWorktreeIdentical` (checksums of `.git/index`, `HEAD`, `refs/heads`, working tree before and after), `TestSkipWhileRebaseOrIndexLock`, `TestUnbornAndDetachedRefNames`, `TestLinkedWorktreeOwnRef`, `TestNewlineFilenameAndDeletion`.
2. **Cleanup reaching outside its declared path** (a symlink in `~/.cache/go-build` pointing to `~/projects`, a cache path that is itself a symlink, a bind mount below a cache, a configured path of `~` or `/`). Expected: nothing outside is touched, and `~`, `/` and `$XDG_CONFIG_HOME` are refused as cache paths. Task 3: `TestTrimNeverFollowsSymlinkOrCrossesDevice`, `TestCachePathRefusesHomeAndRoot` (config side in Task 1).
3. **A backup target that is offline, locked or on battery** (USB disk unplugged, keyring locked, 25% battery, SFTP host down). Expected: recorded as `skipped` with the reason, never `failed`, no keyring prompt from a timer, and doctor warns only after `max_age`. Task 7: `TestRunSkipsUnreachablePathTarget`, `TestRunSkipsLockedKeyringWithoutLookup`, `TestRunSkipsOnLowBatteryRunsOnAC`; Task 9: `TestDoctorWarnsOnlyAfterMaxAge`.
4. **The restic password or a URL credential leaking** into argv, the environment, events, `plan --json` or an error message. Task 6: `TestResticCommandNeverCarriesPassword`, `TestURLWithPasswordRefused`; Task 7: `TestEventsCarryNoSecrets`.
5. **Uninstall after the new policies** (it must remove every disk, backup and WIP unit and drop-in, put `paccache.timer` back in its previous state, and leave `refs/wip/*` and backup repositories alone). Task 12: `TestApplyUninstallRoundTripHygiene`.
6. **Disk watch on odd mounts** (tmpfs, squashfs snaps, overlay, a read-only ISO at 100%, many bind mounts of one device). Expected: only real block-backed filesystems are watched, each device once, and no notification storms (one per state change). Task 4: `TestWatchFiltersPseudoAndDuplicateDevices`, `TestWatchNotifiesOnStateChangeOnly`.

---

## File Structure

```
internal/config/types.go, size.go       Disk, Backup, WIP structs; Size, Percent types
internal/config/defaults.toml           [host.disk*], [host.backup], [host.wip] defaults
internal/config/validate.go             validateDisk, validateBackup, validateWIP
internal/host/units.go                  Calendar(interval), UserEventsPath, timer/service builders
internal/host/disk/policy.go            Actions: journald/coredump/paccache drop-ins, user tmpfiles, timers
internal/host/disk/clean.go             CleanPlan/Run: containers, caches, trash
internal/host/disk/walk.go              bounded same-device walker (sizes, oldest-first, largest dirs)
internal/host/disk/watch.go             mounts, Statfs, thresholds, growth samples, state
internal/host/disk/doctor.go            disk checks
internal/host/backup/target.go          Target normalisation, URL schemes, tool detection, password source
internal/host/backup/command.go         restic/rsync argv + env builders, excludes
internal/host/backup/run.go             Run: power, reachability, backup, forget, events
internal/host/backup/verify.go          check, sample restore, mirror compare, large-file scan
internal/host/backup/policy.go          per-target units/timers/path units, verify timer
internal/host/backup/doctor.go          backup checks
internal/host/wip/discover.go           repos under roots, worktree id, busy detection
internal/host/wip/snapshot.go           change hash, temp-index tree, commit-tree, update-ref, expire, cap
internal/host/wip/store.go              list/show/restore over refs/wip reflogs
internal/host/wip/policy.go, doctor.go  timer + service, checks
internal/plan/allowlist.go, root.go     new root dirs; NewRootRequest strips Backup/WIP
internal/host/host.go                   merge disk/backup/wip actions
internal/cli/host_disk.go, host_backup.go, wip.go, doctor.go, host.go
docs/guide/host.md, docs/program.md
```

---

### Task 1: Config surface for disk, backup and WIP

**Files:**
- Create: `internal/config/size.go`
- Modify: `internal/config/types.go`, `internal/config/defaults.toml`, `internal/config/validate.go`, `internal/config/explain.go` (if keys need listing), `internal/plan/root.go` (`NewRootRequest`)
- Test: `internal/config/size_test.go`, `internal/config/validate_test.go`, `internal/config/load_test.go`, `internal/plan/root_test.go`

**Interfaces:**
- Produces:
  - `type Size struct{ Bytes int64 }`. Parses `"1G"`, `"500M"`, `"20MB"`, `"2GiB"`, `"512K"`, and a bare number as bytes. Binary multiples throughout (K = 1024, matching journald). `func (s Size) Journald() string` gives the shortest exact `K/M/G/T` spelling (`1G`). Text marshal and unmarshal are like `Duration`.
  - `type Percent struct{ Value int }`, parsed from `"85%"` (0–100).
  - `Host` gains `Disk Disk "disk"`, `Backup Backup "backup"` and `WIP WIP "wip"`.
  - `type Disk struct{ Watch DiskWatch "watch"; Journal Journal "journal"; Coredump Coredump "coredump"; PackageCache PackageCache "package_cache"; Containers Containers "containers"; Caches []Cache "cache"; Tmp []TmpDir "tmp"; Trash Trash "trash" }`
  - `DiskWatch{Warn, Critical Percent; Interval Duration; Roots []string}`, defaults `85%`, `95%`, `15min`, roots `["~"]`.
  - `Journal{SystemMaxUse, SystemKeepFree Size}` with `1G`/`5G`, and `Coredump{MaxUse Size}` with `2G`.
  - `PackageCache{Manage bool; Keep int}` with `true`/`2`.
  - `Containers{Manage bool; BuildCacheAge Duration "build_cache_age"; PruneDangling bool "prune_dangling"; PruneUnusedImages bool "prune_unused_images"; UnusedImageAge Duration "unused_image_age"}` with `true`, `14d`, `true`, `false`, `30d`.
  - `Cache{Name, Path string; Max Size}`, `TmpDir{Path string; Age Duration}`, `Trash{Empty bool; Age Duration}` with `false`/`30d`.
  - `type Backup struct{ Roots, Excludes []string; GitIgnore bool "git_ignore"; LargeFile Size "large_file"; MinBattery int "min_battery"; Keep Keep "keep"; Targets []BackupTarget "target" }`, with `Keep{Hourly, Daily, Weekly, Monthly int}` = `24, 7, 4, 12`, `min_battery = 30`, `large_file = "1G"`, `targets = []`.
  - `BackupTarget{Name, Kind, URL string; Roots []string; Interval, MaxAge Duration "max_age"; Headless, Delete bool; GitIgnore *bool "git_ignore"}`.
  - `type WIP struct{ Enable bool; Roots []string; Interval Duration; MaxFileSize Size "max_file_size"; Expire Duration; SizeCap Size "size_cap"; MaxRepos int "max_repos" }` with `true`, `[]`, `5min`, `20MB`, `14d`, `500MB`, `50`.
  - Default caches in `defaults.toml`, each a `[[host.disk.cache]]`: `go-build ~/.cache/go-build 10G`, `pip ~/.cache/pip 2G`, `npm ~/.npm/_cacache 2G`, `yarn ~/.cache/yarn 2G`, `pnpm ~/.local/share/pnpm/store 5G`, `cargo ~/.cargo/registry/cache 2G`.
  - Validation (`ValidateHost` appends, all problems at once):
    - `warn < critical ≤ 100`.
    - Intervals in the calendar set: watch `5min|10min|15min|30min|1h`, wip `1min|2min|5min|10min|15min|30min`, target `15min|30min|1h|2h|3h|4h|6h|8h|12h|24h`.
    - Cache and tmp paths are `~/…` or absolute and clean. They are refused when equal to `~`, `/`, `$XDG_CONFIG_HOME` or `$XDG_DATA_HOME`, or when inside `~/.ssh`, `~/.gnupg` or `<Config>/secrets`.
    - Target `name` matches `^[a-z0-9][a-z0-9_-]{0,31}$` and is unique; `kind` is `snapshot|mirror` (empty means snapshot).
    - The URL scheme is one of `path|sftp|rest|s3|rclone`; `mirror` allows only `path|sftp`. No control characters. `rest:` URLs with `user:pass@` are refused (message names the target, never the URL).
    - `min_battery` is 0–100; `keep.*` ≥ 0; `max_repos` is 1–500.
  - `func (t BackupTarget) Normalized(b Backup) BackupTarget` fills zero values: kind `snapshot`, interval `1h`, max_age `72h`, roots from `b.Roots`, git_ignore from `b.GitIgnore`.
  - `plan.NewRootRequest(mode, h)` sends `h` with `Backup` and `WIP` zeroed.
- Consumes: `config.Duration`, `checkPath`, the flat `knownKeys` derived from `defaults.toml` (array-of-tables keys `host.disk.cache`, `host.disk.tmp`, `host.backup.target` are leaf arrays).

- [ ] **Step 1: Write failing tests**
  - `TestSizeParseAndJournald` (table: `"1G"`→1073741824→`"1G"`; `"20MB"`→20971520; `"1.5G"` error; `"-1G"` error).
  - `TestPercentParse` (`"85%"`→85; `"101%"`, `"85"` errors).
  - `TestHostHygieneDefaults` (every default above, six caches in order).
  - `TestValidateHygiene` (table: warn ≥ critical; `7min` watch interval; cache path `~`; cache path `~/.ssh/x`; duplicate target name; `mirror` with `s3:`; `rest:https://u:p@h/` refused and its message does not contain `u:p`; `ftp:` scheme).
  - `TestTargetNormalized`.
  - `TestRootRequestOmitsBackupAndWIP` (JSON of the request has no `target`, no `roots` under backup/wip).
- [ ] **Step 2: Run** `go test ./internal/config/ ./internal/plan/`. Expected: FAIL (undefined).
- [ ] **Step 3: Implement** the types, defaults, validation and request stripping.
- [ ] **Step 4: Run** `go test -race ./internal/config/ ./internal/plan/`. Expected: PASS, and the sleep/gpu tests unchanged.
- [ ] **Step 5: Commit** `feat: host config for disk hygiene, backups and WIP snapshots`

---

### Task 2: Disk policy actions (drop-ins, paccache, user tmpfiles, timers) and shared unit helpers

**Files:**
- Create: `internal/host/units.go`, `internal/host/disk/policy.go`
- Modify: `internal/plan/allowlist.go` (rootDirs, policy paths), `internal/host/host.go` (`DesiredActions`, `UserActions`, `Builder.Build` apply mode)
- Test: `internal/host/units_test.go`, `internal/host/disk/policy_test.go`, `internal/plan/plan_test.go` (allowlist table)

**Interfaces:**
- Produces:
  - In `internal/host/units.go`:
    - `func Calendar(d time.Duration) (string, error)`: `1min`→`*:0/1`, `5min`→`*:0/5`, `1h`→`hourly`, `2h`→`0/2:00`, `24h`→`daily`; any other value is an error.
    - `func UserTimer(policy, name, desc, onCalendar string, persistent bool, extra string) plan.Action` and `func UserService(policy, name, desc string, execStart []string, lowPriority bool) plan.Action`. Both are `WriteFile`s in the user unit dir with header, class `DropIn`. `lowPriority` adds `Nice=19`, `IOSchedulingClass=idle`, `CPUSchedulingPolicy=idle`. Every service is `Type=oneshot`.
    - `func UserEventsPath(d xdg.Dirs) string` = `<State>/host/events.jsonl`.
    - Every timer has `[Install] WantedBy=timers.target` and an `EnableUnit` action (user unit).
  - In `internal/host/disk`:
    - `const Policy = "disk"`.
    - `func RootActions(d config.Disk, sys detect.System, paccacheInstalled bool) []plan.Action`:
      - `/etc/systemd/journald.conf.d/50-cairn.conf` = `[Journal]\nSystemMaxUse=1G\nSystemKeepFree=5G\n`.
      - `/etc/systemd/coredump.conf.d/50-cairn.conf` = `[Coredump]\nMaxUse=2G\n`.
      - When `sys.PkgManager == "pacman" && d.PackageCache.Manage && paccacheInstalled`: `/etc/systemd/system/paccache.service.d/50-cairn.conf` = `[Service]\nExecStart=\nExecStart=/usr/bin/paccache -rk2\nExecStart=/usr/bin/paccache -ruk0\n` (with `-rk<Keep>`), then `EnableUnit paccache.timer`.
      - No restart command is planned. **Builder's call:** the drop-ins take effect at the next journald start, and `plan` adds the note "journald limits apply after reboot or `sudo systemctl restart systemd-journald`". No new root command enters the allowlist.
    - `func Notes(d config.Disk, sys detect.System, paccacheInstalled bool) []string`: apt/dnf get the manual command (`apt-get autoclean`, `dnf clean packages`) as report-only; pacman without `pacman-contrib` gets `install pacman-contrib for package-cache cleanup`.
    - `func UserActions(d config.Disk, self, userUnitDir string, d2 xdg.Dirs) []plan.Action`:
      - `<Config parent>/user-tmpfiles.d/cairn.conf` with one `e <path> - - - <age>` line per `[[host.disk.tmp]]`, only when there are any.
      - `cairn-disk-clean.service` (`<self> host disk-clean --run`, low priority) + `cairn-disk-clean.timer` (`OnCalendar=weekly`, `Persistent=true`).
      - `cairn-disk-watch.service` (`<self> host disk-watch --run`) + `cairn-disk-watch.timer` (`Calendar(watch.interval)`, `Persistent=false`).
  - `rootDirs` gain `/etc/systemd/journald.conf.d`, `/etc/systemd/coredump.conf.d`, `/etc/systemd/system/paccache.service.d`. `paccache.timer` is already in `policyUnits`.
  - `Builder.Build(ModeApply)` probes `paccacheInstalled` as `b.Root` holding `/usr/lib/systemd/system/paccache.timer`.
- Consumes: Task 1 config; `fsx.Header`; `plan.Action`; `inventory.DropIn`, `inventory.UnitEnable`.

- [ ] **Step 1: Write failing tests**
  - `TestCalendar` (table above plus `7min` error).
  - `TestDiskRootActionsExactContent` (the three file bodies byte-for-byte with header; `Keep = 3` → `-rk3`).
  - `TestPaccacheOnlyWhenInstalledAndPacman` (apt → no paccache actions and the apt note; pacman without the timer file → note).
  - `TestDiskUserUnits` (four unit files, two enables, low-priority lines on the clean service only).
  - `TestUserTmpfilesOnlyWhenDeclared`.
  - `TestRootAllowlistAcceptsDiskDropIns` and `TestRootAllowlistRefusesJournaldMainConf` (`/etc/systemd/journald.conf` refused).
  - `TestDesiredActionsSleepUnchanged`: sleep actions are byte-identical to before, and disk actions come after GPU and the pacman hook, before daemon-reloads.
- [ ] **Step 2: Run** `go test ./internal/host/... ./internal/plan/`. Expected: FAIL.
- [ ] **Step 3: Implement.** Root disk actions are inserted in `DesiredActions` before `cmds`, so the root `daemon-reload` still comes last.
- [ ] **Step 4: Run** `go test -race ./internal/host/... ./internal/plan/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: host disk policy drop-ins, paccache and cleanup timers`

---

### Task 3: Disk cleanup job (`cairn host disk-clean`)

**Files:**
- Create: `internal/host/disk/walk.go`, `internal/host/disk/clean.go`, `internal/cli/host_disk.go`
- Modify: `internal/cli/host.go` (register command), `internal/events/log.go` (kinds)
- Test: `internal/host/disk/walk_test.go`, `internal/host/disk/clean_test.go`, `internal/cli/host_disk_test.go`

**Interfaces:**
- Produces:
  - Event kinds: `KindDiskClean = "disk.clean"`, `KindDiskWatch = "disk.watch"`, `KindBackupRun = "backup.run"`, `KindBackupVerify = "backup.verify"`, `KindWIPSnapshot = "wip.snapshot"`, `KindWIPCap = "wip.cap"`. Data always carries `result` ∈ `ok|skipped|failed`, plus `reason`, `bytes_freed`, `target`, `repo` as relevant.
  - `type Walker struct{ MaxEntries int; Deadline time.Time }` (defaults 200 000 entries, 30 s).
  - `func (w Walker) Files(root string) ([]FileInfo, error)` with `type FileInfo struct{ Path string; Size int64; MTime time.Time }`. It uses `os.Lstat` and does not follow symlinks. It does not descend into a directory whose `st_dev` differs from the root's, or past the limits (it then returns `ErrWalkLimit` with what it has).
  - `func (w Walker) DirSizes(root string, depth int) (map[string]int64, error)`.
  - `type CleanStep struct{ Rule, Desc string; Cmd []string; Remove []string; Bytes int64 }` and `type Cleaner struct{ Cfg config.Disk; Home string; Runner execx.Runner; LookPath func(string) (string, error); Walker Walker; Now func() time.Time }`.
  - `func (c Cleaner) Plan(ctx context.Context) ([]CleanStep, []string)`. The `[]string` holds skipped rules with reasons. Rules:
    - `containers.build-cache`: `docker builder prune --force --filter until=336h` (from `BuildCacheAge`); podman: `podman system prune --force --filter until=336h` **without** `--volumes`. Docker is preferred when both exist and `docker info` succeeds.
    - `containers.images-dangling`: `docker image prune --force`.
    - `containers.images-unused` (opt-in only): `docker image prune --all --force --filter until=720h`.
    - `cache.<name>`: when the cache's total > `Max`, the oldest files by mtime are listed until the total is ≤ 90% of `Max`.
    - `trash` (opt-in): `~/.local/share/Trash/files/<x>` and `info/<x>.trashinfo` pairs whose `DeletionDate` is older than `Age`.
  - `func (c Cleaner) Run(ctx context.Context, steps []CleanStep, log events.Log) error` runs commands, removes files with `os.Remove`, and re-checks before each removal that the path is still a regular file under the rule's declared root on the same device (otherwise it is skipped). It appends one `disk.clean` event per rule with `bytes_freed`. A failing rule does not stop the others.
  - CLI `cairn host disk-clean [--run] [--json]`: without `--run` it prints the steps and the total bytes, and changes nothing.
- Consumes: Task 1 (`config.Disk`), Task 2 (`host.UserEventsPath`), `execx.Runner`, `events.Log`.

- [ ] **Step 1: Write failing tests**
  - `TestTrimNeverFollowsSymlinkOrCrossesDevice` (Review Focus 2): in a temp cache, a symlink to a sibling "projects" dir with files survives, and so does its target. The device check goes through a `devOf` seam that reports a different device for one subdirectory, which is not entered.
  - `TestTrimOldestUntilNinetyPercent` (cap 1000 bytes, files of 300 bytes with increasing mtimes → oldest removed until ≤ 900).
  - `TestCleanPlanContainersDockerThenPodman` (`FakeRunner`: docker present and `docker info` ok → docker argv exactly as above; docker absent, podman present → podman argv; neither → skipped `docker or podman not installed`).
  - `TestUnusedImagesOnlyWhenOptedIn`.
  - `TestVolumesNeverPruned` (no step's `Cmd` contains `volume` or `--volumes`).
  - `TestTrashOptInAndPairs` (only pairs older than 30 days; `.trashinfo` without file removed alone).
  - `TestRunRechecksBeforeRemove` (a file replaced by a symlink between Plan and Run is not removed).
  - `TestDiskCleanDryRunChangesNothing` (CLI without `--run`: tree checksum identical, runner saw only read-only commands `docker info`).
- [ ] **Step 2: Run** `go test ./internal/host/disk/ ./internal/cli/ -run 'Trim|Clean|Volumes|Trash|DiskClean'`. Expected: FAIL.
- [ ] **Step 3: Implement.** The device check is an `devOf func(fs.FileInfo) uint64` seam defaulting to `Stat_t.Dev`.
- [ ] **Step 4: Run** `go test -race ./internal/host/disk/ ./internal/cli/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: host disk-clean job for containers, caches and trash`

---

### Task 4: Disk watch (`cairn host disk-watch`) with growth samples and notifications

**Files:**
- Create: `internal/host/disk/watch.go`
- Modify: `internal/cli/host_disk.go`
- Test: `internal/host/disk/watch_test.go`

**Interfaces:**
- Produces:
  - `type Mount struct{ Dev, Dir, FSType string }`.
  - `func Mounts(root fsx.Root) ([]Mount, error)` parses `/proc/self/mounts` (octal escapes `\040` decoded). It keeps `ext2|ext3|ext4|xfs|btrfs|f2fs|bcachefs|vfat|exfat|ntfs3|zfs`, drops read-only mounts (`ro` option) and keeps the first mount per `Dev`.
  - `type Usage struct{ Mount; Used, Total uint64; Pct int }`. `var statfs = unix.Statfs` is a seam; usage counts reserved blocks as used (`(Blocks-Bavail)/Blocks`, like `df`).
  - `type WatchState struct{ Levels map[string]string; Samples []Sample }` stored at `<State>/host/disk-watch.json`, with `type Sample struct{ TS time.Time; Dirs map[string]int64 }`. At most one sample per day; samples older than 35 days are dropped.
  - `func Watch(ctx context.Context, cfg config.DiskWatch, mounts []Usage, st *WatchState, w Walker, home string, now time.Time) (changes []Level, top []Growth)` with `type Level struct{ Dir, From, To string; Pct int }` (`ok|warn|crit`) and `type Growth struct{ Dir string; Delta int64 }`.
    - The walker runs only on the declared `Watch.Roots` (depth 2), only when a level rose or the daily sample is due. It never runs on `/`.
    - Growth compares against the newest sample ≥ 7 days old.
  - CLI `cairn host disk-watch [--run]`. With `--run` it saves state, appends a `disk.watch` event per change, and sends a notification for each rise to `warn` or `crit` through `sleep.Send`: title `cairn: disk <dir> at <pct>%`, body naming the top 3 growing directories with sizes. No notification on unchanged level or a fall. Without `--run` it prints the table.
- Consumes: Task 3 `Walker`, `events.Log`, `sleep.Send`, Task 1 `DiskWatch`.

- [ ] **Step 1: Write failing tests**
  - `TestWatchFiltersPseudoAndDuplicateDevices` (Review Focus 6: fixture mounts with tmpfs, overlay, squashfs, `ro` iso9660, `/` and `/home` bind of the same dev → two kept).
  - `TestMountsDecodesOctalSpaces`.
  - `TestWatchLevels` (84 → ok, 85 → warn, 95 → crit, using a fake `statfs`).
  - `TestWatchNotifiesOnStateChangeOnly` (ok→warn notifies; warn→warn not; warn→crit notifies; crit→ok records, no notification; `FakeRunner` counts `notify-send` calls).
  - `TestGrowthAgainstWeekOldSample` (samples at day 0 and day 8; growth of `~/projects` = delta; never walks `/`).
  - `TestSampleRetention35Days`.
- [ ] **Step 2: Run** `go test ./internal/host/disk/ -run 'Watch|Mounts|Growth|Sample'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/host/disk/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: host disk-watch thresholds, growth samples and notifications`

---

### Task 5: Disk doctor checks

**Files:**
- Create: `internal/host/disk/doctor.go`
- Modify: `internal/cli/doctor.go` (`hostChecks` appends `diskChecks`)
- Test: `internal/host/disk/doctor_test.go`, `internal/cli/doctor_test.go`

**Interfaces:**
- Produces `func Checks(cfg config.Disk, env CheckEnv) []doctor.Check`, with `type CheckEnv struct{ Root fsx.Root; Mounts func() ([]Usage, error); State WatchState; Events []events.Event; Runner execx.Runner; LookPath func(string) (string, error); UnitState func(user bool, unit string) string; Now func() time.Time }`. IDs and rows:
  - `host.disk.usage`: Crit at ≥ critical, Warn at ≥ warn. Evidence `"/home 91% (warn 85%); top growth: ~/projects +12G"`. Fix `cairn host disk-clean` (shows the plan).
  - `host.disk.clean`: last `disk.clean` per rule with time and bytes freed. Warn when the last run is older than 14 days or a rule failed. Fix `systemctl --user start cairn-disk-clean.service`.
  - `host.disk.volumes`: `docker system df -v --format '{{json .}}'` (5 s timeout) lists unused volumes with sizes. Always OK or Skip (report only). Evidence `"3 unused volumes, 4.2G: a, b, c"`. Fix `docker volume rm <name> (your data: review first)`.
  - `host.disk.pkgcache`: pacman with `paccache.timer` disabled → Warn, fix `cairn host apply`; no pacman-contrib → Warn `install pacman-contrib`; apt/dnf → Skip with the manual command.
  - `host.disk.tmpfiles`: only when tmp rules exist. User `systemd-tmpfiles-clean.timer` not enabled → Warn, fix `systemctl --user enable --now systemd-tmpfiles-clean.timer`.
  - `host.disk.cache`: each known cache over its cap → Warn. The generic `~/.cache/*` children larger than 1G are listed (report only, never trimmed).
- Consumes: Tasks 3–4.

- [ ] **Step 1: Write failing tests**
  - `TestDiskUsageCritExitCode` (95% → Crit → `doctor.ExitCode` = 2).
  - `TestDiskCleanStaleWarn`.
  - `TestVolumesReportOnly` (never Crit/Warn).
  - `TestPkgCacheRows` (pacman/apt/no contrib).
  - `TestTmpfilesTimerWarn`.
  - `TestGenericCacheReportedNotTrimmed`.
  - `TestHostDoctorIncludesDiskRows` (CLI, all seams faked).
- [ ] **Step 2: Run** `go test ./internal/host/disk/ ./internal/cli/ -run 'Disk|Volumes|PkgCache|Tmpfiles|GenericCache'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/host/disk/ ./internal/cli/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: host doctor rows for disk usage, cleanup and caches`

---

### Task 6: Backup targets, tool detection, password source and command builders

**Files:**
- Create: `internal/host/backup/target.go`, `internal/host/backup/command.go`
- Test: `internal/host/backup/target_test.go`, `internal/host/backup/command_test.go`

**Interfaces:**
- Produces:
  - `type Scheme string` with values `path|sftp|rest|s3|rclone`.
  - `type Target struct{ config.BackupTarget; Scheme Scheme; Dest string; Roots []string }`.
  - `func Resolve(t config.BackupTarget, b config.Backup, home, user string, projectRoots []string) (Target, error)`:
    - It expands `$USER` and a leading `~/` only.
    - `Dest` is the path for `path:`, `user@host:/path` for `sftp:`, the URL otherwise.
    - When roots are empty, it uses the default set: `projectRoots` (workspace project roots), `$XDG_CONFIG_HOME`, `$XDG_STATE_HOME/nvim`, `~/.claude`, `~/.codex`, `~/.gemini`, `<State>/cairn`. Roots that do not exist are dropped at run time, not at resolve time.
  - `type Tools struct{ Restic, Rsync, SSH, SecretTool, Gdbus string }`. `func DetectTools(lookPath func(string) (string, error)) Tools`. `func (t Tools) Missing(tg Target) []string` returns `restic` for snapshot targets, `rsync` (and `ssh` for sftp) for mirror targets, and `secret-tool` when the target is not headless.
  - `type PasswordSource struct{ Command []string; File string }`. `func Password(tg Target, d xdg.Dirs, tools Tools, root fsx.Root) (PasswordSource, error)`:
    - Headless: `<Config>/secrets/backup-<name>`, which must exist with mode `0600` and the user as owner, else an error naming the fix `chmod 600 <path>`.
    - Otherwise `["secret-tool","lookup","service","cairn-backup","target",<name>]`.
  - `func Excludes(b config.Backup, d xdg.Dirs) []string`. The order is: credentials (Global Constraints list), then regenerable `node_modules`, `target`, `.venv`, `dist`, `build`, `__pycache__`, `.cache`, then `b.Excludes`.
  - `type Cmd struct{ Argv, Env []string }`, where `Env` holds additions only, as `KEY=value`.
  - `func ResticBackup(tg Target, pw PasswordSource, excludeFile string) Cmd` = `restic backup --one-file-system --exclude-file <f> --tag cairn --json <roots...>`, with env `RESTIC_REPOSITORY=<url>` plus `RESTIC_PASSWORD_COMMAND=<joined>` or `RESTIC_PASSWORD_FILE=<file>`.
  - `func ResticForget(tg, pw, k config.Keep, prune bool) Cmd` = `restic forget --tag cairn --keep-hourly 24 --keep-daily 7 --keep-weekly 4 --keep-monthly 12 [--prune]`.
  - `func ResticCheck(tg, pw) Cmd` = `restic check --read-data-subset=5%`.
  - `func ResticInit`, `ResticLs(snapshot)`, `ResticRestore(snapshot, target string, includes []string)`, `ResticStats` (`stats --mode raw-data --json`).
  - `func RsyncMirror(tg Target, home, excludeFile string) Cmd` = `rsync -a --relative --partial --exclude-from=<f> [--delete] <home>/./<rel-root>... <dest>/`. Roots outside home are passed as `/./<abs>` and land under `<dest>/<abs>`. sftp mirrors use `-e "ssh -o BatchMode=yes -o ConnectTimeout=10"` and the destination `user@host:/path/`.
  - `func RsyncCompare(tg Target, home, listFile string) Cmd` = `rsync -a --dry-run --checksum --itemize-changes --files-from=<list> <home>/ <dest>/`.
  - `func GitIgnoreExcludes(ctx context.Context, r execx.Runner, roots []string) ([]string, error)` (used when `git_ignore`): for every repository directly under a root, it runs `git -C <repo> ls-files --others --ignored --exclude-standard --directory -z` and returns absolute paths.
- Consumes: Task 1.

- [ ] **Step 1: Write failing tests**
  - `TestResolveSchemesAndDest` (each scheme from §10 example; `$USER` expanded; `path:relative` refused).
  - `TestDefaultRootsSet`.
  - `TestToolsMissingPerKind` (snapshot without restic → `[restic]`; mirror sftp without ssh → `[ssh]`; headless needs no secret-tool).
  - `TestHeadlessPasswordFileMode` (0644 → error with `chmod 600`; 0600 → File).
  - `TestResticCommandNeverCarriesPassword` (Review Focus 4: argv and env of every builder contain neither the password text nor the URL in argv; `RESTIC_PASSWORD=` never set).
  - `TestURLWithPasswordRefused` (Task 1's validation, re-exercised through `Resolve`).
  - `TestCredentialExcludesAlwaysFirst` (user `excludes = []` still yields the credential list).
  - `TestRsyncMirrorRelativeLayout` (`~/projects` → `<home>/./projects`; no `--delete` unless set).
  - `TestRetentionFlagsExact` (spec flags verbatim).
- [ ] **Step 2: Run** `go test ./internal/host/backup/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/host/backup/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: host backup targets, tool detection and restic/rsync commands`

---

### Task 7: Backup run job (`cairn host backup run`)

**Files:**
- Create: `internal/host/backup/run.go`, `internal/cli/host_backup.go`
- Modify: `internal/cli/host.go` (register `backup` group)
- Test: `internal/host/backup/run_test.go`, `internal/cli/host_backup_test.go`

**Interfaces:**
- Produces:
  - `type Power struct{ OnAC bool; Percent int; Known bool }`. `func ReadPower(root fsx.Root) Power` reads `/sys/class/power_supply/*/{type,online,capacity}`. No battery means `OnAC = true`.
  - `type Runner struct{ Exec execx.Runner; Root fsx.Root; Tools Tools; Dirs xdg.Dirs; Home string; Log events.Log; Now func() time.Time; HTTPHead func(ctx context.Context, url string) error; KeyringLocked func(ctx context.Context) (bool, error) }`.
  - `func (r Runner) Run(ctx context.Context, tg Target, b config.Backup, dryRun bool) (Result, error)` with `type Result struct{ Status, Reason string; Bytes int64; Snapshot string }`, `Status` ∈ `ok|skipped|failed`. Order of gates:
    1. Missing tools → `skipped` `"restic not installed"`.
    2. Power: on battery and below `min_battery` → `skipped` `"on battery at 25% (< 30%)"`.
    3. Reachability:
       - `path`: the destination's parent exists and is a directory. For `/run/media/...` or `/media/...` the destination dir itself must exist.
       - `sftp`: `ssh -o BatchMode=yes -o ConnectTimeout=10 <user@host> true`.
       - `rest`: HTTP HEAD with a 10 s timeout, where any HTTP answer counts as reachable.
       - `s3` and `rclone`: `restic cat config` with a 30 s timeout.
       - A failure → `skipped` `"unreachable: <short reason>"`.
    4. Keyring (non-headless): `gdbus call --session --dest org.freedesktop.secrets --object-path /org/freedesktop/secrets/aliases/default --method org.freedesktop.DBus.Properties.Get org.freedesktop.Secret.Collection Locked`. When it answers `(<true>,)` → `skipped` `"keyring locked"`, and `secret-tool` is **not** run, so no prompt appears from a timer.
    5. Snapshot targets: the exclude file goes to `$XDG_RUNTIME_DIR/cairn/backup-<name>.exclude` (0600). Then `ResticBackup`; the last `summary` JSON line gives `data_added` and `snapshot_id`. Then `ResticForget` (no prune).
    6. Mirror targets: `RsyncMirror`.
    - Every outcome appends one `backup.run` event `{target, result, reason, bytes, snapshot}`. A non-zero exit → `failed` with the last stderr line, passed through `ui.SafeLine` and truncated to 200 bytes.
    - With `dryRun`, gates 1–4 are evaluated, and the commands are printed (argv only, never env values) instead of run.
  - CLI `cairn host backup run [<name>...] [--run] [--json]`. All targets by default. Exit 0 when every target is ok or skipped, 1 when any failed.
- Consumes: Task 6.

- [ ] **Step 1: Write failing tests**
  - `TestRunSkipsUnreachablePathTarget` (Review Focus 3: unplugged `/run/media/u/disk` fixture → skipped, no restic call).
  - `TestRunSkipsLockedKeyringWithoutLookup` (gdbus answers `(<true>,)` → skipped; `FakeRunner.Calls` has no `secret-tool`).
  - `TestRunSkipsOnLowBatteryRunsOnAC` (25% battery → skipped; 25% + AC online → runs; no battery → runs).
  - `TestRunSnapshotParsesSummary` (fixture `restic --json` output → bytes and snapshot id; forget flags follow).
  - `TestRunMirrorArgv`.
  - `TestRunFailureRecordsLastLine`.
  - `TestEventsCarryNoSecrets` (Review Focus 4: the event file has no password-file content, no URL userinfo, no env values).
  - `TestBackupRunDryRunPrintsArgvOnly` (CLI without `--run`: restic not called, output lists the commands).
  - `TestBackupRunExitCodes`.
- [ ] **Step 2: Run** `go test ./internal/host/backup/ ./internal/cli/ -run 'Run|Backup'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/host/backup/ ./internal/cli/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: host backup run with power, reachability and keyring gates`

---

### Task 8: Backup verification, init/test and large-file report

**Files:**
- Create: `internal/host/backup/verify.go`
- Modify: `internal/cli/host_backup.go`
- Test: `internal/host/backup/verify_test.go`, `internal/cli/host_backup_test.go`

**Interfaces:**
- Produces:
  - `type VerifyState struct{ LastCheck, LastSample map[string]time.Time; RepoSize map[string]int64; Large []LargeFile }` at `<State>/host/backup-verify.json`, with `type LargeFile struct{ Path string; Size int64 }`.
  - `func (r Runner) Verify(ctx context.Context, tg Target, st *VerifyState, due bool, rnd *rand.Rand) (Result, error)`. With `due`, a step runs only if its interval has passed: check 7 days, sample 30 days.
    - Snapshot targets:
      - Weekly: `ResticCheck`, then `ResticForget(..., prune=true)`, then `ResticStats` → `RepoSize`.
      - Monthly sample: `ResticLs(latest)` lists the files. 20 are picked at random among regular files ≤ 64 MiB whose live file exists with mtime ≤ the snapshot time. `ResticRestore` restores them into `$XDG_CACHE_HOME/cairn/restore-<rand>/`, which is removed afterwards. Each one is compared byte for byte with the live file.
    - Mirror targets: the same sample selection from the live roots, then `RsyncCompare` must print no itemized line.
    - A mismatch → `failed` with the paths (redacted through `ui.SafeLine`). Gates 1–4 of Task 7 apply. One `backup.verify` event `{target, step: check|sample, result}`.
  - `func LargeFiles(w disk.Walker, roots []string, min int64, limit int) []LargeFile` runs during the weekly verify and keeps the 20 largest at or above `large_file`.
  - CLI:
    - `cairn host backup verify [<name>...] [--due] [--run]`.
    - `cairn host backup init <name>`: shows the target, asks on the terminal, then asks the password twice on `/dev/tty` (no echo, `x/term` is not available, so use `unix.IoctlGetTermios`/`IoctlSetTermios` to clear `ECHO`). It stores the password with `secret-tool store --label "cairn backup <name>" service cairn-backup target <name>` (password on stdin), or writes the headless file 0600. Then it runs `ResticInit`. Mirror targets: it creates nothing and runs the reachability test.
    - `cairn host backup test <name>`: runs the gates and a `restic snapshots --json` or `rsync --dry-run` and prints `reachable, repository ok`.
    - `cairn init --host` prints `no backup target configured; see cairn host backup init` when there are no targets.
- Consumes: Tasks 3, 6, 7.

- [ ] **Step 1: Write failing tests**
  - `TestVerifyDueIntervals` (check at day 8 yes, day 3 no; sample day 31).
  - `TestSampleRestoreComparesBytes` (fake restic writes restored files into the `--target`: identical → ok; one byte flipped → failed naming the path; temp dir removed both ways).
  - `TestSampleSkipsFilesChangedAfterSnapshot`.
  - `TestMirrorCompareNoItemizedLines`.
  - `TestLargeFilesTop20`.
  - `TestInitStoresViaStdinNeverArgv` (`FakeRunner` sees `secret-tool store ...` and the password only in stdin, through an `OSRunner`-shaped seam with `Stdin`).
  - `TestInitRequiresConfirmation` (no tty + no `--yes` → refused, nothing run).
- [ ] **Step 2: Run** `go test ./internal/host/backup/ ./internal/cli/ -run 'Verify|Sample|Mirror|Large|Init'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/host/backup/ ./internal/cli/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: host backup verification, sample restore, init and test`

---

### Task 9: Backup units, timers and doctor rows

**Files:**
- Create: `internal/host/backup/policy.go`, `internal/host/backup/doctor.go`
- Modify: `internal/host/host.go` (`UserActions` merges backup), `internal/cli/doctor.go`
- Test: `internal/host/backup/policy_test.go`, `internal/host/backup/doctor_test.go`

**Interfaces:**
- Produces:
  - `const Policy = "backup"`.
  - `func Actions(b config.Backup, targets []Target, self, userUnitDir string) []plan.Action`. Per target:
    - `cairn-backup-<name>.service`: `ExecStart=<self> host backup run <name> --run`, low priority, `TimeoutStartSec=6h`.
    - `cairn-backup-<name>.timer`: `OnCalendar=<Calendar(interval)>`, `Persistent=true`, `RandomizedDelaySec=5min`, `OnStartupSec=5min`. This catches up after login: user units run only while the user is logged in, so runs missed while locked or logged out are retried.
    - For `path:` targets under `/run/media/` or `/media/`: `cairn-backup-<name>.path` with `PathExists=<dest>` and `Unit=cairn-backup-<name>.service`, enabled. That is the mount trigger.
  - Once, when there are any targets: `cairn-backup-verify.service` (`<self> host backup verify --due --run`) and `cairn-backup-verify.timer` (`OnCalendar=daily`, `Persistent=true`). No targets → no backup actions at all.
  - `func Checks(b config.Backup, targets []Target, env CheckEnv) []doctor.Check`:
    - `host.backup.tool`: a needed tool missing → Crit `"restic not installed; target server cannot run"`, fix `sudo pacman -S restic` (the apt/dnf package name follows `sys.PkgManager`). No targets → Skip `no backup target configured`, fix `cairn host backup init <name>`.
    - `host.backup.<name>`: last success age, last result and reason, repository size. Warn when there was no success for longer than `max_age`, or never.
    - `host.backup.verify`: last check and last sample per target. Crit on the last verify `failed`; Warn when the check is older than 14 days or the sample older than 45 days.
    - `host.backup.large`: OK with the listed files over the threshold. It is a report only, for the user to decide.
- Consumes: Tasks 2, 6–8.

- [ ] **Step 1: Write failing tests**
  - `TestBackupUnitsPerTarget` (exact unit bodies for the §10 example targets; `usb-disk` gets a `.path` unit).
  - `TestNoTargetsNoUnits`.
  - `TestBackupUnitNamesPassAllowlist` (`plan.CheckUserAction` on every enable).
  - `TestDoctorWarnsOnlyAfterMaxAge` (Review Focus 3: skipped for 2 days → OK with evidence "skipped: unreachable"; 4 days → Warn).
  - `TestDoctorToolMissingCrit`.
  - `TestDoctorVerifyFailedCrit`.
- [ ] **Step 2: Run** `go test ./internal/host/... -run 'Backup|Doctor'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/host/... ./internal/cli/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: host backup timers, mount trigger and doctor rows`

---

### Task 10: WIP snapshot engine

**Files:**
- Create: `internal/host/wip/discover.go`, `internal/host/wip/snapshot.go`
- Test: `internal/host/wip/snapshot_test.go`, `internal/host/wip/discover_test.go`, `internal/host/wip/gitenv_test.go` (helper)

**Interfaces:**
- Produces:
  - `type Repo struct{ WorkTree, GitDir, CommonDir string; WorktreeID string }`.
    - `func Discover(roots []string, maxDepth int) ([]Repo, error)` walks to depth 4, does not descend into a found repo, and does not follow symlinks. `.git` may be a directory or a `gitdir:` file (linked worktree or submodule).
    - `WorktreeID` is `main` when `GitDir == CommonDir`, else the first 12 hex digits of SHA-256 of the cleaned absolute worktree path.
  - `func Busy(r Repo) string` returns the busy reason: `index.lock`, `MERGE_HEAD`, `rebase-merge`, `rebase-apply`, `CHERRY_PICK_HEAD`, `REVERT_HEAD` or `BISECT_LOG` in `GitDir`; `""` = free.
  - `type Git struct{ Runner execx.Runner; Env []string }`. Every call is `git -C <worktree>` with env additions `GIT_OPTIONAL_LOCKS=0`, `GIT_TERMINAL_PROMPT=0`, `LC_ALL=C`.
  - `func RefName(r Repo, head HeadInfo) string` with `type HeadInfo struct{ Branch, Commit string; Unborn, Detached bool }`: `refs/wip/<id>/<branch>`, or `refs/wip/<id>/detached-<sha[:12]>` when detached. Branch names are used as-is; they are already valid ref components.
  - `type State struct{ Repos map[string]RepoState }` at `<State>/wip/state.json`, with `type RepoState struct{ ChangeHash, LastTree string; LastSnap time.Time; Ledger []LedgerEntry; Failures int; LastError string; Capped bool }` and `type LedgerEntry struct{ TS time.Time; Bytes int64 }`.
  - `type Snapshotter struct{ Git Git; Cfg config.WIP; RuntimeDir string; Now func() time.Time }`.
  - `func (s Snapshotter) Snapshot(ctx context.Context, r Repo, st *RepoState) (Outcome, error)` with `type Outcome struct{ Result string /* snapshot|unchanged|busy|capped|clean */; Ref, Commit string; Skipped []string; NewBytes int64 }`. Algorithm (spec §8 order):
    1. If `Busy` is set → `busy`.
    2. `git status --porcelain=v2 -z --untracked-files=all` gives the change set. ChangeHash = SHA-256 over that output plus `(size, mtime_ns)` of each listed path (`Lstat`). Equal to `st.ChangeHash` → `unchanged`. An empty status → `clean` (nothing to save).
    3. Temporary index `<RuntimeDir>/cairn/wip/<rand>.index` (0600, removed in `defer`). `git read-tree HEAD`, or `git read-tree --empty` when unborn, with `GIT_INDEX_FILE` set. Listed paths that still exist and are ≤ `max_file_size` go in through `git update-index --add --remove -z --stdin`; larger ones go in `Skipped`. Deleted tracked paths go in the same stdin as removals. Ignored files are never listed, so `.gitignore` is honoured. Submodule entries (`S...` in v2) are not descended.
    4. `git write-tree` → tree. Equal to `st.LastTree` → `unchanged` (ChangeHash still updated).
    5. New bytes = sum of sizes of blobs added or changed versus `HEAD^{tree}` (`git diff-tree -r -z --no-renames <HEAD> <tree>` + `git cat-file --batch-check`). When ledger(14 days) + new > `size_cap` → `capped`: no commit, `st.Capped = true`, and a `wip.cap` event is written by the caller.
    6. `git commit-tree <tree> [-p HEAD] -m "cairn wip <RFC3339>\n\nskipped (> 20MB): a, b"` with `GIT_AUTHOR_NAME/EMAIL` and `GIT_COMMITTER_*` = `cairn wip`/`wip@cairn.invalid`. This avoids user config and hooks; commit-tree never signs.
    7. `git update-ref --create-reflog -m "cairn wip" <ref> <commit>`.
    8. `git reflog expire --expire=14.days <ref>`, using `Cfg.Expire` rendered in days.
  - `func CheckRefspecs(ctx context.Context, g Git, r Repo) []string` reads `git config --get-regexp '^remote\..*\.(fetch|push|mirror)$'`. It reports remotes whose refspec source matches `refs/wip/` (`refs/*`, `+refs/*:*`, `refs/wip/*`) or whose `mirror = true`.
  - `func RunAll(ctx context.Context, s Snapshotter, repos []Repo, st *State, log events.Log, max int) []Outcome` takes repos ordered by oldest `LastSnap` first, at most `max_repos`. Each repo has a 60 s timeout. A failure is recorded in the state and the event and the run continues. One `wip.snapshot` event per run (`{repos, snapshots, skipped, failed}`) plus one per failure.
- Consumes: Task 1 `config.WIP`, `execx.OSRunner{Env}`, `events.Log`.
- Test helper `newRepo(t, opts) (Repo, func(cmd ...string) string)`: `git init -b main` in `t.TempDir()` with `HOME`, `GIT_CONFIG_GLOBAL=/dev/null` and `GIT_CONFIG_NOSYSTEM=1`. `snapshotChecksums(t, r) map[string]string` covers `.git/index`, `.git/HEAD`, every file under `.git/refs/heads`, `.git/packed-refs` and every working-tree file. Tests skip when `git` is not on `PATH`.

- [ ] **Step 1: Write failing tests**
  - `TestSnapshotLeavesIndexHeadWorktreeIdentical` (Review Focus 1: staged change + unstaged change + untracked file → snapshot exists; `snapshotChecksums` before == after; `git diff --cached` output unchanged; the snapshot tree contains all three).
  - `TestUnchangedSkipsSecondRun` (and an edit to an already-modified file of the same size with a new mtime → new snapshot).
  - `TestGitignoreHonouredAndBigFileSkipped` (25 MB untracked file → `Skipped`, named in the message; ignored `build/x` absent from the tree).
  - `TestNotChainedParentIsHead` (two snapshots, both with parent = `HEAD`; the reflog has 2 entries).
  - `TestSkipWhileRebaseOrIndexLock` (each busy marker → `busy`, no ref).
  - `TestUnbornAndDetachedRefNames` (unborn → no parent, `refs/wip/main/main`; detached → `refs/wip/main/detached-<sha12>`).
  - `TestLinkedWorktreeOwnRef` (`git worktree add` → a different id, both refs in the common dir).
  - `TestNewlineFilenameAndDeletion` (path `a\nb` and a deleted tracked file both correct in the tree).
  - `TestSizeCapStopsWithCapped` (`size_cap = "1MB"`, 2 MB of new blobs → `capped`, no ref).
  - `TestReflogExpireCalledWithSpecValue` (FakeRunner: `reflog expire --expire=14.days refs/wip/...`).
  - `TestCheckRefspecs` (`+refs/*:refs/remotes/o/*` and `mirror = true` flagged; the default `+refs/heads/*:...` not).
  - `TestRunAllOldestFirstAndCap`.
  - `TestDiscoverDepthAndNoNesting`.
- [ ] **Step 2: Run** `go test ./internal/host/wip/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/host/wip/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: WIP snapshots under refs/wip with a temporary index`

---

### Task 11: `cairn wip` commands, WIP timer and doctor rows

**Files:**
- Create: `internal/host/wip/store.go`, `internal/host/wip/policy.go`, `internal/host/wip/doctor.go`, `internal/cli/wip.go`
- Modify: `internal/cli/root.go` (register `wip`), `internal/cli/host.go` (hidden `wip-snapshot`), `internal/host/host.go` (`UserActions` merges WIP), `internal/cli/doctor.go`
- Test: `internal/host/wip/store_test.go`, `internal/host/wip/policy_test.go`, `internal/host/wip/doctor_test.go`, `internal/cli/wip_test.go`

**Interfaces:**
- Produces:
  - `type Snap struct{ ID, Ref, Commit, Parent string; TS time.Time; Files int; Skipped []string }`, where `ID` is the first 12 hex digits of the commit. `func List(ctx context.Context, g Git, r Repo) ([]Snap, error)` reads `git reflog show --format=%H%x00%P%x00%ct%x00%gs -z <ref>` for every `refs/wip/*` ref (`git for-each-ref refs/wip`), newest first.
  - `func Find(ctx context.Context, g Git, r Repo, id string) (Snap, error)` resolves only against commits in those reflogs, so an arbitrary commit-ish is refused (`unknown snapshot`). An ambiguous prefix gives an error listing the candidates.
  - `func Show(ctx, g, r, s Snap) (string, error)` = `git diff --stat --summary <Parent> <Commit>` (`git show --stat --root` when unborn).
  - `func RestoreBranch(ctx, g, r, s Snap, name string) error` = `git branch <name> <commit>`. The default name is `wip/restore-<id>`; an existing name is refused. It does not check out.
  - `func RestorePaths(ctx, g, r, s Snap, paths []string) error`. It first takes a fresh snapshot through `Snapshotter.Snapshot` (so the current state can itself be restored), then runs `git restore --source=<commit> --worktree -- <paths...>`. The index is untouched. An empty `paths` is refused.
  - CLI:
    - `cairn wip list [repo] [--json]`: `repo` is a path, default the cwd's repo, or `--all` over the discovered repos.
    - `cairn wip show <snapshot>`.
    - `cairn wip restore <snapshot> [path...] [--branch name] [--worktree] [--yes]`. With no `--worktree`, it restores into a new branch. `--worktree` requires paths, prints the per-path diff stat, then asks for confirmation unless `--yes`.
    - `cairn host wip-snapshot [--run]` (hidden; `--run` from the timer; without `--run` it prints which repos would be snapshotted and why the others are skipped).
  - `const Policy = "wip"`. `func Actions(c config.WIP, self, userUnitDir string, haveRoots bool) []plan.Action`:
    - `cairn-wip.service`: `<self> host wip-snapshot --run`, low priority, `TimeoutStartSec=10min`.
    - `cairn-wip.timer`: `OnCalendar=<Calendar(5min)>`, `Persistent=false`, `AccuracySec=30s`.
    - No actions when `!c.Enable` or there are no roots. Roots = `c.Roots`, else the workspace project roots.
  - `func Checks(c config.WIP, env CheckEnv) []doctor.Check` with `type CheckEnv struct{ State State; Repos []Repo; Refspecs map[string][]string; Events []events.Event; TimerEnabled bool; Now func() time.Time }`:
    - `host.wip.coverage`: evidence `"12 repos, newest snapshot 3 min ago, 1 failing"`. Warn when the timer is not enabled (fix `cairn host apply`), when a repo has failed 3 times in a row (evidence names the repo and the last error), or when the last run is older than 3 × interval. Skip when there are no roots.
    - `host.wip.cap`: capped repos → Warn, fix `git -C <repo> gc --prune=now after reviewing cairn wip list, or raise host.wip.size_cap`.
    - `host.wip.refspec`: remotes that would push or fetch `refs/wip` → Warn naming the remote and the refspec, fix `git -C <repo> config --unset remote.<r>.mirror` or narrow the refspec.
- Consumes: Tasks 2, 10.

- [ ] **Step 1: Write failing tests**
  - `TestListNewestFirstAcrossBranches`.
  - `TestFindRefusesNonWipCommit` (`HEAD`'s sha → `unknown snapshot`).
  - `TestRestoreBranchDoesNotCheckout` (`HEAD` and the working tree checksums unchanged, the new branch points at the snapshot).
  - `TestRestorePathsTakesSnapshotFirstKeepsIndex` (the restored file matches the snapshot, `.git/index` unchanged, and a new snapshot of the pre-restore state exists).
  - `TestRestoreWorktreeNeedsPathsAndConfirm` (CLI: no paths → error; no tty without `--yes` → refused, nothing changed).
  - `TestWipUnits` (exact bodies; none when `enable = false` or no roots).
  - `TestWipDoctorRows` (coverage, three failures, stale run, cap, refspec).
  - `TestWipSnapshotDryRunWritesNothing` (no `refs/wip` after `cairn host wip-snapshot` without `--run`).
- [ ] **Step 2: Run** `go test ./internal/host/wip/ ./internal/cli/ -run 'Wip|WIP|List|Find|Restore'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/host/wip/ ./internal/cli/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: cairn wip list/show/restore, WIP timer and doctor rows`

---

### Task 12: Plan/doctor integration, uninstall round-trip, guide and status

**Files:**
- Modify: `internal/cli/host.go` (`resolveHost` passes the workspace project roots, tools and `paccacheInstalled`; `hostPlanJSON` groups actions by policy), `internal/host/e2e_test.go`, `internal/cli/doctor.go` (order: policy, sleep, gpu, disk, backup, wip), `docs/program.md` (row `host` disk hygiene, backups, WIP → `built`)
- Create: `docs/guide/host.md` (disk, backup, WIP sections: config keys with defaults, `cairn host plan`, `backup init`, `wip restore` examples, what is never deleted)
- Test: `internal/host/e2e_test.go`, `internal/cli/host_test.go`

**Interfaces:**
- Consumes: every earlier task. Produces no new API.
- `cairn host plan` renders the new actions under their policy names (`disk`, `backup`, `wip`) in both groups, and adds the Task 2 notes (journald restart, apt/dnf manual, pacman-contrib).
- `cairn doctor host` exit code stays `doctor.ExitCode` (2 on any Crit).

- [ ] **Step 1: Write failing tests**
  - `TestApplyUninstallRoundTripHygiene` (Review Focus 5). In the existing e2e harness (fake root `fsx.Root`, fake `systemctl` recording `is-enabled paccache.timer` = `disabled`), using the §10 example config with two backup targets and wip roots, it checks:
    - `apply`: every disk, backup and WIP file exists, and `paccache.timer` is enabled.
    - `plan`: no pending actions.
    - `uninstall`: every new file is gone, `systemctl disable paccache.timer` was issued (previous state `disabled`), and `refs/wip/*` in a test repo, the restic fake repo dir and the state files are untouched.
    - `plan` after uninstall: the disk/backup/wip actions are pending again.
  - `TestApplyKeepsPaccacheEnabledIfAlreadyEnabled` (previous `enabled` → uninstall does not disable).
  - `TestPlanJSONGroupsHygienePolicies`.
  - `TestDoctorHostRowOrder`.
  - `TestRootSideNeverSeesBackupURLs`: run `ApplyRootSide` with the request, then read `/var/lib/cairn/host/config.json` in the fake root; it contains no `sftp:`.
- [ ] **Step 2: Run** `go test ./internal/host/ ./internal/cli/ -run 'RoundTrip|Paccache|PlanJSON|RowOrder|RootSide'`. Expected: FAIL.
- [ ] **Step 3: Implement** the wiring, guide and status row.
- [ ] **Step 4: Run** `go vet ./... && go test -race ./...`. Expected: PASS, with no test touching paths outside `t.TempDir()` (the existing fsx seam guard test still passes).
- [ ] **Step 5: Commit** `feat: wire disk, backup and WIP into host plan, doctor and uninstall`

---

## Self-review

- **Spec coverage:**
  - §2 goal 2 is covered by T2–T5, goal 3 by T6–T9, goal 4 by T10–T11, goal 5 by T5/T9/T11/T12.
  - §3 anti-goals: volumes never pruned (T3 test), only declared paths (T3), plan first (all jobs), uninstall removes everything (T12).
  - §4.1 classes: drop-ins (journald, coredump, paccache, units), enabling existing units (`paccache.timer`, previous state recorded), no masking copies and no repairs needed.
  - §6, each table row:
    - journal and coredump: T2.
    - package cache: T2 (pacman), apt/dnf as notes (builder's call).
    - build cache, dangling images, opt-in unused images: T3.
    - volumes: T5, report only.
    - user caches: T1/T3.
    - tmp: T2 tmpfiles.
    - trash: T3, opt-in.
    - transcripts: never.
    - watch and growth: T4.
  - §7: kinds T6/T7. Default set and excludes T6. Credentials T6. Schedule, retention and battery T7/T9. Password and keyring T6/T7/T8. Offline targets and max_age T7/T9. Mount trigger T9. Verification T8. Targets T6. `cairn init` hint T8.
  - §8: steps 1–5 T10, restore T11, locking and performance T10/T11.
  - §9 rows: disk T5, cleanup T5, backup T9, WIP T11. Sleep rows unchanged.
  - §10: T1. §11: the profile example needs no change for D/B/W (no machine-specific defaults). §12 steps 6–9: automated counterparts in T3/T4, T8, T10/T11 and T12; the manual steps on a test machine stay with the owner.
  - §13: per-target `snapshot` (restic) or `mirror` (rsync), local or remote, in T1/T6.
- **Builder's calls** (gaps the spec leaves):
  1. Config lives under `[host.disk]`, `[host.backup]`, `[host.wip]` in cairn's layered config, like `[host.sleep]` today, not in the separate `host.toml` the §10 example sketches.
  2. Array-of-tables entries (`[[host.backup.target]]`, `[[host.disk.cache]]`) get their defaults in `Normalized`, because the flat loader treats arrays as leaves.
  3. `NewRootRequest` strips `Backup` and `WIP`: root only ever needs disk limits, and backup URLs and roots stay out of `/var/lib/cairn/host/config.json`.
  4. Package cache: pacman only in v1 (drop-in on `paccache.service` running `paccache -rk2` and `-ruk0`, plus enabling `paccache.timer`), and only when pacman-contrib is installed. The timer replaces the pacman hook from §6. apt and dnf are report-only notes, since §4.3 says they are untested in v1.
  5. No new root command. Journald limits take effect at the next journald restart, and `plan` prints that note.
  6. User caches are trimmed oldest-mtime first down to 90% of the cap, inside the declared path only. Generic `~/.cache/*` is report-only, because apps keep state there. Known cache list and caps: go-build 10G, pip 2G, npm 2G, yarn 2G, pnpm 5G, cargo registry 2G.
  7. Tmp cleanup uses a user `user-tmpfiles.d/cairn.conf` plus systemd's own `systemd-tmpfiles-clean.timer`. cairn does not enable that non-cairn unit; doctor gives the command.
  8. Docker is preferred over podman when both work. Podman's build cache is pruned with `podman system prune --filter until=` without `--volumes`.
  9. Watch interval 15 min. Growth is sampled once a day with an in-process same-device walker (200k entries, 30 s), not `du`. Notifications go out only on a rise in level.
  10. Backup tool: restic for `snapshot` and rsync for `mirror`, both detected at runtime. A missing tool is a doctor Crit with the package to install, and the job records it as skipped. No fallback from one tool to the other, since that would change the owner's chosen kind (§13).
  11. Password: keyring through `secret-tool` (`RESTIC_PASSWORD_COMMAND`). The lock state is checked with `gdbus` first so a timer never pops a prompt. Headless mode uses `RESTIC_PASSWORD_FILE` (0600). Passwords in URLs are refused.
  12. Schedules: calendar timers with `Persistent=true` and `OnStartupSec=5min`, plus a `.path` unit with `PathExists=` for removable `path:` targets. Monotonic timers stop during suspend, so they are not used.
  13. Forget runs after each backup. Prune runs only in the weekly check job. The sample restore uses 20 files ≤ 64 MiB, unchanged since the snapshot.
  14. Mirror layout keeps paths relative to home (`rsync --relative`). Mirror verification is an rsync `--checksum --dry-run` on a sample.
  15. Empty `roots` for backup and WIP mean the workspace project roots. Backup also adds the §7 default set.
  16. WIP change detection uses the porcelain v2 output plus each listed path's size and mtime, then the tree hash. Without that, a second edit to an already modified file would look unchanged.
  17. WIP builds its tree from `read-tree HEAD` plus `update-index --stdin` on a temporary index, not `git add -A`, so the 20 MB cap is applied before any blob is written.
  18. WIP worktree id: `main` for the main checkout, else 12 hex digits of SHA-256 of the worktree path. Commits use a fixed `cairn wip` identity, so there is no signing and no user hooks.
  19. Restore defaults to a new branch. `--worktree` needs explicit paths and a confirmation, takes a fresh snapshot first, and never touches the index.
  20. cairn never runs `git gc`. The cap warning tells the user how to run it.
  21. Job commands are dry-run unless `--run` (the timers pass it), so a person typing the command always sees the plan first.
- **Deferred on purpose:** apt/dnf cache timers (untested platforms), the restic `rclone:`/`s3:` credential setup (the user's environment), the GUI and status bar (UI spec), and generic `~/.cache` trimming.
