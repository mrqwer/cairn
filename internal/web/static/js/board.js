// The project board (docs/guide/board.md): a project's tasks, last
// conversations and notes, on its Board tab. Every change is an
// allowlisted cairn todo action (the dock shows its command) or POST
// /ui/note (cairn note <p> --stdin, named on the Save button). Titles and
// notes are set as text, never as markup.
import { CSRF, READONLY, S, age, btn, card, convOf, empty, h, icon, iconBtn, jobsSoon, stateIcon, toolMark } from './core.js';
import { act, toast, whenDone } from './commands.js';
import { go } from './router.js';
import { renderMain } from './table.js';

// B is the board's UI state: the task whose title is edited ("p/id"),
// the notes editor's project and its draft, the add field's draft, and
// the panel built last (kept while nothing it shows changed, so typing
// survives a refresh).
const B = { edit: '', notes: '', draft: '', add: '', addFor: '', node: null, sig: '' };
const redraw = () => { B.sig = ''; S.mainKey = ''; renderMain(); };
const day = (ms) => new Date(ms).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });

// openTasks is a project's count of tasks not done (its home row shows it).
export const openTasks = (p) => (p && p.board ? p.board.open : 0);

// titleForm is a one-line title field: Enter saves (Add without a
// Cancel: the new-task field), Esc cancels.
function titleForm(value, label, onSave, onCancel, onInput) {
  const inp = h('input', { value, 'aria-label': label, placeholder: label, maxlength: '200', autocomplete: 'off', enterkeyhint: 'done' });
  inp.addEventListener('input', () => onInput && onInput(inp.value));
  inp.addEventListener('keydown', (e) => { if (e.key === 'Escape' && onCancel) { e.preventDefault(); onCancel(); } });
  const save = (e) => {
    e.preventDefault();
    const v = inp.value.trim();
    if (!v) { toast('warn', 'type a title first'); inp.focus(); return; }
    onSave(v);
  };
  return h('form', { class: 'reply btitle', onsubmit: save }, inp, h('button', { class: 'btn primary', type: 'submit', disabled: READONLY }, onCancel ? 'Save' : 'Add'),
    onCancel ? h('button', { class: 'btn', type: 'button', onclick: onCancel }, 'Cancel') : null);
}

function taskRow(p, t) {
  const key = p.id + '/' + t.id;
  const run = (id) => act(id, { project: p.id, id: t.id });
  if (B.edit === key) {
    return h('li', { class: 'task' }, titleForm(t.title, 'task title', (v) => { B.edit = ''; act('todo.edit', { project: p.id, id: t.id, title: v }); redraw(); },
      () => { B.edit = ''; redraw(); }));
  }
  const acts = [];
  if (!READONLY) {
    if (t.status === 'doing') acts.push(btn('Done', 'check', '', () => run('todo.done'), 'go'));
    else if (t.status === 'todo') acts.push(btn('Start', 'play', '', () => run('todo.start')));
    else acts.push(btn('Reopen', 'undo', '', () => run('todo.reopen')));
    if (t.status !== 'done') {
      acts.push(iconBtn('pencil', 'Edit title', () => { B.edit = key; redraw(); }), iconBtn('x', 'Remove (cairn undo brings it back)', () => run('todo.rm')));
    }
  }
  return h('li', { class: 'task ' + t.status }, h('span', { class: 'mono muted' }, '#' + t.id), h('span', { class: 'tt' }, t.title),
    t.status === 'done' ? h('span', { class: 'age' }, day(t.at)) : null, h('span', { class: 'ta' }, acts));
}

function tasksCard(p) {
  const b = p.board;
  const list = (name, ts, more) => ts.length ? [h('h4', {}, name), h('ul', { class: 'tasks' }, ts.map((t) => taskRow(p, t))),
    more > 0 ? h('p', { class: 'muted small' }, '+' + more + ' more: cairn todo ls ' + p.id) : null] : null;
  const add = READONLY ? null : titleForm(B.add, 'add a task', (v) => { B.add = ''; act('todo.add', { project: p.id, title: v }); redraw(); }, null, (v) => { B.add = v; });
  const body = b.all ? [list('Doing', b.doing), list('Next', b.next, b.todo - b.next.length), list('Done lately', b.done)].flat()
    : [h('p', { class: 'muted' }, 'No tasks yet. Add the first one here, or: cairn todo add ' + p.id + ' <title>')];
  return card('check', 'Tasks', [add, ...body], 'wide', h('span', { class: 'count' }, b.open + ' open'));
}

function convsCard(p) {
  const cs = p.convs.map(convOf).filter((c) => c && !c.archived).sort((a, c) => c.at - a.at).slice(0, 5);
  return card('chat', 'Last conversations', cs.length ? h('ul', { class: 'tasks' }, cs.map((c) => h('li', { class: 'task' },
    stateIcon(c), h('a', { class: 'tt', href: '#/c/' + encodeURIComponent(c.id) }, c.label), toolMark(c.tool, true), h('span', { class: 'age' }, age(c.at)))))
    : h('p', { class: 'muted' }, 'none yet'), 'wide');
}

async function saveNotes(p, text) {
  try {
    const r = await fetch('/ui/note', { method: 'POST', body: new URLSearchParams({ csrf: CSRF, project: p.id, text }) });
    const j = await r.json().catch(() => ({ error: r.statusText }));
    if (!r.ok) throw new Error(r.status === 413 ? 'too long for the web (edit it with cairn note ' + p.id + ')' : j.error || r.statusText);
    S.seen.set(j.id, j.done);
    jobsSoon();
    whenDone(j, (job) => { if (job.code === 0) { B.notes = ''; redraw(); } });
  } catch (e) { toast('crit', 'notes not saved: ' + e.message); }
}

function notesCard(p) {
  const b = p.board;
  if (B.notes === p.id) {
    const ta = h('textarea', { class: 'notesed', 'aria-label': 'notes of ' + p.id, spellcheck: 'false', rows: '14' });
    ta.value = B.draft;
    ta.addEventListener('input', () => { B.draft = ta.value; });
    setTimeout(() => ta.focus());
    return card('note', 'Notes', [ta, h('div', { class: 'cardfoot' },
      btn('Save', 'check', '', () => saveNotes(p, ta.value), 'primary'), btn('Cancel', 'x', '', () => { B.notes = ''; redraw(); }),
      h('span', { class: 'mono muted small' }, 'cairn note ' + p.id + ' --stdin'))], 'wide');
  }
  const edit = READONLY ? null : b.notesCut ? h('span', { class: 'muted small' }, 'long notes: edit with cairn note ' + p.id)
    : btn('Edit', 'pencil', '', () => { B.notes = p.id; B.draft = b.notes; redraw(); });
  return card('note', 'Notes', [b.notes ? h('pre', { class: 'pre notes' }, b.notes) : h('p', { class: 'muted' }, 'No notes yet: where things are, decisions, what is next.'),
    b.notesCut ? h('p', { class: 'muted small' }, '… cut here: cairn note ' + p.id + ' --print shows all') : null, h('div', { class: 'cardfoot' }, edit)], 'wide');
}

// boardPanel is project p's Board tab.
export function boardPanel(p) {
  if (!p) return empty('folder', 'No such project', '');
  if (B.addFor !== p.id) { B.addFor = p.id; B.add = ''; B.edit = ''; }
  if (!p.board) return empty('check', 'No board', 'The board of ' + p.id + ' cannot be read: cairn todo ls ' + p.id + ' says why.');
  const sig = JSON.stringify([p.id, p.board, p.convs.slice(0, 8).map((id) => { const c = convOf(id); return c && [c.label, c.state, age(c.at)]; }), B.edit, B.notes, READONLY]);
  if (B.node && sig === B.sig) return B.node;
  B.sig = sig;
  B.node = h('div', { class: 'cards board' }, tasksCard(p), convsCard(p), notesCard(p));
  return B.node;
}

// boardChip is the open-task count on a home row (none without any).
export function boardChip(p) {
  const n = openTasks(p);
  return n ? h('a', { class: 'pill quiet', href: '#/project/' + encodeURIComponent(p.id) + '/board', title: n + ' open tasks', onclick: (e) => { e.stopPropagation(); e.preventDefault(); go('#/project/' + encodeURIComponent(p.id) + '/board'); } }, icon('check', 'xs'), String(n)) : null;
}
