// Conversations: every conversation, by tab, sortable, with a selection.
import { S, count, btn, convFields, convOf, fact, h, head, icon, lastProject, matches, words } from './core.js';
import { go } from './router.js';
import { SORTS, tabBtn } from './table.js';
import { act } from './commands.js';
export const TABS = [['all', 'all'], ['project', 'this project'], ['unassigned', 'unassigned'], ['open', 'open'], ['important', 'important'], ['archived', 'archived']];
export function keepTab(tab, c, pid) {
  if (tab === 'archived') return c.archived;
  if (c.archived) return false;
  if (tab === 'project') return c.project === pid;
  if (tab === 'unassigned') return !c.project;
  if (tab === 'open') return c.open;
  if (tab === 'important') return c.important;
  return true;
}
export function convRows(tab, pid) {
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
export function tabCount(tab, pid) { return S.data.convs.reduce((n, c) => n + (keepTab(tab, convOf(c.id), pid) ? 1 : 0), 0); }
export function convsHead() {
  const d = S.data;
  const live = d.convs.filter((c) => !c.archived);
  const w = live.filter((c) => c.state === 'waiting').length, k = live.filter((c) => c.state === 'working').length;
  return head('Conversations', icon('chat', 'lead'), 'Conversations', [fact(live.length, 'live'), w ? fact(w, 'waiting', 'warn') : null, k ? fact(k, 'working', 'info') : null, fact(d.convs.length - live.length, 'archived')],
    [btn('Clean empty', 'clean', '', () => act('agents.clean', {}), 'danger')]);
}
export function convsTabs() {
  const r = S.route;
  const pid = lastProject();
  const ic = { all: 'chat', project: 'folder', unassigned: 'dash', open: 'flag', important: 'star', archived: 'archive' };
  return h('div', { class: 'tabs', role: 'tablist' }, TABS.map(([t, label]) => tabBtn(r.tab === t, t === 'project' ? 'project ' + pid : label, tabCount(t, pid), ic[t], () => go('#/conversations/' + t))));
}
// convsBadge is the rail's count: the waiting ones, else the live ones.
export function convsBadge() {
  const live = S.data.convs.filter((c) => !c.archived);
  const waiting = live.filter((c) => c.state === 'waiting').length;
  return waiting ? count(waiting, 'warn', icon('bell'), waiting + ' waiting for you') : count(live.length);
}
export default {
  hash: '#/conversations/all',
  rail: { label: 'Conversations', icon: 'chat', order: 1, section: 'top', badge: convsBadge },
  jump: { key: 'a', label: 'conversations', icon: 'chat', order: 1 },
  route: (p) => p[0] === 'conversations' && { view: 'convs', tab: p[1] || 'all' },
  head: convsHead, tabs: convsTabs, preview: () => true,
  cols: () => [['', 'g'], ['', 'g'], ['Conversation', 'label'], ['Tool', 'tool', '104px'], ['Project', 'project', '136px'], ['State', 'state', '124px'], ['Age', 'age', '72px']],
  rows: () => convRows(S.route.tab, lastProject()),
};
