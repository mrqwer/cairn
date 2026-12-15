// The router: the hash routes (each screen in screens.js names its own),
// the rail, and what a route change does.
import * as SCREENS from './screens.js';
import { RAIL, S, avatar, convOf, count, fades, h, icon, ids, render, replace, tip } from './core.js';
import { renderMain, setCur } from './table.js';
import { act, targets } from './commands.js';
import { TABS } from './conversations.js';

export function parseRoute() {
  const [path, query] = (location.hash.slice(1) || '/').split('?');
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
    S.accounts && S.accounts.accounts.map((a) => a.name + a.logged_in)]);
}
export let lastRail = '';
export function renderRail() {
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

export function back() { if (S.route.view !== 'home') go('#/'); }
export function cycleTab(n) {
  const r = S.route;
  if (r.view === 'convs') { const i = TABS.findIndex((t) => t[0] === r.tab); go('#/conversations/' + TABS[(i + n + TABS.length) % TABS.length][0]); }
  if (r.view === 'project') {
    const ts = ['overview', 'conversations', 'windows', 'git', 'note', 'history'];
    go('#/project/' + encodeURIComponent(r.id) + '/' + ts[(ts.indexOf(r.tab) + n + ts.length) % ts.length]);
  }
}
export function onRoute() {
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
