// The control surface (spec v4): a conversation's open, rename, restart,
// archive and delete; a project's windows, its tmux session, its name.
// Each button runs one allowlisted action: the page shows its cairn
// command first (ask), and the destructive ones are marked so (danger).
import { btn, can, cap, h, icon, projectOf } from './core.js';
import { act, rename, toast } from './commands.js';
import { ask, form, pick } from './palette.js';

const NAME = '^[a-z0-9][a-z0-9_-]{0,62}$'; // the server's id rule (view.CheckID)
const ASK = { ask: true };

export const restart = (c) => act('agents.restart', { conv: c.id }, [c], ASK);
export const remove = (c) => act('agents.rm', c.rev ? { conv: c.id, rev: c.rev } : { conv: c.id }, [c], ASK);
export const purge = (c) => act('agents.purge', { conv: c.id }, [c], ASK);
export const stop = (pid) => act('project.stop', { project: pid }, null, ASK);
export const archiveProject = (pid) => act('project.archive', { project: pid }, null, ASK);
export function newWindow(pid) {
  form('New window · ' + pid, [{ name: 'name', label: 'Window name', placeholder: 'logs', pattern: NAME }],
    (v) => act('project.window.add', { project: pid, name: v.name }, null, ASK), 'win');
}
const windowsOf = (pid) => { const p = projectOf(pid); return p ? p.windows.map((w) => w.key) : []; };
// pickWindow asks which window of pid (w given: that one).
function pickWindow(pid, w, title, done) {
  if (w) { done(w); return; }
  const ws = windowsOf(pid);
  if (!ws.length) { toast('warn', pid + ' has no windows'); return; }
  pick(title + ' · ' + pid, ws.map((x) => ({ label: x, value: x })), done);
}
export function closeWindow(pid, w) {
  pickWindow(pid, w, 'Close a window', (x) => act('project.window.rm', { project: pid, window: x }, null, ASK));
}
export function renameWindow(pid, w) {
  pickWindow(pid, w, 'Rename a window', (x) => ask('Rename window ' + x + ' · ' + pid, x, 'new name',
    (v) => (new RegExp(NAME).test(v) ? v !== x && act('project.window.rename', { project: pid, window: x, name: v }, null, ASK) : toast('warn', 'a window name: lowercase letters, digits, - and _'))));
}
export function renameProject(pid) {
  ask('Rename project ' + pid, pid, 'new id', (v) => (new RegExp(NAME).test(v) ? v !== pid && act('project.rename', { project: pid, name: v }, null, ASK) : toast('warn', 'a project id: lowercase letters, digits, - and _')));
}

// convButtons are a conversation's actions as the ⋯ sheet shows them:
// the essentials, then "More" (folded) with the rest.
// Each is left out where the server does not run its action (can).
export function convButtons(v, it, more) {
  const on = (id, el) => (can(id) ? el : null);
  const first = [
    v.archived ? null : on('agents.resume', it('play', !cap('desk') ? 'Open in its window' : v.live ? 'Open' : 'Resume', () => act('agents.resume', { conv: v.id }, [v]))),
    on('agents.name', it('pencil', 'Rename', () => rename(v))),
    v.archived ? null : on('agents.restart', it('sync', 'Restart', () => restart(v))),
    v.archived ? on('agents.unarchive', it('unarchive', 'Unarchive', () => act('agents.unarchive', { convs: v.id }, [v]))) : on('agents.archive', it('archive', 'Archive', () => act('agents.archive', { convs: v.id }, [v]), 'danger')),
    on('agents.rm', it('x', 'Delete', () => remove(v), 'danger')),
    cap('desk') && v.live && !v.hosted && v.state !== 'stopped' ? on('agents.stop', it('stop', 'Stop', () => act('agents.stop', { conv: v.id }, [v], ASK), 'danger')) : null,
  ];
  const rest = [...(more || []), on('agents.purge', it('x', 'Delete with transcript (to trash)', () => purge(v), 'danger'))].filter(Boolean);
  return [h('div', { class: 'acts' }, first), rest.length ? h('details', { class: 'more' }, h('summary', {}, icon('dots', 'sm'), 'More'), h('div', { class: 'acts' }, rest)) : null];
}

// projectButtons are a project head's window and session buttons.
export function projectButtons(p) {
  const out = can('project.window.add') ? [btn('New window', 'win', 'w', () => newWindow(p.id))] : [];
  if (!can('project.stop')) return out;
  const st = btn('Stop session', 'stop', 's', () => stop(p.id), 'danger');
  if (!p.live) st.disabled = true;
  return out.concat(st);
}

// convActions add a conversation's control actions to the palette:
// part "restart" (after rename) or "delete" (after archive).
export function convActions(add, ts, part) {
  if (ts.length !== 1) return;
  const c = ts[0];
  const o = ' · "' + c.label + '"';
  if (part === 'restart') { if (!c.archived) add('X', 'restart' + o, () => restart(c), '', 'cairn agent restart', 'sync'); return; }
  add('D', 'delete' + o, () => remove(c), 'danger', 'cairn agent rm', 'x');
  add('', 'delete with transcript' + o, () => purge(c), 'danger', 'cairn agent rm --purge', 'x');
}
// projectActions add a project's control actions (a window row: that
// window) to the palette.
export function projectActions(add, pid, r) {
  const w = r && r.kind === 'window' && r.project === pid ? r.id : '';
  add('w', 'new window · ' + pid, () => newWindow(pid), '', 'cairn project window add', 'win');
  add('', 'rename window · ' + (w || pid), () => renameWindow(pid, w), '', 'cairn project window rename', 'pencil');
  add('W', 'close window · ' + (w || pid), () => closeWindow(pid, w), 'danger', 'cairn project window rm', 'x');
  add('s', 'stop tmux session · ' + pid, () => stop(pid), 'danger', 'cairn project stop', 'stop');
  add('', 'rename project · ' + pid, () => renameProject(pid), '', 'cairn project rename', 'pencil');
  add('', 'archive project · ' + pid, () => archiveProject(pid), 'danger', 'cairn project archive', 'archive');
}
// controlKey runs the control key k (X D w W s) on the current row.
export function controlKey(k, ts, pid, r) {
  const c = ts.length === 1 ? ts[0] : null;
  const w = r && r.kind === 'window' ? r.id : '';
  const need = (x, what) => { if (!x) toast('warn', 'select ' + what + ' first'); return !!x; };
  if (k === 'X') { if (need(c, 'a conversation') && !c.archived) restart(c); } else if (k === 'D') { if (need(c, 'a conversation')) remove(c); } else if (k === 'w') { if (need(pid, 'a project')) newWindow(pid); } else if (k === 'W') { if (need(pid, 'a project')) closeWindow(pid, w); } else if (k === 's') { if (need(pid, 'a project')) stop(pid); }
}
export const CONTROL_KEYS = ['X', 'D', 'w', 'W', 's'];
