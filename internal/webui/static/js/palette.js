// The overlays: dialogs, the question before a command, forms, the
// filtered pick list, the command palette, the context menu and the help.
import { DENSE, S, can, cap, h, hideTip, icon, iconBtn, ids, matches, replace, stateIcon, toggleDensity, toolMark } from './core.js';
import { go } from './router.js';
import { curRow, scr } from './table.js';
import { jumps } from './keys.js';
import { goEntries } from './nav.js';
import { act, actionIdOf, convObject, copyBtn, curProject, hintOf, moveTo, newTools, rename, targets, toggleDock, undoLast } from './commands.js';
import { addProject } from './settings.js';
import { addAccount, defaultAccount, newOn, switchAccount } from './accounts.js';
import { convActions, projectActions } from './control.js';

// actionsFor are the actions of the current row (or selection) and the
// global ones, as the palette and the context menu list them.
export function actionsFor() {
  const out = [];
  const add = (key, label, fn, cls, cli, ic) => out.push({ key, label, fn, cls, cli, icon: ic || ICON_OF[key] || 'chevR' });
  const r = curRow();
  const ts = targets();
  const pid = curProject();
  if (ts.length) {
    const live = ts.filter((c) => !c.archived), arch = ts.filter((c) => c.archived);
    if (ts.length === 1 && !ts[0].archived) add('Enter', 'resume · ' + convObject(ts), () => act('agents.resume', { conv: ts[0].id }, ts), '', 'cairn agent resume');
    if (ts.length === 1) add('r', 'rename · ' + convObject(ts), () => rename(ts[0]), '', 'cairn agent name');
    convActions(add, ts, 'restart');
    if (live.length) add('d', 'archive · ' + convObject(live), () => act('agents.archive', { convs: ids(live) }, live), 'danger', 'cairn agent archive');
    if (arch.length) add('u', 'unarchive · ' + convObject(arch), () => act('agents.unarchive', { convs: ids(arch) }, arch), '', 'cairn agent unarchive');
    convActions(add, ts, 'delete');
    if (ts.length === 1 && ts[0].accounts) add('a', 'continue on account… · ' + convObject(ts), () => switchAccount(ts[0]), '', 'cairn agent switch');
    add('m', 'move to project · ' + convObject(ts), () => moveTo(ts), '', 'cairn agent move');
    const allImp = ts.every((c) => c.important), allOpen = ts.every((c) => c.open);
    add('*', (allImp ? 'unmark important · ' : 'mark important · ') + convObject(ts), () => act('agents.mark.important', { convs: ids(ts) }, ts), '', 'cairn agent mark');
    add('o', (allOpen ? 'mark done · ' : 'mark open · ') + convObject(ts), () => act('agents.mark.open', { convs: ids(ts) }, ts), '', 'cairn agent mark');
  }
  if (scr().actions) scr().actions(r, add, pid);
  if (pid) {
    for (const [k, tool] of newTools()) add('n ' + k, 'new ' + tool + ' conversation · ' + pid, () => act('agents.new', { project: pid, tool }), '', 'cairn agent new ' + tool);
    if (cap('desk') && ((S.accounts && S.accounts.accounts) || []).length > 2) add('', 'new conversation on account… · ' + pid, () => newOn(pid), '', 'cairn agent new --account');
    projectActions(add, pid, r);
    add('N', 'edit notes · ' + pid, () => act('note.open', { project: pid }), '', 'cairn note ' + pid);
    add('e', 'edit project config · ' + pid, () => act('ws.edit', { project: pid }), '', 'cairn project edit ' + pid);
    add('', 'plan · ' + pid, () => act('ws.plan', { project: pid }), '', 'cairn sync ' + pid + ' --plan', 'plan');
    add('', 'apply · ' + pid, () => act('ws.apply', { project: pid }), 'danger', 'cairn sync ' + pid, 'apply');
    add('', 'clean empty conversations · ' + pid, () => act('agents.clean', { project: pid }), 'danger', 'cairn agent clean --project=' + pid, 'clean');
  }
  add('', 'undo the last change', undoLast, 'danger', 'cairn undo', 'undo');
  add('', 'sync every project (start what is missing)', () => act('ws.up', {}), 'danger', 'cairn sync', 'sync');
  for (const j of goEntries(jumps())) add(j.key, j.label, () => go(j.hash), '', '', j.icon);
  add('g d', 'doctor', () => act('doctor', {}), '', 'cairn doctor');
  add('L', 'toggle the Commands panel', toggleDock, '', '', 'term');
  add('?', 'help', help);
  // Rarely needed (spec v4): last.
  add('', 'add account', addAccount, '', 'cairn account add', 'user');
  if (pid) add('', 'default account · ' + pid, () => defaultAccount(pid), '', 'cairn account default', 'key');
  add('', 'clean empty conversations · everywhere', () => act('agents.clean', {}), 'danger', 'cairn agent clean', 'clean');
  add('', DENSE() ? 'comfortable rows' : 'compact rows', toggleDensity, '', '', DENSE() ? 'rows' : 'rowsTight');
  if (cap('desk')) {
    add('', 'add project (a folder)', addProject, '', '', 'folderPlus');
    if (ts.length === 1 && ts[0].live && !ts[0].hosted) add('', 'stop · ' + convObject(ts), () => act('agents.stop', { conv: ts[0].id }, ts), 'danger', '', 'stop');
    if (pid) add('', 'remove project · ' + pid, () => act('project.remove', { project: pid }), 'danger', '', 'x');
  }
  // What this server does not run is left out (cairn-desk: no tmux).
  return out.filter((x) => { const id = x.cli && actionIdOf(x.cli); return !id || can(id); });
}
// openAction adds "open project" (Enter) for pid: home and project screens.
export const openAction = (add, pid) => { if (can('ws.open')) add('Enter', 'open project · ' + pid, () => act('ws.open', { project: pid }), '', 'cairn open ' + pid); };
// ICON_OF is the icon of an action by its key.
export const ICON_OF = { Enter: 'play', r: 'pencil', X: 'sync', D: 'x', w: 'win', W: 'x', s: 'stop', a: 'key', m: 'move', '*': 'star', o: 'flag', d: 'archive', u: 'unarchive', 'n u': 'claude', 'n c': 'codex', 'n i': 'agy',
  N: 'note', e: 'sliders', 'g d': 'pulse', '?': 'help', L: 'term' };
// form asks for fields (a choice or a text with a pattern), then done(values).
export function form(title, fields, done, ic) {
  const inputs = fields.map((f) => f.choices ? h('select', { 'aria-label': f.label }, f.choices.map((c) => h('option', { value: c }, c)))
    : h('input', { 'aria-label': f.label, placeholder: f.placeholder || '', spellcheck: 'false', autocomplete: 'off' }));
  const err = h('p', { class: 'ferr crit', role: 'alert' });
  const ok = () => {
    const v = {};
    for (let i = 0; i < fields.length; i++) {
      v[fields[i].name] = inputs[i].value.trim();
      if (!v[fields[i].name] || (fields[i].pattern && !new RegExp(fields[i].pattern).test(v[fields[i].name]))) {
        err.textContent = fields[i].label + ': lowercase letters, digits, - and _';
        inputs[i].focus();
        return;
      }
    }
    closeOverlay(v);
  };
  const m = dialog(title, ic || 'plus', [h('div', { class: 'form' }, fields.map((f, i) => h('label', {}, h('span', {}, f.label), inputs[i], f.hint ? h('small', {}, f.hint) : null)), err)],
    [h('button', { class: 'btn', onclick: () => closeOverlay() }, 'Cancel', h('span', { class: 'kbd' }, 'Esc')), h('button', { class: 'btn primary', onclick: ok }, 'Continue', h('span', { class: 'kbd' }, 'Enter'))]);
  m.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); e.stopPropagation(); ok(); } });
  overlay(m, (v) => v && done(v));
  (inputs.find((i) => i.tagName === 'INPUT') || inputs[0]).focus();
}

export let OVER = null;
export function overlay(node, onclose) {
  closeOverlay();
  hideTip();
  const scrim = h('div', { class: 'scrim', onmousedown: (e) => { if (e.target === scrim) closeOverlay(); } }, node);
  OVER = { scrim, onclose, focus: document.activeElement };
  document.body.append(scrim);
}
export function closeOverlay(val) {
  if (!OVER) return;
  const o = OVER;
  OVER = null;
  o.scrim.remove();
  if (o.focus && o.focus.isConnected && o.focus.focus) o.focus.focus({ preventScroll: true });
  if (o.onclose) o.onclose(val);
}
// dialog is a centred modal: an icon and a title with a close button,
// the body, the buttons (secondary first, the primary last).
export function dialog(title, ic, body, buttons, cls) {
  return h('div', { class: 'modal ' + (cls || ''), role: 'dialog', 'aria-modal': 'true', 'aria-label': title },
    h('header', {}, h('span', { class: 'hic ' + (cls || '') }, icon(ic)), h('span', { class: 'ht' }, title), iconBtn('x', 'Close', () => closeOverlay(), 'Esc', 'sm close')),
    h('div', { class: 'mb' }, body), buttons ? h('footer', {}, buttons) : null);
}
export function confirmRun(doc, items) {
  return new Promise((resolve) => {
    const names = items && items.length ? h('ul', { class: 'names' }, items.slice(0, 8).map((c) => h('li', {}, stateIcon(c), h('span', { class: 'lab' }, c.label), toolMark(c.tool), h('span', { class: 'muted' }, c.project || 'unassigned'))),
      items.length > 8 ? h('li', { class: 'muted' }, '+' + (items.length - 8) + ' more') : null) : null;
    const slug = doc.confirmSlug ? h('input', { placeholder: doc.confirmSlug, 'aria-label': doc.confirmSlug, autocomplete: 'off', spellcheck: 'false' }) : null;
    const run = h('button', { class: 'btn ' + (doc.destructive ? 'danger primary' : 'primary'), type: 'button', onclick: () => closeOverlay(slug ? slug.value || null : true) }, icon(doc.destructive ? 'alert' : 'play'), 'Run', h('span', { class: 'kbd' }, 'Enter'));
    if (doc.refuse) run.disabled = true;
    const title = (doc.label || doc.id) + (items && items.length === 1 ? ' ' + convObject(items) : items && items.length ? ' ' + items.length + ' conversations' : '') + '?';
    const m = dialog(title, doc.destructive ? 'alert' : 'term', [names, h('div', { class: 'cmd' }, h('span', { class: 'pr' }, '$'), h('span', { class: 'c' }, doc.command), copyBtn(doc.command)),
      hintOf(doc.command) ? h('p', { class: 'muted' }, hintOf(doc.command)) : null,
      doc.refuse ? h('p', { class: 'crit' }, icon('alert', 'sm'), doc.refuse, ' — run it in a terminal.') : null,
      doc.preview ? h('div', {}, h('p', { class: 'muted' }, 'preview: ', h('span', { class: 'mono' }, doc.previewCmd)), h('pre', { class: 'pre' }, doc.preview)) : null, slug],
    [h('button', { class: 'btn', type: 'button', onclick: () => closeOverlay(false) }, 'Cancel', h('span', { class: 'kbd' }, 'Esc')), run], doc.destructive ? 'danger' : '');
    overlay(m, (v) => resolve(v || false));
    (slug || run).focus();
  });
}
export function ask(title, value, label, done) {
  const inp = h('input', { value, 'aria-label': label, autocomplete: 'off', spellcheck: 'false' });
  const m = dialog(title, 'pencil', [h('label', { class: 'field' }, h('span', {}, label), inp)],
    [h('button', { class: 'btn', type: 'button', onclick: () => closeOverlay() }, 'Cancel', h('span', { class: 'kbd' }, 'Esc')), h('button', { class: 'btn primary', type: 'button', onclick: () => closeOverlay(inp.value.trim()) }, 'Save', h('span', { class: 'kbd' }, 'Enter'))]);
  overlay(m, (v) => v && done(v));
  inp.focus();
  inp.select();
}
// pick is a filtered list: Enter picks, Esc closes.
export function pick(title, items, done, cls) {
  const inp = h('input', { placeholder: title, 'aria-label': title, autocomplete: 'off', spellcheck: 'false' });
  const list = h('div', { class: 'palist', role: 'listbox' });
  let sel = 0, shown = items;
  const draw = () => {
    const ws = inp.value.toLowerCase().split(/\s+/).filter(Boolean);
    shown = items.filter((it) => matches([it.label, it.right], ws));
    sel = Math.min(sel, Math.max(0, shown.length - 1));
    replace(list, shown.length ? shown.map((it, i) => h('div', { class: 'pitem' + (i === sel ? ' on' : '') + (it.cls ? ' ' + it.cls : ''), role: 'option', 'aria-selected': String(i === sel),
      onmousemove: () => { if (sel !== i) { sel = i; for (const [j, el] of [...list.children].entries()) el.classList.toggle('on', j === i); } },
      onmousedown: (e) => { e.preventDefault(); closeOverlay(it); } },
    icon(it.icon || 'chevR'), h('span', { class: 'l' }, it.label), it.right ? h('span', { class: 'r' }, it.right) : null, h('span', { class: 'ks' }, it.key ? h('span', { class: 'kbd' }, it.key) : null)))
      : h('div', { class: 'pnone' }, 'Nothing matches'));
    const on = list.querySelector('.on');
    if (on) on.scrollIntoView({ block: 'nearest' });
  };
  inp.addEventListener('input', () => { sel = 0; draw(); });
  inp.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown' || (e.ctrlKey && e.key === 'n')) { sel = Math.min(sel + 1, shown.length - 1); draw(); e.preventDefault(); }
    if (e.key === 'ArrowUp' || (e.ctrlKey && e.key === 'p')) { sel = Math.max(0, sel - 1); draw(); e.preventDefault(); }
    if (e.key === 'Enter') { e.preventDefault(); closeOverlay(shown[sel]); }
  });
  const foot = h('div', { class: 'palfoot' }, h('span', {}, h('span', { class: 'kbd' }, '↑'), h('span', { class: 'kbd' }, '↓'), ' move'), h('span', {}, h('span', { class: 'kbd' }, 'Enter'), ' run'), h('span', {}, h('span', { class: 'kbd' }, 'Esc'), ' close'));
  overlay(h('div', { class: 'modal pal ' + (cls || ''), role: 'dialog', 'aria-modal': 'true', 'aria-label': title }, h('div', { class: 'palin' }, icon('search'), inp), list, foot), (it) => it && done(it.value !== undefined ? it.value : it));
  draw();
  inp.focus();
}
export function palette() {
  pick('Type an action or a command', actionsFor().map((a) => ({ label: a.label, right: a.cli || '', key: a.key, value: a, cls: a.cls, icon: a.icon })), (a) => a.fn());
}
export function menu(x, y) {
  closeOverlay();
  hideTip();
  const old = document.querySelector('.menu');
  if (old) old.remove();
  const items = actionsFor().filter((a) => !a.label.startsWith('go:') && a.key !== '?' && a.key !== 'L' && a.icon !== 'rows' && a.icon !== 'rowsTight').slice(0, 12);
  const m = h('div', { class: 'menu', role: 'menu' });
  let group = '';
  for (const a of items) {
    const g = a.cls === 'danger' ? 'd' : a.label.includes('everywhere') || a.label.startsWith('sync') || a.label.startsWith('undo') || a.key === 'g d' ? 'g' : 'a';
    if (group && g !== group) m.append(h('div', { class: 'sep', role: 'separator' }));
    group = g;
    const [verb, ...obj] = a.label.split(' · ');
    m.append(h('div', { class: 'pitem ' + (a.cls || ''), role: 'menuitem', tabindex: '-1', onmousedown: (e) => { e.preventDefault(); m.remove(); a.fn(); } },
      icon(a.icon || 'chevR'), h('span', { class: 'l' }, verb, obj.length ? h('span', { class: 'muted' }, ' · ' + obj.join(' · ')) : null), h('span', { class: 'ks' }, a.key ? h('span', { class: 'kbd' }, a.key) : null)));
  }
  document.body.append(m);
  m.style.left = Math.max(8, Math.min(x, innerWidth - m.offsetWidth - 8)) + 'px';
  m.style.top = Math.max(8, Math.min(y, innerHeight - m.offsetHeight - 8)) + 'px';
  const off = (e) => { if (!m.contains(e.target)) { m.remove(); removeEventListener('mousedown', off, true); removeEventListener('keydown', esc, true); } };
  const esc = (e) => { if (e.key === 'Escape') { e.stopPropagation(); e.preventDefault(); m.remove(); removeEventListener('mousedown', off, true); removeEventListener('keydown', esc, true); } };
  addEventListener('mousedown', off, true);
  addEventListener('keydown', esc, true);
}
export function help() {
  const keys = (S.data && S.data.keys) || [];
  const inp = h('input', { placeholder: 'Search the keys', 'aria-label': 'search the keys', autocomplete: 'off', spellcheck: 'false' });
  const grid = h('div', { class: 'help' });
  const draw = () => {
    const ws = inp.value.toLowerCase().split(/\s+/).filter(Boolean);
    const ks = keys.filter((k) => matches([k.key, k.label], ws));
    replace(grid, ks.length ? ks.map((k) => h('div', { class: 'hk' }, h('span', { class: 'k' }, k.key.split(/\s+/).filter(Boolean).map((x, i) => (x === '/' && i > 0 ? h('span', { class: 'or' }, '/') : h('span', { class: 'kbd' }, x)))), h('span', {}, k.label)))
      : h('p', { class: 'muted' }, 'No key matches'));
  };
  inp.addEventListener('input', draw);
  overlay(dialog('Keys — the same as the terminal UI', 'help', [h('div', { class: 'palin' }, icon('search'), inp), grid,
    h('p', { class: 'muted small' }, 'Web: right-click a row for its actions; Shift/Ctrl-click selects in the conversations view; the Commands panel shows every command it runs.')], null, 'wide keys'));
  draw();
  inp.focus();
}
