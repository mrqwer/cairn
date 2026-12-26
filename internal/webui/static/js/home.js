// Home: Needs you and Working, then the projects with their conversations;
// the phone layout's bottom bar.
import { MAIN, READONLY, S, can, cap, count, age, avatar, btn, chev, convFields, convOf, empty, fact, h, head, icon, jobsSoon, kv, labelCell, matches, pathText, postForm, projectOf, pvHead, refreshSoon, replace, stateIcon, statePill, tip, toolMark, words } from './core.js';
import { LIST, PREVIEW, curRow, renderMain, setCur, toggleOpen } from './table.js';
import { OVER, closeOverlay, dialog, openAction, overlay, palette } from './palette.js';
import { act, copyBtn, renderDock, toast, toggleDock } from './commands.js';
import { go, viewKey } from './router.js';
import { boardChip } from './board.js';
import { HUB, hubCard } from './hub.js';
import { addProject } from './settings.js';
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
    const own = matches([p.id, p.root, p.git && p.git.branch], ws);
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
// half the table); git and plan only when a project has one; up to
// three conversations per row when the table is wide.
export function homeCols() {
  const ps = (S.data && S.data.projects) || [];
  const w = LIST && LIST.clientWidth ? LIST.clientWidth : innerWidth * 0.55;
  const f = { git: ps.some((p) => p.git), plan: ps.some((p) => p.changes) };
  const cols = [['', 'g'], ['Project', 'name', w > 760 ? '200px' : '168px'], ['Windows', 'ctr', '96px'], ['Conversations', 'convs']];
  if (f.git) cols.push(['Git', 'git', '120px']);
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
// Needs you and Working (spec v3 §3.2), in the view model's order; a card
// offers the answers the view model gives it.
const needsOf = () => ((S.data && S.data.needs) || []).map(convOf).filter((c) => c && !c.archived);
const workingOf = () => ((S.data && S.data.working) || []).map(convOf).filter((c) => c && !c.archived);
const has = (c, id) => (c.answers || []).includes(id);
export const narrow = () => innerWidth < 700;
export function renderNeeds() {
  const slot = MAIN.querySelector('.needslot');
  renderBar();
  if (!slot || slot.contains(document.activeElement) && document.activeElement.tagName === 'INPUT') return;
  const ns = needsOf(), ws = workingOf();
  const wdt = slot.clientWidth || MAIN.clientWidth - 48;
  const per = Math.max(1, Math.floor((wdt + 12) / (288 + 12)));
  const fit = narrow() || S.needsAll ? 1e9 : per, wfit = narrow() ? 1e9 : Math.max(1, Math.floor((wdt - 120) / 228));
  const show = ns.length > fit ? ns.slice(0, fit - 1) : ns, wshow = ws.length > wfit ? ws.slice(0, wfit - 1) : ws;
  const hs = HUB.waiting;
  const sig = JSON.stringify([S.replyTo, ns.length, ws.length, [...show, ...wshow].map((c) => [c.id, c.state, c.label, c.need, c.answers, c.toolAt, c.project, age(c.at)]), hs.map((v) => [v.id, v.state, v.title])]);
  if (slot.dataset.sig === sig) return;
  slot.dataset.sig = sig;
  const title = (t, n) => h('div', { class: 'nh' }, h('span', { class: 'nt' }, t), h('span', { class: 'count' }, n));
  replace(slot, ns.length + hs.length ? [title('Needs you', ns.length + hs.length), h('div', { class: 'needs' }, show.map(needCard), hs.map((v) => hubCard(v, go)),
    ns.length > show.length ? h('button', { class: 'need more', type: 'button', onclick: () => { S.needsAll = true; renderNeeds(); } }, h('span', { class: 'big' }, '+' + (ns.length - show.length)), h('span', { class: 'muted' }, 'more need you')) : null)] : null,
  ws.length ? h('div', { class: 'working' }, title('Working', ws.length), wshow.map((c) => tip(h('button', { class: 'wk', type: 'button', onclick: () => goConv(c) }, stateIcon(c),
    h('span', { class: 'lab' }, c.label), h('span', { class: 'tat' }, c.toolAt), h('span', { class: 'age' }, age(c.at))), (c.title || c.label) + ' · ' + c.toolAt + ' · ' + (c.project || 'unassigned'))),
  ws.length > wshow.length ? h('a', { class: 'wk more', href: '#/conversations/all' }, '+' + (ws.length - wshow.length) + ' working') : null) : null);
}
export function needCard(c) {
  const b = (label, ic, key, fn, cls, tipText) => tip(btn(label, ic, narrow() ? '' : key, (e) => { e.stopPropagation(); fn(); }, cls), tipText || label);
  const acts = [];
  if (has(c, 'agents.approve')) acts.push(b('Approve', 'check', 'y', () => answer(c, 'approve'), 'go', 'approve once (y): asks first'));
  if (has(c, 'agents.deny')) acts.push(b('Deny', 'x', '!', () => answer(c, 'deny'), 'danger', 'deny (!): asks first'));
  if (has(c, 'agents.send')) acts.push(b('Reply', 'pencil', 'R', () => { S.replyTo = S.replyTo === c.id ? null : c.id; renderNeeds(); }, '', 'reply one line (R)'));
  if (c.state !== 'waiting') acts.push(b('Read', 'eye', '', () => markSeen(c), '', 'mark read: leaves Needs you'));
  acts.push(b('Open', 'chat', '', () => go('#/c/' + encodeURIComponent(c.id)), 'phone'));
  return h('div', { class: 'need ' + c.tone, 'data-conv': c.id, tabindex: '0', onclick: (e) => { if (!e.target.closest('button, input')) goConv(c); } },
    h('div', { class: 'nt' }, stateIcon(c), h('span', { class: 'nl' }, c.label), tip(h('span', { class: 'age' }, age(c.at)), 'waiting since the last activity')),
    h('div', { class: 'nf' }, h('span', { class: 'tat' }, toolMark(c.tool, true), c.toolAt), h('span', { class: 'proj' }, icon(c.project ? 'folder' : 'dash', 'sm'), c.project || 'unassigned')),
    c.need ? tip(h('div', { class: 'nw' + (c.waiting === 'permission' ? ' mono' : '') }, c.need), c.need) : null,
    c.state === 'waiting' && !(c.answers || []).length ? h('div', { class: 'muted small' }, 'not started by cairn: answer it in its pane') : null,
    h('div', { class: 'na' }, acts), S.replyTo === c.id ? replyForm(c) : null);
}
export function replyForm(c) {
  const inp = h('input', { 'aria-label': 'Reply to ' + c.label, placeholder: 'reply, one line', maxlength: '200', autocomplete: 'off', spellcheck: 'false' });
  const send = () => {
    const v = inp.value.trim();
    if (!v) { toast('warn', 'type the reply first'); inp.focus(); return; }
    S.replyTo = null;
    inp.blur();
    renderNeeds();
    act('agents.send', { conv: c.id, text: v }, [c], { ask: true });
  };
  inp.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.preventDefault(); S.replyTo = null; inp.blur(); renderNeeds(); } });
  setTimeout(() => inp.focus());
  return h('form', { class: 'reply', onsubmit: (e) => { e.preventDefault(); send(); } }, inp, h('button', { class: 'btn primary', type: 'submit', disabled: READONLY }, 'Send'));
}
export function markSeen(c) {
  if (READONLY) return;
  postForm('/ui/seen', { conv: c.id }).then(() => refreshSoon(0), (e) => toast('warn', e.message));
}
// answer reads c's prompt through the CLI (one read per conversation at a
// time), then asks. The read opens the question only if it is the latest,
// the user has not typed, clicked or moved focus since (inputEpoch), no
// input has focus, no dialog, reply or palette is open, and the row still
// offers that answer in Needs you; otherwise it is dropped.
let promptSeq = 0, inputEpoch = 0;
const reading = new Set();
for (const t of ['keydown', 'pointerdown', 'focusin']) addEventListener(t, () => { inputEpoch++; }, true);
const typing = () => !!document.activeElement && document.activeElement.matches('input, textarea, select, [contenteditable=""], [contenteditable="true"]');
export async function answer(c, verb) {
  if (READONLY) { toast('warn', 'read-only: this server refuses actions'); return; }
  if (reading.has(c.id)) return;
  reading.add(c.id);
  const seq = ++promptSeq, epoch = inputEpoch, vk = viewKey(), cur = S.cur[vk];
  toast('info', 'reading the prompt…');
  let doc;
  try {
    doc = await postForm('/ui/prompt', { conv: c.id, verb });
  } catch (e) {
    if (seq === promptSeq) toast('warn', e.message);
    return;
  } finally { reading.delete(c.id); }
  const still = needsOf().find((n) => n.id === c.id);
  if (seq !== promptSeq || epoch !== inputEpoch || OVER || typing() || S.replyTo || viewKey() !== vk || S.cur[vk] !== cur ||
    !still || !has(still, 'agents.' + verb) || doc.conv !== c.id || doc.verb !== verb) {
    if (S.route.view === 'home' && !OVER && !typing()) toast('info', 'prompt came back after you moved on — press ' + (verb === 'approve' ? 'y' : '!') + ' again');
    return;
  }
  confirmAnswer(doc);
}
// confirmAnswer names the conversation and the exact command; only Y or
// the button answers, after 400 ms; any other key cancels.
export function confirmAnswer(doc) {
  const ok = doc.verb === 'approve', what = ok ? 'Approve once' : 'Deny';
  let armed = false;
  const run = () => { if (armed) { closeOverlay(); sendAnswer(doc); } };
  const yes = h('button', { class: 'btn go' + (ok ? '' : ' crit'), type: 'button', disabled: true, onclick: run }, icon(ok ? 'check' : 'x'), what, h('span', { class: 'kbd' }, 'Y'));
  const no = h('button', { class: 'btn', type: 'button', onclick: () => closeOverlay() }, 'Cancel', h('span', { class: 'kbd' }, 'Esc'));
  const m = dialog(what + '?', ok ? 'check' : 'alert', [h('p', { class: 'ask' }, h('span', { class: 'mono' }, '"' + doc.command + '"'), ' in "' + doc.label + '" (' + doc.tool + ' · ' + (doc.project || 'unassigned') + ')'),
    h('div', { class: 'cmd' }, h('span', { class: 'pr' }, '$'), h('span', { class: 'c' }, doc.runs.split(/ (?=--prompt )/).flatMap((w, i) => i ? [' ', h('span', { class: 'kp' }, w)] : [w])), copyBtn(doc.runs)),
    h('p', { class: 'muted small' }, 'Only Y or ' + what + ' answers; any other key cancels.' + (ok ? ' Once, never "always allow".' : ''))], [no, yes], 'answer' + (ok ? '' : ' danger'));
  const key = (e) => {
    if (['Tab', 'Shift', 'Control', 'Alt', 'AltGraph', 'Meta', 'CapsLock'].includes(e.key)) return;
    e.preventDefault();
    e.stopPropagation();
    if (e.key === 'Y') { if (!e.repeat) run(); return; }
    closeOverlay();
    if (e.key !== 'Escape') toast('info', 'cancelled: only Y ' + (ok ? 'approves' : 'denies'));
  };
  addEventListener('keydown', key, true);
  overlay(m, () => removeEventListener('keydown', key, true));
  no.focus();
  setTimeout(() => { armed = true; yes.disabled = false; }, 400);
}
export async function sendAnswer(doc) {
  try {
    const job = await postForm('/ui/answer', { conv: doc.conv, verb: doc.verb, prompt: doc.prompt });
    S.seen.set(job.id, job.done);
    S.dockSel = job.id;
    S.jobs = S.jobs.filter((j) => j.id !== job.id).concat([job]);
    if (!S.dockOpen && !narrow()) toggleDock();
    renderDock();
    jobsSoon();
  } catch (e) { toast('crit', e.message, doc.runs); }
}
// homeKey: y ! R on the focused card, else the cursor's row.
export function homeKey(e) {
  if (e.repeat || OVER || S.prefix || e.ctrlKey || e.metaKey || e.altKey || S.route.view !== 'home' || !['y', '!', 'R'].includes(e.key) || e.target.closest('input, textarea, select')) return;
  const card = e.target.closest && e.target.closest('.need[data-conv]'), r = curRow();
  const c = card ? convOf(card.dataset.conv) : r && r.kind === 'conv' ? r.conv : null;
  const id = { y: 'agents.approve', '!': 'agents.deny', R: 'agents.send' }[e.key];
  e.preventDefault();
  if (!c || !has(c, id)) { toast('warn', e.key === 'R' ? 'R replies to a conversation waiting for input in its pane' : 'y / ! answer a conversation waiting for permission in its pane'); return; }
  if (e.key !== 'R') answer(c, e.key === 'y' ? 'approve' : 'deny');
  else { S.replyTo = c.id; S.needsAll = true; renderNeeds(); }
}
addEventListener('keydown', homeKey);
// The phone's bottom bar (< 700 px).
const MBAR = h('nav', { class: 'mbar', 'aria-label': 'sections' });
document.body.append(MBAR);
export function renderBar() {
  const v = (location.hash.match(/^#\/([a-z]*)/) || ['', ''])[1], n = needsOf().length + HUB.waiting.length;
  // Changes: of the project shown (or the last one), else pick one.
  const cv = S.route.view === 'chat' && convOf(S.route.id), pid = (cv && cv.project) || S.lastProject || '';
  if (MBAR.dataset.sig === v + n + pid + HUB.unread) return;
  MBAR.dataset.sig = v + n + pid + HUB.unread;
  const it = (hash, ic, label, on, badge) => h('a', { class: 'mi' + (on ? ' on' : ''), href: hash, 'aria-current': on ? 'page' : null }, icon(ic), h('span', {}, label), badge ? count(badge, 'warn') : null);
  replace(MBAR, it('#/', 'home', 'Home', v === '', n), it('#/conversations/all', 'chat', 'Chats', v === 'conversations' || v === 'c'),
    it('#/changes' + (pid ? '/' + encodeURIComponent(pid) : ''), 'branch', 'Changes', v === 'changes'), it('#/hub', 'send', 'Hub', v === 'hub', HUB.unread),
    h('button', { class: 'mi', type: 'button', onclick: palette }, icon('cmd'), h('span', {}, 'More')));
}
addEventListener('hashchange', renderBar);
setInterval(renderBar, 3000);
// goConv selects conversation c on the home (its project expanded).
export function goConv(c) {
  if (narrow()) { go('#/c/' + encodeURIComponent(c.id)); return; }
  S.open.add(c.project ? 'p:' + c.project : 'g:unassigned');
  renderMain();
  setCur('c:' + c.id, true);
}
// seeLater marks a finished Needs you row read after 1 s of preview (TUI).
let seenFor = '', seenT = 0;
function seeLater(r) {
  if (seenFor === r.key + '@' + (r.conv && r.conv.at)) return;
  seenFor = r.key + '@' + (r.conv && r.conv.at);
  clearTimeout(seenT);
  const c = r.conv;
  if (c && c.state !== 'waiting' && ((S.data && S.data.needs) || []).includes(c.id)) {
    seenT = setTimeout(() => { const n = curRow(); if (S.route.view === 'home' && n && n.key === r.key) markSeen(c); }, 1000);
  }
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
  cap('desk') ? [btn('Add project', 'folderPlus', '', addProject, 'primary')] : [btn('Doctor', 'pulse', 'g d', () => act('doctor', {})), btn('Sync', 'sync', '', () => act('ws.up', {}), 'ghost')]); // Sync: rarely needed, last
}
export function homeCells(r) {
  const c = r.conv;
  if (r.kind === 'project') {
    const p = r.p;
    const hc = homeCols();
    const cs = p.convs.map(convOf).filter((x) => x && !x.archived).slice(0, hc.chips);
    const cells = [h('td', { class: 'g' }, chev(S.open.has(r.key))),
      h('td', { class: 'pname' }, h('div', { class: 'pn' }, avatar(p.id, p.state.tone), h('span', { class: 'strong lab' }, p.id), boardChip(p))),
      h('td', { class: 'ctr' }, h('span', { class: 'wins-n' + (p.live < p.total ? ' warn' : '') }, p.live + '/' + p.total)),
      h('td', {}, cs.length ? h('div', { class: 'cvs' }, cs.map(chip)) : h('span', { class: 'faint' }, 'no conversations'))];
    if (hc.f.git) cells.push(h('td', { class: 'mono' }, p.git ? h('span', { class: 'gitb' }, icon('branch', 'sm'), h('span', { class: 'lab' }, p.git.branch), p.git.changed ? tip(h('span', { class: 'warn' }, '*'), p.git.changed + ' changed') : '') : h('span', { class: 'faint' }, '—')));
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
  if (r.kind === 'conv') seeLater(r);
  if (r.kind === 'project' || (r.kind === 'window' && S.route.view !== 'project')) {
    const p = projectOf(r.kind === 'project' ? r.id : r.project);
    replace(PREVIEW, pvHead(avatar(p.id, p.state.tone, true), p.id, h('span', { class: 'pill ' + p.state.tone }, p.state.text)),
      kv(['root', pathText(p.root)], cap('tmux') ? ['windows', p.live + ' of ' + p.total + ' live'] : ['running', String(p.live)], ['git', h('span', { class: 'mono' }, p.git ? p.git.branch + ' · ' + (p.git.changed ? p.git.changed + ' changed' : 'clean') : '—')]),
      p.git && p.git.lines.length ? [h('h3', {}, icon('branch', 'sm'), 'Changes'), h('pre', { class: 'pre' }, p.git.lines.slice(0, 12).join('\n'))] : null,
      convList(p));
    return true;
  }
  if (r.kind === 'group') { replace(PREVIEW, pvHead(h('span', { class: 'av ghost lg' }, icon('dash')), 'Unassigned'), h('p', { class: 'muted' }, r.n + ' conversations without a project; m puts one in a project.')); return true; }
  return false;
}
export function homeEmpty() {
  const r = S.route;
  if (r.view === 'home' && cap('desk')) {
    return empty('folderPlus', 'No projects yet', 'A project is a folder you work in: its conversations, saved ones included, and its board.', btn('Add project', 'folderPlus', '', addProject, 'primary'));
  }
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
    if (r.kind === 'project') { if (can('ws.open')) act('ws.open', { project: r.id }); else go('#/project/' + encodeURIComponent(r.id)); }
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
