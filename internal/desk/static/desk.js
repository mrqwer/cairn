// cairn-desk UI: vanilla JS, no build step. All user/agent text goes in
// through textContent (never innerHTML).
'use strict';
(() => {
  const csrf = document.querySelector('meta[name="csrf"]').content;
  const view = document.getElementById('view');
  let es = null; // the open chat's EventSource
  let pending = 0; // approvals waiting in the open chat
  let unread = 0; // hub inbox updates not seen yet
  let inboxUI = null; // the mounted hub inbox
  let refresh = 0; // timer of the open conversation list
  const sentTo = new Map(); // conversation -> the message typed into its terminal, until it is in the history
  let carry = ''; // a message that could not be sent, for the chat opened next
  let agentPick = null; // the Hub screen's project and tool selects (Start review, Start work)

  // BEGIN text-safety (run by TestDeskJSTextSafety)
  // Control, bidi and invisible characters (newline and tab excepted): a
  // prompt-injected agent could make a command read differently from what
  // runs (Trojan Source).
  // eslint-disable-next-line no-control-regex
  const BAD = /[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u200b-\u200f\u2028\u2029\u202a-\u202e\u2060-\u2069\ufeff]/g;
  const str = (s) => String(s === undefined || s === null ? '' : s);
  // clean drops them (chat text, names).
  function clean(s) { return str(s).replace(BAD, ''); }
  // shown spells them out as \uXXXX (commands and tool input: the person
  // sees exactly what is there).
  function shown(s) { return str(s).replace(BAD, (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0')); }
  // command is the raw command of a tool call (Bash's or codex's), or null.
  function command(input) {
    const c = input && input.command;
    if (typeof c === 'string') return c;
    if (Array.isArray(c) && c.every((x) => typeof x === 'string')) return c.join(' ');
    return null;
  }
  // jsonParts splits JSON text into indented [class, text] parts. The text may
  // be cut short. lines: a string of several lines shows as such ('text').
  function jsonParts(text, lines) {
    const toks = str(text).match(/"(?:[^"\\]|\\[^])*"?|[{}[\],:]|[^\s{}[\],:"]+/g) || [];
    const out = [];
    let depth = 0;
    // A 'text' part is a block of its own: no comma or line break after it.
    const block = () => out.length > 0 && out[out.length - 1][0] === 'text';
    const nl = () => out.push(['', (block() ? '' : '\n') + '  '.repeat(Math.min(depth, 40))]);
    toks.forEach((t, i) => {
      if (t === '{' || t === '[') {
        out.push(['p', t]);
        depth++;
        if (toks[i + 1] !== '}' && toks[i + 1] !== ']') nl();
      } else if (t === '}' || t === ']') {
        depth = Math.max(0, depth - 1);
        if (toks[i - 1] !== '{' && toks[i - 1] !== '[') nl();
        out.push(['p', t]);
      } else if (t === ',') {
        if (!block()) out.push(['p', t]);
        nl();
      } else if (t === ':') out.push(['p', ': ']);
      else if (t[0] === '"') {
        let v = null;
        try { v = JSON.parse(t); } catch (_) { try { v = JSON.parse(t + '"'); } catch (__) { /* cut inside an escape */ } }
        const key = toks[i + 1] === ':';
        if (lines && !key && v !== null && v.includes('\n')) out.push(['text', shown(v.replace(/\r\n/g, '\n'))]);
        else out.push([key ? 'key' : 'str', shown(v === null ? t : JSON.stringify(v))]);
      } else out.push([/^-?\d/.test(t) ? 'num' : 'lit', shown(t)]);
    });
    return out;
  }
  function isJSON(s) {
    if (!/^\s*[{[]/.test(s)) return false;
    try { JSON.parse(s); return true; } catch (_) { return false; }
  }
  // END text-safety

  function h(tag, attrs, ...kids) {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v === undefined || v === null || v === false) continue;
      if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
      else if (k === 'class') el.className = v;
      else el.setAttribute(k, v === true ? '' : clean(v));
    }
    for (const k of kids.flat()) {
      if (k === null || k === undefined || k === false) continue;
      el.append(k instanceof Node ? k : document.createTextNode(clean(k)));
    }
    return el;
  }

  async function api(method, path, body) {
    const opt = { method, headers: {}, credentials: 'same-origin' };
    if (method !== 'GET') {
      opt.headers['X-Cairn-Csrf'] = csrf;
      if (body !== undefined) {
        opt.headers['Content-Type'] = 'application/json';
        opt.body = JSON.stringify(body);
      }
    }
    const r = await fetch(path, opt);
    if (r.status === 401) { location.reload(); throw new Error('signed out'); }
    const txt = await r.text();
    let data = null;
    try { data = txt ? JSON.parse(txt) : null; } catch (_) { data = null; }
    if (!r.ok) throw new Error((data && data.error) || txt || r.statusText);
    return data;
  }

  let toastTimer = 0;
  function say(msg) {
    const t = document.getElementById('toast');
    t.textContent = msg;
    t.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, 4000);
  }

  function setTitle() {
    const n = pending + unread;
    document.title = (n > 0 ? '(' + n + ') ' : '') + 'cairn-desk';
    const c = document.getElementById('hubcount');
    c.textContent = String(unread);
    c.hidden = unread === 0;
  }

  function setUnread(n) {
    unread = n || 0;
    setTitle();
  }

  // The badge counts on every tab, not only while the inbox is open.
  async function pollHub() {
    try { setUnread((await api('GET', '/api/hub/status')).unread); } catch (_) { /* shown in the Hub tab */ }
  }

  function tab(name) {
    for (const a of document.querySelectorAll('.tabs a')) {
      if (a.dataset.tab === name) a.setAttribute('aria-current', 'page');
      else a.removeAttribute('aria-current');
    }
  }

  function guard(fn) {
    return async (ev) => {
      if (ev && ev.preventDefault) ev.preventDefault();
      try { await fn(ev); } catch (e) { say(e.message); }
    };
  }

  // ---- Accounts (config folders of claude and codex) ----
  const accountName = (as, tool, dir) => {
    const a = as.find((x) => x.tool === tool && x.dir === dir);
    return a ? a.name : str(dir);
  };
  // accountSelect lists the accounts of the tool chosen in toolSel; hidden
  // while there is no choice. extra is an optional first entry (value '').
  function accountSelect(as, toolSel, extra) {
    const sel = h('select', { 'aria-label': 'Account' });
    const fill = () => {
      const mine = as.filter((a) => a.tool === toolSel.value && a.enabled);
      sel.replaceChildren(...(extra ? [h('option', { value: '' }, extra)] : []),
        ...mine.map((a) => h('option', { value: a.dir, title: a.dir, selected: !extra && a.default }, a.name)));
      sel.hidden = mine.length < 2;
    };
    toolSel.addEventListener('change', fill);
    fill();
    return sel;
  }

  // ---- Projects ----
  async function projects() {
    tab('projects');
    const ps = await api('GET', '/api/projects');
    const path = h('input', { type: 'text', class: 'grow mono', placeholder: 'C:\\code\\app or /home/me/app', 'aria-label': 'Folder path', required: true });
    const form = h('form', { class: 'row', onsubmit: guard(async () => {
      await api('POST', '/api/projects', { path: path.value });
      route();
    }) }, path, h('button', { class: 'btn primary' }, 'Add folder'));
    const list = h('ul', { class: 'list' });
    for (const p of ps) {
      list.append(h('li', {},
        h('div', { class: 'grow' }, h('a', { href: '#/p/' + p.id }, p.name), h('div', { class: 'muted small mono' }, p.path)),
        p.running ? h('span', { class: 'pill ok' }, p.running + ' running') : null,
        h('a', { class: 'btn sm', href: '#/p/' + p.id }, 'Open'),
        h('button', { class: 'btn sm danger', onclick: guard(async () => {
          if (!confirm('Remove ' + p.name + ' from cairn-desk? (The folder itself is not touched.)')) return;
          await api('DELETE', '/api/projects/' + p.id);
          route();
        }) }, 'Remove')));
    }
    view.replaceChildren(
      h('h1', {}, 'Projects'),
      h('div', { class: 'card' }, h('h2', {}, 'Add a project folder'), form),
      h('div', { class: 'card' }, ps.length ? list : h('p', { class: 'empty' }, 'No projects yet. Add a folder above.')));
  }

  function projectTabs(p, cur) {
    return h('div', {},
      h('h1', {}, p.name),
      h('p', { class: 'muted small mono' }, p.path),
      h('nav', { class: 'subtabs' },
        h('a', { href: '#/p/' + p.id, 'aria-current': cur === 'conv' ? 'page' : null }, 'Conversations'),
        h('a', { href: '#/b/' + p.id, 'aria-current': cur === 'board' ? 'page' : null }, 'Board')));
  }

  async function findProject(id) {
    const ps = await api('GET', '/api/projects');
    const p = ps.find((x) => x.id === id);
    if (!p) throw new Error('no such project');
    return p;
  }

  // ---- Conversations ----
  function ago(at) {
    const m = Math.floor((Date.now() - new Date(at)) / 60000);
    if (m < 1) return 'now';
    if (m < 60) return m + ' min ago';
    if (m < 60 * 24) return Math.floor(m / 60) + ' h ago';
    return Math.floor(m / 60 / 24) + ' d ago';
  }
  const places = { terminal: 'in terminal', background: 'in background' };
  function statePill(r) {
    if (!r.where) return null;
    const state = r.state === 'waiting' ? 'waiting for you' : r.state;
    const tone = r.state === 'waiting' ? ' warn' : r.state === 'working' ? ' ok' : '';
    return h('span', { class: 'pill' + tone }, [places[r.where], state].filter(Boolean).join(' · '));
  }
  // The same limits as in cairn: amber from 80 %, red from 95 %.
  function ctxPill(pct) {
    if (pct === undefined) return null;
    return h('span', { class: 'pill' + (pct >= 95 ? ' crit' : pct >= 80 ? ' warn' : ''), title: 'context window used' }, 'ctx ' + pct + '%');
  }

  async function project(id) {
    tab('projects');
    const p = await findProject(id);
    const [ss, accts] = await Promise.all([api('GET', '/api/projects/' + id + '/sessions'), api('GET', '/api/accounts')]);
    const start = async (tool, account, model) => {
      const s = await api('POST', '/api/projects/' + id + '/sessions', { tool, account, resume: '', model });
      location.hash = '#/c/' + s.key;
    };
    const tool = h('select', { 'aria-label': 'Tool' }, h('option', { value: 'claude' }, 'claude'), h('option', { value: 'codex' }, 'codex'));
    const model = h('input', { type: 'text', placeholder: 'model (optional)', 'aria-label': 'Model', class: 'mono' });
    const acct = accountSelect(accts, tool);
    const newForm = h('form', { class: 'row', onsubmit: guard(() => start(tool.value, acct.value, model.value)) },
      tool, acct, model, h('button', { class: 'btn primary' }, 'New conversation'));
    const rtool = h('select', { 'aria-label': 'Tool of the conversation' }, h('option', { value: 'claude' }, 'claude'), h('option', { value: 'codex' }, 'codex'));
    const rid = h('input', { type: 'text', class: 'grow mono', placeholder: 'session or thread id', 'aria-label': 'Conversation id', required: true });
    const racct = accountSelect(accts, rtool, 'find account');
    const resumeForm = h('form', { class: 'row', onsubmit: guard(() => { location.hash = pastHref(id, rtool.value, rid.value.trim(), racct.value); }) },
      rtool, racct, rid, h('button', { class: 'btn' }, 'Connect'));
    const label = (x) => x.tool + (x.account ? ' · ' + accountName(accts, x.tool, x.account) : '');
    const list = h('div', {});
    const show = (rows) => {
      list.replaceChildren(rows.length ? h('ul', { class: 'list' }, rows.map((r) => h('li', {},
        h('div', { class: 'grow' },
          h('a', { href: r.key ? '#/c/' + r.key : pastHref(id, r.tool, r.id, r.account) }, r.title || '(no prompt yet)'),
          h('div', { class: 'muted small mono' }, label(r) + (r.id ? ' · ' + r.id : ''))),
        statePill(r), ctxPill(r.ctx),
        h('span', { class: 'when muted small', title: new Date(r.at).toLocaleString() }, ago(r.at)))))
        : h('p', { class: 'empty' }, 'No conversations in this folder yet.'));
    };
    show(ss.conversations);
    view.replaceChildren(
      projectTabs(p, 'conv'),
      h('div', { class: 'card' }, h('h2', {}, 'Start'), newForm),
      h('div', { class: 'card' }, h('h2', {}, 'Connect'), resumeForm),
      h('div', { class: 'card' }, h('h2', {}, 'Conversations'), list));
    refresh = setInterval(async () => {
      if (document.hidden || !list.isConnected || list.contains(document.activeElement)) return;
      try { show((await api('GET', '/api/projects/' + id + '/sessions')).conversations); } catch (_) { /* the next one tries again */ }
    }, 10000);
  }

  // chatHead is the title of a conversation with its statuses below.
  function chatHead(accts, project, tool, account, title, action, ...statuses) {
    return h('div', { class: 'chathead' },
      h('div', { class: 'chattitle' },
        h('a', { href: '#/p/' + project, class: 'btn sm', 'aria-label': 'Back to the project', title: 'Back to the project' }, '←'), title, action),
      h('div', { class: 'chatstatus' }, h('span', { class: 'pill' }, tool),
        account ? h('span', { class: 'pill', title: account }, accountName(accts, tool, account)) : null, ...statuses));
  }

  // ---- Saved messages ----
  const pastHref = (project, tool, id, account) => '#/h/' + [project, tool, id, account || ''].map(encodeURIComponent).join('/');

  const jsonPre = (text, lines) => h('pre', { class: 'json' }, jsonParts(text, lines).map(([c, t]) => c ? h('span', { class: 'j-' + c }, t) : t));
  // fold is a closed block; its body is made when it is first opened.
  function fold(summary, body) {
    const d = h('details', { class: 'tool' }, h('summary', {}, summary));
    d.addEventListener('toggle', () => { if (d.open && d.children.length === 1) d.append(...[body()].flat().filter(Boolean)); });
    return d;
  }

  function pastMsg(m) {
    if (m.kind === 'text') return h('div', { class: 'msg ' + (m.role === 'user' ? 'user' : 'text') }, m.text);
    if (m.kind === 'compact') return h('details', { class: 'tool' }, h('summary', {}, '⟲ Context compacted, summary'), h('pre', {}, shown(m.text)));
    // A long input is cut, so it may not parse.
    const json = isJSON(m.text) || m.kind === 'tool_use' && /^\s*\{\s*"/.test(m.text);
    const d = fold((m.kind === 'tool_use' ? '⚙ ' : '↳ ') + (m.summary || 'tool'), () => json ? jsonPre(m.text, true) : h('pre', {}, shown(m.text)));
    d.dataset.key = m.at + m.kind + m.summary;
    return d;
  }

  // pastBlock is the saved part of a conversation at the top of log; older
  // pages come in on scrolling up. show(page) adds a page above the others.
  function pastBlock(log, url) {
    const more = h('button', { class: 'btn sm older', type: 'button', hidden: true }, 'Older messages');
    const box = h('div', { class: 'past' }, more);
    let prev = 0;
    let busy = false;
    const show = (page) => {
      const below = log.scrollHeight - log.scrollTop;
      more.after(...page.msgs.map(pastMsg));
      prev = page.prev;
      more.hidden = !prev;
      log.scrollTop = log.scrollHeight - below;
    };
    const older = guard(async () => {
      if (busy || !prev) return;
      busy = true;
      try { show(await api('GET', url + (url.includes('?') ? '&' : '?') + 'before=' + prev)); } finally { busy = false; }
    });
    // renew shows the newest page again, for a reader who is at the end.
    const atEnd = () => log.scrollHeight - log.scrollTop - log.clientHeight < 60;
    const renew = (page) => {
      log.querySelectorAll('.msg.shown').forEach((x) => x.remove()); // in the page now
      const open = new Set([...box.querySelectorAll('details[open]')].map((x) => x.dataset.key));
      box.replaceChildren(more);
      show(page);
      box.querySelectorAll('details').forEach((x) => { if (x.dataset.key && open.has(x.dataset.key)) x.open = true; });
      log.scrollTop = log.scrollHeight;
    };
    more.addEventListener('click', older);
    log.addEventListener('scroll', () => { if (log.scrollTop < 60) older(); });
    return { box, show, renew, atEnd };
  }

  // past shows a saved conversation; its process starts with the first message.
  async function past(project, tool, id, account) {
    tab('projects');
    const url = '/api/projects/' + encodeURIComponent(project) + '/history?' + new URLSearchParams({ tool, id, account });
    const [first, accts] = await Promise.all([api('GET', url), api('GET', '/api/accounts')]);
    if (first.running) { location.replace('#/c/' + first.running); return; }
    const log = h('div', { class: 'log', role: 'log' });
    const block = pastBlock(log, url);
    log.append(block.box);
    const pill = h('span', {});
    const warning = h('span', { class: 'grow' });
    const takeBtn = h('button', { class: 'btn', type: 'button' }, 'Take over');
    const warnRow = h('div', { class: 'row warnline small' }, warning, takeBtn);
    let place = '';
    let reply = false; // the terminal takes messages from here
    let busy = false;
    let size = first.size;
    const sentKey = tool + '/' + id;
    let sent = sentTo.get(sentKey) || null; // { text, after, sum, idle, lost }
    let sentNode = null;
    // A message typed into the terminal shows at once: claude may write it to
    // the history much later, after compacting for example.
    const sentNote = (text, ...more) => sentNode.querySelector('.sentnote').replaceChildren(text, ...more);
    const showSent = () => {
      sentNode = h('div', { class: 'msg user sending' }, sent.text, h('div', { class: 'sentnote small' }, 'Sent to the terminal'));
      log.append(sentNode);
      log.scrollTop = log.scrollHeight;
    };
    const endSent = () => { sent = null; sentTo.delete(sentKey); };
    const checkSent = (o) => {
      if (o.sent === 'seen') {
        sentNode.classList.remove('sending');
        sentNode.querySelector('.sentnote').remove();
        sentNode.classList.add('shown'); // the next page has it
        endSent();
        return;
      }
      sent.idle = o.state === 'idle' ? sent.idle + 1 : 0;
      const command = sent.text.startsWith('/');
      const lost = sent.idle >= 3;
      if (lost && !sent.lost) {
        if (command) sentNote('Sent to the terminal. Commands may not show here: look there.');
        else {
          sentNote('Not in the history. Look at the terminal before you send it again. ', h('button', { class: 'btn sm', type: 'button', onclick: () => {
            prompt.value = sent.text + (prompt.value ? '\n' + prompt.value : '');
            sentNode.remove();
            endSent();
            prompt.focus();
          } }, 'Put the text back'));
        }
      } else if (!lost) {
        sentNote(o.sent === 'queued' ? 'In the queue: claude is busy and takes it next'
          : o.state === 'waiting' ? 'Sent to the terminal, where claude waits for your answer'
            : o.state === 'working' ? 'Sent to the terminal: claude is busy and has not written it to the history yet' : 'Sent to the terminal');
      }
      sent.lost = lost;
    };
    // Open elsewhere: read only, and only an idle terminal can be taken over.
    const setOpen = (o) => {
      place = places[o.where] || '';
      reply = !!o.reply;
      pill.replaceChildren(place ? statePill(o) : h('span', { class: 'pill' }, 'saved'));
      warning.textContent = !place
        ? (o.fresh ? 'Changed less than a minute ago. If another program has it open, close it there before you continue here.' : '')
        : reply ? 'Open in a terminal with cairn-desk run: what you send is typed there. '
          + (o.state === 'waiting' ? 'It waits for your answer in the terminal.' : o.state === 'idle' ? '' : 'You can send when it is idle.')
        : 'Open ' + place + ', so you cannot write here. ' + (o.where !== 'terminal' ? 'Stop it there to continue here.'
          : o.state === 'idle' ? 'Close it there, or take it over.' : 'You can take it over when it is idle.');
      warnRow.hidden = !warning.textContent;
      takeBtn.hidden = o.where !== 'terminal';
      takeBtn.disabled = o.state !== 'idle';
      prompt.disabled = !!place && !reply;
      sendBtn.disabled = busy || !!(sent && !sent.lost) || !!place && !(reply && o.state === 'idle');
      if (!busy) sendBtn.textContent = reply ? 'Send' : 'Continue';
    };
    if (!first.found) log.append(h('div', { class: 'msg note' }, 'No saved messages found for this id in this project.'));
    const prompt = h('textarea', { rows: 2, placeholder: 'Message to continue (Ctrl+Enter to send)', 'aria-label': 'Message' });
    const sendBtn = h('button', { class: 'btn primary' }, 'Continue');
    const send = guard(async (ev) => {
      ev.preventDefault();
      const text = prompt.value.trim();
      if (!text || sendBtn.disabled) return;
      busy = sendBtn.disabled = true;
      if (reply) {
        try {
          const mark = await api('POST', '/api/projects/' + encodeURIComponent(project) + '/type', { tool, id, account: first.account || '', prompt: text });
          prompt.value = '';
          if (sentNode) sentNode.classList.add('shown'); // an earlier one that was given up
          sent = { text, after: mark.after, sum: mark.sum, idle: 0, lost: false };
          sentTo.set(sentKey, sent);
          showSent();
        } finally { busy = false; }
        return; // the next check enables the button again
      }
      sendBtn.textContent = 'Starting…';
      try {
        const s = await api('POST', '/api/projects/' + encodeURIComponent(project) + '/sessions', { tool, account: first.account || '', resume: id, model: '' });
        try { await api('POST', '/api/sessions/' + s.key + '/send', { prompt: text }); } catch (e) { carry = text; say(e.message); }
        location.replace('#/c/' + s.key);
      } finally { busy = false; sendBtn.disabled = !!place; sendBtn.textContent = 'Continue'; }
    });
    const reload = () => {
      carry = prompt.value;
      if (sent && !sent.text.startsWith('/')) carry = sent.text + (carry ? '\n' + carry : ''); // the terminal closed without taking it
      endSent();
      return route();
    };
    takeBtn.addEventListener('click', guard(async () => {
      if (!confirm('This ends claude in the terminal. Text typed there but not sent is lost. Take over?')) return;
      takeBtn.disabled = true;
      await api('POST', '/api/projects/' + encodeURIComponent(project) + '/takeover', { tool, id, account: first.account || '' });
      await reload();
    }));
    prompt.addEventListener('keydown', (e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) send(e); });
    view.replaceChildren(h('section', { class: 'chat' },
      chatHead(accts, project, tool, first.account, h('h1', {}, first.title || '(untitled)'), null,
        pill, h('span', { class: 'muted small mono' }, id)),
      log,
      warnRow,
      h('form', { class: 'composer', onsubmit: send }, prompt, sendBtn)));
    setOpen(first);
    if (carry) { prompt.value = carry; carry = ''; }
    block.show(first);
    log.scrollTop = log.scrollHeight;
    if (sent) showSent();
    prompt.focus();
    clearInterval(refresh);
    refresh = setInterval(async () => {
      if (document.hidden || !log.isConnected || busy) return;
      const asked = sent;
      try {
        const o = await api('GET', '/api/projects/' + encodeURIComponent(project) + '/open?' + new URLSearchParams({ tool, id, account: first.account || '', ...(asked ? { after: asked.after, sum: asked.sum } : {}) }));
        if (!log.isConnected || busy || asked !== sent) return;
        if (sent) checkSent(o);
        if (o.running || (place && !o.where)) { await reload(); return; } // closed there: show what it wrote last
        if (o.where) setOpen(o);
        if (o.size !== size && block.atEnd()) {
          const page = await api('GET', url);
          if (!log.isConnected) return;
          size = page.size;
          block.renew(page);
        }
      } catch (_) { /* the next one tries again */ }
    }, 3000);
  }

  // ---- Chat ----
  async function chat(key) {
    tab('projects');
    const [info, accts] = await Promise.all([api('GET', '/api/sessions/' + encodeURIComponent(key)), api('GET', '/api/accounts')]);
    const log = h('div', { class: 'log', role: 'log' });
    const title = h('h1', {}, info.title || 'New conversation');
    let titled = !!info.title;
    const status = h('span', { class: 'pill ok' }, 'running');
    const sid = h('span', { class: 'muted small mono' }, info.id || '');
    const prompt = h('textarea', { rows: info.draft ? 8 : 2, placeholder: 'Message (Ctrl+Enter to send)', 'aria-label': 'Message' });
    if (info.draft) prompt.value = info.draft; // Start review: read, edit, then send
    if (carry) { prompt.value = carry; carry = ''; }
    const sendBtn = h('button', { class: 'btn primary' }, 'Send');
    const stopBtn = h('button', { class: 'btn danger', type: 'button' }, 'Stop');
    const cards = new Map(); // approval id -> card
    pending = 0;
    setTitle();

    const send = guard(async () => {
      const text = prompt.value.trim();
      if (!text) return;
      sendBtn.disabled = true;
      try {
        await api('POST', '/api/sessions/' + key + '/send', { prompt: text });
        prompt.value = '';
      } finally { sendBtn.disabled = false; }
    });
    prompt.addEventListener('keydown', (e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) send(e); });
    stopBtn.addEventListener('click', guard(async () => {
      stopBtn.disabled = true;
      await api('POST', '/api/sessions/' + key + '/stop');
      location.hash = '#/p/' + info.project;
    }));

    function scroll() {
      const near = log.scrollHeight - log.scrollTop - log.clientHeight < 120;
      if (near) log.scrollTop = log.scrollHeight;
    }
    function json(v) { try { return JSON.stringify(v, null, 2); } catch (_) { return String(v); } }
    // A tool call's raw command in its own monospace block, then the whole
    // input; both with hidden characters spelled out.
    // An approval shows strict JSON (lines off): a text of several lines
    // could pass for other fields.
    function toolBody(input, lines) {
      const c = command(input);
      return [c === null ? null : h('pre', { class: 'cmd' }, shown(c)), jsonPre(json(input), lines)];
    }

    function approvalCard(e) {
      const btns = h('div', { class: 'row' });
      const state = h('span', { class: 'pill warn' }, 'waiting for you');
      const answer = (allow) => guard(async () => {
        for (const b of btns.querySelectorAll('button')) b.disabled = true;
        try { await api('POST', '/api/sessions/' + key + '/approve', { id: e.approval_id, allow }); }
        catch (err) { for (const b of btns.querySelectorAll('button')) b.disabled = false; throw err; }
      });
      btns.append(h('button', { class: 'btn primary sm', onclick: answer(true) }, 'Allow once'),
        h('button', { class: 'btn danger sm', onclick: answer(false) }, 'Deny'));
      const card = h('div', { class: 'approval' },
        h('div', { class: 'row' }, h('strong', {}, 'Approve ' + (e.tool || 'tool') + '?'), state),
        toolBody(e.input), btns);
      card._state = state; card._btns = btns;
      return card;
    }

    function render(e) {
      switch (e.kind) {
        case 'user':
          if (!titled) { title.textContent = e.text.slice(0, 80); titled = true; }
          log.append(h('div', { class: 'msg user' }, e.text)); break;
        case 'text': log.append(h('div', { class: 'msg text' }, e.text)); break;
        case 'tool': log.append(fold('⚙ ' + e.tool, () => toolBody(e.input, true))); break;
        case 'approval': {
          const c = approvalCard(e);
          cards.set(e.approval_id, c);
          log.append(c);
          pending++;
          break;
        }
        case 'approval-done': {
          const c = cards.get(e.approval_id);
          if (c) {
            c.classList.add('done');
            c._state.className = 'pill';
            c._state.textContent = e.text;
            c._btns.remove();
            cards.delete(e.approval_id);
            pending = Math.max(0, pending - 1);
          }
          break;
        }
        case 'error': log.append(h('div', { class: 'msg error' }, e.text)); break;
        case 'turn-end': log.append(h('div', { class: 'msg note' }, '— turn done')); break;
        case 'dropped': log.append(h('div', { class: 'msg note' }, '… ' + e.text + ' (the log keeps the newest)')); break;
        case 'exit':
          log.append(h('div', { class: 'msg note' }, 'process exited' + (e.text ? ': ' + e.text : '')));
          break;
      }
      if (e.session_id) sid.textContent = e.session_id;
      setTitle();
      scroll();
    }

    const pastURL = '/api/sessions/' + key + '/history';
    const saved = info.past ? await api('GET', pastURL).catch((e) => { say('Earlier messages: ' + e.message); return null; }) : null;
    const block = saved ? pastBlock(log, pastURL) : null;
    if (block) log.append(block.box, h('div', { class: 'msg note' }, '— continued here'));

    if (es) es.close();
    es = new EventSource('/api/sessions/' + key + '/events');
    es.onmessage = (m) => { try { render(JSON.parse(m.data)); } catch (_) { /* ignore a bad line */ } };
    es.addEventListener('end', () => {
      es.close(); es = null;
      status.className = 'pill'; status.textContent = 'ended';
      sendBtn.disabled = true; prompt.disabled = true;
      for (const c of cards.values()) c._btns.remove();
      if (sid.textContent) stopBtn.replaceWith(h('a', { class: 'btn', href: pastHref(info.project, info.tool, sid.textContent, info.account) }, 'Continue'));
    });
    es.onerror = () => { if (es && es.readyState === EventSource.CLOSED) say('Lost the conversation stream.'); };

    view.replaceChildren(h('section', { class: 'chat' },
      chatHead(accts, info.project, info.tool, info.account, title, stopBtn, status, sid),
      log,
      h('form', { class: 'composer', onsubmit: send }, prompt, sendBtn)));
    if (block) {
      block.show(saved);
      log.scrollTop = log.scrollHeight;
    }
    prompt.focus();
  }

  // ---- Board ----
  async function boardView(id) {
    tab('projects');
    const p = await findProject(id);
    const b = await api('GET', '/api/projects/' + id + '/board');
    const head = projectTabs(p, 'board');
    if (!b.available) {
      view.replaceChildren(head, h('div', { class: 'card' }, h('p', { class: 'empty' }, b.reason)));
      return;
    }
    const base = '/api/projects/' + id + '/board';
    const title = h('input', { type: 'text', class: 'grow', placeholder: 'New task', 'aria-label': 'Task title', required: true, maxlength: 200 });
    const add = h('form', { class: 'row', onsubmit: guard(async () => { await api('POST', base + '/tasks', { title: title.value }); route(); }) },
      title, h('button', { class: 'btn primary' }, 'Add'));
    const names = { todo: 'To do', doing: 'Doing', done: 'Done' };
    const cols = h('div', { class: 'cols' });
    for (const st of ['todo', 'doing', 'done']) {
      const col = h('div', { class: 'col' }, h('h3', {}, names[st]));
      for (const t of b.tasks.filter((x) => x.status === st)) {
        const moves = ['todo', 'doing', 'done'].filter((x) => x !== st).map((to) =>
          h('button', { class: 'btn sm', onclick: guard(async () => { await api('POST', base + '/tasks/' + t.id, { status: to }); route(); }) }, '→ ' + names[to]));
        col.append(h('div', { class: 'task' },
          h('div', {}, h('span', { class: 'muted mono small' }, '#' + t.id + ' '), t.title),
          h('div', { class: 'row' }, moves, h('span', { class: 'grow' }),
            h('button', { class: 'btn sm danger', 'aria-label': 'Delete task ' + t.id, onclick: guard(async () => { await api('DELETE', base + '/tasks/' + t.id); route(); }) }, 'Delete'))));
      }
      cols.append(col);
    }
    const notes = h('textarea', { rows: 12, class: 'mono', 'aria-label': 'Notes' });
    notes.value = b.notes || '';
    const saveNotes = h('button', { class: 'btn', onclick: guard(async () => { await api('PUT', base + '/notes', { notes: notes.value }); say('Notes saved'); }) }, 'Save notes');
    view.replaceChildren(head,
      h('div', { class: 'card' }, add),
      h('div', { class: 'card' }, cols),
      h('div', { class: 'card' }, h('h2', {}, 'Notes'), notes, h('div', { class: 'row' }, saveNotes)));
  }

  // ---- Hub ----
  async function hub(open) {
    tab('hub');
    const st = await api('GET', '/api/hub/status');
    if (!st.joined) { hubJoin(st); return; }
    const box = h('div', { class: 'card', id: 'hub' });
    view.replaceChildren(h('h1', {}, 'Hub'), box, await reviewCard(open));
    inboxUI = window.cairnInbox.mount(box, '/api/hub', { headers: { 'X-Cairn-Csrf': csrf }, onUnread: setUnread, onStartWork: startWork });
    if (/^\d+$/.test(open || '')) inboxUI.open(open);
  }

  function hubJoin(st) {
    const url = h('input', { type: 'text', class: 'mono', required: true, placeholder: 'https://hub.work.example:8740', 'aria-label': 'Hub URL' });
    const code = h('input', { type: 'text', class: 'mono', required: true, placeholder: 'ABCDE-FGHIJ', 'aria-label': 'Join code', autocomplete: 'off' });
    const form = h('form', { onsubmit: guard(async () => {
      const r = await api('POST', '/api/hub/join', { url: url.value, code: code.value });
      say('Joined as ' + r.member + (r.role ? ' (' + r.role + ')' : '') + (r.warning ? ' — ' + r.warning : ''));
      route();
    }) },
    h('label', { class: 'field' }, h('span', { class: 'small muted' }, 'Hub URL'), url),
    h('label', { class: 'field' }, h('span', { class: 'small muted' }, 'Join code (from whoever runs `hub invite`)'), code),
    h('button', { class: 'btn primary' }, 'Join'));
    view.replaceChildren(h('h1', {}, 'Hub'), h('div', { class: 'card' },
      h('h2', {}, 'Join a team hub'),
      h('p', { class: 'muted small' }, 'Handoffs between you and your teammates: specs, bugs, verify requests. Your agents only draft; you send, accept and decide.'),
      form));
  }

  // Start work on a completed handoff (the inbox's button): a board task and a
  // conversation in the chosen project whose message holds the build prompt.
  async function startWork(v) {
    if (!agentPick) throw new Error('Add a project first: Start work opens a conversation in one.');
    const s = await api('POST', '/api/projects/' + agentPick.proj.value + '/work', { tool: agentPick.tool.value, account: agentPick.acct.value, handoff: v.id });
    say(s.task ? 'Board task #' + s.task.id + ' added' : 'No board task: ' + (s.task_error || 'board unavailable'));
    location.hash = '#/c/' + s.key;
  }

  // Agent first pass: the person starts their own agent on a handoff.
  async function reviewCard(open) {
    agentPick = null;
    const [ps, accts, hs] = await Promise.all([api('GET', '/api/projects'), api('GET', '/api/accounts'), api('GET', '/api/hub/handoffs?filter=inbox').catch(() => [])]);
    if (!ps.length) return h('div', { class: 'card' }, h('p', { class: 'empty' }, 'Add a project to have your agent review handoffs in it.'));
    const list = h('datalist', { id: 'desk-handoffs' }, (hs || []).map((v) => h('option', { value: v.id }, '#' + v.id + ' ' + v.title)));
    const id = h('input', { type: 'text', class: 'mono', required: true, list: 'desk-handoffs', placeholder: 'id', 'aria-label': 'Handoff id', size: 6, value: /^\d+$/.test(open || '') ? open : null });
    const proj = h('select', { 'aria-label': 'Project' }, ps.map((p) => h('option', { value: p.id }, p.name)));
    const tool = h('select', { 'aria-label': 'Tool' }, h('option', { value: 'claude' }, 'claude'), h('option', { value: 'codex' }, 'codex'));
    const acct = accountSelect(accts, tool);
    agentPick = { proj, tool, acct };
    const form = h('form', { class: 'row', onsubmit: guard(async () => {
      const s = await api('POST', '/api/projects/' + proj.value + '/review', { tool: tool.value, account: acct.value, handoff: id.value });
      location.hash = '#/c/' + s.key;
    }) }, id, list, proj, tool, acct, h('button', { class: 'btn' }, 'Start review'));
    return h('div', { class: 'card' }, h('h2', {}, 'Agent first pass'),
      h('p', { class: 'muted small' }, 'Opens a conversation in the project with a prompt asking your agent to check the handoff against your code with the handoff tools. You read the prompt and send it. Start work on a completed handoff uses the same project, tool and account.'),
      form);
  }

  // ---- Settings ----
  // accountGroup is one tool's folders in the Accounts section.
  function accountGroup(accts, tool, env) {
    const list = h('ul', { class: 'list' }, accts.filter((a) => a.tool === tool).map((a) => h('li', {},
      h('input', { type: 'checkbox', checked: a.enabled, 'aria-label': 'Use ' + a.tool + ' ' + a.name, onchange: async (ev) => {
        try { await api('POST', '/api/accounts/enable', { tool: a.tool, dir: a.dir, enabled: ev.target.checked }); } catch (e) { say(e.message); }
        route();
      } }),
      h('div', { class: 'grow' }, a.name, h('div', { class: 'muted small mono' }, a.dir)),
      a.default ? h('span', { class: 'pill ok' }, 'default') : null,
      a.enabled && !a.default ? h('button', { class: 'btn sm', onclick: guard(async () => {
        await api('POST', '/api/accounts/default', { tool: a.tool, dir: a.dir });
        route();
      }) }, 'Make default') : null,
      a.builtin ? null : h('button', { class: 'btn sm danger', onclick: guard(async () => {
        if (!confirm('Remove ' + a.name + ' from cairn-desk? (The folder itself is not touched.)')) return;
        await api('POST', '/api/accounts/remove', { tool: a.tool, dir: a.dir });
        route();
      }) }, 'Remove'))));
    return h('div', { class: 'acctgroup' }, h('h3', {}, tool, h('span', { class: 'muted small mono' }, ' ' + env)), list);
  }

  function accountsCard(accts) {
    const tool = h('select', { 'aria-label': 'Tool' }, h('option', { value: 'claude' }, 'claude'), h('option', { value: 'codex' }, 'codex'));
    const dir = h('input', { type: 'text', class: 'grow mono', required: true, placeholder: '~/.claude-work or ~/.codex-work', 'aria-label': 'Config folder' });
    const name = h('input', { type: 'text', placeholder: 'name (optional)', 'aria-label': 'Account name', maxlength: 40 });
    // The folder's own name picks the tool; the person can still change it.
    dir.addEventListener('input', () => {
      const m = /(claude|codex)[^\\/]*[\\/]*$/i.exec(dir.value.trim());
      if (m) tool.value = m[1].toLowerCase();
    });
    const form = h('form', { class: 'row acctadd', onsubmit: guard(async () => {
      await api('POST', '/api/accounts', { tool: tool.value, dir: dir.value, name: name.value });
      route();
    }) }, tool, dir, name, h('button', { class: 'btn primary' }, 'Add folder'));
    return h('div', { class: 'card' }, h('h2', {}, 'Accounts'),
      h('p', { class: 'muted small' }, 'Config folders, each with its own login. Add as many as you use: their conversations are listed in every project, and you choose one when you start a conversation. Clear the box of a folder to leave it out.'),
      accountGroup(accts, 'claude', 'CLAUDE_CONFIG_DIR'), accountGroup(accts, 'codex', 'CODEX_HOME'), form);
  }

  async function settings() {
    tab('settings');
    const [s, accts] = await Promise.all([api('GET', '/api/settings'), api('GET', '/api/accounts')]);
    const digest = h('input', { type: 'text', class: 'mono', value: s.hub.digest, placeholder: '09:00,14:00', 'aria-label': 'Digest times' });
    const quiet = h('input', { type: 'text', class: 'mono', value: s.hub.quiet, placeholder: '19:00-09:00', 'aria-label': 'Quiet hours' });
    const mode = h('select', { 'aria-label': 'Default mode' },
      [['facts-auto', 'facts-auto: agents settle facts'], ['review', 'review: I send every agent reply'], ['manual', 'manual: agents only draft']]
        .map(([v, l]) => h('option', { value: v, selected: v === s.hub.mode }, l)));
    const form = h('form', { onsubmit: guard(async () => {
      await api('PUT', '/api/settings', { hub: { digest: digest.value, quiet: quiet.value, mode: mode.value } });
      say('Settings saved');
    }) },
    h('label', { class: 'field' }, h('span', { class: 'small muted' }, 'Digest times (HH:MM, comma-separated; empty = no digest)'), digest),
    h('label', { class: 'field' }, h('span', { class: 'small muted' }, 'Quiet hours (HH:MM-HH:MM; empty = none)'), quiet),
    h('label', { class: 'field' }, h('span', { class: 'small muted' }, 'Mode for handoffs your agent drafted'), mode),
    h('button', { class: 'btn primary' }, 'Save'));
    view.replaceChildren(h('h1', {}, 'Settings'), accountsCard(accts), h('div', { class: 'card' },
      h('h2', {}, 'Hub'),
      h('p', { class: 'muted small' }, 'At once only when you block someone: a point needs you, a final call, a new handoff due within a day. The rest comes in the digest. Quiet hours hold even those.'),
      form));
  }

  async function route() {
    if (es && !location.hash.startsWith('#/c/')) { es.close(); es = null; }
    if (inboxUI) { inboxUI.unmount(); inboxUI = null; }
    clearInterval(refresh);
    if (!location.hash.startsWith('#/c/')) { pending = 0; setTitle(); }
    const parts = (location.hash.replace(/^#\/?/, '') || '').split('/');
    try {
      switch (parts[0]) {
        case 'p': await project(decodeURIComponent(parts[1] || '')); break;
        case 'c': await chat(decodeURIComponent(parts[1] || '')); break;
        case 'h': await past(...[1, 2, 3, 4].map((i) => decodeURIComponent(parts[i] || ''))); break;
        case 'b': await boardView(decodeURIComponent(parts[1] || '')); break;
        case 'hub': await hub(decodeURIComponent(parts[1] || '')); break;
        case 'settings': await settings(); break;
        default: await projects();
      }
    } catch (e) {
      view.replaceChildren(h('div', { class: 'card' }, h('p', { class: 'err' }, e.message), h('a', { href: '#/' }, 'Back to projects')));
    }
  }
  window.addEventListener('hashchange', route);
  route();
  pollHub();
  setInterval(pollHub, 20000);
})();
