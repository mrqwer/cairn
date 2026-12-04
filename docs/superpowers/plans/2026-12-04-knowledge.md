# Knowledge K1–K4 (notes anchored to code, tasks and conversations) — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Plain Markdown notes in a folder the user owns (an existing vault included) become searchable by words, project, tag, type, anchored path and staleness from `cairn knowledge` (alias `kb`) and from agents over a read-only MCP server; a finished task becomes a gate-checked, code-anchored note with `cairn task record`; every cairn write is atomic, confined, compare-and-swapped and undoable; a note is flagged when the code it is anchored to changed materially.

**Architecture:** A new package `internal/knowledge` reads notes through new confined `fsx` primitives (`openat2` with `RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS`, component-walk fallback), parses a hand-written YAML-subset frontmatter, and keeps a rebuildable, redacted index cache under `<Cache>/knowledge/<rootkey>/`. Writes are computed as an `Edit` (before/after bytes) by `Store.Prepare` and committed by `Store.Apply` under one flock with compare-and-swap and one `history` event. Staleness compares git object ids of anchored targets at HEAD of the project's main checkout with the stored baseline, using read-only `git` (argv, timeout, `GIT_OPTIONAL_LOCKS=0`), cached in `anchors.json`. The MCP server is a small in-tree newline-delimited JSON-RPC 2.0 loop over the same `Store`.

**Tech Stack:** Go (module `github.com/mrqwer/cairn`, no new dependencies), `golang.org/x/sys/unix` (`Openat2`, `Renameat`, `Linkat`, `Unlinkat`, `Flock`), `cobra`, existing `internal/{fsx,xdg,config,history,execx,ui,doctor,workspace}`, `internal/agents/{task,conv,index}`; tests use `t.TempDir()`, real temp git repos (skipped when `git` is absent), golden JSON-RPC transcripts.

**Spec:** `docs/specs/knowledge.md` (all sections; milestones K1–K4 of §15 delivered together as this plan). Principles: `docs/principles.md`. UX reference: Knowledge view of `docs/ui-prototype.html`.

## Global Constraints

- No new dependencies: `go.mod` keeps exactly `go-toml/v2`, `cobra`, `x/sys` as direct requirements (no YAML, no MCP SDK, no glob library).
- Tests never touch the real HOME or XDG dirs: every test that resolves `xdg.Dirs` sets `HOME`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` to `t.TempDir()` paths with `t.Setenv` (reuse `agentsTestEnv`/`testDirs` in `internal/cli`). Git test repos set `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1` and a fixed author.
- Never touch the default tmux server. Knowledge tests need no tmux; any test that does uses an isolated `-L cairn-test-<pid>-<n>` socket killed in `t.Cleanup`.
- Commit messages describe the change only, plain text: no `Co-Authored-By`, no "Generated with" line, no other attribution trailer. Do not push.
- Public repo: no author-specific names or paths in code, docs, fixtures or tests (`/home/u/...`, projects `demo`, `api`).
- Nothing but notes is written inside the knowledge root (no `.cairn/`, no lock, no cache). Index cache `<Cache>/knowledge/<rootkey>/` (dir 0700, files 0600); `<rootkey>` = first 16 hex of sha256 of the resolved root; write lock `<State>/knowledge/lock`; edit copies `<State>/knowledge/edit/` (0700/0600); history `<State>/history.jsonl`.
- Every open below the root goes through `fsx` `...Beneath` functions; symlinks inside the root are never followed, read or written through. Note refs and `--path` reject absolute paths, `..` and control characters before any I/O.
- Sizes (spec §12): 1 MiB per note read, 16 KiB / 400 lines frontmatter, 256 KiB per cairn write, 50 000 notes, depth 32, 1 MiB MCP request line, `knowledge_get` body 1024–65536 bytes (default 16384).
- Indexed text, snippets, `--json` bodies and every MCP result pass `index.Redact` (same `index.RedactorVersion`; an entry under an older version is redacted again). The cache stores redacted text only.
- Every note-derived string printed by the CLI passes `ui.SafeText` / `ui.SafeLine`.
- Git: read-only commands only, argv form, `--` before paths, `--no-pager`, env `GIT_OPTIONAL_LOCKS=0 GIT_TERMINAL_PROMPT=0`, 10 s timeout per call; never writes to a repo.
- History kinds are `knowledge.<verb>` (`add, edit, archive, unarchive, rm, adopt, record, confirm`); exactly one event per cairn write.
- JSON is snake_case with the fields of spec §11 (`id` null for foreign notes, `ref` always present).
- Readers never block on the write lock: a busy lock means the last complete manifest is used and the output says so.

## Review Focus

1. **Foreign frontmatter survives a cairn write byte for byte** (nested maps, `|` blocks, duplicate keys, `tags: a`, BOM, CRLF, a lone `\r`, no closing `---`, `+++` TOML treated as body) — Task 6: `FuzzSetKeysPreservesForeignBytes`, `TestSetKeysForeignTable`.
2. **Obsidian/Syncthing writes the file between our read and our write, or the editor is interrupted** → nothing is written, the message says "changed since read; run again", the edit copy path is printed — Task 6: `TestApplyRefusesChangedSinceRead`; Task 7: `TestEditInterruptedLeavesNoteAndPrintsCopy`.
3. **History rewritten or baseline gone:** rebase and squash keep an unchanged file `fresh`; `gc --prune` of the baseline object gives `unknown`; a file turned into a directory is `changed`; a submodule path is refused as an anchor — Task 9: `TestStaleRebaseSquashFresh`, `TestStaleBaselineGCUnknown`, `TestStaleFileBecameDirectory`; Task 5: `TestBaselineRefusesSubmodule`.
4. **A secret inside a note never reaches the cache, a snippet, `--json` or an agent** — Task 3: `TestCacheHoldsRedactedTextOnly`; Task 11: `TestMCPGetAndSearchRedacted`.
5. **A hostile vault never crashes or escapes:** symlinked file and directory inside the root, `..` and absolute refs, a 1 MiB + 1 note, NUL/binary `.md`, depth 33, `.sync-conflict-*` files → skipped and reported (or indexed as notes, for sync conflicts), never followed — Task 1: `TestBeneathRefusesSymlinkComponents`; Task 3: `TestWalkSkipsAndReports`.

---

## File Structure

```
internal/fsx/beneath.go                         confined open/read/write/create/remove/readdir (openat2 + fallback)
internal/knowledge/frontmatter.go               YAML-subset reader + surgical SetKeys writer
internal/knowledge/anchor.go                    anchor grammar (§7.1)
internal/knowledge/note.go                      Note/Summary/Hit/AnchorState, ParseNote, refs, types, legacy records
internal/knowledge/root.go                      ResolveRoot, CheckRoot, RootKey, HistoryRoots, ProjectOfDir
internal/knowledge/{ignore,scan,cache,store}.go walk with limits and ignores, redacted cache, Store.Refresh
internal/knowledge/query.go                     Find, List, Get, Raw, snippets
internal/knowledge/{git,baseline}.go            read-only git runner, anchor resolution and baselines
internal/knowledge/{write,lock}.go              Change/Edit, Prepare, Apply, write lock, CAS
internal/knowledge/record.go                    PrepareRecord, RecordBaseline
internal/knowledge/{stale,anchorcache}.go       states, thresholds, anchors.json
internal/knowledge/mcp/server.go                MCP stdio server + four tools
internal/cli/{knowledge,knowledge_write,knowledge_mcp}.go   commands, doctor section
docs/guide/knowledge.md                         guide
```

---

### Task 1: Confined filesystem access in `fsx`

**Files:**
- Create: `internal/fsx/beneath.go`
- Modify: `internal/fsx/export_test.go` (export the `openat2`/`renameat` seams)
- Test: `internal/fsx/beneath_test.go`

**Interfaces:**
- Produces:
  - `var fsx.ErrUnsafePath`, `fsx.ErrSymlink` ("symlink, not followed"), `fsx.ErrTooLarge` (all `errors.Is`-matchable).
  - `func fsx.CleanRel(rel string) error` — refuses `""`, absolute, any `..` or `.` segment, empty segment, control characters (< 0x20, 0x7f) → `ErrUnsafePath`.
  - `func (r Root) OpenBeneath(base, rel string, flag int, perm fs.FileMode) (*os.File, error)` — `base` is an absolute, already resolved directory (through `r.Path`); opens `rel` with `unix.Openat2` and `RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS`; on `ENOSYS`/`EPERM`/`E2BIG` falls back to walking components with `O_NOFOLLOW|O_DIRECTORY` from the base fd. `ELOOP`/a symlink component → `ErrSymlink`.
  - `func (r Root) ReadFileBeneath(base, rel string, max int64) ([]byte, fs.FileInfo, error)` — `ErrTooLarge` when the file exceeds `max` (reads at most `max+1`).
  - `func (r Root) ReadDirBeneath(base, rel string) ([]fs.DirEntry, error)` (`rel` `"."` = base; entries not followed).
  - `func (r Root) WriteAtomicBeneath(base, rel string, data []byte, perm fs.FileMode) error` — creates missing parent dirs (0755) with `Mkdirat` per component, temp `.<name>.tmp*` created in the parent dir fd, fsync, `Renameat` within that fd, dir fsync; an existing target keeps its mode (`perm` applies to new files); removes `.*.tmp*` files older than 1 h in that directory first.
  - `func (r Root) CreateExclusiveBeneath(base, rel string, data []byte, perm fs.FileMode) error` — temp + `Linkat` in the dir fd; existing target → `fs.ErrExist`, untouched (same no-fallback rule as `CreateExclusive`).
  - `func (r Root) RemoveBeneath(base, rel string) error` — `Unlinkat`; missing is not an error.
  - Test seams `var openat2 = unix.Openat2`, `var renameat = unix.Renameat`.
- Consumes: `golang.org/x/sys/unix`.

- [ ] **Step 1: Write failing tests** — `TestCleanRel` (table: `a/b.md` ok; `/a`, `../a`, `a/../b`, `a//b`, `./a`, `a\x1b`, `""` refused); `TestBeneathRefusesSymlinkComponents` (Review Focus 5: symlinked file, symlinked dir in the middle, dangling symlink, each through Open/Read/Write/Create/Remove → `ErrSymlink`, target outside untouched); `TestBeneathFallbackSameResults` (force `openat2` to return `ENOSYS`, rerun the symlink table); `TestBaseMayBeSymlinkResolvedByCaller` (base from `filepath.EvalSymlinks` of a symlinked root works); `TestReadFileBeneathTooLarge` (1 MiB + 1 with max 1 MiB → `ErrTooLarge`); `TestWriteAtomicBeneathKeepsMode` (existing 0600 stays 0600, new file 0644); `TestWriteAtomicBeneathCrashLeavesNoPartial` (seam `renameat` fails → target bytes unchanged, temp removed); `TestWriteAtomicBeneathRemovesOldTemps` (`.x.md.tmp123` with mtime −2 h removed, −10 min kept); `TestCreateExclusiveBeneathExisting` (`fs.ErrExist`, bytes unchanged).
- [ ] **Step 2: Run** `go test ./internal/fsx/` — Expected: FAIL (undefined functions).
- [ ] **Step 3: Implement** `internal/fsx/beneath.go`.
- [ ] **Step 4: Run** `go test -race ./internal/fsx/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confined openat2 file access beneath a root in fsx`

---

### Task 2: Frontmatter reader, anchor grammar and note model

**Files:**
- Create: `internal/knowledge/frontmatter.go`, `anchor.go`, `note.go`
- Test: `internal/knowledge/frontmatter_test.go`, `anchor_test.go`, `note_test.go`, `testdata/notes/*.md`

**Interfaces:**
- Produces:
  - `type Value struct{ Scalar string; List []string; IsList bool }`; `type Key struct{ Name string; Value Value; Opaque bool; First, Last int }` (line indexes inside the block).
  - `type Frontmatter struct{ Present, BOM, CRLF bool; Lines []string; Keys []Key; BodyOffset int }`; `func ParseFrontmatter(data []byte) Frontmatter` — starts at byte 0 (after an optional BOM) with `---`, ends at the next `---` line within 16 KiB / 400 lines, else `Present=false`; reads `key: scalar`, `key: [a, b]`, block lists `  - x`, unquotes `'…'`/`"…"`; nested maps, `|`/`>` blocks, anchors → `Opaque` (key ignored by cairn). Duplicate key: the first occurrence wins. `CRLF` = the first line ends in `\r\n`. Never panics.
  - `func (f Frontmatter) Get(name string) (Value, bool)` (non-opaque only).
  - Types `TypeDecision, TypeRunbook, TypeHowTo ("how-to"), TypeRecord, TypeIncident, TypeNote`; unknown values kept as written.
  - `type Anchor struct{ Project, Path string; Start, End int; Symbol, Commit, Object, SHA256 string }`; `func ParseAnchor(s string) (Anchor, error)` (grammar §7.1: `[project:]relpath`, `/abs`, `~/path`, `#L<start>[-<end>]`, fields `sym= at= obj= sha256=` with hex40|hex64 / hex64; refuses spaces, `#`, `..` segments, control characters in the target); `func (a Anchor) String() string` (canonical form, round-trips); `func (a Anchor) Target() string` (`api:internal/db/pool.go` or the path).
  - `type AnchorState struct{ Target string "target"; Lines []int "lines,omitempty"; Symbol string "symbol,omitempty"; Commit, Object string "commit","object"; State string "state"; Why string "why,omitempty" }` (JSON tags as shown).
  - `type Summary struct{ ID *string "id"; Ref string "ref"; Managed bool "managed"; Title, Type, Project string; Tags []string; Task string; Conversations []string; Anchors []AnchorState; Stale bool; StaleWhy string "stale_why"; ArchivedAt *time.Time "archived_at"; Created, Updated time.Time; Parsed []Anchor "-" }`; `type Note struct{ Summary; Body string "body" }`; `type Hit struct{ Summary; Snippet string "snippet" }`.
  - `type FileMeta struct{ Size int64; Mtime, Ctime time.Time; Inode uint64 }`.
  - `func ParseNote(ref string, data []byte, m FileMeta, projects []string) Note` — managed only when `cairn: 1`; defaults of §6 (title = first `# ` heading else file name without `.md`; project = first path segment when it is in `projects`; type `note`; created/updated = mtime; `tags` accepts a single string and `#`-prefixed values, `#` stripped); legacy M2 record (`task` valid ULID + `anchors` + no `cairn`) → managed `record`, anchors as bare paths with state `unknown`; unparsable anchor lines are kept out of `Parsed` and reported as state `unknown` with why `"unreadable anchor"`. Body decoded as UTF-8 (BOM removed, invalid bytes → U+FFFD, CRLF → LF).
  - `func NormRef(ref string) (string, error)` — `fsx.CleanRel`, then adds `.md` when missing; `func ValidNoteID(s string) bool` = `conv.ValidID`.
- Consumes: `fsx.CleanRel` (Task 1), `conv.ValidID`.

- [ ] **Step 1: Write failing tests** — `TestParseFrontmatterTable` (flat keys, inline list, block list, quoted scalars, nested map opaque, `|` block opaque, duplicate key first wins, BOM, CRLF, no closing `---` → none, `+++` → none, 401 lines → none, 16 KiB + 1 → none); `FuzzParseFrontmatter` (never panics, `BodyOffset` within bounds); `TestParseAnchorTable` (every example of §6/§7.1; refusals: space, `#` in path, `..`, control char, bad hex length); `FuzzAnchorRoundTrip` (`ParseAnchor(a.String()) == a` for every accepted input); `TestParseNoteDefaults` (title from heading, from file name; project from first segment only when configured; `tags: db` and `tags: [#db]`); `TestParseNoteForeignIDNotOurs` (`id: 7` without `cairn: 1` → `ID == nil`, not managed); `TestParseNoteLegacyRecord` (M2 fixture → managed, type `record`, anchors `unknown`); `TestParseNoteNonUTF8AndNUL` (no panic, U+FFFD, NUL kept as text); `TestNormRef`.
- [ ] **Step 2: Run** `go test ./internal/knowledge/` — Expected: FAIL.
- [ ] **Step 3: Implement** the three files.
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/` (plus `-fuzz` 30 s each locally) — Expected: PASS.
- [ ] **Step 5: Commit** `feat: knowledge frontmatter reader, anchor grammar and note model`

---

### Task 3: Root resolution, config keys, walk and redacted index cache

**Files:**
- Create: `internal/knowledge/root.go`, `ignore.go`, `scan.go`, `cache.go`, `store.go`
- Modify: `internal/config/types.go`, `defaults.toml`, `validate.go`, `explain.go` (`knowledge.ignore`, `knowledge.stale_lines`); `internal/cli/task.go` (`knowledgeDir`/`checkKnowledgeRoot` replaced by `knowledge.ResolveRoot`/`CheckRoot`); `internal/cli/workspace.go` (`historyStore` roots from `knowledge.HistoryRoots`)
- Test: `internal/knowledge/root_test.go`, `ignore_test.go`, `scan_test.go`, `cache_test.go`, `internal/config/load_test.go`

**Interfaces:**
- Produces:
  - `config.Knowledge{Root string "root"; Ignore []string "ignore"; StaleLines int "stale_lines"}`; defaults `ignore = []`, `stale_lines = 10`; validation: `stale_lines >= 1`, ignore patterns non-empty, not absolute, no `!` (negation unsupported, ruling below); both keys in `config.Keys()`/`Value`.
  - `type Root struct{ Path, Resolved string; Legacy bool; Notice string }`; `func ResolveRoot(d xdg.Dirs, configured string, isDir func(string) bool) (Root, error)` — configured (`~/` expanded) else `<Data>/knowledge`, except: unset + `<State>/records` is a dir + `<Data>/knowledge` is not → `Legacy=true`, `Path=<State>/records`, `Notice` = the exact `mv <State>/records <Data>/knowledge` and `knowledge.root = "<Data>/knowledge"` lines; `Resolved` = `filepath.EvalSymlinks(Path)` when it exists, else `Path`; then `CheckRoot`.
  - `func CheckRoot(d xdg.Dirs, p string) error` — the existing `checkKnowledgeRoot` rules unchanged (moved, its tests moved).
  - `func HistoryRoots(d xdg.Dirs, configured string) []string` — `<Data>/knowledge`, `<State>/records`, and the configured root when it passes `CheckRoot`.
  - `func RootKey(resolved string) string` (16 hex).
  - `type Project struct{ ID, Root string; Worktrees []string }`; `func ProjectOfDir(ps []Project, dir string) (Project, bool)` — longest root or task worktree containing `dir`.
  - `func Match(patterns []string, rel string, dir bool) bool` — gitignore subset: `*`, `?`, `[...]` within a segment, `**` across segments, leading `/` anchors at the root, trailing `/` directories only; a pattern without `/` matches any segment.
  - `type Limits struct{ MaxNotes, MaxDepth int; MaxNoteBytes int64 }`, `var DefaultLimits = Limits{50000, 32, 1 << 20}`; `type Skip struct{ Ref string "ref"; Reason string "reason" }`.
  - `type Store struct{ Root Root; FS fsx.Root; CacheDir, LockPath, EditDir string; Projects []Project; Ignore []string; StaleLines int; Limits Limits; LockWait time.Duration; Now func() time.Time }`; `func NewStore(d xdg.Dirs, cfg config.Knowledge, projects []Project) (Store, error)` (`CacheDir=<Cache>/knowledge/<rootkey>`, `LockPath=<State>/knowledge/lock`, `EditDir=<State>/knowledge/edit`, `LockWait` 30 s).
  - `var ErrBusy` ("busy: another cairn knowledge command is writing; try again").
  - `type Report struct{ Notes, Read, Unchanged int "notes","read","unchanged"; Busy bool "busy"; Skipped []Skip "skipped" }`; `func (s Store) Refresh(ctx context.Context) (Report, error)` — walks via `ReadDirBeneath` without following symlinks, skips dot-dirs, `node_modules`, ignore matches; only `*.md`; re-reads when size, mtime, ctime or inode differ or the entry's redactor version is older; indexed text = title + tags + anchor targets + body, then `index.Redact`; writes `manifest.json` + `text/<xx>/<key>.txt` atomically (0600) under the write lock taken non-blocking — busy → `Busy=true`, last manifest kept; an unparsable manifest is dropped and rebuilt; cache dirs of other roots not refreshed for 30 days removed. Skip reasons: `"symlink, not followed"`, `"larger than 1 MiB"`, `"deeper than 32"`, `"over 50000 notes"`, read errors.
- Consumes: Tasks 1–2, `index.Redact`, `index.RedactorVersion`, `xdg.Dirs.Cache`.

- [ ] **Step 1: Write failing tests** — `TestResolveRootDefaultAndLegacy` (table: unset → `<Data>/knowledge`; unset + records dir only → legacy with notice containing the exact `mv` line; both exist → new default; configured `~/kb`; root that is a symlink → `Resolved` is the target); `TestCheckRootRules` (moved from `internal/cli`, unchanged cases); `TestHistoryRootsIncludesOldAndNew`; `TestMatchTable`; `TestConfigKnowledgeKeys` (defaults, explain, `stale_lines = 0` and `!x` refused); `TestWalkSkipsAndReports` (Review Focus 5: symlinked file and dir → `"symlink, not followed"`; 1 MiB + 1 → skipped; depth 33 → skipped; `.obsidian/`, `.git/`, `node_modules/`, ignore glob skipped; binary `.md` with NULs indexed without error; `note.sync-conflict-20261201.md` indexed as a note); `TestRefreshIncremental` (second run `Unchanged = n`; touched file re-read; inode change re-read); `TestCacheHoldsRedactedTextOnly` (Review Focus 4: note with `ghp_` token and `API_KEY=...` → no cache file contains the secret); `TestRefreshReRedactsOlderVersion` (manifest entry with redactor `"1"` re-read); `TestRefreshBusyUsesLastManifest` (lock held → `Busy`, old results); `TestCorruptManifestRebuilt`; `TestCachePerms0700And0600`; `TestOldRootCachesPruned` (sibling dir mtime −31 days removed, −29 kept); `TestNothingWrittenInsideRoot` (root tree identical after refresh).
- [ ] **Step 2: Run** `go test ./internal/knowledge/ ./internal/config/ ./internal/cli/` — Expected: FAIL.
- [ ] **Step 3: Implement**; switch `loadTaskSettings` and `historyStore` to the new functions (records keep writing to `ResolveRoot(...).Path` until Task 8).
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/ ./internal/config/ ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: knowledge root resolution, walk and redacted index cache`

---

### Task 4: Queries and the read-side CLI (`find`, `ls`, `show`, `reindex`, doctor counts)

**Files:**
- Create: `internal/knowledge/query.go`, `internal/cli/knowledge.go`
- Modify: `internal/cli/root.go` (register `newKnowledgeCmd`), `internal/cli/doctor.go` (scope `knowledge`, `knowledgeChecks`)
- Test: `internal/knowledge/query_test.go`, `internal/cli/knowledge_test.go`

**Interfaces:**
- Produces:
  - `type Filter struct{ Project string; Tags []string; Type, Anchor, Task string; Stale, Archived bool; Limit int }` (Limit default 20, max 200; `Anchor` and `Stale` are honoured from Task 10); `type Query struct{ Words string; Filter Filter }`.
  - `func (s Store) Find(ctx context.Context, q Query) ([]Hit, error)` — `Refresh` first; whitespace-separated terms, all must match, case-insensitive substrings of the redacted text; title matches first, then `Updated` newest first; archived excluded unless `Archived`; all `Tags` must match.
  - `func (s Store) List(ctx context.Context, f Filter) ([]Summary, error)` = Find without words.
  - `func (s Store) Get(ctx context.Context, ref string) (Note, error)` — ref = id (managed) or relative path with or without `.md`; body redacted; `var ErrNotFound`.
  - `func (s Store) Raw(ctx context.Context, ref string) ([]byte, Note, error)` — unredacted bytes for `show` (read through `ReadFileBeneath`).
  - `func Snippet(text string, terms []string) string` — ±80 bytes around the first match cut on rune boundaries, `index.Redact`, `ui.SafeLine`.
  - `func newKnowledgeCmd() *cobra.Command` (`Use: "knowledge"`, `Aliases: ["kb"]`); `type knowledgeEnv struct{ dirs xdg.Dirs; ws *wsState; store knowledge.Store; hist history.Store }`; `func loadKnowledge() (*knowledgeEnv, error)` (projects from `ws.projects` plus task worktrees from `task.Load`).
  - Commands: `find <words> [--project --tag... --type --task --archived --limit --json]`, `ls` (same flags), `show <note> [--json]` (file through `ui.SafeText`, then one line per anchor state; `--json` = `Note` redacted), `reindex` (delete the cache dir, rebuild, print counts). Human line: `<ref>  <type>  <project>  <title>` then the snippet indented; `--json` = `{"hits":[...],"skipped":[...]}`; a busy refresh prints `index busy: results may be out of date` on stderr.
  - `var knowledgeChecks = func(ctx context.Context) ([]doctor.Check, error)` — `knowledge.root` (OK: resolved path; Warn: legacy notice with the `mv` and config lines as Fix; Crit: `CheckRoot` failure), `knowledge.index` (OK: `N notes`; Warn: `N skipped` with the first reasons). `cairn doctor [host|workspace|agents|knowledge]`.
- Consumes: Tasks 2–3.

- [ ] **Step 1: Write failing tests** — `TestFindAllTermsCaseInsensitive`; `TestFindOrderTitleFirstThenUpdated`; `TestFindFilters` (project, two tags both required, type unknown-as-written, task, archived hidden by default); `TestGetByIDPathAndWithoutExt`; `TestGetRejectsTraversal` (`../x`, `/etc/passwd` → error before I/O); `TestSnippetRuneBoundaryAndRedacted`; `TestLimitDefaultAndMax` (0 → 20, 500 → 200); cli: `TestKnowledgeLsJSONShape` (fields of §11, `id` null for foreign, `ref` present); `TestKbAlias`; `TestShowEscapesTerminalSequences` (title with `\x1b]52;` → removed); `TestShowJSONBodyRedacted`; `TestReindexRebuilds`; `TestDoctorKnowledgeLegacyNotice` (Warn, Fix contains `mv`); `TestDoctorKnowledgeSkippedCount`.
- [ ] **Step 2: Run** `go test ./internal/knowledge/ ./internal/cli/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/ ./internal/cli/ && golangci-lint run ./...` — Expected: PASS, lint clean.
- [ ] **Step 5: Commit** `feat: cairn knowledge find, ls, show, reindex and doctor section`

---

### Task 5: Read-only git runner, anchor resolution and baselines

**Files:**
- Create: `internal/knowledge/git.go`, `baseline.go`, `gitrepo_test.go` (test helper)
- Modify: `internal/knowledge/store.go` (`Git` field)
- Test: `internal/knowledge/baseline_test.go`

**Interfaces:**
- Produces:
  - `type Git struct{ Timeout time.Duration }` (0 = 10 s); `func (g Git) Run(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error)` — `git --no-pager -C <dir> <args>` via `execx.OSRunner{Env: os.Environ()+GIT_OPTIONAL_LOCKS=0,GIT_TERMINAL_PROMPT=0, Stdin}` with its own timeout. `Store.Git Git` added.
  - `type Resolved struct{ Anchor Anchor; Repo, RepoRel, Abs string; InGit bool }`; `func (s Store) Resolve(ctx context.Context, a Anchor, noteProject string) (Resolved, error)` — `project:` or the note's project → the project root's `rev-parse --show-toplevel` (primary repo, R6), `RepoRel` = path; `/abs` and `~/` → the containing repo if any, else `InGit=false`; unknown project → error.
  - `func (s Store) Baseline(ctx context.Context, as []Anchor, noteProject, commit string) (done []Anchor, missing []string, err error)` — `commit ""` = `HEAD`; per repo one `rev-parse <commit>` and one `cat-file --batch-check` with `<commit>:<path>` lines; sets `Commit`, `Object`; type `commit` (submodule) → refused (in `missing` with reason); absent at commit → in `missing`; outside git: file → `SHA256` of the file read through `s.FS.ReadFile` (it is outside the knowledge root, so no `...Beneath`), directory → refused.
  - Test helper `newTestRepo(t) *testRepo` with `write(rel, content)`, `commit(msg) string`, `rm(rel)`, `mv(a, b)`, `git(args...) string` (isolated git env per Global Constraints).
- Consumes: Tasks 2–3, `execx.OSRunner`.

- [ ] **Step 1: Write failing tests** — `TestBaselineFileAndDir` (blob and tree ids equal `git rev-parse HEAD:<p>`); `TestBaselineOneBatchCheckPerRepo` (count calls through a counting wrapper); `TestBaselineMissingTargetNamed`; `TestBaselineAtGivenCommit`; `TestBaselineRefusesSubmodule` (Review Focus 3); `TestBaselineOutsideGitSHA256File`; `TestBaselineOutsideGitDirRefused`; `TestBaselineRepoWithNoCommits` (error names the repo, no panic); `TestResolveProjectPrefixAndNoteProject`; `TestGitEnvReadOnly` (`GIT_OPTIONAL_LOCKS=0` in env; `.git/index` mtime unchanged).
- [ ] **Step 2: Run** `go test ./internal/knowledge/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/` — Expected: PASS (git-dependent tests skip without `git`).
- [ ] **Step 5: Commit** `feat: knowledge anchor resolution and git baselines`

---

### Task 6: Write core — surgical writer, lock, CAS, Prepare/Apply, confined undo

**Files:**
- Create: `internal/knowledge/write.go`, `lock.go`
- Modify: `internal/knowledge/frontmatter.go` (`SetKeys`), `internal/history/history.go` (`Confined` roots)
- Test: `internal/knowledge/write_test.go`, `frontmatter_write_test.go`, `internal/history/history_test.go`

**Interfaces:**
- Produces:
  - `type KV struct{ Name string; Value Value }`; `func SetKeys(data []byte, set []KV, del []string) ([]byte, error)` — replaces only the lines of the named keys (first occurrence; a block list's item lines included), appends missing keys in `set` order before the closing `---`, removes `del` keys; creates a frontmatter block at the start (after the BOM) when absent; keeps BOM, line ending (CRLF when the first line uses it), foreign keys, comments, order and body identical. Scalars needing quotes are double-quoted.
  - Verbs `VerbAdd, VerbEdit, VerbArchive, VerbUnarchive, VerbRm, VerbAdopt, VerbRecord, VerbConfirm` (strings `add` … `confirm`).
  - `type Change struct{ Verb, Ref string; Title, Type, Project, Task, Path, Body string; Tags, Conversations []string; Anchors []Anchor; Targets []string; Edited []byte }`.
  - `type Edit struct{ Verb, Ref, Summary string; Before, After []byte; BeforeExists, AfterExists bool; Messages []string }`.
  - `func (s Store) Prepare(ctx context.Context, c Change) (Edit, error)` — this task: `add` (new managed note: `cairn: 1`, `id` = `conv.NewID`, given keys, anchors through `Baseline` with `missing` added to `Messages`; path `--path` or `<project or "notes">/<task.Slug(title)>.md` with `-2`, `-3`… on collision), `edit` (`Edited` bytes; a managed note must keep `cairn: 1`, the same `id` and parseable anchors, `updated` set on managed notes only), `archive`/`unarchive` (managed only, sets/clears `archived: <RFC3339>`; foreign → `ErrForeign` "not managed by cairn; run cairn knowledge adopt <note> first"), `rm` (After absent; foreign allowed), `adopt` (adds `cairn: 1`, `id`, given keys; refused when `id` exists or `anchors` cannot be parsed as ours). `record` and `confirm` return "not implemented" until Tasks 8 and 10.
  - `func (s Store) Apply(ctx context.Context, e Edit, h history.Store) (history.Event, error)` — size > `MaxWrite` (256 KiB) → `ErrTooLarge`; flock `LockPath` waiting ≤ `LockWait` else `ErrBusy`; re-read the target through `ReadFileBeneath` and compare with `Before`/`BeforeExists` → `ErrChanged` ("changed since read; run again"), nothing written; write: new file → `CreateExclusiveBeneath` (0644), existing → `WriteAtomicBeneath` (mode kept), removal → `RemoveBeneath`; append one event kind `knowledge.<verb>` with the absolute path; release.
  - `history.Store.Confined []string` — `current`/`put` for paths below a confined root use `ReadFileBeneath`/`WriteAtomicBeneath`/`RemoveBeneath` relative to it, so `cairn undo` never follows a symlink inside the knowledge root; `historyStore` sets it from `knowledge.HistoryRoots`.
- Consumes: Tasks 1–3, 5, `history.Store`, `conv.NewID`, `task.Slug`.

- [ ] **Step 1: Write failing tests** — `TestSetKeysForeignTable` (Review Focus 1: nested map, `|` block, duplicate key, `tags: a`, comments, BOM, CRLF, lone `\r` in body, no frontmatter → created, no closing `---` → treated as none and a block is prepended); `FuzzSetKeysPreservesForeignBytes` (Review Focus 1: for any input and any cairn-key set, bytes outside cairn key lines are identical and `ParseFrontmatter(out).Get(k)` returns the set value); `TestPrepareAddPathCollision` (`-2`, `-3`); `TestPrepareAddUnknownAnchorNamedNotAnchored`; `TestPrepareEditManagedMustKeepID` (changed id, removed `cairn: 1`, broken anchor → refused); `TestPrepareArchiveForeignRefusedHintsAdopt`; `TestPrepareAdoptRefusesExistingID`; `TestApplyRefusesChangedSinceRead` (Review Focus 2: file rewritten after `Prepare` → `ErrChanged`, bytes are the outside writer's, no history event); `TestApplyExclusiveCreateNeverOverwrites`; `TestApplyBusyAfterWait` (lock held by a child process, `LockWait` 200 ms → `ErrBusy`); `TestApplyTooLarge`; `TestApplyOneHistoryEventAndUndo` (undo restores before bytes; rm undone recreates the file); history: `TestUndoConfinedRefusesSymlink` (note replaced by a symlink after the event → undo fails, symlink target untouched).
- [ ] **Step 2: Run** `go test ./internal/knowledge/ ./internal/history/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/ ./internal/history/ ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: knowledge writes with surgical frontmatter, lock, compare-and-swap and history`

---

### Task 7: Write-side CLI (`add`, `edit`, `archive`, `unarchive`, `rm`, `adopt`)

**Files:**
- Create: `internal/cli/knowledge_write.go`
- Test: `internal/cli/knowledge_write_test.go`

**Interfaces:**
- Produces:
  - `knowledge add "<title>" [--type T] [--project P] [--tag t]... [--anchor A]... [--task T] [--conversation C]... [--path rel] [--text-file F|-]` — without `--text-file` opens `runEditor` on a template copy in `EditDir`; empty body after the editor aborts ("empty note: nothing saved"); project default `knowledge.ProjectOfDir(cwd)`; prints gate checks (`task.Gate`) as advice for every type, enforced (refused) only for `--type record`; prints `Edit.Messages`.
  - `knowledge edit <note>` — copy to `<EditDir>/<id or sanitized ref>.md` (0600), `runEditor`, on success `Prepare(edit)` + `Apply`; editor failure, interrupt or refusal → note untouched, copy kept, path printed (`your edit is kept at <path>`).
  - `knowledge archive|unarchive <note>`, `knowledge rm <note> [--yes]` (prompt via `ask`; non-interactive without `--yes` refused), `knowledge adopt <note> [--anchor A]... [--project P]`.
  - Each prints `saved: <ref>` / `removed: <ref> (cairn undo restores it)` and nothing else from the note unescaped.
- Consumes: Task 6 (`Prepare`, `Apply`, verbs), Task 4 (`loadKnowledge`), `runEditor`, `editorArgv`, `ask`, `task.Gate`, `readLimited`.

- [ ] **Step 1: Write failing tests** — `TestAddFromTextFileCreatesManaged` (frontmatter has `cairn: 1`, ULID id, anchors with `at`/`obj` against a temp repo project); `TestAddEditorEmptyAborts`; `TestAddProjectFromCwd` (cwd inside a task worktree → that task's project); `TestAddRecordTypeGateEnforced`; `TestAddGateAdviceNotEnforced` (200-word runbook saved, failing check printed); `TestEditInterruptedLeavesNoteAndPrintsCopy` (Review Focus 2: editor returns an error → note bytes unchanged, copy path printed and file present); `TestEditForeignKeepsEditorBytes`; `TestArchiveHidesFromLs`; `TestRmNeedsYesOnPipe`; `TestRmUndoRestores` (`cairn undo` recreates the note byte-identical); `TestAdoptAddsKeysKeepsForeign`; `TestAddPathTraversalRefused` (`--path ../x.md`).
- [ ] **Step 2: Run** `go test ./internal/cli/ -run Knowledge` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: cairn knowledge add, edit, archive, unarchive, rm and adopt`

---

### Task 8: Task records as managed notes (`PrepareRecord`, `finish_commit`)

**Files:**
- Create: `internal/knowledge/record.go`
- Modify: `internal/agents/task/types.go` (`FinishCommit`), `internal/agents/task/finish.go` (`FinishCommit` helper), `internal/cli/task_finish.go` (set it), `internal/cli/task_record.go` (`saveRecord` through knowledge), `internal/agents/task/record.go` (remove `RecordPath`, `PrepareRecord`, `WriteRecord`, `recordTask`; keep `Draft`, `Anchors`)
- Test: `internal/knowledge/record_test.go`, `internal/agents/task/finish_test.go`, `internal/cli/task_record_test.go`

**Interfaces:**
- Produces:
  - `task.Task.FinishCommit string "toml:\"finish_commit,omitempty\""`; `func task.FinishCommit(g Git, t Task, mode string) (string, error)` — `merge`: the commit `refs/heads/<base>` points at after the merge; `pr`: the pushed branch tip. `finishTask` stores it in the same `task.finish` history event as the status.
  - `func knowledge.RecordBaseline(g task.Git, t task.Task) (commit, source string)` — `t.FinishCommit` (`"finish commit"`), else the branch tip if the branch exists (`"branch tip"`), else HEAD of the base branch (`"base HEAD"`).
  - `func knowledge.PrepareRecord(ctx context.Context, s Store, t task.Task, convIDs []string, text, commit string, extra ...string) (Edit, error)` — gate must pass (`task.Gate(text, extra...)`); path `<project>/<slug>.md`; an existing file there is replaced only when its `task:` is `t.ID` (managed or legacy), else refused as today; managed note: `cairn: 1`, `id` (kept when redoing), `title` = task title, `type: record`, `project`, `task`, `conversations`, `anchors` = `task.Anchors(text, branch)` with `Baseline(..., commit)`; anchors absent at the commit listed in `Messages`; `Verb = VerbRecord`.
  - `saveRecord` prints the gate checks (unchanged), `baseline: <short> (<source>)`, `Messages`, and applies with kind `knowledge.record`.
- Consumes: Tasks 5–6, `task.Gate`, `task.Anchors`, `conv.Store.List(conv.Filter{Task: t.ID, Archived: true})`.

- [ ] **Step 1: Write failing tests** — `TestPrepareRecordManagedFrontmatter` (keys and anchors with `at` = finish commit); `TestPrepareRecordRedoKeepsID`; `TestPrepareRecordReplacesLegacySameTask`; `TestPrepareRecordRefusesOtherNote` (user note at the path → refused, untouched); `TestPrepareRecordGateFails`; `TestRecordBaselineFallbacks` (table: finish_commit; branch tip; base HEAD — source strings exact); task: `TestFinishMergeSetsFinishCommit`, `TestFinishPRSetsPushedHead`; cli: update `TestRecordTextFileWritesAndUndoes` (kind `knowledge.record`), `TestRecordDoesNotOverwriteUsersNote`, `TestRecordUndoWithConfiguredKnowledgeRoot`, new `TestRecordPrintsBaselineSource`.
- [ ] **Step 2: Run** `go test ./internal/knowledge/ ./internal/agents/task/ ./internal/cli/` — Expected: FAIL.
- [ ] **Step 3: Implement**; move the record-path traversal tests from `task/record_test.go` to `knowledge/record_test.go`.
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/ ./internal/agents/... ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: task records written as managed knowledge notes with finish_commit baselines`

---

### Task 9: Staleness engine and `anchors.json` cache

**Files:**
- Create: `internal/knowledge/stale.go`, `anchorcache.go`
- Test: `internal/knowledge/stale_test.go`

**Interfaces:**
- Produces:
  - States `StateFresh, StateTouched, StatePending, StateChanged, StateMoved, StateDeleted, StateUnknown`; `func IsStale(state string) bool` (`changed|moved|deleted|unknown`).
  - `func (s Store) Evaluate(ctx context.Context, sums []Summary) ([]Summary, error)` — skips archived; per repo one `rev-parse HEAD` of the project's main checkout and one batch-check; for differing objects: `git diff -w -U0 <obj> <cur>` (file: `changed` when added+deleted ≥ `min(StaleLines, ceil(oldLines/4))`; `#L` range: any hunk touching the old range; `sym=`: symbol text absent from the current file; directory: sum of `--numstat` of the tree diff; type changed blob→tree: `changed`, why `"now a directory"`); below threshold or whitespace-only → `touched`; `at` not ancestor of HEAD (`merge-base --is-ancestor`) but contained in a local branch (`branch --contains`) → `pending`; gone at HEAD: rename in `diff -M --name-status <at> HEAD` → `moved` (why `"moved to <path>"`), else `deleted`; no baseline, repo missing, not a repo, object missing (`cat-file -e` fails) → `unknown`; outside git: `sha256` differs → `changed`. `why` formats exactly: `"<n> lines changed in L<a>-<b> across <k> commits since <at7>"` (file without range: `"<n> lines changed across <k> commits since <at7>"`; `across …` omitted when `at` is unavailable), `"symbol <S> not found"`. Sets `Summary.Stale`, `StaleWhy` (`"<target>: <why>"` of the first stale anchor).
  - `anchors.json` in `CacheDir`: key (repo, HEAD, target, obj, range, sym, stale_lines) → (state, why); written atomically under the write lock when free, ignored when unparsable; an unchanged HEAD costs one `rev-parse` per repo.
- Consumes: Tasks 3, 5 (`Resolve`, `Git`, `newTestRepo`).

- [ ] **Step 1: Write failing tests** (real temp repos) — `TestStaleUnchangedFresh`; `TestStaleWhitespaceOnlyTouched`; `TestStaleBelowAndAboveThreshold` (stale_lines 10, small file uses ⌈old/4⌉); `TestStaleRangeOverlapAndMiss`; `TestStaleSymbolRemoved`; `TestStaleRenameMoved`; `TestStaleDeleted`; `TestStaleRebaseSquashFresh` (Review Focus 3: rebase onto a new base and squash-merge leave the file's blob equal → `fresh`); `TestStaleBaselineGCUnknown` (Review Focus 3: baseline commit/objects unreachable + `gc --prune=now` → `unknown`); `TestStaleFileBecameDirectory` (Review Focus 3); `TestStalePendingOnBranch` (record against a PR branch commit not yet on main → `pending`); `TestStaleDirectoryAnchorNumstat`; `TestStaleOutsideGitSHA256`; `TestStaleRepoDeletedUnknown`; `TestStaleDetachedHeadAndShallow` (no error); `TestStaleWhyFormat` (exact strings); `TestAnchorCacheSkipsGit` (second `Evaluate` with unchanged HEAD runs exactly one `rev-parse` per repo, via a counting `Git` wrapper); `TestArchivedNotEvaluated`.
- [ ] **Step 2: Run** `go test ./internal/knowledge/ -run Stale` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: knowledge anchor staleness against git with cached results`

---

### Task 10: `status`, `confirm`, `--stale`/`--anchor` filters, doctor staleness

**Files:**
- Modify: `internal/knowledge/query.go` (filters, `Status`), `internal/knowledge/write.go` (`confirm`), `internal/cli/knowledge.go`, `internal/cli/knowledge_write.go`
- Test: `internal/knowledge/query_test.go`, `write_test.go`, `internal/cli/knowledge_test.go`

**Interfaces:**
- Produces:
  - `Filter.Stale` (only notes with a stale anchor; runs `Evaluate`), `Filter.Anchor` (anchor target equals the path or is a directory containing it; path repo-relative, `project:path` or absolute).
  - `func (s Store) Status(ctx context.Context, f Filter) ([]Summary, error)` — evaluated, non-archived, stale first; `Find`/`List`/`Get` also return anchor states (from the cache when HEAD is unchanged).
  - `Prepare(Change{Verb: VerbConfirm, Ref, Targets})` — managed only; default targets = all stale anchors; re-baselines to HEAD; `moved` takes the new path; `deleted` removed and listed in `Messages`; sets `confirmed: <RFC3339>` and `updated:`; one event `knowledge.confirm`.
  - CLI: `knowledge status [--project --json]` — prints `notes N · stale S · unknown U · skipped K`, then one line per stale anchor `<ref>  <target>  <state>  <why>` and `  fix: cairn knowledge confirm <ref>` (or `cairn knowledge edit <ref>`); exit 0. `knowledge confirm <note> [--anchor <target>]...`. `--stale`, `--anchor` on `find` and `ls`.
  - Doctor: `knowledge.stale` check — OK `0 stale`; Warn `S stale, U unknown` with Fix `cairn knowledge status`.
- Consumes: Tasks 4, 6, 9.

- [ ] **Step 1: Write failing tests** — `TestFilterAnchorDirectoryContains`; `TestFilterStale`; `TestStatusOrderAndCounts`; `TestConfirmRebasesAndClears` (changed → fresh after confirm, `confirmed` set); `TestConfirmMovedTakesNewPath`; `TestConfirmDeletedRemovedAndListed`; `TestConfirmForeignRefused`; `TestConfirmUndo` (undo restores the old anchors byte-identical); cli: `TestKnowledgeStatusExitZeroWithStale`; `TestKnowledgeStatusJSON`; `TestDoctorKnowledgeStaleWarn`.
- [ ] **Step 2: Run** `go test ./internal/knowledge/ ./internal/cli/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/ ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: cairn knowledge status and confirm with stale and anchor filters`

---

### Task 11: MCP server (`cairn knowledge mcp`)

**Files:**
- Create: `internal/knowledge/mcp/server.go`, `tools.go`, `internal/cli/knowledge_mcp.go`
- Test: `internal/knowledge/mcp/server_test.go`, `testdata/*.jsonl` (golden request/response transcripts)

**Interfaces:**
- Produces:
  - `type Scope struct{ All bool; Project string }` — notes of `Project` plus notes without a project; `Project ""` and not `All` = only notes without a project. `func ScopeForDir(ps []knowledge.Project, dir string) Scope` (via `ProjectOfDir`).
  - `type Server struct{ Store knowledge.Store; Scope Scope; Version string; MinRefresh time.Duration; Log io.Writer }` (`MinRefresh` 2 s); `func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error` — newline-delimited JSON-RPC 2.0; methods `initialize` (protocol `2025-11-25`, `2025-06-18`, `2025-03-26`: the client's if supported, else `2025-11-25`; capabilities `{tools:{}}`), `notifications/initialized`, `ping`, `tools/list`, `tools/call`; unknown method → `-32601`; parse error → `-32700`; a line over 1 MiB → `-32600` "request too large" and the server continues (reader discards to the next newline); stdout carries only protocol lines, logs go to `Log` (stderr).
  - Tools (inputSchema `additionalProperties: false`, `annotations: {readOnlyHint: true, openWorldHint: false}`), exactly the schemas and results of spec §10: `knowledge_search`, `knowledge_get` (`truncated` when the redacted body exceeds `max_bytes`, cut on a rune boundary), `knowledge_list_stale`, `knowledge_notes_for_path` (with `line`: range anchors containing it, file and directory anchors always). Results carry `structuredContent` and one `text` content with the same JSON; every string redacted and stripped of control characters except `\n`, `\t`. Unknown note, bad args or an out-of-scope project → result `isError: true` with a one-line message.
  - CLI: `knowledge mcp [--project P | --all]` (mutually exclusive; default `ScopeForDir(cwd)`).
- Consumes: Tasks 4, 9, 10 (`Find`, `Get`, `Status`, `Filter`).

- [ ] **Step 1: Write failing tests** — golden transcripts over `io.Pipe`: `TestMCPInitializeVersionNegotiation` (each supported version echoed; `2024-11-05` → `2025-11-25`); `TestMCPToolsListSchemas` (golden); `TestMCPSearch`, `TestMCPGetTruncated`, `TestMCPListStale`, `TestMCPNotesForPathLine`; `TestMCPBadArgs` (extra property, `limit` 0, `query` 201 chars → `isError`); `TestMCPOversizedLineContinues` (1 MiB + 1 line then `ping` answered); `TestMCPUnknownMethod`; `TestMCPOutOfScopeProject` (`isError`); `TestMCPScopeDefault` (other project's notes absent); `TestMCPGetAndSearchRedacted` (Review Focus 4: planted `ghp_` token and `password=...` absent from every response byte); `TestMCPStdoutOnlyProtocol` (every stdout line parses as JSON-RPC); `TestMCPRefreshAtMostEvery2s` (fake clock).
- [ ] **Step 2: Run** `go test ./internal/knowledge/mcp/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/knowledge/... ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: read-only knowledge MCP server`

---

### Task 12: End-to-end flow, performance targets, guide and program status

**Files:**
- Create: `internal/e2e/knowledge_e2e_test.go`, `internal/knowledge/perf_test.go`, `docs/guide/knowledge.md`
- Modify: `internal/e2e/workspace_e2e_test.go` (tmux check moves from `TestMain` into a `needTmux(t)` helper used by the workspace tests, so knowledge e2e runs without tmux), `docs/program.md` (project 3 row), `docs/guide/agents.md` (step 7 links the knowledge guide)
- Test: as created

**Interfaces:**
- Produces:
  - e2e (`//go:build e2e`, temp HOME/XDG, temp git repo, fake project config): `TestKnowledgeFlow` — `task new --here` → commit → `task finish --merge --yes` → `task record --text-file` → `knowledge find` hits it → change the anchored file by 20 lines and commit → `knowledge status` shows `changed` → `knowledge confirm` → `fresh` → `cairn undo` restores the pre-confirm note byte-identical; `TestKnowledgeAddEditArchiveRmUndo`; `TestKnowledgeGeneratedVault5000` (generated 5 000-note vault: refresh, find, status succeed within the targets).
  - Benchmarks with asserted targets (skipped under `-short`, margin ×3 on CI): `BenchmarkRefresh10kUnchanged` (< 200 ms), `BenchmarkFind10kWarm` (10 000 notes / 50 MB, < 500 ms), `BenchmarkStatusUnchangedHEAD` (< 100 ms), `BenchmarkMCPCall` (< 300 ms).
  - `docs/guide/knowledge.md` (≤ 2 pages): root and the old-default `mv`, note format and managed vs foreign, commands (`kb` alias), anchors and states table, confirm, undo, ignore and `stale_lines`, MCP registration `claude mcp add cairn-knowledge -- cairn knowledge mcp` and the Codex `~/.codex/config.toml` `[mcp_servers.cairn-knowledge]` block (`command = "cairn"`, `args = ["knowledge", "mcp"]`), scope flags.
  - `docs/program.md`: project 3 status `building: K1–K4 implemented (read side, writes with undo, staleness, MCP); TUI/web screens and MCP registration in confighub not yet`.
- Consumes: Tasks 1–11.

- [ ] **Step 1: Write failing tests** — the e2e tests and benchmarks above.
- [ ] **Step 2: Run** `go test -tags e2e ./internal/e2e/ -run Knowledge` — Expected: FAIL only where a gap is found; fix the gap in the owning package with a unit test first.
- [ ] **Step 3: Implement** the `needTmux` split, the guide and the program row.
- [ ] **Step 4: Run** `go test -race ./... && go test -tags e2e ./internal/e2e/ && go test -run xxx -bench . ./internal/knowledge/ && golangci-lint run ./...` — Expected: all PASS, lint clean, no `cairn-test-*`/`cairn-e2e-*` tmux sockets left, `go.mod` unchanged.
- [ ] **Step 5: Commit** `feat: knowledge e2e flow, performance targets, guide and program status`

---

## Self-review

- Spec coverage: §4 T2; §5 T3 (default move, legacy notice, cache, lock path), T6 (history); §6 T2 (reader, defaults, legacy), T6 (surgical writes, fuzz); §7.1 T2; §7.2 T5, T8 (`finish_commit`, fallbacks); §7.3 T9; §7.4 T10; §8 T6 (lock, CAS, atomic, limits), T7 (add/edit/archive/unarchive/rm/adopt, gate advice), T8 (record); §9 T3 (refresh, redaction), T4 (query, filters, output, show), T10 (`--stale`, `--anchor`); §10 T11; §11 T4/T10 (CLI, doctor, JSON), Go API names `Refresh, Find, List, Get, Status, Prepare, Apply` in T3/T4/T6/T10; §12 T1 (confinement), T3 (symlinks skipped), T6 (crash-only, concurrency, confined undo); §13 tests distributed per task, e2e and targets T12; §15 K1 = T1–T4, K2 = T5–T8, K3 = T9–T10 (+ guide in T12), K4 = T11 (+ registration docs in T12).
- Rulings (spec is binding; these fill gaps it leaves to the builder or resolve contradictions with existing code):
  - One plan file for K1–K4 (as requested) instead of one per milestone (§15); task order keeps each milestone boundary shippable.
  - `cairn undo` of knowledge events must honour §12 confinement, so `history.Store` gains `Confined` roots (T6) instead of writing through the symlink-following `fsx.Root.WriteAtomic`.
  - Task records switch to history kind `knowledge.record` (§8 "knowledge events have kind `knowledge.<verb>`"); `task.PrepareRecord/WriteRecord/RecordPath` are removed in favour of `knowledge.PrepareRecord`.
  - The anchor grammar is built in T2 (needed by the note model and JSON) although §15 lists it under K2; baselines stay in K2 (T5). `--anchor` is wired with `--stale` in T10 as §15 K3 says, although §9 lists it among the K1 filters.
  - `knowledge.ignore` supports a gitignore subset without `!` negation (refused at validation), because §5 names no semantics beyond "gitignore-style globs" and no dependency is allowed.
  - Duplicate frontmatter keys: first occurrence wins for reads and writes. A blob that became a tree is `changed` ("now a directory"); a submodule (gitlink) target is refused as an anchor. Neither is specified in §7.3.
  - Readers never wait for the lock (§12): a busy refresh serves the last manifest and says so.
  - The e2e harness's tmux gate moves into the workspace tests so the knowledge e2e runs without tmux (§13 "no tmux needed").
- Deferred on purpose (spec non-goals): embeddings, wikilinks/backlinks, TUI/web screens, MCP registration into tool configs (`confighub`), write tools over MCP, `repo=` anchor field.
