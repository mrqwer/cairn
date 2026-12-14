// cairn app: the home (projects with their conversations), the
// conversations (triage) and the command dock, over /ui/state, /ui/jobs
// and /events. Every action is an allowlisted id the server builds into a
// cairn argv (view.WebAction); the dock shows that argv before it runs
// and its output after. The DOM is built with createElement and text
// nodes only: no markup is ever parsed from data.
'use strict';

const SVGNS = 'http://www.w3.org/2000/svg';
const meta = (n) => document.querySelector('meta[name="' + n + '"]').content;
const CSRF = meta('cairn-csrf');
const READONLY = meta('cairn-readonly') === 'true';
const store = window.localStorage;

// ---------- DOM helpers ----------
function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'text') el.textContent = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? '' : String(v));
  }
  for (const c of kids.flat()) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}
// The icon set: one 24 px grid, 1.75 stroke, round caps (hand-drawn for
// cairn). Sizes come from the CSS (.ic: 20 px; 24 in the top bar and the
// rail, 16 in tables). Tool marks are generic shapes, not vendor logos.
const ICONS = {
  home: 'M3.5 10.5 12 3.5l8.5 7V19a1.5 1.5 0 0 1-1.5 1.5h-4.5v-6h-5v6H5A1.5 1.5 0 0 1 3.5 19z',
  chat: 'M20.5 11.5a8 8 0 0 1-11.7 7.1L4 20l1.4-4.5a8 8 0 1 1 15.1-4zM8.5 11.5h.01M12.5 11.5h.01M16.5 11.5h.01',
  folder: 'M3 6.5A1.5 1.5 0 0 1 4.5 5H9l2 2.5h8.5A1.5 1.5 0 0 1 21 9v9.5a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5z',
  folderPlus: 'M3 6.5A1.5 1.5 0 0 1 4.5 5H9l2 2.5h8.5A1.5 1.5 0 0 1 21 9v9.5a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5zM12 11v6M9 14h6',
  move: 'M3 6.5A1.5 1.5 0 0 1 4.5 5H9l2 2.5h8.5A1.5 1.5 0 0 1 21 9v9.5a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5zM8.5 14h7M13 11.5l2.5 2.5-2.5 2.5',
  users: 'M15.5 20v-1.5a3.5 3.5 0 0 0-3.5-3.5H7a3.5 3.5 0 0 0-3.5 3.5V20M9.5 11.5a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zM20.5 20v-1.5a3.5 3.5 0 0 0-2.6-3.4M15.5 4.6a3.5 3.5 0 0 1 0 6.8',
  user: 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4.5 20.5c.9-3.4 3.9-5.5 7.5-5.5s6.6 2.1 7.5 5.5',
  history: 'M3.5 12a8.5 8.5 0 1 0 2.6-6.1L3.5 8.5M3.5 4v4.5H8M12 7.5V12l3 2',
  pulse: 'M2.5 12h4l2.5-6.5 5 13 2.5-6.5h5',
  layers: 'M12 3.5 2.5 8.25 12 13l9.5-4.75zM2.5 12.25 12 17l9.5-4.75M2.5 16.25 12 21l9.5-4.75',
  search: 'M10.5 17.5a7 7 0 1 0 0-14 7 7 0 0 0 0 14zM20.5 20.5l-5-5',
  cmd: 'M9 9V6.75A2.25 2.25 0 1 0 6.75 9h10.5A2.25 2.25 0 1 0 15 6.75v10.5A2.25 2.25 0 1 0 17.25 15H6.75A2.25 2.25 0 1 0 9 17.25z',
  help: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM9.6 9.3a2.5 2.5 0 0 1 4.9.7c0 1.7-2.5 2.2-2.5 3.8M12 17h.01',
  play: 'M7.5 4.8v14.4a.8.8 0 0 0 1.2.7l11.3-7.2a.8.8 0 0 0 0-1.4L8.7 4.1a.8.8 0 0 0-1.2.7z',
  plus: 'M12 5v14M5 12h14',
  note: 'M14 3H6.5A1.5 1.5 0 0 0 5 4.5v15A1.5 1.5 0 0 0 6.5 21h11a1.5 1.5 0 0 0 1.5-1.5V8zM14 3v5h5M8.5 13h7M8.5 17h5',
  plan: 'M9 5H6.5A1.5 1.5 0 0 0 5 6.5v13A1.5 1.5 0 0 0 6.5 21h11a1.5 1.5 0 0 0 1.5-1.5v-13A1.5 1.5 0 0 0 17.5 5H15M9 3.5h6v3H9zM8.5 12l1.5 1.5 2.5-2.5M14 12.5h2M8.5 17h7.5',
  apply: 'M4 17.5l6-5.5-6-5.5M12 19h8',
  term: 'M4.5 4h15A1.5 1.5 0 0 1 21 5.5v13a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5v-13A1.5 1.5 0 0 1 4.5 4zM7 9l3 3-3 3M12.5 15h4.5',
  sync: 'M20 11a8 8 0 0 0-14.3-4.3L4 8.5M4 4v4.5h4.5M4 13a8 8 0 0 0 14.3 4.3l1.7-1.8M20 20v-4.5h-4.5',
  archive: 'M3.5 4h17v4h-17zM5 8v10.5A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5V8M10 12h4',
  unarchive: 'M3.5 4h17v4h-17zM5 8v10.5A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5V8M12 17v-5.5M9.5 14 12 11.5l2.5 2.5',
  star: 'M12 3.5l2.6 5.3 5.9.9-4.25 4.1 1 5.8L12 16.9l-5.25 2.7 1-5.8L3.5 9.7l5.9-.9z',
  flag: 'M5 21V4.5M5 4.5h11.5l-2.25 4 2.25 4H5',
  copy: 'M9.5 9h9A1.5 1.5 0 0 1 20 10.5v9a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 8 19.5v-9A1.5 1.5 0 0 1 9.5 9zM16 9V5.5A1.5 1.5 0 0 0 14.5 4h-9A1.5 1.5 0 0 0 4 5.5v9A1.5 1.5 0 0 0 5.5 16H8',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  x: 'M6.5 6.5l11 11M17.5 6.5l-11 11',
  chevR: 'M9.5 5.5 16 12l-6.5 6.5',
  chevD: 'M5.5 9.5 12 16l6.5-6.5',
  chevU: 'M5.5 14.5 12 8l6.5 6.5',
  alert: 'M10.3 4.3 2.8 17.5A2 2 0 0 0 4.5 20.5h15a2 2 0 0 0 1.7-3L13.7 4.3a2 2 0 0 0-3.4 0zM12 9.5v4M12 17h.01',
  info: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 11v5.5M12 7.5h.01',
  okc: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM8 12.5l2.75 2.75L16 10',
  xc: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM9 9l6 6M15 9l-6 6',
  clock: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 7v5l3.5 2',
  dash: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM8.5 12h7',
  eye: 'M2.5 12S6 5 12 5s9.5 7 9.5 7-3.5 7-9.5 7-9.5-7-9.5-7zM12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z',
  branch: 'M6.5 4v11M6.5 20.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM17.5 8.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM17.5 8.5c0 4.5-4 6-10.5 7.4',
  win: 'M4.5 4h15A1.5 1.5 0 0 1 21 5.5v13a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5v-13A1.5 1.5 0 0 1 4.5 4zM3 8.5h18M6.5 6.25h.01M9 6.25h.01',
  key: 'M7.5 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM11.5 12H21M17.5 12v3.5M20.5 12v2.5',
  login: 'M10 17l5-5-5-5M15 12H3.5M14.5 3.5h4A1.5 1.5 0 0 1 20 5v14a1.5 1.5 0 0 1-1.5 1.5h-4',
  pencil: 'M15.5 4.5a2.1 2.1 0 0 1 3 3L8 18l-4 1.5L5.5 15.5z',
  sliders: 'M4 6.5h9M17 6.5h3M4 12h3M11 12h9M4 17.5h11M19 17.5h1M15 4.5v4M9 10v4M17 15.5v4',
  undo: 'M9 14.5 4 9.5l5-5M4 9.5h10.5a5.5 5.5 0 0 1 0 11H11',
  stop: 'M7 6h10a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1z',
  clean: 'M19.5 20.5h-10L4.6 15.6a1.5 1.5 0 0 1 0-2.1L13.4 4.7a1.5 1.5 0 0 1 2.1 0l4.9 4.9a1.5 1.5 0 0 1 0 2.1L11.5 20.5M8 11l6 6',
  bell: 'M6 16.5V11a6 6 0 1 1 12 0v5.5l1.5 2h-15zM10 21a2.2 2.2 0 0 0 4 0',
  pause: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM10 9v6M14 9v6',
  off: 'M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16z',
  target: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 16.5a4.5 4.5 0 1 0 0-9 4.5 4.5 0 0 0 0 9zM12 12.5a.5.5 0 1 0 0-1 .5.5 0 0 0 0 1z',
  rows: 'M5 4h14a1.5 1.5 0 0 1 1.5 1.5v4A1.5 1.5 0 0 1 19 11H5a1.5 1.5 0 0 1-1.5-1.5v-4A1.5 1.5 0 0 1 5 4zM5 13h14a1.5 1.5 0 0 1 1.5 1.5v4A1.5 1.5 0 0 1 19 20H5a1.5 1.5 0 0 1-1.5-1.5v-4A1.5 1.5 0 0 1 5 13z',
  rowsTight: 'M5 3.5h14a1 1 0 0 1 1 1v3a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1v-3a1 1 0 0 1 1-1zM5 10.5h14a1 1 0 0 1 1 1v1a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1v-1a1 1 0 0 1 1-1zM5 15.5h14a1 1 0 0 1 1 1v3a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1v-3a1 1 0 0 1 1-1z',
  panel: 'M4.5 4h15A1.5 1.5 0 0 1 21 5.5v13a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5v-13A1.5 1.5 0 0 1 4.5 4zM14.5 4v16',
  link: 'M14 4h6v6M20 4l-9 9M18 14v4.5a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 4 18.5v-11A1.5 1.5 0 0 1 5.5 6H10',
  // tools: claude a four-point sparkle, codex a pair of brackets with a
  // slash, agy a lift (two chevrons up); any other tool a small robot.
  claude: 'M12 2.5c.7 4.9 4.6 8.8 9.5 9.5-4.9.7-8.8 4.6-9.5 9.5-.7-4.9-4.6-8.8-9.5-9.5 4.9-.7 8.8-4.6 9.5-9.5z',
  codex: 'M8 7 3.5 12 8 17M16 7l4.5 5-4.5 5M13.5 4.5l-3 15',
  agy: 'M5.5 12.5 12 6l6.5 6.5M5.5 19 12 12.5l6.5 6.5',
  bot: 'M6 8.5h12a1.5 1.5 0 0 1 1.5 1.5v8a1.5 1.5 0 0 1-1.5 1.5H6A1.5 1.5 0 0 1 4.5 18v-8A1.5 1.5 0 0 1 6 8.5zM12 8.5V5M12 5h.01M9.5 13.5v1M14.5 13.5v1',
};
// icon is an inline SVG of the set; cls adds classes (sm, lg, a tone).
function icon(name, cls) {
  const s = document.createElementNS(SVGNS, 'svg');
  s.setAttribute('viewBox', '0 0 24 24');
  s.setAttribute('aria-hidden', 'true');
  s.setAttribute('focusable', 'false');
  s.setAttribute('class', 'ic' + (cls ? ' ' + cls : ''));
  const p = document.createElementNS(SVGNS, 'path');
  p.setAttribute('d', ICONS[name] || ICONS.dash);
  s.append(p);
  return s;
}
// mark is cairn's own mark: three stacked stones.
function mark() {
  const s = document.createElementNS(SVGNS, 'svg');
  s.setAttribute('viewBox', '0 0 32 32');
  s.setAttribute('aria-hidden', 'true');
  s.setAttribute('class', 'mark');
  for (const [cy, rx, ry, op] of [[25.5, 12, 4.5, 1], [16.5, 8.5, 3.8, 0.78], [8.8, 5, 3.2, 0.56]]) {
    const e = document.createElementNS(SVGNS, 'ellipse');
    e.setAttribute('cx', '16');
    e.setAttribute('cy', String(cy));
    e.setAttribute('rx', String(rx));
    e.setAttribute('ry', String(ry));
    e.setAttribute('opacity', String(op));
    s.append(e);
  }
  return s;
}
const TOOL_ICON = { claude: 'claude', codex: 'codex', agy: 'agy', antigravity: 'agy' };
// toolMark is a tool's mark (a monochrome icon: the tools differ by its
// shape) and, unless bare, its name.
const toolIcon = (tool) => icon(TOOL_ICON[tool] || 'bot', 'tool');
function toolMark(tool, bare) {
  const ic = toolIcon(tool);
  return bare ? h('span', { class: 'tm', 'data-tip': tool }, ic) : h('span', { class: 'tm' }, ic, h('span', {}, tool));
}
// The conversation states: an icon and a tone each (spec: shown with a
// coloured pill plus an icon, never only a glyph).
const STATE_ICON = { waiting: 'bell', idle: 'pause', stopped: 'off' };
function stateIcon(c) {
  if (c.state === 'working' || c.state === 'starting') return h('span', { class: 'spin' + (c.state === 'starting' ? ' dashed' : ''), role: 'img', 'aria-label': c.state });
  return icon(STATE_ICON[c.state] || 'off', c.tone);
}
// statePill is a conversation's state: a pill when it asks for attention
// (waiting, working), quiet text with its icon otherwise.
function statePill(c) {
  const loud = c.state === 'waiting' || c.state === 'working' || c.state === 'starting';
  return h('span', { class: 'pill st ' + (loud ? c.tone : 'quiet ' + c.tone) }, stateIcon(c), h('span', {}, c.state));
}
// tip gives el a tooltip (and, when it shows no text, its accessible name).
function tip(el, text, named) {
  el.setAttribute('data-tip', text);
  if (named) el.setAttribute('aria-label', text.replace(/ \(.*\)$/, ''));
  return el;
}
// iconBtn is an icon-only button: a tooltip with its key, an aria-label.
function iconBtn(name, label, fn, key, cls) {
  const b = h('button', { class: 'iconbtn ' + (cls || ''), type: 'button', onclick: fn }, icon(name));
  return tip(b, label + (key ? ' (' + key + ')' : ''), true);
}
// The tooltip: one floating element for every [data-tip], shown after a
// short hover or at once on keyboard focus, kept inside the window.
let TIP = null, tipT = 0;
function showTip(el) {
  if (!TIP) { TIP = h('div', { class: 'tip', role: 'tooltip' }); document.body.append(TIP); }
  TIP.textContent = el.getAttribute('data-tip');
  const r = el.getBoundingClientRect();
  TIP.classList.add('on');
  const w = TIP.offsetWidth, ht = TIP.offsetHeight;
  let top = r.bottom + 8;
  if (top + ht > innerHeight - 8) top = r.top - ht - 8;
  TIP.style.left = Math.max(8, Math.min(innerWidth - w - 8, r.left + r.width / 2 - w / 2)) + 'px';
  TIP.style.top = top + 'px';
}
function hideTip() { clearTimeout(tipT); if (TIP) TIP.classList.remove('on'); }
document.addEventListener('mouseover', (e) => {
  const el = e.target.closest && e.target.closest('[data-tip]');
  clearTimeout(tipT);
  if (!el) { hideTip(); return; }
  tipT = setTimeout(() => { if (el.isConnected) showTip(el); }, 450);
});
document.addEventListener('focusin', (e) => { const el = e.target.closest && e.target.closest('[data-tip]'); if (el && el.matches(':focus-visible')) showTip(el); else hideTip(); });
document.addEventListener('focusout', hideTip);
document.addEventListener('mousedown', hideTip, true);
function replace(el, ...kids) { el.replaceChildren(...kids.flat().filter((k) => k !== null && k !== undefined && k !== false)); }

// ---------- time ----------
function age(ms) {
  if (!ms) return '—';
  const s = Math.max(0, Math.round((Date.now() - ms) / 1000));
  if (s < 60) return s + 's';
  if (s < 3600) return Math.floor(s / 60) + 'm';
  if (s < 86400) return Math.floor(s / 3600) + 'h';
  if (s < 86400 * 14) return Math.floor(s / 86400) + 'd';
  return Math.floor(s / 604800) + 'w';
}
function dur(a, b) {
  const ms = (b || Date.now()) - a;
  return ms < 1000 ? ms + ' ms' : ms < 60000 ? (ms / 1000).toFixed(1) + ' s' : Math.floor(ms / 60000) + 'm ' + Math.round((ms % 60000) / 1000) + 's';
}
const clockOf = (ms) => new Date(ms).toTimeString().slice(0, 8);

// ---------- state ----------
const S = {
  data: null, convs: new Map(), jobs: [], pend: [], route: { view: 'home' }, cur: {}, open: new Set(), picked: new Set(),
  filter: '', preview: store.getItem('cairn.preview') !== '0', dockOpen: store.getItem('cairn.dock') !== '0',
  dockH: +store.getItem('cairn.dockH') || 200, dockSel: null, sort: { key: 'age', asc: false }, tails: new Map(),
  history: null, prefix: null, mainKey: '', optimistic: new Map(), seen: new Map(),
  accounts: null, accountsAt: 0, usage: null, logins: new Map(), after: new Map(), dropOpt: [], curIdx: {}, offline: false,
};

// ---------- server ----------
async function getJSON(path) {
  const r = await fetch(path, { headers: { Accept: 'application/json' } });
  const body = await r.json().catch(() => ({ error: r.statusText }));
  if (!r.ok) throw new Error(body.error || r.statusText);
  return body;
}
async function postForm(path, fields) {
  const r = await fetch(path, { method: 'POST', body: new URLSearchParams({ csrf: CSRF, ...fields }) });
  const body = await r.json().catch(() => ({ error: r.status === 403 ? 'refused' : r.statusText }));
  if (!r.ok) throw new Error(body.error || r.statusText);
  return body;
}
let stateTimer = 0, stateSeq = 0, booted = false;
function refreshSoon(ms) { clearTimeout(stateTimer); stateTimer = setTimeout(loadState, ms === undefined ? 150 : ms); }
// loadState numbers its requests: an older answer arriving after a newer
// one is dropped. Optimistic rows stay until a state asked for after
// their job ended (S.dropOpt) arrives.
async function loadState() {
  const n = ++stateSeq;
  const drop = S.dropOpt;
  S.dropOpt = [];
  try {
    const d = await getJSON('/ui/state');
    if (n !== stateSeq) { S.dropOpt.push(...drop); return; }
    const fresh = new Set();
    for (const c of d.convs) {
      const old = S.convs.get(c.id);
      if (S.data && (!old || old.state !== c.state || old.at !== c.at)) fresh.add(c.id);
    }
    S.data = d;
    S.convs = new Map(d.convs.map((c) => [c.id, c]));
    for (const id of drop) S.optimistic.delete(id);
    S.fresh = fresh;
    if (S.route.view === 'history' || S.route.tab === 'history') loadHistory();
    if (S.route.view === 'accounts' || S.route.view === 'project' || S.accounts === null) loadAccounts();
    if (S.usage === null) loadUsage();
    render();
    // The route's link part (?sel=&do=) needs the conversations: it runs
    // once, after the first state actually applied (an older request
    // dropped above does not count).
    if (!booted) { booted = true; onRoute(); }
  } catch (e) {
    S.dropOpt.push(...drop);
    if (n === stateSeq) toast('crit', 'cannot load: ' + e.message);
  }
}
let jobsTimer = 0;
function jobsSoon() { clearTimeout(jobsTimer); jobsTimer = setTimeout(loadJobs, 80); }
async function loadJobs() {
  try {
    const js = await getJSON('/ui/jobs');
    for (const j of js) {
      const was = S.seen.get(j.id);
      if (was === false && j.done) jobDone(j);
      S.seen.set(j.id, j.done);
    }
    S.jobs = js;
    renderDock();
  } catch (e) { /* the stream retries */ }
}
// loadAccounts reads cairn account ls --json (through the server) at
// most every 3 s; a login being waited for ends when its account shows
// logged in.
let accountsBusy = false;
async function loadAccounts(force) {
  if (accountsBusy || (!force && Date.now() - S.accountsAt < 3000)) return;
  accountsBusy = true;
  try {
    S.accounts = await getJSON('/ui/accounts');
    for (const [k, w] of S.logins) {
      const a = S.accounts.accounts.find((x) => x.tool + '/' + x.name === k);
      if (a && a.logged_in) { S.logins.delete(k); toast('ok', '✓ ' + w.tool + ' account ' + w.name + ' is logged in'); }
    }
  } catch (e) {
    S.accounts = { error: e.message, accounts: [] };
  } finally {
    S.accountsAt = Date.now();
    accountsBusy = false;
  }
  if (S.route.view === 'accounts' || S.route.view === 'project') S.mainKey = '';
  render();
}
setInterval(() => { if (S.logins.size) loadAccounts(true); }, 3000);
// loadUsage reads the usage cache (force: refreshed now).
let usageBusy = false;
async function loadUsage(force) {
  if (usageBusy) return;
  usageBusy = true;
  try { S.usage = await getJSON('/ui/usage' + (force ? '?refresh=1' : '')); } catch (e) { /* the next poll retries */ } finally { usageBusy = false; }
  renderTop();
  if (S.route.view === 'accounts') { S.mainKey = ''; renderMain(); }
}
setInterval(() => loadUsage(), 15000);
const usageOf = (tool, name) => ((S.usage && S.usage.accounts) || []).find((u) => u.tool === tool && u.name === name);
const toneOf = (p) => (p >= 90 ? 'crit' : p >= 70 ? 'warn' : 'ok');
function resetsIn(ms) {
  const m = Math.round((ms - Date.now()) / 60000), d = Math.floor(m / 1440), hh = Math.floor((m % 1440) / 60);
  return !ms ? '' : m <= 0 ? 'reset' : 'resets in ' + (d ? d + 'd ' + hh + 'h' : hh ? hh + 'h ' + (m % 60) + 'm' : m + 'm');
}
function meter(w, stale) {
  const t = stale ? 'idle' : toneOf(w.percent), fill = h('span', { class: 'fill ' + t });
  fill.style.width = Math.max(0, Math.min(100, w.percent)) + '%';
  return tip(h('span', { class: 'meter' }, h('span', { class: 'ml' }, w.label), h('span', { class: 'track' }, fill), h('span', { class: 'mp ' + t }, Math.round(w.percent) + '%')),
    w.label + ' ' + Math.round(w.percent) + '% · ' + (resetsIn(w.resets_at) || '?') + (stale ? ' · stale' : ''));
}
function meters(u) {
  if (!u) return h('span', { class: 'faint' }, '—');
  if (!u.windows.length) return u.state === 'logged-out' ? h('span', { class: 'faint' }, '—') : tip(h('span', { class: u.state === 'login-expired' || u.state === 'error' ? 'warn' : 'faint' }, { 'login-expired': 'login expired', 'not-running': 'not running', idle: 'idle' }[u.state] || 'no figures'), u.note || u.state);
  // The table's order (5h, 7d, per model): columns line up; the narrow ones end first.
  const el = h('div', { class: 'meters' }, u.windows.slice(0, 3).map((w) => meter(w, u.stale)));
  return u.note ? tip(el, u.note) : el;
}
async function loadHistory() {
  try { S.history = await getJSON('/ui/history'); render(); } catch (e) { S.history = { error: e.message }; render(); }
}
// connect follows the event stream. The browser retries a dropped
// stream by itself, but a non-200 answer (503 at the server's cap, 401
// after a token change) or the server's "closed" ends it for good: then
// it reconnects here, waiting 1, 2, 4 … 30 s, and the top strip says
// "reconnecting…" until a stream opens.
let backoff = 1000;
function setOffline(v) {
  if (S.offline === v) return;
  S.offline = v;
  renderTop();
}
function connect() {
  const es = new EventSource('/events?screen=home');
  const again = () => {
    es.close();
    setOffline(true);
    setTimeout(connect, backoff);
    backoff = Math.min(backoff * 2, 30000);
  };
  es.addEventListener('changed', () => refreshSoon());
  es.addEventListener('job', () => jobsSoon());
  es.addEventListener('closed', again);
  es.onerror = () => { if (es.readyState === EventSource.CLOSED) again(); else setOffline(true); };
  es.onopen = () => { backoff = 1000; setOffline(false); refreshSoon(0); jobsSoon(); };
}

// ---------- the actions (the terminal UI's keys) ----------
const HINT = {
  'ws.open': 'запускает проект и переключает tmux · start the project, switch tmux to it',
  'agents.resume': 'продолжает разговор в его окне · resume the conversation in its window',
  'agents.new': 'новый разговор в проекте · new conversation in the project',
  'note.open': 'открывает заметку DevLog · open the DevLog note',
  'agents.name': 'переименовывает разговор · rename the conversation',
  'agents.move': 'переносит в проект · put in a project',
  'agents.mark.important': 'помечает важным · mark important',
  'agents.mark.open': 'помечает незавершённым · mark open (unfinished)',
  'agents.archive': 'архивирует (cairn undo вернёт) · archive (undoable)',
  'agents.unarchive': 'возвращает из архива · unarchive',
  'agents.clean': 'архивирует пустые разговоры · archive empty conversations',
  'ws.plan': 'показывает, что изменит apply · show what apply would change',
  'ws.apply': 'приводит tmux к конфигу · make tmux match the config',
  'ws.up': 'приводит все проекты к конфигу · sync every project with its config',
  'history.undo': 'отменяет изменение · undo a recorded change',
  doctor: 'проверяет систему · check what needs attention',
  'agents.switch': 'продолжает на другом аккаунте · continue on another account',
  'accounts.add': 'добавляет аккаунт (вход — отдельно) · add an account (log in next)',
  'accounts.login': 'вход в аккаунт в окне tmux · log in, in a tmux window',
  'accounts.default': 'аккаунт по умолчанию · default account',
  'accounts.ls': 'список аккаунтов · list the accounts',
  'ws.edit': 'открывает конфиг проекта в $EDITOR (окно tmux) · edit the project config in $EDITOR, in a tmux window',
};
// hintOf is the one-line hint of a command line ("cairn <verb> …"): its
// verbs, singular or plural noun (CLI v2 renames them), map to an action.
function hintOf(cmd) {
  let w = cmd.split(' ').slice(1);
  if (w[0] === '--socket') w = w.slice(2);
  w = w.map((x) => x.replace(/^--/, ''));
  const noun = { agent: 'agents', agents: 'agents', account: 'accounts', accounts: 'accounts', knowledge: 'note' }[w[0]];
  let id;
  if (w.includes('note') && w[0] === 'open') id = 'note.open';
  else if (w[0] === 'project' && w[1] === 'edit') id = 'ws.edit';
  else if (noun === 'agents' && w[1] === 'mark') id = w.includes('important') || w.includes('-important') ? 'agents.mark.important' : 'agents.mark.open';
  else if (noun) id = noun + '.' + ({ open: 'resume', rename: 'name', jump: 'resume' }[w[1]] || w[1]);
  else if (w[0] === 'sync') id = w.includes('plan') ? 'ws.plan' : w.length > 1 ? 'ws.apply' : 'ws.up';
  else id = { open: 'ws.open', plan: 'ws.plan', apply: 'ws.apply', up: 'ws.up', undo: 'history.undo', doctor: 'doctor' }[w[0]];
  return HINT[id] || '';
}
function convObject(cs) {
  const one = (c) => '"' + c.label + '" (' + c.tool + ' · ' + (c.project || 'unassigned') + ')';
  if (cs.length === 1) return one(cs[0]);
  const names = cs.slice(0, 3).map((c) => '"' + c.label + '"');
  if (cs.length > 3) names.push('+' + (cs.length - 3) + ' more');
  return cs.length + ' conversations: ' + names.join(', ');
}
// targets are the conversations an action acts on: the selection in the
// conversations view, else the current conversation.
function targets() {
  if (S.picked.size && (S.route.view === 'convs' || S.route.tab === 'conversations')) {
    return [...S.picked].map((id) => S.convs.get(id)).filter(Boolean);
  }
  const r = curRow();
  return r && r.kind === 'conv' ? [r.conv] : [];
}
function curProject() {
  if (S.route.view === 'project') return S.route.id;
  const r = curRow();
  if (!r) return '';
  if (r.kind === 'project') return r.id;
  return r.project || (r.conv && r.conv.project) || '';
}
// actionsFor are the actions of the current row (or selection) and the
// global ones, as the palette and the context menu list them.
function actionsFor() {
  const out = [];
  const add = (key, label, fn, cls, cli, ic) => out.push({ key, label, fn, cls, cli, icon: ic || ICON_OF[key] || 'chevR' });
  const r = curRow();
  const ts = targets();
  const pid = curProject();
  if (ts.length) {
    const live = ts.filter((c) => !c.archived), arch = ts.filter((c) => c.archived);
    if (ts.length === 1 && !ts[0].archived) add('Enter', 'resume · ' + convObject(ts), () => act('agents.resume', { conv: ts[0].id }, ts), '', 'cairn agent resume');
    if (ts.length === 1) add('r', 'rename · ' + convObject(ts), () => rename(ts[0]), '', 'cairn agent name');
    if (ts.length === 1 && ts[0].accounts) add('a', 'continue on account… · ' + convObject(ts), () => switchAccount(ts[0]), '', 'cairn agent switch');
    add('m', 'move to project · ' + convObject(ts), () => moveTo(ts), '', 'cairn agent move');
    const allImp = ts.every((c) => c.important), allOpen = ts.every((c) => c.open);
    add('*', (allImp ? 'unmark important · ' : 'mark important · ') + convObject(ts), () => act('agents.mark.important', { convs: ids(ts) }, ts), '', 'cairn agent mark');
    add('o', (allOpen ? 'mark done · ' : 'mark open · ') + convObject(ts), () => act('agents.mark.open', { convs: ids(ts) }, ts), '', 'cairn agent mark');
    if (live.length) add('d', 'archive · ' + convObject(live), () => act('agents.archive', { convs: ids(live) }, live), 'danger', 'cairn agent archive');
    if (arch.length) add('u', 'unarchive · ' + convObject(arch), () => act('agents.unarchive', { convs: ids(arch) }, arch), '', 'cairn agent unarchive');
  }
  if (pid) {
    if (r && r.kind === 'project' || S.route.view === 'project') add('Enter', 'open project · ' + pid, () => act('ws.open', { project: pid }), '', 'cairn open ' + pid);
    for (const [k, tool] of newTools()) add('n ' + k, 'new ' + tool + ' conversation · ' + pid, () => act('agents.new', { project: pid, tool }), '', 'cairn agent new ' + tool);
    add('N', 'open note · ' + pid, () => act('note.open', { project: pid }), '', 'cairn open ' + pid + ' --note');
    add('e', 'edit project config · ' + pid, () => act('ws.edit', { project: pid }), '', 'cairn project edit ' + pid);
    add('', 'plan · ' + pid, () => act('ws.plan', { project: pid }), '', 'cairn sync ' + pid + ' --plan', 'plan');
    add('', 'apply · ' + pid, () => act('ws.apply', { project: pid }), 'danger', 'cairn sync ' + pid, 'apply');
    add('', 'clean empty conversations · ' + pid, () => act('agents.clean', { project: pid }), 'danger', 'cairn agent clean --project=' + pid, 'clean');
  }
  add('', 'clean empty conversations · everywhere', () => act('agents.clean', {}), 'danger', 'cairn agent clean', 'clean');
  add('', 'sync every project (start what is missing)', () => act('ws.up', {}), 'danger', 'cairn sync', 'sync');
  add('', 'undo the last change', undoLast, 'danger', 'cairn undo', 'undo');
  add('g d', 'doctor', () => act('doctor', {}), '', 'cairn doctor');
  add('g w', 'go: home', () => go('#/'), '', '', 'home');
  add('g a', 'go: conversations', () => go('#/conversations/all'), '', '', 'chat');
  add('g h', 'go: history', () => go('#/history'), '', '', 'history');
  add('g u', 'go: accounts', () => go('#/accounts'), '', '', 'users');
  add('', 'add account', addAccount, '', 'cairn account add', 'user');
  if (pid) add('', 'default account · ' + pid, () => defaultAccount(pid), '', 'cairn account default', 'key');
  add('', DENSE() ? 'comfortable rows' : 'compact rows', toggleDensity, '', '', DENSE() ? 'rows' : 'rowsTight');
  add('L', 'toggle the Commands panel', toggleDock, '', '', 'term');
  add('?', 'help', help);
  return out;
}
const ids = (cs) => cs.map((c) => c.id).join(',');
// ICON_OF is the icon of an action by its key.
const ICON_OF = { Enter: 'play', r: 'pencil', a: 'key', m: 'move', '*': 'star', o: 'flag', d: 'archive', u: 'unarchive', 'n u': 'claude', 'n c': 'codex', 'n i': 'agy',
  N: 'note', e: 'sliders', 'g d': 'pulse', '?': 'help', L: 'term' };
// The row density: comfortable (44 px) or compact (32 px), remembered.
const DENSE = () => document.documentElement.dataset.density === 'compact';
function setDensity(compact) {
  document.documentElement.dataset.density = compact ? 'compact' : 'comfortable';
  store.setItem('cairn.density', compact ? 'compact' : 'comfortable');
  const b = TOP && TOP.querySelector('.density');
  if (b) { replace(b, icon(compact ? 'rowsTight' : 'rows')); tip(b, compact ? 'Comfortable rows' : 'Compact rows', true); b.setAttribute('aria-pressed', String(compact)); }
}
function toggleDensity() { setDensity(!DENSE()); }
function newTools() {
  const tools = (S.data && S.data.tools) || [];
  const pick = (names) => names.find((n) => tools.includes(n));
  return [['u', pick(['claude'])], ['c', pick(['codex'])], ['i', pick(['agy', 'antigravity'])]].filter((x) => x[1]);
}

// act previews action id with params (the server builds the argv), shows
// the command in the dock, asks when it destroys or has a preview (or
// opt.ask: a link started it), then runs it. items are the conversations
// it acts on (named in the question, updated at once and put back if it
// fails). Actions of this tab run one after another: a second key while
// one runs waits in the queue, shown in the Commands panel, instead of
// being refused. The promise is the job once it started (null if not).
let chain = Promise.resolve();
function act(id, params, items, opt) {
  if (READONLY) { toast('warn', 'read-only: this server refuses actions'); return Promise.resolve(null); }
  // The selection is cleared when this action, made on it, succeeds.
  const fromPick = !!(items && items.length && S.picked.size && items.every((c) => S.picked.has(c.id)));
  const pend = { key: 'p' + Date.now() + Math.random(), id, command: '…', started: Date.now(), state: 'queued' };
  S.pend.push(pend);
  S.dockSel = pend.key;
  renderDock();
  const started = chain.then(() => runAct(pend, id, params, items, { ...(opt || {}), fromPick }));
  chain = started.then((job) => (job && !job.done ? new Promise((res) => afterJob(job.id, res)) : null)).catch(() => null);
  return started;
}
async function runAct(pend, id, params, items, opt) {
  pend.state = 'preview';
  pend.started = Date.now();
  renderDock();
  const q = new URLSearchParams(params).toString();
  let doc;
  try {
    doc = await getJSON('/ui/action/' + id + (q ? '?' + q : ''));
  } catch (e) {
    pendEnd(pend, 'failed', e.message);
    return null;
  }
  pend.command = doc.command || id;
  renderDock();
  if (opt.ask || doc.refuse || doc.destructive || doc.preview || doc.confirmSlug) {
    const ok = await confirmRun(doc, items);
    if (!ok) { pendEnd(pend, 'cancelled', ''); return null; }
    if (typeof ok === 'string') params = { ...params, confirm: ok };
  }
  const mine = optimistic(id, items);
  pend.state = 'starting';
  renderDock();
  // Another tab's job may hold the runner: wait for it (up to 2 min).
  for (let tries = 0; ; tries++) {
    try {
      const job = await postForm('/ui/action/' + id, { ...params, digest: doc.digest });
      S.pend = S.pend.filter((p) => p !== pend);
      S.seen.set(job.id, job.done);
      S.dockSel = job.id;
      S.jobs = S.jobs.filter((j) => j.id !== job.id).concat([job]);
      afterJob(job.id, (j) => {
        S.dropOpt.push(...mine);
        if (j.code === 0 && opt.fromPick) { for (const c of items) S.picked.delete(c.id); renderMain(); }
      });
      if (!S.dockOpen) toggleDock();
      renderDock();
      jobsSoon();
      return job;
    } catch (e) {
      if (/^busy\b/.test(e.message) && tries < 160) {
        pend.state = 'waiting';
        pend.msg = e.message;
        renderDock();
        await new Promise((res) => setTimeout(res, 750));
        continue;
      }
      for (const id of mine) S.optimistic.delete(id);
      render();
      pendEnd(pend, 'failed', e.message);
      return null;
    }
  }
}
function pendEnd(pend, state, msg) {
  pend.state = state;
  pend.msg = msg;
  pend.ended = Date.now();
  if (state === 'failed') toast('crit', msg, pend.command);
  renderDock();
  setTimeout(() => { S.pend = S.pend.filter((p) => p !== pend); renderDock(); }, state === 'failed' ? 30000 : 4000);
}
// afterJob runs fn(job) when job id ends (as loadJobs sees it end).
function afterJob(id, fn) {
  if (!S.after.has(id)) S.after.set(id, []);
  S.after.get(id).push(fn);
}
function jobDone(j) {
  const tone = j.code === 0 ? 'ok' : j.tone === 'warn' ? 'warn' : 'crit';
  if (j.code !== 0 || !S.dockOpen) toast(tone, (j.code === 0 ? '✓ ' : '✗ ') + j.word + ' · ' + dur(j.started, j.ended), j.command);
  const then = S.after.get(j.id) || [];
  S.after.delete(j.id);
  for (const fn of then) fn(j);
  if (/^cairn (--socket \S+ )?accounts? /.test(j.command)) loadAccounts(true);
  refreshSoon(0);
}
// whenDone runs fn(job) once job id ended (at once when it has).
function whenDone(job, fn) {
  if (!job) return;
  if (job.done) fn(job); else afterJob(job.id, fn);
}
// optimistic shows the expected result of a conversation action until
// the state after its job arrives; it returns the ids it changed.
function optimistic(id, items) {
  const mine = [];
  if (!items) return mine;
  for (const c of items) {
    const o = { ...c };
    if (id === 'agents.archive') o.archived = true;
    else if (id === 'agents.unarchive') o.archived = false;
    else if (id === 'agents.mark.important') o.important = !items.every((x) => x.important);
    else if (id === 'agents.mark.open') o.open = !items.every((x) => x.open);
    else continue;
    S.optimistic.set(c.id, o);
    mine.push(c.id);
  }
  render();
  return mine;
}
const convOf = (id) => S.optimistic.get(id) || S.convs.get(id);
async function undoLast() {
  try {
    const hj = await getJSON('/ui/history');
    const ev = (hj.events || []).find((e) => e.latest) || (hj.events || []).find((e) => !e.undone);
    if (!ev) { toast('warn', 'nothing to undo'); return; }
    act('history.undo', { event: ev.id });
  } catch (e) { toast('crit', e.message); }
}
function rename(c) {
  ask('Rename ' + convObject([c]), c.label, 'name', (v) => v && act('agents.name', { conv: c.id, name: v }, [c]));
}
function moveTo(cs) {
  const ps = (S.data.projects || []).map((p) => p.id);
  pick('Move ' + convObject(cs) + ' to', ps.map((p) => ({ label: p, value: p })).concat([{ label: 'none (no project)', value: 'none' }]),
    (v) => act('agents.move', { convs: ids(cs), project: v }, cs));
}

// The accounts: the defaults of project, adding one (then its login in a
// tmux window, watched until it shows logged in), the default of a
// project, continuing a conversation on another account.
function projectAccounts(pid) { return ((S.accounts && S.accounts.accounts) || []).filter((a) => !a.default && a.projects.includes(pid)); }
function accountTools() { return [...new Set(((S.accounts && S.accounts.accounts) || []).map((a) => a.tool))]; }
async function login(tool, name) {
  const job = await act('accounts.login', { tool, account: name });
  whenDone(job, (j) => {
    if (j.code !== 0) return;
    S.logins.set(tool + '/' + name, { tool, name });
    toast('info', 'complete the login in tmux window "login ' + name + '"', 'cairn account login ' + tool + ' ' + name);
    loadAccounts(true);
  });
}
function addAccount() {
  const tools = accountTools().length ? accountTools() : ['claude', 'codex'];
  form('Add account', [{ name: 'tool', label: 'Tool', choices: tools }, { name: 'account', label: 'Name', placeholder: 'work', pattern: '^[a-z0-9][a-z0-9_-]*$' }], async (v) => {
    const job = await act('accounts.add', v);
    whenDone(job, (j) => { if (j.code === 0) login(v.tool, v.account); });
  });
}
function defaultAccount(pid) {
  const as = (S.accounts && S.accounts.accounts) || [];
  pick('Default account of ' + pid, as.map((a) => ({ label: a.tool + ' · ' + a.name + (a.projects.includes(pid) ? '  (now)' : ''), right: a.logged_in ? '' : 'not logged in', value: a })),
    (a) => act('accounts.default', { tool: a.tool, account: a.name, project: pid }));
}
function switchAccount(c) {
  const as = ((S.accounts && S.accounts.accounts) || []).filter((a) => a.tool === c.tool && a.name !== (c.account || 'main'));
  if (!as.length) { toast('warn', 'no other ' + c.tool + ' account: add one in Accounts'); loadAccounts(true); return; }
  pick('Continue ' + convObject([c]) + ' on', as.map((a) => ({ label: a.name, right: a.logged_in ? '' : 'not logged in', value: a })),
    (a) => act('agents.switch', { conv: c.id, account: a.name }, [c]));
}
// form asks for fields (a choice or a text with a pattern), then done(values).
function form(title, fields, done, ic) {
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
// card is a titled panel: an icon, a title, an optional count, its body.
function card(ic, title, body, cls, extra) {
  return h('section', { class: 'card ' + (cls || '') }, h('h3', {}, icon(ic), h('span', {}, title), extra || null), body);
}
// summary is the project overview's cards: the DevLog note, git, windows.
function summary(p) {
  if (!p) return null;
  const lines = (xs) => xs.length ? xs.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—');
  const note = p.note ? card('note', 'DevLog · ' + p.note.name, h('div', { class: 'callouts' },
    h('div', { class: 'callout' }, h('b', {}, icon('target', 'sm'), 'Сейчас'), lines(p.note.now)),
    h('div', { class: 'callout next' }, h('b', {}, icon('chevR', 'sm'), 'Следующий шаг'), lines(p.note.next))), 'wide')
    : card('note', 'DevLog note', h('p', { class: 'muted' }, 'none: note = "~/DevLog/…md" in the project file'), 'wide');
  const git = card('branch', 'Git', p.git ? [h('div', { class: 'stat' }, h('span', { class: 'mono strong' }, p.git.branch),
    h('span', { class: 'pill ' + (p.git.changed ? 'warn' : 'ok') }, p.git.changed ? p.git.changed + ' changed' : 'clean')),
  p.git.lines.length ? h('pre', { class: 'pre small' }, p.git.lines.slice(0, 5).join('\n')) : null] : h('p', { class: 'muted' }, 'not a repository'));
  const wins = card('win', 'Windows', p.windows.length ? h('ul', { class: 'wins' }, p.windows.slice(0, 6).map((w) => h('li', {}, h('span', { class: 'dot ' + (w.live ? 'ok' : '') }), h('span', { class: 'mono' }, w.key),
    h('span', { class: 'muted' }, w.live ? 'live' : 'not running'))), p.windows.length > 6 ? h('li', { class: 'muted' }, '+' + (p.windows.length - 6) + ' more') : null)
    : h('p', { class: 'muted' }, 'none'), '', h('span', { class: 'count' }, p.live + '/' + p.total));
  return h('div', { class: 'summary' }, note, git, wins);
}

// ---------- routes and rows ----------
function parseRoute() {
  const [path, query] = (location.hash.slice(1) || '/').split('?');
  const parts = path.split('/').filter(Boolean).map(decodeURIComponent);
  const qs = new URLSearchParams(query || '');
  let r = { view: 'home' };
  if (parts[0] === 'conversations') r = { view: 'convs', tab: parts[1] || 'all' };
  else if (parts[0] === 'project' && parts[1]) r = { view: 'project', id: parts[1], tab: parts[2] || 'overview' };
  else if (parts[0] === 'history') r = { view: 'history' };
  else if (parts[0] === 'accounts') r = { view: 'accounts' };
  r.qs = qs;
  return r;
}
const go = (hash) => { if (location.hash !== hash) location.hash = hash; else onRoute(); };
function viewKey() { return S.route.view + ':' + (S.route.id || '') + ':' + (S.route.tab || ''); }
function words() { return S.filter.toLowerCase().split(/\s+/).filter(Boolean); }
function fuzzy(w, s) {
  s = (s || '').toLowerCase();
  if (s.includes(w)) return true;
  let i = 0;
  for (const ch of s) if (ch === w[i] && ++i === w.length) return true;
  return false;
}
// matches: every word matches inside one of the fields.
const matches = (fields, ws) => ws.every((w) => fields.some((f) => fuzzy(w, f)));
const convFields = (c) => [c.label, c.title, c.tool, c.project, c.state];

function homeRows() {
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
const TABS = [['all', 'all'], ['project', 'this project'], ['unassigned', 'unassigned'], ['open', 'open'], ['important', 'important'], ['archived', 'archived']];
function keepTab(tab, c, pid) {
  if (tab === 'archived') return c.archived;
  if (c.archived) return false;
  if (tab === 'project') return c.project === pid;
  if (tab === 'unassigned') return !c.project;
  if (tab === 'open') return c.open;
  if (tab === 'important') return c.important;
  return true;
}
const STATE_RANK = { waiting: 0, working: 1, starting: 1, queued: 1 };
const SORTS = {
  label: (a, b) => a.label.localeCompare(b.label), tool: (a, b) => a.tool.localeCompare(b.tool),
  project: (a, b) => (a.project || '~').localeCompare(b.project || '~'),
  state: (a, b) => (STATE_RANK[a.state] ?? 5) - (STATE_RANK[b.state] ?? 5) || a.state.localeCompare(b.state),
  age: (a, b) => b.at - a.at,
};
function convRows(tab, pid) {
  const ws = words();
  const out = [];
  for (const c0 of S.data.convs) {
    const c = convOf(c0.id);
    if (keepTab(tab, c, pid) && matches(convFields(c), ws)) out.push(c);
  }
  const f = SORTS[S.sort.key] || SORTS.age;
  out.sort((a, b) => (S.sort.asc ? -1 : 1) * f(a, b) || a.id.localeCompare(b.id));
  return out.map((c) => ({ key: 'c:' + c.id, kind: 'conv', id: c.id, conv: c, project: c.project }));
}
function tabCount(tab, pid) { return S.data.convs.reduce((n, c) => n + (keepTab(tab, convOf(c.id), pid) ? 1 : 0), 0); }
function accountRows() {
  const ws = words();
  return ((S.accounts && S.accounts.accounts) || []).filter((a) => matches([a.tool, a.name, a.projects.join(' ')], ws))
    .map((a) => ({ key: 'a:' + a.tool + '/' + a.name, kind: 'account', id: a.tool + '/' + a.name, a }));
}
function rowsNow() {
  if (!S.data) return [];
  const r = S.route;
  if (r.view === 'home') return homeRows();
  if (r.view === 'accounts') return accountRows();
  if (r.view === 'convs') return convRows(r.tab, lastProject());
  if (r.view === 'project') {
    if (r.tab === 'conversations' || r.tab === 'overview') return convRows('project', r.id);
    if (r.tab === 'windows') {
      const p = projectOf(r.id);
      return p ? p.windows.map((w) => ({ key: 'w:' + p.id + '/' + w.key, kind: 'window', id: w.key, w, project: p.id })) : [];
    }
  }
  return [];
}
const projectOf = (id) => S.data && S.data.projects.find((p) => p.id === id);
function lastProject() { return S.lastProject || (S.data && S.data.projects[0] && S.data.projects[0].id) || ''; }
let ROWS = [];
// curRow is the cursor's row; when that row left the view (archived in
// "all"), the row now at its place, like the terminal UI.
function curRow() {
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
function setCur(key, scroll) {
  S.cur[viewKey()] = key;
  const ci = ROWS.findIndex((x) => x.key === key);
  if (ci >= 0) S.curIdx[viewKey()] = ci;
  const r = ROWS.find((x) => x.key === key);
  if (r && (r.project || r.kind === 'project')) S.lastProject = r.kind === 'project' ? r.id : r.project || S.lastProject;
  markCur(scroll);
  renderPreview();
}
function move(n) {
  if (!ROWS.length) return;
  const i = Math.max(0, ROWS.findIndex((r) => r === curRow()));
  const j = Math.min(ROWS.length - 1, Math.max(0, i + n));
  setCur(ROWS[j].key, true);
}

// ---------- rendering ----------
const app = document.getElementById('app');
let TOP, RAIL, MAIN, DOCK, TOASTS, FILTER;
function shell() {
  FILTER = h('input', { type: 'search', placeholder: 'Filter', 'aria-label': 'filter', spellcheck: 'false', autocomplete: 'off',
    oninput: () => { S.filter = FILTER.value; renderMain(); }, onkeydown: filterKey });
  TOP = h('header', { class: 'top' });
  RAIL = h('nav', { class: 'rail', 'aria-label': 'projects' });
  MAIN = h('main', { class: 'main' });
  DOCK = h('section', { class: 'dock', 'aria-label': 'commands' });
  // The toasts live in the Commands panel's bar: they cover nothing.
  TOASTS = h('div', { class: 'toasts', 'aria-live': 'polite', onclick: (e) => e.stopPropagation() });
  replace(app, TOP, RAIL, MAIN, DOCK);
  const density = iconBtn('rows', 'Compact rows', toggleDensity, '', 'density');
  replace(TOP, h('a', { class: 'brand', href: '#/', 'aria-label': 'cairn home' }, mark(), h('span', {}, 'cairn')), h('div', { class: 'strip' }), h('div', { class: 'grow' }),
    h('label', { class: 'search' }, icon('search'), FILTER, tip(h('span', { class: 'kbd' }, '/'), 'Filter as you type (/)')),
    h('div', { class: 'tools' }, density, iconBtn('panel', 'Preview', togglePreview, 'Ctrl-/'), iconBtn('term', 'Commands panel', toggleDock, 'L'),
      iconBtn('cmd', 'Command palette', palette, ': or Ctrl-P'), iconBtn('help', 'Keys and help', help, '?')),
    h('span', { class: 'clock', 'aria-label': 'time' }));
  TOP.insertBefore(h('span', { class: 'uchip' }), TOP.querySelector('.grow'));
  setDockHeight();
}
function togglePreview() {
  S.preview = !S.preview;
  store.setItem('cairn.preview', S.preview ? '1' : '0');
  S.mainKey = '';
  S.slide = true;
  renderMain();
}
function render() {
  renderTop();
  renderRail();
  renderMain();
  renderDock();
}
// PART_ICON picks an icon for a part of the top strip by its words.
function partIcon(p) {
  const t = p.text;
  if (/waiting/.test(t)) return icon('bell');
  if (/working/.test(t)) return h('span', { class: 'spin sm' });
  if (/MUST|daily|\/day/.test(t)) return icon('target');
  if (/drift/.test(t)) return icon('sync');
  if (/doctor/.test(t)) return icon('pulse');
  if (/quiet/.test(t)) return icon('check');
  return icon(p.tone === 'crit' ? 'alert' : 'info');
}
function renderTop() {
  const strip = TOP.querySelector('.strip');
  const d = S.data;
  if (!d) { replace(strip, h('span', { class: 'part idle' }, h('span', { class: 'spin sm' }), S.offline ? 'reconnecting…' : 'loading…')); return; }
  const parts = (d.now.length ? d.now : [{ text: 'all quiet', tone: 'ok' }]).map((p) => h('span', { class: 'part ' + p.tone }, partIcon(p), h('span', {}, p.text.replace(/^[●◐◌○·◆◇▲△!✗✓]\s*/u, ''))));
  if (READONLY) parts.unshift(h('span', { class: 'part warn' }, icon('eye'), 'read-only'));
  if (S.offline) parts.unshift(tip(h('span', { class: 'part warn' }, h('span', { class: 'spin sm' }), 'reconnecting…'), 'the live updates stopped; the page reconnects by itself'));
  replace(strip, parts);
  renderUsageChip();
}
// renderUsageChip: the fullest window of any account, to Accounts.
function renderUsageChip() {
  const us = ((S.usage && S.usage.accounts) || []).filter((u) => u.windows.length);
  const u = us.reduce((a, b) => (b.worst > a.worst ? b : a), us[0]);
  const w = u && u.windows.reduce((a, b) => (b.percent > a.percent ? b : a));
  replace(TOP.querySelector('.uchip'), u ? tip(h('a', { class: 'part ' + (u.stale ? 'idle' : toneOf(u.worst)), href: '#/accounts' }, icon('pulse'),
    u.tool + (u.name === 'main' ? '' : '@' + u.name) + ' ' + w.label + ' ' + Math.round(w.percent) + '%'), 'fullest plan window · ' + resetsIn(w.resets_at)) : null);
}
function railItem(hash, ic, name, right, on) {
  return h('a', { class: 'ritem' + (on ? ' on' : ''), href: hash, 'aria-current': on ? 'page' : null }, ic, h('span', { class: 'name' }, name), right);
}
// avatar is a project's badge: its initial on a neutral square, with a
// dot of its state.
function avatar(id, tone, big) {
  return h('span', { class: 'av' + (big ? ' lg' : ''), 'aria-hidden': 'true' }, (id[0] || '?').toUpperCase(), h('span', { class: 'dot ' + tone }));
}
function railSig() {
  return JSON.stringify([viewKey(), S.data && S.data.projects.map((p) => [p.id, p.state.tone, p.convs.length]), S.data && S.data.convs.length,
    S.accounts && S.accounts.accounts.map((a) => a.name + a.logged_in)]);
}
// count is a small number chip; tone colours it, ic adds an icon.
function count(n, tone, ic, tipText) {
  const el = h('span', { class: 'count ' + (tone || '') }, ic || null, String(n));
  return tipText ? tip(el, tipText) : el;
}
let lastRail = '';
function renderRail() {
  const d = S.data;
  const sig = railSig() + (d ? d.convs.map((c) => c.state[0]).join('') : '');
  if (sig === lastRail) return;
  lastRail = sig;
  const r = S.route;
  if (!d) { replace(RAIL, [0, 1, 2, 3, 4, 5].map(() => h('div', { class: 'ritem skelr' }, h('span', { class: 'sk av' }), h('span', { class: 'sk' })))); return; }
  const live = d.convs.filter((c) => !c.archived);
  const waiting = live.filter((c) => c.state === 'waiting').length;
  const items = [
    railItem('#/', icon('home'), 'Home', count(d.projects.length), r.view === 'home'),
    railItem('#/conversations/all', icon('chat'), 'Conversations', waiting ? count(waiting, 'warn', icon('bell'), waiting + ' waiting for you') : count(live.length), r.view === 'convs'),
    d.projects.length ? h('h4', {}, 'Projects') : null,
  ].filter(Boolean);
  for (const p of d.projects) {
    const cs = p.convs.map(convOf).filter(Boolean);
    const nw = cs.filter((c) => !c.archived && c.state === 'waiting').length, nk = cs.filter((c) => !c.archived && c.state === 'working').length;
    const badge = nw || nk ? h('span', { class: 'badges' }, nw ? count(nw, 'warn', icon('bell'), nw + ' waiting') : null, nk ? count(nk, 'info', h('span', { class: 'spin xs' }), nk + ' working') : null) : null;
    const it = railItem('#/project/' + encodeURIComponent(p.id), avatar(p.id, p.state.tone), p.id, badge, r.view === 'project' && r.id === p.id);
    it.classList.add('pj');
    items.push(tip(it, p.id + ' · ' + p.state.text));
  }
  const accts = (S.accounts && S.accounts.accounts) || [];
  const out = accts.filter((a) => !a.logged_in).length;
  items.push(h('h4', {}, 'System'), railItem('#/accounts', icon('users'), 'Accounts', accts.length ? (out ? count(out + ' out', 'warn', null, out + ' not logged in') : count(accts.length)) : null, r.view === 'accounts'),
    railItem('#/history', icon('history'), 'History', null, r.view === 'history'),
    h('a', { class: 'ritem', href: '#', onclick: (e) => { e.preventDefault(); act('doctor', {}); } }, icon('pulse'), h('span', { class: 'name' }, 'Doctor'), h('span', { class: 'kbd' }, 'g d')),
    h('a', { class: 'ritem', href: '/workspaces' }, icon('layers'), h('span', { class: 'name' }, 'Classic pages'), icon('link', 'sm muted')));
  replace(RAIL, items);
  fades(RAIL);
}

// head is a page header: crumbs, the title (an icon or avatar first), a
// one-line summary, the actions on the right.
function head(crumb, lead, title, facts, actions, pill, cls) {
  return h('div', { class: 'head ' + (cls || '') }, h('div', { class: 'hl' }, crumb ? h('div', { class: 'crumbs' }, h('a', { href: '#/' }, 'Home'), icon('chevR', 'sm'), h('span', {}, crumb)) : null,
    h('h1', { class: 'title' }, lead, h('span', {}, title), pill || null), facts ? h('div', { class: 'facts' }, facts) : null), h('div', { class: 'actions' }, actions));
}
const fact = (n, word, tone) => h('span', {}, h('b', { class: tone || '' }, String(n)), ' ' + word);
function headOf() {
  const r = S.route;
  const d = S.data;
  if (r.view === 'project') {
    const p = projectOf(r.id);
    if (!p) return head(r.id, icon('folder'), 'No project ' + r.id, null, []);
    const facts = [h('span', {}, icon('win', 'sm'), h('b', {}, p.live + '/' + p.total), ' windows live'), h('span', {}, icon('chat', 'sm'), h('b', {}, p.convs.length), ' conversations')];
    if (p.git) facts.push(h('span', { class: 'mono' }, icon('branch', 'sm'), h('b', {}, p.git.branch), p.git.changed ? h('span', { class: 'warn' }, ' · ' + p.git.changed + ' changed') : ''));
    if (p.changes) facts.push(h('span', {}, icon('plan', 'sm'), 'plan ', h('b', { class: 'warn' }, p.changes + ' changes')));
    for (const a of projectAccounts(p.id)) facts.push(h('span', {}, icon('key', 'sm'), a.tool + ' account ', h('b', {}, a.name)));
    const btns = [btn('Open', 'play', 'Enter', () => act('ws.open', { project: p.id }), 'primary')];
    const news = newTools().map(([k, tool]) => btn(tool, TOOL_ICON[tool] || 'bot', 'n ' + k, () => act('agents.new', { project: p.id, tool }), 'tool'));
    if (news.length) btns.push(h('div', { class: 'group', role: 'group', 'aria-label': 'new conversation' }, news));
    if (p.note) btns.push(btn('Note', 'note', 'N', () => act('note.open', { project: p.id })));
    btns.push(btn('Plan', 'plan', '', () => act('ws.plan', { project: p.id })));
    if (S.accounts && S.accounts.accounts.length) btns.push(btn('Account', 'key', '', () => defaultAccount(p.id)));
    const ap = btn(p.changes ? 'Apply ' + p.changes : 'Apply', 'apply', '', () => act('ws.apply', { project: p.id }), 'danger');
    if (!p.changes) ap.disabled = true;
    btns.push(ap);
    return head(p.id, avatar(p.id, p.state.tone, true), p.id, facts, btns, h('span', { class: 'pill ' + p.state.tone }, h('span', { class: 'dot ' + p.state.tone }), p.state.text), 'stack');
  }
  if (r.view === 'convs') {
    const live = d.convs.filter((c) => !c.archived);
    const w = live.filter((c) => c.state === 'waiting').length, k = live.filter((c) => c.state === 'working').length;
    return head('Conversations', icon('chat', 'lead'), 'Conversations', [fact(live.length, 'live'), w ? fact(w, 'waiting', 'warn') : null, k ? fact(k, 'working', 'info') : null, fact(d.convs.length - live.length, 'archived')],
      [btn('Clean empty', 'clean', '', () => act('agents.clean', {}), 'danger')]);
  }
  if (r.view === 'accounts') {
    const as = (S.accounts && S.accounts.accounts) || [];
    const tools = [...new Set(as.map((a) => a.tool))];
    const out = as.filter((a) => !a.logged_in).length;
    return head('Accounts', icon('users', 'lead'), 'Accounts', [fact(as.length, 'accounts'), fact(tools.length, 'tools'), fact(as.length - out, 'logged in', as.length - out ? 'ok' : ''), out ? fact(out, 'logged out', 'warn') : null], [btn('Add account', 'plus', '', addAccount, 'primary')]);
  }
  if (r.view === 'history') {
    return head('History', icon('history', 'lead'), 'History', [h('span', {}, 'every change cairn recorded; undo takes one back')], [btn('Undo last', 'undo', '', undoLast, 'danger')]);
  }
  const live = d.convs.filter((c) => !c.archived);
  const busy = live.filter((c) => c.state === 'working').length, wait = live.filter((c) => c.state === 'waiting').length;
  return head(null, icon('home', 'lead'), 'Home', [fact(d.projects.length, d.projects.length === 1 ? 'project' : 'projects'), fact(live.length, 'conversations'),
    wait ? fact(wait, 'waiting', 'warn') : null, busy ? fact(busy, 'working', 'info') : null],
  [btn('Sync', 'sync', '', () => act('ws.up', {}), 'danger'), btn('Doctor', 'pulse', 'g d', () => act('doctor', {}))]);
}
function btn(label, ic, key, fn, cls) {
  const b = h('button', { class: 'btn ' + (cls || ''), type: 'button', onclick: fn }, ic ? icon(ic, cls === 'tool' ? 'tool' : '') : null, label, key ? h('span', { class: 'kbd' }, key) : null);
  if (READONLY) b.disabled = true;
  return b;
}
function tabsOf() {
  const r = S.route;
  const tab = (on, label, n, ic, fn) => h('button', { class: 'tab' + (on ? ' on' : ''), role: 'tab', 'aria-selected': String(on), onclick: fn }, ic ? icon(ic) : null, label, n !== undefined && n !== null ? h('span', { class: 'count' }, n) : null);
  if (r.view === 'convs') {
    const pid = lastProject();
    const ic = { all: 'chat', project: 'folder', unassigned: 'dash', open: 'flag', important: 'star', archived: 'archive' };
    return h('div', { class: 'tabs', role: 'tablist' }, TABS.map(([t, label]) => tab(r.tab === t, t === 'project' ? 'project ' + pid : label, tabCount(t, pid), ic[t], () => go('#/conversations/' + t))));
  }
  if (r.view === 'project') {
    const p = projectOf(r.id);
    const tabs = [['overview', 'Overview', null, 'home'], ['conversations', 'Conversations', p && p.convs.length, 'chat'], ['windows', 'Windows', p && p.total, 'win'], ['git', 'Git', null, 'branch'], ['note', 'Note', null, 'note'], ['history', 'History', null, 'history']];
    return h('div', { class: 'tabs', role: 'tablist' }, tabs.map(([t, label, n, ic]) => tab(r.tab === t, label, n, ic, () => go('#/project/' + encodeURIComponent(r.id) + '/' + t))));
  }
  return null;
}

// the table of the view: columns, then rows patched by key.
function columns() {
  const v = S.route.view;
  if (v === 'home') return homeCols().cols;
  if (S.route.tab === 'windows') return [['', 'g'], ['Window', 'name'], ['State', 'state', '160px']];
  if (v === 'accounts') return [['', 'g'], ['Account', 'name'], ['Status', 'state', '144px'], ['Limits', 'limits'], ['Running', 'num', '92px'], ['Default for', 'projects', '152px']];
  if (v === 'project') return [['', 'g'], ['', 'g'], ['Conversation', 'label'], ['Tool', 'tool', '104px'], ['State', 'state', '124px'], ['Age', 'age', '72px']];
  return [['', 'g'], ['', 'g'], ['Conversation', 'label'], ['Tool', 'tool', '104px'], ['Project', 'project', '136px'], ['State', 'state', '124px'], ['Age', 'age', '72px']];
}
// homeCols are the home's columns: Conversations takes the rest (at least
// half the table); git, note and plan only when a project has one; up to
// three conversations per row when the table is wide.
function homeCols() {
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
function chip(x) {
  return tip(h('span', { class: 'cv ' + x.tone }, stateIcon(x), h('span', { class: 'lab' }, x.label), toolMark(x.tool, true), h('span', { class: 'age' }, age(x.at))),
    (x.title || x.label) + ' · ' + x.tool + ' · ' + x.state);
}
function chev(open) { return h('span', { class: 'chev' + (open ? ' open' : '') }, icon('chevR', 'sm')); }
function rowCells(r) {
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
  if (r.kind === 'account') {
    const a = r.a;
    // projects lists every project launching on it (the default's too).
    const n = a.projects.length, many = n + (n === 1 ? ' project' : ' projects');
    const where = a.default ? two('default', n ? many : null) : n ? tip(two(a.projects.slice(0, 2).join(', '), n > 2 ? many : ''), a.projects.join(', ')) : h('span', { class: 'faint' }, '—');
    const st = a.logged_in ? h('span', { class: 'pill ok' }, icon('okc'), 'logged in') : S.logins.has(r.id) ? h('span', { class: 'pill info' }, h('span', { class: 'spin xs' }), 'waiting for login…') : h('span', { class: 'pill warn' }, icon('alert'), 'logged out');
    const u = usageOf(a.tool, a.name);
    const who = [a.tool, u && u.email, u && u.plan].filter(Boolean).join(' · ');
    return [h('td', { class: 'g' }, icon('user', 'muted')), h('td', { class: 'strong' }, two(h('span', {}, toolMark(a.tool, true), ' ' + a.name, a.default ? h('span', { class: 'tag' }, 'default') : null), who)),
      h('td', {}, st), h('td', {}, meters(u)),
      h('td', { class: 'num' }, a.running ? count(a.running, 'info', h('span', { class: 'spin xs' }), a.running + ' running') : h('span', { class: 'faint' }, '—')), h('td', {}, where)];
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
  return [h('td', { class: 'g' }, h('span', { class: 'check', role: 'checkbox', tabindex: '-1', 'aria-label': 'select', 'aria-checked': String(S.picked.has(c.id)), onclick: (e) => { e.stopPropagation(); togglePick(c.id); } }, icon('check'))),
    h('td', { class: 'g' }, stateIcon(c)), h('td', { class: 'strong', title: c.title || '' }, labelCell(c)), h('td', {}, toolMark(c.tool)),
    S.route.view === 'project' ? null : h('td', {}, c.project ? h('span', { class: 'proj' }, icon('folder', 'sm'), c.project) : h('span', { class: 'faint' }, '—')), h('td', {}, statePill(c)), h('td', { class: 'age' }, age(c.at))].filter(Boolean);
}
// two is a cell of two lines: the value, then a muted note under it.
function two(a, b) { return h('div', { class: 'two' }, h('span', {}, a), b ? h('span', { class: 'muted' }, b) : null); }
function acct(c) { return c.account && c.account !== 'main' ? tip(h('span', { class: 'acct' }, icon('key', 'xs'), c.account), 'account ' + c.account) : null; }
// labelCell is a conversation's label (cut with an ellipsis) then its
// marks and account chip, which stay whole.
function labelCell(c, noMarks) { return h('div', { class: 'lc' }, h('span', { class: 'lab' }, c.label), noMarks ? null : marks(c), acct(c)); }
// pathText is a path on one line, cut from the left when it does not fit
// (its end names the place); the whole path is its tooltip.
function pathText(p) { return tip(h('span', { class: 'mono path' }, h('bdi', {}, String(p || ''))), String(p || '')); }
// fades marks a scrolling box whose content goes on past its top or bottom
// edge (the CSS fades that edge); it follows the box's scrolling.
const FADED = new WeakSet();
function fades(el) {
  if (!el) return;
  const upd = () => {
    el.classList.toggle('fade-t', el.scrollTop > 2);
    el.classList.toggle('fade-b', el.scrollTop + el.clientHeight < el.scrollHeight - 2);
  };
  if (!FADED.has(el)) { FADED.add(el); el.addEventListener('scroll', upd, { passive: true }); new ResizeObserver(upd).observe(el); }
  upd();
}
function marks(c) {
  if (!c.important && !c.open) return null;
  return h('span', { class: 'marks' }, c.important ? tip(icon('star', 'xs imp'), 'important') : null, c.open ? tip(icon('flag', 'xs opn'), 'open (unfinished)') : null);
}
function sigOf(r) {
  const c = r.conv;
  if (r.kind === 'account') return JSON.stringify([r.a, S.logins.has(r.id), usageOf(r.a.tool, r.a.name), Math.floor(Date.now() / 60000)]);
  if (c) return [r.kind, c.label, c.title, c.tool, c.project, c.state, age(c.at), c.open, c.important, c.archived, c.account, S.picked.has(c.id), S.route.view, S.colSig].join('|');
  if (r.kind === 'project') {
    const p = r.p;
    return JSON.stringify([p, S.open.has(r.key), S.colSig, p.convs.slice(0, 4).map((id) => { const x = convOf(id); return x && [x.state, x.label, age(x.at), x.archived]; })]);
  }
  return JSON.stringify([r.kind, r.w, r.n, S.open.has(r.key), S.route.view, S.colSig]);
}
let TBODY = null, ROWMAP = new Map(), LIST = null, PREVIEW = null;
function renderMain() {
  if (!S.data) { skeleton(); return; }
  const key = viewKey();
  if (S.route.view === 'home') {
    const sig = homeCols().sig;
    if (sig !== S.colSig) { S.colSig = sig; S.mainKey = ''; }
  }
  if (key !== S.mainKey) buildMain(key);
  const r = S.route;
  if (r.view === 'home') renderNeeds();
  if (r.view === 'history' || (r.view === 'project' && ['git', 'note', 'history'].includes(r.tab))) { renderPanel(); ROWS = []; renderPreview(); return; }
  ROWS = rowsNow();
  patchRows();
  renderBulk();
  renderPreview();
}
function buildMain(key) {
  S.mainKey = key;
  ROWMAP = new Map();
  S.built = Date.now();
  const r = S.route;
  const wantPreview = r.view === 'home' || r.view === 'convs' || r.view === 'accounts' || (r.view === 'project' && (r.tab === 'overview' || r.tab === 'conversations'));
  LIST = h('div', { class: 'listwrap', tabindex: '-1' });
  PREVIEW = h('aside', { class: 'preview pv' + (S.slide ? ' slide' : ''), 'aria-label': 'preview' });
  S.slide = false;
  const body = h('div', { class: 'body' + (S.preview && wantPreview ? '' : ' nopreview') }, LIST, wantPreview ? PREVIEW : null);
  const probs = S.data.problems.length ? h('div', { class: 'problems', role: 'status' }, icon('alert', 'warn'), h('div', {}, S.data.problems.map((p) => h('div', {}, p.msg, p.fix ? h('span', { class: 'muted mono' }, '  fix: ' + p.fix) : null)))) : null;
  replace(MAIN, h('div', { class: 'page' }, headOf(), r.view === 'home' ? h('div', { class: 'needslot' }) : null, tabsOf(), probs, r.view === 'project' && r.tab === 'overview' ? summary(projectOf(r.id)) : null, h('div', { class: 'bulkslot' })), body);
  if (r.view === 'history' || (r.view === 'project' && ['git', 'note', 'history'].includes(r.tab))) return;
  const cols = columns();
  const sortable = r.view !== 'home' && r.tab !== 'windows';
  const thead = h('thead', {}, h('tr', {}, cols.map(([label, cls, w]) => {
    const sorted = sortable && S.sort.key === cls;
    const th = h('th', { class: cls + (sorted ? ' sorted' + (S.sort.asc ? ' asc' : '') : '') + (sortable && SORTS[cls] ? ' sortable' : ''), 'aria-sort': sorted ? (S.sort.asc ? 'ascending' : 'descending') : null },
      h('span', {}, label), sorted ? icon(S.sort.asc ? 'chevU' : 'chevD', 'xs') : null);
    if (w) th.style.width = w;
    if (cls === 'g') th.style.width = 'var(--gcol)';
    if (sortable && SORTS[cls]) th.addEventListener('click', () => { S.sort = { key: cls, asc: S.sort.key === cls ? !S.sort.asc : false }; S.mainKey = ''; renderMain(); });
    return th;
  })));
  TBODY = h('tbody', {});
  LIST.append(h('table', { class: 'grid' }, thead, TBODY));
}
function patchRows() {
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
// empty is an empty state: an icon, a title, a line, one action.
function empty(ic, title, text, action, cls) {
  return h('div', { class: 'empty ' + (cls || '') }, h('div', { class: 'eic' }, icon(ic)), h('div', { class: 'big' }, title), text ? h('p', {}, text) : null, action || null);
}
function emptyState() {
  const r = S.route;
  if (S.filter) return empty('search', 'Nothing matches "' + S.filter + '"', 'Each word matches inside one field: a label, a tool, a project, a state.',
    h('button', { class: 'btn', onclick: () => { FILTER.value = ''; S.filter = ''; renderMain(); } }, icon('x'), 'Clear the filter', h('span', { class: 'kbd' }, 'Esc')));
  if (r.view === 'home') {
    const cmd = 'cairn project add <id> --root <dir>';
    return empty('folderPlus', 'No projects yet', 'A project is a directory and its tmux session. Add the first one from a terminal:',
      [h('div', { class: 'cmdbox' }, h('span', { class: 'pr' }, '$'), h('span', {}, cmd), copyBtn(cmd)), h('p', { class: 'muted small' }, 'or take over a running tmux session: cairn project import <session> · ? shows the keys')]);
  }
  if (r.tab === 'archived') return empty('archive', 'Nothing archived', 'd archives a conversation; u brings it back.');
  if (r.view === 'accounts') return S.accounts && S.accounts.error ? empty('alert', 'Cannot list the accounts', S.accounts.error, null, 'crit')
    : S.accounts ? empty('users', 'No accounts', 'Add account logs a second claude or codex in, beside main.', btn('Add account', 'plus', '', addAccount, 'primary'))
      : empty('users', 'Loading the accounts…', '');
  const pid = curProject() || (r.view === 'project' ? r.id : '');
  const t = newTools()[0];
  return empty('chat', 'No conversations here', t ? 'n then u / c / i starts one in the selected project.' : '',
    t && pid && !READONLY ? btn('New ' + t[1] + ' conversation', t[1] === 'claude' ? 'claude' : TOOL_ICON[t[1]] || 'bot', 'n ' + t[0], () => act('agents.new', { project: pid, tool: t[1] }), 'primary') : null);
}
// skeleton is the first paint: the page's shape, shimmering, until the
// state arrives.
function skeleton() {
  const bar = (w, cls) => { const b = h('span', { class: 'sk ' + (cls || '') }); b.style.width = w + '%'; return b; };
  const rows = [];
  const ws = ['60', '45', '70', '35', '55', '65', '40', '50', '58', '42'];
  for (let i = 0; i < 10; i++) rows.push(h('tr', { class: 'skel' }, h('td', { class: 'g' }, bar('100', 'dot')), h('td', {}, bar('70')), h('td', {}, bar('40')), h('td', {}, bar(ws[i])), h('td', {}, bar('50'))));
  replace(MAIN, h('div', { class: 'page' }, h('div', { class: 'head' }, h('div', { class: 'hl' }, h('h1', { class: 'title' }, icon('home', 'lead'), h('span', {}, 'Home')), h('div', { class: 'facts' }, bar('30', 'line')))),
    h('div', { class: 'needs' }, [0, 1, 2, 3].map(() => h('div', { class: 'need skc' }, bar('40', 'line'), bar('80', 'line'), bar('55', 'line'))))),
  h('div', { class: 'body' }, h('div', { class: 'listwrap' }, h('table', { class: 'grid' }, h('tbody', {}, rows)))));
}
function markCur(scroll) {
  const cur = curRow();
  for (const [k, e] of ROWMAP) e.tr.classList.toggle('cur', !!cur && k === cur.key);
  if (scroll && cur && ROWMAP.get(cur.key)) ROWMAP.get(cur.key).tr.scrollIntoView({ block: 'nearest' });
}
function rowClick(ev, key) {
  const r = ROWS.find((x) => x.key === key);
  if (ev.shiftKey && r && r.conv && S.route.view !== 'home') {
    const a = ROWS.indexOf(curRow()), b = ROWS.indexOf(r);
    for (const x of ROWS.slice(Math.min(a, b), Math.max(a, b) + 1)) if (x.conv) S.picked.add(x.conv.id);
    renderMain();
  } else if ((ev.ctrlKey || ev.metaKey) && r && r.conv) togglePick(r.conv.id);
  else if (r && (r.kind === 'project' || r.kind === 'group') && ev.target.closest('.chev')) toggleOpen(r);
  setCur(key);
}
function togglePick(id) {
  if (S.route.view === 'home') return;
  if (S.picked.has(id)) S.picked.delete(id); else S.picked.add(id);
  renderMain();
}
function toggleOpen(r, want) {
  if (!r || (r.kind !== 'project' && r.kind !== 'group')) return;
  const on = want === undefined ? !S.open.has(r.key) : want;
  if (on) S.open.add(r.key); else S.open.delete(r.key);
  renderMain();
}
// renderNeeds is the home's "needs you" strip: waiting, then working, then
// open-marked conversations of every project, as cards on one line (as
// many as fit; the rest behind "+n"); a click goes to the row.
function renderNeeds() {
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
function goConv(c) {
  S.open.add(c.project ? 'p:' + c.project : 'g:unassigned');
  renderMain();
  setCur('c:' + c.id, true);
}
function renderBulk() {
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

// panels without rows: git, note, history
function renderPanel() {
  const r = S.route;
  let body;
  if (r.view === 'history' || r.tab === 'history') {
    if (!S.history) { loadHistory(); body = empty('history', 'Loading the history…', ''); } else if (S.history.error) body = empty('alert', 'Cannot read the history', S.history.error, null, 'crit');
    else {
      let evs = S.history.events || [];
      if (r.view === 'project') evs = evs.filter((e) => JSON.stringify(e).includes(r.id));
      const ws = words();
      evs = evs.filter((e) => matches([e.summary, e.kind, e.origin, e.id], ws));
      const th = (t, cls, w) => { const x = h('th', { class: cls || '' }, t); if (w) x.style.width = w; return x; };
      body = evs.length ? h('table', { class: 'grid' }, h('thead', {}, h('tr', {}, th('', 'g', 'var(--gcol)'), th('Event', 'num', '96px'), th('Change'), th('Kind', '', '220px'), th('When', 'age', '80px'), th('', '', '112px'))),
        h('tbody', {}, evs.map((e) => h('tr', { class: 'row' + (e.undone ? ' gone' : '') }, h('td', { class: 'g' }, icon(e.undone ? 'undo' : 'history', 'muted')), h('td', { class: 'mono muted' }, e.id), h('td', { title: e.summary }, e.summary),
          h('td', { class: 'mono muted' }, e.kind + (e.origin ? ' · ' + e.origin : '')), h('td', { class: 'age' }, age(Date.parse(e.ts))),
          h('td', { class: 'act' }, e.undone ? h('span', { class: 'pill quiet idle' }, 'undone') : btn('Undo', 'undo', '', () => act('history.undo', { event: e.id }), 'danger sm'))))))
        : empty('history', 'No recorded changes', 'Every change cairn makes lands here, and undo takes it back.');
    }
  } else if (r.tab === 'git') {
    const p = projectOf(r.id);
    body = h('div', { class: 'cards' }, card('branch', 'git status', p && p.git ? [h('div', { class: 'stat' }, h('span', { class: 'mono strong' }, p.git.branch), h('span', { class: 'pill ' + (p.git.changed ? 'warn' : 'ok') }, p.git.changed ? p.git.changed + ' files changed' : 'clean')),
      h('p', { class: 'mono muted small' }, p.root), p.git.lines.length ? h('pre', { class: 'pre' }, p.git.lines.join('\n')) : null] : empty('branch', 'Not a git repository', p ? p.root : ''), 'wide'));
  } else {
    const p = projectOf(r.id);
    body = h('div', { class: 'cards' }, noteCard(p));
  }
  const list = MAIN.querySelector('.listwrap');
  replace(list, body);
}
// convList is the project's live conversations, most relevant first.
function convList(p) {
  const cs = p.convs.map(convOf).filter((c) => c && !c.archived);
  if (!cs.length) return [h('h3', {}, icon('chat', 'sm'), 'Conversations'), h('p', { class: 'muted' }, 'none · n then u / c / i starts one')];
  return [h('h3', {}, icon('chat', 'sm'), 'Conversations', h('span', { class: 'count' }, cs.length)), h('div', { class: 'mini' }, cs.slice(0, 14).map((c) => tip(h('button', { class: 'mrow', type: 'button', onclick: () => goConv(c) },
    stateIcon(c), h('span', { class: 'lab' }, labelCell(c, true)), toolMark(c.tool, true), h('span', { class: 'st ' + c.tone }, c.state), h('span', { class: 'age' }, age(c.at))), c.title || c.label))),
  cs.length > 14 ? h('a', { class: 'morelink', href: '#/project/' + encodeURIComponent(p.id) + '/conversations' }, '+' + (cs.length - 14) + ' more in Conversations', icon('chevR', 'sm')) : null];
}
function noteCard(p) {
  if (!p || !p.note) return card('note', 'DevLog note', empty('note', 'No note for this project', 'Set note = "~/DevLog/…md" in its config, or devlog_note in 99_System/system/project_registry.json.'), 'wide');
  const lines = (xs) => xs.length ? xs.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—');
  return card('note', 'DevLog · ' + p.note.name, [h('div', { class: 'callouts' }, h('div', { class: 'callout' }, h('b', {}, icon('target', 'sm'), 'Сейчас'), lines(p.note.now)),
    h('div', { class: 'callout next' }, h('b', {}, icon('chevR', 'sm'), 'Следующий шаг'), lines(p.note.next))),
  h('div', { class: 'cardfoot' }, h('span', { class: 'mono muted small' }, p.note.path), btn('Open in editor', 'note', 'N', () => act('note.open', { project: p.id })))], 'wide');
}
// kv is the preview's facts: pairs of a name and a value.
function kv(...pairs) { return h('div', { class: 'kv' }, pairs.filter(Boolean).flatMap(([k, v]) => [h('span', {}, k), v instanceof Node ? v : h('span', {}, v)])); }
function pvHead(lead, title, pill) { return h('div', { class: 'pvh' }, lead, h('div', { class: 'pvt' }, h('div', { class: 'big' }, title), pill || null)); }
let tailWant = '';
function renderPreview() { previewBody(); fades(PREVIEW); }
function previewBody() {
  if (!PREVIEW || !PREVIEW.isConnected) return;
  const r = curRow();
  if (!r) { replace(PREVIEW, empty('eye', 'Nothing selected', 'j k move; the preview follows the cursor.', null, 'small')); return; }
  if (r.kind === 'project' || (r.kind === 'window' && S.route.view !== 'project')) {
    const p = projectOf(r.kind === 'project' ? r.id : r.project);
    const lines = (xs) => xs.length ? xs.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—');
    replace(PREVIEW, pvHead(avatar(p.id, p.state.tone, true), p.id, h('span', { class: 'pill ' + p.state.tone }, p.state.text)),
      kv(['root', pathText(p.root)], ['windows', p.live + ' of ' + p.total + ' live'], ['git', h('span', { class: 'mono' }, p.git ? p.git.branch + ' · ' + (p.git.changed ? p.git.changed + ' changed' : 'clean') : '—')]),
      p.note ? h('div', { class: 'callouts' }, h('div', { class: 'callout' }, h('b', {}, icon('target', 'sm'), 'Сейчас'), lines(p.note.now)),
        h('div', { class: 'callout next' }, h('b', {}, icon('chevR', 'sm'), 'Следующий шаг'), lines(p.note.next))) : null,
      p.git && p.git.lines.length ? [h('h3', {}, icon('branch', 'sm'), 'Changes'), h('pre', { class: 'pre' }, p.git.lines.slice(0, 12).join('\n'))] : null,
      convList(p));
    return;
  }
  if (r.kind === 'account') {
    const a = r.a;
    const live = S.data.convs.filter((c) => !c.archived && c.tool === a.tool && (c.account || 'main') === a.name);
    replace(PREVIEW, pvHead(h('span', { class: 'av tool' }, toolIcon(a.tool)), a.tool + ' · ' + a.name,
      h('span', { class: 'pill ' + (a.logged_in ? 'ok' : 'warn') }, a.logged_in ? 'logged in' : 'logged out')),
    kv(['running', String(a.running)], ['default', a.default ? 'yes, where a project names none' : '—'], ['projects', a.projects.join(', ') || '—'], ['directory', pathText(a.dir)]),
    usagePreview(usageOf(a.tool, a.name)),
    h('div', { class: 'pvbtns' }, btn(a.logged_in ? 'Log in again' : 'Log in', 'login', '', () => login(a.tool, a.name), a.logged_in ? '' : 'primary'),
      a.default ? null : btn('Default everywhere', 'key', '', () => act('accounts.default', { tool: a.tool, account: a.name }))),
    h('h3', {}, icon('chat', 'sm'), 'Conversations on it', h('span', { class: 'count' }, live.length)), live.length ? h('div', { class: 'mini' }, live.slice(0, 8).map((c) => h('div', { class: 'mrow' }, stateIcon(c), h('span', { class: 'lab' }, c.label), h('span', { class: 'muted' }, c.project || 'unassigned'), h('span', { class: 'age' }, age(c.at)))))
      : h('p', { class: 'muted' }, 'none'), live.length > 8 ? h('p', { class: 'muted' }, '+' + (live.length - 8) + ' more') : null);
    return;
  }
  if (r.kind === 'group') { replace(PREVIEW, pvHead(h('span', { class: 'av ghost lg' }, icon('dash')), 'Unassigned'), h('p', { class: 'muted' }, r.n + ' conversations without a project; m puts one in a project.')); return; }
  if (r.kind === 'window') { replace(PREVIEW, pvHead(h('span', { class: 'av ghost lg' }, icon('win')), r.w.key), h('p', {}, r.w.live ? 'live' : 'not running')); return; }
  const c = r.conv;
  const head = [pvHead(h('span', { class: 'av tool lg' }, toolIcon(c.tool)), c.label, statePill(c)),
    kv(['tool', toolMark(c.tool)], ['project', c.project ? h('span', { class: 'proj' }, icon('folder', 'sm'), c.project) : 'unassigned'], ['last active', age(c.at) + ' ago'],
      c.account ? ['account', c.account] : null, c.task ? ['task', h('span', { class: 'mono' }, c.task)] : null, ['id', h('span', { class: 'mono muted' }, c.id)]),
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

// ---------- command dock ----------
function setDockHeight() {
  const hpx = S.dockOpen && entries().length ? S.dockH : 40;
  document.documentElement.style.setProperty('--dock', hpx + 'px');
  DOCK.classList.toggle('closed', !S.dockOpen);
}
function toggleDock() { S.dockOpen = !S.dockOpen; store.setItem('cairn.dock', S.dockOpen ? '1' : '0'); setDockHeight(); renderDock(); }
function entries() {
  const js = S.jobs.map((j) => ({ key: j.id, command: j.command, started: j.started, ended: j.ended, state: j.done ? (j.code === 0 ? 'ok' : j.tone) : 'running', job: j }));
  const ps = S.pend.map((p) => ({ key: p.key, command: p.command, started: p.started, ended: p.ended, state: p.state, pend: p }));
  return js.concat(ps).sort((a, b) => b.started - a.started);
}
// STATUS is each command state's pill: its word, tone and icon.
const STATUS = {
  running: ['running', 'info'], starting: ['starting', 'info'], waiting: ['waiting', 'idle', 'clock'], queued: ['queued', 'idle', 'clock'],
  preview: ['preview', 'idle', 'eye'], ok: ['done', 'ok', 'check'], cancelled: ['cancelled', 'idle', 'dash'], failed: ['not run', 'crit', 'x'],
  warn: ['warning', 'warn', 'alert'], crit: ['failed', 'crit', 'x'],
};
function statusPill(st) {
  const [word, tone, ic] = STATUS[st] || STATUS.crit;
  const tips = { preview: 'shown before it runs', queued: 'waits for the action before it', waiting: 'waits for the running command' };
  const el = h('span', { class: 'pill sp ' + tone }, ic ? icon(ic) : h('span', { class: 'spin xs' }), h('span', {}, word));
  return tips[st] ? tip(el, tips[st]) : el;
}
function copyBtn(text, label) {
  const b = h('button', { class: 'copy', type: 'button', onclick: (e) => {
    e.stopPropagation();
    navigator.clipboard.writeText(text).then(() => {
      b.classList.add('done');
      replace(b, icon('check'), label ? 'copied' : null);
      setTimeout(() => { b.classList.remove('done'); replace(b, icon('copy'), label ? 'copy' : null); }, 1200);
    }, () => toast('warn', 'the browser refused the clipboard'));
  } }, icon('copy'), label ? 'copy' : null);
  return tip(b, 'Copy the command', !label);
}
// took is the Took cell: a run's duration; the state of one not run.
function took(e) {
  if (e.state === 'preview') return 'preview';
  if (e.state === 'queued') return 'queued';
  if (e.state === 'waiting') return 'waiting';
  if (e.state === 'cancelled' || e.state === 'failed') return 'not run';
  return dur(e.started, e.ended);
}
const live = (e) => e.state === 'running' || e.state === 'starting' || e.state === 'waiting';
// renderDock rebuilds the panel only when what it shows changed (not the
// ticking durations, which are updated in place), and never while the
// user has text selected in it: the rebuild waits until the selection
// ends.
let lastDock = '', dockHeld = false;
function dockSelecting() {
  const sel = document.getSelection();
  return !!(sel && !sel.isCollapsed && sel.anchorNode && DOCK.contains(sel.anchorNode));
}
document.addEventListener('selectionchange', () => { if (dockHeld && !dockSelecting()) { dockHeld = false; renderDock(); } });
function renderDock() {
  const es = entries();
  const running = es.filter(live).length;
  if (S.dockSel === null && es.length) S.dockSel = es[0].key;
  const sel = es.find((e) => e.key === S.dockSel) || es[0];
  const sig = JSON.stringify([S.dockOpen, es.map((e) => [e.key, e.state, e.command, e.ended, e.job && e.job.lines.length, e.pend && e.pend.msg]), sel && sel.key]);
  if (sig === lastDock) {
    for (const td of DOCK.querySelectorAll('[data-k]')) {
      const e = es.find((x) => String(x.key) === td.dataset.k);
      if (e && live(e)) td.textContent = took(e);
    }
    return;
  }
  if (dockSelecting()) { dockHeld = true; return; }
  lastDock = sig;
  const grip = h('div', { class: 'grip', onmousedown: dragDock, role: 'separator', 'aria-orientation': 'horizontal', 'aria-label': 'resize the Commands panel' });
  const queued = es.filter((e) => e.state === 'queued').length;
  const failed = es.filter((e) => e.state === 'crit' || e.state === 'failed').length;
  const toggle = iconBtn(S.dockOpen ? 'chevD' : 'chevU', S.dockOpen ? 'Hide the Commands panel' : 'Show the Commands panel', (e) => { e.stopPropagation(); toggleDock(); }, 'L', 'sm');
  const bar = h('div', { class: 'dockbar', onclick: toggleDock }, icon('term'), h('b', {}, 'Commands'),
    es.length ? h('span', { class: 'count' }, es.length) : null,
    running ? h('span', { class: 'pill sp info' }, h('span', { class: 'spin xs' }), running + ' running') : null,
    queued ? h('span', { class: 'pill sp idle' }, icon('clock'), queued + ' queued') : null,
    failed ? h('span', { class: 'pill sp crit' }, icon('x'), failed + ' failed') : null,
    es.length ? null : h('span', { class: 'muted hint' }, 'every action shows here the cairn command it runs'),
    h('span', { class: 'grow' }), TOASTS, toggle);
  DOCK.classList.toggle('idle', !es.length);
  setDockHeight();
  if (!S.dockOpen || !es.length) { replace(DOCK, grip, bar); return; }
  const rows = es.map((e) => h('li', { class: 'row task ' + (live(e) ? 'running' : e.job ? 'done' : e.state === 'preview' ? 'shown' : e.state) + (sel && e.key === sel.key ? ' cur' : ''), tabindex: '0',
    onclick: () => { S.dockSel = e.key; renderDock(); }, onkeydown: (ev) => { if (ev.key === 'Enter') { ev.stopPropagation(); S.dockSel = e.key; renderDock(); } } },
    statusPill(e.state), h('div', { class: 'cmd', title: e.command }, h('div', { class: 'argv' }, h('span', {}, '$ ' + e.command)), hintOf(e.command) ? h('div', { class: 'hint' }, hintOf(e.command)) : null),
    h('div', { class: 'when' }, h('span', { class: 'took', 'data-k': String(e.key) }, took(e)), h('span', { class: 'at' }, clockOf(e.started)))));
  let out;
  if (!sel) out = h('div', { class: 'out muted' }, 'Run an action (Enter, a key or a button): its exact cairn command appears here before it runs, then its output.');
  else {
    const lines = sel.job ? sel.job.lines : [];
    const pendText = { preview: 'shown before it runs', starting: 'starting…', queued: 'queued: runs after the action before it', cancelled: 'cancelled: not run', failed: 'not run' };
    const exit = sel.job && sel.job.done ? h('div', { class: 'exit' }, h('span', { class: 'pill sp ' + sel.job.tone }, icon(sel.job.code === 0 ? 'check' : sel.job.tone === 'warn' ? 'alert' : 'x'), 'exit ' + sel.job.code + ': ' + sel.job.word), h('span', { class: 'muted' }, dur(sel.job.started, sel.job.ended)))
      : sel.pend ? h('div', { class: 'exit' }, h('span', { class: 'pill sp ' + (sel.state === 'failed' ? 'crit' : 'idle') }, (pendText[sel.state] || sel.state) + (sel.pend.msg ? ': ' + sel.pend.msg : '')))
        : h('div', { class: 'exit' }, h('span', { class: 'pill sp info' }, h('span', { class: 'spin xs' }), 'running…'), sel.job ? h('button', { class: 'btn sm danger', type: 'button', onclick: () => postForm('/ui/jobs/' + sel.job.id + '/cancel', {}).catch((e) => toast('crit', e.message)) }, icon('stop'), 'cancel') : null);
    out = h('div', { class: 'out' }, h('div', { class: 'cmdline' }, h('span', { class: 'pr' }, '$'), h('span', { class: 'c' }, sel.command.replace(/^/, '')), copyBtn(sel.command, true)),
      h('div', { class: 'lines' }, lines.length ? lines.join('\n') : h('span', { class: 'muted' }, sel.job ? (sel.job.done ? 'no output' : 'waiting for output…') : '')), sel.job && sel.job.truncated ? h('div', { class: 'warn' }, 'output truncated') : null, exit);
  }
  // The output follows a running command's end; a finished one opens at
  // its first line (at its end when it is long), then stays where the
  // reader scrolled it.
  const keepScroll = DOCK.querySelector('.out .lines');
  const same = keepScroll && keepScroll.dataset.k === String(sel && sel.key);
  const was = same && keepScroll.dataset.live === '1';
  const atEnd = sel && live(sel) ? (same ? keepScroll.scrollTop + keepScroll.clientHeight >= keepScroll.scrollHeight - 4 : true) : null;
  const jobsScroll = DOCK.querySelector('.jobs') ? DOCK.querySelector('.jobs').scrollTop : 0;
  replace(DOCK, grip, bar, h('div', { class: 'dockbody' }, h('ul', { class: 'jobs', 'aria-label': 'commands' }, rows), out));
  DOCK.querySelector('.jobs').scrollTop = jobsScroll;
  const nout = DOCK.querySelector('.out .lines');
  if (!nout) return;
  nout.dataset.k = String(sel.key);
  nout.dataset.live = live(sel) ? '1' : '';
  if (atEnd === true) nout.scrollTop = nout.scrollHeight;
  else if (atEnd === null && (!same || was)) nout.scrollTop = nout.scrollHeight > 3 * nout.clientHeight ? nout.scrollHeight : 0;
  else if (same) nout.scrollTop = keepScroll.scrollTop;
  fades(nout);
}
function dragDock(e) {
  e.preventDefault();
  const y0 = e.clientY, h0 = S.dockH;
  document.documentElement.classList.add('dragging');
  const mv = (ev) => { S.dockH = Math.max(120, Math.min(window.innerHeight - 200, h0 + y0 - ev.clientY)); setDockHeight(); };
  const up = () => { document.documentElement.classList.remove('dragging'); removeEventListener('mousemove', mv); removeEventListener('mouseup', up); store.setItem('cairn.dockH', S.dockH); };
  addEventListener('mousemove', mv);
  addEventListener('mouseup', up);
}

// ---------- overlays ----------
let OVER = null;
function overlay(node, onclose) {
  closeOverlay();
  hideTip();
  const scrim = h('div', { class: 'scrim', onmousedown: (e) => { if (e.target === scrim) closeOverlay(); } }, node);
  OVER = { scrim, onclose, focus: document.activeElement };
  document.body.append(scrim);
}
function closeOverlay(val) {
  if (!OVER) return;
  const o = OVER;
  OVER = null;
  o.scrim.remove();
  if (o.focus && o.focus.isConnected && o.focus.focus) o.focus.focus({ preventScroll: true });
  if (o.onclose) o.onclose(val);
}
// dialog is a centred modal: an icon and a title with a close button,
// the body, the buttons (secondary first, the primary last).
function dialog(title, ic, body, buttons, cls) {
  return h('div', { class: 'modal ' + (cls || ''), role: 'dialog', 'aria-modal': 'true', 'aria-label': title },
    h('header', {}, h('span', { class: 'hic ' + (cls || '') }, icon(ic)), h('span', { class: 'ht' }, title), iconBtn('x', 'Close', () => closeOverlay(), 'Esc', 'sm close')),
    h('div', { class: 'mb' }, body), buttons ? h('footer', {}, buttons) : null);
}
function confirmRun(doc, items) {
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
      doc.preview ? [h('p', { class: 'muted' }, 'preview: ', h('span', { class: 'mono' }, doc.previewCmd)), h('pre', { class: 'pre' }, doc.preview)] : null, slug],
    [h('button', { class: 'btn', type: 'button', onclick: () => closeOverlay(false) }, 'Cancel', h('span', { class: 'kbd' }, 'Esc')), run], doc.destructive ? 'danger' : '');
    overlay(m, (v) => resolve(v || false));
    (slug || run).focus();
  });
}
function ask(title, value, label, done) {
  const inp = h('input', { value, 'aria-label': label, autocomplete: 'off', spellcheck: 'false' });
  const m = dialog(title, 'pencil', [h('label', { class: 'field' }, h('span', {}, label), inp)],
    [h('button', { class: 'btn', type: 'button', onclick: () => closeOverlay() }, 'Cancel', h('span', { class: 'kbd' }, 'Esc')), h('button', { class: 'btn primary', type: 'button', onclick: () => closeOverlay(inp.value.trim()) }, 'Save', h('span', { class: 'kbd' }, 'Enter'))]);
  overlay(m, (v) => v && done(v));
  inp.focus();
  inp.select();
}
// pick is a filtered list: Enter picks, Esc closes.
function pick(title, items, done, cls) {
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
function palette() {
  pick('Type an action or a command', actionsFor().map((a) => ({ label: a.label, right: a.cli || '', key: a.key, value: a, cls: a.cls, icon: a.icon })), (a) => a.fn());
}
function menu(x, y) {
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
function help() {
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
const TOAST_ICON = { ok: 'okc', warn: 'alert', crit: 'xc', info: 'info' };
function toast(tone, text, sub) {
  text = String(text).replace(/^[✓✗] /, '');
  const t = tip(h('div', { class: 'toast ' + tone, role: 'status' }, icon(TOAST_ICON[tone] || 'info'), h('div', { class: 'tb' }, h('span', {}, text), sub ? h('span', { class: 'mono' }, '$ ' + sub) : null),
    iconBtn('x', 'Dismiss', () => t.remove(), '', 'xs')), text + (sub ? ' ($ ' + sub + ')' : ''));
  TOASTS.append(t);
  while (TOASTS.children.length > 2) TOASTS.firstChild.remove();
  setTimeout(() => { t.classList.add('out'); setTimeout(() => t.remove(), 200); }, tone === 'crit' ? 9000 : 4500);
}

// ---------- keys (view.KeyMap) ----------
// usagePreview: an account's windows, note, tokens and a refresh.
function usagePreview(u) {
  return [h('h3', {}, icon('pulse', 'sm'), 'Plan usage', h('span', { class: 'muted' }, S.usage && S.usage.updated_at ? ' · ' + age(S.usage.updated_at) + ' ago' : '')),
    u && u.windows.length ? h('div', { class: 'umeters' }, u.windows.flatMap((w) => [meter(w, u.stale), h('span', { class: 'muted' }, resetsIn(w.resets_at))])) : null,
    u && u.note ? h('p', { class: u.state === 'not-running' ? 'muted' : 'warn' }, u.note) : null,
    u && u.tokens_7d ? h('p', { class: 'muted' }, 'tokens: ' + u.tokens_today.toLocaleString() + ' today · ' + u.tokens_7d.toLocaleString() + ' in 7 days') : null,
    h('div', { class: 'pvbtns' }, btn('Refresh usage', 'sync', '', () => { loadUsage(true); setTimeout(loadUsage, 9000); }))];
}
function enter() {
  const r = curRow();
  if (!r) return;
  if (r.kind === 'conv') {
    if (r.conv.archived) act('agents.unarchive', { convs: r.conv.id }, [r.conv]);
    else act('agents.resume', { conv: r.conv.id }, [r.conv]);
  } else if (r.kind === 'project') act('ws.open', { project: r.id });
  else if (r.kind === 'group') toggleOpen(r);
  else if (r.kind === 'window') act('ws.open', { project: r.project });
  else if (r.kind === 'account') login(r.a.tool, r.a.name);
}
function filterKey(e) {
  if (e.key === 'Escape') {
    e.preventDefault();
    if (FILTER.value) { FILTER.value = ''; S.filter = ''; renderMain(); } else FILTER.blur();
  } else if (e.key === 'Enter') { e.preventDefault(); FILTER.blur(); } else if (e.key === 'ArrowDown') { e.preventDefault(); move(1); } else if (e.key === 'ArrowUp') { e.preventDefault(); move(-1); }
}
function onKey(e) {
  if (OVER) {
    if (e.key === 'Escape') { e.preventDefault(); closeOverlay(); }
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
      const to = { g: () => move(-1e9), a: () => go('#/conversations/all'), u: () => go('#/accounts'), h: () => go('#/history'), w: () => go('#/'), d: () => act('doctor', {}),
        t: () => { location.href = '/tasks'; }, k: () => { location.href = '/knowledge'; }, c: () => { location.href = '/config'; }, s: () => { location.href = '/settings'; }, o: () => { location.href = '/host'; } }[k];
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
  const fn = handlers[k];
  if (fn) { e.preventDefault(); fn(); }
}
function collapse(r) {
  if (!r) return;
  if (r.child) { const parent = r.project ? 'p:' + r.project : 'g:unassigned'; S.open.delete(parent); renderMain(); setCur(parent, true); } else toggleOpen(r, false);
}
function back() { if (S.route.view !== 'home') go('#/'); }
function cycleTab(n) {
  const r = S.route;
  if (r.view === 'convs') { const i = TABS.findIndex((t) => t[0] === r.tab); go('#/conversations/' + TABS[(i + n + TABS.length) % TABS.length][0]); }
  if (r.view === 'project') {
    const ts = ['overview', 'conversations', 'windows', 'git', 'note', 'history'];
    go('#/project/' + encodeURIComponent(r.id) + '/' + ts[(ts.indexOf(r.tab) + n + ts.length) % ts.length]);
  }
}

// ---------- boot ----------
function onRoute() {
  const prev = S.route;
  S.route = parseRoute();
  if (prev.view !== S.route.view) S.picked.clear();
  if (S.route.view === 'project') S.lastProject = S.route.id;
  S.mainKey = '';
  lastRail = '';
  render();
  // A link may name a selection and an action: it always opens the
  // question, never runs without it (#/conversations/all?sel=a,b&do=agents.archive).
  const qs = S.route.qs;
  if (S.data && qs.get('sel')) {
    for (const id of qs.get('sel').split(',')) if (S.convs.has(id)) S.picked.add(id);
    const first = qs.get('sel').split(',')[0];
    if (S.convs.has(first)) setCur('c:' + first, true);
    renderMain();
  }
  if (S.data && qs.get('do') && !S.didLink) {
    S.didLink = true;
    const id = qs.get('do');
    const cs = targets().filter((c) => (id === 'agents.archive' ? !c.archived : true));
    if (cs.length) act(id, { convs: ids(cs) }, cs, { ask: true });
  }
}
shell();
setDensity(store.getItem('cairn.density') === 'compact');
addEventListener('hashchange', onRoute);
let resizeT = 0;
addEventListener('resize', () => { clearTimeout(resizeT); resizeT = setTimeout(() => { if (S.data) renderMain(); }, 120); });
addEventListener('keydown', onKey);
S.route = parseRoute();
render();
loadState();
loadJobs();
connect();
setInterval(() => {
  TOP.querySelector('.clock').textContent = new Date().toTimeString().slice(0, 5);
  if (S.data) renderMain();
  renderDock();
}, 15000);
setInterval(() => { if (S.jobs.some((j) => !j.done) || S.pend.length) renderDock(); }, 1000);
TOP.querySelector('.clock').textContent = new Date().toTimeString().slice(0, 5);
