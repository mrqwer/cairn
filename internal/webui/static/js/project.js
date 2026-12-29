// A project: overview, board, conversations, windows, git, history.
import { S, TOOL_ICON, avatar, btn, can, cap, card, empty, h, head, icon, loadAccounts, loadHistory, projectOf } from './core.js';
import { act, newTools } from './commands.js';
import { openAction } from './palette.js';
import { convRows } from './conversations.js';
import { newOn, projectAccounts } from './accounts.js';
import { historyBody } from './history.js';
import { boardPanel } from './board.js';
import { projectButtons } from './control.js';

// summary is the project overview's cards: git, windows.
export function summary(p) {
  if (!p) return null;
  const git = card('branch', 'Git', p.git ? [h('div', { class: 'stat' }, h('span', { class: 'mono strong' }, p.git.branch),
    h('span', { class: 'pill ' + (p.git.changed ? 'warn' : 'ok') }, p.git.changed ? p.git.changed + ' changed' : 'clean')),
  p.git.lines.length ? h('pre', { class: 'pre small' }, p.git.lines.slice(0, 5).join('\n')) : null] : h('p', { class: 'muted' }, 'not a repository'));
  const wins = card('win', 'Windows', p.windows.length ? h('ul', { class: 'wins' }, p.windows.slice(0, 6).map((w) => h('li', {}, h('span', { class: 'dot ' + (w.live ? 'ok' : '') }), h('span', { class: 'mono' }, w.key),
    h('span', { class: 'muted' }, w.live ? 'live' : 'not running'))), p.windows.length > 6 ? h('li', { class: 'muted' }, '+' + (p.windows.length - 6) + ' more') : null)
    : h('p', { class: 'muted' }, 'none'), '', h('span', { class: 'count' }, p.live + '/' + p.total));
  return h('div', { class: 'summary' }, git, wins);
}
export function projectHead() {
  const r = S.route;
  const p = projectOf(r.id);
  if (!p) return head(r.id, icon('folder'), 'No project ' + r.id, null, []);
  const facts = [cap('tmux') ? h('span', {}, icon('win', 'sm'), h('b', {}, p.live + '/' + p.total), ' windows live') : h('span', {}, icon('play', 'sm'), h('b', {}, p.live), ' running'), h('span', {}, icon('chat', 'sm'), h('b', {}, p.convs.length), ' conversations')];
  if (p.git) facts.push(h('span', { class: 'mono' }, icon('branch', 'sm'), h('b', {}, p.git.branch), p.git.changed ? h('span', { class: 'warn' }, ' · ' + p.git.changed + ' changed') : ''));
  if (p.changes) facts.push(h('span', {}, icon('plan', 'sm'), 'plan ', h('b', { class: 'warn' }, p.changes + ' changes')));
  for (const a of projectAccounts(p.id)) facts.push(h('span', {}, icon('key', 'sm'), a.tool + ' account ', h('b', {}, a.name)));
  const btns = can('ws.open') ? [btn('Open', 'play', 'Enter', () => act('ws.open', { project: p.id }), 'primary')] : [];
  const news = newTools().map(([k, tool]) => btn(tool, TOOL_ICON[tool] || 'bot', 'n ' + k, () => act('agents.new', { project: p.id, tool }), 'tool'));
  if (news.length) btns.push(h('div', { class: 'group', role: 'group', 'aria-label': 'new conversation' }, news));
  if (cap('desk') && ((S.accounts && S.accounts.accounts) || []).length > 2) btns.push(btn('On account…', 'key', '', () => newOn(p.id)));
  btns.push(...projectButtons(p));
  // The default account is in More (the palette); Apply shows only when
  // the config and tmux differ (spec v4: essentials first).
  if (can('ws.plan')) btns.push(btn('Plan', 'plan', '', () => act('ws.plan', { project: p.id })));
  if (p.changes && can('ws.apply')) btns.push(btn('Apply ' + p.changes, 'apply', '', () => act('ws.apply', { project: p.id }), 'danger'));
  if (cap('desk')) btns.push(btn('Remove', 'x', '', () => act('project.remove', { project: p.id }, null, { ask: true }), 'ghost'));
  return head(p.id, avatar(p.id, p.state.tone, true), p.id, facts, btns, h('span', { class: 'pill ' + p.state.tone }, h('span', { class: 'dot ' + p.state.tone }), p.state.text), 'stack');
}
export function projectTabs() {
  const r = S.route;
  const p = projectOf(r.id);
  const tabs = [['overview', 'Overview', null, 'home'], ['board', 'Board', p && p.board && p.board.open, 'check'], ['conversations', 'Conversations', p && p.convs.length, 'chat'], ['windows', 'Windows', p && p.total, 'win'], ['git', 'Git', null, 'branch'], ['history', 'History', null, 'history']]
    .filter(([id]) => (id !== 'windows' || cap('tmux')) && (id !== 'history' || cap('history')) && (id !== 'git' || cap('tmux')));
  return tabs.map(([id, label, n, icon]) => ({ id, label, n, icon, hash: '#/project/' + encodeURIComponent(r.id) + '/' + id }));
}
export function projectCols() {
  if (S.route.tab === 'windows') return [['', 'g'], ['Window', 'name'], ['State', 'state', '160px']];
  return [['', 'g'], ['', 'g'], ['Conversation', 'label'], ['Tool', 'tool', '104px'], ['State', 'state', '124px'], ['Age', 'age', '72px']];
}
export function projectRows() {
  const r = S.route;
  if (r.tab === 'conversations' || r.tab === 'overview') return convRows('project', r.id);
  if (r.tab === 'windows') {
    const p = projectOf(r.id);
    return p ? p.windows.map((w) => ({ key: 'w:' + p.id + '/' + w.key, kind: 'window', id: w.key, w, project: p.id })) : [];
  }
  return [];
}
export function projectPanel() {
  const r = S.route;
  if (r.tab === 'history') return historyBody();
  if (r.tab === 'board') return boardPanel(projectOf(r.id));
  if (r.tab === 'git') {
    const p = projectOf(r.id);
    return h('div', { class: 'cards' }, card('branch', 'git status', p && p.git ? [h('div', { class: 'stat' }, h('span', { class: 'mono strong' }, p.git.branch), h('span', { class: 'pill ' + (p.git.changed ? 'warn' : 'ok') }, p.git.changed ? p.git.changed + ' files changed' : 'clean')),
      h('p', { class: 'mono muted small' }, p.root), p.git.lines.length ? h('pre', { class: 'pre' }, p.git.lines.join('\n')) : null] : empty('branch', 'Not a git repository', p ? p.root : ''), 'wide'));
  }
  return null;
}
export default {
  route: (p) => p[0] === 'project' && p[1] && { view: 'project', id: p[1], tab: p[2] || 'overview' },
  head: projectHead, tabs: projectTabs, cols: projectCols, rows: projectRows,
  actions: (r, add, pid) => openAction(add, pid),
  load: () => { if (S.route.tab === 'history') loadHistory(); loadAccounts(); },
  onEvent: (kind) => { if (kind === 'accounts') S.mainKey = ''; },
  preview: () => S.route.tab === 'overview' || S.route.tab === 'conversations',
  // Git and windows are the tmux session's (cairn web); the desk shows its changes on Changes.
  below: () => (S.route.tab === 'overview' && cap('tmux') ? summary(projectOf(S.route.id)) : null),
  sortable: () => S.route.tab !== 'windows',
  panel: () => ['board', 'git', 'history'].includes(S.route.tab), panelBody: projectPanel,
};
