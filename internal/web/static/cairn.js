// cairn web: keyboard shortcuts, the theme switch, copy buttons, the
// command log and live refresh of <main>. Every page works without it.
// No eval, no inline handlers, nothing from another origin.
'use strict';
(function () {
  var doc = document;
  var store = {
    get: function (k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
    set: function (k, v) { try { localStorage.setItem(k, v); } catch (e) { /* private mode */ } }
  };

  // Theme: auto (the system's), light or dark; kept per browser.
  var themes = ['auto', 'light', 'dark'];
  function applyTheme(t) {
    if (t === 'light' || t === 'dark') { doc.documentElement.setAttribute('data-theme', t); }
    else { doc.documentElement.removeAttribute('data-theme'); }
  }
  applyTheme(store.get('cairn.theme'));

  function main() { return doc.getElementById('main'); }

  // The command log: what was copied in this tab, newest last, at most 200.
  var maxLog = 200;
  function log(cls, text) {
    var out = doc.getElementById('termout');
    if (!out) { return; }
    var placeholder = out.querySelector('[data-placeholder]');
    if (placeholder) { placeholder.remove(); }
    var div = doc.createElement('div');
    div.className = cls;
    div.textContent = text;
    out.appendChild(div);
    while (out.children.length > maxLog) { out.removeChild(out.firstChild); }
    out.scrollTop = out.scrollHeight;
  }

  function toggleLog() {
    var term = doc.getElementById('term');
    var btn = doc.getElementById('termbtn');
    if (!term || !btn) { return; }
    term.classList.toggle('closed');
    btn.textContent = term.classList.contains('closed') ? btn.dataset.show : btn.dataset.hide;
    store.set('cairn.log', term.classList.contains('closed') ? 'closed' : 'open');
  }

  function copy(btn) {
    var code = btn.parentNode.querySelector('code');
    if (!code) { return; }
    var text = code.textContent;
    var out = doc.getElementById('termout');
    log('c', (out && out.dataset.showPrefix || '') + text);
    var term = doc.getElementById('term');
    if (term && term.classList.contains('closed')) { toggleLog(); }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        var was = btn.textContent;
        btn.textContent = btn.dataset.copied || was;
        setTimeout(function () { btn.textContent = was; }, 1500);
      }, function () { /* the command is in the log */ });
    }
  }

  // Controls that need script start hidden; show them once it runs.
  function reveal(root) {
    root.querySelectorAll('[data-copy][hidden]').forEach(function (b) { b.hidden = false; });
  }

  // Live refresh: <main> is swapped for the server's fragment of the same
  // URL. Probes (fetch=1) and the no-script wait are never repeated; a
  // swap no key asked for (live=1) runs no staleness check (spec §9).
  function fragURL(keepFetch, live) {
    var u = new URL(location.href);
    var m = main();
    if (!keepFetch) { u.searchParams.delete('fetch'); }
    u.searchParams.delete('wait');
    u.searchParams.set('frag', (m && m.dataset.frag) || 'main');
    if (live) { u.searchParams.set('live', '1'); }
    return u.pathname + u.search;
  }

  function busyTyping() {
    var a = doc.activeElement;
    return !!a && (a.tagName === 'INPUT' || a.tagName === 'TEXTAREA' || a.tagName === 'SELECT' || a.isContentEditable);
  }

  // A page of an on-demand load (doctor, host, usage: fetch=1) shows a
  // result that only an explicit run replaces, and an action's preview
  // (data-frozen) is what its confirmation runs: neither is refreshed.
  function onDemand() {
    var m = main();
    return new URL(location.href).searchParams.get('fetch') === '1' || !!(m && m.dataset.frozen);
  }

  // The focus inside <main> survives a swap: the element with the same
  // id, else the same action key, data key or link in the new <main>.
  function focusKey(el) {
    var m = main();
    if (!el || !m || el === m || !m.contains(el)) { return null; }
    if (el.id) { return '#' + CSS.escape(el.id); }
    var act = el.closest('[data-action-key]');
    if (act && el.matches('[data-copy]')) { return '[data-action-key="' + CSS.escape(act.dataset.actionKey) + '"] [data-copy]'; }
    if (el.dataset.key) { return '[data-key="' + CSS.escape(el.dataset.key) + '"]'; }
    var href = el.getAttribute('href');
    if (href) { return el.tagName.toLowerCase() + '[href="' + CSS.escape(href) + '"]'; }
    return null;
  }

  function refocus(next, key) {
    var el = key && next.querySelector(key);
    if (el) { el.focus({ preventScroll: true }); }
  }

  var inflight = false;
  function swap(keepFetch, live) {
    if (inflight || (!keepFetch && (busyTyping() || onDemand()))) { return; }
    inflight = true;
    fetch(fragURL(keepFetch, live), { credentials: 'same-origin', headers: { 'Accept': 'text/html' } })
      // A 404 with a <main> (an id that is gone, after a slow load) is
      // shown: it says why.
      .then(function (r) { if (!(r.ok || r.status === 404)) { throw new Error(String(r.status)); } return r.text(); })
      .then(function (text) {
        var cur = main();
        if (!cur || (busyTyping() && !keepFetch)) { dirty = true; return; }
        var next = new DOMParser().parseFromString(text, 'text/html').getElementById('main');
        if (!next) { return; }
        var help = cur.querySelector('#help');
        var helpOpen = !!help && help.open;
        var key = focusKey(doc.activeElement);
        var y = window.scrollY;
        next = doc.adoptNode(next);
        cur.replaceWith(next);
        reveal(next);
        var h = next.querySelector('#help');
        if (h && helpOpen) { h.open = true; }
        refocus(next, key);
        window.scrollTo(0, y);
      })
      .catch(function () {
        // The data stays, marked as of when it was loaded (spec §5.7);
        // the next tick tries again.
        var a = doc.getElementById('asof');
        if (a) { a.hidden = false; }
      })
      .then(function () { inflight = false; flush(); });
  }

  // A change that cannot be shown now (a swap in flight, a field with
  // focus, a hidden tab) is kept: one swap follows when it can.
  var dirty = false;
  function flush() {
    if (!dirty || inflight || busyTyping() || onDemand() || doc.visibilityState === 'hidden') { return; }
    dirty = false;
    swap(false, true);
  }

  // A page sent while its data still loads asks for the rest at once.
  function finishLoading() {
    var m = main();
    if (m && m.getAttribute('aria-busy') === 'true') { swap(true); }
  }

  // Server-sent events (/events) say which screens changed: data is a
  // JSON list of screen ids, never data, and the fragment is fetched
  // again through the same authenticated route. Whenever the stream has
  // not been open for 10 s (no EventSource, a server gone, a browser
  // still reconnecting, or "closed" when newer tabs took the server's
  // last stream) the fragment is polled every 10 s while the tab is
  // visible, until the stream opens again.
  var pollEvery = 10000;
  var pollTimer = null;
  function poll() {
    if (doc.visibilityState === 'visible') { swap(false, true); }
  }
  function startPolling() {
    if (pollTimer) { return; }
    poll();
    pollTimer = setInterval(poll, pollEvery);
  }
  function stopPolling() {
    if (pollTimer) { clearInterval(pollTimer); pollTimer = null; }
  }

  // A hidden tab keeps its stream without a screen, so it asks the
  // server for no tmux reads.
  function eventsURL(hidden) {
    var m = main();
    var q = new URLSearchParams();
    if (!hidden && m && m.dataset.screen) { q.set('screen', m.dataset.screen); }
    if (!hidden && doc.getElementById('detail')) { q.set('detail', '1'); }
    return '/events?' + q.toString();
  }

  var es = null;
  var lastOpen = 0;
  var evicted = false;
  function connect() {
    if (es) { es.close(); }
    lastOpen = Date.now();
    try { es = new EventSource(eventsURL(doc.visibilityState === 'hidden')); } catch (e) { es = null; startPolling(); return; }
    es.addEventListener('open', function () { lastOpen = Date.now(); stopPolling(); });
    es.addEventListener('changed', function (ev) {
      var screens;
      try { screens = JSON.parse(ev.data); } catch (e) { return; }
      var m = main();
      if (m && Array.isArray(screens) && screens.indexOf(m.dataset.screen) >= 0) { dirty = true; flush(); }
    });
    // A job page follows its job: "job" names the job that printed.
    es.addEventListener('job', function (ev) {
      var m = main();
      if (m && m.dataset.job && m.dataset.job === String(ev.data)) { dirty = true; flush(); }
    });
    es.addEventListener('closed', function () { evicted = true; es.close(); startPolling(); });
  }

  function listen() {
    if (!window.EventSource) { startPolling(); return; }
    connect();
    setInterval(function () {
      if (evicted) { return; }
      if (es && es.readyState === EventSource.OPEN) { lastOpen = Date.now(); stopPolling(); return; }
      if (Date.now() - lastOpen >= pollEvery) { startPolling(); }
    }, 1000);
    doc.addEventListener('visibilitychange', function () {
      if (evicted || !es) { flush(); return; }
      // Hidden: no screen interest. Visible: the screen again, and one
      // swap, since what only its screen watches went unseen meanwhile.
      if (doc.visibilityState === 'visible') { dirty = true; }
      connect();
      flush();
    });
    doc.addEventListener('focusout', function () { setTimeout(flush, 0); });
  }

  // Keys (spec §7), inactive while a text field has focus.
  function all(sel) { return Array.prototype.slice.call(doc.querySelectorAll(sel)); }
  function rowLinks() { return all('#main a.rowlink'); }

  function moveRow(delta) {
    var links = rowLinks();
    if (!links.length) { return; }
    var i = links.indexOf(doc.activeElement);
    if (i < 0) {
      i = links.findIndex(function (a) { return a.getAttribute('aria-current') === 'true'; });
      i = i < 0 ? (delta > 0 ? 0 : links.length - 1) : i + delta;
    } else {
      i += delta;
    }
    links[Math.max(0, Math.min(links.length - 1, i))].focus();
  }

  function tabStep(delta) {
    var tabs = all('#main .tabs a, #main .chips a');
    if (!tabs.length) { return; }
    var i = tabs.findIndex(function (a) {
      return a.getAttribute('aria-selected') === 'true' || a.getAttribute('aria-pressed') === 'true';
    });
    i = Math.max(0, Math.min(tabs.length - 1, (i < 0 ? 0 : i + delta)));
    location.href = tabs[i].href;
  }

  function follow(sel) {
    var a = doc.querySelector(sel);
    if (a) { location.href = a.href; return true; }
    return false;
  }

  function nav() { return all('.navlist a[data-key]'); }

  function helpOpen() { var h = doc.getElementById('help'); return h && h.open ? h : null; }

  // Back: help closes first, then the detail.
  function back() {
    var h = helpOpen();
    if (h) { h.open = false; return; }
    follow('#main [data-back]');
  }

  function scrollDetail(delta) {
    var d = doc.getElementById('detail');
    if (!d) { return; }
    d.scrollIntoView({ block: 'nearest' });
    window.scrollBy(0, delta * 80);
  }

  // The key table: each row is a row of view.WebKeys (TestJSKeysMatchView
  // reads the help labels) with the KeyboardEvent.key values it binds; run
  // null leaves the key to the browser. Each run returns false to let the
  // browser have the key after all.
  var keyTable = [
    { help: '1–8', keys: ['1', '2', '3', '4', '5', '6', '7', '8'], run: function (k) {
      var links = nav();
      if (!links[+k - 1]) { return false; }
      location.href = links[+k - 1].href;
    } },
    { help: 'j k ↑ ↓', keys: ['j', 'k', 'ArrowDown', 'ArrowUp'], run: function (k) {
      moveRow(k === 'j' || k === 'ArrowDown' ? 1 : -1);
    } },
    { help: 'g G', keys: ['g', 'G'], run: function (k) {
      var links = rowLinks();
      if (links.length) { links[k === 'g' ? 0 : links.length - 1].focus(); }
    } },
    { help: 'PgUp PgDn', keys: ['PageUp', 'PageDown'], run: null },
    { help: 'Enter', keys: ['Enter'], run: null },
    { help: 'Esc h', keys: ['Escape', 'h'], run: back },
    { help: 'J K', keys: ['J', 'K'], run: function (k) { scrollDetail(k === 'J' ? 1 : -1); } },
    { help: '[ ]', keys: ['[', ']'], run: function (k) { tabStep(k === '[' ? -1 : 1); } },
    { help: '/', keys: ['/'], run: function () {
      var q = doc.getElementById('q');
      if (q) { q.focus(); q.select(); }
    } },
    { help: 'r', keys: ['r'], run: function () { if (!follow('#main [data-refresh]')) { swap(false); } } },
    { help: 'L', keys: ['L'], run: function () { toggleLog(); } },
    { help: '?', keys: ['?'], run: function () {
      var help = doc.getElementById('help');
      if (help) { help.open = !help.open; }
    } },
    { help: 'q', keys: ['q'], run: back }
  ];
  var keyRun = {};
  keyTable.forEach(function (row) { row.keys.forEach(function (k) { keyRun[k] = row; }); });

  // A screen action's key opens its preview when the web runs it, else
  // shows its command as a click on Copy does.
  function actionKey(k) {
    var items = all('#main [data-action-key]').filter(function (li) { return li.dataset.actionKey === k; });
    var run = items.length && items[0].querySelector('a[data-run]');
    if (run) { location.href = run.href; return true; }
    var btn = items.length && items[0].querySelector('[data-copy]');
    if (!btn) { return false; }
    btn.focus();
    copy(btn);
    return true;
  }

  function onKey(e) {
    if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || busyTyping()) { return; }
    var row = keyRun[e.key];
    if (row) {
      if (!row.run || row.run(e.key, e) === false) { return; }
    } else if (!actionKey(e.key)) {
      return;
    }
    e.preventDefault();
  }

  function start() {
    var btn = doc.getElementById('theme');
    if (btn) {
      btn.hidden = false;
      btn.addEventListener('click', function () {
        var cur = store.get('cairn.theme') || 'auto';
        var next = themes[(themes.indexOf(cur) + 1) % themes.length];
        store.set('cairn.theme', next);
        applyTheme(next);
      });
    }
    var tb = doc.getElementById('termbtn');
    if (tb) {
      tb.hidden = false;
      tb.addEventListener('click', toggleLog);
      if (store.get('cairn.log') === 'closed') { toggleLog(); }
    }
    doc.addEventListener('click', function (e) {
      var b = e.target.closest && e.target.closest('[data-copy]');
      if (b) { copy(b); }
    });
    doc.addEventListener('keydown', onKey);
    reveal(doc);
    finishLoading();
    listen();
  }

  if (doc.readyState === 'loading') { doc.addEventListener('DOMContentLoaded', start); } else { start(); }
}());
