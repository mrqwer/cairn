# Confighub C1–C6 (one source of truth for AI tool configuration) — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Context sections, rules, MCP servers, skills, commands, subagents, hooks, settings, plugins and snippets declared once in `~/.config/cairn/hub/` are rendered into the native files of Claude Code, Codex and agy with `cairn config apply` (diff first, only owned bytes changed, every write recorded and undoable per entry), existing setups come under management with `cairn config adopt` without a byte changing, no secret value is ever stored, rendered, put on argv or printed, and nothing executable is rendered before a human approved its exact content.

**Architecture:** A new package `internal/confighub` loads a layered hub (strict TOML + Markdown, validated with file:line), maps items through embedded per-tool descriptors (`internal/confighub/targets/<tool>.toml`, user overrides by tool name) to confined targets, and computes a read-only `Plan` of per-(item, tool, scope) states from the target bytes and an ownership inventory (`internal/inventory` with a new `Key`). Writes go through three surgical editors (`mdblock`, `jsonedit`, `tomledit`) whose invariant is checked on every write (owned span replaced, every other byte and every unowned parsed path identical), committed under one flock with compare-and-swap per file through the `fsx` `*Beneath` functions, and recorded as one `config.*` history event carrying file snapshots plus an `ops` list that a per-kind undo hook inverts entry by entry. Native targets run the tool's own argv (no shell, process group, 30 s) and read the result back.

**Tech Stack:** Go (module `github.com/mrqwer/cairn`), `go-toml/v2` (decode, and parse-only for the TOML invariant), `encoding/json` (token offsets for the JSON span editor), `golang.org/x/sys/unix`, `cobra`; existing `internal/{config,inventory,history,fsx,xdg,doctor,ui,execx,workspace,knowledge}`, `internal/agents/{adapter,doctor,index,task,testtool}`; tests use `t.TempDir()` fake homes, fake tool binaries, fuzzing, and private tmux sockets (`-S <tempdir>/sock`) only.

**Spec:** `docs/specs/confighub.md` (all sections; milestones C1–C6 of §19 delivered together as this plan, each milestone boundary shippable). Principles: `docs/principles.md`. Earlier lessons: `docs/superpowers/plans/2026-12-04-knowledge.md` and its review fixes (commit `bbbe0c8`).

## Global Constraints

- No new dependencies: `go.mod` keeps exactly `go-toml/v2`, `cobra`, `x/sys` as direct requirements. The spec needs none: JSON preservation is an in-tree span editor over `encoding/json` `Decoder.InputOffset` (no JSONC); TOML preservation is an in-tree line/table span editor that uses `go-toml/v2` only to *parse* before and after for the invariant (never to re-encode a user file); skill frontmatter uses `knowledge.ParseFrontmatter` (no YAML library).
- Tests never touch the real HOME, XDG dirs or tool dirs: every test sets `HOME`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` to `t.TempDir()` paths with `t.Setenv`, unsets `CLAUDE_CONFIG_DIR` and `CODEX_HOME` (or points them into the temp dir), and builds `Env` through the `newFakeHome(t)` helper of Task 2, which fails the test if any resolved path lies outside its temp dir (spec §16).
- Never run real `claude`, `codex`, `agy`, `tmux` default server or `nvim` user config: `Env.LookPath` in tests finds only fake tools under `t.TempDir()` (`internal/agents/testtool`, extended in Task 13); tmux validation uses `tmux -S <tempdir>/sock -f /dev/null` killed in `t.Cleanup`; nvim runs `--clean --headless -u NONE` with `XDG_*` in a temp dir; both skip when absent.
- Commit messages describe the change only, plain text: no `Co-Authored-By`, no "Generated with" line, no other trailer. Do not push.
- Public repo: no author-specific names or paths in code, docs, fixtures or tests (`/home/u/...`, ids `github`, `docs`, `review`).
- Secret-looking test literals are built by concatenation at runtime (`"gh" + "p_" + strings.Repeat("Ab1", 12)`, `"sk-" + "ant-" + ...`), never written whole in a source file (GitHub push protection rejects them).
- **Surgical edits:** cairn changes only the bytes it owns (a block between markers, one JSON member or array element, one TOML table run or top-level key, a whole file it created). BOM, CRLF/LF, lone `\r`, comments, key order, unknown keys and formatting outside the edited span are preserved byte for byte; every structured write checks the §8.2 invariant (parse before and after; unowned paths deep-equal; bytes outside the span identical) and aborts the target otherwise. Each editor has a fuzz test of that invariant.
- **Compare-and-swap before every write:** the bytes the plan was computed from are re-read (≤ 8 MiB) under the lock and compared; a difference skips that file as `changed since read; run again`, nothing written, its bytes kept. After the write the file is re-read and verified (`raced` when it differs).
- **Locks:** never held across a prompt, an editor or a pager. Fixed order, outer to inner: `<State>/confighub/lock` → `<State>/knowledge/lock` (only `cairn undo`/`history restore` take both) → the `history.jsonl` flock. `managed.json` and `trust.json` are only written while holding the confighub lock. Lock wait ≤ 30 s, then `busy: another cairn config command is writing; try again` (exit 1). Readers (`status`, `diff`, `show`, `drift`, `doctor`) never take the lock.
- **Undo** of `config.*` events writes only through `fsx` `*Beneath` functions below a `history.Store.Confined` base and refuses with `history.ErrRootMissing` when a base is missing; nothing, apply included, ever `MkdirAll`s a missing base (a missing base = tool not set up → target skipped `base missing`). Directories *below* an existing base are created by `WriteAtomicBeneath`.
- **No-op writes:** a plan with nothing to write returns `confighub.ErrUnchanged` (exit 0, `nothing to apply`), records no history event and does not touch `managed.json`.
- **Output hygiene:** every printed string passes `index.Redact` then `ui.SafeText` (multi-line: diffs, `show`) or `ui.SafeLine` (one-line fields); every `--json` string is redacted and stripped of control characters except `\n`, `\t` in `diff`; errors that quote a file go through the same path (`safeErr`).
- **Secrets and history:** history snapshots of tool files are byte-exact (spec §11) and may contain the user's own literal tokens in parts cairn does not own; they live only in the 0600 `history.jsonl`, are never printed raw (`cairn history show` redacts), never copied into `ops`, `--json`, logs or errors. `ops` carry target, key and value hashes only.
- **Degrade, never refuse:** a best-effort helper that fails (running-tool scan, tmux/nvim validation without the binary, `git ls-files` for `tracked_by_git`, a version or help probe, import following past its limits) yields a warning on stderr and the main action continues.
- Limits (spec §14, §10): read ≤ 8 MiB per target, rendered file ≤ 1 MiB, skill dir ≤ 200 files / 4 MiB / depth 4, hub ≤ 2 000 items, adopt scan ≤ 2 000 entries; native argv and `secret_cmd` timeouts 30 s / 10 s; doctor probes 5 s.
- Files: hub source `<Config>/hub/` (dirs 0700 on create, files 0644); `<State>/confighub/managed.json` and `trust.json` 0600; history kinds `config.apply`, `config.adopt`, `config.rm`, `config.release`, `config.trust` (one event per command that writes).
- Timed performance tests are gated: skip unless `CAIRN_PERF=1` and skip under `-race` (`race_on_test.go`/`race_off_test.go` in `internal/confighub`, as in `internal/knowledge`); `justfile` `perf` runs them.
- Unverified (§18 **U**) targets ship with `enabled = false`; tests that need them enable them through a user descriptor override in the fake `<Config>/hub/targets/`.

## Review Focus

1. **Bytes cairn does not own survive every write** — CRLF, BOM, lone `\r`, comments, unknown keys of newer releases, Unicode keys, nested arrays, key order — Task 6: `FuzzBlockEditPreservesOutside`; Task 9: `FuzzJSONEditInvariant`, `TestJSONRefusesJSONCAndDuplicateKeys`; Task 10: `FuzzTOMLEditInvariant`, `TestTOMLInlineOrDottedTableNotSurgical`.
2. **Another writer between read and write** (the tool rewriting `config.toml`/`settings.json`, a second cairn, Ctrl-C between native `remove` and `add`) → that target is skipped and its bytes kept, the other targets proceed, the native value is put back — Task 7: `TestApplyCASKeepsConcurrentWriterBytes`, `TestApplyInterruptFinishesCurrentTarget`; Task 13: `TestNativeAddFailsReAddsBefore`, `TestNativeRewriteDuringApplyRaced`.
3. **Rendered output edited by hand, markers deleted, duplicated, fenced or copied from another machine** → `edited`/`malformed`/`conflict`, never overwritten without `--overwrite`; undo after `--overwrite` restores the hand edit — Task 6: `TestBlockMarkersMalformedTable`; Task 7: `TestMarkerWithoutInventoryIsConflict`, `TestHandEditSkipOverwriteUndoRestoresHandEdit`.
4. **A secret never reaches the hub, a rendered file, argv, ops, JSON or the terminal** (literal token in `env`/`headers`, in an adopted entry, in an error quoting a file; history snapshots stay exact but are shown redacted) — Task 1: `TestLiteralSecretRefusedNamesKeyNotValue`; Task 5: `TestHistoryShowRedactsSnapshots`, `TestOpsCarryHashesOnly`; Task 11: `TestReferencesNeverRenderedOrOnArgv`; Task 14: `TestAdoptLiteralSecretVerdictPrintsNameOnly`.
5. **Stowed dotfiles and odd filesystems** (`~/.claude` itself a symlink, a symlink below a base, a link outside every follow root, read-only Nix-generated `settings.json`, a base removed before undo) → base links work, inner links skipped with the fix, read-only never chmod-ed, undo refuses without recreating the base — Task 2: `TestBaseSymlinkResolvedInnerSymlinkSkipped`; Task 7: `TestReadOnlyTargetSkippedNeverChmod`; Task 5: `TestConfigUndoRefusesMissingBase`; Task 15: `TestFollowRootWritesRealFileKeepsLink`.
6. **A cloned repo proposing an MCP server or hook, or a renamed item keeping old trust** → `proposed`/`untrusted`, never rendered, `--yes` never approves — Task 12: `TestRenamedItemNeedsNewTrust`, `TestApplyYesNeverApproves`; Task 15: `TestRepoProposalNeverRenderedUntilTrusted`.

---

## File Structure

```
internal/confighub/hub.go            Ref, Item, Value, Hub, Problem; Load (layers, strict decode)
internal/confighub/validate.go       ids, kinds, tools, files below hub, skill frontmatter, limits
internal/confighub/secrets.go        literal-secret check, reference resolution (env, secret_cmd)
internal/confighub/env.go            Env (dirs, getenv, lookPath, runner, projects, follow roots)
internal/confighub/descriptor.go     Descriptor, Target, embedded targets/*.toml + user overrides
internal/confighub/targets/{claude,codex,agy,tmux,nvim}.toml
internal/confighub/resolve.go        templates, bases (EvalSymlinks once), CheckBase, confinement
internal/confighub/render.go         desired bytes/values per (item, tool, scope); trust value
internal/confighub/normalize.go      BOM/CRLF normalisation, content and canonical-JSON hashes
internal/confighub/plan.go           Plan, Step, states, Report (JSON shape §13), Explain
internal/confighub/mdblock/          Markdown block editor
internal/confighub/jsonedit/         JSON span editor + invariant
internal/confighub/tomledit/         TOML table/top-level-key editor + invariant
internal/confighub/outcheck.go       rendered-output validation (JSON/TOML parse, tmux, nvim)
internal/confighub/apply.go          lock, CAS, write protocol, history event, ops
internal/confighub/undo.go           per-entry undo hook for config.* events
internal/confighub/remove.go         rm, release, removal of orphaned output
internal/confighub/trust.go          trust.json, hashes, approvals
internal/confighub/native.go         native argv runner, read-back, running-tool scan
internal/confighub/exec.go           cairn config exec wrapper (resolve refs, re-check trust, exec)
internal/confighub/adopt.go          Scan, verdicts, Adopt, capture back
internal/confighub/drift.go          cross-tool drift, import-aware compare, unified diff
internal/confighub/project.go        project overrides, repo proposals, tracked_by_git, follow_roots
internal/confighub/doctor.go         Checks (versions, bases, help probes, counts)
internal/inventory/inventory.go      + Key, (Path, Key) uniqueness, hub classes, SavePerm
internal/history/history.go          + Event.Ops, AppendOps, UndoHooks, PartialError
internal/agents/index/redact.go      + SecretName
internal/agents/testtool/native.go   fake claude/codex/agy native commands (re-exec of the test binary)
internal/config/{types.go,defaults.toml,explain.go,validate.go}   confighub.tools, confighub.follow_roots
internal/cli/{confighub,confighub_apply,confighub_adopt,confighub_trust}.go
docs/guide/config.md
```

---

### Task 1: Hub model, layered loader, validation and literal-secret check (C1)

**Files:**
- Create: `internal/confighub/hub.go`, `validate.go`, `secrets.go`, `env.go`, `testdata/hub/*`
- Modify: `internal/agents/index/redact.go` (`SecretName`), `internal/config/types.go`, `defaults.toml`, `explain.go`, `validate.go`
- Test: `internal/confighub/hub_test.go`, `secrets_test.go`, `internal/agents/index/redact_test.go`, `internal/config/load_test.go`

**Interfaces:**
- Produces:
  - `config.Confighub{Tools []string "tools"; FollowRoots []string "follow_roots"}` as `Config.Confighub` (`toml:"confighub"`); defaults `tools = []`, `follow_roots = []`; validation: tools ⊂ `[a-z0-9][a-z0-9_-]*`, follow roots absolute or `~/`; both in `knownKeys`/`Value`.
  - `func index.SecretName(name string) bool` — `classify(name) >= keyMedium` (no rule change, `RedactorVersion` stays `"3"`).
  - `type Env struct{ XDG xdg.Dirs; Getenv func(string) string; LookPath func(string) (string, error); Runner execx.Runner; Profile string; Tools, FollowRoots []string; Projects []Project; Now func() time.Time }`; `type Project struct{ ID, Root string }`.
  - Kinds `KindContext, KindRule, KindMCP, KindSkill, KindCommand, KindAgent, KindHook, KindSetting, KindPlugin, KindSnippet`; `func IsPerTool(kind string) bool` (hook, setting, plugin, snippet).
  - `type Ref struct{ Kind, Tool, ID string }`; `func (r Ref) String() string` (`mcp.github`, `hook.claude.notify`, `setting.claude.statusLine`); `func ParseRef(s string) (Ref, error)`; `func ValidID(s string) bool` (`[a-z0-9][a-z0-9_-]{0,63}`).
  - `type Value struct{ Literal string; Env string; SecretCmd []string; Prefix string }`; `func (v Value) IsRef() bool`.
  - `type Item struct{ Ref Ref; Layer, File string; Line int; Scope string; Tools []string; Disabled bool; Body string; Order int; Paths []string; Command string; Args []string; Env, Headers map[string]Value; URL string; Event, Matcher string; Argv []string; Setting any; PluginSource, Marketplace string }` — `File`/`Line` locate the declaration; `Body` is the context/rule/command/agent/snippet file (or skill dir) relative to the layer's hub dir; `func (it Item) Source() string` = `"<file>:<line>"`; `func (it Item) Executable(execKeys []string) bool` (§4).
  - `type Problem struct{ File string; Line int; Msg string; Warn bool }`; `func (p Problem) String() string` (`file:line: msg`).
  - `type Layer struct{ Name, Dir, File string }`; `type Hub struct{ Env Env; Layers []Layer; Items []Item; Replaced []Item }`; `func Load(e Env) (Hub, []Problem)` — layers `user` (`<Config>/hub/hub.toml`) then `profile` (`<Config>/profiles/<profile>/hub/hub.toml`) in this task; Task 15 adds `project` and `repo`. A later layer replaces a whole item (by `Ref`), `disabled = true` removes it; replaced items kept in `Replaced` for `show`. Strict decode (unknown key = error with file:line from `toml.DecodeError.Position`), `version = 1`; missing user hub → empty `Hub` with no problem.
  - Setting items: each top-level key under `[setting.<tool>]` is one item `setting.<tool>.<key>`; the key is the tool's own name (`[A-Za-z0-9_-]+`, exempt from `ValidID`), its value (scalar, array or table) owned whole.
  - Validation (all problems at once): ids; kinds; tools known to a descriptor (checked by Task 2's `KnownTools`, passed in as `func(string) bool`, nil = skip); `Body`/skill dir below the layer dir via `fsx.CleanRel`; skill `skills/<id>/SKILL.md` frontmatter `name` = id and non-empty `description` (`knowledge.ParseFrontmatter`); references only in `env`/`headers`; `prefix` only with a reference; `url` xor `command`; hub ≤ 2 000 items.
  - `func CheckLiteralSecrets(it Item) []Problem` — a literal in `env`/`headers` whose key satisfies `index.SecretName` (or is `Authorization`) or whose value `index.Redact` changes → error `"<file>:<line>: <kind>.<id> env <KEY> holds a literal secret; use { env = \"<KEY>\" } and export it"`; the value never appears in the message.
- Consumes: `xdg.Dirs`, `fsx.CleanRel`, `knowledge.ParseFrontmatter`, `index.Redact`.

- [ ] **Step 1: Write failing tests** — `TestLoadExampleHub` (the §6 example decodes into the expected items, `Source()` = `hub.toml:<line>`); `TestUnknownKeyNamesFileLine`; `TestAllProblemsListedAtOnce` (bad id, unknown kind, unknown tool, `../x.md` body → four problems); `TestProfileLayerReplacesWholeItem` (profile `[mcp.github]` with only `url` → no `command` survives; `disabled = true` removes; `Replaced` holds the user item); `TestReferenceOnlyInEnvAndHeaders` (`command = { env = "X" }` refused); `TestSkillFrontmatterNameAndDescription`; `TestSettingItemsPerTopLevelKey` (`[setting.claude] statusLine = {...}` → item `setting.claude.statusLine`); `TestLiteralSecretRefusedNamesKeyNotValue` (Review Focus 4: `GITHUB_TOKEN = "<concatenated ghp_ token>"` and `Authorization = "Bearer <concatenated>"` refused; messages contain the key and the fix, never the value; `LOG = "warn"` accepted; `max_tokens = "4096"` accepted); `TestHubItemLimit` (2 001 items → problem); `TestSecretName` (index: `GITHUB_TOKEN`, `API_KEY`, `Authorization`, `db_pass` true; `KEYBOARD`, `author`, `LOG` false); config: `TestConfighubKeys` (defaults, explain, bad tool name refused).
- [ ] **Step 2: Run** `go test ./internal/confighub/ ./internal/agents/index/ ./internal/config/` — Expected: FAIL (undefined).
- [ ] **Step 3: Implement** the files above; decode `hub.toml` into `map[string]any` per layer with `go-toml/v2` (positions via a second strict decode into the typed per-kind structs).
- [ ] **Step 4: Run** `go test -race ./internal/confighub/ ./internal/agents/index/ ./internal/config/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub hub loader with layers, validation and literal-secret check`

---

### Task 2: Tool descriptors, path resolution and confinement (C1)

**Files:**
- Create: `internal/confighub/descriptor.go`, `resolve.go`, `targets/claude.toml`, `targets/codex.toml`, `targets/agy.toml`, `targets/tmux.toml`, `targets/nvim.toml`, `testenv_test.go` (helper)
- Test: `internal/confighub/descriptor_test.go`, `resolve_test.go`

**Interfaces:**
- Produces:
  - `type Target struct{ Kind, Scope, Base, Path, Key, Format, Ownership string; RewrittenByTool bool "rewritten_by_tool"; ContextMaxBytes int "context_max_bytes"; Enabled bool; EnvRefs string "env_refs"; Shape string; SharedWith []string "shared_with"; Add, Remove []string; ReadBack ReadBack "read_back" }`; `type ReadBack struct{ Base, Path, Key string }`. `Format` ∈ `markdown|json|toml|dir|native`; `Ownership` ∈ `file|block|entry|native`; `EnvRefs` ∈ `native|wrapper` (U → `wrapper`); `Shape` names the MCP/hook value layout (`claude-mcp`, `codex-mcp`, `agy-mcp`, `claude-hook`, `agy-hook`).
  - `type Descriptor struct{ Tool, Binary string; VersionCheck []string "version_check"; MinVersion string "min_version"; TestedVersions []string "tested_versions"; Bases map[string]string; ExecKeys []string "exec_keys"; Probes [][]string; Targets []Target }`.
  - `func LoadDescriptors(e Env) ([]Descriptor, []Problem)` — embedded `targets/*.toml` (`//go:embed`), replaced by tool name with `<Config>/hub/targets/<tool>.toml`; strict decode. `func KnownTools(ds []Descriptor) func(string) bool`.
  - Built-in content exactly per spec §7 table: bases `claude = "{env:CLAUDE_CONFIG_DIR|{home}/.claude}"`, `codex = "{env:CODEX_HOME|{home}/.codex}"`, `agy = "{home}/.gemini/config"`, `agy_cli = "{home}/.gemini/antigravity-cli"`, `home = "{home}"` (read-only, `~/.claude.json`), `project = "{repo}"`; V targets `enabled = true`, every U target `enabled = false`; Claude `exec_keys = ["statusLine.command", "apiKeyHelper", "awsAuthRefresh"]`, Codex `["notify"]`; Codex `context_max_bytes = 32768`, `rewritten_by_tool` on Codex `config.toml` and Claude `settings.json`; `tested_versions` Claude `2.1.336`, Codex `0.167.0`, agy `1.0.16`; no target for Codex `rules/*.rules`.
  - `type Resolved struct{ Tool string; Target Target; Base, Rel, Abs, Key string }`; `var ErrBaseMissing`; `func Resolve(e Env, d Descriptor, t Target, it Item, project string) (Resolved, error)` — expands `{home}`, `{env:NAME|default}`, `{id}`, `{repo}` from `e.Getenv` only (never `os.Getenv`); `Rel` passes `fsx.CleanRel`; `Base` is `filepath.EvalSymlinks` of the expanded base, computed once per `Env` (memoised) — a missing base → `ErrBaseMissing`, never created.
  - `func CheckBase(e Env, base string) error` — must lie inside `$HOME`, a project root or cairn's XDG dirs, never inside `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube` (same rules as `knowledge.CheckRoot`'s secrets list).
  - `func Inspect(e Env, r Resolved) (FileState, error)` — `type FileState struct{ Exists bool; Data []byte; Mode fs.FileMode; Problem string }`; reads with `ReadFileBeneath(r.Base, r.Rel, 8<<20)`; problem strings exactly `symlinked`, `too-large`, `read-only` (file or parent dir not writable by `unix.Access(W_OK)`), `not-a-file` (dir/FIFO/device where a file belongs), `base missing`.
  - Test helper `newFakeHome(t) (Env, *fakeHome)` — temp HOME with `.claude`, `.codex`, `.gemini/config`, `.gemini/antigravity-cli`, all XDG vars `t.Setenv`'d, `CLAUDE_CONFIG_DIR`/`CODEX_HOME` unset, `LookPath` limited to `<tmp>/bin`; `fakeHome.mustInside(t, paths ...string)`; registered `t.Cleanup` that walks every `Resolved.Abs` produced and fails when one is outside the temp dir.
- Consumes: Task 1 (`Env`, `Item`, `Problem`), `fsx`, `knowledge.CheckRoot` rules (copied list, not the function: bases may be inside home).

- [ ] **Step 1: Write failing tests** — `TestBuiltinDescriptorsDecodeStrict`; `TestUnverifiedTargetsDisabled` (table of the §18 U targets: each `enabled = false`); `TestUserDescriptorReplacesByTool`; `TestResolveEnvTemplates` (`CLAUDE_CONFIG_DIR` set → used; unset → `{home}/.claude`; never reads the process env: a sentinel `os.Setenv` value is ignored); `TestResolveRefusesUnsafeIDAndPath`; `TestCheckBaseRefusesSecretsDirs`; `TestBaseSymlinkResolvedInnerSymlinkSkipped` (Review Focus 5: `~/.claude -> dotfiles/claude` works and writes resolve inside `dotfiles/claude`; `~/.claude/CLAUDE.md` a symlink → `Inspect` problem `symlinked`; link to a link; dangling link); `TestInspectStates` (too-large 8 MiB + 1, read-only file, read-only dir, FIFO, directory as file); `TestMissingBaseNotCreated`; `TestFakeHomeCatchesEscape` (helper fails a sub-test resolving `/etc/x`).
- [ ] **Step 2: Run** `go test ./internal/confighub/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub tool descriptors, path resolution and confinement`

---

### Task 3: Rendering and read-only plan with per-target states (C1)

**Files:**
- Create: `internal/confighub/render.go`, `normalize.go`, `plan.go`
- Test: `internal/confighub/render_test.go`, `plan_test.go`, `testdata/golden/<tool>/<kind>.*`

**Interfaces:**
- Produces:
  - Markers (exact): `<!-- cairn:begin hub -->`, `<!-- cairn:end hub -->`, `<!-- cairn:section <id> -->`; created-file header `<!-- managed by cairn: edit the hub, then cairn config apply -->` (Markdown; in `SKILL.md` after the frontmatter; TOML/tmux `# managed by cairn: …`, Lua `-- managed by cairn: …`; none in JSON).
  - `func Normalize(b []byte) []byte` (BOM removed, CRLF → LF); `func ContentHash(b []byte) string` (sha256 hex of `Normalize`); `func CanonicalJSON(v any) ([]byte, error)` (sorted keys, compact); `func ValueHash(v any) string`.
  - `type Desired struct{ Resolved Resolved; Bytes []byte; Value any; Dir map[string][]byte; Exists bool }` — markdown block: the (`order`, id)-ordered sections with their headers, Codex block with `rule` items folded in after the context sections; a file shared by several tools (`shared_with`, `{repo}/AGENTS.md`) gets one `Desired` holding the union; entries: the target-shaped value (`claude-mcp` `{"type":"stdio","command","args","env"}` / `{"type":"http","url","headers"}`, `codex-mcp`, `agy-mcp` `command,args,env` / `serverUrl`) — references rendered per Task 11 (this task: an item with references renders state `pending` with value marked `needsRefs` until Task 11); dir: skill files with the header in `SKILL.md`.
  - `func RenderTrustValue(it Item, r Resolved, d Desired) []byte` — canonical JSON of argv, env names (never values), url, event, matcher, plugin source and marketplace, target path (Task 12 hashes it).
  - States `StateInSync, StatePending, StateEdited, StateMissing, StateConflict, StateUntrusted, StateProposed, StateUnsupported, StateMalformed, StateReadOnly, StateSymlinked, StateTooLarge, StateBaseMissing ("base-missing"), StateNativeMismatch, StateRaced, StateChanged` (strings as in §9).
  - `type Rendering struct{ Tool, Scope, Path, Key, Ownership, State string; Executable, Trusted, TrackedByGit bool; Diff, Fix string }` and `type ItemReport struct{ ID, Kind, Layer, Source string; Renderings []Rendering }`, `type Skipped struct{ Path, Reason, Fix string }`, `type Report struct{ Items []ItemReport; Skipped []Skipped }` — JSON tags exactly as the §13 example (snake_case).
  - `type Step struct{ Item Item; Desired Desired; Current FileState; Rendering Rendering; Action string }` (`Action` ∈ `none|write|remove|native|skip`); `type Filter struct{ Project string; Items []Ref; Tools []string; Overwrite []string }`; `type Plan struct{ Hub Hub; Steps []Step; Skipped []Skipped; Problems []Problem }`.
  - `func BuildPlan(ctx context.Context, h Hub, f Filter) (Plan, error)` — spec §13's `Plan(ctx, Hub, Filter)` (the name `Plan` is the type); loads `<State>/confighub/managed.json` read-only through `inventory.Load`; states per §9 from current bytes, the inventory entry (`Path`, `Key`) and desired: equal desired → `in-sync`; owned + current hash = inventory hash → `pending`; owned + differs from both → `edited`; owned + absent → `missing`; present without an inventory record (file, entry, or markers) → `conflict`; kind the tool lacks (no enabled target) → `unsupported`; `Inspect` problems map to their state; JSON/TOML that does not parse → `malformed`. Entries compare `ValueHash` of the parsed value at the key (`encoding/json`, `go-toml/v2` read side; surgical editing arrives in Tasks 9–10). Never writes, never starts a process. Every `Fix` is a command (`cairn config apply --overwrite <path>`, `cairn config adopt --from <path>`, `cairn config trust <item>`).
  - `func (p Plan) Report(withDiff bool) Report` — diffs via `history.Diff` style line diff of normalised bytes, then `index.Redact`; strings stripped per Global Constraints.
  - A rendered context block over the target's `context_max_bytes` adds a `Problem{Warn: true}` (Codex truncates, U).
- Consumes: Tasks 1–2, `inventory.Load` (read-only; `Key` arrives in Task 5 — until then this task keys a local map by `Path+"\x00"+key`; Task 5 switches to `GetKey`).

- [ ] **Step 1: Write failing tests** — goldens per tool and kind for every *enabled* target (`TestGoldenRenderings`, `-update` flag); `TestContextSectionsOrderedAndHeaded`; `TestCodexBlockFoldsRules`; `TestSharedAgentsMDOneBlockUnion` (Codex + agy project scope → one `Desired`, `Rendering`s for both tools); `TestNormalizeHashIgnoresBOMAndCRLF`; `TestPlanStatesTable` (each §9 state from a fixture); `TestUnsupportedNeverApproximated` (agy `command`, Codex `hook` → `unsupported`); `TestPlanStartsNoProcess` (`Env.Runner` that fails the test when called; `LookPath` counting only); `TestReportJSONShape` (field names of §13); `TestReportRedactsAndStripsControls` (diff with an ESC sequence and a concatenated token → stripped/masked, `\n` kept).
- [ ] **Step 2: Run** `go test ./internal/confighub/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub rendering and read-only plan with per-target states`

---

### Task 4: Read-side CLI and doctor (`config init|show|status|validate|explain|doctor`) — C1 ships

**Files:**
- Create: `internal/cli/confighub.go`, `internal/confighub/doctor.go`
- Modify: `internal/cli/config.go` (attach subcommands; `validate`, `explain` extended), `internal/cli/doctor.go` (scope `confighub`, `confighubChecks`)
- Test: `internal/cli/confighub_test.go`, `internal/confighub/doctor_test.go`

**Interfaces:**
- Produces:
  - `type hubEnv struct{ dirs xdg.Dirs; env confighub.Env; hub confighub.Hub; problems []confighub.Problem; descs []confighub.Descriptor }`; `func loadHub(cmd *cobra.Command) (*hubEnv, error)` (config via `loadConfig`, projects via `loadWorkspace`, `LookPath` = `hubLookPath` test seam, `Runner` = `agentsdoctor.Runner{Env: agentsdoctor.MinimalEnv(...)}`).
  - `cairn config init` — creates `<Config>/hub/hub.toml` (`version = 1` and a commented example) and `context/ rules/ skills/ commands/ agents/ snippets/` with `CreateExclusive`; existing → `hub already exists: <path>` exit 0; touches no tool file.
  - `cairn config show [item] [--effective] [--project P] [--json]` — without `--effective` every layer's declarations, replaced ones marked `(replaced by <layer>)`; values of `env`/`headers` shown as `{ env = "NAME" }` / `[literal]` (never the literal), all through `index.Redact` + `ui.SafeText`.
  - `cairn config status [--project P] [--json] [--exit-code]` — one line per rendering `<item>  <tool>  <scope>  <state>  <path>[#key]` then `  fix: …`; counts line `in-sync N · pending P · edited E · …`; exit 3 with `--exit-code` when any is not `in-sync`.
  - `cairn config validate` — existing cairn.toml check plus hub problems (`file:line: msg`), exit 1 on errors, warnings printed only.
  - `cairn config explain hub.<kind>.<id>` — `"<layer>  (<file>:<line>)"`, other keys unchanged via `config.Explain`; `func confighub.Explain(h Hub, key string) (string, error)`.
  - `func confighub.Checks(ctx context.Context, e Env, h Hub, probs []Problem, ds []Descriptor) []doctor.Check` — IDs `confighub.hub` (Crit on errors), `confighub.<tool>.version` (version outside `tested_versions` → Warn "untested version <v>"; below `min_version` → Crit; tool absent → Skip), `confighub.<tool>.bases` (exist and pass `CheckBase`), `confighub.<tool>.probe` (help probes: `claude mcp add-json --help` lists `--scope`; `claude|codex|agy plugin --help`; `codex mcp list --json` is `skip` "not verified not to start servers"; `claude mcp list|get` are never run), `confighub.states` (counts per state, Fix = `cairn config status`), `confighub.agy.extra` (lists `~/.gemini/antigravity/mcp_config.json` and `antigravity-cli/mcp/` "present, not managed"); each probe argv only, empty temp cwd, env `PATH HOME LANG`, process group killed after 5 s, output redacted. "Does the tool load it" → Skip with the manual check (`/mcp`, `/skills`; `codex mcp list`).
  - `cairn config doctor [--tool T] [--json]` and `cairn doctor [host|workspace|agents|knowledge|confighub]`; `var confighubChecks = func(ctx context.Context) ([]doctor.Check, error)`.
- Consumes: Tasks 1–3, `agentsdoctor.Runner`, `MinimalEnv`, `doctor`, `loadConfig`, `loadWorkspace`, `ExitError`.

- [ ] **Step 1: Write failing tests** — `TestConfigInitCreatesHubOnly` (tool dirs byte-identical before/after; second run says exists, exit 0); `TestConfigShowNeverPrintsLiteral`; `TestConfigShowReplacedMarked`; `TestConfigStatusJSONShape`; `TestConfigStatusExitCode3`; `TestConfigValidateListsHubProblemsWithLines`; `TestConfigExplainHubItem`; `TestConfigStatusEscapesTerminalSequences` (item file name with `\x1b]52;` → removed); doctor: `TestDoctorUntestedVersionWarn` (fake tool prints `9.9.9`); `TestDoctorProbeScopeFlag` (fake help without `--scope` → Warn naming the flag); `TestDoctorNeverRunsMcpList` (fake claude log has no `mcp list`/`mcp get`); `TestDoctorProbeTimeoutKillsGroup` (hanging fake, finishes < 6 s); `TestDoctorConfighubScope`.
- [ ] **Step 2: Run** `go test ./internal/cli/ ./internal/confighub/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/cli/ ./internal/confighub/ && golangci-lint run ./...` — Expected: PASS, lint clean.
- [ ] **Step 5: Commit** `feat: cairn config init, show, status, explain and confighub doctor`

---

### Task 5: Inventory keys, history ops and per-kind undo hook, redacted history show (C2)

**Files:**
- Modify: `internal/inventory/inventory.go`, `internal/history/history.go`, `internal/cli/historycmd.go`, `internal/cli/workspace.go` (`historyStore`), `internal/confighub/plan.go` (use `GetKey`)
- Create: `internal/confighub/lock.go`
- Test: `internal/inventory/inventory_test.go`, `internal/history/history_test.go`, `internal/cli/history_wiring_test.go`, `internal/confighub/lock_test.go`

**Interfaces:**
- Produces:
  - `inventory.Entry.Key string "key,omitempty"`; classes `HubFile ("hub-file"), HubBlock ("hub-block"), HubEntry ("hub-entry"), HubNative ("hub-native"), HubAdopted ("hub-adopted")`; for hub entries `Policy` holds the item key `<layer>:<ref>@<tool>` and `SHA256` the normalised/semantic hash; ownership of an adopted entry follows from `Key` (`""` file, `native:` native, else entry). Uniqueness and sort by (`Path`, `Key`); `formatVersion` stays 1. New `GetKey(path, key string) (Entry, bool)`, `DeleteKey(path, key string)`; `Upsert` matches (`Path`, `Key`); `Get`/`Delete(path)` keep meaning `Key == ""` (host callers unchanged); `SavePerm(root fsx.Root, path string, perm fs.FileMode) error` (`Save` = `SavePerm(..., 0o644)`).
  - `history.Event.Ops json.RawMessage "ops,omitempty"`; `func (s Store) AppendOps(kind, summary string, files []FileChange, ops json.RawMessage) (Event, error)`.
  - `type UndoHook func(e Event, cur func(path string) ([]byte, bool, error)) (UndoPlan, error)`; `type UndoPlan struct{ Files []FileChange; Ops json.RawMessage; Conflicts []string; Native func() error }`; `Store.UndoHooks map[string]UndoHook` keyed by kind prefix (`"config."`). `Undo` with a matching hook: paths still checked by `checkPaths`, reads via `current` (confined), writes `Files` via `writeAll`/`put` (confined, `ErrRootMissing` when a base is gone), runs `Native` after the file writes, appends the undo event with the hook's `Ops`; `Conflicts` non-empty → the rest is undone and `*PartialError{Conflicts []string}` (wraps `ErrConflict`, message ends `run cairn history restore <id> to put a target back`) is returned with the event.
  - `cairn history show` passes every diff through `index.Redact` before `ui.SafeText`.
  - `func confighub.LockPath(d xdg.Dirs) string` = `<State>/confighub/lock`; `func confighub.WriterLock(d xdg.Dirs, wait time.Duration) func() (func(), error)`; `var ErrBusy`.
  - `func confighub.HistoryBases(e Env, ds []Descriptor) []string` — every existing resolved writable base (never `home`, never a read-only base).
  - `historyStore(d)`: `AllowedRoots` and `Confined` gain `HistoryBases`; `Lock` takes the confighub lock then the knowledge lock (fixed order) and releases in reverse; `UndoHooks["config."]` set by Task 7.
- Consumes: Tasks 2–3, `knowledge.WriterLock`.

- [ ] **Step 1: Write failing tests** — inventory: `TestEntriesUniqueByPathAndKey`; `TestHostEntriesWithoutKeyUnchanged` (old file round-trips byte-identical); `TestSavePerm0600`; history: `TestAppendOpsRoundTrip`; `TestUndoHookPerEntry` (hook returns one of two files plus a conflict → other written, `PartialError` lists the conflict, undo event recorded); `TestConfigUndoRefusesMissingBase` (Review Focus 5: confined base removed → `ErrRootMissing`, base not recreated); `TestUndoHookNoHookKindsUnchanged` (knowledge and workspace events still whole-file); cli: `TestHistoryShowRedactsSnapshots` (Review Focus 4: snapshot containing a concatenated token → `history show` masks it, the history file still holds it byte-exact and is mode 0600); `TestHistoryStoreLockOrder` (confighub lock held by a child → undo waits then `busy`; knowledge lock is never taken while confighub lock is unavailable).
- [ ] **Step 2: Run** `go test ./internal/inventory/ ./internal/history/ ./internal/cli/ ./internal/confighub/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/inventory/ ./internal/history/ ./internal/host/... ./internal/cli/ ./internal/confighub/` — Expected: PASS (host inventory users unaffected).
- [ ] **Step 5: Commit** `feat: inventory keys, history ops with per-kind undo hooks, redacted history show`

---

### Task 6: Markdown block editor and rendered-output checks (C2)

**Files:**
- Create: `internal/confighub/mdblock/mdblock.go`, `internal/confighub/outcheck.go`
- Test: `internal/confighub/mdblock/mdblock_test.go`, `internal/confighub/outcheck_test.go`

**Interfaces:**
- Produces:
  - `type Block struct{ Found bool; Start, End int; Inner []byte }` (byte offsets of the begin line start and end line end); `var ErrMalformed`; `func Find(doc []byte) (Block, error)` — two begin markers, an end without begin, a begin without end, or a marker inside a fenced code block (```` ``` ```` or `~~~`) → `ErrMalformed` with the 1-based line; non-UTF-8 or NUL → `ErrMalformed` ("not UTF-8 text").
  - `func Put(doc, inner []byte) ([]byte, error)` — replace between markers, or append at end after exactly one blank line; writes marker and inner lines with the document's line ending (CRLF when its first line ends in CRLF) and keeps a BOM; `func Remove(doc []byte) ([]byte, error)` — removes the block and the one blank line cairn added before it.
  - `func CheckOutput(ctx context.Context, e Env, format string, b []byte) (warn string, err error)` — `json`/`toml` must parse; `tmux`: `tmux -S <tmp>/sock -f /dev/null start-server \; source-file -n <file>` then `kill-server`, temp dir removed; `lua`: `nvim --clean --headless -u NONE -c 'lua assert(loadfile(...))' -c q` with `XDG_*` in a temp dir; binary absent → `warn` ("tmux not found: snippet not validated"), never an error (Global Constraints: degrade).
  - Size checks: rendered file > 1 MiB → error `rendered file larger than 1 MiB`.
- Consumes: Task 3 markers, `Normalize`.

- [ ] **Step 1: Write failing tests** — `TestBlockMarkersMalformedTable` (Review Focus 3: duplicated begin, end only, begin only, marker inside ```` ``` ```` and `~~~` fences, marker pasted mid-line is text not a marker, deleted end marker); `TestPutAppendsAfterOneBlankLine`; `TestPutReplacesKeepsOutside`; `TestPutKeepsCRLFAndBOM`; `TestLoneCRAndNULAndNonUTF8` (lone `\r` kept outside; NUL / invalid UTF-8 → malformed); `TestRemoveRestoresOriginal` (Put then Remove on a file without a block returns the original bytes); `FuzzBlockEditPreservesOutside` (Review Focus 1: for any doc without malformed markers and any inner text, bytes before `Start` and after `End` equal the original's, and `Find(Put(doc, x)).Inner` normalises to `x`); `TestCheckOutputTmuxPrivateSocket` (skips without tmux; no socket outside the temp dir; default server untouched: `TMUX_TMPDIR` set to temp); `TestCheckOutputLuaCompilesNeverRuns` (snippet that would write a file → file absent); `TestCheckOutputMissingBinaryWarns`.
- [ ] **Step 2: Run** `go test ./internal/confighub/...` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/... && go test -run xxx -fuzz FuzzBlockEditPreservesOutside -fuzztime 30s ./internal/confighub/mdblock/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub Markdown block editor and rendered-output checks`

---

### Task 7: Apply engine for files, blocks and skill dirs with CAS, history and per-entry undo (C2)

**Files:**
- Create: `internal/confighub/apply.go`, `undo.go`, `remove.go`
- Modify: `internal/cli/workspace.go` (`UndoHooks["config."]`)
- Test: `internal/confighub/apply_test.go`, `undo_test.go`, `remove_test.go`

**Interfaces:**
- Produces:
  - `var ErrUnchanged = errors.New("nothing to apply")`, `ErrChanged` ("changed since read; run again"), `ErrHubMissing` ("hub.toml is missing but cairn manages output; run cairn config init or cairn config release").
  - `type Approver interface{ Trust(ctx context.Context, s Step, shown string) (bool, error); Confirm(ctx context.Context, question string) (bool, error) }` (nil = non-interactive: nothing approved, every confirmation answered no).
  - `type Op struct{ Item, Tool, Path, Key, Ownership, BeforeHash, AfterHash string; BeforeExists, AfterExists bool }` (hashes only; Task 13 adds `Native *NativeOp "native,omitempty"`).
  - `type Result struct{ Event history.Event; Written, Skipped []Rendering; Warnings []string; Interrupted bool }`.
  - `func Apply(ctx context.Context, p Plan, h history.Store, a Approver) (Result, error)` — phase 1 without any lock: approvals and confirmations (first append of a block to an existing hand-written file asks once per file; Task 12 adds trust); phase 2: `WriterLock` (≤ 30 s, `ErrBusy`), reload `managed.json`, group steps by file; per file: re-read (≤ 8 MiB) and compare with `Step.Current.Data` (CAS) → mismatch = skipped `changed`; apply each step's edit in memory (block `mdblock.Put/Remove`, `file` whole bytes, dir per file); check size and `CheckOutput`; write `CreateExclusiveBeneath` (new, 0644) / `WriteAtomicBeneath` (existing, mode kept) / `RemoveBeneath`; re-read and verify (`raced` otherwise); after each file check `ctx.Err()` — cancelled → stop, `Interrupted = true`. Then one `AppendOps("config.apply", …)` with snapshots of the written files and ops, `managed.json` (`SavePerm` 0600) updated for written steps only, release. Nothing to write → `ErrUnchanged`, no event. `edited`/`missing` steps write only when their path is in `Filter.Overwrite`.
  - Orphans: inventory entries whose item is gone from the hub are planned as removal (`pending`, diff shows removal) — `hub-adopted` ones are released instead; an absent `hub.toml` with a non-empty inventory → `ErrHubMissing`, nothing planned.
  - `func UndoHook(e Env, ds []Descriptor) history.UndoHook` — per op: current value at `Key` (block/entry) or whole file; equals `AfterHash` → splice the `Before` value taken from the event's `Before` snapshot back with the same editor; equals `BeforeHash` → done; else conflict for that target only. Inventory restored to the pre-event entries for undone targets (under the confighub lock taken by `historyStore.Lock`).
  - `func Remove(ctx context.Context, h Hub, ref Ref, hs history.Store) (Result, error)` (`config rm`: created files deleted, blocks and entries removed, native remove in Task 13; `hub-adopted` output only released; the hub item removed from its layer file by a `tomledit` table delete — until Task 10 lands, `rm` edits `hub.toml` with the block-of-lines remover in `remove.go` used by `tomledit` later) and `func Release(ctx context.Context, h Hub, ref Ref, hs history.Store) (Result, error)` (ownership dropped, files untouched, event `config.release` carrying `managed.json` before/after).
- Consumes: Tasks 3, 5, 6.

- [ ] **Step 1: Write failing tests** — `TestApplyTwiceSecondIsErrUnchanged` (no second event, `managed.json` mtime unchanged); `TestApplyOneEventSnapshotsAndOps`; `TestOpsCarryHashesOnly` (Review Focus 4: the event's `ops` JSON decodes into `[]Op` with `DisallowUnknownFields`, and no op string contains any line of the rendered values); `TestApplyCASKeepsConcurrentWriterBytes` (Review Focus 2: seam `beforeWrite` rewrites the target → skipped `changed`, writer's bytes kept, other files written, exit result has the skip); `TestApplyCrashBeforeRenameKeepsOldBytes` (`fsx` renameat seam fails); `TestApplyInterruptFinishesCurrentTarget` (Review Focus 2: ctx cancelled during the first file → first written, rest untouched, event lists only the first); `TestMarkerWithoutInventoryIsConflict` (Review Focus 3: markers copied from another machine → `conflict`, not written); `TestHandEditSkipOverwriteUndoRestoresHandEdit` (Review Focus 3: apply → hand edit → apply skips `edited` → `--overwrite` → undo → hand edit back byte-identical); `TestFirstAppendToHandWrittenFileAsksOnce`; `TestReadOnlyTargetSkippedNeverChmod` (Review Focus 5: mode unchanged, state `read-only`); `TestUndoAfterUnrelatedChangeSucceedsPerEntry` (another file of the event changed by hand → that one is a conflict, the rest undone, `PartialError`); `TestOrphanRemovedAdoptedReleased`; `TestHubMissingRefusesRemovals`; `TestRmAndReleaseUndo`; `TestLockNotHeldDuringConfirm` (approver checks `LockPath` is free while asked); `TestSkillDirLimits` (201 files / 4 MiB + 1 → skipped with reason).
- [ ] **Step 2: Run** `go test ./internal/confighub/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/ ./internal/history/ ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub apply for files, blocks and skills with compare-and-swap and per-entry undo`

---

### Task 8: `config diff|apply|rm|release` CLI and exit codes — C2 ships

**Files:**
- Create: `internal/cli/confighub_apply.go`
- Modify: `internal/cli/workspace.go` (`mayBeMidApply`: `cairn config apply|rm|release|adopt|trust|untrust`)
- Test: `internal/cli/confighub_apply_test.go`

**Interfaces:**
- Produces:
  - `cairn config diff [item|path] [--project P] [--json] [--exit-code]` = `apply --dry-run` (same output, same exit codes: 3 with `--exit-code` when something differs).
  - `cairn config apply [--project P] [--item I]... [--overwrite PATH]... [--dry-run] [--yes] [--json]` — prints the redacted diff, then asks `Apply these changes? [y/N]` on a terminal (`ask`; `--yes` skips this confirmation only); non-terminal without `--yes` → refused exit 1 (terminal detection through the seam `var hubStdinTTY = func(cmd *cobra.Command) bool`, default `isTerminal(os.Stdin)`; unit tests set it); result lines `wrote <path>` / `skipped <path>: <state> — fix: <cmd>`; exit 0 done or `ErrUnchanged` (`nothing to apply`), 4 when a target was skipped, 130 on interrupt (`ExitError`), 1 on error. `type cliApprover struct{ cmd *cobra.Command; tty bool }` implements `Approver` with `ask`.
  - `cairn config rm <item> [--yes]`, `cairn config release <item>`; both print `cairn undo` as the way back.
  - `cairn undo` of a `config.*` event prints per-target conflicts with `cairn history restore <id>`.
- Consumes: Task 7, Task 4 (`loadHub`), `ask`, `isTerminal`, `ExitError`, `safeErr`.

- [ ] **Step 1: Write failing tests** — `TestApplyDryRunEqualsDiff`; `TestApplyExit4WhenSkipped`; `TestApplyNothingExit0`; `TestApplyNonTTYNeedsYes`; `TestApplyInterruptExit130`; `TestDiffExitCode3`; `TestApplyJSONRedacted`; `TestRmPrintsUndo`; `TestUndoConfigPartialConflictMessage`; `TestApplyErrorQuotingFileIsRedacted` (malformed file containing a concatenated token in the failing line → error masks it).
- [ ] **Step 2: Run** `go test ./internal/cli/ -run Config` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: cairn config diff, apply, rm and release`

---

### Task 9: JSON span editor with the §8.2 invariant (C3)

**Files:**
- Create: `internal/confighub/jsonedit/jsonedit.go`, `invariant.go`
- Test: `internal/confighub/jsonedit/jsonedit_test.go`, `testdata/*.json`

**Interfaces:**
- Produces:
  - Paths are JSON pointers (`/mcpServers/github`, `/hooks/Notification`); `var ErrMalformed` (comments, trailing commas, duplicate keys at any depth, not an object at the root, invalid UTF-8 — "JSONC is not guessed at"), `var ErrNotFound`.
  - `func Get(doc []byte, ptr string) (raw []byte, ok bool, err error)` — the exact bytes of the value.
  - `func Set(doc []byte, ptr string, value []byte) ([]byte, error)` — replaces the member's value span, or inserts the member last in its object (creating missing intermediate objects) with indentation inferred from the sibling members (else 2 spaces), the file's line ending, and the comma handled; an empty doc becomes `{\n  …\n}\n`.
  - `func Delete(doc []byte, ptr string) ([]byte, error)` — removes the member and its comma and the line it stood on.
  - `func AppendElem(doc []byte, ptr string, value []byte) ([]byte, error)`; `func FindElem(doc []byte, ptr, valueHash string) (int, bool, error)` (element by `ValueHash` of its canonical JSON, never by index); `func DeleteElem(doc []byte, ptr, valueHash string) ([]byte, error)`.
  - `func Check(before, after []byte, owned []string) error` — both parse; every path not under an `owned` pointer is deep-equal; bytes outside the edited span identical (span recorded by the editor in `type Edit struct{ Out []byte; Start, OldEnd, NewEnd int }`; all editor functions have `…Edit` variants returning `Edit`).
- Consumes: Task 3 (`ValueHash`, `CanonicalJSON`).

- [ ] **Step 1: Write failing tests** — `TestSetReplaceInsertCreateTable` (2-space, 4-space, tab, CRLF, minified docs; Unicode keys; key order kept); `TestDeleteMemberCommaHandled` (first, middle, last, only member); `TestElemByValueHash` (user inserted elements before/after ours → found and removed, theirs untouched); `TestJSONRefusesJSONCAndDuplicateKeys` (Review Focus 1: `// c`, `/* c */`, trailing comma, duplicate key nested → `ErrMalformed`, nothing written); `TestCheckCatchesForeignChange`; `FuzzJSONEditInvariant` (Review Focus 1: seed corpus with BOM, CRLF, nested arrays, unknown keys, Unicode keys; for every valid doc and every owned pointer `Set`/`Delete` output passes `Check` and parses); `TestLargeDocLinear` (8 MiB doc edit < 1 s, gated by `CAIRN_PERF`, skipped under `-race`).
- [ ] **Step 2: Run** `go test ./internal/confighub/jsonedit/` — Expected: FAIL.
- [ ] **Step 3: Implement** over `json.Decoder.Token` with `InputOffset` to record each member's key start and value end; duplicate detection per object.
- [ ] **Step 4: Run** `go test -race ./internal/confighub/jsonedit/ && go test -run xxx -fuzz FuzzJSONEditInvariant -fuzztime 30s ./internal/confighub/jsonedit/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub JSON span editor with ownership invariant`

---

### Task 10: TOML table and top-level-key editor with the §8.2 invariant (C3)

**Files:**
- Create: `internal/confighub/tomledit/tomledit.go`, `invariant.go`
- Modify: `internal/confighub/remove.go` (`config rm` edits `hub.toml` through `tomledit.DeleteTable`)
- Test: `internal/confighub/tomledit/tomledit_test.go`, `testdata/*.toml`

**Interfaces:**
- Produces:
  - Paths are dotted TOML paths (`mcp_servers.github`, `model_reasoning_effort`); quoted segments supported (`mcp_servers."my.server"`).
  - `type NotSurgical struct{ Line int; Why string }` (error: `cannot edit surgically (line N)`); `var ErrMalformed`.
  - `func GetTable(doc []byte, path string) (span []byte, ok bool, err error)` — the contiguous run: the `[path]` header line through every following `[path.*]` sub-table, up to the next header that is not below `path` (comments directly above the next header stay with it).
  - `func SetTable(doc []byte, path string, body []byte) ([]byte, error)` — replace the run or append at the end after one blank line; `func DeleteTable(doc []byte, path string) ([]byte, error)`.
  - `func SetTopKey(doc []byte, key string, valueTOML []byte) ([]byte, error)` / `DeleteTopKey` — a top-level key line (multi-line arrays and `"""` strings spanned), inserted after the last top-level key, before the first header.
  - Refusals (`NotSurgical`): the path also defined inline (`mcp_servers = { github = … }`), by dotted keys elsewhere (`mcp_servers.github.command = …`), as an array of tables, or split into non-contiguous runs.
  - `func RenderTable(path string, v map[string]any, order []string) ([]byte, error)` — `go-toml/v2` encoder with `SetTablesInline(true)` for one table's body in the given key order.
  - `func Check(before, after []byte, owned []string) error` — `go-toml/v2` unmarshal both into `map[string]any`, delete owned paths, `reflect.DeepEqual`; bytes outside the span identical.
  - Line endings and BOM of the document reproduced.
- Consumes: Task 3.

- [ ] **Step 1: Write failing tests** — `TestSetTableReplaceAppendKeepsComments`; `TestSubTablesMoveWithTable` (`[mcp_servers.github.env]`); `TestTopKeyBeforeFirstHeader`; `TestMultilineValuesSpanned`; `TestTOMLInlineOrDottedTableNotSurgical` (Review Focus 1: inline table, dotted keys, array of tables, split run → `NotSurgical` with the line); `TestCodexUnknownKeysAndTrustTablesUntouched` (`[projects."/x"] trust_level` and `hooks.state` bytes identical); `TestCRLFAndBOM`; `FuzzTOMLEditInvariant` (Review Focus 1: any parseable doc, any owned table/key → output parses and passes `Check`); `TestRmEditsHubTomlSurgically` (comments elsewhere in `hub.toml` kept).
- [ ] **Step 2: Run** `go test ./internal/confighub/tomledit/` — Expected: FAIL.
- [ ] **Step 3: Implement** a line scanner that tracks headers, multi-line strings and arrays (enough of TOML's lexical grammar to find line kinds; values are never re-encoded).
- [ ] **Step 4: Run** `go test -race ./internal/confighub/... && go test -run xxx -fuzz FuzzTOMLEditInvariant -fuzztime 30s ./internal/confighub/tomledit/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub TOML table editor with ownership invariant`

---

### Task 11: Structured entries, secret references and `config exec` — C3 ships

**Files:**
- Create: `internal/confighub/exec.go`
- Modify: `internal/confighub/render.go` (entry values, references), `apply.go` (entry steps), `undo.go` (entry inverse), `secrets.go` (`Resolve`), `internal/cli/confighub_apply.go` (`config exec`)
- Test: `internal/confighub/entries_test.go`, `exec_test.go`, `internal/cli/confighub_exec_test.go`

**Interfaces:**
- Produces:
  - Entry targets wired for Codex `config.toml` (`[mcp_servers.<id>]` table, settings as top-level keys or whole tables; a nested setting path → `NotSurgical` skip), agy `G/mcp_config.json` `/mcpServers/<id>`, agy `settings.json`, Claude `C/settings.json` (settings as `/<key>`); malformed or `NotSurgical` → that rendering skipped with state `malformed` and the reason, others proceed.
  - References: `EnvRefs = "native"` → Claude `"${NAME}"` (`prefix` prepended: `"Bearer ${NAME}"`), Codex `env_vars = [NAME]` / `bearer_token_env_var = NAME` (only an `Authorization` header with prefix `Bearer `); `EnvRefs = "wrapper"` or any `secret_cmd` → the server is rendered as `command = <cairn abs path>`, `args = ["config", "exec", "<item>", "--", <command>, <args>...]`, env holding non-secret literals only. A `url` server whose header needs a reference the target cannot expand natively → `unsupported` ("no target format can carry a secret command for an http server; use an env reference on a tool that expands it"). `var cairnPath = func() (string, error)` (test seam; `os.Executable` + `EvalSymlinks`).
  - `func ResolveRefs(ctx context.Context, e Env, vals map[string]Value) (map[string]string, error)` — env lookup via `e.Getenv` (missing → error naming the variable); `secret_cmd`: argv, no shell, 10 s, process group killed, stdout with one trailing newline trimmed, stderr discarded; errors never contain output.
  - `func Exec(ctx context.Context, h Hub, ref Ref, argv []string, trusted func(Item, string) (bool, error)) error` — argv after `--` must equal the item's `command`+`args`, else refused; `trusted(item, tool)` false → refused "changed since approval; run cairn config trust <item>" (this task's CLI passes an always-true func; Task 12 passes the `trust.json` check); resolved values added to the environment; `syscall.Exec` through a seam `var execve = syscall.Exec`.
  - CLI `cairn config exec <item> -- argv` (no `--json`).
- Consumes: Tasks 7, 9, 10, 1 (`Value`).

- [ ] **Step 1: Write failing tests** — `TestEntryApplyCodexMCPTable` (golden after-bytes; comments and `[projects]` untouched); `TestEntryApplyClaudeSettingsKeepsUnknownKeys`; `TestEntryApplyAgyMCP`; `TestEntryEditedAndConflict` (user's own `mcp_servers.github` without inventory → `conflict`); `TestEntryUndoAfterToolChangedUnrelatedKey` (tool adds `[projects."/p"]` after apply → undo removes only our table); `TestReferencesNeverRenderedOrOnArgv` (Review Focus 4: rendered files, `--json`, ops and the fake server's argv contain the variable name, never its value; `secret_cmd` output absent from every file); `TestWrapperWhenEnvRefsUnverified`; `TestHTTPSecretCmdUnsupported`; `TestExecResolvesAndExecs` (seam records env and argv); `TestExecRefusesDifferentArgv`; `TestExecMissingEnvNamesVariable`; `TestSecretCmdTimeoutKilled`.
- [ ] **Step 2: Run** `go test ./internal/confighub/ ./internal/cli/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/... ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub JSON and TOML entries, secret references and config exec`

---

### Task 12: Trust for executable items, hooks and executable settings (C4)

**Files:**
- Create: `internal/confighub/trust.go`, `internal/cli/confighub_trust.go`
- Modify: `internal/confighub/plan.go` (`untrusted`), `apply.go` (trust phase), `render.go` (hooks), `exec.go` (real trust check)
- Test: `internal/confighub/trust_test.go`, `hooks_test.go`, `internal/cli/confighub_trust_test.go`

**Interfaces:**
- Produces:
  - `type TrustStore struct{ Root fsx.Root; Path string }` (`<State>/confighub/trust.json`, 0600, `{"version":1,"items":{"<layer>:<ref>@<tool>":"<sha256>"}}`); `func (t TrustStore) Trusted(key, hash string) (bool, error)`; `func (t TrustStore) Set(key, hash string) error` / `Delete(key string) error` (callers hold the confighub lock); `func TrustKey(it Item, tool string) string`; `func TrustHash(v []byte) string`.
  - Plan: an executable step (`Item.Executable(ds.ExecKeys)`) whose `TrustHash(RenderTrustValue(...))` is not in the store → `untrusted`, `Fix = cairn config trust <item>`; never written.
  - Apply phase 1: for each untrusted step on a terminal, `Approver.Trust` shows the exact argv (one element per line, `ui.SafeLine` each, values of env as names only) and the target path; yes → recorded in phase 2 under the lock together with the write; `--yes` never approves; non-terminal → stays `untrusted`, exit 4.
  - Hooks: Claude `C/settings.json` element of `/hooks/<Event>` = `{"matcher": M, "hooks": [{"type":"command","command": <argv shell-quoted, single-quote style>}]}` (owned by value hash); agy `G/hooks.json` member `/<id>`; Codex `unsupported`. Settings whose value contains an `exec_keys` path are executable.
  - CLI: `cairn config trust <item>` (shows, asks, records; history event `config.trust` with `trust.json` before/after), `cairn config untrust <item>`, `cairn config trust ls [--json]` (key, hash prefix, current/stale).
- Consumes: Tasks 3, 7, 9, 11.

- [ ] **Step 1: Write failing tests** — `TestTrustHashChangesOnAnyField` (table: argv element, env name added, url, event, matcher, plugin source, marketplace, target path); `TestHashHoldsEnvNamesNotValues` (the value of a referenced variable at apply time never changes the hash; renaming the variable does); `TestRenamedItemNeedsNewTrust` (Review Focus 6); `TestApplyYesNeverApproves` (Review Focus 6: `--yes` on a pipe → `untrusted`, exit 4, nothing written for it); `TestTrustPromptShowsArgvAndPath`; `TestLockNotHeldDuringTrustPrompt`; `TestClaudeHookElementByValueHash` (user hooks before/after ours untouched; removal finds ours after the user reordered); `TestStatusLineCommandIsExecutable`; `TestExecRefusesChangedSinceApproval`; `TestTrustFile0600AndUndo`.
- [ ] **Step 2: Run** `go test ./internal/confighub/ ./internal/cli/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/ ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub trust for executable items, hooks and executable settings`

---

### Task 13: Native targets (Claude MCP, plugins), read-back, raced and running-tool scan — C4 ships

**Files:**
- Create: `internal/confighub/native.go`, `internal/agents/testtool/native.go`
- Modify: `internal/confighub/apply.go`, `undo.go`, `remove.go`, `internal/agents/testtool/testtool.go` (doc), `internal/confighub/main_test.go` and `internal/cli/agents_tmux_test.go` (`TestMain` dispatch to the fake)
- Test: `internal/confighub/native_test.go`, `internal/agents/testtool/native_test.go`

**Interfaces:**
- Produces:
  - `Op` gains `Native *NativeOp "native,omitempty"`; `type NativeOp struct{ Tool, ID, Scope string; BeforeValue json.RawMessage "before_value,omitempty"; BeforeExists bool }` — `BeforeValue` is a cairn rendering (references only) and is stored only when `index.Redact` leaves it unchanged; otherwise undo of that target is refused with the fix `cairn config apply`.
  - `func RunNative(ctx context.Context, e Env, argv []string, dir string) ([]byte, error)` — argv from the descriptor templates (`{id}`, `{json}`, `{scope}`), no shell, cwd a fresh temp dir (project root for project scope), env `PATH`, `HOME`, `LANG` plus `CLAUDE_CONFIG_DIR`/`CODEX_HOME` when set, 30 s, process group killed on timeout, output redacted in errors.
  - Native step: update = `remove` + `add`; failed `add` → re-`add` the before value and the target reported `native-mismatch`; then read back (`ReadBack` base/path/key, ≤ 8 MiB, `home` base read-only) and require `ValueHash` = desired, else `native-mismatch`. Plugins: `plugin install|enable|disable` argv per tool, read back from the tool's plugin state file named in the descriptor (Codex plugin targets ship disabled, U).
  - `var runningTools = func(binaries []string) ([]string, error)` — scans `/proc/*/exe` and `comm`; on error returns a warning only. Apply names running tools whose `rewritten_by_tool` files are in the plan (`codex is running and may rewrite config.toml`) and continues; a post-write read-back that differs → `raced`.
  - Fake tools: `func testtool.WriteNative(t testing.TB, dir, name string) string` writes `<dir>/<name>`, a sh script that re-executes the test binary with `CAIRN_TESTTOOL=<name>`; `func testtool.MaybeRun()` (called first in `TestMain`) implements `claude mcp add-json <name> <json> --scope user|local`, `claude mcp remove <name> --scope …`, `claude|agy plugin install|enable|disable`, `codex mcp list --json`, each editing files under `$HOME`/`$CLAUDE_CONFIG_DIR` and appending argv to `<dir>/<name>.log`; mode file `<dir>/<name>.mode`: `fail-add`, `hang`, `rewrite` (rewrites `config.toml`/`settings.json` with an extra key while running).
- Consumes: Tasks 7, 11, 12, `testtool`.

- [ ] **Step 1: Write failing tests** — `TestNativeAddReadBackInSync`; `TestNativeUpdateRemoveThenAdd` (log order); `TestNativeAddFailsReAddsBefore` (Review Focus 2: `fail-add` → before value back, `native-mismatch`); `TestNativeInterruptBetweenRemoveAndAdd` (ctx cancelled after `remove` → the before value is re-added before returning); `TestNativeTimeoutKillsGroup` (`hang`, returns < 31 s with a 200 ms test timeout seam); `TestNativeArgvHoldsReferencesOnly`; `TestNativeRewriteDuringApplyRaced` (Review Focus 2: `rewrite` mode → `raced`, next status shows the truth); `TestRunningToolScanFailureWarnsOnly`; `TestClaudeJSONTooLargeIsSkipped` (8 MiB + 1 `~/.claude.json` → `too-large`, no write attempted); `TestNativeUndo`; `TestPluginEnableDisable`; testtool: `TestFakeClaudeMcpAddJSON`.
- [ ] **Step 2: Run** `go test ./internal/confighub/ ./internal/agents/testtool/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/ ./internal/agents/... ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub native targets for MCP and plugins with read-back`

---

### Task 14: Adopt, capture back and cross-tool drift — C5 ships

**Files:**
- Create: `internal/confighub/adopt.go`, `drift.go`, `internal/cli/confighub_adopt.go`
- Test: `internal/confighub/adopt_test.go`, `drift_test.go`, `internal/cli/confighub_adopt_test.go`

**Interfaces:**
- Produces:
  - `type Found struct{ Tool, Kind, ID, Path, Key, Verdict, Detail string; Executable bool; Value any; Bytes []byte }`; verdicts exactly `can adopt`, `already managed`, `literal secret`, `executable`, `conflict`, `unsupported`, `malformed`.
  - `func Scan(ctx context.Context, h Hub, f Filter) ([]Found, []Skipped, error)` — read only, every enabled descriptor location of the chosen tools, ≤ 8 MiB per file, ≤ 2 000 entries, skill dirs depth ≤ 4, no symlink followed, of `~/.claude.json` only `/mcpServers`; starts no process; `literal secret` detail = the env var name to export, never the value; `conflict` = same id, different value in two tools.
  - `type Choice struct{ Tool, Ref string; Approve bool }`; `func Adopt(ctx context.Context, h Hub, found []Found, cs []Choice, hs history.Store) (Result, error)` — under the confighub lock: hub source created with `CreateExclusiveBeneath` below `<Config>/hub` (item appended to `hub.toml` with `tomledit.SetTable`; an existing hub item of that id → `conflict`), ownership `hub-adopted` of the current bytes, trust recorded only when `Approve` (set only by a terminal acceptance that showed the item in full); one event `config.adopt`; no tool file opened for writing. A hand-written context file is adopted whole as section `<tool>-<scope>` (`file` ownership).
  - Capture back: `func CaptureBack(ctx context.Context, h Hub, path string, hs history.Store) (Result, error)` — an `edited` block, file, skill dir or entry becomes the source (hub file rewritten, inventory hash updated); refused for non-1:1 mappings (Codex folded rules, a shared `AGENTS.md` block).
  - `type DriftReport struct{ Sections []SectionDrift; Projects []ProjectDrift }` with unified diffs (redacted); `func Drift(ctx context.Context, h Hub) (DriftReport, error)` — (a) shared sections whose rendered copies differ between tools; (b) per project, unmanaged context files of different tools whose normalised text differs, unless one only imports the other (`@AGENTS.md`), Claude `@path` imports followed when reading (depth ≤ 5, inside the project or home; past the limit → warning, comparison continues).
  - CLI: `cairn config adopt [--tool T] [--project P] [--item tool:kind.id]... [--show tool:kind.id] [--yes] [--json]` (asks per item on a terminal; `--yes` accepts `--item`s but never approves executables, which become `untrusted`), `cairn config adopt --from <path>`, `cairn config drift [--json] [--exit-code]`.
- Consumes: Tasks 2–3, 7, 9–12.

- [ ] **Step 1: Write failing tests** — `TestAdoptThenDiffEmpty` (spec §10 invariant: every adopted item `in-sync`, all tool files byte- and mtime-identical); `TestScanStartsNoProcess`; `TestScanClaudeJSONOnlyMcpServers`; `TestAdoptLiteralSecretVerdictPrintsNameOnly` (Review Focus 4: stdout, `--json` and `--show` hold the name, never the concatenated value); `TestAdoptConflictNeedsItemChoice`; `TestAdoptYesDoesNotTrustExecutables`; `TestAdoptExistingHubIDConflict`; `TestAdoptHandWrittenContextWhole`; `TestScanSymlinkNotFollowed`; `TestScanLimits` (2 001 entries, depth 5); `TestCaptureBackEditedBlock`; `TestCaptureBackRefusedForFoldedRules`; `TestDriftSharedSectionDiffers`; `TestDriftImportOnlyIsLinked`; `TestDriftImportDepthLimitWarns`; `TestDriftExitCode3`.
- [ ] **Step 2: Run** `go test ./internal/confighub/ ./internal/cli/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/ ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: cairn config adopt, capture back and drift`

---

### Task 15: Projects — overrides, project-scope targets, repo proposals, follow roots (C6)

**Files:**
- Create: `internal/confighub/project.go`
- Modify: `internal/confighub/hub.go` (layers `project`, `repo`), `resolve.go` (`follow_roots`), `plan.go` (`tracked_by_git`, `proposed`), `apply.go` (per-tracked-file confirmation), `trust.go` (`--from-repo`), `internal/cli/confighub*.go` (`--project`)
- Test: `internal/confighub/project_test.go`, `internal/cli/confighub_project_test.go`

**Interfaces:**
- Produces:
  - Layers: `project` = `<Config>/hub/projects/<project-id>.toml`, `repo` = `<project root>/.cairn.toml` table `[hub]` (read with `ReadFileBeneath`, ≤ 1 MiB); items of both have `Scope = "project:<id>"`; resolution order user → profile → project → repo, whole-item replacement as in Task 1.
  - Repo items: state `proposed` until trusted; `cairn config trust <item> --from-repo` shows the whole repo `.cairn.toml` and records the item with a hash that includes `task.SetupHash(file bytes)`; non-executable repo sections/rules render once the repo file itself is trusted in the existing R8 store (`task.TrustStore` at `trustStore(d)`, keyed by project and `SetupHash`).
  - Project targets (descriptor `scope = "project"`, base `{repo}` = the project root resolved once); `func TrackedByGit(ctx context.Context, root, rel string) (bool, error)` (`git ls-files --error-unmatch -- <rel>`, read-only env, 10 s; git missing → false + warning); apply asks once per tracked file (`--yes` accepts).
  - `follow_roots`: a symlink below a base whose resolved target lies inside a `confighub.follow_roots` entry is written as the real file below that root (`*Beneath` relative to the follow root; the link stays); `HistoryBases` include follow roots; a link outside every follow root stays `symlinked` with the fix `add <root> to confighub.follow_roots`.
- Consumes: Tasks 1–3, 7, 12, `task.TrustStore`, `task.SetupHash`, `workspace.Project`.

- [ ] **Step 1: Write failing tests** — `TestProjectOverrideReplacesItem`; `TestProjectContextBlockInRepo`; `TestTrackedByGitLabelAndConfirmOnce` (temp git repo, isolated git env; `tracked_by_git: true` in JSON); `TestTrackedByGitMissingGitWarnsContinues`; `TestRepoProposalNeverRenderedUntilTrusted` (Review Focus 6: repo proposing an MCP server and a hook → `proposed`, `apply --yes` writes nothing for them); `TestRepoTrustHashIncludesFile` (one byte changed in `.cairn.toml` → `proposed` again); `TestRepoNonExecutableRendersAfterFileTrusted`; `TestFollowRootWritesRealFileKeepsLink` (Review Focus 5: stow tree, link kept, real file changed, undo restores it); `TestLinkOutsideFollowRootsSkipped`; `TestSharedAgentsMDStatusListsBoth`.
- [ ] **Step 2: Run** `go test ./internal/confighub/ ./internal/cli/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/confighub/ ./internal/cli/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat: confighub project overrides, repo proposals and follow roots`

---

### Task 16: End-to-end flow, performance targets, guide and program status

**Files:**
- Create: `internal/e2e/confighub_e2e_test.go`, `internal/confighub/perf_test.go`, `internal/confighub/race_on_test.go`, `race_off_test.go`, `docs/guide/config.md`
- Modify: `docs/program.md` (project 4 row), `justfile` (`perf` adds `./internal/confighub/` and `-run ConfighubLarge`), `README.md` (one line linking the guide)
- Test: as created

**Interfaces:**
- Produces:
  - e2e (`//go:build e2e`, temp HOME/XDG, PATH with fake `claude`/`codex` only via `testtool.WriteNative`, no tmux, a user descriptor override in the fake `<Config>/hub/targets/claude.toml` enabling the (U) native user-MCP target): `TestConfighubFlow` — `config init` → `config adopt --tool claude --tool codex --yes` on a fake setup (CLAUDE.md, a skill, Codex `[mcp_servers.x]`) → `config diff` empty → add `[mcp.srv]` with `command` and an env reference → `config apply --yes` leaves it `untrusted` (exit 4) → `config trust mcp.srv` answered `y` on a pseudo-terminal (e2e helper `runOnPTY` opens `/dev/ptmx` with `x/sys/unix` `TIOCSPTLCK`/`TIOCGPTN`; skipped when unavailable) → `config apply --yes` writes the Codex table and runs the fake `claude mcp add-json` → `config status` all `in-sync` → hand-edit the CLAUDE.md block → `edited` → `config adopt --from <CLAUDE.md>` → `in-sync` → `cairn undo` restores the pre-capture state; every stdout/stderr byte checked for the concatenated planted token (absent).
  - `TestConfighubLarge` (e2e, `CAIRN_PERF`): 200 items × 3 tools.
  - Perf (gated per Global Constraints): `TestPerfStatus200x3` (< 300 ms), `TestPerfNoopApply` (< 500 ms), `TestPerfReadersStartNoProcess` (status, diff, drift, unaccepted adopt: `Runner` call count 0 — runs always, not gated).
  - `docs/guide/config.md` (≤ 2 pages, the §3a table first): hub layout and layers, kinds, `env`/`secret_cmd` references and `config exec`, states table with fixes, trust and `--yes`, adopt and capture back, drift, undo, follow roots for stowed dotfiles, the one line to source `hub.conf` from `tmux.conf` and to load `hub.lua` from `init.lua`, registering the knowledge MCP server as a hub item (`[mcp.cairn-knowledge] command = "cairn"`, `args = ["knowledge", "mcp"]`), the unverified targets list and how to enable one with a descriptor override.
  - `docs/program.md`: project 4 status `building: C1–C6 implemented (hub, files and blocks, JSON/TOML entries, trust and native targets, adopt and drift, projects); verified targets only, unverified ones disabled until checked`.
- Consumes: Tasks 1–15.

- [ ] **Step 1: Write failing tests** — the e2e tests and perf tests above.
- [ ] **Step 2: Run** `go test -tags e2e ./internal/e2e/ -run Confighub` — Expected: FAIL only where a gap is found; fix the gap in the owning package with a unit test first.
- [ ] **Step 3: Implement** the guide, program row, justfile and README line.
- [ ] **Step 4: Run** `go test -race ./... && go test -tags e2e ./internal/e2e/ && CAIRN_PERF=1 go test -count=1 -run 'Perf|ConfighubLarge' ./internal/confighub/ && golangci-lint run ./...` — Expected: all PASS, lint clean, `go.mod` unchanged, no file outside `t.TempDir()` touched (`git status` clean apart from the plan's files), no tmux socket left.
- [ ] **Step 5: Commit** `feat: confighub e2e flow, performance targets, guide and program status`

---

## Self-review

- Spec coverage: §1–2 goals: G1 T3/T7/T11/T13, G2 T3/T7 (edited/conflict, `--overwrite`), G3 T14, G4 T1/T11/T14, G5 T12/T15, G6 T5/T7, G7 T2. §3 anti-goals: no write of `~/.claude.json` (T13 native only, read-only `home` base), never approving on a tool's behalf (descriptor has no such targets; T10 test keeps `trust_level`/`hooks.state` bytes), no symlink following / chmod / repair (T2, T7, T9–T10). §3a T4/T7/T8/T14. §4 T1 (kinds, ids, executable). §5 T1 (layers, config keys), T5 (managed.json 0600, lock), T12 (trust.json), T2 (descriptors). §6 T1, T3 (sections), T15 (project, repo layers), T4 (explain). §7 T2 (table, U disabled, exec keys, context_max_bytes warning T3), T3 (shapes, shared AGENTS.md). §8.1 T5 (inventory Key, classes), T3 (normalised hashes, created-file comment), T9/T12 (array element by value hash). §8.2 T6/T9/T10. §8.3 T7 (lock, CAS, write, verify, one event, ops, per-entry undo), T13 (native, raced). §9 T3 (states), T7 (rm/release/orphans), T14 (drift, capture back). §10 T14. §11 T1, T11, T5 (history show). §12 T12, T15. §13 T4, T8, T11, T12, T14, Go API `Load`, `BuildPlan` (= `Plan(ctx, Hub, Filter)`), `Apply`, `Scan`+`Adopt`, `Drift`. §14 T2 (confinement, limits), T6 (output validation), T15 (follow roots), T5 (history bases). §15 T4. §16 tests distributed; fake tools T13; e2e T16. §17: items 1 T6/T7, 2 T6, 3 T2/T15, 4 T2/T7, 5 T7/T13, 6 T9/T10, 7 T2/T13/T14, 8 T4 (untested version) and T2 (descriptor override), 9 T1/T11/T14, 10 T12/T15, 11 T14/T3. §19 C1 = T1–T4, C2 = T5–T8, C3 = T9–T11, C4 = T12–T13, C5 = T14, C6 = T15, plus T16.
- Rulings (spec is binding; these fill gaps it leaves to the builder or resolve contradictions with existing code and the knowledge-review lessons):
  - One plan for C1–C6 (as requested) instead of one per milestone (§19); each milestone ends in a shippable task.
  - §8.3 says apply takes the lock and then builds the plan; to keep locks off prompts, apply builds and shows the plan unlocked, asks, then takes the lock, rebuilds and compare-and-swaps every file against the bytes the user saw — a file that changed in between is skipped `changed` (exit 4). Same effect, no lock across a prompt.
  - `cairn trust` (§12, R8) does not exist as a command; the existing R8 store is `task.TrustStore` (per project, `SetupHash` of `.cairn.toml`). "Repo file trusted" means that store holds the file's current hash; `config trust --from-repo` records it there after showing the whole file (one trust per file, like direnv).
  - §10 lets `adopt --yes` accept executable items, which "also approves" them, while §12 says `--yes` never approves: adopt `--yes` adopts executables without trust (they show `untrusted`); trust comes only from a terminal acceptance that showed them in full. Adopt writes no tool file, so nothing runs meanwhile.
  - Setting item ids are the tool's own top-level key names (`statusLine`), exempt from the lowercase id rule, one item per top-level key; nested setting paths in TOML targets are `cannot edit surgically` (§8.2 edits only whole tables or top-level keys).
  - §11 wrapper cannot carry a header into an HTTP connection: a `url` server needing a reference its target cannot expand natively is `unsupported` with a fix, never rendered with a value.
  - Native undo needs the previous value: a native op stores the prior cairn rendering (references only, verified unchanged by `index.Redact`), which is not a secret value; otherwise undo of that target is refused.
  - Items removed from the hub: their non-adopted output is planned as removal (declarative, shown in the diff first); adopted output is released. A missing `hub.toml` with managed output refuses, so a deleted hub never wipes tool files.
  - `inventory.Entry` gains only `Key`; the item key is stored in the existing `Policy` field and the ownership mode follows from `Class`/`Key`. `Save` keeps writing 0644 for host; confighub uses the new `SavePerm(…, 0o600)` (§5).
  - `history` partial undo: per-entry conflicts are reported in a `PartialError` after the rest is undone, and the undo event is recorded (§8.3 "conflict for that target only").
  - There is no generated tmux `cairn.conf` and no top-level `cairn uninstall` yet: the tmux snippet is written to `<Config>/tmux/hub.conf` and the guide shows the one `source-file -q` line (as §7 already does for nvim); `config rm` is the per-item removal `cairn uninstall` will call when it exists.
  - The `cairn config exec` wrapper is rendered with cairn's absolute path (`os.Executable`), because tools launched from a desktop may not have cairn on `PATH`; doctor's states count shows such items `pending` after cairn moves.
  - Claude hook commands are argv in the hub and rendered as one single-quoted shell string (Claude takes a command string); no other quoting is guessed.
  - Status `base-missing` is added to §9's skip states: a tool whose directory does not exist is skipped, never created.
- Deferred on purpose (spec non-goals, §20): cloud sync, secret manager, GUI, generic hook events and settings schema, Gemini CLI/Cursor descriptors, a cairn-owned Claude plugin carrier, Codex project `.codex/config.toml` and Codex user hooks (unverified).
