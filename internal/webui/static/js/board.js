// The project board (docs/guide/board.md): a project's tasks, last
// conversations and notes, on its Board tab. Every change is an
// allowlisted cairn todo action (the dock shows its command) or POST
// /ui/note (cairn note <p> --stdin, named on the Save button). Titles and
// notes are set as text, never as markup.
import { CSRF, READONLY, S, age, btn, card, convOf, empty, h, icon, iconBtn, jobsSoon, stateIcon, toolMark } from './core.js';
import { act, toast, whenDone } from './commands.js';
import { go } from './router.js';
import { renderMain } from './table.js';

// B is the board's UI state (edits, drafts, the notes' base revision) and
// the panel built last: kept while its data is unchanged or a field in it
// has the focus; the conversations card is replaced on its own.
const B = { edit: '', editDraft: '', notes: '', draft: '', base: '', stale: false, add: '', addFor: '', node: null, sig: '', convs: null, convSig: '', force: false };
const redraw = () => { B.sig = ''; B.force = true; S.mainKey = ''; renderMain(); };
// board.MaxNotes, web noteMaxBody.
const NOTES_MAX = 262144;
const NOTE_BODY_MAX = 787456;
const typing = () => {
  const a = document.activeElement;
  return !!(B.node && B.node.isConnected && a && B.node.contains(a) && (a.tagName === 'INPUT' || a.tagName === 'TEXTAREA'));
};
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
    return h('li', { class: 'task' }, titleForm(B.editDraft, 'task title', (v) => { B.edit = ''; act('todo.edit', { project: p.id, id: t.id, title: v }); redraw(); },
      () => { B.edit = ''; redraw(); }, (v) => { B.editDraft = v; }));
  }
  const acts = [];
  if (!READONLY) {
    if (t.status === 'doing') acts.push(btn('Done', 'check', '', () => run('todo.done'), 'go'));
    else if (t.status === 'todo') acts.push(btn('Start', 'play', '', () => run('todo.start')));
    else acts.push(btn('Reopen', 'undo', '', () => run('todo.reopen')));
    if (t.status !== 'done') {
      acts.push(iconBtn('pencil', 'Edit title', () => { B.edit = key; B.editDraft = t.title; redraw(); }), iconBtn('x', 'Remove (cairn undo brings it back)', () => run('todo.rm')));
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
    : [h('p', { class: 'muted' }, 'No tasks yet. Add the first one here, or: cairn todo add -p ' + p.id + ' <title>')];
  return card('check', 'Tasks', [add, ...body], 'wide', h('span', { class: 'count' }, b.open + ' open'));
}

const lastConvs = (p) => p.convs.map(convOf).filter((c) => c && !c.archived).sort((a, c) => c.at - a.at).slice(0, 5);
const convSig = (p) => JSON.stringify(lastConvs(p).map((c) => [c.id, c.label, c.state, c.tool, age(c.at)]));

function convsCard(p) {
  const cs = lastConvs(p);
  return card('chat', 'Last conversations', cs.length ? h('ul', { class: 'tasks' }, cs.map((c) => h('li', { class: 'task' },
    stateIcon(c), h('a', { class: 'tt', href: '#/c/' + encodeURIComponent(c.id) }, c.label), toolMark(c.tool, true), h('span', { class: 'age' }, age(c.at)))))
    : h('p', { class: 'muted' }, 'none yet'), 'wide');
}

// saveNotes: too long, or changed elsewhere (exit 3), keeps the draft.
async function saveNotes(p, text) {
  const n = new TextEncoder().encode(text).length;
  if (n > NOTES_MAX) { toast('warn', 'notes not saved: ' + Math.ceil(n / 1024) + ' KiB, at most 256 KiB (text kept)'); return; }
  const body = new URLSearchParams({ csrf: CSRF, project: p.id, base: B.base, text });
  if (body.toString().length > NOTE_BODY_MAX) {
    toast('warn', 'notes not saved: too long for the web; use cairn note ' + p.id + ' (text kept)');
    return;
  }
  try {
    const r = await fetch('/ui/note', { method: 'POST', body });
    const j = await r.json().catch(() => ({ error: r.statusText }));
    if (!r.ok) throw new Error(r.status === 413 ? 'too long for the web (edit it with cairn note ' + p.id + ')' : j.error || r.statusText);
    S.seen.set(j.id, j.done);
    jobsSoon();
    whenDone(j, (job) => {
      if (job.code === 0) { B.notes = ''; B.stale = false; redraw(); } else if (job.code === 3) {
        B.stale = true; redraw(); toast('warn', 'notes changed elsewhere — reload (your text is kept)');
      }
    });
  } catch (e) { toast('crit', 'notes not saved: ' + e.message + ' (your text is kept)'); }
}

function notesCard(p) {
  const b = p.board;
  if (B.notes === p.id) {
    const ta = h('textarea', { class: 'notesed', 'aria-label': 'notes of ' + p.id, spellcheck: 'false', rows: '14' });
    ta.value = B.draft;
    ta.addEventListener('input', () => { B.draft = ta.value; });
    setTimeout(() => ta.focus());
    const stale = B.stale ? [h('p', { class: 'warn small', role: 'alert' }, 'Changed elsewhere since you opened them; your text is kept below.'),
    h('div', { class: 'cardfoot' }, btn('Reload', 'undo', '', () => { B.draft = B.p.board.notes; B.base = B.p.board.notesRev; B.stale = false; redraw(); }),
      btn('Save anyway', 'check', '', () => { B.base = B.p.board.notesRev; B.stale = false; saveNotes(p, ta.value); }))] : [];
    return card('note', 'Notes', [...stale, ta, h('div', { class: 'cardfoot' },
      btn('Save', 'check', '', () => saveNotes(p, ta.value), 'primary'), btn('Cancel', 'x', '', () => { B.notes = ''; B.stale = false; redraw(); }),
      h('span', { class: 'mono muted small' }, 'cairn note ' + p.id + ' --stdin --base ' + B.base))], 'wide');
  }
  const edit = READONLY ? null : b.notesCut ? h('span', { class: 'muted small' }, 'long notes: edit with cairn note ' + p.id)
    : btn('Edit', 'pencil', '', () => { B.notes = p.id; B.draft = b.notes; B.base = b.notesRev; B.stale = false; redraw(); });
  return card('note', 'Notes', [b.notes ? h('pre', { class: 'pre notes' }, b.notes) : h('p', { class: 'muted' }, 'No notes yet: where things are, decisions, what is next.'),
    b.notesCut ? h('p', { class: 'muted small' }, '… cut here: cairn note ' + p.id + ' --print shows all') : null, h('div', { class: 'cardfoot' }, edit)], 'wide');
}

// boardPanel is project p's Board tab.
export function boardPanel(p) {
  if (!p) return empty('folder', 'No such project', '');
  B.p = p; // the latest data, for Reload
  if (B.addFor !== p.id) { B.addFor = p.id; B.add = ''; B.edit = ''; B.notes = ''; B.stale = false; }
  if (!p.board) return empty('check', 'No board', 'The board of ' + p.id + ' cannot be read: cairn todo ls ' + p.id + ' says why.');
  const sig = JSON.stringify([p.id, p.board, B.edit, B.notes, B.stale, READONLY]);
  if (B.node && !B.force && (sig === B.sig || typing())) {
    const cs = convSig(p);
    if (cs !== B.convSig) { const n = convsCard(p); B.convs.replaceWith(n); B.convs = n; B.convSig = cs; }
    return B.node;
  }
  B.force = false;
  B.sig = sig;
  B.convs = convsCard(p);
  B.convSig = convSig(p);
  B.node = h('div', { class: 'cards board' }, tasksCard(p), B.convs, notesCard(p));
  return B.node;
}

// boardChip is the open-task count on a home row (none without any).
export function boardChip(p) {
  const n = openTasks(p);
  return n ? h('a', { class: 'pill quiet', href: '#/project/' + encodeURIComponent(p.id) + '/board', title: n + ' open tasks', onclick: (e) => { e.stopPropagation(); e.preventDefault(); go('#/project/' + encodeURIComponent(p.id) + '/board'); } }, icon('check', 'xs'), String(n)) : null;
}
