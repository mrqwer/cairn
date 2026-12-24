// cairn hub inbox: shared by cairn web and cairn-desk. Vanilla JS, no build step.
//
//   window.cairnInbox.mount(el, apiBase, {headers, onUnread, onStartWork}) -> {refresh(), unmount()}
//   onStartWork(view): optional; shows Start work on completed handoffs you received (and open verify ones)
//
// apiBase is where the host mounted the inbox API (e.g. "/api/hub"). headers are added to every
// write (the host's CSRF header). onUnread(n) is called with the unread count (tab badge/title).
// Every piece of hub text is written by other members (or their agents): it goes in through
// text nodes only (never parsed as HTML), after control and bidi characters are dropped.
'use strict';
(() => {
  const TEMPLATE = '# Context\n\n\n# What is needed\n\n\n# Contract\nAPI, fields, errors:\n\n\n# Acceptance criteria\n- \n\n# Out of scope\n\n';
  const PERSON_OPS_HELP = 'Only people accept, decide, reject or cancel.';

  // clean drops C0/C1 controls (but newline and tab), DEL and bidi overrides.
  // eslint-disable-next-line no-control-regex
  const BAD = /[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u200e\u200f\u2028\u2029\u202a-\u202e\u2066-\u2069]/g;
  function clean(s) { return String(s === undefined || s === null ? '' : s).replace(BAD, ''); }

  function h(tag, attrs, ...kids) {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v === undefined || v === null || v === false) continue;
      if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
      else if (k === 'class') el.className = v;
      else el.setAttribute(k, v === true ? '' : String(v));
    }
    for (const k of kids.flat()) {
      if (k === null || k === undefined || k === false) continue;
      el.append(k instanceof Node ? k : document.createTextNode(clean(k)));
    }
    return el;
  }

  function ago(sec) {
    sec = Math.max(0, Math.floor(sec || 0));
    if (sec < 60) return sec + 's';
    if (sec < 3600) return Math.floor(sec / 60) + 'm';
    if (sec < 48 * 3600) return Math.floor(sec / 3600) + 'h';
    return Math.floor(sec / 86400) + 'd';
  }

  function day(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d)) return '';
    const p = (n) => String(n).padStart(2, '0');
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate());
  }

  function unresolved(v) { return (v.points || []).filter((p) => p.status !== 'resolved'); }
  function needsPerson(v) { return (v.points || []).filter((p) => p.status === 'needs-person'); }
  // forMe: needs-person points waiting on me: raised by my own agent, or by the other side's
  // person (notifypolicy.PointWaitsOn).
  function forMe(v, me) {
    if (me !== v.from && me !== v.receiver && v.receiver) return [];
    return needsPerson(v).filter((p) => p.by.agent === (p.by.member === me));
  }

  // Sort: due first (none last), then the longest waiting.
  function sortViews(vs) {
    const terminal = (v) => ['completed', 'rejected', 'canceled'].includes(v.state);
    return vs.slice().sort((a, b) => {
      if (terminal(a) !== terminal(b)) return terminal(a) ? 1 : -1;
      const da = a.due ? Date.parse(a.due) : Infinity, db = b.due ? Date.parse(b.due) : Infinity;
      if (da !== db) return da < db ? -1 : 1;
      return (b.waiting_for_seconds || 0) - (a.waiting_for_seconds || 0);
    });
  }

  function mount(root, apiBase, opts) {
    opts = opts || {};
    const base = String(apiBase || '').replace(/\/+$/, '');
    const st = { tab: 'inbox', me: '', role: '', joined: false, status: null, timer: null, view: null };
    root.replaceChildren();
    const wrap = h('div', { class: 'ci' });
    const tabs = h('nav', { class: 'ci-tabs', 'aria-label': 'Hub' });
    const bar = h('div', { class: 'ci-bar small' });
    const body = h('div', { class: 'ci-body' });
    wrap.append(tabs, bar, body);
    root.append(wrap);

    async function api(method, path, data) {
      const o = { method, headers: {}, credentials: 'same-origin' };
      if (method !== 'GET') {
        Object.assign(o.headers, opts.headers || {});
        if (data !== undefined) {
          o.headers['Content-Type'] = 'application/json';
          o.body = JSON.stringify(data);
        }
      }
      const r = await fetch(base + path, o);
      const txt = await r.text();
      let out = null;
      try { out = txt ? JSON.parse(txt) : null; } catch (_) { out = null; }
      if (!r.ok) {
        const err = new Error((out && out.error) || txt || r.statusText);
        err.status = r.status;
        throw err;
      }
      return out;
    }

    function flash(msg, bad) {
      const n = h('div', { class: 'ci-flash' + (bad ? ' ci-bad' : ''), role: bad ? 'alert' : 'status' }, msg);
      body.prepend(n);
      setTimeout(() => n.remove(), 6000);
    }

    // act runs a write and re-renders; errors (the hub's message) are shown, nothing is lost.
    async function act(fn, then) {
      try {
        const r = await fn();
        if (then) await then(r);
      } catch (e) {
        flash(e.message, true);
      }
    }

    function renderTabs() {
      const s = st.status || {};
      const tab = (id, label, n) => h('button', {
        class: 'ci-tab', type: 'button', 'aria-current': st.tab === id ? 'page' : null,
        onclick: () => { st.tab = id; st.view = null; render(); },
      }, label, n ? h('span', { class: 'ci-count' }, String(n)) : null);
      tabs.replaceChildren(
        tab('inbox', 'Inbox', s.unread), tab('mine', 'Mine'), tab('all', 'All'),
        tab('drafts', 'Drafts', s.drafts), tab('new', 'New handoff'));
      const parts = [];
      if (s.joined) parts.push(s.member + (s.role ? ' (' + s.role + ')' : ''));
      parts.push(s.connected ? 'connected' : 'not connected');
      bar.replaceChildren(h('span', { class: s.connected ? 'ci-ok' : 'ci-warn' }, parts.join(' · ')));
      if (s.error) bar.append(h('span', { class: 'ci-muted' }, ' · ' + s.error));
    }

    async function loadStatus() {
      try {
        st.status = await api('GET', '/status');
        st.joined = st.status.joined; st.me = st.status.member || ''; st.role = st.status.role || '';
        if (opts.onUnread) opts.onUnread(st.status.unread || 0);
      } catch (e) {
        st.status = { error: e.message };
      }
      renderTabs();
    }

    async function render() {
      renderTabs();
      body.replaceChildren(h('p', { class: 'ci-muted' }, 'Loading…'));
      try {
        if (!st.joined) {
          body.replaceChildren(h('div', { class: 'ci-card' },
            h('h3', null, 'Not joined to a hub'),
            h('p', null, 'Ask a teammate who runs the hub for a join code, then run: '),
            h('code', null, 'cairn hub join <url> <code>'),
            h('p', { class: 'ci-muted' }, '(cairn-desk hub join … in cairn-desk)')));
          return;
        }
        if (st.view) return await renderHandoff(st.view);
        if (st.tab === 'drafts') return await renderDrafts();
        if (st.tab === 'new') return renderNew();
        await renderList(st.tab);
        if (st.tab === 'inbox' && st.status && st.status.unread) {
          await api('POST', '/seen').catch(() => {});
          await loadStatus();
        }
      } catch (e) {
        body.replaceChildren(h('p', { class: 'ci-bad' }, e.message));
      }
    }

    function waitingBadge(v) {
      const mineN = forMe(v, st.me).length;
      if (!v.waiting_on && mineN) return h('span', { class: 'ci-badge ci-badge-me' }, mineN + ' decision' + (mineN > 1 ? 's' : '') + ' for you');
      if (!v.waiting_on) return null;
      const mine = v.waiting_on === st.me || v.waiting_on === st.role && !v.receiver;
      return h('span', { class: 'ci-badge' + (mine ? ' ci-badge-me' : '') },
        'waiting on ' + (v.waiting_on === st.me ? 'you' : v.waiting_on) + ' · ' + ago(v.waiting_for_seconds));
    }

    async function renderList(filter) {
      const vs = sortViews(await api('GET', '/handoffs?filter=' + encodeURIComponent(filter)) || []);
      if (!vs.length) {
        body.replaceChildren(h('p', { class: 'ci-muted' }, filter === 'inbox' ? 'Nothing waits on you.' : 'No handoffs.'));
        return;
      }
      body.replaceChildren(h('ul', { class: 'ci-list' }, vs.map((v) => {
        const open = unresolved(v).length, np = needsPerson(v).length;
        return h('li', null, h('button', { class: 'ci-row', type: 'button', onclick: () => { st.view = v.id; render(); } },
          h('span', { class: 'ci-row-top' },
            h('span', { class: 'ci-id' }, '#' + v.id), h('span', { class: 'ci-title' }, v.title),
            waitingBadge(v)),
          h('span', { class: 'ci-row-meta small' },
            h('span', { class: 'ci-chip' }, v.kind), h('span', { class: 'ci-chip ci-state-' + v.state }, v.state),
            v.ref ? h('span', { class: 'ci-chip' }, v.ref) : null,
            v.due ? h('span', { class: 'ci-chip' + (Date.parse(v.due) - Date.now() < 86400e3 ? ' ci-due-soon' : '') }, 'due ' + day(v.due)) : null,
            h('span', { class: 'ci-muted' }, v.from + ' → ' + (v.receiver || v.to)),
            open ? h('span', { class: 'ci-muted' }, open + ' open' + (np ? ', ' + np + ' need a person' : '')) : null)));
      })));
    }

    function side(v) {
      if (v.from === st.me) return 'sender';
      if (v.receiver ? v.receiver === st.me : (v.to === st.me || v.to === st.role)) return 'receiver';
      return '';
    }

    // Spec: escaped text; only markdown headings become headings.
    function specBlock(text) {
      const out = h('div', { class: 'ci-spec' });
      let para = [];
      const flush = () => { if (para.length) { out.append(h('div', { class: 'ci-pre' }, para.join('\n'))); para = []; } };
      for (const ln of clean(text).split('\n')) {
        const m = /^\s{0,3}(#{1,6})\s+(.*)$/.exec(ln);
        if (m) { flush(); out.append(h('h4', { class: 'ci-h' + m[1].length }, m[2])); } else para.push(ln);
      }
      flush();
      return out;
    }

    // post sends one message. An accept or decision carries the revision the person read
    // (msg.rev); when the spec changed since, the hub answers 409 and the page shows the new one.
    async function post(id, msg) {
      try {
        await api('POST', '/handoffs/' + encodeURIComponent(id) + '/messages', msg);
      } catch (e) {
        if (e.status === 409 && msg.rev) {
          await render();
          flash('Spec changed — re-read it (now shown) before you ' + msg.op + '. ' + e.message, true);
        } else {
          flash(e.message, true);
        }
        return;
      }
      await render();
    }

    function lastRev(v) { const r = v.revs || []; return r.length ? r[r.length - 1].n : 0; }

    function inputRow(placeholder, label, onsend) {
      const inp = h('input', { type: 'text', class: 'ci-grow', placeholder, 'aria-label': placeholder });
      return h('form', { class: 'ci-inline', onsubmit: (e) => { e.preventDefault(); if (inp.value.trim()) onsend(inp.value.trim()); } },
        inp, h('button', { class: 'ci-btn', type: 'submit' }, label));
    }

    function pointCard(v, p, canAct) {
      const by = p.by.member + (p.by.agent ? ' (agent)' : '');
      const card = h('div', { class: 'ci-point ci-p-' + p.status },
        h('div', { class: 'ci-row-top' },
          h('span', { class: 'ci-id' }, 'P' + p.id),
          h('span', { class: 'ci-chip' }, p.kind), h('span', { class: 'ci-chip' + (p.class === 'decision' ? ' ci-chip-dec' : '') }, p.class),
          h('span', { class: 'ci-chip ci-st-' + p.status }, p.status + (p.needs_call ? ' · needs call' : '')),
          h('span', { class: 'ci-muted small' }, by + ' · rev ' + p.rev)),
        h('div', { class: 'ci-pre' }, p.text),
        (p.evidence || []).length ? h('ul', { class: 'ci-ev small' }, p.evidence.map((e) =>
          h('li', null, h('code', null, e.ref || ''), e.note ? ' — ' + e.note : ''))) : null,
        p.resolution ? h('div', { class: 'ci-res small' }, 'Resolved: ', p.resolution) : null);
      if (canAct && p.status === 'resolved' && ['final-call', 'input-required'].includes(v.state)) {
        // Before accepting, a person may take a settled point back up (a spec revision stays
        // with the command line or an agent's draft).
        card.append(h('div', { class: 'ci-actions' }, h('button', { class: 'ci-btn', type: 'button', title: 'Open this point again: the final call waits until it is settled',
          onclick: () => post(v.id, { op: 'reopen', point: p.id }) }, 'Reopen')));
      }
      if (!canAct || p.status === 'resolved') return card;
      if (p.status === 'needs-person') {
        if ((p.options || []).length) {
          card.append(h('div', { class: 'ci-options' }, p.options.map((o, i) =>
            h('button', { class: 'ci-btn ci-opt', type: 'button', title: 'Decide: ' + clean(o),
              onclick: () => post(v.id, { op: 'decide', point: p.id, text: o, rev: lastRev(v) }) }, (i + 1) + '. ' + o))));
        }
        card.append(inputRow('Your decision…', 'Decide', (t) => post(v.id, { op: 'decide', point: p.id, text: t, rev: lastRev(v) })));
      } else {
        card.append(inputRow('Answer…', 'Answer', (t) => post(v.id, { op: 'answer', point: p.id, text: t })));
      }
      const btns = h('div', { class: 'ci-actions' });
      if (p.by.member === st.me) btns.append(h('button', { class: 'ci-btn', type: 'button', onclick: () => post(v.id, { op: 'resolve', point: p.id }) }, 'Resolve'));
      if (!p.needs_call) btns.append(h('button', { class: 'ci-btn', type: 'button', title: 'Escalate to a live call: it goes on the agenda',
        onclick: () => post(v.id, { op: 'call', point: p.id }) }, 'Needs call'));
      card.append(btns);
      return card;
    }

    function summary(v) {
      const np = needsPerson(v);
      const decisions = forMe(v, st.me).length;
      const mine = v.waiting_on === st.me || decisions > 0;
      const terminal = ['completed', 'rejected', 'canceled'].includes(v.state);
      let waiting = 'nobody: agents are working';
      if (terminal) waiting = 'nobody (closed)';
      else if (v.waiting_on) waiting = (v.waiting_on === st.me ? 'you' : v.waiting_on) + ' · ' + ago(v.waiting_for_seconds);
      else if (decisions) waiting = 'you (agents work on the other points)';
      return h('div', { class: 'ci-summary' + (mine ? ' ci-summary-me' : '') },
        h('div', null, h('b', null, 'State: '), v.state + (v.direct ? ' (direct)' : '') + ' · mode ' + v.mode),
        h('div', null, h('b', null, 'Waiting on: '), waiting),
        h('div', null, h('b', null, 'Open points: '), unresolved(v).length + ' · need a person: ' + np.length
          + ' · decisions for you: ' + decisions));
    }

    async function renderHandoff(id) {
      const v = await api('GET', '/handoffs/' + encodeURIComponent(id));
      const my = side(v);
      const terminal = ['completed', 'rejected', 'canceled'].includes(v.state);
      const revs = v.revs || [];
      const rev = revs[revs.length - 1] || { n: 0, spec: '', contract: '' };
      const out = [];
      out.push(h('button', { class: 'ci-link', type: 'button', onclick: () => { st.view = null; render(); } }, '← back'));
      out.push(h('h3', { class: 'ci-htitle' }, h('span', { class: 'ci-id' }, '#' + v.id), ' ', v.title));
      out.push(h('div', { class: 'ci-row-meta small' },
        h('span', { class: 'ci-chip' }, v.kind), v.ref ? h('span', { class: 'ci-chip' }, v.ref) : null,
        h('span', { class: 'ci-muted' }, v.from + ' → ' + (v.receiver || v.to)),
        v.parent ? h('button', { class: 'ci-link', type: 'button', onclick: () => { st.view = v.parent; render(); } }, 'parent #' + v.parent) : null,
        v.verify_by ? h('span', { class: 'ci-muted' }, 'verify by ' + v.verify_by) : null,
        v.due ? h('span', { class: 'ci-chip' }, 'due ' + day(v.due)) : null));
      out.push(summary(v));
      if ((v.warnings || []).length) out.push(h('ul', { class: 'ci-warnings small' }, v.warnings.map((w) => h('li', null, w))));

      if (!terminal && my) {
        const acts = h('div', { class: 'ci-actions ci-decide' });
        if (!v.receiver && my === 'receiver' && v.to === st.role) {
          // A role handoff nobody took: taking it makes it mine; then my agent may work on it.
          acts.append(h('button', { class: 'ci-btn ci-primary', type: 'button', title: 'Take this ' + v.to + ' handoff: it becomes yours, and your agent may work on it',
            onclick: () => post(v.id, { op: 'claim' }) }, 'Take it'));
        }
        if (v.state === 'final-call' && !(v.accepted || {})[st.me]) {
          acts.append(h('button', { class: 'ci-btn ci-primary', type: 'button', title: 'Accept revision ' + rev.n + ' of the spec (shown below)', onclick: () => post(v.id, { op: 'accept', rev: rev.n }) }, 'Accept rev ' + rev.n));
          const cond = h('input', { type: 'text', class: 'ci-grow', placeholder: 'Yes, if… (conditions QA will check)', 'aria-label': 'Conditions' });
          acts.append(h('form', { class: 'ci-inline ci-grow', onsubmit: (e) => { e.preventDefault(); if (cond.value.trim()) post(v.id, { op: 'accept', text: cond.value.trim(), rev: rev.n }); } },
            cond, h('button', { class: 'ci-btn', type: 'submit' }, 'Accept, if')));
        } else if (v.state === 'final-call') {
          acts.append(h('span', { class: 'ci-muted' }, 'You accepted; waiting for the other side.'));
        }
        const closeOp = my === 'sender' ? 'cancel' : 'reject';
        acts.append(h('button', { class: 'ci-btn ci-danger', type: 'button', onclick: () => {
          const why = window.prompt((closeOp === 'cancel' ? 'Cancel' : 'Reject') + ' this handoff. Reason (optional):', '');
          if (why !== null) post(v.id, { op: closeOp, text: why });
        } }, closeOp === 'cancel' ? 'Cancel handoff' : 'Reject'));
        out.push(acts);
      }

      // A verify handoff is worked while open: that work is the verification.
      if ((v.state === 'completed' || (v.kind === 'verify' && !terminal)) && opts.onStartWork && (v.receiver || v.to) === st.me) {
        // The program that mounted the inbox (cairn-desk) opens a conversation with the build prompt.
        out.push(h('div', { class: 'ci-actions' }, h('button', { class: 'ci-btn ci-primary', type: 'button',
          title: 'Add a board task and open a conversation whose message holds the final spec, contract, "yes, if" conditions and acceptance criteria; you send it',
          onclick: () => act(() => opts.onStartWork(v)) }, 'Start work')));
      }

      if ((v.agenda || []).length) {
        const text = 'Call agenda: #' + v.id + ' ' + clean(v.title) + '\n' + v.agenda.map((p) =>
          '- P' + p.id + ': ' + clean(p.text).replace(/\s+/g, ' ') +
          ((p.options || []).length ? '\n' + p.options.map((o, i) => '    ' + (i + 1) + '. ' + clean(o)).join('\n') : '')).join('\n');
        const ta = h('textarea', { class: 'ci-agenda', readonly: true, rows: Math.min(10, text.split('\n').length + 1), 'aria-label': 'Agenda' });
        ta.value = text;
        out.push(h('div', { class: 'ci-card' }, h('h4', null, 'Agenda for a call'), ta,
          h('button', { class: 'ci-btn', type: 'button', onclick: async () => {
            try { await navigator.clipboard.writeText(text); flash('Agenda copied'); } catch (_) { ta.select(); flash('Press Ctrl+C to copy'); }
          } }, 'Copy agenda')));
      }

      const pts = v.points || [];
      out.push(h('h4', null, 'Points (' + unresolved(v).length + ' open of ' + pts.length + ')'));
      const order = { 'needs-person': 0, open: 1, resolved: 2 };
      for (const p of pts.slice().sort((a, b) => order[a.status] - order[b.status] || a.id - b.id)) out.push(pointCard(v, p, !terminal && !!my));
      if (!terminal && my) {
        const kind = h('select', { 'aria-label': 'Point kind' }, ['question', 'objection', 'proposal'].map((k) => h('option', { value: k }, k)));
        const cls = h('select', { 'aria-label': 'Class' }, h('option', { value: 'fact' }, 'fact'), h('option', { value: 'decision' }, 'decision'));
        const txt = h('textarea', { rows: 2, placeholder: 'Raise a point…', 'aria-label': 'Point text' });
        const optsTa = h('textarea', { rows: 2, placeholder: 'Options, one per line (decisions)', 'aria-label': 'Options' });
        out.push(h('form', { class: 'ci-card ci-form', onsubmit: (e) => {
          e.preventDefault();
          if (!txt.value.trim()) return;
          const options = optsTa.value.split('\n').map((s) => s.trim()).filter(Boolean);
          post(v.id, { op: 'open', p_kind: kind.value, class: cls.value, text: txt.value.trim(), options: options.length ? options : undefined });
        } }, h('div', { class: 'ci-inline' }, kind, cls), txt, optsTa, h('button', { class: 'ci-btn', type: 'submit' }, 'Raise point')));
      }

      out.push(h('h4', null, 'Spec · rev ' + rev.n));
      out.push(specBlock(rev.spec));
      if (rev.contract) out.push(h('h4', null, 'Contract'), h('pre', { class: 'ci-contract' }, rev.contract));
      if ((v.conditions || []).length) out.push(h('h4', null, 'Conditions (yes, if)'), h('ul', null, v.conditions.map((c) => h('li', null, c))));
      const msgs = v.msgs || [];
      if (msgs.length) {
        out.push(h('details', { class: 'ci-thread' }, h('summary', null, 'Thread (' + msgs.length + ')'),
          h('ol', { class: 'small' }, msgs.map((m) => h('li', null,
            h('b', null, m.by.member + (m.by.agent ? ' (agent)' : '')), ' ', m.op, m.point ? ' P' + m.point : '',
            m.op === 'revise' ? ' → rev ' + m.rev : '', m.text && m.op !== 'revise' ? ': ' + m.text : '')))));
      }
      if (!terminal && !my) out.push(h('p', { class: 'ci-muted small' }, 'You are not a side of this handoff. ' + PERSON_OPS_HELP));
      body.replaceChildren(...out);
    }

    async function renderDrafts() {
      const ds = await api('GET', '/drafts') || [];
      if (!ds.length) {
        body.replaceChildren(h('p', { class: 'ci-muted' }, 'No drafts. Your agents leave drafts here (handoff_draft, replies in review mode); you send them.'));
        return;
      }
      // Every field the hub will receive is shown (empty ones as "-"): the person sends exactly
      // what they read; the send carries the draft's hash, so a file changed since is refused.
      const field = (name, val) => h('div', { class: 'ci-df small' }, h('span', { class: 'ci-muted' }, name + ': '),
        val === undefined || val === null || val === '' || val === false ? '-' : String(val));
      body.replaceChildren(h('ul', { class: 'ci-list' }, ds.map((d) => {
        let what;
        if (d.new) {
          const n = d.new;
          what = [h('div', null, h('b', null, 'New handoff: '), n.title),
            field('to', n.to), field('kind', n.kind), field('mode', n.mode || ((st.status && st.status.mode) || 'facts-auto') + ' (your default)'),
            field('direct', n.direct ? 'yes: the receiver only accepts' : 'no'), field('verify by', n.verify_by), field('parent', n.parent ? '#' + n.parent : ''),
            field('ref', n.ref), field('due', day(n.due)), field('max agent turns', n.max_agent_turns),
            h('h4', null, 'Spec'), specBlock(n.spec),
            h('h4', null, 'Contract'), n.contract ? h('pre', { class: 'ci-contract' }, n.contract) : h('p', { class: 'ci-muted small' }, 'none')];
        } else {
          const m = d.msg;
          const revise = m.op === 'revise';
          what = [h('div', null, h('b', null, 'Reply to #' + d.handoff_id + ': '), m.op),
            field('point', m.point ? 'P' + m.point : ''), field('class', m.class), field('point kind', m.p_kind),
            revise ? h('h4', null, 'New spec') : null,
            revise ? (m.text ? specBlock(m.text) : h('p', { class: 'ci-muted small' }, 'unchanged')) : (m.text ? null : field('text', '')),
            !revise && m.text ? h('div', { class: 'ci-pre' }, m.text) : null,
            (m.evidence || []).length ? h('ul', { class: 'ci-ev small' }, m.evidence.map((e) => h('li', null, h('code', null, e.ref), e.note ? ' — ' + e.note : ''))) : field('evidence', ''),
            (m.options || []).length ? h('ol', { class: 'small' }, m.options.map((o) => h('li', null, o))) : field('options', ''),
            revise || m.contract ? h('h4', null, revise ? 'New contract' : 'Contract') : null,
            m.contract ? h('pre', { class: 'ci-contract' }, m.contract) : (revise ? h('p', { class: 'ci-muted small' }, 'unchanged') : null)];
        }
        const send = h('button', { class: 'ci-btn ci-primary', type: 'button', disabled: d.sending ? true : null, onclick: () => {
          send.disabled = true; // one click, one send (the server refuses a second one too)
          act(() => api('POST', '/drafts/' + encodeURIComponent(d.id) + '/send', { hash: d.hash }),
            async (v) => { await loadStatus(); st.tab = 'mine'; st.view = v.id; render(); }).then(() => { send.disabled = false; });
        } }, d.sending ? 'Sending…' : 'Send');
        return h('li', { class: 'ci-card' }, ...what,
          d.note ? h('div', { class: 'ci-muted small' }, 'Agent note: ', d.note) : null,
          h('div', { class: 'ci-actions' }, send,
            h('button', { class: 'ci-btn ci-danger', type: 'button', onclick: () => {
              if (window.confirm('Delete this draft?')) act(() => api('DELETE', '/drafts/' + encodeURIComponent(d.id)), async () => { await loadStatus(); render(); });
            } }, 'Delete'),
            h('span', { class: 'ci-muted small' }, (d.author ? d.author + '\'s agent · ' : '') + day(d.created))));
      })));
    }

    function renderNew() {
      const f = (name, el, label) => h('label', { class: 'ci-field' }, h('span', { class: 'small ci-muted' }, label), el);
      const to = h('input', { type: 'text', required: true, list: 'ci-members', placeholder: 'member or role', name: 'to' });
      const title = h('input', { type: 'text', required: true, maxlength: 200, name: 'title' });
      const kind = h('select', { name: 'kind' }, ['spec', 'bug', 'verify'].map((k) => h('option', { value: k }, k)));
      const ref = h('input', { type: 'text', placeholder: 'SHOP-42', name: 'ref' });
      const due = h('input', { type: 'date', name: 'due' });
      const verify = h('input', { type: 'text', list: 'ci-members', placeholder: 'qa', name: 'verify_by' });
      const mode = h('select', { name: 'mode' },
        h('option', { value: 'facts-auto' }, 'facts-auto: agents settle facts'),
        h('option', { value: 'review' }, 'review: I send every agent reply'),
        h('option', { value: 'manual' }, 'manual: agents only draft'));
      if (st.status && st.status.mode) mode.value = st.status.mode;
      const direct = h('input', { type: 'checkbox', name: 'direct' });
      const spec = h('textarea', { rows: 16, required: true, class: 'ci-mono', name: 'spec' });
      spec.value = TEMPLATE;
      const contract = h('textarea', { rows: 5, class: 'ci-mono', placeholder: 'OpenAPI fragment, JSON Schema or plain text (optional)', name: 'contract' });
      const dl = h('datalist', { id: 'ci-members' });
      api('GET', '/members').then((ms) => {
        const names = new Set();
        for (const m of ms || []) { names.add(m.name); names.add(m.role); }
        names.delete(st.me);
        dl.replaceChildren(...[...names].sort().map((n) => h('option', { value: n })));
      }).catch(() => {});
      const form = h('form', { class: 'ci-card ci-form', onsubmit: (e) => {
        e.preventDefault();
        const nh = { to: to.value.trim(), title: title.value.trim(), kind: kind.value, spec: spec.value, mode: mode.value };
        if (contract.value.trim()) nh.contract = contract.value;
        if (ref.value.trim()) nh.ref = ref.value.trim();
        if (verify.value.trim()) nh.verify_by = verify.value.trim();
        if (direct.checked) nh.direct = true;
        if (due.value) {
          const [y, m, d] = due.value.split('-').map(Number);
          nh.due = new Date(y, m - 1, d).toISOString(); // local midnight, as the CLI's --due
        }
        act(() => api('POST', '/handoffs', nh), (v) => { st.tab = 'mine'; st.view = v.id; render(); });
      } },
      h('h3', null, 'New handoff'),
      h('p', { class: 'ci-muted small' }, 'One change per handoff. Fill every section; the receiver\'s agent checks it against their code.'),
      h('div', { class: 'ci-grid' }, f('to', to, 'To'), f('kind', kind, 'Kind'), f('ref', ref, 'Tracker ref'), f('due', due, 'Due'),
        f('verify', verify, 'Verify by'), f('mode', mode, 'Mode')),
      f('title', title, 'Title'),
      h('label', { class: 'ci-check' }, direct, ' Direct: no discussion, the receiver just accepts (or opens a point)'),
      f('spec', spec, 'Spec'), f('contract', contract, 'Contract'), dl,
      h('div', { class: 'ci-actions' }, h('button', { class: 'ci-btn ci-primary', type: 'submit' }, 'Send handoff')));
      body.replaceChildren(form);
    }

    let lastUnread = -1;
    async function poll() {
      await loadStatus();
      const n = (st.status && st.status.unread) || 0;
      if (n !== lastUnread && lastUnread !== -1 && !st.view && ['inbox', 'mine', 'all'].includes(st.tab)) render();
      lastUnread = n;
    }

    loadStatus().then(render);
    st.timer = setInterval(poll, 20000);
    return {
      refresh: () => loadStatus().then(render),
      open: (id) => { st.view = String(id); render(); },
      unmount: () => { clearInterval(st.timer); root.replaceChildren(); },
    };
  }

  window.cairnInbox = { mount, clean };
})();
