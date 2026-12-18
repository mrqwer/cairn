// A project: overview, conversations, windows, git, note, history.
import { S, TOOL_ICON, avatar, btn, card, empty, h, head, icon, loadAccounts, loadHistory, projectOf } from './core.js';
import { act, newTools } from './commands.js';
import { openAction } from './palette.js';
import { convRows } from './conversations.js';
import { projectAccounts } from './accounts.js';
import { historyBody } from './history.js';
import { boardPanel } from './board.js';
import { projectButtons } from './control.js';

// summary is the project overview's cards: the DevLog note, git, windows.
export function summary(p) {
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
export function noteCard(p) {
  if (!p || !p.note) return card('note', 'DevLog note', empty('note', 'No note for this project', 'Set note = "~/DevLog/…md" in its config, or devlog_note in 99_System/system/project_registry.json.'), 'wide');
  const lines = (xs) => xs.length ? xs.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—');
  return card('note', 'DevLog · ' + p.note.name, [h('div', { class: 'callouts' }, h('div', { class: 'callout' }, h('b', {}, icon('target', 'sm'), 'Сейчас'), lines(p.note.now)),
    h('div', { class: 'callout next' }, h('b', {}, icon('chevR', 'sm'), 'Следующий шаг'), lines(p.note.next))),
  h('div', { class: 'cardfoot' }, h('span', { class: 'mono muted small' }, p.note.path), btn('Open in editor', 'note', 'N', () => act('note.open', { project: p.id })))], 'wide');
}
export function projectHead() {
  const r = S.route;
  const p = projectOf(r.id);
  if (!p) return head(r.id, icon('folder'), 'No project ' + r.id, null, []);
  const facts = [h('span', {}, icon('win', 'sm'), h('b', {}, p.live + '/' + p.total), ' windows live'), h('span', {}, icon('chat', 'sm'), h('b', {}, p.convs.length), ' conversations')];
  if (p.git) facts.push(h('span', { class: 'mono' }, icon('branch', 'sm'), h('b', {}, p.git.branch), p.git.changed ? h('span', { class: 'warn' }, ' · ' + p.git.changed + ' changed') : ''));
  if (p.changes) facts.push(h('span', {}, icon('plan', 'sm'), 'plan ', h('b', { class: 'warn' }, p.changes + ' changes')));
  for (const a of projectAccounts(p.id)) facts.push(h('span', {}, icon('key', 'sm'), a.tool + ' account ', h('b', {}, a.name)));
  const btns = [btn('Open', 'play', 'Enter', () => act('ws.open', { project: p.id }), 'primary')];
  const news = newTools().map(([k, tool]) => btn(tool, TOOL_ICON[tool] || 'bot', 'n ' + k, () => act('agents.new', { project: p.id, tool }), 'tool'));
  if (news.length) btns.push(h('div', { class: 'group', role: 'group', 'aria-label': 'new conversation' }, news));
  btns.push(...projectButtons(p));
  if (p.note) btns.push(btn('Note', 'note', 'N', () => act('note.open', { project: p.id })));
  // The default account is in More (the palette); Apply shows only when
  // the config and tmux differ (spec v4: essentials first).
  btns.push(btn('Plan', 'plan', '', () => act('ws.plan', { project: p.id })));
  if (p.changes) btns.push(btn('Apply ' + p.changes, 'apply', '', () => act('ws.apply', { project: p.id }), 'danger'));
  return head(p.id, avatar(p.id, p.state.tone, true), p.id, facts, btns, h('span', { class: 'pill ' + p.state.tone }, h('span', { class: 'dot ' + p.state.tone }), p.state.text), 'stack');
}
export function projectTabs() {
  const r = S.route;
  const p = projectOf(r.id);
  const tabs = [['overview', 'Overview', null, 'home'], ['board', 'Board', p && p.board && p.board.open, 'check'], ['conversations', 'Conversations', p && p.convs.length, 'chat'], ['windows', 'Windows', p && p.total, 'win'], ['git', 'Git', null, 'branch'], ['note', 'Note', null, 'note'], ['history', 'History', null, 'history']];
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
  const p = projectOf(r.id);
  return h('div', { class: 'cards' }, noteCard(p));
}
export default {
  route: (p) => p[0] === 'project' && p[1] && { view: 'project', id: p[1], tab: p[2] || 'overview' },
  head: projectHead, tabs: projectTabs, cols: projectCols, rows: projectRows,
  actions: (r, add, pid) => openAction(add, pid),
  load: () => { if (S.route.tab === 'history') loadHistory(); loadAccounts(); },
  onEvent: (kind) => { if (kind === 'accounts') S.mainKey = ''; },
  preview: () => S.route.tab === 'overview' || S.route.tab === 'conversations',
  below: () => (S.route.tab === 'overview' ? summary(projectOf(S.route.id)) : null),
  sortable: () => S.route.tab !== 'windows',
  panel: () => ['board', 'git', 'note', 'history'].includes(S.route.tab), panelBody: projectPanel,
};
