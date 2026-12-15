// Home: the projects with their conversations, the "needs you" cards.
import { MAIN, S, count, age, avatar, btn, chev, convFields, convOf, empty, fact, h, head, icon, kv, labelCell, matches, pathText, projectOf, pvHead, replace, stateIcon, statePill, tip, toolMark, words } from './core.js';
import { LIST, PREVIEW, renderMain, setCur, toggleOpen } from './table.js';
import { openAction } from './palette.js';
import { act, copyBtn } from './commands.js';
export function homeRows() {
  const d = S.data;
  const ws = words();
  const rows = [];
  const convRows = (pid, idsIn, only) => {
    for (const id of idsIn) {
      const c = convOf(id);
      if (!c || c.archived || (only && !only.has(id))) continue;
      rows.push({ key: 'c:' + id, kind: 'conv', id, conv: c, project: pid, child: true });
    }
  };
  for (const p of d.projects) {
    const own = matches([p.id, p.root, p.note && p.note.name, p.git && p.git.branch], ws);
    let only = null;
    if (!own) {
      only = new Set(p.convs.filter((id) => { const c = convOf(id); return c && matches(convFields(c), ws); }));
      if (!only.size) continue;
    }
    rows.push({ key: 'p:' + p.id, kind: 'project', id: p.id, p });
    if (only || S.open.has('p:' + p.id)) {
      if (!only) for (const w of p.windows) rows.push({ key: 'w:' + p.id + '/' + w.key, kind: 'window', id: w.key, w, project: p.id, child: true });
      convRows(p.id, p.convs, only);
    }
  }
  const un = d.unassigned.filter((id) => { const c = convOf(id); return c && !c.archived && (!ws.length || matches(convFields(c), ws)); });
  if (un.length) {
    rows.push({ key: 'g:unassigned', kind: 'group', id: 'unassigned', n: un.length });
    if (ws.length || S.open.has('g:unassigned')) convRows('', un, null);
  }
  return rows;
}
// homeCols are the home's columns: Conversations takes the rest (at least
// half the table); git, note and plan only when a project has one; up to
// three conversations per row when the table is wide.
export function homeCols() {
  const ps = (S.data && S.data.projects) || [];
  const w = LIST && LIST.clientWidth ? LIST.clientWidth : innerWidth * 0.55;
  const f = { git: ps.some((p) => p.git), note: ps.some((p) => p.note) && w > 900, plan: ps.some((p) => p.changes) };
  const cols = [['', 'g'], ['Project', 'name', w > 760 ? '200px' : '168px'], ['Windows', 'ctr', '96px'], ['Conversations', 'convs']];
  if (f.git) cols.push(['Git', 'git', '120px']);
  if (f.note) cols.push(['Note', 'note', '168px']);
  if (f.plan) cols.push(['Plan', 'num', '64px']);
  // As many conversation chips as the column holds at a readable width.
  const rest = w - 44 - cols.reduce((n, c) => n + (parseInt(c[2], 10) || 0), 0);
  const chips = rest > 780 ? 3 : rest > 500 ? 2 : 1;
  return { cols, f, wide: w > 900, chips, sig: JSON.stringify([f, chips, w > 900, w > 760]) };
}
// chip is one conversation on a home row: state, label, tool, age.
export function chip(x) {
  return tip(h('span', { class: 'cv ' + x.tone }, stateIcon(x), h('span', { class: 'lab' }, x.label), toolMark(x.tool, true), h('span', { class: 'age' }, age(x.at))),
    (x.title || x.label) + ' · ' + x.tool + ' · ' + x.state);
}
// renderNeeds is the home's "needs you" strip: waiting, then working, then
// open-marked conversations of every project, as cards on one line (as
// many as fit; the rest behind "+n"); a click goes to the row.
export function renderNeeds() {
  const slot = MAIN.querySelector('.needslot');
  if (!slot) return;
  const rank = (c) => (c.state === 'waiting' ? 0 : c.state === 'working' ? 1 : 2);
  const cs = S.data.convs.map((c) => convOf(c.id)).filter((c) => c && !c.archived && (c.state === 'waiting' || c.state === 'working' || c.open))
    .sort((a, b) => rank(a) - rank(b) || b.at - a.at);
  const wdt = slot.clientWidth || MAIN.clientWidth - 48;
  const fit = Math.max(1, Math.floor((wdt + 12) / (236 + 12)));
  const show = cs.length > fit ? cs.slice(0, fit - 1) : cs;
  const sig = JSON.stringify([fit, cs.length, show.map((c) => [c.id, c.state, c.label, age(c.at)])]);
  if (slot.dataset.sig === sig) return;
  slot.dataset.sig = sig;
  if (!cs.length) { replace(slot); return; }
  const nw = cs.filter((c) => c.state === 'waiting').length, nk = cs.filter((c) => c.state === 'working').length;
  const sub = [nw ? nw + ' waiting' : '', nk ? nk + ' working' : '', cs.length - nw - nk ? cs.length - nw - nk + ' open' : ''].filter(Boolean).join(' · ');
  replace(slot, h('div', { class: 'nh' }, h('a', { href: '#/conversations/open' }, 'Needs you'), h('span', { class: 'muted' }, sub)),
    h('div', { class: 'needs' }, show.map((c) => tip(h('button', { class: 'need ' + c.tone, type: 'button', onclick: () => goConv(c) },
      h('div', { class: 'nt' }, statePill(c), h('span', { class: 'age' }, age(c.at))),
      h('div', { class: 'nl' }, c.label),
      h('div', { class: 'nf' }, h('span', { class: 'proj' }, icon(c.project ? 'folder' : 'dash', 'sm'), c.project || 'unassigned'), toolMark(c.tool))), (c.title || c.label) + ' · ' + c.tool)),
    cs.length > show.length ? h('a', { class: 'need more', href: '#/conversations/open' }, h('span', { class: 'big' }, '+' + (cs.length - show.length)), h('span', { class: 'muted' }, 'more in Conversations'), icon('chevR')) : null));
}
// goConv selects conversation c on the home (its project expanded).
export function goConv(c) {
  S.open.add(c.project ? 'p:' + c.project : 'g:unassigned');
  renderMain();
  setCur('c:' + c.id, true);
}
// convList is the project's live conversations, most relevant first.
export function convList(p) {
  const cs = p.convs.map(convOf).filter((c) => c && !c.archived);
  if (!cs.length) return [h('h3', {}, icon('chat', 'sm'), 'Conversations'), h('p', { class: 'muted' }, 'none · n then u / c / i starts one')];
  return [h('h3', {}, icon('chat', 'sm'), 'Conversations', h('span', { class: 'count' }, cs.length)), h('div', { class: 'mini' }, cs.slice(0, 14).map((c) => tip(h('button', { class: 'mrow', type: 'button', onclick: () => goConv(c) },
    stateIcon(c), h('span', { class: 'lab' }, labelCell(c, true)), toolMark(c.tool, true), h('span', { class: 'st ' + c.tone }, c.state), h('span', { class: 'age' }, age(c.at))), c.title || c.label))),
  cs.length > 14 ? h('a', { class: 'morelink', href: '#/project/' + encodeURIComponent(p.id) + '/conversations' }, '+' + (cs.length - 14) + ' more in Conversations', icon('chevR', 'sm')) : null];
}
export function homeHead() {
  const d = S.data;
  const live = d.convs.filter((c) => !c.archived);
  const busy = live.filter((c) => c.state === 'working').length, wait = live.filter((c) => c.state === 'waiting').length;
  return head(null, icon('home', 'lead'), 'Home', [fact(d.projects.length, d.projects.length === 1 ? 'project' : 'projects'), fact(live.length, 'conversations'),
    wait ? fact(wait, 'waiting', 'warn') : null, busy ? fact(busy, 'working', 'info') : null],
  [btn('Sync', 'sync', '', () => act('ws.up', {}), 'danger'), btn('Doctor', 'pulse', 'g d', () => act('doctor', {}))]);
}
export function homeCells(r) {
  const c = r.conv;
  if (r.kind === 'project') {
    const p = r.p;
    const hc = homeCols();
    const cs = p.convs.map(convOf).filter((x) => x && !x.archived).slice(0, hc.chips);
    const cells = [h('td', { class: 'g' }, chev(S.open.has(r.key))),
      h('td', { class: 'pname' }, h('div', { class: 'pn' }, avatar(p.id, p.state.tone), h('span', { class: 'strong lab' }, p.id))),
      h('td', { class: 'ctr' }, h('span', { class: 'wins-n' + (p.live < p.total ? ' warn' : '') }, p.live + '/' + p.total)),
      h('td', {}, cs.length ? h('div', { class: 'cvs' }, cs.map(chip)) : h('span', { class: 'faint' }, 'no conversations'))];
    if (hc.f.git) cells.push(h('td', { class: 'mono' }, p.git ? h('span', { class: 'gitb' }, icon('branch', 'sm'), h('span', { class: 'lab' }, p.git.branch), p.git.changed ? tip(h('span', { class: 'warn' }, '*'), p.git.changed + ' changed') : '') : h('span', { class: 'faint' }, '—')));
    if (hc.f.note) cells.push(h('td', {}, p.note ? tip(h('span', { class: 'notel' }, icon('note', 'sm'), h('span', { class: 'lab' }, p.note.name)), p.note.path) : h('span', { class: 'faint' }, '—')));
    if (hc.f.plan) cells.push(h('td', { class: 'num' }, p.changes ? h('span', { class: 'pill warn' }, p.changes) : ''));
    return cells;
  }
  if (r.kind === 'group') {
    return [h('td', { class: 'g' }, chev(S.open.has(r.key))), h('td', { class: 'muted', colspan: homeCols().cols.length - 1 }, h('div', { class: 'pn' }, h('span', { class: 'av ghost' }, icon('dash', 'sm')), h('span', {}, 'unassigned'), h('span', { class: 'count' }, r.n)))];
  }
  if (r.kind === 'window') {
    const live = h('span', { class: 'pill st ' + (r.w.live ? 'ok' : 'quiet idle') }, icon(r.w.live ? 'okc' : 'off'), r.w.live ? 'live' : 'not running');
    const cells = [h('td', { class: 'g' }, icon('win', 'muted')), h('td', { class: 'mono' }, r.w.key)];
    if (S.route.view === 'home') cells.push(h('td', { colspan: homeCols().cols.length - 2 }, live));
    else cells.push(h('td', {}, live));
    return cells;
  }
  if (S.route.view === 'home') {
    return [h('td', { class: 'g' }, stateIcon(c)), h('td', { title: c.title || c.label }, labelCell(c)), h('td', {}, toolMark(c.tool)),
      h('td', { colspan: homeCols().cols.length - 3 }, h('div', { class: 'sub' }, h('span', { class: 'muted lab' }, c.title && c.title !== c.label ? c.title : ''),
        statePill(c), h('span', { class: 'age' }, age(c.at))))];
  }
}
export function homeSig(r) {
  if (r.kind === 'project') {
    const p = r.p;
    return JSON.stringify([p, S.open.has(r.key), S.colSig, p.convs.slice(0, 4).map((id) => { const x = convOf(id); return x && [x.state, x.label, age(x.at), x.archived]; })]);
  }
}
export function homePreview(r) {
  if (r.kind === 'project' || (r.kind === 'window' && S.route.view !== 'project')) {
    const p = projectOf(r.kind === 'project' ? r.id : r.project);
    const lines = (xs) => xs.length ? xs.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—');
    replace(PREVIEW, pvHead(avatar(p.id, p.state.tone, true), p.id, h('span', { class: 'pill ' + p.state.tone }, p.state.text)),
      kv(['root', pathText(p.root)], ['windows', p.live + ' of ' + p.total + ' live'], ['git', h('span', { class: 'mono' }, p.git ? p.git.branch + ' · ' + (p.git.changed ? p.git.changed + ' changed' : 'clean') : '—')]),
      p.note ? h('div', { class: 'callouts' }, h('div', { class: 'callout' }, h('b', {}, icon('target', 'sm'), 'Сейчас'), lines(p.note.now)),
        h('div', { class: 'callout next' }, h('b', {}, icon('chevR', 'sm'), 'Следующий шаг'), lines(p.note.next))) : null,
      p.git && p.git.lines.length ? [h('h3', {}, icon('branch', 'sm'), 'Changes'), h('pre', { class: 'pre' }, p.git.lines.slice(0, 12).join('\n'))] : null,
      convList(p));
    return true;
  }
  if (r.kind === 'group') { replace(PREVIEW, pvHead(h('span', { class: 'av ghost lg' }, icon('dash')), 'Unassigned'), h('p', { class: 'muted' }, r.n + ' conversations without a project; m puts one in a project.')); return true; }
  return false;
}
export function homeEmpty() {
  const r = S.route;
  if (r.view === 'home') {
    const cmd = 'cairn project add <id> --root <dir>';
    return empty('folderPlus', 'No projects yet', 'A project is a directory and its tmux session. Add the first one from a terminal:',
      [h('div', { class: 'cmdbox' }, h('span', { class: 'pr' }, '$'), h('span', {}, cmd), copyBtn(cmd)), h('p', { class: 'muted small' }, 'or take over a running tmux session: cairn project import <session> · ? shows the keys')]);
  }
}
export default {
  hash: '#/',
  rail: { label: 'Home', icon: 'home', order: 0, section: 'top', badge: () => count(S.data.projects.length) },
  jump: { key: 'w', label: 'home', icon: 'home', order: 0 },
  // Enter opens a project, or folds the unassigned group.
  enter: (r) => {
    if (r.kind === 'project') act('ws.open', { project: r.id });
    else if (r.kind === 'group') toggleOpen(r);
    else return false;
    return true;
  },
  actions: (r, add, pid) => { if (r && r.kind === 'project') openAction(add, pid); },
  head: homeHead, cells: homeCells, sig: homeSig, previewRow: homePreview, empty: homeEmpty,
  rows: homeRows, cols: () => homeCols().cols, preview: () => true, sortable: () => false,
  above: () => h('div', { class: 'needslot' }),
  before: () => {
    const sig = homeCols().sig;
    if (sig !== S.colSig) { S.colSig = sig; S.mainKey = ''; }
  },
  after: renderNeeds,
};
