// Behaviour test of cairn.js's live refresh, run by TestJSLiveRefresh with
// node when it is installed: cairn.js runs in a vm context over a fake
// document, EventSource, fetch and clock. Usage: node live_refresh.js
// <cairn.js>. Exits non-zero with the failed check on stderr.
'use strict';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

const src = fs.readFileSync(process.argv[2], 'utf8');

function scenario(screen) {
  // The clock: timers run in order as advance moves it.
  let now = 1e12;
  let seq = 0;
  let timers = [];
  function addTimer(fn, ms, every) { const id = ++seq; timers.push({ id, at: now + Math.max(0, ms), fn, every }); return id; }
  function clear(id) { timers = timers.filter((t) => t.id !== id); }

  function listeners() {
    const ls = {};
    return {
      on(type, fn) { (ls[type] = ls[type] || []).push(fn); },
      emit(type, ev) { (ls[type] || []).slice().forEach((fn) => fn(ev || {})); },
    };
  }
  function el(tag, props) {
    const l = listeners();
    return Object.assign({
      tagName: tag, dataset: {}, hidden: false, id: '',
      getAttribute() { return null; }, setAttribute() {}, removeAttribute() {},
      querySelector() { return null; }, querySelectorAll() { return []; },
      contains(x) { return x === this; }, closest() { return null; }, matches() { return false; },
      addEventListener: l.on, replaceWith(next) { page.main = next; }, focus() {},
    }, props || {});
  }
  const asof = el('SPAN', { id: 'asof', hidden: true });
  const page = { main: el('MAIN', { id: 'main', dataset: { screen } }) };
  const body = el('BODY');
  const docL = listeners();
  const doc = {
    readyState: 'complete', visibilityState: 'visible', activeElement: body, body,
    documentElement: el('HTML'),
    getElementById(id) { return id === 'main' ? page.main : id === 'asof' ? asof : null; },
    querySelector() { return null; }, querySelectorAll() { return []; },
    addEventListener: docL.on, adoptNode(n) { return n; },
  };

  const streams = [];
  class EventSource {
    constructor(url) { this.url = url; this.readyState = 0; this.l = listeners(); streams.push(this); }
    addEventListener(type, fn) { this.l.on(type, fn); }
    close() { this.readyState = 2; }
    open() { this.readyState = 1; this.l.emit('open'); }
    send(type, data) { this.l.emit(type, { data }); }
  }
  EventSource.CONNECTING = 0; EventSource.OPEN = 1; EventSource.CLOSED = 2;

  // fetch: each call waits until the test answers it.
  const fetches = [];
  function fetchFn(url) {
    return new Promise((resolve, reject) => {
      fetches.push({
        url,
        ok() { resolve({ ok: true, status: 200, text: () => Promise.resolve('main') }); },
        fail() { reject(new Error('refused')); },
      });
    });
  }
  class DOMParser {
    parseFromString() { return { getElementById: () => el('MAIN', { id: 'main', dataset: { screen } }) }; }
  }

  const ctx = {
    document: doc, window: {}, navigator: {}, console,
    localStorage: { getItem() { return null; }, setItem() {} },
    location: { href: 'http://127.0.0.1:1/' + screen },
    URL, URLSearchParams, JSON, Array, Promise, Error, String, Math,
    Date: { now: () => now },
    CSS: { escape: (s) => s },
    EventSource, fetch: fetchFn, DOMParser,
    setTimeout: (fn, ms) => addTimer(fn, ms, 0), setInterval: (fn, ms) => addTimer(fn, ms, ms),
    clearTimeout: clear, clearInterval: clear,
  };
  ctx.window = ctx;
  ctx.window.scrollY = 0;
  ctx.window.scrollTo = () => {};
  vm.createContext(ctx);
  vm.runInContext(src, ctx);

  const settle = () => new Promise((r) => setImmediate(r));
  return {
    doc, asof, streams, fetches, page,
    es() { return streams[streams.length - 1]; },
    async settle() { for (let i = 0; i < 5; i++) { await settle(); } },
    async advance(ms) {
      const end = now + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at || a.id - b.id);
        const t = timers[0];
        if (!t || t.at > end) { break; }
        now = t.at;
        if (t.every) { t.at += t.every; } else { clear(t.id); }
        t.fn();
        await this.settle();
      }
      now = end;
      await this.settle();
    },
    emit(type) { docL.emit(type); },
    // answerAll answers every open fetch with ok (or fail).
    async answerAll(ok) {
      const open = fetches.filter((f) => !f.done);
      open.forEach((f) => { f.done = true; ok ? f.ok() : f.fail(); });
      await this.settle();
    },
  };
}

const checks = {
  // 1. The server goes away while the stream was open: the browser keeps
  // reconnecting (CONNECTING), and the poll starts within ~10 s; its
  // failed fetch shows "as of". When the stream opens again, polling stops.
  async serverGone() {
    const s = scenario('workspaces');
    assert.match(s.es().url, /^\/events\?screen=workspaces$/);
    s.es().open();
    await s.advance(5000);
    assert.strictEqual(s.fetches.length, 0, 'no fetch while the stream is open');
    s.es().readyState = 0; // the browser reconnects, never CLOSED
    await s.advance(11000);
    assert.ok(s.fetches.length >= 1, 'the poll did not start while CONNECTING');
    await s.answerAll(false);
    assert.strictEqual(s.asof.hidden, false, '"as of" not shown within 11 s');
    for (let i = 0; i < 2; i++) {
      await s.advance(10000);
      await s.answerAll(false);
    }
    const n = s.fetches.length;
    assert.ok(n >= 3, 'the poll is not repeated: ' + n);
    s.es().open();
    await s.advance(30000);
    assert.strictEqual(s.fetches.length, n, 'polling went on after the stream opened again');
    // And again: the watchdog checks every time, not once.
    s.es().readyState = 0;
    await s.advance(11000);
    assert.ok(s.fetches.length > n, 'the second outage did not poll');
  },

  // 2. An event mid-swap or while a field has focus is kept: one swap
  // follows when the swap ends or the focus leaves.
  async dirtyMidSwap() {
    const s = scenario('tasks');
    s.es().open();
    s.es().send('changed', '["tasks"]');
    assert.strictEqual(s.fetches.length, 1);
    assert.match(s.fetches[0].url, /frag=main/);
    assert.match(s.fetches[0].url, /live=1/);
    s.es().send('changed', '["tasks"]');
    s.es().send('changed', '["workspaces","tasks"]');
    assert.strictEqual(s.fetches.length, 1, 'a second fetch while one is in flight');
    await s.answerAll(true);
    assert.strictEqual(s.fetches.length, 2, 'the event during the swap was dropped');
    await s.answerAll(true);
    assert.strictEqual(s.fetches.length, 2, 'more than one catch-up swap');
    s.es().send('changed', '["knowledge"]');
    assert.strictEqual(s.fetches.length, 2, 'another screen\'s change swapped');
  },
  async dirtyWhileTyping() {
    const s = scenario('tasks');
    s.es().open();
    s.doc.activeElement = { tagName: 'INPUT' };
    s.es().send('changed', '["tasks"]');
    assert.strictEqual(s.fetches.length, 0, 'swapped under a focused field');
    s.doc.activeElement = s.doc.body;
    s.emit('focusout');
    await s.advance(1);
    assert.strictEqual(s.fetches.length, 1, 'no swap after the field lost focus');
  },

  // 3. A hidden tab keeps changes pending and drops its screen interest;
  // visible again: its screen back and one swap.
  async hiddenTab() {
    const s = scenario('workspaces');
    s.es().open();
    s.doc.visibilityState = 'hidden';
    s.emit('visibilitychange');
    assert.strictEqual(s.streams[0].readyState, 2, 'the old stream stays open');
    assert.strictEqual(s.es().url, '/events?', 'a hidden tab keeps its screen interest');
    s.es().open();
    s.es().send('changed', '["workspaces"]');
    s.es().send('changed', '["workspaces"]');
    await s.advance(60000);
    assert.strictEqual(s.fetches.length, 0, 'a hidden tab fetched');
    s.doc.visibilityState = 'visible';
    s.emit('visibilitychange');
    assert.strictEqual(s.es().url, '/events?screen=workspaces');
    await s.settle();
    assert.strictEqual(s.fetches.length, 1, 'no single swap on visible');
  },

  // 4. "closed" (a newer tab took the stream): the stream is closed and
  // the page polls every 10 s, for good.
  async evicted() {
    const s = scenario('history');
    s.es().open();
    s.es().send('closed', '[]');
    assert.strictEqual(s.es().readyState, 2);
    assert.strictEqual(s.fetches.length, 1, 'no poll at once after closed');
    await s.answerAll(true);
    for (let i = 0; i < 3; i++) {
      await s.advance(10000);
      await s.answerAll(true);
    }
    assert.ok(s.fetches.length >= 4, 'not polling every 10 s: ' + s.fetches.length);
    assert.strictEqual(s.streams.length, 1, 'reconnected after closed');
  },

  // 5. A stream that never opens: the poll starts within ~10 s.
  async neverOpens() {
    const s = scenario('config');
    await s.advance(11000);
    assert.ok(s.fetches.length >= 1, 'no poll for a stream that never opened');
  },
};

(async () => {
  for (const [name, fn] of Object.entries(checks)) {
    try {
      await fn();
    } catch (e) {
      process.stderr.write(name + ': ' + (e && e.message) + '\n');
      process.exit(1);
    }
  }
})();
