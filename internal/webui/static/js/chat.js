// Chat: one conversation's whole history as a chat, and a composer that
// pastes a prompt into its pane (#/c/<id>; spec "Conversation screen").
// Every text is a text node; a fenced ``` block is the only markup read.
import { CSRF, READONLY, S, can, cap, convOf, empty, getJSON, h, icon, iconBtn, jobsSoon, postForm, replace, statePill, toolMark } from './core.js';
import { command, shown } from './safe.js';
import { chatRoute } from './nav.js';
import { act, moveTo, whenDone } from './commands.js';
import { convButtons } from './control.js';
import { switchAccount } from './accounts.js';
import { answer } from './home.js';
import { closeOverlay, dialog, overlay } from './palette.js';
import { go } from './router.js';

const KEYS = [['Enter', '⏎ Enter'], ['Escape', 'Esc'], ['Up', '↑'], ['Down', '↓'], ['Tab', 'Tab'], ['BTab', '⇧Tab'], ['C-c', '^C'], '1', '2', '3', '4', '5', '6', '7', '8', '9'];
const N = 50, GAP = 5 * 60e3;
let C = null, back = '#/conversations/all', liveT = 0;
const q = (id, before) => '/ui/chat?conv=' + encodeURIComponent(id) + '&n=' + N + (before ? '&before=' + before : '');
const keyOf = (m) => [m.at, m.role, m.kind, m.text.length, m.text.slice(0, 80)].join('|');
const norm = (s) => s.replace(/\s+/g, ' ').trim();
const when = (t) => { const d = new Date(t); return isNaN(d) ? '' : d.toDateString() === new Date().toDateString() ? d.toTimeString().slice(0, 5) : d.toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }); };
addEventListener('hashchange', (e) => { const o = new URL(e.oldURL).hash; if (!o.startsWith('#/c/')) back = o || '#/'; });

// body is a message's text: plain lines, and ``` fenced blocks in mono.
function body(t) {
  const out = [];
  let buf = [], code = false;
  const flush = () => { if (buf.join('').trim()) out.push(h(code ? 'pre' : 'div', { class: code ? 'code' : 'tx' }, buf.join('\n'))); buf = []; };
  for (const l of t.split('\n')) { if (/^\s*```/.test(l)) { flush(); code = !code; } else buf.push(l); }
  flush();
  return out;
}
const bubble = (m) => h('div', { class: 'msg ' + (m.role === 'user' ? 'user' : 'asst'), title: when(m.at) }, body(m.text));
// input: a tool call's JSON input as text to read (the command, the
// file and its edit…), else indented JSON, else as it came.
function input(t) {
  let o;
  try { o = JSON.parse(t); } catch (e) { return t; }
  if (!o || typeof o !== 'object' || Array.isArray(o)) return JSON.stringify(o, null, 2);
  const out = [];
  for (const [k, v] of Object.entries(o)) {
    if (typeof v !== 'string') out.push(k + ': ' + JSON.stringify(v));
    else if (k === 'command') out.unshift(v);
    else if (v.includes('\n') || /string|content|prompt/.test(k)) out.push('— ' + k + ' —\n' + v);
    else out.push(k + ': ' + v);
  }
  return out.length ? out.join('\n') : t;
}
const toolRow = (m) => h('details', { class: 'msg tool', title: when(m.at) }, h('summary', {}, h('span', {}, m.summary || m.kind)), m.text ? h('pre', { class: 'in' }, input(m.text)) : null);
function result(m, row) {
  const r = h('pre', { class: 'out' }, m.text || '(no output)');
  if (row) { row.append(r); return null; }
  return h('details', { class: 'msg tool' }, h('summary', {}, h('span', {}, 'result · ' + (m.summary || ''))), r);
}
// nodes turns messages into rows: a tool call and its result are one
// folded row (results go to the oldest call still without one).
function nodes(ms, st) {
  const out = [];
  for (const m of ms) {
    const t = Date.parse(m.at);
    if (t - st.at > GAP) out.push(h('div', { class: 'when' }, when(m.at)));
    if (t) st.at = t;
    if (m.kind === 'tool_use') { const r = toolRow(m); st.open.push(r); out.push(r); } else if (m.kind === 'tool_result') { const r = result(m, st.open.shift()); if (r) out.push(r); } else if (m.text) out.push(bubble(m));
  }
  return out;
}

function open(id) {
  const ta = h('textarea', { rows: '1', 'aria-label': 'prompt', placeholder: 'Message', enterkeyhint: 'enter', disabled: READONLY,
    oninput: () => grow(), onkeydown: (e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); send(); } } });
  const c = C = { id, ta, st: { at: 0, open: [] }, pend: [], prev: 0, last: null, loaded: false, stick: true, busy: false, again: false,
    head: h('div', { class: 'chathead' }), older: h('div', { class: 'older' }), note: h('div', { class: 'cnote', role: 'status' }),
    btn: h('span', { class: 'sendslot' }), jump: h('button', { class: 'jump', type: 'button', hidden: true, 'aria-label': 'newest', onclick: () => bottom(true) }, icon('chevD')) };
  // The Screen tab is a tmux pane's text: only where the server has one (caps.screen).
  c.tabs = h('nav', { class: 'ctabs', 'aria-label': 'view' }, ...[['chat', 'Chat', ''], ['screen', 'Screen', '/screen']].filter(([t]) => t === 'chat' || cap('screen')).map(([t, l, p]) => h('a', { href: '#/c/' + id + p, 'data-t': t }, l)));
  c.tabs.hidden = c.tabs.childElementCount < 2;
  c.cards = h('div', { class: 'ccards', 'aria-live': 'polite' });
  c.pre = h('pre', { class: 'scrtext', tabindex: '0', 'aria-label': 'pane', 'aria-live': 'off' }, '');
  c.snote = h('div', { class: 'cnote snote', role: 'status' });
  c.krow = h('div', { class: 'krow' }, ...KEYS.map((k) => { const [n, l] = Array.isArray(k) ? k : [k, k]; return h('button', { class: 'btn' + (n === 'C-c' ? ' danger' : ''), type: 'button', 'data-k': n, disabled: READONLY, onclick: () => press(n) }, l); }));
  c.scr = h('div', { class: 'scr' }, c.pre, c.snote, c.krow);
  c.list = h('div', { class: 'msgs', role: 'log' }, c.older);
  c.list.addEventListener('scroll', () => {
    c.stick = c.list.scrollHeight - c.list.scrollTop - c.list.clientHeight < 48;
    if (c.stick) c.jump.hidden = true;
    if (c.list.scrollTop < 400) older();
  }, { passive: true });
  new ResizeObserver(() => { if (c.stick) bottom(); }).observe(c.list);
  c.el = h('div', { class: 'chat', 'data-tab': 'chat' }, c.tabs, c.list, c.scr, c.jump, h('form', { class: 'composer', onsubmit: (e) => { e.preventDefault(); send(); } }, c.cards, c.note, h('div', { class: 'crow' }, ta, c.btn)));
  setSend(false);
  refresh();
}
function bottom(force) { if (force) C.stick = true; C.list.scrollTop = C.list.scrollHeight; C.jump.hidden = true; }
function grow() { const ta = C.ta; ta.style.height = 'auto'; ta.style.height = ta.scrollHeight + 2 + 'px'; }
function note(text, tone, ...extra) { replace(C.note, text ? h('span', { class: tone || 'muted' }, text) : null, ...extra); }

// refresh reads the newest page and appends what is newer than the last
// row shown (all of it again when that row is no longer in the page).
async function refresh() {
  const c = C;
  if (!c) return;
  if (c.busy) { c.again = true; return; }
  c.busy = true;
  try {
    const d = await getJSON(q(c.id));
    if (C !== c) return;
    c.meta = d;
    const i = c.last ? d.msgs.map(keyOf).lastIndexOf(c.last) : -1;
    if (!c.loaded || (c.last && i < 0)) {
      c.list.replaceChildren(c.older, ...c.pend.map((p) => p.el));
      c.st = { at: 0, open: [] };
      c.prev = d.prev;
      c.loaded = c.stick = true;
      append(d.msgs);
      drawOlder();
      bottom();
      if (c.list.scrollHeight <= c.list.clientHeight) older();
    } else append(d.msgs.slice(i + 1));
    drawOlder();
    drawCards(d);
    // A prefilled first message (cairn-desk's Start review / Start work):
    // into the composer once, never sent by itself.
    if (d.draft && !c.drafted && !c.ta.value && !READONLY) { c.drafted = true; c.ta.value = d.draft; grow(); }
    drawHead();
  } catch (e) {
    if (C === c) { if (!c.loaded) replace(c.list, empty('alert', 'Cannot read this conversation', e.message, null, 'crit')); else note(e.message, 'crit'); }
  } finally {
    c.busy = false;
    if (c.again) { c.again = false; refresh(); }
  }
}
function append(ms) {
  if (!ms.length) return;
  const c = C, stick = c.stick;
  c.last = keyOf(ms[ms.length - 1]);
  for (const m of ms) {
    if (m.role !== 'user' || m.kind !== 'text') continue;
    // The tool may record the prompt otherwise: the first user turn after a send it took stands for it.
    const p = c.pend.find((x) => norm(x.text) === norm(m.text)) || c.pend.find((x) => x.ok);
    if (p) { p.el.remove(); c.pend = c.pend.filter((x) => x !== p); }
  }
  const at = c.pend.length ? c.pend[0].el : null;
  for (const n of nodes(ms, c.st)) c.list.insertBefore(n, at);
  if (stick) bottom(); else c.jump.hidden = false;
}
async function older() {
  const c = C;
  if (!c || !c.prev || c.olderBusy) return;
  c.olderBusy = true;
  try {
    const d = await getJSON(q(c.id, c.prev));
    if (C !== c) return;
    const h0 = c.list.scrollHeight, t0 = c.list.scrollTop;
    c.older.after(...nodes(d.msgs, { at: 0, open: [] }));
    c.list.scrollTop = t0 + c.list.scrollHeight - h0;
    c.prev = d.prev;
    drawOlder();
  } catch (e) { note(e.message, 'crit'); return; } finally { c.olderBusy = false; }
  if (C === c && c.prev && c.list.scrollHeight <= c.list.clientHeight) older();
}
function drawOlder() {
  const c = C, d = c.meta || {};
  replace(c.older, c.prev ? h('button', { class: 'btn ghost sm', type: 'button', onclick: older }, icon('chevU', 'sm'), 'Older messages')
    : h('span', { class: 'muted' }, d.full === false ? 'text only: ' + (d.tool || 'this tool') + ' keeps no full history here' : c.list.childElementCount > 1 ? 'the start of the conversation' : 'no messages yet'));
}

// send pastes the text into the conversation's pane (POST /ui/send, a
// job): the textarea empties and the message shows at once; a refusal
// puts the text back and says why (no pane: Resume instead of Send).
async function send() {
  const c = C, text = c.ta.value;
  if (READONLY || c.resume) return;
  if (!text.trim()) { c.ta.focus(); return; }
  if (new Blob([text]).size > 32 << 10) { note('too long for one prompt (32 KB at most)', 'crit'); return; }
  setSend(true);
  try {
    const r = await fetch('/ui/send', { method: 'POST', body: new URLSearchParams({ csrf: CSRF, conv: c.id, text }) });
    const j = await r.json().catch(() => ({ error: r.statusText }));
    if (!r.ok) throw new Error(r.status === 413 ? 'too long for one prompt' : j.error || r.statusText);
    c.ta.value = '';
    grow();
    note('');
    const p = { text, el: h('div', { class: 'msg user sending' }, body(text)) };
    c.pend.push(p);
    c.list.append(p.el);
    bottom(true);
    S.seen.set(j.id, j.done);
    jobsSoon();
    whenDone(j, (job) => sent(c, p, job));
  } catch (e) { note(e.message, 'crit'); }
  setSend(false);
}
function sent(c, p, job) {
  if (job.code === 0) { p.ok = true; p.el.classList.remove('sending'); setTimeout(refresh, 700); return; }
  p.el.remove();
  c.pend = c.pend.filter((x) => x !== p);
  if (!c.ta.value) { c.ta.value = p.text; grow(); }
  const why = (job.lines || []).filter((l) => l.trim()).pop() || 'exit ' + job.code;
  const m = why.match(/\(([^()]+)\)\s*$/);
  note('not sent: ' + (m ? m[1] : why.replace(/^cairn: /, '')).slice(0, 300), 'crit');
  if (/no live pane|not running/.test(why)) { const v = convOf(c.id); c.resume = true; c.resumeAt = v && v.at; setSend(false); }
}
function setSend(busy) {
  const c = C, conv = convOf(c.id);
  replace(c.btn, c.resume
    ? h('button', { class: 'btn primary send', type: 'button', disabled: READONLY, onclick: () => conv && act('agents.resume', { conv: c.id }, [conv]).then((j) => whenDone(j, (x) => { if (x.code === 0 && C === c) { c.resume = false; note(''); setSend(false); } })) }, icon('play'), 'Resume')
    : h('button', { class: 'btn primary send', type: 'submit', disabled: busy || READONLY || !!c.perm, 'aria-label': 'Send' }, icon('send'), h('span', { class: 'sl' }, 'Send')));
}

// The Screen tab: the pane's last lines (GET /ui/screen, polled once a
// second while this tab is showing) and a row of keys (POST /ui/keys).
// The text goes in as a text node; nothing here is markup.
async function screen() {
  const c = C;
  if (!c || c.sbusy) return;
  c.sbusy = true;
  try {
    const d = await getJSON('/ui/screen?conv=' + encodeURIComponent(c.id));
    if (C !== c) return;
    const stick = c.pre.scrollHeight - c.pre.scrollTop - c.pre.clientHeight < 40;
    c.pre.textContent = d.live ? d.text : 'no live pane';
    if (stick) c.pre.scrollTop = c.pre.scrollHeight;
    c.live = d.live;
    c.krow.querySelectorAll('button').forEach((b) => { b.disabled = READONLY || !d.live; });
    const v = convOf(c.id);
    replace(c.snote, d.live ? null : h('span', { class: 'muted' }, 'the conversation has no live pane'), d.live || !v || READONLY ? null : h('button', { class: 'btn primary sm', type: 'button', onclick: () => act('agents.resume', { conv: c.id }, [v]) }, icon('play'), 'Resume'));
  } catch (e) { if (C === c) replace(c.snote, h('span', { class: 'crit' }, e.message)); } finally { c.sbusy = false; }
}
async function press(key) {
  const c = C;
  if (READONLY || !c.live) return;
  try {
    const r = await fetch('/ui/keys', { method: 'POST', body: new URLSearchParams({ csrf: CSRF, conv: c.id, key }) });
    const j = await r.json().catch(() => ({ error: r.statusText }));
    if (!r.ok) throw new Error(j.error || r.statusText);
    S.seen.set(j.id, j.done);
    jobsSoon();
    whenDone(j, (job) => {
      if (job.code !== 0) replace(c.snote, h('span', { class: 'crit' }, 'not sent: ' + ((job.lines || []).filter((l) => l.trim()).pop() || 'exit ' + job.code).replace(/^cairn: /, '').slice(0, 200)));
      else if (c.snote.firstChild) replace(c.snote, null);
      screen();
    });
  } catch (e) { replace(c.snote, h('span', { class: 'crit' }, e.message)); }
}
setInterval(() => { if (C && S.route.view === 'chat' && S.route.tab === 'screen' && document.visibilityState === 'visible') screen(); }, 1000);

// drawCards: the open permission requests as cards to allow or deny
// (caps.approvals_cards) and the messages queued for the turn's end, to
// drop or move up (caps.queue). The command and the input are shown with
// every hidden character spelled out (safe.js shown).
function drawCards(d) {
  const c = C, out = [];
  if (cap('approvals_cards')) {
    for (const a of d.approvals || []) {
      let input = a.input;
      const cmd = a.command || command(input);
      try { input = JSON.stringify(input, null, 2); } catch (e) { input = String(input); }
      const btns = h('div', { class: 'acts' });
      const answer = async (verb) => {
        btns.querySelectorAll('button').forEach((b) => { b.disabled = true; });
        try {
          const j = await postForm('/ui/answer', { conv: c.id, verb, prompt: a.id });
          if (j.code !== 0) note((j.lines || []).slice(-1)[0] || 'not answered', 'crit');
        } catch (e) { note(e.message, 'crit'); }
        refresh();
      };
      btns.append(h('button', { class: 'btn go sm', type: 'button', disabled: READONLY, onclick: () => answer('approve') }, icon('check', 'sm'), 'Allow once'),
        h('button', { class: 'btn danger sm', type: 'button', disabled: READONLY, onclick: () => answer('deny') }, icon('x', 'sm'), 'Deny'));
      out.push(h('div', { class: 'acard', role: 'group', 'aria-label': 'permission request' }, h('div', { class: 'at' }, icon('alert', 'sm warn'), h('b', {}, 'Allow ' + (a.tool || 'a tool') + '?')),
        cmd ? h('pre', { class: 'cmd' }, shown(cmd)) : null, h('details', {}, h('summary', {}, 'input'), h('pre', { class: 'in' }, shown(input))), btns));
    }
  }
  if (cap('queue') && (d.queue || []).length) {
    const move = (it, pos) => postForm('/ui/queue/move', { conv: c.id, item: it.id, pos }).then(refresh, (e) => note(e.message, 'crit'));
    const drop = (it) => postForm('/ui/queue/drop', { conv: c.id, item: it.id }).then(refresh, (e) => note(e.message, 'crit'));
    const release = () => postForm('/ui/queue/release', { conv: c.id }).then(refresh, (e) => note(e.message, 'crit'));
    out.push(h('div', { class: 'queue' }, h('div', { class: 'qh muted small' }, icon('clock', 'sm'), d.queue.length + (d.held ? ' queued, held: ' + d.held + ' (send or clear it there)' : ' queued: typed when the turn ends and the terminal is quiet'),
      d.held ? h('button', { class: 'btn sm', type: 'button', title: 'type the next message now; what is in the terminal is sent with it', onclick: release }, 'Type anyway') : null),
      h('ol', {}, d.queue.map((it, i) => h('li', {}, h('span', { class: 'qt' }, it.text), h('span', { class: 'muted small' }, it.from),
        i ? iconBtn('chevU', 'Move up', () => move(it, i - 1), '', 'sm') : null, iconBtn('x', 'Drop', () => drop(it), '', 'sm'))))));
  }
  replace(c.cards, out);
}
// drawHead: back, the title, project · tool@account, the state, ⋯.
function drawHead() {
  const c = C, v = convOf(c.id), d = c.meta || {};
  const tool = v ? v.tool : d.tool || '', acc = v && v.account ? '@' + v.account : '';
  replace(c.head, iconBtn('back', 'Back', () => go(back)), h('div', { class: 'ct' }, h('div', { class: 'big' }, v ? v.label : d.name || c.id),
    h('div', { class: 'sub' }, h('span', { class: 'proj' }, icon(v && v.project ? 'folder' : 'dash', 'sm'), (v ? v.project : d.project) || 'unassigned'), tool ? toolMark(tool, true) : null, h('span', { class: 'mono' }, tool + acc))),
  v ? statePill(v) : null, v ? iconBtn('dots', 'Actions', () => sheet(v)) : null);
  if (c.resume && v && v.at !== c.resumeAt) { c.resume = false; setSend(false); }
  // With cards (caps.approvals_cards) the request is answered on its card.
  const perm = !!v && (v.answers || []).includes('agents.approve') && !cap('approvals_cards');
  if (perm !== !!c.perm) {
    c.perm = perm;
    if (perm) note('waits on a permission prompt: answer it first', 'warn', h('button', { class: 'btn go sm', type: 'button', onclick: () => answer(v, 'approve') }, 'Approve'), h('button', { class: 'btn danger sm', type: 'button', onclick: () => answer(v, 'deny') }, 'Deny'));
    else note('');
    setSend(false);
  }
  if (READONLY) note('read-only server: sending is off');
  const tab = S.route.tab === 'screen' && cap('screen') ? 'screen' : 'chat';
  if (c.el.dataset.tab !== tab) { c.el.dataset.tab = tab; if (tab === 'screen') screen(); else requestAnimationFrame(() => bottom()); }
  c.tabs.querySelectorAll('a').forEach((a) => a.toggleAttribute('aria-current', a.dataset.t === tab));
}
// sheet: the conversation's actions, as a sheet on a phone: the
// essentials first, the rest under More (control.js).
function sheet(v) {
  const it = (ic, label, fn, cls) => h('button', { class: 'btn ' + (cls || ''), type: 'button', disabled: READONLY, onclick: () => { closeOverlay(); fn(); } }, icon(ic), label);
  const on = (id, el) => (can(id) ? el : null);
  overlay(dialog(v.label, 'chat', convButtons(v, it, [
    v.accounts ? on('agents.switch', it('key', 'Continue on account…', () => switchAccount(v))) : null,
    on('agents.mark.important', it('star', v.important ? 'Unmark important' : 'Mark important', () => act('agents.mark.important', { convs: v.id }, [v]))),
    on('agents.mark.open', it('flag', v.open ? 'Mark done' : 'Mark open', () => act('agents.mark.open', { convs: v.id }, [v]))),
    on('agents.move', it('move', 'Move to project…', () => moveTo([v])))].filter(Boolean)), null, 'answer sheet'));
}

// The keyboard: the page fits the visual viewport, so the composer stays
// above it (a phone's browser may only shrink the visual viewport).
const vv = window.visualViewport;
if (vv) {
  const fit = () => {
    const r = document.documentElement.style;
    r.setProperty('--vvh', vv.height + 'px');
    r.setProperty('--vvt', vv.offsetTop + 'px');
    const a = document.activeElement;
    document.body.classList.toggle('kb', !!a && a.matches('textarea, input') && innerHeight - vv.height > 120);
  };
  vv.addEventListener('resize', fit);
  vv.addEventListener('scroll', fit);
  addEventListener('focusout', () => setTimeout(fit, 50));
}
// While the conversation works, its transcript grows between events.
setInterval(() => { const v = C && S.route.view === 'chat' && !document.hidden && convOf(C.id); if (v && (v.state === 'working' || v.state === 'starting')) refresh(); }, 4000);

export default {
  route: chatRoute,
  head: () => { if (!C || C.id !== S.route.id) open(S.route.id); return C.head; },
  panel: () => true,
  panelBody: () => {
    if (!C || C.id !== S.route.id) open(S.route.id);
    // #/c/<id>?quote=<text> (Reply about this, changes.js) prefills the composer once.
    const qt = S.route.qs && S.route.qs.get('quote');
    if (qt && C.quoted !== qt && !READONLY) { C.quoted = qt; C.ta.value = (C.ta.value ? C.ta.value + '\n' : '') + qt; history.replaceState(null, '', '#/c/' + encodeURIComponent(C.id)); requestAnimationFrame(() => { grow(); C.ta.focus(); }); } else if (!qt) C.quoted = '';
    if (!C.el.isConnected) requestAnimationFrame(() => { if (C.stick) bottom(); refresh(); });
    drawHead();
    return C.el;
  },
  onEvent: (kind) => { if (kind === 'changed' && C) { clearTimeout(liveT); liveT = setTimeout(refresh, 250); } },
};
