// The table of the view: columns, then rows patched by key; the cursor,
// the selection, the bulk bar, the panels without rows and the preview.
// What a screen shows comes from its module (screens.js).
import * as SCREENS from './screens.js';
import { FILTER, MAIN, READONLY, S, TOOL_ICON, age, btn, convOf, empty, fades, getJSON, h, icon, ids, kv, labelCell, pvHead, replace, stateIcon, statePill, toolIcon, toolMark } from './core.js';
import { go, viewKey } from './router.js';
import { enter } from './keys.js';
import { menu } from './palette.js';
import { act, curProject, moveTo, newTools } from './commands.js';

// scr is the screen of the current route.
export const scr = () => SCREENS[S.route.view];
export const STATE_RANK = { waiting: 0, working: 1, starting: 1, queued: 1 };
// SORTS are the table's comparators by column class; a screen's sorts
// are merged over them (its rows() sort by S.sort itself).
export const SORTS = {
  label: (a, b) => a.label.localeCompare(b.label), tool: (a, b) => a.tool.localeCompare(b.tool),
  project: (a, b) => (a.project || '~').localeCompare(b.project || '~'),
  state: (a, b) => (STATE_RANK[a.state] ?? 5) - (STATE_RANK[b.state] ?? 5) || a.state.localeCompare(b.state),
  age: (a, b) => b.at - a.at,
};
export function rowsNow() {
  if (!S.data) return [];
  const s = scr();
  return s.rows ? s.rows() : [];
}
export let ROWS = [];
// curRow is the cursor's row; when that row left the view (archived in
// "all"), the row now at its place, like the terminal UI.
export function curRow() {
  const vk = viewKey();
  const i = ROWS.findIndex((r) => r.key === S.cur[vk]);
  if (i >= 0) { S.curIdx[vk] = i; return ROWS[i]; }
  if (S.cur[vk] !== undefined && ROWS.length) {
    const r = ROWS[Math.min(S.curIdx[vk] || 0, ROWS.length - 1)];
    S.cur[vk] = r.key;
    return r;
  }
  return ROWS[0];
}
export function setCur(key, scroll) {
  S.cur[viewKey()] = key;
  const ci = ROWS.findIndex((x) => x.key === key);
  if (ci >= 0) S.curIdx[viewKey()] = ci;
  const r = ROWS.find((x) => x.key === key);
  if (r && (r.project || r.kind === 'project')) S.lastProject = r.kind === 'project' ? r.id : r.project || S.lastProject;
  markCur(scroll);
  renderPreview();
}
export function move(n) {
  if (!ROWS.length) return;
  const i = Math.max(0, ROWS.findIndex((r) => r === curRow()));
  const j = Math.min(ROWS.length - 1, Math.max(0, i + n));
  setCur(ROWS[j].key, true);
}

export function headOf() { return scr().head(); }
// tabsOf is the route's tab bar, from the screen's tabs(): { id, label, n, icon, hash }.
export function tabsOf() {
  const ts = scr().tabs && scr().tabs();
  return ts ? h('div', { class: 'tabs', role: 'tablist' }, ts.map((t) => tabBtn(S.route.tab === t.id, t.label, t.n, t.icon, () => go(t.hash)))) : null;
}
// tabBtn is one tab of a page's tab bar.
export const tabBtn = (on, label, n, ic, fn) => h('button', { class: 'tab' + (on ? ' on' : ''), role: 'tab', 'aria-selected': String(on), onclick: fn }, ic ? icon(ic) : null, label, n !== undefined && n !== null ? h('span', { class: 'count' }, n) : null);
export function columns() { return scr().cols(); }
export function rowCells(r) {
  const own = scr().cells && scr().cells(r);
  if (own) return own;
  const c = r.conv;
  if (r.kind === 'window') {
    const live = h('span', { class: 'pill st ' + (r.w.live ? 'ok' : 'quiet idle') }, icon(r.w.live ? 'okc' : 'off'), r.w.live ? 'live' : 'not running');
    const cells = [h('td', { class: 'g' }, icon('win', 'muted')), h('td', { class: 'mono' }, r.w.key)];
    cells.push(h('td', {}, live));
    return cells;
  }
  return [h('td', { class: 'g' }, h('span', { class: 'check', role: 'checkbox', tabindex: '-1', 'aria-label': 'select', 'aria-checked': String(S.picked.has(c.id)), onclick: (e) => { e.stopPropagation(); togglePick(c.id); } }, icon('check'))),
    h('td', { class: 'g' }, stateIcon(c)), h('td', { class: 'strong', title: c.title || '' }, labelCell(c)), h('td', {}, toolMark(c.tool)),
    S.route.view === 'project' ? null : h('td', {}, c.project ? h('span', { class: 'proj' }, icon('folder', 'sm'), c.project) : h('span', { class: 'faint' }, '—')), h('td', {}, statePill(c)), h('td', { class: 'age' }, age(c.at))].filter(Boolean);
}
export function sigOf(r) {
  const own = scr().sig && scr().sig(r);
  if (own !== undefined) return own;
  const c = r.conv;
  if (c) return [r.kind, c.label, c.title, c.tool, c.project, c.state, age(c.at), c.open, c.important, c.archived, c.account, S.picked.has(c.id), S.route.view, S.colSig].join('|');
  return JSON.stringify([r.kind, r.w, r.n, S.open.has(r.key), S.route.view, S.colSig]);
}
export let TBODY = null, ROWMAP = new Map(), LIST = null, PREVIEW = null;
export function renderMain() {
  if (!S.data) { skeleton(); return; }
  const key = viewKey();
  const s = scr();
  if (s.before) s.before();
  if (key !== S.mainKey) buildMain(key);
  if (s.after) s.after();
  if (s.panel && s.panel()) {
    // A panel that keeps its node (the chat) stays in place: its scroll and focus too.
    const lw = MAIN.querySelector('.listwrap'), pb = s.panelBody();
    if (lw.childNodes.length !== 1 || lw.firstChild !== pb) replace(lw, pb);
    ROWS = []; renderPreview(); return;
  }
  ROWS = rowsNow();
  patchRows();
  renderBulk();
  renderPreview();
}
export function buildMain(key) {
  S.mainKey = key;
  ROWMAP = new Map();
  S.built = Date.now();
  const s = scr();
  const wantPreview = !!(s.preview && s.preview());
  LIST = h('div', { class: 'listwrap', tabindex: '-1' });
  PREVIEW = h('aside', { class: 'preview pv' + (S.slide ? ' slide' : ''), 'aria-label': 'preview' });
  S.slide = false;
  const body = h('div', { class: 'body' + (S.preview && wantPreview ? '' : ' nopreview') }, LIST, wantPreview ? PREVIEW : null);
  const probs = S.data.problems.length ? h('div', { class: 'problems', role: 'status' }, icon('alert', 'warn'), h('div', {}, S.data.problems.map((p) => h('div', {}, p.msg, p.fix ? h('span', { class: 'muted mono' }, '  fix: ' + p.fix) : null)))) : null;
  MAIN.dataset.view = S.route.view;
  replace(MAIN, h('div', { class: 'page' }, headOf(), s.above ? s.above() : null, tabsOf(), probs, s.below ? s.below() : null, h('div', { class: 'bulkslot' })), body);
  if (s.panel && s.panel()) return;
  const cols = columns();
  const sortable = s.sortable ? s.sortable() : true;
  const sorts = { ...SORTS, ...s.sorts };
  const thead = h('thead', {}, h('tr', {}, cols.map(([label, cls, w]) => {
    const sorted = sortable && S.sort.key === cls;
    const th = h('th', { class: cls + (sorted ? ' sorted' + (S.sort.asc ? ' asc' : '') : '') + (sortable && sorts[cls] ? ' sortable' : ''), 'aria-sort': sorted ? (S.sort.asc ? 'ascending' : 'descending') : null },
      h('span', {}, label), sorted ? icon(S.sort.asc ? 'chevU' : 'chevD', 'xs') : null);
    if (w) th.style.width = w;
    if (cls === 'g') th.style.width = 'var(--gcol)';
    if (sortable && sorts[cls]) th.addEventListener('click', () => { S.sort = { key: cls, asc: S.sort.key === cls ? !S.sort.asc : false }; S.mainKey = ''; renderMain(); });
    return th;
  })));
  TBODY = h('tbody', {});
  LIST.append(h('table', { class: 'grid' }, thead, TBODY));
}
export function patchRows() {
  const keep = new Set();
  let prev = null;
  const body = MAIN.querySelector('.body');
  if (body) body.classList.toggle('none', !ROWS.length && !S.filter);
  if (!ROWS.length) {
    replace(TBODY, h('tr', {}, h('td', { colspan: 7, class: 'empty' }, emptyState())));
    ROWMAP.clear();
    return;
  }
  const emptyRow = TBODY.querySelector('td.empty');
  if (emptyRow) emptyRow.parentNode.remove();
  // Rows that arrive after the view was built fade in; rows that changed
  // flash softly; nothing jumps.
  const settled = Date.now() - (S.built || 0) > 400;
  for (const r of ROWS) {
    keep.add(r.key);
    const sig = sigOf(r);
    let e = ROWMAP.get(r.key);
    if (!e) {
      const tr = h('tr', { class: 'row' + (settled ? ' enter' : ''), 'data-key': r.key, onclick: (ev) => rowClick(ev, r.key), ondblclick: () => enter(),
        oncontextmenu: (ev) => { ev.preventDefault(); setCur(r.key); menu(ev.clientX, ev.clientY); } });
      e = { tr, sig: '' };
      ROWMAP.set(r.key, e);
    }
    if (e.sig !== sig) {
      replace(e.tr, rowCells(r));
      e.tr.classList.toggle('child', !!r.child);
      e.tr.classList.toggle('prow', r.kind === 'project' || r.kind === 'group');
      if (e.sig && S.fresh && r.conv && S.fresh.has(r.conv.id)) { e.tr.classList.remove('fresh'); void e.tr.offsetWidth; e.tr.classList.add('fresh'); }
      e.sig = sig;
    }
    e.tr.classList.toggle('picked', !!(r.conv && S.picked.has(r.conv.id)));
    e.tr.classList.toggle('gone', !!(r.conv && r.conv.archived && S.route.tab !== 'archived'));
    const want = prev ? prev.nextSibling : TBODY.firstChild;
    if (want !== e.tr) TBODY.insertBefore(e.tr, want);
    prev = e.tr;
  }
  for (const [k, e] of ROWMAP) if (!keep.has(k)) { e.tr.remove(); ROWMAP.delete(k); }
  S.fresh = null;
  markCur(false);
}
export function emptyState() {
  const r = S.route;
  if (S.filter) return empty('search', 'Nothing matches "' + S.filter + '"', 'Each word matches inside one field: a label, a tool, a project, a state.',
    h('button', { class: 'btn', onclick: () => { FILTER.value = ''; S.filter = ''; renderMain(); } }, icon('x'), 'Clear the filter', h('span', { class: 'kbd' }, 'Esc')));
  const own = scr().empty && scr().empty();
  if (own) return own;
  if (r.tab === 'archived') return empty('archive', 'Nothing archived', 'd archives a conversation; u brings it back.');
  const pid = curProject() || (r.view === 'project' ? r.id : '');
  const t = newTools()[0];
  return empty('chat', 'No conversations here', t ? 'n then u / c / i starts one in the selected project.' : '',
    t && pid && !READONLY ? btn('New ' + t[1] + ' conversation', t[1] === 'claude' ? 'claude' : TOOL_ICON[t[1]] || 'bot', 'n ' + t[0], () => act('agents.new', { project: pid, tool: t[1] }), 'primary') : null);
}
// skeleton is the first paint: the page's shape, shimmering, until the
// state arrives.
export function skeleton() {
  const bar = (w, cls) => { const b = h('span', { class: 'sk ' + (cls || '') }); b.style.width = w + '%'; return b; };
  const rows = [];
  const ws = ['60', '45', '70', '35', '55', '65', '40', '50', '58', '42'];
  for (let i = 0; i < 10; i++) rows.push(h('tr', { class: 'skel' }, h('td', { class: 'g' }, bar('100', 'dot')), h('td', {}, bar('70')), h('td', {}, bar('40')), h('td', {}, bar(ws[i])), h('td', {}, bar('50'))));
  replace(MAIN, h('div', { class: 'page' }, h('div', { class: 'head' }, h('div', { class: 'hl' }, h('h1', { class: 'title' }, icon('home', 'lead'), h('span', {}, 'Home')), h('div', { class: 'facts' }, bar('30', 'line')))),
    h('div', { class: 'needs' }, [0, 1, 2, 3].map(() => h('div', { class: 'need skc' }, bar('40', 'line'), bar('80', 'line'), bar('55', 'line'))))),
  h('div', { class: 'body' }, h('div', { class: 'listwrap' }, h('table', { class: 'grid' }, h('tbody', {}, rows)))));
}
export function markCur(scroll) {
  const cur = curRow();
  for (const [k, e] of ROWMAP) e.tr.classList.toggle('cur', !!cur && k === cur.key);
  if (scroll && cur && ROWMAP.get(cur.key)) ROWMAP.get(cur.key).tr.scrollIntoView({ block: 'nearest' });
}
export function rowClick(ev, key) {
  const r = ROWS.find((x) => x.key === key);
  // A phone has no preview pane: a conversation row opens its chat.
  if (innerWidth < 700 && r && r.kind === 'conv' && !ev.shiftKey && !ev.ctrlKey && !ev.metaKey && !ev.target.closest('.check')) { go('#/c/' + encodeURIComponent(r.conv.id)); return; }
  if (ev.shiftKey && r && r.conv && S.route.view !== 'home') {
    const a = ROWS.indexOf(curRow()), b = ROWS.indexOf(r);
    for (const x of ROWS.slice(Math.min(a, b), Math.max(a, b) + 1)) if (x.conv) S.picked.add(x.conv.id);
    renderMain();
  } else if ((ev.ctrlKey || ev.metaKey) && r && r.conv) togglePick(r.conv.id);
  else if (r && (r.kind === 'project' || r.kind === 'group') && ev.target.closest('.chev')) toggleOpen(r);
  setCur(key);
}
export function togglePick(id) {
  if (S.route.view === 'home') return;
  if (S.picked.has(id)) S.picked.delete(id); else S.picked.add(id);
  renderMain();
}
export function toggleOpen(r, want) {
  if (!r || (r.kind !== 'project' && r.kind !== 'group')) return;
  const on = want === undefined ? !S.open.has(r.key) : want;
  if (on) S.open.add(r.key); else S.open.delete(r.key);
  renderMain();
}
export function renderBulk() {
  const slot = MAIN.querySelector('.bulkslot');
  if (!slot) return;
  if (!S.picked.size || S.route.view === 'home') { replace(slot); return; }
  const cs = [...S.picked].map(convOf).filter(Boolean);
  const had = slot.firstChild;
  replace(slot, h('div', { class: 'bulk' + (had ? '' : ' in') }, h('span', { class: 'sel' }, icon('check', 'sm'), h('b', {}, cs.length + ' selected')),
    btn('Move', 'move', 'm', () => moveTo(cs)), btn('Important', 'star', '*', () => act('agents.mark.important', { convs: ids(cs) }, cs)),
    btn('Open', 'flag', 'o', () => act('agents.mark.open', { convs: ids(cs) }, cs)),
    btn('Archive', 'archive', 'd', () => { const l = cs.filter((c) => !c.archived); if (l.length) act('agents.archive', { convs: ids(l) }, l); }, 'danger'),
    btn('Unarchive', 'unarchive', 'u', () => { const a = cs.filter((c) => c.archived); if (a.length) act('agents.unarchive', { convs: ids(a) }, a); }),
    h('span', { class: 'grow' }), h('button', { class: 'btn ghost', type: 'button', onclick: () => { S.picked.clear(); renderMain(); } }, icon('x'), 'Clear', h('span', { class: 'kbd' }, 'x'))));
}
export let tailWant = '';
export function renderPreview() { previewBody(); fades(PREVIEW); }
export function previewBody() {
  if (!PREVIEW || !PREVIEW.isConnected) return;
  const r = curRow();
  if (!r) { replace(PREVIEW, empty('eye', 'Nothing selected', 'j k move; the preview follows the cursor.', null, 'small')); return; }
  if (scr().previewRow && scr().previewRow(r)) return;
  if (r.kind === 'window') { replace(PREVIEW, pvHead(h('span', { class: 'av ghost lg' }, icon('win')), r.w.key), h('p', {}, r.w.live ? 'live' : 'not running')); return; }
  const c = r.conv;
  const head = [pvHead(h('span', { class: 'av tool lg' }, toolIcon(c.tool)), c.label, statePill(c)),
    kv(['tool', toolMark(c.tool)], ['project', c.project ? h('span', { class: 'proj' }, icon('folder', 'sm'), c.project) : 'unassigned'], ['last active', age(c.at) + ' ago'],
      c.account ? ['account', c.account] : null, c.task ? ['task', h('span', { class: 'mono' }, c.task)] : null, ['id', h('span', { class: 'mono muted' }, c.id)]),
    h('a', { class: 'btn sm openchat', href: '#/c/' + encodeURIComponent(c.id) }, icon('chat', 'sm'), 'Open chat'),
    c.title && c.title !== c.label ? [h('h3', {}, icon('chat', 'sm'), 'First prompt'), h('p', { class: 'quote' }, c.title)] : null, h('h3', {}, icon('term', 'sm'), 'Transcript')];
  const want = c.id + '@' + c.at;
  const t = S.tails.get(c.id);
  replace(PREVIEW, head, t && t.lines ? h('div', { class: 'tail' }, t.lines.length ? t.lines.map((l) => h('div', { class: l.role === 'user' ? 'u' : 'a' }, h('span', { class: 'who' }, l.role === 'user' ? 'you' : c.tool), h('span', {}, l.text))) : h('span', { class: 'muted' }, 'no messages yet'))
    : h('div', { class: 'tail' }, t && t.error ? h('p', { class: 'crit' }, t.error) : [h('span', { class: 'sk line' }), h('span', { class: 'sk line' }), h('span', { class: 'sk line short' })]));
  if (tailWant !== want && (!t || t.want !== want)) {
    tailWant = want;
    clearTimeout(renderPreview.timer);
    renderPreview.timer = setTimeout(() => getJSON('/ui/tail?conv=' + encodeURIComponent(c.id)).then((tj) => { S.tails.set(c.id, { ...tj, want }); renderPreview(); },
      (e) => { S.tails.set(c.id, { error: e.message, want }); renderPreview(); }), 60);
  }
}
