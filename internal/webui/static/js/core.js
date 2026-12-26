// The core: DOM helpers, the icon set, time, the state, the server and
// the event stream, the page shell (top bar) and small shared widgets.
// The DOM is built with createElement and text nodes only: no markup is
// ever parsed from data.
// safe.js first: modules evaluated before core's end (screens) build DOM with h().
import { clean } from './safe.js';
import * as SCREENS from './screens.js';
import { onRoute, renderRail, restoreLast } from './router.js';
import { filterKey } from './keys.js';
import { renderMain } from './table.js';
import { help, palette } from './palette.js';
import { jobDone, renderDock, setDockHeight, toast, toggleDock } from './commands.js';
export const SVGNS = 'http://www.w3.org/2000/svg';
export const meta = (n) => document.querySelector('meta[name="' + n + '"]').content;
export const CSRF = meta('cairn-csrf');
export const READONLY = meta('cairn-readonly') === 'true';
export const store = window.localStorage;

// ---------- DOM helpers ----------
export function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'text') el.textContent = clean(v);
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? '' : clean(v));
  }
  // Text loses control, bidi and invisible characters (safe.js): what an
  // agent or a teammate wrote cannot read differently from what it is.
  for (const c of kids.flat()) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(clean(c)));
  }
  return el;
}
// The icon set: one 24 px grid, 1.75 stroke, round caps (hand-drawn for
// cairn). Sizes come from the CSS (.ic: 20 px; 24 in the top bar and the
// rail, 16 in tables). Tool marks are generic shapes, not vendor logos.
export const ICONS = {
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
  back: 'M15 5.5 8.5 12l6.5 6.5',
  dots: 'M5 12a1.5 1.5 0 1 0 3 0 1.5 1.5 0 1 0-3 0zM10.5 12a1.5 1.5 0 1 0 3 0 1.5 1.5 0 1 0-3 0zM16 12a1.5 1.5 0 1 0 3 0 1.5 1.5 0 1 0-3 0z',
  send: 'M4.5 11.5 20 4l-5.5 16-3-6.5zM11.5 13.5 20 4',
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
export function icon(name, cls) {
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
export function mark() {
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
export const TOOL_ICON = { claude: 'claude', codex: 'codex', agy: 'agy', antigravity: 'agy' };
// toolMark is a tool's mark (a monochrome icon: the tools differ by its
// shape) and, unless bare, its name.
export const toolIcon = (tool) => icon(TOOL_ICON[tool] || 'bot', 'tool');
export function toolMark(tool, bare) {
  const ic = toolIcon(tool);
  return bare ? h('span', { class: 'tm', 'data-tip': tool }, ic) : h('span', { class: 'tm' }, ic, h('span', {}, tool));
}
// The conversation states: an icon and a tone each (spec: shown with a
// coloured pill plus an icon, never only a glyph).
export const STATE_ICON = { waiting: 'bell', idle: 'pause', stopped: 'off' };
export function stateIcon(c) {
  if (c.state === 'working' || c.state === 'starting') return h('span', { class: 'spin' + (c.state === 'starting' ? ' dashed' : ''), role: 'img', 'aria-label': c.state });
  return icon(STATE_ICON[c.state] || 'off', c.tone);
}
// statePill is a conversation's state: a pill when it asks for attention
// (waiting, working), quiet text with its icon otherwise.
export function statePill(c) {
  const loud = c.state === 'waiting' || c.state === 'working' || c.state === 'starting';
  return h('span', { class: 'pill st ' + (loud ? c.tone : 'quiet ' + c.tone) }, stateIcon(c), h('span', {}, c.state));
}
// tip gives el a tooltip (and, when it shows no text, its accessible name).
export function tip(el, text, named) {
  el.setAttribute('data-tip', text);
  if (named) el.setAttribute('aria-label', text.replace(/ \(.*\)$/, ''));
  return el;
}
// iconBtn is an icon-only button: a tooltip with its key, an aria-label.
export function iconBtn(name, label, fn, key, cls) {
  const b = h('button', { class: 'iconbtn ' + (cls || ''), type: 'button', onclick: fn }, icon(name));
  return tip(b, label + (key ? ' (' + key + ')' : ''), true);
}
// The tooltip: one floating element for every [data-tip], shown after a
// short hover or at once on keyboard focus, kept inside the window.
export let TIP = null, tipT = 0;
export function showTip(el) {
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
export function hideTip() { clearTimeout(tipT); if (TIP) TIP.classList.remove('on'); }
document.addEventListener('mouseover', (e) => {
  const el = e.target.closest && e.target.closest('[data-tip]');
  clearTimeout(tipT);
  if (!el) { hideTip(); return; }
  tipT = setTimeout(() => { if (el.isConnected) showTip(el); }, 450);
});
document.addEventListener('focusin', (e) => { const el = e.target.closest && e.target.closest('[data-tip]'); if (el && el.matches(':focus-visible')) showTip(el); else hideTip(); });
document.addEventListener('focusout', hideTip);
document.addEventListener('mousedown', hideTip, true);
export function replace(el, ...kids) { el.replaceChildren(...kids.flat().filter((k) => k !== null && k !== undefined && k !== false)); }

// ---------- time ----------
export function age(ms) {
  if (!ms) return '—';
  const s = Math.max(0, Math.round((Date.now() - ms) / 1000));
  if (s < 60) return s + 's';
  if (s < 3600) return Math.floor(s / 60) + 'm';
  if (s < 86400) return Math.floor(s / 3600) + 'h';
  if (s < 86400 * 14) return Math.floor(s / 86400) + 'd';
  return Math.floor(s / 604800) + 'w';
}
export function dur(a, b) {
  const ms = (b || Date.now()) - a;
  return ms < 1000 ? ms + ' ms' : ms < 60000 ? (ms / 1000).toFixed(1) + ' s' : Math.floor(ms / 60000) + 'm ' + Math.round((ms % 60000) / 1000) + 's';
}
export const clockOf = (ms) => new Date(ms).toTimeString().slice(0, 8);

// ---------- state ----------
export const S = {
  data: null, convs: new Map(), jobs: [], pend: [], route: { view: 'home' }, cur: {}, open: new Set(), picked: new Set(),
  filter: '', preview: store.getItem('cairn.preview') !== '0', dockOpen: store.getItem('cairn.dock') !== '0',
  dockH: +store.getItem('cairn.dockH') || 200, dockSel: null, sort: { key: 'age', asc: false }, tails: new Map(),
  history: null, prefix: null, mainKey: '', optimistic: new Map(), seen: new Map(),
  accounts: null, accountsAt: 0, usage: null, logins: new Map(), after: new Map(), dropOpt: [], curIdx: {}, offline: false,
};

// ---------- capabilities ----------
// caps is what this server does (/ui/state "caps", internal/webui Caps):
// cairn web has tmux (a pane's screen, keys, windows), cairn-desk has
// approval cards, the message queue and its folders as projects. cap(n)
// is one of them; can(id) whether the server runs action id.
export function caps() { return (S.data && S.data.caps) || {}; }
export function cap(n) { return caps()[n] === true; }
export function can(id) { const a = caps().actions; return !a || a.includes(id); }
// modulesOf are the rail's modules (nav.js): the state's, else the caps
// that are on (a screen of module "history" shows where caps.history is).
export function modulesOf(d) { return (d && d.modules) || (d && d.caps ? Object.keys(d.caps).filter((k) => d.caps[k] === true) : null); }

// ---------- server ----------
export async function getJSON(path) {
  const r = await fetch(path, { headers: { Accept: 'application/json' } });
  const body = await r.json().catch(() => ({ error: r.statusText }));
  if (!r.ok) throw new Error(body.error || r.statusText);
  return body;
}
export async function postForm(path, fields) {
  const r = await fetch(path, { method: 'POST', body: new URLSearchParams({ csrf: CSRF, ...fields }) });
  const body = await r.json().catch(() => ({ error: r.status === 403 ? 'refused' : r.statusText }));
  if (!r.ok) throw new Error(body.error || r.statusText);
  return body;
}
export let stateTimer = 0, stateSeq = 0, booted = false;
export function refreshSoon(ms) { clearTimeout(stateTimer); stateTimer = setTimeout(loadState, ms === undefined ? 150 : ms); }
// loadState numbers its requests: an older answer arriving after a newer
// one is dropped. Optimistic rows stay until a state asked for after
// their job ended (S.dropOpt) arrives.
export async function loadState() {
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
    const s = SCREENS[S.route.view];
    if (s && s.load) s.load();
    if (S.accounts === null) loadAccounts();
    if (S.usage === null) loadUsage();
    render();
    // The route's link part (?sel=&do=) needs the conversations: it runs
    // once, after the first state actually applied (an older request
    // dropped above does not count).
    if (!booted) { booted = true; if (!restoreLast()) onRoute(); }
  } catch (e) {
    S.dropOpt.push(...drop);
    if (n === stateSeq) toast('crit', 'cannot load: ' + e.message);
  }
}
export let jobsTimer = 0;
export function jobsSoon() { clearTimeout(jobsTimer); jobsTimer = setTimeout(loadJobs, 80); }
export async function loadJobs() {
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
export let accountsBusy = false;
export async function loadAccounts(force) {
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
  onEvent('accounts');
  render();
}
setInterval(() => { if (S.logins.size) loadAccounts(true); }, 3000);
// loadUsage reads the usage cache (force: refreshed now).
export let usageBusy = false;
export async function loadUsage(force) {
  if (!cap('usage')) return; // no usage source (cairn-desk)
  if (usageBusy) return;
  usageBusy = true;
  try { S.usage = await getJSON('/ui/usage' + (force ? '?refresh=1' : '')); } catch (e) { /* the next poll retries */ } finally { usageBusy = false; }
  renderTop();
  onEvent('usage');
}
setInterval(() => loadUsage(), 15000);
export const usageOf = (tool, name) => ((S.usage && S.usage.accounts) || []).find((u) => u.tool === tool && u.name === name);
export const toneOf = (p) => (p >= 90 ? 'crit' : p >= 70 ? 'warn' : 'ok');
export function resetsIn(ms) {
  const m = Math.round((ms - Date.now()) / 60000), d = Math.floor(m / 1440), hh = Math.floor((m % 1440) / 60);
  return !ms ? '' : m <= 0 ? 'reset' : 'resets in ' + (d ? d + 'd ' + hh + 'h' : hh ? hh + 'h ' + (m % 60) + 'm' : m + 'm');
}
export function meter(w, stale) {
  const t = stale ? 'idle' : toneOf(w.percent), fill = h('span', { class: 'fill ' + t });
  fill.style.width = Math.max(0, Math.min(100, w.percent)) + '%';
  return tip(h('span', { class: 'meter' }, h('span', { class: 'ml' }, w.label), h('span', { class: 'track' }, fill), h('span', { class: 'mp ' + t }, Math.round(w.percent) + '%')),
    w.label + ' ' + Math.round(w.percent) + '% · ' + (resetsIn(w.resets_at) || '?') + (stale ? ' · stale' : ''));
}
export function meters(u) {
  if (!u) return h('span', { class: 'faint' }, '—');
  if (!u.windows.length) return u.state === 'logged-out' ? h('span', { class: 'faint' }, '—') : tip(h('span', { class: u.state === 'login-expired' || u.state === 'error' ? 'warn' : 'faint' }, { 'login-expired': 'login expired', 'not-running': 'not running', idle: 'idle' }[u.state] || 'no figures'), u.note || u.state);
  // The table's order (5h, 7d, per model): columns line up; the narrow ones end first.
  const el = h('div', { class: 'meters' }, u.windows.slice(0, 3).map((w) => meter(w, u.stale)));
  return u.note ? tip(el, u.note) : el;
}
// onEvent tells the route's screen that data of kind arrived: accounts,
// usage, or changed (the event stream).
export function onEvent(kind) { const s = SCREENS[S.route.view]; if (s && s.onEvent) s.onEvent(kind); }
export async function loadHistory() {
  try { S.history = await getJSON('/ui/history'); render(); } catch (e) { S.history = { error: e.message }; render(); }
}
// connect follows the event stream. The browser retries a dropped
// stream by itself, but a non-200 answer (503 at the server's cap, 401
// after a token change) or the server's "closed" ends it for good: then
// it reconnects here, waiting 1, 2, 4 … 30 s, and the top strip says
// "reconnecting…" until a stream opens.
export let backoff = 1000;
export function setOffline(v) {
  if (S.offline === v) return;
  S.offline = v;
  renderTop();
}
export function connect() {
  const es = new EventSource('/events?screen=home');
  const again = () => {
    es.close();
    setOffline(true);
    setTimeout(connect, backoff);
    backoff = Math.min(backoff * 2, 30000);
  };
  es.addEventListener('changed', () => { refreshSoon(); onEvent('changed'); });
  es.addEventListener('job', () => jobsSoon());
  es.addEventListener('closed', again);
  es.onerror = () => { if (es.readyState === EventSource.CLOSED) again(); else setOffline(true); };
  es.onopen = () => { backoff = 1000; setOffline(false); refreshSoon(0); jobsSoon(); };
}
export const ids = (cs) => cs.map((c) => c.id).join(',');
// The row density: comfortable (44 px) or compact (32 px), remembered.
export const DENSE = () => document.documentElement.dataset.density === 'compact';
export function setDensity(compact) {
  document.documentElement.dataset.density = compact ? 'compact' : 'comfortable';
  store.setItem('cairn.density', compact ? 'compact' : 'comfortable');
  const b = TOP && TOP.querySelector('.density');
  if (b) { replace(b, icon(compact ? 'rowsTight' : 'rows')); tip(b, compact ? 'Comfortable rows' : 'Compact rows', true); b.setAttribute('aria-pressed', String(compact)); }
}
export function toggleDensity() { setDensity(!DENSE()); }
export const convOf = (id) => S.optimistic.get(id) || S.convs.get(id);
// card is a titled panel: an icon, a title, an optional count, its body.
export function card(ic, title, body, cls, extra) {
  return h('section', { class: 'card ' + (cls || '') }, h('h3', {}, icon(ic), h('span', {}, title), extra || null), body);
}
export function words() { return S.filter.toLowerCase().split(/\s+/).filter(Boolean); }
export function fuzzy(w, s) {
  s = (s || '').toLowerCase();
  if (s.includes(w)) return true;
  let i = 0;
  for (const ch of s) if (ch === w[i] && ++i === w.length) return true;
  return false;
}
// matches: every word matches inside one of the fields.
export const matches = (fields, ws) => ws.every((w) => fields.some((f) => fuzzy(w, f)));
export const convFields = (c) => [c.label, c.title, c.tool, c.project, c.state];
export const projectOf = (id) => S.data && S.data.projects.find((p) => p.id === id);
export function lastProject() { return S.lastProject || (S.data && S.data.projects[0] && S.data.projects[0].id) || ''; }

// ---------- the shell ----------
export const app = document.getElementById('app');
export let TOP, RAIL, MAIN, DOCK, TOASTS, FILTER;
export function shell() {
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
export function togglePreview() {
  S.preview = !S.preview;
  store.setItem('cairn.preview', S.preview ? '1' : '0');
  S.mainKey = '';
  S.slide = true;
  renderMain();
}
export function render() {
  renderTop();
  renderRail();
  renderMain();
  renderDock();
}
// PART_ICON picks an icon for a part of the top strip by its words.
export function partIcon(p) {
  const t = p.text;
  if (/waiting/.test(t)) return icon('bell');
  if (/working/.test(t)) return h('span', { class: 'spin sm' });
  if (/MUST|daily|\/day/.test(t)) return icon('target');
  if (/drift/.test(t)) return icon('sync');
  if (/doctor/.test(t)) return icon('pulse');
  if (/quiet/.test(t)) return icon('check');
  return icon(p.tone === 'crit' ? 'alert' : 'info');
}
export function renderTop() {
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
export function renderUsageChip() {
  const us = ((S.usage && S.usage.accounts) || []).filter((u) => u.windows.length);
  const u = us.reduce((a, b) => (b.worst > a.worst ? b : a), us[0]);
  const w = u && u.windows.reduce((a, b) => (b.percent > a.percent ? b : a));
  replace(TOP.querySelector('.uchip'), u ? tip(h('a', { class: 'part ' + (u.stale ? 'idle' : toneOf(u.worst)), href: '#/accounts' }, icon('pulse'),
    u.tool + (u.name === 'main' ? '' : '@' + u.name) + ' ' + w.label + ' ' + Math.round(w.percent) + '%'), 'fullest plan window · ' + resetsIn(w.resets_at)) : null);
}
// avatar is a project's badge: its initial on a neutral square, with a
// dot of its state.
export function avatar(id, tone, big) {
  return h('span', { class: 'av' + (big ? ' lg' : ''), 'aria-hidden': 'true' }, (id[0] || '?').toUpperCase(), h('span', { class: 'dot ' + tone }));
}
// count is a small number chip; tone colours it, ic adds an icon.
export function count(n, tone, ic, tipText) {
  const el = h('span', { class: 'count ' + (tone || '') }, ic || null, String(n));
  return tipText ? tip(el, tipText) : el;
}

// head is a page header: crumbs, the title (an icon or avatar first), a
// one-line summary, the actions on the right.
export function head(crumb, lead, title, facts, actions, pill, cls) {
  return h('div', { class: 'head ' + (cls || '') }, h('div', { class: 'hl' }, crumb ? h('div', { class: 'crumbs' }, h('a', { href: '#/' }, 'Home'), icon('chevR', 'sm'), h('span', {}, crumb)) : null,
    h('h1', { class: 'title' }, lead, h('span', {}, title), pill || null), facts ? h('div', { class: 'facts' }, facts) : null), h('div', { class: 'actions' }, actions));
}
export const fact = (n, word, tone) => h('span', {}, h('b', { class: tone || '' }, String(n)), ' ' + word);
export function btn(label, ic, key, fn, cls) {
  const b = h('button', { class: 'btn ' + (cls || ''), type: 'button', onclick: fn }, ic ? icon(ic, cls === 'tool' ? 'tool' : '') : null, label, key ? h('span', { class: 'kbd' }, key) : null);
  if (READONLY) b.disabled = true;
  return b;
}
export function chev(open) { return h('span', { class: 'chev' + (open ? ' open' : '') }, icon('chevR', 'sm')); }
// two is a cell of two lines: the value, then a muted note under it.
export function two(a, b) { return h('div', { class: 'two' }, h('span', {}, a), b ? h('span', { class: 'muted' }, b) : null); }
export function acct(c) { return c.account && c.account !== 'main' ? tip(h('span', { class: 'acct' }, icon('key', 'xs'), c.account), 'account ' + c.account) : null; }
// labelCell is a conversation's label (cut with an ellipsis) then its
// marks and account chip, which stay whole.
export function labelCell(c, noMarks) { return h('div', { class: 'lc' }, h('span', { class: 'lab' }, c.label), noMarks ? null : marks(c), acct(c)); }
// pathText is a path on one line, cut from the left when it does not fit
// (its end names the place); the whole path is its tooltip.
export function pathText(p) { return tip(h('span', { class: 'mono path' }, h('bdi', {}, String(p || ''))), String(p || '')); }
// fades marks a scrolling box whose content goes on past its top or bottom
// edge (the CSS fades that edge); it follows the box's scrolling.
export const FADED = new WeakSet();
export function fades(el) {
  if (!el) return;
  const upd = () => {
    el.classList.toggle('fade-t', el.scrollTop > 2);
    el.classList.toggle('fade-b', el.scrollTop + el.clientHeight < el.scrollHeight - 2);
  };
  if (!FADED.has(el)) { FADED.add(el); el.addEventListener('scroll', upd, { passive: true }); new ResizeObserver(upd).observe(el); }
  upd();
}
export function marks(c) {
  if (!c.important && !c.open) return null;
  return h('span', { class: 'marks' }, c.important ? tip(icon('star', 'xs imp'), 'important') : null, c.open ? tip(icon('flag', 'xs opn'), 'open (unfinished)') : null);
}
// empty is an empty state: an icon, a title, a line, one action.
export function empty(ic, title, text, action, cls) {
  return h('div', { class: 'empty ' + (cls || '') }, h('div', { class: 'eic' }, icon(ic)), h('div', { class: 'big' }, title), text ? h('p', {}, text) : null, action || null);
}
// kv is the preview's facts: pairs of a name and a value.
export function kv(...pairs) { return h('div', { class: 'kv' }, pairs.filter(Boolean).flatMap(([k, v]) => [h('span', {}, k), v instanceof Node ? v : h('span', {}, v)])); }
export function pvHead(lead, title, pill) { return h('div', { class: 'pvh' }, lead, h('div', { class: 'pvt' }, h('div', { class: 'big' }, title), pill || null)); }
