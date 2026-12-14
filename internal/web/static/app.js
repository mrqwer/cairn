// cairn app: the home (projects with their conversations), the
// conversations (triage) and the command dock, over /ui/state, /ui/jobs
// and /events. Every action is an allowlisted id the server builds into a
// cairn argv (view.WebAction); the dock shows that argv before it runs
// and its output after. The DOM is built with createElement and text
// nodes only: no markup is ever parsed from data.
'use strict';

const SVGNS = 'http://www.w3.org/2000/svg';
const meta = (n) => document.querySelector('meta[name="' + n + '"]').content;
const CSRF = meta('cairn-csrf');
const READONLY = meta('cairn-readonly') === 'true';
const store = window.localStorage;

// ---------- DOM helpers ----------
function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'text') el.textContent = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? '' : String(v));
  }
  for (const c of kids.flat()) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}
const ICONS = {
  mark: 'M8 1 15 13H1z',
  home: 'M2 7 8 2l6 5v7H10V10H6v4H2z',
  chat: 'M2 3h12v8H6l-3 3v-3H2z',
  folder: 'M1 3h5l1 2h8v8H1z',
  search: 'M7 2a5 5 0 1 0 0 10A5 5 0 0 0 7 2zm3.5 8.5L15 15',
  term: 'M2 3h12v10H2zM4 6l2 2-2 2M8 10h4',
  play: 'M5 3v10l8-5z',
  plus: 'M8 3v10M3 8h10',
  note: 'M3 2h7l3 3v9H3zM10 2v3h3M5 8h6M5 11h6',
  list: 'M2 4h12M2 8h12M2 12h12',
  history: 'M8 2a6 6 0 1 0 6 6M8 5v3l2 2M2 2v4h4',
  pulse: 'M1 8h3l2-5 3 10 2-5h4',
  archive: 'M1 3h14v3H1zM2 6h12v8H2zM6 9h4',
  star: 'M8 1.5 10 6l4.5.4-3.4 3 1 4.6L8 11.6 3.9 14l1-4.6-3.4-3L6 6z',
  copy: 'M5 5h8v9H5zM3 11V2h8',
  chevron: 'M6 3l5 5-5 5',
  help: 'M8 1a7 7 0 1 0 0 14A7 7 0 0 0 8 1zM6 6a2 2 0 1 1 3 1.7c-.6.4-1 .8-1 1.5M8 11.5v.5',
  cmd: 'M6 6V4.5A1.5 1.5 0 1 0 4.5 6H11.5A1.5 1.5 0 1 0 10 4.5V11.5A1.5 1.5 0 1 0 11.5 10H4.5A1.5 1.5 0 1 0 6 11.5Z',
  key: 'M10 2a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM7 9l-5 5M4 12l2 2M11 6h.01',
  user: 'M8 2a3 3 0 1 0 0 6 3 3 0 0 0 0-6zM2.5 14c.8-2.8 3-4 5.5-4s4.7 1.2 5.5 4',
};
function icon(name) {
  const s = document.createElementNS(SVGNS, 'svg');
  s.setAttribute('viewBox', '0 0 16 16');
  s.setAttribute('aria-hidden', 'true');
  const p = document.createElementNS(SVGNS, 'path');
  p.setAttribute('d', ICONS[name] || '');
  p.setAttribute('fill', name === 'mark' || name === 'play' || name === 'star' ? 'currentColor' : 'none');
  p.setAttribute('stroke', 'currentColor');
  p.setAttribute('stroke-width', '1.4');
  p.setAttribute('stroke-linejoin', 'round');
  p.setAttribute('stroke-linecap', 'round');
  s.append(p);
  return s;
}
function replace(el, ...kids) { el.replaceChildren(...kids.flat().filter((k) => k !== null && k !== undefined && k !== false)); }

// ---------- time ----------
function age(ms) {
  if (!ms) return '—';
  const s = Math.max(0, Math.round((Date.now() - ms) / 1000));
  if (s < 60) return s + 's';
  if (s < 3600) return Math.floor(s / 60) + 'm';
  if (s < 86400) return Math.floor(s / 3600) + 'h';
  if (s < 86400 * 14) return Math.floor(s / 86400) + 'd';
  return Math.floor(s / 604800) + 'w';
}
function dur(a, b) {
  const ms = (b || Date.now()) - a;
  return ms < 1000 ? ms + ' ms' : ms < 60000 ? (ms / 1000).toFixed(1) + ' s' : Math.floor(ms / 60000) + 'm ' + Math.round((ms % 60000) / 1000) + 's';
}
const clockOf = (ms) => new Date(ms).toTimeString().slice(0, 8);

// ---------- state ----------
const S = {
  data: null, convs: new Map(), jobs: [], pend: [], route: { view: 'home' }, cur: {}, open: new Set(), picked: new Set(),
  filter: '', preview: store.getItem('cairn.preview') !== '0', dockOpen: store.getItem('cairn.dock') !== '0',
  dockH: +store.getItem('cairn.dockH') || 200, dockSel: null, sort: { key: 'age', asc: false }, tails: new Map(),
  history: null, prefix: null, mainKey: '', optimistic: new Map(), seen: new Map(),
  accounts: null, accountsAt: 0, logins: new Map(), after: new Map(), dropOpt: [], curIdx: {}, offline: false,
};

// ---------- server ----------
async function getJSON(path) {
  const r = await fetch(path, { headers: { Accept: 'application/json' } });
  const body = await r.json().catch(() => ({ error: r.statusText }));
  if (!r.ok) throw new Error(body.error || r.statusText);
  return body;
}
async function postForm(path, fields) {
  const r = await fetch(path, { method: 'POST', body: new URLSearchParams({ csrf: CSRF, ...fields }) });
  const body = await r.json().catch(() => ({ error: r.status === 403 ? 'refused' : r.statusText }));
  if (!r.ok) throw new Error(body.error || r.statusText);
  return body;
}
let stateTimer = 0, stateSeq = 0, booted = false;
function refreshSoon(ms) { clearTimeout(stateTimer); stateTimer = setTimeout(loadState, ms === undefined ? 150 : ms); }
// loadState numbers its requests: an older answer arriving after a newer
// one is dropped. Optimistic rows stay until a state asked for after
// their job ended (S.dropOpt) arrives.
async function loadState() {
  const n = ++stateSeq;
  const drop = S.dropOpt;
  S.dropOpt = [];
  try {
    const d = await getJSON('/ui/state');
    if (n !== stateSeq) { S.dropOpt.push(...drop); return; }
    const fresh = new Set();
    for (const c of d.convs) {
      const old = S.convs.get(c.id);
      if (S.data && (!old || old.state !== c.state || old.at !== c.at)) fresh.add(c.id);
    }
    S.data = d;
    S.convs = new Map(d.convs.map((c) => [c.id, c]));
    for (const id of drop) S.optimistic.delete(id);
    S.fresh = fresh;
    if (S.route.view === 'history' || S.route.tab === 'history') loadHistory();
    if (S.route.view === 'accounts' || S.route.view === 'project' || S.accounts === null) loadAccounts();
    render();
    // The route's link part (?sel=&do=) needs the conversations: it runs
    // once, after the first state actually applied (an older request
    // dropped above does not count).
    if (!booted) { booted = true; onRoute(); }
  } catch (e) {
    S.dropOpt.push(...drop);
    if (n === stateSeq) toast('crit', 'cannot load: ' + e.message);
  }
}
let jobsTimer = 0;
function jobsSoon() { clearTimeout(jobsTimer); jobsTimer = setTimeout(loadJobs, 80); }
async function loadJobs() {
  try {
    const js = await getJSON('/ui/jobs');
    for (const j of js) {
      const was = S.seen.get(j.id);
      if (was === false && j.done) jobDone(j);
      S.seen.set(j.id, j.done);
    }
    S.jobs = js;
    renderDock();
  } catch (e) { /* the stream retries */ }
}
// loadAccounts reads cairn account ls --json (through the server) at
// most every 3 s; a login being waited for ends when its account shows
// logged in.
let accountsBusy = false;
async function loadAccounts(force) {
  if (accountsBusy || (!force && Date.now() - S.accountsAt < 3000)) return;
  accountsBusy = true;
  try {
    S.accounts = await getJSON('/ui/accounts');
    for (const [k, w] of S.logins) {
      const a = S.accounts.accounts.find((x) => x.tool + '/' + x.name === k);
      if (a && a.logged_in) { S.logins.delete(k); toast('ok', '✓ ' + w.tool + ' account ' + w.name + ' is logged in'); }
    }
  } catch (e) {
    S.accounts = { error: e.message, accounts: [] };
  } finally {
    S.accountsAt = Date.now();
    accountsBusy = false;
  }
  if (S.route.view === 'accounts' || S.route.view === 'project') S.mainKey = '';
  render();
}
setInterval(() => { if (S.logins.size) loadAccounts(true); }, 3000);
async function loadHistory() {
  try { S.history = await getJSON('/ui/history'); render(); } catch (e) { S.history = { error: e.message }; render(); }
}
// connect follows the event stream. The browser retries a dropped
// stream by itself, but a non-200 answer (503 at the server's cap, 401
// after a token change) or the server's "closed" ends it for good: then
// it reconnects here, waiting 1, 2, 4 … 30 s, and the top strip says
// "reconnecting…" until a stream opens.
let backoff = 1000;
function setOffline(v) {
  if (S.offline === v) return;
  S.offline = v;
  renderTop();
}
function connect() {
  const es = new EventSource('/events?screen=home');
  const again = () => {
    es.close();
    setOffline(true);
    setTimeout(connect, backoff);
    backoff = Math.min(backoff * 2, 30000);
  };
  es.addEventListener('changed', () => refreshSoon());
  es.addEventListener('job', () => jobsSoon());
  es.addEventListener('closed', again);
  es.onerror = () => { if (es.readyState === EventSource.CLOSED) again(); else setOffline(true); };
  es.onopen = () => { backoff = 1000; setOffline(false); refreshSoon(0); jobsSoon(); };
}

// ---------- the actions (the terminal UI's keys) ----------
const HINT = {
  'ws.open': 'запускает проект и переключает tmux · start the project, switch tmux to it',
  'agents.resume': 'продолжает разговор в его окне · resume the conversation in its window',
  'agents.new': 'новый разговор в проекте · new conversation in the project',
  'note.open': 'открывает заметку DevLog · open the DevLog note',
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
};
// hintOf is the one-line hint of a command line ("cairn <verb> …"): its
// verbs, singular or plural noun (CLI v2 renames them), map to an action.
function hintOf(cmd) {
  let w = cmd.split(' ').slice(1);
  if (w[0] === '--socket') w = w.slice(2);
  w = w.map((x) => x.replace(/^--/, ''));
  const noun = { agent: 'agents', agents: 'agents', account: 'accounts', accounts: 'accounts', knowledge: 'note' }[w[0]];
  let id;
  if (w.includes('note') && w[0] === 'open') id = 'note.open';
  else if (w[0] === 'project' && w[1] === 'edit') id = 'ws.edit';
  else if (noun === 'agents' && w[1] === 'mark') id = w.includes('important') || w.includes('-important') ? 'agents.mark.important' : 'agents.mark.open';
  else if (noun) id = noun + '.' + ({ open: 'resume', rename: 'name', jump: 'resume' }[w[1]] || w[1]);
  else if (w[0] === 'sync') id = w.includes('plan') ? 'ws.plan' : w.length > 1 ? 'ws.apply' : 'ws.up';
  else id = { open: 'ws.open', plan: 'ws.plan', apply: 'ws.apply', up: 'ws.up', undo: 'history.undo', doctor: 'doctor' }[w[0]];
  return HINT[id] || '';
}
function convObject(cs) {
  const one = (c) => '"' + c.label + '" (' + c.tool + ' · ' + (c.project || 'unassigned') + ')';
  if (cs.length === 1) return one(cs[0]);
  const names = cs.slice(0, 3).map((c) => '"' + c.label + '"');
  if (cs.length > 3) names.push('+' + (cs.length - 3) + ' more');
  return cs.length + ' conversations: ' + names.join(', ');
}
// targets are the conversations an action acts on: the selection in the
// conversations view, else the current conversation.
function targets() {
  if (S.picked.size && (S.route.view === 'convs' || S.route.tab === 'conversations')) {
    return [...S.picked].map((id) => S.convs.get(id)).filter(Boolean);
  }
  const r = curRow();
  return r && r.kind === 'conv' ? [r.conv] : [];
}
function curProject() {
  if (S.route.view === 'project') return S.route.id;
  const r = curRow();
  if (!r) return '';
  if (r.kind === 'project') return r.id;
  return r.project || (r.conv && r.conv.project) || '';
}
// actionsFor are the actions of the current row (or selection) and the
// global ones, as the palette and the context menu list them.
function actionsFor() {
  const out = [];
  const add = (key, label, fn, cls, cli) => out.push({ key, label, fn, cls, cli });
  const r = curRow();
  const ts = targets();
  const pid = curProject();
  if (ts.length) {
    const live = ts.filter((c) => !c.archived), arch = ts.filter((c) => c.archived);
    if (ts.length === 1 && !ts[0].archived) add('Enter', 'resume · ' + convObject(ts), () => act('agents.resume', { conv: ts[0].id }, ts), '', 'cairn agent resume');
    if (ts.length === 1) add('r', 'rename · ' + convObject(ts), () => rename(ts[0]), '', 'cairn agent name');
    if (ts.length === 1 && ts[0].accounts) add('a', 'continue on account… · ' + convObject(ts), () => switchAccount(ts[0]), '', 'cairn agent switch');
    add('m', 'move to project · ' + convObject(ts), () => moveTo(ts), '', 'cairn agent move');
    const allImp = ts.every((c) => c.important), allOpen = ts.every((c) => c.open);
    add('*', (allImp ? 'unmark important · ' : 'mark important · ') + convObject(ts), () => act('agents.mark.important', { convs: ids(ts) }, ts), '', 'cairn agent mark');
    add('o', (allOpen ? 'mark done · ' : 'mark open · ') + convObject(ts), () => act('agents.mark.open', { convs: ids(ts) }, ts), '', 'cairn agent mark');
    if (live.length) add('d', 'archive · ' + convObject(live), () => act('agents.archive', { convs: ids(live) }, live), 'danger', 'cairn agent archive');
    if (arch.length) add('u', 'unarchive · ' + convObject(arch), () => act('agents.unarchive', { convs: ids(arch) }, arch), '', 'cairn agent unarchive');
  }
  if (pid) {
    if (r && r.kind === 'project' || S.route.view === 'project') add('Enter', 'open project · ' + pid, () => act('ws.open', { project: pid }), '', 'cairn open ' + pid);
    for (const [k, tool] of newTools()) add('n ' + k, 'new ' + tool + ' conversation · ' + pid, () => act('agents.new', { project: pid, tool }), '', 'cairn agent new ' + tool);
    add('N', 'open note · ' + pid, () => act('note.open', { project: pid }), '', 'cairn open ' + pid + ' --note');
    add('e', 'edit project config · ' + pid, () => act('ws.edit', { project: pid }), '', 'cairn project edit ' + pid);
    add('', 'plan · ' + pid, () => act('ws.plan', { project: pid }), '', 'cairn sync ' + pid + ' --plan');
    add('', 'apply · ' + pid, () => act('ws.apply', { project: pid }), 'danger', 'cairn sync ' + pid);
    add('', 'clean empty conversations · ' + pid, () => act('agents.clean', { project: pid }), 'danger', 'cairn agent clean --project=' + pid);
  }
  add('', 'clean empty conversations · everywhere', () => act('agents.clean', {}), 'danger', 'cairn agent clean');
  add('', 'sync every project (start what is missing)', () => act('ws.up', {}), 'danger', 'cairn sync');
  add('', 'undo the last change', undoLast, 'danger', 'cairn undo');
  add('g d', 'doctor', () => act('doctor', {}), '', 'cairn doctor');
  add('g w', 'go: home', () => go('#/'));
  add('g a', 'go: conversations', () => go('#/conversations/all'));
  add('g h', 'go: history', () => go('#/history'));
  add('g u', 'go: accounts', () => go('#/accounts'));
  add('', 'add account', addAccount, '', 'cairn account add');
  if (pid) add('', 'default account · ' + pid, () => defaultAccount(pid), '', 'cairn account default');
  add('L', 'toggle the command dock', toggleDock);
  add('?', 'help', help);
  return out;
}
const ids = (cs) => cs.map((c) => c.id).join(',');
function newTools() {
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
let chain = Promise.resolve();
function act(id, params, items, opt) {
  if (READONLY) { toast('warn', 'read-only: this server refuses actions'); return Promise.resolve(null); }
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
async function runAct(pend, id, params, items, opt) {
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
function pendEnd(pend, state, msg) {
  pend.state = state;
  pend.msg = msg;
  pend.ended = Date.now();
  if (state === 'failed') toast('crit', msg, pend.command);
  renderDock();
  setTimeout(() => { S.pend = S.pend.filter((p) => p !== pend); renderDock(); }, state === 'failed' ? 30000 : 4000);
}
// afterJob runs fn(job) when job id ends (as loadJobs sees it end).
function afterJob(id, fn) {
  if (!S.after.has(id)) S.after.set(id, []);
  S.after.get(id).push(fn);
}
function jobDone(j) {
  const tone = j.code === 0 ? 'ok' : j.tone === 'warn' ? 'warn' : 'crit';
  if (j.code !== 0 || !S.dockOpen) toast(tone, (j.code === 0 ? '✓ ' : '✗ ') + j.word + ' · ' + dur(j.started, j.ended), j.command);
  const then = S.after.get(j.id) || [];
  S.after.delete(j.id);
  for (const fn of then) fn(j);
  if (/^cairn (--socket \S+ )?accounts? /.test(j.command)) loadAccounts(true);
  refreshSoon(0);
}
// whenDone runs fn(job) once job id ended (at once when it has).
function whenDone(job, fn) {
  if (!job) return;
  if (job.done) fn(job); else afterJob(job.id, fn);
}
// optimistic shows the expected result of a conversation action until
// the state after its job arrives; it returns the ids it changed.
function optimistic(id, items) {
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
const convOf = (id) => S.optimistic.get(id) || S.convs.get(id);
async function undoLast() {
  try {
    const hj = await getJSON('/ui/history');
    const ev = (hj.events || []).find((e) => e.latest) || (hj.events || []).find((e) => !e.undone);
    if (!ev) { toast('warn', 'nothing to undo'); return; }
    act('history.undo', { event: ev.id });
  } catch (e) { toast('crit', e.message); }
}
function rename(c) {
  ask('Rename ' + convObject([c]), c.label, 'name', (v) => v && act('agents.name', { conv: c.id, name: v }, [c]));
}
function moveTo(cs) {
  const ps = (S.data.projects || []).map((p) => p.id);
  pick('Move ' + convObject(cs) + ' to', ps.map((p) => ({ label: p, value: p })).concat([{ label: 'none (no project)', value: 'none' }]),
    (v) => act('agents.move', { convs: ids(cs), project: v }, cs));
}

// The accounts: the defaults of project, adding one (then its login in a
// tmux window, watched until it shows logged in), the default of a
// project, continuing a conversation on another account.
function projectAccounts(pid) { return ((S.accounts && S.accounts.accounts) || []).filter((a) => !a.default && a.projects.includes(pid)); }
function accountTools() { return [...new Set(((S.accounts && S.accounts.accounts) || []).map((a) => a.tool))]; }
async function login(tool, name) {
  const job = await act('accounts.login', { tool, account: name });
  whenDone(job, (j) => {
    if (j.code !== 0) return;
    S.logins.set(tool + '/' + name, { tool, name });
    toast('info', 'complete the login in tmux window "login ' + name + '"', 'cairn account login ' + tool + ' ' + name);
    loadAccounts(true);
  });
}
function addAccount() {
  const tools = accountTools().length ? accountTools() : ['claude', 'codex'];
  form('Add account', [{ name: 'tool', label: 'Tool', choices: tools }, { name: 'account', label: 'Name', placeholder: 'work', pattern: '^[a-z0-9][a-z0-9_-]*$' }], async (v) => {
    const job = await act('accounts.add', v);
    whenDone(job, (j) => { if (j.code === 0) login(v.tool, v.account); });
  });
}
function defaultAccount(pid) {
  const as = (S.accounts && S.accounts.accounts) || [];
  pick('Default account of ' + pid, as.map((a) => ({ label: a.tool + ' · ' + a.name + (a.projects.includes(pid) ? '  (now)' : ''), right: a.logged_in ? '' : 'not logged in', value: a })),
    (a) => act('accounts.default', { tool: a.tool, account: a.name, project: pid }));
}
function switchAccount(c) {
  const as = ((S.accounts && S.accounts.accounts) || []).filter((a) => a.tool === c.tool && a.name !== (c.account || 'main'));
  if (!as.length) { toast('warn', 'no other ' + c.tool + ' account: add one in Accounts'); loadAccounts(true); return; }
  pick('Continue ' + convObject([c]) + ' on', as.map((a) => ({ label: a.name, right: a.logged_in ? '' : 'not logged in', value: a })),
    (a) => act('agents.switch', { conv: c.id, account: a.name }, [c]));
}
// form asks for fields (a choice or a text with a pattern), then done(values).
function form(title, fields, done) {
  const inputs = fields.map((f) => f.choices ? h('select', { 'aria-label': f.label }, f.choices.map((c) => h('option', { value: c }, c)))
    : h('input', { 'aria-label': f.label, placeholder: f.placeholder || '', spellcheck: 'false' }));
  const err = h('p', { class: 'crit' });
  const ok = () => {
    const v = {};
    for (let i = 0; i < fields.length; i++) {
      v[fields[i].name] = inputs[i].value.trim();
      if (!v[fields[i].name] || (fields[i].pattern && !new RegExp(fields[i].pattern).test(v[fields[i].name]))) {
        err.textContent = fields[i].label + ': lowercase letters, digits, - and _';
        inputs[i].focus();
        return;
      }
    }
    closeOverlay(v);
  };
  const m = h('div', { class: 'modal', role: 'dialog' }, h('header', {}, title), h('div', { class: 'mb form' }, fields.map((f, i) => h('label', {}, h('span', {}, f.label), inputs[i])), err),
    h('footer', {}, h('button', { class: 'btn', onclick: () => closeOverlay() }, 'Cancel', h('span', { class: 'kbd' }, 'Esc')), h('button', { class: 'btn primary', onclick: ok }, 'OK', h('span', { class: 'kbd' }, 'Enter'))));
  m.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); e.stopPropagation(); ok(); } });
  overlay(m, (v) => v && done(v));
  (inputs.find((i) => i.tagName === 'INPUT') || inputs[0]).focus();
}
// summary is the project overview's cards: the DevLog note, git, windows.
function summary(p) {
  if (!p) return null;
  const note = p.note ? h('div', { class: 'card' }, h('h3', {}, 'Сейчас · ' + p.note.name), p.note.now.length ? p.note.now.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—'),
    h('h3', {}, 'Следующий шаг'), p.note.next.length ? p.note.next.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—'))
    : h('div', { class: 'card' }, h('h3', {}, 'DevLog note'), h('p', { class: 'muted' }, 'none: note = "~/DevLog/…md" in the project file'));
  const git = h('div', { class: 'card' }, h('h3', {}, 'git'), p.git ? [h('p', { class: 'mono' }, p.git.branch + (p.git.changed ? ' · ' + p.git.changed + ' changed' : ' · clean')),
    p.git.lines.length ? h('pre', { class: 'pre small' }, p.git.lines.slice(0, 5).join('\n')) : null] : h('p', { class: 'muted' }, 'not a repository'));
  const wins = h('div', { class: 'card' }, h('h3', {}, 'windows ' + p.live + '/' + p.total), p.windows.length ? p.windows.slice(0, 6).map((w) => h('p', { class: 'mono' }, h('span', { class: 'dot inline ' + (w.live ? 'ok' : '') }), ' ' + w.key))
    : h('p', { class: 'muted' }, 'none'));
  return h('div', { class: 'summary' }, note, git, wins);
}

// ---------- routes and rows ----------
function parseRoute() {
  const [path, query] = (location.hash.slice(1) || '/').split('?');
  const parts = path.split('/').filter(Boolean).map(decodeURIComponent);
  const qs = new URLSearchParams(query || '');
  let r = { view: 'home' };
  if (parts[0] === 'conversations') r = { view: 'convs', tab: parts[1] || 'all' };
  else if (parts[0] === 'project' && parts[1]) r = { view: 'project', id: parts[1], tab: parts[2] || 'overview' };
  else if (parts[0] === 'history') r = { view: 'history' };
  else if (parts[0] === 'accounts') r = { view: 'accounts' };
  r.qs = qs;
  return r;
}
const go = (hash) => { if (location.hash !== hash) location.hash = hash; else onRoute(); };
function viewKey() { return S.route.view + ':' + (S.route.id || '') + ':' + (S.route.tab || ''); }
function words() { return S.filter.toLowerCase().split(/\s+/).filter(Boolean); }
function fuzzy(w, s) {
  s = (s || '').toLowerCase();
  if (s.includes(w)) return true;
  let i = 0;
  for (const ch of s) if (ch === w[i] && ++i === w.length) return true;
  return false;
}
// matches: every word matches inside one of the fields.
const matches = (fields, ws) => ws.every((w) => fields.some((f) => fuzzy(w, f)));
const convFields = (c) => [c.label, c.title, c.tool, c.project, c.state];

function homeRows() {
  const d = S.data;
  const ws = words();
  const rows = [];
  const convRows = (pid, idsIn, only) => {
    for (const id of idsIn) {
      const c = convOf(id);
      if (!c || c.archived || (only && !only.has(id))) continue;
      rows.push({ key: 'c:' + id, kind: 'conv', id, conv: c, project: pid, child: true });
    }
  };
  for (const p of d.projects) {
    const own = matches([p.id, p.root, p.note && p.note.name, p.git && p.git.branch], ws);
    let only = null;
    if (!own) {
      only = new Set(p.convs.filter((id) => { const c = convOf(id); return c && matches(convFields(c), ws); }));
      if (!only.size) continue;
    }
    rows.push({ key: 'p:' + p.id, kind: 'project', id: p.id, p });
    if (only || S.open.has('p:' + p.id)) {
      if (!only) for (const w of p.windows) rows.push({ key: 'w:' + p.id + '/' + w.key, kind: 'window', id: w.key, w, project: p.id, child: true });
      convRows(p.id, p.convs, only);
    }
  }
  const un = d.unassigned.filter((id) => { const c = convOf(id); return c && !c.archived && (!ws.length || matches(convFields(c), ws)); });
  if (un.length) {
    rows.push({ key: 'g:unassigned', kind: 'group', id: 'unassigned', n: un.length });
    if (ws.length || S.open.has('g:unassigned')) convRows('', un, null);
  }
  return rows;
}
const TABS = [['all', 'all'], ['project', 'this project'], ['unassigned', 'unassigned'], ['open', 'open'], ['important', 'important'], ['archived', 'archived']];
function keepTab(tab, c, pid) {
  if (tab === 'archived') return c.archived;
  if (c.archived) return false;
  if (tab === 'project') return c.project === pid;
  if (tab === 'unassigned') return !c.project;
  if (tab === 'open') return c.open;
  if (tab === 'important') return c.important;
  return true;
}
const STATE_RANK = { waiting: 0, working: 1, starting: 1, queued: 1 };
const SORTS = {
  label: (a, b) => a.label.localeCompare(b.label), tool: (a, b) => a.tool.localeCompare(b.tool),
  project: (a, b) => (a.project || '~').localeCompare(b.project || '~'),
  state: (a, b) => (STATE_RANK[a.state] ?? 5) - (STATE_RANK[b.state] ?? 5) || a.state.localeCompare(b.state),
  age: (a, b) => b.at - a.at,
};
function convRows(tab, pid) {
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
function tabCount(tab, pid) { return S.data.convs.reduce((n, c) => n + (keepTab(tab, convOf(c.id), pid) ? 1 : 0), 0); }
function accountRows() {
  const ws = words();
  return ((S.accounts && S.accounts.accounts) || []).filter((a) => matches([a.tool, a.name, a.projects.join(' ')], ws))
    .map((a) => ({ key: 'a:' + a.tool + '/' + a.name, kind: 'account', id: a.tool + '/' + a.name, a }));
}
function rowsNow() {
  if (!S.data) return [];
  const r = S.route;
  if (r.view === 'home') return homeRows();
  if (r.view === 'accounts') return accountRows();
  if (r.view === 'convs') return convRows(r.tab, lastProject());
  if (r.view === 'project') {
    if (r.tab === 'conversations' || r.tab === 'overview') return convRows('project', r.id);
    if (r.tab === 'windows') {
      const p = projectOf(r.id);
      return p ? p.windows.map((w) => ({ key: 'w:' + p.id + '/' + w.key, kind: 'window', id: w.key, w, project: p.id })) : [];
    }
  }
  return [];
}
const projectOf = (id) => S.data && S.data.projects.find((p) => p.id === id);
function lastProject() { return S.lastProject || (S.data && S.data.projects[0] && S.data.projects[0].id) || ''; }
let ROWS = [];
// curRow is the cursor's row; when that row left the view (archived in
// "all"), the row now at its place, like the terminal UI.
function curRow() {
  const vk = viewKey();
  const i = ROWS.findIndex((r) => r.key === S.cur[vk]);
  if (i >= 0) { S.curIdx[vk] = i; return ROWS[i]; }
  if (S.cur[vk] !== undefined && ROWS.length) {
    const r = ROWS[Math.min(S.curIdx[vk] || 0, ROWS.length - 1)];
    S.cur[vk] = r.key;
    return r;
  }
  return ROWS[0];
}
function setCur(key, scroll) {
  S.cur[viewKey()] = key;
  const ci = ROWS.findIndex((x) => x.key === key);
  if (ci >= 0) S.curIdx[viewKey()] = ci;
  const r = ROWS.find((x) => x.key === key);
  if (r && (r.project || r.kind === 'project')) S.lastProject = r.kind === 'project' ? r.id : r.project || S.lastProject;
  markCur(scroll);
  renderPreview();
}
function move(n) {
  if (!ROWS.length) return;
  const i = Math.max(0, ROWS.findIndex((r) => r === curRow()));
  const j = Math.min(ROWS.length - 1, Math.max(0, i + n));
  setCur(ROWS[j].key, true);
}

// ---------- rendering ----------
const app = document.getElementById('app');
let TOP, RAIL, MAIN, DOCK, TOASTS, FILTER;
function shell() {
  FILTER = h('input', { type: 'search', placeholder: 'Filter', 'aria-label': 'filter', spellcheck: 'false',
    oninput: () => { S.filter = FILTER.value; renderMain(); }, onkeydown: filterKey });
  TOP = h('header', { class: 'top' });
  RAIL = h('nav', { class: 'rail', 'aria-label': 'projects' });
  MAIN = h('main', { class: 'main' });
  DOCK = h('section', { class: 'dock', 'aria-label': 'commands' });
  TOASTS = h('div', { class: 'toasts', 'aria-live': 'polite' });
  replace(app, TOP, RAIL, MAIN, DOCK);
  document.body.append(TOASTS);
  replace(TOP, h('a', { class: 'brand', href: '#/' }, icon('mark'), 'cairn'), h('div', { class: 'strip' }), h('div', { class: 'grow' }),
    h('label', { class: 'search' }, icon('search'), FILTER), h('span', { class: 'kbd', title: 'filter' }, '/'),
    h('button', { class: 'iconbtn', title: 'command palette (: or Ctrl-P)', onclick: palette }, icon('cmd')),
    h('button', { class: 'iconbtn', title: 'help (?)', onclick: help }, icon('help')), h('span', { class: 'clock' }));
  setDockHeight();
}
function render() {
  renderTop();
  renderRail();
  renderMain();
  renderDock();
}
function renderTop() {
  const strip = TOP.querySelector('.strip');
  const d = S.data;
  if (!d) { replace(strip, h('span', { class: 'part muted' }, S.offline ? 'reconnecting…' : 'loading…')); return; }
  const parts = d.now.length ? d.now.map((p) => h('span', { class: 'part ' + p.tone }, p.text)) : [h('span', { class: 'part ok' }, 'all quiet')];
  if (READONLY) parts.unshift(h('span', { class: 'part warn' }, 'read-only'));
  if (S.offline) parts.unshift(h('span', { class: 'part warn', title: 'the live updates stopped; the page reconnects by itself' }, h('span', { class: 'spin' }), 'reconnecting…'));
  replace(strip, parts);
}
function railItem(hash, iconName, name, right, on) {
  return h('a', { class: 'ritem' + (on ? ' on' : ''), href: hash }, iconName ? icon(iconName) : null, h('span', { class: 'name' }, name), right);
}
function railSig() {
  return JSON.stringify([viewKey(), S.data && S.data.projects.map((p) => [p.id, p.state.tone, p.convs.length]), S.data && S.data.convs.length,
    S.accounts && S.accounts.accounts.map((a) => a.name + a.logged_in)]);
}
let lastRail = '';
function renderRail() {
  const d = S.data;
  const sig = railSig() + (d ? d.convs.map((c) => c.state[0]).join('') : '');
  if (sig === lastRail) return;
  lastRail = sig;
  const r = S.route;
  if (!d) { replace(RAIL, h('h4', {}, 'cairn')); return; }
  const live = d.convs.filter((c) => !c.archived);
  const waiting = live.filter((c) => c.state === 'waiting').length;
  const items = [
    railItem('#/', 'home', 'Home', h('span', { class: 'count' }, d.projects.length), r.view === 'home'),
    railItem('#/conversations/all', 'chat', 'Conversations', h('span', { class: 'count' + (waiting ? ' warn' : '') }, waiting ? '● ' + waiting : live.length), r.view === 'convs'),
    d.projects.length ? h('h4', {}, 'Projects') : null,
  ].filter(Boolean);
  for (const p of d.projects) {
    const cs = p.convs.map(convOf).filter(Boolean);
    const nw = cs.filter((c) => !c.archived && c.state === 'waiting').length, nk = cs.filter((c) => !c.archived && c.state === 'working').length;
    const badge = h('span', { class: 'glyphs' }, nw ? h('span', { class: 'warn', title: nw + ' waiting' }, '● ' + nw) : null,
      nk ? h('span', { class: 'info', title: nk + ' working' }, h('span', { class: 'spin sm' }), ' ' + nk) : null);
    items.push(railItem('#/project/' + encodeURIComponent(p.id), null, p.id, badge, r.view === 'project' && r.id === p.id));
    items[items.length - 1].prepend(h('span', { class: 'dot ' + p.state.tone, title: p.state.text }));
  }
  const accts = (S.accounts && S.accounts.accounts) || [];
  const out = accts.filter((a) => !a.logged_in).length;
  items.push(h('h4', {}, 'System'), railItem('#/accounts', 'user', 'Accounts', h('span', { class: 'count' + (out ? ' warn' : '') }, accts.length ? (out ? out + ' out' : accts.length) : ''), r.view === 'accounts'),
    railItem('#/history', 'history', 'History', null, r.view === 'history'),
    h('a', { class: 'ritem', href: '#', onclick: (e) => { e.preventDefault(); act('doctor', {}); } }, icon('pulse'), h('span', { class: 'name' }, 'Doctor')),
    h('a', { class: 'ritem', href: '/workspaces' }, icon('list'), h('span', { class: 'name' }, 'Classic pages')));
  replace(RAIL, items);
}

function headOf() {
  const r = S.route;
  const d = S.data;
  if (r.view === 'project') {
    const p = projectOf(r.id);
    if (!p) return h('div', { class: 'head' }, h('div', {}, h('div', { class: 'title' }, 'No project ' + r.id)));
    const facts = [h('span', {}, 'state ', h('b', { class: p.state.tone }, p.state.text)), h('span', {}, 'windows ', h('b', {}, p.live + '/' + p.total)),
      h('span', {}, 'conversations ', h('b', {}, p.convs.length))];
    if (p.git) facts.push(h('span', {}, 'git ', h('b', {}, p.git.branch + (p.git.changed ? '*' : ''))));
    if (p.changes) facts.push(h('span', {}, 'plan ', h('b', { class: 'warn' }, p.changes + ' changes')));
    for (const a of projectAccounts(p.id)) facts.push(h('span', {}, a.tool + ' account ', h('b', {}, a.name)));
    const btns = [btn('Open', 'play', 'Enter', () => act('ws.open', { project: p.id }), 'primary')];
    for (const [k, tool] of newTools()) btns.push(btn(tool, 'plus', 'n ' + k, () => act('agents.new', { project: p.id, tool })));
    if (p.note) btns.push(btn('Note', 'note', 'N', () => act('note.open', { project: p.id })));
    btns.push(btn('Plan', 'list', '', () => act('ws.plan', { project: p.id })));
    if (S.accounts && S.accounts.accounts.length) btns.push(btn('Account', 'user', '', () => defaultAccount(p.id)));
    const ap = btn(p.changes ? 'Apply ' + p.changes : 'Apply', 'term', '', () => act('ws.apply', { project: p.id }), 'danger');
    if (!p.changes) ap.disabled = true;
    btns.push(ap);
    return h('div', { class: 'head' }, h('div', {}, h('div', { class: 'crumbs' }, h('a', { href: '#/' }, 'Home'), ' / ', p.id),
      h('div', { class: 'title' }, h('span', { class: 'dot ' + p.state.tone }), p.id), h('div', { class: 'facts' }, facts)), h('div', { class: 'actions' }, btns));
  }
  if (r.view === 'convs') {
    const live = d.convs.filter((c) => !c.archived).length;
    return h('div', { class: 'head' }, h('div', {}, h('div', { class: 'crumbs' }, h('a', { href: '#/' }, 'Home'), ' / conversations'),
      h('div', { class: 'title' }, 'Conversations'), h('div', { class: 'facts' }, h('span', {}, h('b', {}, live), ' live'),
        h('span', {}, h('b', {}, d.convs.length - live), ' archived'))),
      h('div', { class: 'actions' }, btn('Clean empty', 'archive', '', () => act('agents.clean', {}), 'danger')));
  }
  if (r.view === 'accounts') {
    const as = (S.accounts && S.accounts.accounts) || [];
    const tools = [...new Set(as.map((a) => a.tool))];
    return h('div', { class: 'head' }, h('div', {}, h('div', { class: 'crumbs' }, h('a', { href: '#/' }, 'Home'), ' / accounts'),
      h('div', { class: 'title' }, 'Accounts'), h('div', { class: 'facts' }, h('span', {}, h('b', {}, as.length), ' accounts'), h('span', {}, h('b', {}, tools.length), ' tools'),
        h('span', {}, h('b', {}, as.filter((a) => a.logged_in).length), ' logged in'), S.accounts && S.accounts.command ? h('span', { class: 'mono' }, '$ ' + S.accounts.command) : null)),
    h('div', { class: 'actions' }, btn('Add account', 'plus', '', addAccount, 'primary')));
  }
  if (r.view === 'history') {
    return h('div', { class: 'head' }, h('div', {}, h('div', { class: 'crumbs' }, h('a', { href: '#/' }, 'Home'), ' / history'),
      h('div', { class: 'title' }, 'History'), h('div', { class: 'facts' }, 'every change cairn recorded; undo takes one back')),
    h('div', { class: 'actions' }, btn('Undo last', 'history', '', undoLast, 'danger')));
  }
  const busy = d.convs.filter((c) => c.state === 'working').length;
  return h('div', { class: 'head' }, h('div', {}, h('div', { class: 'title' }, 'Home'),
    h('div', { class: 'facts' }, h('span', {}, h('b', {}, d.projects.length), ' projects'), h('span', {}, h('b', {}, d.convs.filter((c) => !c.archived).length), ' conversations'),
      busy ? h('span', {}, h('b', { class: 'info' }, busy), ' working') : null)),
  h('div', { class: 'actions' }, btn('Sync', 'play', '', () => act('ws.up', {}), 'danger'), btn('Doctor', 'pulse', 'g d', () => act('doctor', {}))));
}
function btn(label, ic, key, fn, cls) {
  const b = h('button', { class: 'btn ' + (cls || ''), onclick: fn, title: HINT[label] || '' }, ic ? icon(ic) : null, label, key ? h('span', { class: 'kbd' }, key) : null);
  if (READONLY) b.disabled = true;
  return b;
}
function tabsOf() {
  const r = S.route;
  if (r.view === 'convs') {
    const pid = lastProject();
    return h('div', { class: 'tabs', role: 'tablist' }, TABS.map(([t, label]) => h('button', { class: 'tab' + (r.tab === t ? ' on' : ''), role: 'tab',
      onclick: () => go('#/conversations/' + t) }, t === 'project' ? 'project ' + pid : label, h('span', { class: 'count' }, tabCount(t, pid)))));
  }
  if (r.view === 'project') {
    const p = projectOf(r.id);
    const tabs = [['overview', 'Overview'], ['conversations', 'Conversations', p && p.convs.length], ['windows', 'Windows', p && p.total], ['git', 'Git'], ['note', 'Note'], ['history', 'History']];
    return h('div', { class: 'tabs', role: 'tablist' }, tabs.map(([t, label, n]) => h('button', { class: 'tab' + (r.tab === t ? ' on' : ''), role: 'tab',
      onclick: () => go('#/project/' + encodeURIComponent(r.id) + '/' + t) }, label, n !== undefined ? h('span', { class: 'count' }, n) : null)));
  }
  return null;
}

// the table of the view: columns, then rows patched by key.
function columns() {
  const v = S.route.view;
  if (v === 'home') return homeCols().cols;
  if (S.route.tab === 'windows') return [['', 'g'], ['Window', 'name'], ['State', 'state', '120px']];
  if (v === 'accounts') return [['', 'g'], ['Account', 'name', '200px'], ['Tool', 'tool', '96px'], ['Logged in', 'state', '104px'], ['Running', 'num', '80px'], ['Default for', 'projects']];
  if (v === 'project') return [['', 'g'], ['', 'g'], ['Conversation', 'label'], ['Tool', 'tool', '88px'], ['State', 'state', '96px'], ['Age', 'age', '64px']];
  return [['', 'g'], ['', 'g'], ['Conversation', 'label'], ['Tool', 'tool', '88px'], ['Project', 'project', '130px'], ['State', 'state', '96px'], ['Age', 'age', '64px']];
}
// homeCols are the home's columns: Conversations takes the rest (at least
// half the table); git, note and plan only when a project has one; up to
// three conversations per row when the table is wide.
function homeCols() {
  const ps = (S.data && S.data.projects) || [];
  const f = { git: ps.some((p) => p.git), note: ps.some((p) => p.note), plan: ps.some((p) => p.changes) };
  const cols = [['', 'g'], ['Project', 'name', '152px'], ['Win', 'num', '48px'], ['Conversations', 'convs']];
  if (f.git) cols.push(['Git', 'git', '104px']);
  if (f.note) cols.push(['Note', 'note', '140px']);
  if (f.plan) cols.push(['Plan', 'num', '44px']);
  const w = LIST && LIST.clientWidth ? LIST.clientWidth : innerWidth * 0.55;
  return { cols, f, chips: w > 1000 ? 3 : 2, sig: JSON.stringify([f, w > 1000]) };
}
function rowCells(r) {
  const c = r.conv;
  if (r.kind === 'project') {
    const p = r.p;
    const chev = h('span', { class: 'chev' + (S.open.has(r.key) ? ' open' : '') }, '▸');
    const hc = homeCols();
    const cs = p.convs.map(convOf).filter((x) => x && !x.archived).slice(0, hc.chips);
    const cells = [h('td', { class: 'g' }, h('span', { class: 'dot ' + p.state.tone, title: p.state.text })),
      h('td', { class: 'strong' }, chev, ' ', p.id),
      h('td', { class: 'num' }, p.live + '/' + p.total),
      h('td', {}, cs.length ? h('div', { class: 'cvs' }, cs.map((x) => h('span', { class: 'cv', title: (x.title || x.label) + ' · ' + x.tool + ' · ' + x.state }, glyph(x), h('span', { class: 'lab' }, x.label), h('span', { class: 'age' }, age(x.at))))) : '')];
    if (hc.f.git) cells.push(h('td', { class: 'mono' }, p.git ? [p.git.branch, p.git.changed ? h('span', { class: 'warn' }, '*') : ''] : ''));
    if (hc.f.note) cells.push(h('td', {}, p.note ? h('span', { class: 'info', title: p.note.path }, '↗ ' + p.note.name) : ''));
    if (hc.f.plan) cells.push(h('td', { class: 'num' }, p.changes ? h('span', { class: 'warn' }, p.changes) : ''));
    return cells;
  }
  if (r.kind === 'group') {
    return [h('td', { class: 'g muted' }, ''), h('td', { class: 'muted', colspan: homeCols().cols.length - 1 }, h('span', { class: 'chev' + (S.open.has(r.key) ? ' open' : '') }, '▸'), ' unassigned (' + r.n + ')')];
  }
  if (r.kind === 'account') {
    const a = r.a;
    // projects lists every project launching on it (the default's too).
    const where = a.default ? ['default' + (a.projects.length ? ' · ' + a.projects.length + ' projects' : '')] : a.projects;
    return [h('td', { class: 'g' }, h('span', { class: 'dot ' + (a.logged_in ? 'ok' : 'warn') })), h('td', { class: 'strong' }, a.name),
      h('td', { class: 'muted' }, a.tool), h('td', { class: a.logged_in ? 'ok' : 'warn' }, a.logged_in ? 'yes' : S.logins.has(r.id) ? 'waiting for login…' : 'no'),
      h('td', { class: 'num' }, a.running || ''), h('td', {}, where.length ? where.join(', ') : h('span', { class: 'faint' }, '—'))];
  }
  if (r.kind === 'window') {
    const cells = [h('td', { class: 'g' }, h('span', { class: 'dot ' + (r.w.live ? 'ok' : '') })), h('td', { class: 'mono' }, '▢ ' + r.w.key)];
    if (S.route.view === 'home') cells.push(h('td', { colspan: homeCols().cols.length - 2, class: r.w.live ? 'ok' : 'muted' }, r.w.live ? 'live' : 'not running'));
    else cells.push(h('td', { class: r.w.live ? 'ok' : 'muted' }, r.w.live ? 'live' : 'not running'));
    return cells;
  }
  if (S.route.view === 'home') {
    return [h('td', { class: 'g' }, glyph(c)), h('td', { title: c.title || c.label }, labelCell(c)), h('td', { class: 'num' }, c.tool),
      h('td', { colspan: homeCols().cols.length - 3 }, h('div', { class: 'sub' }, h('span', { class: 'muted lab' }, c.title && c.title !== c.label ? c.title : ''),
        h('span', { class: c.tone }, c.state), h('span', { class: 'age' }, age(c.at))))];
  }
  return [h('td', { class: 'g' }, h('span', { class: 'check', role: 'checkbox', 'aria-checked': String(S.picked.has(c.id)), onclick: (e) => { e.stopPropagation(); togglePick(c.id); } })),
    h('td', { class: 'g' }, glyph(c)), h('td', { class: 'strong', title: c.title || '' }, labelCell(c)), h('td', { class: 'muted' }, c.tool),
    S.route.view === 'project' ? null : h('td', {}, c.project || h('span', { class: 'faint' }, '—')), h('td', { class: c.tone }, c.state), h('td', { class: 'age' }, age(c.at))].filter(Boolean);
}
function glyph(c) { return c.state === 'working' ? h('span', { class: 'spin', title: 'working' }) : h('span', { class: c.tone, title: c.state }, c.glyph || '·'); }
function acct(c) { return c.account && c.account !== 'main' ? h('span', { class: 'acct', title: 'account' }, c.account) : null; }
// labelCell is a conversation's label (cut with an ellipsis) then its
// marks and account chip, which stay whole.
function labelCell(c, noMarks) { return h('div', { class: 'lc' }, h('span', { class: 'lab' }, c.label), noMarks ? null : marks(c), acct(c)); }
// pathText is a path that wraps only after a "/" (a <wbr> after each).
function pathText(p) {
  const out = [];
  String(p || '').split('/').forEach((seg, i, all) => { out.push(seg + (i < all.length - 1 ? '/' : '')); if (i < all.length - 1) out.push(h('wbr')); });
  return h('span', { class: 'mono path', title: p }, out);
}
function marks(c) { const m = (c.important ? ' ◆' : '') + (c.open ? ' ◇' : ''); return m ? h('span', { class: 'marks' }, m) : null; }
function sigOf(r) {
  const c = r.conv;
  if (r.kind === 'account') return JSON.stringify([r.a, S.logins.has(r.id)]);
  if (c) return [r.kind, c.label, c.title, c.tool, c.project, c.state, age(c.at), c.open, c.important, c.archived, c.account, S.picked.has(c.id), S.route.view, S.colSig].join('|');
  if (r.kind === 'project') {
    const p = r.p;
    return JSON.stringify([p, S.open.has(r.key), S.colSig, p.convs.slice(0, 4).map((id) => { const x = convOf(id); return x && [x.state, x.label, age(x.at), x.archived]; })]);
  }
  return JSON.stringify([r.kind, r.w, r.n, S.open.has(r.key), S.route.view, S.colSig]);
}
let TBODY = null, ROWMAP = new Map(), LIST = null, PREVIEW = null;
function renderMain() {
  if (!S.data) { skeleton(); return; }
  const key = viewKey();
  if (S.route.view === 'home') {
    const sig = homeCols().sig;
    if (sig !== S.colSig) { S.colSig = sig; S.mainKey = ''; }
  }
  if (key !== S.mainKey) buildMain(key);
  const r = S.route;
  if (r.view === 'home') renderNeeds();
  if (r.view === 'history' || (r.view === 'project' && ['git', 'note', 'history'].includes(r.tab))) { renderPanel(); ROWS = []; renderPreview(); return; }
  ROWS = rowsNow();
  patchRows();
  renderBulk();
  renderPreview();
}
function buildMain(key) {
  S.mainKey = key;
  ROWMAP = new Map();
  const r = S.route;
  const wantPreview = r.view === 'home' || r.view === 'convs' || r.view === 'accounts' || (r.view === 'project' && (r.tab === 'overview' || r.tab === 'conversations'));
  LIST = h('div', { class: 'listwrap', tabindex: '-1' });
  PREVIEW = h('aside', { class: 'preview pv', 'aria-label': 'preview' });
  const body = h('div', { class: 'body' + (S.preview && wantPreview ? '' : ' nopreview') }, LIST, wantPreview ? PREVIEW : null);
  const probs = S.data.problems.length ? h('div', { class: 'problems' }, S.data.problems.map((p) => h('div', {}, p.msg, p.fix ? h('span', { class: 'muted mono' }, '  fix: ' + p.fix) : null))) : null;
  replace(MAIN, headOf(), r.view === 'home' ? h('div', { class: 'needslot' }) : null, tabsOf(), probs, r.view === 'project' && r.tab === 'overview' ? summary(projectOf(r.id)) : null, h('div', { class: 'bulkslot' }), body);
  if (r.view === 'history' || (r.view === 'project' && ['git', 'note', 'history'].includes(r.tab))) return;
  const cols = columns();
  const sortable = r.view !== 'home' && r.tab !== 'windows';
  const thead = h('thead', {}, h('tr', {}, cols.map(([label, cls, w]) => {
    const th = h('th', { class: cls + (sortable && S.sort.key === cls ? ' sorted' + (S.sort.asc ? ' asc' : '') : '') }, label);
    if (w) th.style.width = w;
    if (cls === 'g') th.style.width = '28px';
    if (sortable && SORTS[cls]) th.addEventListener('click', () => { S.sort = { key: cls, asc: S.sort.key === cls ? !S.sort.asc : false }; S.mainKey = ''; renderMain(); });
    return th;
  })));
  TBODY = h('tbody', {});
  LIST.append(h('table', {}, thead, TBODY));
}
function patchRows() {
  const keep = new Set();
  let prev = null;
  const body = MAIN.querySelector('.body');
  if (body) body.classList.toggle('none', !ROWS.length && !S.filter);
  if (!ROWS.length) {
    replace(TBODY, h('tr', {}, h('td', { colspan: 7, class: 'empty' }, emptyText())));
    ROWMAP.clear();
    return;
  }
  const emptyRow = TBODY.querySelector('td.empty');
  if (emptyRow) emptyRow.parentNode.remove();
  for (const r of ROWS) {
    keep.add(r.key);
    const sig = sigOf(r);
    let e = ROWMAP.get(r.key);
    if (!e) {
      const tr = h('tr', { class: 'row', 'data-key': r.key, onclick: (ev) => rowClick(ev, r.key), ondblclick: () => enter(),
        oncontextmenu: (ev) => { ev.preventDefault(); setCur(r.key); menu(ev.clientX, ev.clientY); } });
      e = { tr, sig: '' };
      ROWMAP.set(r.key, e);
    }
    if (e.sig !== sig) {
      replace(e.tr, rowCells(r));
      e.tr.classList.toggle('child', !!r.child);
      if (e.sig && S.fresh && r.conv && S.fresh.has(r.conv.id)) { e.tr.classList.remove('fresh'); void e.tr.offsetWidth; e.tr.classList.add('fresh'); }
      e.sig = sig;
    }
    e.tr.classList.toggle('picked', !!(r.conv && S.picked.has(r.conv.id)));
    e.tr.classList.toggle('gone', !!(r.conv && r.conv.archived && S.route.tab !== 'archived'));
    const want = prev ? prev.nextSibling : TBODY.firstChild;
    if (want !== e.tr) TBODY.insertBefore(e.tr, want);
    prev = e.tr;
  }
  for (const [k, e] of ROWMAP) if (!keep.has(k)) { e.tr.remove(); ROWMAP.delete(k); }
  S.fresh = null;
  markCur(false);
}
function emptyText() {
  const r = S.route;
  if (S.filter) return [h('div', { class: 'big' }, 'Nothing matches "' + S.filter + '"'), 'Esc clears the filter'];
  if (r.view === 'home') {
    const cmd = 'cairn project add <id> --root <dir>';
    return [h('div', { class: 'big' }, 'No projects yet'), h('p', {}, 'A project is a directory and its tmux session. Add the first one:'),
      h('div', { class: 'cmdbox' }, h('span', {}, '$ ' + cmd), copyBtn(cmd)), h('p', { class: 'muted' }, 'or take over a running tmux session: cairn project import <session> · ? shows the keys')];
  }
  if (r.tab === 'archived') return [h('div', { class: 'big' }, 'Nothing archived'), 'd archives a conversation; u brings it back'];
  if (r.view === 'accounts') return S.accounts && S.accounts.error ? [h('div', { class: 'big crit' }, 'Cannot list the accounts'), S.accounts.error]
    : [h('div', { class: 'big' }, S.accounts ? 'No accounts' : 'Loading the accounts…'), 'Add account logs a second claude or codex in, beside main'];
  return [h('div', { class: 'big' }, 'No conversations here'), newTools().length ? 'n then u / c / i starts one in the selected project' : ''];
}
function skeleton() {
  const rows = [];
  for (let i = 0; i < 10; i++) rows.push(h('tr', { class: 'skel' }, [0, 1, 2, 3].map(() => h('td', {}, h('span', {})))));
  replace(MAIN, h('div', { class: 'head' }, h('div', { class: 'title' }, 'Home')), h('div', { class: 'body' }, h('div', { class: 'listwrap' }, h('table', {}, h('tbody', {}, rows)))));
}
function markCur(scroll) {
  const cur = curRow();
  for (const [k, e] of ROWMAP) e.tr.classList.toggle('cur', !!cur && k === cur.key);
  if (scroll && cur && ROWMAP.get(cur.key)) ROWMAP.get(cur.key).tr.scrollIntoView({ block: 'nearest' });
}
function rowClick(ev, key) {
  const r = ROWS.find((x) => x.key === key);
  if (ev.shiftKey && r && r.conv && S.route.view !== 'home') {
    const a = ROWS.indexOf(curRow()), b = ROWS.indexOf(r);
    for (const x of ROWS.slice(Math.min(a, b), Math.max(a, b) + 1)) if (x.conv) S.picked.add(x.conv.id);
    renderMain();
  } else if ((ev.ctrlKey || ev.metaKey) && r && r.conv) togglePick(r.conv.id);
  else if (r && (r.kind === 'project' || r.kind === 'group') && ev.target.closest('.chev')) toggleOpen(r);
  setCur(key);
}
function togglePick(id) {
  if (S.route.view === 'home') return;
  if (S.picked.has(id)) S.picked.delete(id); else S.picked.add(id);
  renderMain();
}
function toggleOpen(r, want) {
  if (!r || (r.kind !== 'project' && r.kind !== 'group')) return;
  const on = want === undefined ? !S.open.has(r.key) : want;
  if (on) S.open.add(r.key); else S.open.delete(r.key);
  renderMain();
}
// renderNeeds is the home's "needs you" strip: waiting, then working, then
// open-marked conversations of every project; a click goes to the row.
function renderNeeds() {
  const slot = MAIN.querySelector('.needslot');
  if (!slot) return;
  const rank = (c) => (c.state === 'waiting' ? 0 : c.state === 'working' ? 1 : 2);
  const cs = S.data.convs.map((c) => convOf(c.id)).filter((c) => c && !c.archived && (c.state === 'waiting' || c.state === 'working' || c.open))
    .sort((a, b) => rank(a) - rank(b) || b.at - a.at);
  const urgent = cs.filter((c) => rank(c) < 2).length;
  const sig = JSON.stringify(cs.map((c) => [c.id, c.state, c.label, age(c.at)]));
  if (slot.dataset.sig === sig) return;
  slot.dataset.sig = sig;
  if (!cs.length) { replace(slot); return; }
  const show = cs.slice(0, Math.max(urgent, 4));
  replace(slot, h('div', { class: 'needs' }, h('a', { class: 'nh', href: '#/conversations/open', title: 'waiting, working, then marked open' }, 'Needs you · ' + cs.length), show.map((c) => h('button', { class: 'need ' + c.tone, title: (c.title || c.label) + ' · ' + c.tool,
    onclick: () => goConv(c) }, glyph(c), h('span', { class: 'lab' }, c.label), h('span', { class: 'muted' }, c.project || 'unassigned'), h('span', { class: 'age' }, age(c.at)))),
  cs.length > show.length ? h('a', { class: 'more', href: '#/conversations/open' }, '+' + (cs.length - show.length)) : null));
}
// goConv selects conversation c on the home (its project expanded).
function goConv(c) {
  S.open.add(c.project ? 'p:' + c.project : 'g:unassigned');
  renderMain();
  setCur('c:' + c.id, true);
}
function renderBulk() {
  const slot = MAIN.querySelector('.bulkslot');
  if (!slot) return;
  if (!S.picked.size || S.route.view === 'home') { replace(slot); return; }
  const cs = [...S.picked].map(convOf).filter(Boolean);
  replace(slot, h('div', { class: 'bulk' }, h('b', {}, cs.length + ' selected'),
    btn('Move', 'folder', 'm', () => moveTo(cs)), btn('Important', 'star', '*', () => act('agents.mark.important', { convs: ids(cs) }, cs)),
    btn('Open', 'chat', 'o', () => act('agents.mark.open', { convs: ids(cs) }, cs)),
    btn('Archive', 'archive', 'd', () => { const l = cs.filter((c) => !c.archived); if (l.length) act('agents.archive', { convs: ids(l) }, l); }, 'danger'),
    btn('Unarchive', 'history', 'u', () => { const a = cs.filter((c) => c.archived); if (a.length) act('agents.unarchive', { convs: ids(a) }, a); }),
    h('span', { class: 'grow' }), h('button', { class: 'btn', onclick: () => { S.picked.clear(); renderMain(); } }, 'Clear', h('span', { class: 'kbd' }, 'x'))));
}

// panels without rows: git, note, history
function renderPanel() {
  const r = S.route;
  let body;
  if (r.view === 'history' || r.tab === 'history') {
    if (!S.history) { loadHistory(); body = h('div', { class: 'empty' }, 'loading…'); } else if (S.history.error) body = h('div', { class: 'empty crit' }, S.history.error);
    else {
      let evs = S.history.events || [];
      if (r.view === 'project') evs = evs.filter((e) => JSON.stringify(e).includes(r.id));
      const ws = words();
      evs = evs.filter((e) => matches([e.summary, e.kind, e.origin, e.id], ws));
      body = evs.length ? h('table', {}, h('thead', {}, h('tr', {}, h('th', { class: 'num' }, 'Event'), h('th', {}, 'Change'), h('th', {}, 'Kind'), h('th', { class: 'age' }, 'When'), h('th', {}, ''))),
        h('tbody', {}, evs.map((e) => h('tr', { class: 'row' + (e.undone ? ' gone' : '') }, h('td', { class: 'mono' }, e.id), h('td', { title: e.summary }, e.summary),
          h('td', { class: 'mono muted' }, e.kind + (e.origin ? ' · ' + e.origin : '')), h('td', { class: 'age' }, age(Date.parse(e.ts))),
          h('td', {}, e.undone ? h('span', { class: 'muted' }, 'undone') : btn('Undo', '', '', () => act('history.undo', { event: e.id }), 'danger'))))))
        : h('div', { class: 'empty' }, h('div', { class: 'big' }, 'No recorded changes'), 'every change cairn makes lands here');
    }
  } else if (r.tab === 'git') {
    const p = projectOf(r.id);
    body = h('div', { class: 'cards' }, h('div', { class: 'card' }, h('h3', {}, 'git status · ' + (p && p.root)),
      p && p.git ? [h('div', { class: 'kv' }, h('span', {}, 'branch'), h('span', { class: 'mono' }, p.git.branch), h('span', {}, 'changed'), h('span', {}, p.git.changed + ' files')),
        p.git.lines.length ? h('pre', { class: 'pre' }, p.git.lines.join('\n')) : h('p', { class: 'muted' }, 'clean')] : h('p', { class: 'muted' }, 'not a git repository')));
  } else {
    const p = projectOf(r.id);
    body = h('div', { class: 'cards' }, noteCard(p));
  }
  const list = MAIN.querySelector('.listwrap');
  replace(list, body);
}
// convList is the project's live conversations, most relevant first.
function convList(p) {
  const cs = p.convs.map(convOf).filter((c) => c && !c.archived);
  if (!cs.length) return [h('h3', {}, 'conversations'), h('p', { class: 'muted' }, 'none · n then u / c / i starts one')];
  return [h('h3', {}, 'conversations · ' + cs.length), h('table', { class: 'mini' }, h('tbody', {}, cs.slice(0, 14).map((c) => h('tr', { class: 'row', onclick: () => goConv(c), title: c.title || c.label },
    h('td', { class: 'g' }, glyph(c)), h('td', {}, labelCell(c, true)), h('td', { class: 'muted' }, c.tool), h('td', { class: c.tone }, c.state), h('td', { class: 'age' }, age(c.at)))))),
  cs.length > 14 ? h('p', { class: 'muted' }, '+' + (cs.length - 14) + ' more in Conversations') : null];
}
function noteCard(p) {
  if (!p || !p.note) return h('div', { class: 'card' }, h('h3', {}, 'DevLog note'), h('p', { class: 'muted' }, 'No note for this project: set note = "~/DevLog/…md" in its config, or devlog_note in 99_System/system/project_registry.json.'));
  return h('div', { class: 'card' }, h('h3', {}, 'DevLog · ' + p.note.name),
    h('div', { class: 'callout' }, h('b', {}, 'Сейчас'), p.note.now.length ? p.note.now.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—')),
    h('div', { class: 'callout next' }, h('b', {}, 'Следующий шаг'), p.note.next.length ? p.note.next.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—')),
    h('p', { class: 'mono muted' }, p.note.path), btn('Open in editor', 'note', 'N', () => act('note.open', { project: p.id })));
}
let tailWant = '';
function renderPreview() {
  if (!PREVIEW || !PREVIEW.isConnected) return;
  const r = curRow();
  if (!r) { replace(PREVIEW, h('p', { class: 'muted' }, 'Nothing selected')); return; }
  if (r.kind === 'project' || (r.kind === 'window' && S.route.view !== 'project')) {
    const p = projectOf(r.kind === 'project' ? r.id : r.project);
    replace(PREVIEW, h('div', { class: 'big' }, p.id), h('div', { class: 'kv' }, h('span', {}, 'root'), pathText(p.root),
      h('span', {}, 'state'), h('span', { class: p.state.tone }, p.state.text), h('span', {}, 'windows'), h('span', {}, p.live + ' of ' + p.total + ' live'),
      h('span', {}, 'git'), h('span', { class: 'mono' }, p.git ? p.git.branch + ' · ' + p.git.changed + ' changed' : '—')),
    p.note ? [h('h3', {}, 'Сейчас'), p.note.now.length ? p.note.now.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—'),
      h('h3', {}, 'Следующий шаг'), p.note.next.length ? p.note.next.map((l) => h('p', {}, l)) : h('p', { class: 'muted' }, '—')] : null,
    p.git && p.git.lines.length ? [h('h3', {}, 'changes'), h('pre', { class: 'pre' }, p.git.lines.slice(0, 12).join('\n'))] : null,
    convList(p));
    return;
  }
  if (r.kind === 'account') {
    const a = r.a;
    const live = S.data.convs.filter((c) => !c.archived && c.tool === a.tool && (c.account || 'main') === a.name);
    replace(PREVIEW, h('div', { class: 'big' }, a.tool + ' · ' + a.name), h('div', { class: 'kv' }, h('span', {}, 'logged in'), h('span', { class: a.logged_in ? 'ok' : 'warn' }, a.logged_in ? 'yes' : 'no'),
      h('span', {}, 'running'), h('span', {}, String(a.running)), h('span', {}, 'default'), h('span', {}, a.default ? 'yes, where a project names none' : '—'),
      h('span', {}, 'projects'), h('span', {}, a.projects.join(', ') || '—'), h('span', {}, 'directory'), pathText(a.dir)),
    h('div', { class: 'pvbtns' }, btn(a.logged_in ? 'Log in again' : 'Log in', 'key', '', () => login(a.tool, a.name), a.logged_in ? '' : 'primary'),
      a.default ? null : btn('Default everywhere', 'user', '', () => act('accounts.default', { tool: a.tool, account: a.name }))),
    h('h3', {}, 'conversations on it · ' + live.length), live.length ? live.slice(0, 8).map((c) => h('p', { class: 'line' }, glyph(c), ' ', c.label, h('span', { class: 'muted' }, ' · ' + (c.project || 'unassigned') + ' · ' + age(c.at))))
      : h('p', { class: 'muted' }, 'none'), live.length > 8 ? h('p', { class: 'muted' }, '+' + (live.length - 8) + ' more') : null);
    return;
  }
  if (r.kind === 'group') { replace(PREVIEW, h('div', { class: 'big' }, 'Unassigned'), h('p', { class: 'muted' }, r.n + ' conversations without a project; m puts one in a project.')); return; }
  if (r.kind === 'window') { replace(PREVIEW, h('div', { class: 'big' }, r.w.key), h('p', {}, r.w.live ? 'live' : 'not running')); return; }
  const c = r.conv;
  const head = [h('div', { class: 'big' }, c.label), h('div', { class: 'kv' }, h('span', {}, 'tool'), h('span', {}, c.tool), h('span', {}, 'project'), h('span', {}, c.project || 'unassigned'),
    h('span', {}, 'state'), h('span', { class: c.tone }, c.state), h('span', {}, 'last active'), h('span', {}, age(c.at) + ' ago'),
    c.task ? [h('span', {}, 'task'), h('span', { class: 'mono' }, c.task)] : null, h('span', {}, 'id'), h('span', { class: 'mono muted' }, c.id)),
  c.title && c.title !== c.label ? [h('h3', {}, 'first prompt'), h('p', {}, c.title)] : null, h('h3', {}, 'transcript')];
  const want = c.id + '@' + c.at;
  const t = S.tails.get(c.id);
  replace(PREVIEW, head, t && t.lines ? h('div', { class: 'tail' }, t.lines.length ? t.lines.map((l) => h('div', {}, h('span', { class: l.role === 'user' ? 'u' : 'a' }, l.role === 'user' ? '› ' : '  '), l.text)) : h('span', { class: 'muted' }, 'no messages yet'))
    : h('p', { class: 'muted' }, t && t.error ? t.error : 'loading…'));
  if (tailWant !== want && (!t || t.want !== want)) {
    tailWant = want;
    clearTimeout(renderPreview.timer);
    renderPreview.timer = setTimeout(() => getJSON('/ui/tail?conv=' + encodeURIComponent(c.id)).then((tj) => { S.tails.set(c.id, { ...tj, want }); renderPreview(); },
      (e) => { S.tails.set(c.id, { error: e.message, want }); renderPreview(); }), 60);
  }
}

// ---------- command dock ----------
function setDockHeight() {
  const hpx = S.dockOpen && entries().length ? S.dockH : 32;
  document.documentElement.style.setProperty('--dock', hpx + 'px');
  DOCK.classList.toggle('closed', !S.dockOpen);
}
function toggleDock() { S.dockOpen = !S.dockOpen; store.setItem('cairn.dock', S.dockOpen ? '1' : '0'); setDockHeight(); renderDock(); }
function entries() {
  const js = S.jobs.map((j) => ({ key: j.id, command: j.command, started: j.started, ended: j.ended, state: j.done ? (j.code === 0 ? 'ok' : j.tone) : 'running', job: j }));
  const ps = S.pend.map((p) => ({ key: p.key, command: p.command, started: p.started, ended: p.ended, state: p.state, pend: p }));
  return js.concat(ps).sort((a, b) => b.started - a.started);
}
function statusIcon(st) {
  if (st === 'running' || st === 'starting') return h('span', { class: 'spin' });
  if (st === 'preview') return h('span', { class: 'info', title: 'shown before it runs' }, '◌');
  if (st === 'queued' || st === 'waiting') return h('span', { class: 'muted', title: st === 'queued' ? 'waits for the action before it' : 'waits for the running command' }, '…');
  if (st === 'ok') return h('span', { class: 'ok' }, '✓');
  if (st === 'cancelled') return h('span', { class: 'muted' }, '–');
  return h('span', { class: st === 'warn' ? 'warn' : 'crit' }, '✗');
}
function copyBtn(text) {
  const b = h('button', { class: 'copy', title: 'copy the command', onclick: (e) => {
    e.stopPropagation();
    navigator.clipboard.writeText(text).then(() => { b.textContent = 'copied'; setTimeout(() => { b.textContent = 'copy'; }, 1200); }, () => toast('warn', 'the browser refused the clipboard'));
  } }, 'copy');
  return b;
}
// took is the Took cell: a run's duration; the state of one not run.
function took(e) {
  if (e.state === 'preview') return 'preview';
  if (e.state === 'queued') return 'queued';
  if (e.state === 'waiting') return 'waiting';
  if (e.state === 'cancelled' || e.state === 'failed') return 'not run';
  return dur(e.started, e.ended);
}
const live = (e) => e.state === 'running' || e.state === 'starting' || e.state === 'waiting';
// renderDock rebuilds the panel only when what it shows changed (not the
// ticking durations, which are updated in place), and never while the
// user has text selected in it: the rebuild waits until the selection
// ends.
let lastDock = '', dockHeld = false;
function dockSelecting() {
  const sel = document.getSelection();
  return !!(sel && !sel.isCollapsed && sel.anchorNode && DOCK.contains(sel.anchorNode));
}
document.addEventListener('selectionchange', () => { if (dockHeld && !dockSelecting()) { dockHeld = false; renderDock(); } });
function renderDock() {
  const es = entries();
  const running = es.filter(live).length;
  if (S.dockSel === null && es.length) S.dockSel = es[0].key;
  const sel = es.find((e) => e.key === S.dockSel) || es[0];
  const sig = JSON.stringify([S.dockOpen, es.map((e) => [e.key, e.state, e.command, e.ended, e.job && e.job.lines.length, e.pend && e.pend.msg]), sel && sel.key]);
  if (sig === lastDock) {
    for (const td of DOCK.querySelectorAll('td.took[data-k]')) {
      const e = es.find((x) => String(x.key) === td.dataset.k);
      if (e && live(e)) td.textContent = took(e);
    }
    return;
  }
  if (dockSelecting()) { dockHeld = true; return; }
  lastDock = sig;
  const grip = h('div', { class: 'grip', onmousedown: dragDock, title: 'drag to resize' });
  const queued = es.filter((e) => e.state === 'queued').length;
  const bar = h('div', { class: 'dockbar', onclick: toggleDock }, h('span', { class: 'chev' + (S.dockOpen ? ' open' : '') }, '▸'), h('b', {}, 'Commands'),
    h('span', { class: 'muted' }, es.length ? es.length + (running ? ' · ' + running + ' running' : '') + (queued ? ' · ' + queued + ' queued' : '') : 'every action shows here the cairn command it runs'),
    h('span', { class: 'grow' }), h('span', { class: 'kbd' }, 'L'));
  DOCK.classList.toggle('idle', !es.length);
  setDockHeight();
  if (!S.dockOpen || !es.length) { replace(DOCK, grip, bar); return; }
  const rows = es.map((e) => h('tr', { class: 'row task ' + (live(e) ? 'running' : e.job ? 'done' : e.state) + (sel && e.key === sel.key ? ' cur' : ''), onclick: () => { S.dockSel = e.key; renderDock(); } },
    h('td', { class: 'g' }, statusIcon(e.state)), h('td', { class: 'cmd', title: e.command }, h('div', { class: 'argv' }, h('span', {}, '$ ' + e.command), copyBtn(e.command)), hintOf(e.command) ? h('div', { class: 'hint' }, hintOf(e.command)) : null),
    h('td', { class: 'age took', 'data-k': String(e.key) }, took(e)), h('td', { class: 'age' }, clockOf(e.started))));
  const table = h('table', {}, h('thead', {}, h('tr', {}, h('th', { class: 'g' }), h('th', {}, 'Command'), h('th', { class: 'age' }, 'Took'), h('th', { class: 'age' }, 'At'))), h('tbody', {}, rows));
  table.querySelectorAll('th')[0].style.width = '28px';
  table.querySelectorAll('th')[2].style.width = '72px';
  table.querySelectorAll('th')[3].style.width = '76px';
  let out;
  if (!sel) out = h('div', { class: 'out muted' }, 'Run an action (Enter, a key or a button): its exact cairn command appears here before it runs, then its output.');
  else {
    const lines = sel.job ? sel.job.lines : [];
    const pendText = { preview: 'shown before it runs', starting: 'starting…', queued: 'queued: runs after the action before it', cancelled: 'cancelled: not run', failed: 'not run' };
    const exit = sel.job && sel.job.done ? h('div', { class: 'exit ' + sel.job.tone }, 'exit ' + sel.job.code + ': ' + sel.job.word + ' · ' + dur(sel.job.started, sel.job.ended))
      : sel.pend ? h('div', { class: 'exit ' + (sel.state === 'failed' ? 'crit' : 'muted') }, (pendText[sel.state] || sel.state) + (sel.pend.msg ? ': ' + sel.pend.msg : ''))
        : h('div', { class: 'exit info' }, 'running… ', sel.job ? h('button', { class: 'copy', onclick: () => postForm('/ui/jobs/' + sel.job.id + '/cancel', {}).catch((e) => toast('crit', e.message)) }, 'cancel') : null);
    out = h('div', { class: 'out' }, h('div', { class: 'cmdline' }, h('span', {}, '$ ' + sel.command), copyBtn(sel.command)),
      lines.length ? lines.join('\n') : h('span', { class: 'muted' }, sel.job ? (sel.job.done ? 'no output' : 'waiting for output…') : ''), sel.job && sel.job.truncated ? h('div', { class: 'warn' }, 'output truncated') : null, exit);
  }
  const keepScroll = DOCK.querySelector('.out');
  const atEnd = keepScroll && keepScroll.scrollTop + keepScroll.clientHeight >= keepScroll.scrollHeight - 4;
  const jobsScroll = DOCK.querySelector('.jobs') ? DOCK.querySelector('.jobs').scrollTop : 0;
  replace(DOCK, grip, bar, h('div', { class: 'dockbody' }, h('div', { class: 'jobs' }, table), out));
  DOCK.querySelector('.jobs').scrollTop = jobsScroll;
  const nout = DOCK.querySelector('.out');
  if (atEnd || !keepScroll) nout.scrollTop = nout.scrollHeight;
  else nout.scrollTop = keepScroll.scrollTop;
}
function dragDock(e) {
  e.preventDefault();
  const y0 = e.clientY, h0 = S.dockH;
  const mv = (ev) => { S.dockH = Math.max(96, Math.min(window.innerHeight - 160, h0 + y0 - ev.clientY)); setDockHeight(); };
  const up = () => { removeEventListener('mousemove', mv); removeEventListener('mouseup', up); store.setItem('cairn.dockH', S.dockH); };
  addEventListener('mousemove', mv);
  addEventListener('mouseup', up);
}

// ---------- overlays ----------
let OVER = null;
function overlay(node, onclose) {
  closeOverlay();
  const scrim = h('div', { class: 'scrim', onmousedown: (e) => { if (e.target === scrim) closeOverlay(); } }, node);
  OVER = { scrim, onclose };
  document.body.append(scrim);
}
function closeOverlay(val) {
  if (!OVER) return;
  const o = OVER;
  OVER = null;
  o.scrim.remove();
  if (o.onclose) o.onclose(val);
}
function confirmRun(doc, items) {
  return new Promise((resolve) => {
    const names = items && items.length ? h('ul', { class: 'names' }, items.slice(0, 8).map((c) => h('li', {}, '"' + c.label + '" ', h('span', { class: 'muted' }, c.tool + ' · ' + (c.project || 'unassigned')))),
      items.length > 8 ? h('li', { class: 'muted' }, '+' + (items.length - 8) + ' more') : null) : null;
    const slug = doc.confirmSlug ? h('input', { placeholder: doc.confirmSlug, 'aria-label': doc.confirmSlug }) : null;
    const run = h('button', { class: 'btn ' + (doc.destructive ? 'danger primary' : 'primary'), onclick: () => closeOverlay(slug ? slug.value || null : true) }, 'Run', h('span', { class: 'kbd' }, 'Enter'));
    if (doc.refuse) run.disabled = true;
    const m = h('div', { class: 'modal', role: 'dialog', 'aria-modal': 'true' }, h('header', {}, (doc.label || doc.id) + (items && items.length === 1 ? ' ' + convObject(items) : items && items.length ? ' ' + items.length + ' conversations' : '') + '?'),
      h('div', { class: 'mb' }, names, h('div', { class: 'cmd' }, h('span', {}, '$ ' + doc.command), copyBtn(doc.command)),
        hintOf(doc.command) ? h('p', { class: 'muted' }, hintOf(doc.command)) : null,
        doc.refuse ? h('p', { class: 'crit' }, doc.refuse, ' — run it in a terminal.') : null,
        doc.preview ? [h('p', { class: 'muted' }, 'preview: ', h('span', { class: 'mono' }, doc.previewCmd)), h('pre', { class: 'pre' }, doc.preview)] : null, slug),
      h('footer', {}, h('button', { class: 'btn', onclick: () => closeOverlay(false) }, 'Cancel', h('span', { class: 'kbd' }, 'Esc')), run));
    overlay(m, (v) => resolve(v || false));
    (slug || run).focus();
  });
}
function ask(title, value, label, done) {
  const inp = h('input', { value, 'aria-label': label });
  const m = h('div', { class: 'modal', role: 'dialog' }, h('header', {}, title), h('div', { class: 'mb' }, inp),
    h('footer', {}, h('button', { class: 'btn', onclick: () => closeOverlay() }, 'Cancel'), h('button', { class: 'btn primary', onclick: () => closeOverlay(inp.value.trim()) }, 'OK', h('span', { class: 'kbd' }, 'Enter'))));
  overlay(m, (v) => v && done(v));
  inp.focus();
  inp.select();
}
// pick is a filtered list: Enter picks, Esc closes.
function pick(title, items, done, cls) {
  const inp = h('input', { placeholder: title, 'aria-label': title });
  const list = h('div', { class: 'palist' });
  let sel = 0, shown = items;
  const draw = () => {
    const ws = inp.value.toLowerCase().split(/\s+/).filter(Boolean);
    shown = items.filter((it) => matches([it.label, it.right], ws));
    sel = Math.min(sel, Math.max(0, shown.length - 1));
    replace(list, shown.map((it, i) => h('div', { class: 'pitem' + (i === sel ? ' on' : '') + (it.cls ? ' ' + it.cls : ''), onmousedown: (e) => { e.preventDefault(); closeOverlay(it); } },
      h('span', { class: 'l' }, it.label), it.right ? h('span', { class: 'r' }, it.right) : null, it.key ? h('span', { class: 'kbd' }, it.key) : null)));
    const on = list.querySelector('.on');
    if (on) on.scrollIntoView({ block: 'nearest' });
  };
  inp.addEventListener('input', () => { sel = 0; draw(); });
  inp.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown' || (e.ctrlKey && e.key === 'n')) { sel++; draw(); e.preventDefault(); }
    if (e.key === 'ArrowUp' || (e.ctrlKey && e.key === 'p')) { sel = Math.max(0, sel - 1); draw(); e.preventDefault(); }
    if (e.key === 'Enter') { e.preventDefault(); closeOverlay(shown[sel]); }
  });
  overlay(h('div', { class: 'modal pal ' + (cls || '') }, inp, list), (it) => it && done(it.value !== undefined ? it.value : it));
  draw();
  inp.focus();
}
function palette() {
  pick('Type an action', actionsFor().map((a) => ({ label: a.label, right: a.cli || '', key: a.key, value: a, cls: a.cls })), (a) => a.fn());
}
function menu(x, y) {
  closeOverlay();
  const items = actionsFor().filter((a) => !a.label.startsWith('go:') && a.key !== '?' && a.key !== 'L').slice(0, 12);
  const m = h('div', { class: 'menu', role: 'menu' }, items.map((a) => h('div', { class: 'pitem ' + (a.cls || ''), role: 'menuitem', onmousedown: (e) => { e.preventDefault(); m.remove(); a.fn(); } },
    h('span', {}, a.label), a.key ? h('span', { class: 'r' }, a.key) : null)));
  document.body.append(m);
  m.style.left = Math.min(x, innerWidth - m.offsetWidth - 8) + 'px';
  m.style.top = Math.min(y, innerHeight - m.offsetHeight - 8) + 'px';
  const off = (e) => { if (!m.contains(e.target)) { m.remove(); removeEventListener('mousedown', off, true); } };
  addEventListener('mousedown', off, true);
}
function help() {
  const keys = (S.data && S.data.keys) || [];
  const inp = h('input', { placeholder: 'search the keys', 'aria-label': 'search the keys' });
  const grid = h('div', { class: 'help' });
  const draw = () => {
    const ws = inp.value.toLowerCase().split(/\s+/).filter(Boolean);
    replace(grid, keys.filter((k) => matches([k.key, k.label], ws)).flatMap((k) => [h('span', { class: 'k' }, k.key), h('span', {}, k.label)]));
  };
  inp.addEventListener('input', draw);
  overlay(h('div', { class: 'modal' }, h('header', {}, 'Keys — the same as the terminal UI'), h('div', { class: 'mb' }, inp, grid,
    h('p', { class: 'muted' }, 'Web: right-click a row for its actions; Shift/Ctrl-click selects in the conversations view; the Commands dock shows every command it runs.'))));
  draw();
  inp.focus();
}
function toast(tone, text, sub) {
  const t = h('div', { class: 'toast ' + tone, role: 'status' }, text, sub ? h('span', { class: 'mono' }, '$ ' + sub) : null);
  TOASTS.append(t);
  setTimeout(() => t.remove(), tone === 'crit' ? 9000 : 4500);
}

// ---------- keys (view.KeyMap) ----------
function enter() {
  const r = curRow();
  if (!r) return;
  if (r.kind === 'conv') {
    if (r.conv.archived) act('agents.unarchive', { convs: r.conv.id }, [r.conv]);
    else act('agents.resume', { conv: r.conv.id }, [r.conv]);
  } else if (r.kind === 'project') act('ws.open', { project: r.id });
  else if (r.kind === 'group') toggleOpen(r);
  else if (r.kind === 'window') act('ws.open', { project: r.project });
  else if (r.kind === 'account') login(r.a.tool, r.a.name);
}
function filterKey(e) {
  if (e.key === 'Escape') {
    e.preventDefault();
    if (FILTER.value) { FILTER.value = ''; S.filter = ''; renderMain(); } else FILTER.blur();
  } else if (e.key === 'Enter') { e.preventDefault(); FILTER.blur(); } else if (e.key === 'ArrowDown') { e.preventDefault(); move(1); } else if (e.key === 'ArrowUp') { e.preventDefault(); move(-1); }
}
function onKey(e) {
  if (OVER) {
    if (e.key === 'Escape') { e.preventDefault(); closeOverlay(); }
    const primary = OVER.scrim.querySelector('.modal:not(.pal) footer .primary');
    if (e.key === 'Enter' && primary && !e.target.closest('button')) { e.preventDefault(); if (!primary.disabled) primary.click(); }
    return;
  }
  if (e.target.closest('input, textarea, select')) return;
  const k = e.key;
  if (S.prefix) {
    const pre = S.prefix;
    S.prefix = null;
    if (pre === 'g') {
      const to = { g: () => move(-1e9), a: () => go('#/conversations/all'), u: () => go('#/accounts'), h: () => go('#/history'), w: () => go('#/'), d: () => act('doctor', {}),
        t: () => { location.href = '/tasks'; }, k: () => { location.href = '/knowledge'; }, c: () => { location.href = '/config'; }, s: () => { location.href = '/settings'; }, o: () => { location.href = '/host'; } }[k];
      if (to) { e.preventDefault(); to(); }
    } else if (pre === 'n') {
      const t = newTools().find(([key]) => key === k);
      const pid = curProject();
      if (t && pid) { e.preventDefault(); act('agents.new', { project: pid, tool: t[1] }); } else toast('warn', pid ? 'n: u claude · c codex · i agy' : 'select a project first');
    }
    return;
  }
  const ctrl = e.ctrlKey || e.metaKey;
  if (ctrl && k === 'p') { e.preventDefault(); palette(); return; }
  if (ctrl && k === '/') { e.preventDefault(); S.preview = !S.preview; store.setItem('cairn.preview', S.preview ? '1' : '0'); S.mainKey = ''; renderMain(); return; }
  if (ctrl && k === 'd') { e.preventDefault(); move(10); return; }
  if (ctrl && k === 'u') { e.preventDefault(); move(-10); return; }
  if (ctrl && k === 'l') { e.preventDefault(); loadState(); loadJobs(); return; }
  if (ctrl || e.altKey) return;
  const r = curRow();
  const ts = targets();
  const handlers = {
    j: () => move(1), ArrowDown: () => move(1), k: () => move(-1), ArrowUp: () => move(-1), G: () => move(1e9),
    g: () => { S.prefix = 'g'; }, n: () => { S.prefix = 'n'; },
    '/': () => { FILTER.focus(); FILTER.select(); }, Enter: enter,
    l: () => toggleOpen(r, true), ArrowRight: () => toggleOpen(r, true), h: () => collapse(r), ArrowLeft: () => collapse(r),
    N: () => { const p = curProject(); if (p) act('note.open', { project: p }); },
    r: () => { if (ts.length === 1) rename(ts[0]); },
    d: () => { const l = ts.filter((c) => !c.archived); if (l.length) act('agents.archive', { convs: ids(l) }, l); },
    m: () => { if (ts.length) moveTo(ts); },
    '*': () => { if (ts.length) act('agents.mark.important', { convs: ids(ts) }, ts); },
    o: () => { if (ts.length) act('agents.mark.open', { convs: ids(ts) }, ts); },
    u: () => { const a = ts.filter((c) => c.archived); if (a.length) act('agents.unarchive', { convs: ids(a) }, a); else toast('warn', 'nothing archived here: u unarchives an archived conversation'); },
    ' ': () => { if (r && r.conv && S.route.view !== 'home') { togglePick(r.conv.id); move(1); } },
    x: () => { S.picked.clear(); renderMain(); },
    a: () => { if (ts.length === 1 && ts[0].accounts) switchAccount(ts[0]); else if (ts.length === 1) toast('warn', ts[0].tool + ' has no accounts'); },
    e: () => { const p = curProject(); if (p) act('ws.edit', { project: p }); },
    ':': palette, '?': help, L: toggleDock,
    J: () => { if (PREVIEW) PREVIEW.scrollBy(0, 80); }, K: () => { if (PREVIEW) PREVIEW.scrollBy(0, -80); },
    q: back, Escape: () => { if (S.picked.size) { S.picked.clear(); renderMain(); } else if (S.filter) { FILTER.value = ''; S.filter = ''; renderMain(); } else back(); },
    Tab: () => cycleTab(e.shiftKey ? -1 : 1),
  };
  const fn = handlers[k];
  if (fn) { e.preventDefault(); fn(); }
}
function collapse(r) {
  if (!r) return;
  if (r.child) { const parent = r.project ? 'p:' + r.project : 'g:unassigned'; S.open.delete(parent); renderMain(); setCur(parent, true); } else toggleOpen(r, false);
}
function back() { if (S.route.view !== 'home') go('#/'); }
function cycleTab(n) {
  const r = S.route;
  if (r.view === 'convs') { const i = TABS.findIndex((t) => t[0] === r.tab); go('#/conversations/' + TABS[(i + n + TABS.length) % TABS.length][0]); }
  if (r.view === 'project') {
    const ts = ['overview', 'conversations', 'windows', 'git', 'note', 'history'];
    go('#/project/' + encodeURIComponent(r.id) + '/' + ts[(ts.indexOf(r.tab) + n + ts.length) % ts.length]);
  }
}

// ---------- boot ----------
function onRoute() {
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
shell();
addEventListener('hashchange', onRoute);
let resizeT = 0;
addEventListener('resize', () => { clearTimeout(resizeT); resizeT = setTimeout(() => { if (S.data) renderMain(); }, 120); });
addEventListener('keydown', onKey);
S.route = parseRoute();
render();
loadState();
loadJobs();
connect();
setInterval(() => {
  TOP.querySelector('.clock').textContent = new Date().toTimeString().slice(0, 5);
  if (S.data) renderMain();
  renderDock();
}, 15000);
setInterval(() => { if (S.jobs.some((j) => !j.done) || S.pend.length) renderDock(); }, 1000);
TOP.querySelector('.clock').textContent = new Date().toTimeString().slice(0, 5);
