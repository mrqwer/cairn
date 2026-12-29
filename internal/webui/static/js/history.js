// History: every change cairn recorded; undo takes one back.
import { S, age, btn, empty, h, head, icon, loadHistory, matches, words } from './core.js';
import { act, undoLast } from './commands.js';
export function historyBody() {
  const r = S.route;
  let body;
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
  return body;
}
export default {
  hash: '#/history',
  rail: { label: 'History', icon: 'history', order: 1, section: 'system', module: 'history' },
  jump: { key: 'h', label: 'history', icon: 'history', order: 2, module: 'history' },
  route: (p) => p[0] === 'history' && { view: 'history' },
  head: () => head('History', icon('history', 'lead'), 'History', [h('span', {}, 'every change cairn recorded; undo takes one back')], [btn('Undo last', 'undo', '', undoLast, 'danger')]),
  panel: () => true, panelBody: historyBody,
  load: () => loadHistory(),
};
