// cairn-desk UI: vanilla JS, no build step. All user/agent text goes in
// through textContent (never innerHTML).
'use strict';
(() => {
  const csrf = document.querySelector('meta[name="csrf"]').content;
  const view = document.getElementById('view');
  let es = null; // the open chat's EventSource
  let pending = 0;

  function h(tag, attrs, ...kids) {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v === undefined || v === null || v === false) continue;
      if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
      else if (k === 'class') el.className = v;
      else el.setAttribute(k, v === true ? '' : v);
    }
    for (const k of kids.flat()) {
      if (k === null || k === undefined || k === false) continue;
      el.append(k instanceof Node ? k : document.createTextNode(String(k)));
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
    document.title = (pending > 0 ? '(' + pending + ') ' : '') + 'cairn-desk';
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
  async function project(id) {
    tab('projects');
    const p = await findProject(id);
    const ss = await api('GET', '/api/projects/' + id + '/sessions');
    const start = async (tool, resume, model) => {
      const s = await api('POST', '/api/projects/' + id + '/sessions', { tool, resume: resume || '', model: model || '' });
      location.hash = '#/c/' + s.key;
    };
    const tool = h('select', { 'aria-label': 'Tool' }, h('option', { value: 'claude' }, 'claude'), h('option', { value: 'codex' }, 'codex'));
    const model = h('input', { type: 'text', placeholder: 'model (optional)', 'aria-label': 'Model', class: 'mono' });
    const newForm = h('form', { class: 'row', onsubmit: guard(() => start(tool.value, '', model.value)) },
      tool, model, h('button', { class: 'btn primary' }, 'New conversation'));
    const rtool = h('select', { 'aria-label': 'Tool to resume' }, h('option', { value: 'claude' }, 'claude'), h('option', { value: 'codex' }, 'codex'));
    const rid = h('input', { type: 'text', class: 'grow mono', placeholder: 'session or thread id', 'aria-label': 'Conversation id', required: true });
    const resumeForm = h('form', { class: 'row', onsubmit: guard(() => start(rtool.value, rid.value)) },
      rtool, rid, h('button', { class: 'btn' }, 'Resume by id'));
    const running = h('ul', { class: 'list' });
    for (const s of ss.running) {
      running.append(h('li', {},
        h('div', { class: 'grow' }, h('a', { href: '#/c/' + s.key }, s.title || '(no prompt yet)'),
          h('div', { class: 'muted small mono' }, s.tool + (s.id ? ' · ' + s.id : ''))),
        s.pending ? h('span', { class: 'pill warn' }, s.pending + ' waiting for you') : null,
        h('span', { class: 'pill' + (s.running ? ' ok' : '') }, s.running ? 'running' : 'ended'),
        h('a', { class: 'btn sm', href: '#/c/' + s.key }, 'Open')));
    }
    const resumeList = (rs) => {
      const ul = h('ul', { class: 'list' });
      for (const r of rs) {
        ul.append(h('li', {},
          h('div', { class: 'grow' }, r.title || '(untitled)', h('div', { class: 'muted small mono' }, r.tool + ' · ' + r.id)),
          h('button', { class: 'btn sm', onclick: guard(() => start(r.tool, r.id)) }, 'Resume')));
      }
      return ul;
    };
    const recent = resumeList(ss.recent || []);
    const hist = ss.history || [];
    view.replaceChildren(
      projectTabs(p, 'conv'),
      h('div', { class: 'card' }, h('h2', {}, 'Start'), newForm, resumeForm),
      h('div', { class: 'card' }, h('h2', {}, 'This run'), ss.running.length ? running : h('p', { class: 'empty' }, 'No conversations in this run.')),
      h('div', { class: 'card' }, h('h2', {}, 'Recent'), (ss.recent || []).length ? recent : h('p', { class: 'empty' }, 'Nothing to resume yet.')),
      hist.length ? h('div', { class: 'card' }, h('h2', {}, 'Earlier in claude / codex'), resumeList(hist)) : null);
  }

  // ---- Chat ----
  async function chat(key) {
    tab('projects');
    const info = await api('GET', '/api/sessions/' + encodeURIComponent(key));
    const log = h('div', { class: 'log', role: 'log' });
    const status = h('span', { class: 'pill ok' }, 'running');
    const sid = h('span', { class: 'muted small mono' }, info.id || '');
    const prompt = h('textarea', { rows: 2, placeholder: 'Message (Ctrl+Enter to send)', 'aria-label': 'Message' });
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
        h('pre', {}, json(e.input)), btns);
      card._state = state; card._btns = btns;
      return card;
    }

    function render(e) {
      switch (e.kind) {
        case 'user': log.append(h('div', { class: 'msg user' }, e.text)); break;
        case 'text': log.append(h('div', { class: 'msg text' }, e.text)); break;
        case 'tool': log.append(h('details', { class: 'tool' }, h('summary', {}, '⚙ ' + e.tool), h('pre', {}, json(e.input)))); break;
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
        case 'exit':
          log.append(h('div', { class: 'msg note' }, 'process exited' + (e.text ? ': ' + e.text : '')));
          break;
      }
      if (e.session_id) sid.textContent = e.session_id;
      setTitle();
      scroll();
    }

    if (es) es.close();
    es = new EventSource('/api/sessions/' + key + '/events');
    es.onmessage = (m) => { try { render(JSON.parse(m.data)); } catch (_) { /* ignore a bad line */ } };
    es.addEventListener('end', () => {
      es.close(); es = null;
      status.className = 'pill'; status.textContent = 'ended';
      sendBtn.disabled = true; prompt.disabled = true;
      for (const c of cards.values()) c._btns.remove();
    });
    es.onerror = () => { if (es && es.readyState === EventSource.CLOSED) say('Lost the conversation stream.'); };

    view.replaceChildren(h('section', { class: 'chat' },
      h('div', { class: 'chathead' }, h('a', { href: '#/p/' + info.project, class: 'btn sm' }, '← ' + info.tool),
        status, sid, h('span', { class: 'grow' }), stopBtn),
      log,
      h('form', { class: 'composer', onsubmit: send }, prompt, sendBtn)));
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

  // ---- Hub (placeholder until the hub inbox lands) ----
  async function hub() {
    tab('hub');
    let st = { connected: false };
    try { st = await api('GET', '/api/hub/status'); } catch (_) { /* placeholder */ }
    view.replaceChildren(h('h1', {}, 'Hub'), h('div', { class: 'card', id: 'hub' },
      h('p', { class: 'empty' }, st.connected ? 'Connected.' : 'Not connected to a team hub yet. The hub inbox (handoffs, threads, contracts) appears here.')));
  }

  async function route() {
    if (es && !location.hash.startsWith('#/c/')) { es.close(); es = null; }
    if (!location.hash.startsWith('#/c/')) { pending = 0; setTitle(); }
    const parts = (location.hash.replace(/^#\/?/, '') || '').split('/');
    try {
      switch (parts[0]) {
        case 'p': await project(decodeURIComponent(parts[1] || '')); break;
        case 'c': await chat(decodeURIComponent(parts[1] || '')); break;
        case 'b': await boardView(decodeURIComponent(parts[1] || '')); break;
        case 'hub': await hub(); break;
        default: await projects();
      }
    } catch (e) {
      view.replaceChildren(h('div', { class: 'card' }, h('p', { class: 'err' }, e.message), h('a', { href: '#/' }, 'Back to projects')));
    }
  }
  window.addEventListener('hashchange', route);
  route();
})();
