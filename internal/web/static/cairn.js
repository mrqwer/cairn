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
  // URL. Probes (fetch=1) and the no-script wait are never repeated.
  function fragURL(keepFetch) {
    var u = new URL(location.href);
    if (!keepFetch) { u.searchParams.delete('fetch'); }
    u.searchParams.delete('wait');
    u.searchParams.set('frag', 'main');
    return u.pathname + u.search;
  }

  function busyTyping() {
    var a = doc.activeElement;
    return !!a && (a.tagName === 'INPUT' || a.tagName === 'TEXTAREA' || a.tagName === 'SELECT' || a.isContentEditable);
  }

  // A page of an on-demand load (doctor, host, usage: fetch=1) shows a
  // result that only an explicit run replaces: it is never refreshed.
  function onDemand() { return new URL(location.href).searchParams.get('fetch') === '1'; }

  var inflight = false;
  function swap(keepFetch) {
    if (inflight || (!keepFetch && (busyTyping() || onDemand()))) { return; }
    inflight = true;
    fetch(fragURL(keepFetch), { credentials: 'same-origin', headers: { 'Accept': 'text/html' } })
      .then(function (r) { if (!r.ok) { throw new Error(String(r.status)); } return r.text(); })
      .then(function (text) {
        var cur = main();
        if (!cur || (busyTyping() && !keepFetch)) { return; }
        var next = new DOMParser().parseFromString(text, 'text/html').getElementById('main');
        if (!next) { return; }
        var help = cur.querySelector('#help');
        var helpOpen = !!help && help.open;
        var y = window.scrollY;
        next = doc.adoptNode(next);
        cur.replaceWith(next);
        reveal(next);
        var h = next.querySelector('#help');
        if (h && helpOpen) { h.open = true; }
        window.scrollTo(0, y);
      })
      .catch(function () { /* the next tick tries again */ })
      .then(function () { inflight = false; });
  }

  // A page sent while its data still loads asks for the rest at once.
  function finishLoading() {
    var m = main();
    if (m && m.getAttribute('aria-busy') === 'true') { swap(true); }
  }

  // Server-sent events say which screens changed; without them (or when
  // they fail) the fragment is polled every 10 s while the tab is visible.
  var pollEvery = 10000;
  var pollTimer = null;
  function startPolling() {
    if (pollTimer) { return; }
    pollTimer = setInterval(function () {
      if (doc.visibilityState === 'visible') { swap(false); }
    }, pollEvery);
  }

  function listen() {
    if (!window.EventSource) { startPolling(); return; }
    var es;
    try { es = new EventSource('/events'); } catch (e) { startPolling(); return; }
    es.addEventListener('changed', function (ev) {
      var m = main();
      var screens = String(ev.data || '').split(/[\s,]+/);
      if (m && (screens.indexOf(m.dataset.screen) >= 0 || screens.indexOf('*') >= 0)) { swap(false); }
    });
    es.addEventListener('error', function () {
      if (es.readyState === EventSource.CLOSED) { startPolling(); }
    });
    // A stream that never opens falls back as well.
    setTimeout(function () { if (es.readyState !== EventSource.OPEN) { es.close(); startPolling(); } }, pollEvery);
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

  function onKey(e) {
    if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || busyTyping()) { return; }
    var k = e.key;
    var nav = all('.navlist a[data-key]');
    if (/^[1-8]$/.test(k) && nav[+k - 1]) { location.href = nav[+k - 1].href; e.preventDefault(); return; }
    var links;
    switch (k) {
      case 'j': case 'ArrowDown': moveRow(1); break;
      case 'k': case 'ArrowUp': moveRow(-1); break;
      case 'g': links = rowLinks(); if (links.length) { links[0].focus(); } break;
      case 'G': links = rowLinks(); if (links.length) { links[links.length - 1].focus(); } break;
      case 'h': case 'Escape': follow('#main [data-back]'); break;
      case '[': tabStep(-1); break;
      case ']': tabStep(1); break;
      case '/':
        var q = doc.getElementById('q');
        if (q) { q.focus(); q.select(); }
        break;
      case 'r': if (!follow('#main [data-refresh]')) { swap(false); } break;
      case 'L': toggleLog(); break;
      case '?':
        var help = doc.getElementById('help');
        if (help) { help.open = !help.open; }
        break;
      default: return;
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
