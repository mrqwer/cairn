# Spec: cairn UX v2 — one home, legible conversations, few verbs

Status: **owner delegated all decisions 2026-12-12** ("на своё усмотрение… уровень Google/Meta… минимум хаоса,
максимум порядка, немного команд, учитывай notes vault") · Evidence: `.superpowers/research/owner-workflow.md`
(read it; section numbers below refer to it).

## 1. Intent

cairn must feel like a senior engineer's internal tool (k9s, lazygit, gh dash, Sapling `sl`, Linear):
one obvious entry point, keyboard-first, dense, consistent, calm, live. The owner works in tmux popups
(Alt+letter, fzf with preview, Enter = go there, Esc closes), nvim, and notes vault as the single source of
truth for plans and notes. Today cairn has 8 equal tabs, 122 CLI commands, 270 nameless conversations
and a light-indigo web page. Anti-goal: anything that adds steps to the owner's loop or a second place
to keep plans.

## 2. Principles (apply everywhere)

1. **One home.** `cairn` with no args = home. Admin screens are reachable, never in the way.
2. **Enter goes there.** In every list Enter performs the obvious "go": open project, resume conversation.
3. **One key map** on every view and surface (TUI and web): table in §4. No screen-local reuse of letters.
4. **`/` filters**, fzf-style, everywhere a list is shown (k9s/lazygit: letters stay keys, so typing a
   word never fires actions). The picker (`cairn ui --pick`, `cairn open` with no argument, the `M-p`
   popup line) starts in filter mode, so "M-p, b i, Enter" works; `Esc` leaves filter mode and letters
   are keys again. Each query word matches inside one field; ranked project id prefix > id substring/fuzzy
   > note/branch > conversation label, cursor on the best match. A row matched only through conversation
   labels (the `— unassigned` row always) lists just those conversations, so Enter resumes one.
   Preview pane toggles with `ctrl-/`.
5. **One row per item**, columns, aligned; ULIDs and paths only in detail/preview.
6. **Live**: auto-refresh (cairn records ~1 s, tmux on focus/2 s); no manual `r` needed (keep it).
7. **Quiet by default**: show problems, not "ok" walls; empty states offer the key, not a CLI line.
8. **Owner's palette** (§4.9 of research): bg as terminal, panel `#161616`, border `#353535`, text
   `#c5c7cb`, muted `#777d85`, accent `#7fa7bd`, ok `#8fc98a`, warn `#f6c177`, crit `#eb6f92`,
   selection `#303030` + bold `#e0e0e0`. Truecolor when supported, ANSI-16 fallback, `NO_COLOR` honoured.
9. **notes vault is read, never written** by the UI (except explicit existing knowledge features).

## 3. Home (TUI; web mirrors it)

```
 cairn · ● 2 waiting  ◐ 1 working  · drift 1 · doctor 1 crit · today: 2/3 MUST          17:42
 ▸ gateway     3/3  ● prod-highload 2m   ◐ commit-push 10s      main*  ↗ Gateway-Mesh
   accounting  4/4  · fix-salary 3h                              dev    ↗ Accounting-Report
   binai       5/5  —                                            main   ↗ BinAI-ML
 ──────────────────────────────────────── preview (ctrl-/) ───────────────────────────
 Сейчас: … (from the project's notes vault cockpit note)   Следующий шаг: …
 git: 3 files changed · last conversation: "довести до продакшна…" 2m ago
```
- Top strip (1 line): waiting/working counts, drift count, doctor problems, today's MUST progress from
  `~/notes/40_Journal/Dailies/<today>.md` (or `no daily → /day`), clock. Hidden parts when zero.
- One row per project in config order: id, windows live/total (a conversation's own `agent-*` window
  counts as the conversation, not as a window), up to 2 most relevant conversations (waiting first, then
  working, then most recent; label + age, state glyph) in a fixed-width column, then git branch+dirty of
  root and the note link marker right after it. Labels use the shared label function (name → title →
  purpose → tool).
- Conversations without a project sit under a final `— unassigned (n)` row, collapsed by default.
- The selection is kept by identity (kind + project id + conversation id or window key) across
  refreshes and re-sorts; every y/N question names the item (label, tool, project), never only a ULID.
- `l`/`→` expands a project in place into windows + all its conversations (tree); `h`/`←` collapses.
- Preview (toggle `ctrl-/`, default on when width ≥ 120): on the right from 160 columns (fzf style, list
  ~60%); below that directly under the last list row (no gap), taking the remaining height (a third when
  the list is long). Project → notes vault cockpit note callouts
  `Сейчас` / `Следующий шаг` (read-only parse of `> [!todo] Сейчас` and `> [!tip] Следующий шаг`), git
  short status, last conversation title; conversation → last 8 transcript lines (redacted, existing code),
  re-read with the records/tmux timers when the transcript's size or mtime changed.
- Popup use: `M-p` → `cairn ui --pick --popup` (home, filtering); Enter switches the tmux client and
  exits, for a project and for a conversation (resume, and `n u/c/i`, exit once the command succeeded).
  Full screen, resume and new conversation switch the client and the UI keeps running and refreshes.

## 4. Key map (identical in every view, TUI and web)

| Key | Action |
|---|---|
| `Enter` | go there: open/switch project, resume/jump conversation |
| `j k` `↓ ↑`, `g G`, `C-d C-u` | move |
| `/` | filter (fzf-style fuzzy); `Esc` clears it and leaves filter mode, second `Esc` closes (`--pick` starts in it) |
| `l →` / `h ←` | expand / collapse |
| `ctrl-/` | toggle preview |
| `n` then `u`/`c`/`i` | new conversation (claude/codex/agy) in the selected project (mirrors M-u/M-c/M-i) |
| `N` | open the project's notes vault note in `$EDITOR` (tmux popup/new window) |
| `r` | rename conversation |
| `a` | switch account of the selected conversation (prompt lists accounts) |
| `d` | archive (undoable) — asks `y/N` |
| `e` | edit project config |
| `:` or `ctrl-p` | command palette (every action "verb object" + its CLI on the right) |
| `?` | searchable help |
| `q` / `Esc` | back / close |
| `Space`, `x`, `m`, `*`, `o`, `u` | triage view only: select, clear the selection, move to project, toggle important / open, unarchive; there `Enter` in the filter keeps it and returns to the list |

Admin views (Host, History, Doctor, Settings, Agent config, Knowledge, Tasks) are opened from the palette
(`:doctor`, `:history` …) or `g`-jumps (`g d` doctor, `g h` history, `g t` tasks, `g k` knowledge,
`g c` config, `g s` settings, `g o` host, `g a` triage). They use the same layout rules (one row, filter, Enter = default
action, same keys). `1–8` and `[ ]` tab switching are removed.

## 5. Conversations made legible (prerequisite)

- Title = first user prompt (existing FirstPrompt, ≤ 60 chars, one line); last activity = transcript mtime.
- Import names from the owner's old registry `~/.local/share/ai-sessions.tsv` (93 rows; inspect format;
  match by native id; never overwrite a name set in cairn) — `cairn agents import` does it when the file
  exists, idempotent, recorded.
- Project assignment re-derived for every conversation from cwd against project root, `dirs` and window
  cwds (most specific wins), on import and as a one-off backfill.
- `cairn agents ls` default: newest first, columns NAME-or-TITLE · TOOL · PROJECT · STATE · AGE; `--all`
  shows archived; ID column only with `--ids` or `--json`. Empty-prompt conversations (no user message)
  are hidden by default (`--all` shows them).

## 6. CLI (fewer verbs; old ones stay as hidden aliases with a one-line deprecation note on stderr)

Daily, top-level: `cairn` (home), `cairn open [project]` (no arg → picker = home filtered), `cairn new
<tool>` (= agents new, project from cwd), `cairn ls` (projects table + per project last conversations;
`--agents` conversations only), `cairn find <words>` (conversations + notes vault knowledge, grouped),
`cairn status`, `cairn sync` (= up + apply; `--plan` shows only), `cairn doctor` (problems only; `--all`),
`cairn undo`, `cairn history`.
Nouns (singular): `cairn agent …` (alias `agents`), `cairn project …`, `cairn task …`, `cairn config …`,
`cairn host …`, `cairn account …` (alias `accounts`), `cairn note …` (alias `knowledge`).
Merges: `adopt` + `capture` → `project import <session>` (adopt behaviour; `--print` = capture);
`agents jump` + `agents resume` → `agent open`; `project resume` → `project unarchive`; `wip list` →
`wip ls`. Plumbing (`event`, `nvim`, `tmux`, `init`, `completion`) under `cairn system …`, hidden from the
main help; `--version` flag added. Help format: one-line summary, usage, flags, ≤ 3 examples; mechanism
prose moves to docs. Main `cairn --help` lists Daily first, then Nouns, then "More: cairn system --help".

## 7. Status line

`cairn status --tmux` prints `● 2 ◐ 1` in the palette colours (tmux `#[fg=…]` codes), empty when quiet,
< 50 ms (records only). Documented line to add beside the owner's existing quota script (do not replace it).

## 8. notes vault integration (read-only)

- Project config key `note = "~/notes/25_Projects/BinAI-ML.md"`; if absent, read `note` from
  `~/notes/99_System/system/project_registry.json` matching by `tmux_session` or id.
- `cairn doctor` warns when the registry and cairn configs disagree (session name, primary repo, missing
  project) — names the fix; never edits the registry.
- `knowledge.root` default stays; add documented option to point at the vault; exclude
  `90_Library_Repos`, `99_System/_trash`.

## 9. Web

Dark by default with the palette tokens and `JetBrains Mono, ui-monospace` stack; same home table + preview;
same key map (`:` palette, `?` help, filter-as-you-type); light only if `prefers-color-scheme: light` AND
`ui.web.theme = "auto"` (default `dark`). Remove the docked empty command log (show a toast instead).

## 10. Quality bar

- Golden frame tests updated for 80×24, 120×40, 200×50; every view uses the shared key map (a test
  asserts no view defines a letter that conflicts with §4).
- Performance: home renders < 100 ms with 10 projects / 300 conversations; status --tmux < 50 ms.
- All existing safety rules hold (web read-only refuses actions; destructive actions confirm).
- Docs: `docs/guide/ui.md` rewritten as a one-page cheat sheet; migration.md tmux table uses the new keys.

## 11. Builder's calls

Exact column widths/truncation, glyphs, palette entry names, refresh intervals within the stated
bounds, internal structure of view/ui packages.
