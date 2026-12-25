// The router: the hash routes (each screen in screens.js names its own),
// the rail, and what a route change does.
import * as SCREENS from './screens.js';
import { lastHash, navOf } from './nav.js';
import { RAIL, S, store, avatar, cap, convOf, count, fades, h, icon, ids, modulesOf, render, replace, tip } from './core.js';
import { renderMain, setCur } from './table.js';
import { act, targets } from './commands.js';
import { HUB } from './hub.js';

export function parseRoute(hash = location.hash) {
  const [path, query] = (hash.slice(1) || '/').split('?');
  const parts = path.split('/').filter(Boolean).map(decodeURIComponent);
  const qs = new URLSearchParams(query || '');
  let r = { view: 'home' };
  for (const s of Object.values(SCREENS)) {
    const x = s.route && s.route(parts);
    if (x) { r = x; break; }
  }
  r.qs = qs;
  return r;
}
export const go = (hash) => { if (location.hash !== hash) location.hash = hash; else onRoute(); };
export function viewKey() { return S.route.view + ':' + (S.route.id || '') + ':' + (S.route.tab || ''); }
export function railItem(hash, ic, name, right, on) {
  return h('a', { class: 'ritem' + (on ? ' on' : ''), href: hash, 'aria-current': on ? 'page' : null }, ic, h('span', { class: 'name' }, name), right);
}
export function railSig() {
  return JSON.stringify([viewKey(), S.data && S.data.projects.map((p) => [p.id, p.state.tone, p.convs.length]), S.data && S.data.convs.length,
    S.accounts && S.accounts.accounts.map((a) => a.name + a.logged_in), S.data && S.data.modules, HUB.unread]);
}
export let lastRail = '';
export function renderRail() {
  const d = S.data;
  const sig = railSig() + (d ? d.convs.map((c) => c.state[0]).join('') : '');
  if (sig === lastRail) return;
  lastRail = sig;
  const r = S.route;
  if (!d) { replace(RAIL, [0, 1, 2, 3, 4, 5].map(() => h('div', { class: 'ritem skelr' }, h('span', { class: 'sk av' }), h('span', { class: 'sk' })))); return; }
  const { rail } = navOf(SCREENS, modulesOf(d));
  const item = (x) => railItem(x.hash, icon(x.icon), x.label, x.badge ? x.badge() : null, r.view === x.view);
  const items = rail.filter((x) => x.section === 'top').map(item);
  if (d.projects.length) items.push(h('h4', {}, 'Projects'));
  for (const p of d.projects) {
    const cs = p.convs.map(convOf).filter(Boolean);
    const nw = cs.filter((c) => !c.archived && c.state === 'waiting').length, nk = cs.filter((c) => !c.archived && c.state === 'working').length;
    const badge = nw || nk ? h('span', { class: 'badges' }, nw ? count(nw, 'warn', icon('bell'), nw + ' waiting') : null, nk ? count(nk, 'info', h('span', { class: 'spin xs' }), nk + ' working') : null) : null;
    const it = railItem('#/project/' + encodeURIComponent(p.id), avatar(p.id, p.state.tone), p.id, badge, r.view === 'project' && r.id === p.id);
    it.classList.add('pj');
    items.push(tip(it, p.id + ' · ' + p.state.text));
  }
  items.push(h('h4', {}, 'System'), ...rail.filter((x) => x.section === 'system').map(item),
    // Doctor and the classic pages are cairn's (tmux), not the desk's.
    cap('tmux') ? h('a', { class: 'ritem', href: '#', onclick: (e) => { e.preventDefault(); act('doctor', {}); } }, icon('pulse'), h('span', { class: 'name' }, 'Doctor'), h('span', { class: 'kbd' }, 'g d')) : null,
    cap('tmux') ? h('a', { class: 'ritem', href: '/workspaces' }, icon('layers'), h('span', { class: 'name' }, 'Classic pages'), icon('link', 'sm muted')) : null);
  replace(RAIL, items);
  fades(RAIL);
}

export function back() { if (S.route.view !== 'home') go('#/'); }
// cycleTab goes n tabs on among the screen's tabs().
export function cycleTab(n) {
  const s = SCREENS[S.route.view], ts = s && s.tabs && s.tabs();
  if (!ts || !ts.length) return;
  const i = ts.findIndex((t) => t.id === S.route.tab);
  go(ts[(i + n + ts.length) % ts.length].hash);
}
// restoreLast opens the screen the app was last on, on a bare start (no
// hash, or "#/"). A route that no longer exists (a conversation or project
// gone) is forgotten and the home stays. It reports whether it moved.
export function restoreLast() {
  if (location.hash && location.hash !== '#/') return false;
  let last = '';
  try { last = lastHash(store.getItem('cairn.last')); } catch { return false; }
  if (!last || last === '#/') return false;
  const r = parseRoute(last), ps = S.data ? S.data.projects : [];
  const ok = r.view !== 'home' && (r.view === 'chat' ? S.convs.has(r.id) : r.view === 'project' || (r.view === 'changes' && r.id) ? ps.some((p) => p.id === r.id) : true);
  if (!ok) { store.removeItem('cairn.last'); return false; }
  location.hash = last;
  return true;
}
export function onRoute() {
  const prev = S.route;
  S.route = parseRoute();
  try { store.setItem('cairn.last', lastHash(location.hash)); } catch { /* storage off: nothing remembered */ }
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
