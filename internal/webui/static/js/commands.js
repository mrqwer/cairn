// The commands: every action is an allowlisted id the server builds into
// a cairn argv (view.WebAction); the Commands panel shows that argv before
// it runs and its output after. The toasts live in its bar.
import { DOCK, READONLY, S, TOASTS, can, clockOf, dur, fades, getJSON, h, icon, iconBtn, ids, jobsSoon, loadAccounts, postForm, refreshSoon, render, replace, store, tip } from './core.js';
import { curRow, renderMain } from './table.js';
import { ask, confirmRun, pick } from './palette.js';

// ---------- the actions (the terminal UI's keys) ----------
export const HINT = {
  'ws.open': 'запускает проект и переключает tmux · start the project, switch tmux to it',
  'agents.resume': 'продолжает разговор в его окне · resume the conversation in its window',
  'agents.new': 'новый разговор в проекте · new conversation in the project',
  'note.open': 'открывает заметки проекта · edit the project notes',
  'agents.name': 'переименовывает разговор · rename the conversation',
  'agents.move': 'переносит в проект · put in a project',
  'agents.mark.important': 'помечает важным · mark important',
  'agents.mark.open': 'помечает незавершённым · mark open (unfinished)',
  'agents.archive': 'архивирует (cairn undo вернёт) · archive (undoable)',
  'agents.unarchive': 'возвращает из архива · unarchive',
  'agents.clean': 'архивирует пустые разговоры · archive empty conversations',
  'ws.plan': 'показывает, что изменит apply · show what apply would change',
  'ws.apply': 'приводит tmux к конфигу · make tmux match the config',
  'ws.up': 'приводит все проекты к конфигу · sync every project with its config',
  'history.undo': 'отменяет изменение · undo a recorded change',
  doctor: 'проверяет систему · check what needs attention',
  'agents.switch': 'продолжает на другом аккаунте · continue on another account',
  'accounts.add': 'добавляет аккаунт (вход — отдельно) · add an account (log in next)',
  'accounts.login': 'вход в аккаунт в окне tmux · log in, in a tmux window',
  'accounts.default': 'аккаунт по умолчанию · default account',
  'accounts.ls': 'список аккаунтов · list the accounts',
  'ws.edit': 'открывает конфиг проекта в $EDITOR (окно tmux) · edit the project config in $EDITOR, in a tmux window',
  'agents.restart': 'перезапускает инструмент в его окне · restart the tool in its pane',
  'agents.rm': 'удаляет запись разговора (cairn undo вернёт) · delete the record (undoable)',
  'project.stop': 'закрывает tmux-сессию проекта · close the project\'s tmux session',
  'project.window.add': 'новое окно проекта · new window',
  'project.window.rm': 'закрывает окно проекта · close a window',
  'project.window.rename': 'переименовывает окно · rename a window',
  'project.rename': 'переименовывает проект · rename the project',
  'project.archive': 'архивирует проект · archive the project',
};
// hintOf is the one-line hint of a command line ("cairn <verb> …"): its
// verbs, singular or plural noun (CLI v2 renames them), map to an action.
export function hintOf(cmd) { return HINT[actionIdOf(cmd)] || ''; }
// actionIdOf is the action id of a command line ("cairn <verb> …"), or
// undefined.
export function actionIdOf(cmd) {
  let w = cmd.split(' ').slice(1);
  if (w[0] === '--socket') w = w.slice(2);
  w = w.map((x) => x.replace(/^--/, ''));
  const noun = { agent: 'agents', agents: 'agents', account: 'accounts', accounts: 'accounts' }[w[0]];
  let id;
  if (w[0] === 'note' || (w.includes('note') && w[0] === 'open')) id = 'note.open';
  else if (w[0] === 'project' && w[1] === 'edit') id = 'ws.edit';
  else if (w[0] === 'project' && w[1] === 'window') id = 'project.window.' + w[2];
  else if (w[0] === 'project') id = 'project.' + w[1];
  else if (noun === 'agents' && w[1] === 'mark') id = w.includes('important') || w.includes('-important') ? 'agents.mark.important' : 'agents.mark.open';
  else if (noun) id = noun + '.' + ({ open: 'resume', rename: 'name', jump: 'resume' }[w[1]] || w[1]);
  else if (w[0] === 'sync') id = w.includes('plan') ? 'ws.plan' : w.length > 1 ? 'ws.apply' : 'ws.up';
  else id = { open: 'ws.open', plan: 'ws.plan', apply: 'ws.apply', up: 'ws.up', undo: 'history.undo', doctor: 'doctor' }[w[0]];
  return id;
}
export function convObject(cs) {
  const one = (c) => '"' + c.label + '" (' + c.tool + ' · ' + (c.project || 'unassigned') + ')';
  if (cs.length === 1) return one(cs[0]);
  const names = cs.slice(0, 3).map((c) => '"' + c.label + '"');
  if (cs.length > 3) names.push('+' + (cs.length - 3) + ' more');
  return cs.length + ' conversations: ' + names.join(', ');
}
// targets are the conversations an action acts on: the selection in the
// conversations view, else the current conversation.
export function targets() {
  if (S.picked.size && (S.route.view === 'convs' || S.route.tab === 'conversations')) {
    return [...S.picked].map((id) => S.convs.get(id)).filter(Boolean);
  }
  const r = curRow();
  return r && r.kind === 'conv' ? [r.conv] : [];
}
export function curProject() {
  if (S.route.view === 'project') return S.route.id;
  const r = curRow();
  if (!r) return '';
  if (r.kind === 'project') return r.id;
  return r.project || (r.conv && r.conv.project) || '';
}
export function newTools() {
  const tools = (S.data && S.data.tools) || [];
  const pick = (names) => names.find((n) => tools.includes(n));
  return [['u', pick(['claude'])], ['c', pick(['codex'])], ['i', pick(['agy', 'antigravity'])]].filter((x) => x[1]);
}


// act previews action id with params (the server builds the argv), shows
// the command in the dock, asks when it destroys or has a preview (or
// opt.ask: a link started it), then runs it. items are the conversations
// it acts on (named in the question, updated at once and put back if it
// fails). Actions of this tab run one after another: a second key while
// one runs waits in the queue, shown in the Commands panel, instead of
// being refused. The promise is the job once it started (null if not).
export let chain = Promise.resolve();
export function act(id, params, items, opt) {
  if (READONLY) { toast('warn', 'read-only: this server refuses actions'); return Promise.resolve(null); }
  if (!can(id)) { toast('warn', id + ': not available here'); return Promise.resolve(null); }
  // The selection is cleared when this action, made on it, succeeds.
  const fromPick = !!(items && items.length && S.picked.size && items.every((c) => S.picked.has(c.id)));
  const pend = { key: 'p' + Date.now() + Math.random(), id, command: '…', started: Date.now(), state: 'queued' };
  S.pend.push(pend);
  S.dockSel = pend.key;
  renderDock();
  const started = chain.then(() => runAct(pend, id, params, items, { ...(opt || {}), fromPick }));
  chain = started.then((job) => (job && !job.done ? new Promise((res) => afterJob(job.id, res)) : null)).catch(() => null);
  return started;
}
export async function runAct(pend, id, params, items, opt) {
  pend.state = 'preview';
  pend.started = Date.now();
  renderDock();
  const q = new URLSearchParams(params).toString();
  let doc;
  try {
    doc = await getJSON('/ui/action/' + id + (q ? '?' + q : ''));
  } catch (e) {
    pendEnd(pend, 'failed', e.message);
    return null;
  }
  pend.command = doc.command || id;
  renderDock();
  if (opt.ask || doc.refuse || doc.destructive || doc.preview || doc.confirmSlug) {
    const ok = await confirmRun(doc, items);
    if (!ok) { pendEnd(pend, 'cancelled', ''); return null; }
    if (typeof ok === 'string') params = { ...params, confirm: ok };
  }
  const mine = optimistic(id, items);
  pend.state = 'starting';
  renderDock();
  // Another tab's job may hold the runner: wait for it (up to 2 min).
  for (let tries = 0; ; tries++) {
    try {
      const job = await postForm('/ui/action/' + id, { ...params, digest: doc.digest });
      S.pend = S.pend.filter((p) => p !== pend);
      S.seen.set(job.id, job.done);
      S.dockSel = job.id;
      S.jobs = S.jobs.filter((j) => j.id !== job.id).concat([job]);
      afterJob(job.id, (j) => {
        S.dropOpt.push(...mine);
        if (j.code === 0 && opt.fromPick) { for (const c of items) S.picked.delete(c.id); renderMain(); }
      });
      // A start or a resume names the conversation it opened (cairn-desk).
      if (job.open && job.code === 0) whenDone(job, () => { location.hash = '#/c/' + encodeURIComponent(job.open); });
      if (!S.dockOpen) toggleDock();
      renderDock();
      jobsSoon();
      return job;
    } catch (e) {
      if (/^busy\b/.test(e.message) && tries < 160) {
        pend.state = 'waiting';
        pend.msg = e.message;
        renderDock();
        await new Promise((res) => setTimeout(res, 750));
        continue;
      }
      for (const id of mine) S.optimistic.delete(id);
      render();
      pendEnd(pend, 'failed', e.message);
      return null;
    }
  }
}
export function pendEnd(pend, state, msg) {
  pend.state = state;
  pend.msg = msg;
  pend.ended = Date.now();
  if (state === 'failed') toast('crit', msg, pend.command);
  renderDock();
  setTimeout(() => { S.pend = S.pend.filter((p) => p !== pend); renderDock(); }, state === 'failed' ? 30000 : 4000);
}
// afterJob runs fn(job) when job id ends (as loadJobs sees it end).
export function afterJob(id, fn) {
  if (!S.after.has(id)) S.after.set(id, []);
  S.after.get(id).push(fn);
}
export function jobDone(j) {
  const tone = j.code === 0 ? 'ok' : j.tone === 'warn' ? 'warn' : 'crit';
  if (j.code !== 0 || !S.dockOpen) toast(tone, (j.code === 0 ? '✓ ' : '✗ ') + j.word + ' · ' + dur(j.started, j.ended), j.command);
  const then = S.after.get(j.id) || [];
  S.after.delete(j.id);
  for (const fn of then) fn(j);
  if (/^cairn (--socket \S+ )?accounts? /.test(j.command)) loadAccounts(true);
  refreshSoon(0);
}
// whenDone runs fn(job) once job id ended (at once when it has).
export function whenDone(job, fn) {
  if (!job) return;
  if (job.done) fn(job); else afterJob(job.id, fn);
}
// optimistic shows the expected result of a conversation action until
// the state after its job arrives; it returns the ids it changed.
export function optimistic(id, items) {
  const mine = [];
  if (!items) return mine;
  for (const c of items) {
    const o = { ...c };
    if (id === 'agents.archive') o.archived = true;
    else if (id === 'agents.unarchive') o.archived = false;
    else if (id === 'agents.mark.important') o.important = !items.every((x) => x.important);
    else if (id === 'agents.mark.open') o.open = !items.every((x) => x.open);
    else continue;
    S.optimistic.set(c.id, o);
    mine.push(c.id);
  }
  render();
  return mine;
}
export async function undoLast() {
  try {
    const hj = await getJSON('/ui/history');
    const ev = (hj.events || []).find((e) => e.latest) || (hj.events || []).find((e) => !e.undone);
    if (!ev) { toast('warn', 'nothing to undo'); return; }
    act('history.undo', { event: ev.id });
  } catch (e) { toast('crit', e.message); }
}
export function rename(c) {
  ask('Rename ' + convObject([c]), c.label, 'name', (v) => v && act('agents.name', { conv: c.id, name: v }, [c]));
}
export function moveTo(cs) {
  const ps = (S.data.projects || []).map((p) => p.id);
  pick('Move ' + convObject(cs) + ' to', ps.map((p) => ({ label: p, value: p })).concat([{ label: 'none (no project)', value: 'none' }]),
    (v) => act('agents.move', { convs: ids(cs), project: v }, cs));
}


// ---------- command dock ----------
export function setDockHeight() {
  const hpx = S.dockOpen && entries().length ? S.dockH : 40;
  document.documentElement.style.setProperty('--dock', hpx + 'px');
  DOCK.classList.toggle('closed', !S.dockOpen);
}
export function toggleDock() { S.dockOpen = !S.dockOpen; store.setItem('cairn.dock', S.dockOpen ? '1' : '0'); setDockHeight(); renderDock(); }
export function entries() {
  const js = S.jobs.map((j) => ({ key: j.id, command: j.command, started: j.started, ended: j.ended, state: j.done ? (j.code === 0 ? 'ok' : j.tone) : 'running', job: j }));
  const ps = S.pend.map((p) => ({ key: p.key, command: p.command, started: p.started, ended: p.ended, state: p.state, pend: p }));
  return js.concat(ps).sort((a, b) => b.started - a.started);
}
// STATUS is each command state's pill: its word, tone and icon.
export const STATUS = {
  running: ['running', 'info'], starting: ['starting', 'info'], waiting: ['waiting', 'idle', 'clock'], queued: ['queued', 'idle', 'clock'],
  preview: ['preview', 'idle', 'eye'], ok: ['done', 'ok', 'check'], cancelled: ['cancelled', 'idle', 'dash'], failed: ['not run', 'crit', 'x'],
  warn: ['warning', 'warn', 'alert'], crit: ['failed', 'crit', 'x'],
};
export function statusPill(st) {
  const [word, tone, ic] = STATUS[st] || STATUS.crit;
  const tips = { preview: 'shown before it runs', queued: 'waits for the action before it', waiting: 'waits for the running command' };
  const el = h('span', { class: 'pill sp ' + tone }, ic ? icon(ic) : h('span', { class: 'spin xs' }), h('span', {}, word));
  return tips[st] ? tip(el, tips[st]) : el;
}
export function copyBtn(text, label) {
  const b = h('button', { class: 'copy', type: 'button', onclick: (e) => {
    e.stopPropagation();
    navigator.clipboard.writeText(text).then(() => {
      b.classList.add('done');
      replace(b, icon('check'), label ? 'copied' : null);
      setTimeout(() => { b.classList.remove('done'); replace(b, icon('copy'), label ? 'copy' : null); }, 1200);
    }, () => toast('warn', 'the browser refused the clipboard'));
  } }, icon('copy'), label ? 'copy' : null);
  return tip(b, 'Copy the command', !label);
}
// took is the Took cell: a run's duration; the state of one not run.
export function took(e) {
  if (e.state === 'preview') return 'preview';
  if (e.state === 'queued') return 'queued';
  if (e.state === 'waiting') return 'waiting';
  if (e.state === 'cancelled' || e.state === 'failed') return 'not run';
  return dur(e.started, e.ended);
}
export const live = (e) => e.state === 'running' || e.state === 'starting' || e.state === 'waiting';
// renderDock rebuilds the panel only when what it shows changed (not the
// ticking durations, which are updated in place), and never while the
// user has text selected in it: the rebuild waits until the selection
// ends.
export let lastDock = '', dockHeld = false;
export function dockSelecting() {
  const sel = document.getSelection();
  return !!(sel && !sel.isCollapsed && sel.anchorNode && DOCK.contains(sel.anchorNode));
}
document.addEventListener('selectionchange', () => { if (dockHeld && !dockSelecting()) { dockHeld = false; renderDock(); } });
export function renderDock() {
  const es = entries();
  const running = es.filter(live).length;
  if (S.dockSel === null && es.length) S.dockSel = es[0].key;
  const sel = es.find((e) => e.key === S.dockSel) || es[0];
  const sig = JSON.stringify([S.dockOpen, es.map((e) => [e.key, e.state, e.command, e.ended, e.job && e.job.lines.length, e.pend && e.pend.msg]), sel && sel.key]);
  if (sig === lastDock) {
    for (const td of DOCK.querySelectorAll('[data-k]')) {
      const e = es.find((x) => String(x.key) === td.dataset.k);
      if (e && live(e)) td.textContent = took(e);
    }
    return;
  }
  if (dockSelecting()) { dockHeld = true; return; }
  lastDock = sig;
  const grip = h('div', { class: 'grip', onmousedown: dragDock, role: 'separator', 'aria-orientation': 'horizontal', 'aria-label': 'resize the Commands panel' });
  const queued = es.filter((e) => e.state === 'queued').length;
  const failed = es.filter((e) => e.state === 'crit' || e.state === 'failed').length;
  const toggle = iconBtn(S.dockOpen ? 'chevD' : 'chevU', S.dockOpen ? 'Hide the Commands panel' : 'Show the Commands panel', (e) => { e.stopPropagation(); toggleDock(); }, 'L', 'sm');
  const bar = h('div', { class: 'dockbar', onclick: toggleDock }, icon('term'), h('b', {}, 'Commands'),
    es.length ? h('span', { class: 'count' }, es.length) : null,
    running ? h('span', { class: 'pill sp info' }, h('span', { class: 'spin xs' }), running + ' running') : null,
    queued ? h('span', { class: 'pill sp idle' }, icon('clock'), queued + ' queued') : null,
    failed ? h('span', { class: 'pill sp crit' }, icon('x'), failed + ' failed') : null,
    es.length ? null : h('span', { class: 'muted hint' }, 'every action shows here the cairn command it runs'),
    h('span', { class: 'grow' }), TOASTS, toggle);
  DOCK.classList.toggle('idle', !es.length);
  setDockHeight();
  if (!S.dockOpen || !es.length) { replace(DOCK, grip, bar); return; }
  const rows = es.map((e) => h('li', { class: 'row task ' + (live(e) ? 'running' : e.job ? 'done' : e.state === 'preview' ? 'shown' : e.state) + (sel && e.key === sel.key ? ' cur' : ''), tabindex: '0',
    onclick: () => { S.dockSel = e.key; renderDock(); }, onkeydown: (ev) => { if (ev.key === 'Enter') { ev.stopPropagation(); S.dockSel = e.key; renderDock(); } } },
    statusPill(e.state), h('div', { class: 'cmd', title: e.command }, h('div', { class: 'argv' }, h('span', {}, '$ ' + e.command)), hintOf(e.command) ? h('div', { class: 'hint' }, hintOf(e.command)) : null),
    h('div', { class: 'when' }, h('span', { class: 'took', 'data-k': String(e.key) }, took(e)), h('span', { class: 'at' }, clockOf(e.started)))));
  let out;
  if (!sel) out = h('div', { class: 'out muted' }, 'Run an action (Enter, a key or a button): its exact cairn command appears here before it runs, then its output.');
  else {
    const lines = sel.job ? sel.job.lines : [];
    const pendText = { preview: 'shown before it runs', starting: 'starting…', queued: 'queued: runs after the action before it', cancelled: 'cancelled: not run', failed: 'not run' };
    const exit = sel.job && sel.job.done ? h('div', { class: 'exit' }, h('span', { class: 'pill sp ' + sel.job.tone }, icon(sel.job.code === 0 ? 'check' : sel.job.tone === 'warn' ? 'alert' : 'x'), 'exit ' + sel.job.code + ': ' + sel.job.word), h('span', { class: 'muted' }, dur(sel.job.started, sel.job.ended)))
      : sel.pend ? h('div', { class: 'exit' }, h('span', { class: 'pill sp ' + (sel.state === 'failed' ? 'crit' : 'idle') }, (pendText[sel.state] || sel.state) + (sel.pend.msg ? ': ' + sel.pend.msg : '')))
        : h('div', { class: 'exit' }, h('span', { class: 'pill sp info' }, h('span', { class: 'spin xs' }), 'running…'), sel.job ? h('button', { class: 'btn sm danger', type: 'button', onclick: () => postForm('/ui/jobs/' + sel.job.id + '/cancel', {}).catch((e) => toast('crit', e.message)) }, icon('stop'), 'cancel') : null);
    out = h('div', { class: 'out' }, h('div', { class: 'cmdline' }, h('span', { class: 'pr' }, '$'), h('span', { class: 'c' }, sel.command.replace(/^/, '')), copyBtn(sel.command, true)),
      h('div', { class: 'lines' }, lines.length ? lines.join('\n') : h('span', { class: 'muted' }, sel.job ? (sel.job.done ? 'no output' : 'waiting for output…') : '')), sel.job && sel.job.truncated ? h('div', { class: 'warn' }, 'output truncated') : null, exit);
  }
  // The output follows a running command's end; a finished one opens at
  // its first line (at its end when it is long), then stays where the
  // reader scrolled it.
  const keepScroll = DOCK.querySelector('.out .lines');
  const same = keepScroll && keepScroll.dataset.k === String(sel && sel.key);
  const was = same && keepScroll.dataset.live === '1';
  const atEnd = sel && live(sel) ? (same ? keepScroll.scrollTop + keepScroll.clientHeight >= keepScroll.scrollHeight - 4 : true) : null;
  const jobsScroll = DOCK.querySelector('.jobs') ? DOCK.querySelector('.jobs').scrollTop : 0;
  replace(DOCK, grip, bar, h('div', { class: 'dockbody' }, h('ul', { class: 'jobs', 'aria-label': 'commands' }, rows), out));
  DOCK.querySelector('.jobs').scrollTop = jobsScroll;
  const nout = DOCK.querySelector('.out .lines');
  if (!nout) return;
  nout.dataset.k = String(sel.key);
  nout.dataset.live = live(sel) ? '1' : '';
  if (atEnd === true) nout.scrollTop = nout.scrollHeight;
  else if (atEnd === null && (!same || was)) nout.scrollTop = nout.scrollHeight > 3 * nout.clientHeight ? nout.scrollHeight : 0;
  else if (same) nout.scrollTop = keepScroll.scrollTop;
  fades(nout);
}
export function dragDock(e) {
  e.preventDefault();
  const y0 = e.clientY, h0 = S.dockH;
  document.documentElement.classList.add('dragging');
  const mv = (ev) => { S.dockH = Math.max(120, Math.min(window.innerHeight - 200, h0 + y0 - ev.clientY)); setDockHeight(); };
  const up = () => { document.documentElement.classList.remove('dragging'); removeEventListener('mousemove', mv); removeEventListener('mouseup', up); store.setItem('cairn.dockH', S.dockH); };
  addEventListener('mousemove', mv);
  addEventListener('mouseup', up);
}


export const TOAST_ICON = { ok: 'okc', warn: 'alert', crit: 'xc', info: 'info' };
export function toast(tone, text, sub) {
  text = String(text).replace(/^[✓✗] /, '');
  const t = tip(h('div', { class: 'toast ' + tone, role: 'status' }, icon(TOAST_ICON[tone] || 'info'), h('div', { class: 'tb' }, h('span', {}, text), sub ? h('span', { class: 'mono' }, '$ ' + sub) : null),
    iconBtn('x', 'Dismiss', () => t.remove(), '', 'xs')), text + (sub ? ' ($ ' + sub + ')' : ''));
  TOASTS.append(t);
  while (TOASTS.children.length > 2) TOASTS.firstChild.remove();
  setTimeout(() => { t.classList.add('out'); setTimeout(() => t.remove(), 200); }, tone === 'crit' ? 9000 : 4500);
}

