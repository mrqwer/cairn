// The keys (view.KeyMap): the same as the terminal UI.
import * as SCREENS from './screens.js';
import { navOf } from './nav.js';
import { FILTER, S, ids, loadJobs, loadState, store } from './core.js';
import { back, cycleTab, go } from './router.js';
import { PREVIEW, curRow, move, renderMain, scr, setCur, toggleOpen, togglePick } from './table.js';
import { OVER, closeOverlay, help, palette } from './palette.js';
import { act, curProject, moveTo, newTools, rename, targets, toast, toggleDock } from './commands.js';
import { switchAccount } from './accounts.js';
import { CONTROL_KEYS, controlKey } from './control.js';
// enter is Enter on the current row: the screen's enter(r) first (true
// when it took the row), else the table's conversation and window rows.
export function enter() {
  const r = curRow();
  if (!r || (scr().enter && scr().enter(r))) return;
  if (r.kind === 'conv') {
    if (r.conv.archived) act('agents.unarchive', { convs: r.conv.id }, [r.conv]);
    else act('agents.resume', { conv: r.conv.id }, [r.conv]);
  } else if (r.kind === 'window') act('ws.open', { project: r.project });
}
export function filterKey(e) {
  if (e.key === 'Escape') {
    e.preventDefault();
    if (FILTER.value) { FILTER.value = ''; S.filter = ''; renderMain(); } else FILTER.blur();
  } else if (e.key === 'Enter') { e.preventDefault(); FILTER.blur(); } else if (e.key === 'ArrowDown') { e.preventDefault(); move(1); } else if (e.key === 'ArrowUp') { e.preventDefault(); move(-1); }
}
// BUILTIN_JUMPS are the g keys that go to no screen of screens.js.
export const BUILTIN_JUMPS = { g: () => move(-1e9), d: () => act('doctor', {}),
  i: () => { go('#/'); setTimeout(() => { const n = document.querySelector('.need[data-conv]'); if (n) n.focus(); else toast('info', 'nobody needs you'); }, 150); },
  t: () => { location.href = '/tasks'; }, k: () => { location.href = '/knowledge'; }, s: () => { location.href = '/settings'; }, o: () => { location.href = '/host'; } };
// jumps are the screens' g jumps (nav.js), checked against the built-in ones.
export const jumps = () => navOf(SCREENS, S.data && S.data.modules, Object.keys(BUILTIN_JUMPS)).jumps;
export function onKey(e) {
  if (OVER) {
    if (e.key === 'Escape') { e.preventDefault(); closeOverlay(); return; }
    const primary = OVER.scrim.querySelector('.modal:not(.pal) footer .primary');
    if (e.key === 'Enter' && primary && !e.target.closest('button')) { e.preventDefault(); if (!primary.disabled) primary.click(); }
    return;
  }
  if (e.target.closest('input, textarea, select')) return;
  const k = e.key;
  if (S.prefix) {
    const pre = S.prefix;
    S.prefix = null;
    if (pre === 'g') {
      const j = jumps().find((x) => x.key === k);
      const to = BUILTIN_JUMPS[k] || (j && (() => go(j.hash)));
      if (to) { e.preventDefault(); to(); }
    } else if (pre === 'n') {
      const t = newTools().find(([key]) => key === k);
      const pid = curProject();
      if (t && pid) { e.preventDefault(); act('agents.new', { project: pid, tool: t[1] }); } else toast('warn', pid ? 'n: u claude · c codex · i agy' : 'select a project first');
    }
    return;
  }
  const ctrl = e.ctrlKey || e.metaKey;
  if (ctrl && k === 'p') { e.preventDefault(); palette(); return; }
  if (ctrl && k === '/') { e.preventDefault(); S.preview = !S.preview; store.setItem('cairn.preview', S.preview ? '1' : '0'); S.mainKey = ''; renderMain(); return; }
  if (ctrl && k === 'd') { e.preventDefault(); move(10); return; }
  if (ctrl && k === 'u') { e.preventDefault(); move(-10); return; }
  if (ctrl && k === 'l') { e.preventDefault(); loadState(); loadJobs(); return; }
  if (ctrl || e.altKey) return;
  const r = curRow();
  const ts = targets();
  const handlers = {
    j: () => move(1), ArrowDown: () => move(1), k: () => move(-1), ArrowUp: () => move(-1), G: () => move(1e9),
    g: () => { S.prefix = 'g'; }, n: () => { S.prefix = 'n'; },
    '/': () => { FILTER.focus(); FILTER.select(); }, Enter: enter,
    l: () => toggleOpen(r, true), ArrowRight: () => toggleOpen(r, true), h: () => collapse(r), ArrowLeft: () => collapse(r),
    N: () => { const p = curProject(); if (p) act('note.open', { project: p }); },
    r: () => { if (ts.length === 1) rename(ts[0]); },
    d: () => { const l = ts.filter((c) => !c.archived); if (l.length) act('agents.archive', { convs: ids(l) }, l); },
    m: () => { if (ts.length) moveTo(ts); },
    '*': () => { if (ts.length) act('agents.mark.important', { convs: ids(ts) }, ts); },
    o: () => { if (ts.length) act('agents.mark.open', { convs: ids(ts) }, ts); },
    u: () => { const a = ts.filter((c) => c.archived); if (a.length) act('agents.unarchive', { convs: ids(a) }, a); else toast('warn', 'nothing archived here: u unarchives an archived conversation'); },
    ' ': () => { if (r && r.conv && S.route.view !== 'home') { togglePick(r.conv.id); move(1); } },
    x: () => { S.picked.clear(); renderMain(); },
    a: () => { if (ts.length === 1 && ts[0].accounts) switchAccount(ts[0]); else if (ts.length === 1) toast('warn', ts[0].tool + ' has no accounts'); },
    e: () => { const p = curProject(); if (p) act('ws.edit', { project: p }); },
    ':': palette, '?': help, L: toggleDock,
    J: () => { if (PREVIEW) PREVIEW.scrollBy(0, 80); }, K: () => { if (PREVIEW) PREVIEW.scrollBy(0, -80); },
    q: back, Escape: () => { if (S.picked.size) { S.picked.clear(); renderMain(); } else if (S.filter) { FILTER.value = ''; S.filter = ''; renderMain(); } else back(); },
    Tab: () => cycleTab(e.shiftKey ? -1 : 1),
  };
  for (const c of CONTROL_KEYS) handlers[c] = () => controlKey(c, ts, curProject(), r);
  const fn = handlers[k];
  if (fn) { e.preventDefault(); fn(); }
}
export function collapse(r) {
  if (!r) return;
  if (r.child) { const parent = r.project ? 'p:' + r.project : 'g:unassigned'; S.open.delete(parent); renderMain(); setCur(parent, true); } else toggleOpen(r, false);
}
