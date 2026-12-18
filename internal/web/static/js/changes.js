// Changes: what a project's work trees changed (#/changes/<project>), a
// file's diff (#/changes/<project>/<n>), and "Reply about this" on a diff
// line, which opens a live conversation's composer with the line quoted.
// Read-only. Every text is a text node.
import { S, convOf, empty, getJSON, h, icon, iconBtn, replace } from './core.js';
import { changesRoute, diffLines } from './nav.js';
import { renderMain } from './table.js';
import { pick } from './palette.js';
import { toast } from './commands.js';
import { go } from './router.js';

const LIVE = ['starting', 'working', 'waiting', 'idle'];
const D = new Map(); // project → { d, err, at, busy }
let sel = null; // the line picked in a diff: { key, quote, at }
let built = { key: '', el: null }; // the body shown, kept while nothing changed (its scroll stays)
const enc = encodeURIComponent;
const ST = { M: 'modified', A: 'added', D: 'deleted', U: 'unmerged', '?': 'new' };

async function load(id, force) {
  const x = D.get(id) || {};
  if (x.busy || (!force && x.at && Date.now() - x.at < 15000)) return;
  D.set(id, { ...x, busy: true });
  let n;
  try { const d = await getJSON('/ui/changes?project=' + enc(id)); n = { d, sig: JSON.stringify(d), at: Date.now() }; } catch (e) { n = { ...x, err: e.message, at: Date.now() }; }
  D.set(id, n);
  if (S.route.view === 'changes' && S.route.id === id) { S.mainKey = ''; renderMain(); }
}
// files is every changed file of the project, over its trees, in order.
const files = (d) => d.trees.flatMap((t) => t.files.map((f) => ({ ...f, tree: t })));
const nums = (f) => [f.binary ? h('span', { class: 'muted' }, 'binary') : null, f.add ? h('span', { class: 'ok' }, '+' + f.add) : null, f.del ? h('span', { class: 'crit' }, '−' + f.del) : null];

function head() {
  const r = S.route;
  if (r.id) S.lastProject = r.id;
  const x = r.id && D.get(r.id), fs = x && x.d ? files(x.d) : [], f = r.tab !== '' && fs[+r.tab];
  const backTo = f ? '#/changes/' + enc(r.id) : r.id ? '#/project/' + enc(r.id) : '#/';
  return h('div', { class: 'chathead' }, iconBtn('back', 'Back', () => go(backTo)),
    h('div', { class: 'ct' }, h('div', { class: 'big' }, f ? f.path : r.id ? 'Changes' : 'Changes: pick a project'),
      h('div', { class: 'sub' }, icon('folder', 'sm'), h('span', {}, r.id || ''), f ? h('span', { class: 'mono' }, ...nums(f)) : x && x.d ? h('span', {}, fs.length + ' changed' + (x.d.cut ? ' (cut)' : '')) : null)),
    r.id ? iconBtn('sync', 'Reload', () => load(r.id, true)) : null);
}

function body() {
  const r = S.route, x = (r.id && D.get(r.id)) || {};
  const key = [r.id, r.tab, x.sig || x.err || '', r.id ? '' : JSON.stringify(((S.data && S.data.projects) || []).map((p) => [p.id, p.git && p.git.changed]))].join('|');
  if (r.id) load(r.id);
  if (built.key === key) return built.el;
  if (built.key.split('|').slice(0, 2).join('|') !== r.id + '|' + r.tab) sel = null;
  built = { key, el: build(r, x) };
  return built.el;
}
function build(r, x) {
  if (!r.id) {
    const ps = (S.data && S.data.projects) || [];
    return h('div', { class: 'chg' }, ps.length ? ps.map((p) => h('a', { class: 'cf', href: '#/changes/' + enc(p.id) }, icon('folder', 'sm'), h('span', { class: 'cp' }, p.id), p.git && p.git.changed ? h('span', { class: 'warn' }, p.git.changed + ' changed') : null))
      : empty('folder', 'No projects', ''));
  }
  if (!x.d) return x.err ? empty('alert', 'Cannot read the changes', x.err, null, 'crit') : empty('branch', 'Reading git…', '');
  const fs = files(x.d);
  if (r.tab !== '') return fs[+r.tab] ? diff(r.id, fs[+r.tab]) : empty('alert', 'No such file', 'the changes moved on: go back and reload');
  if (!fs.length && !x.d.trees.some((t) => t.error)) return empty('okc', 'Nothing changed', x.d.trees.length ? 'every work tree of ' + r.id + ' is clean' : r.id + ' has no git work tree');
  const out = [];
  let i = 0;
  for (const t of x.d.trees) {
    if (!t.files.length && !t.error) continue;
    out.push(h('h3', { class: 'ctree' }, icon('branch', 'sm'), h('span', {}, t.branch || 'detached'), h('span', { class: 'mono muted' }, t.dir)));
    if (t.error) out.push(h('p', { class: 'crit' }, icon('alert', 'sm'), ' not fully read: ' + t.error));
    for (const f of t.files) {
      out.push(h('a', { class: 'cf', href: '#/changes/' + enc(r.id) + '/' + i++ }, h('span', { class: 'cs s' + (f.status === '?' ? 'N' : f.status), title: ST[f.status] || f.status }, f.status),
        h('span', { class: 'cp mono' }, f.path), h('span', { class: 'cn mono' }, ...nums(f), f.cut ? h('span', { class: 'warn' }, 'cut') : null)));
    }
  }
  if (x.d.cut) out.push(h('p', { class: 'muted' }, 'cut: at most 200 files, 8 work trees, 512 KB of diff and 15 s of git are shown'));
  return h('div', { class: 'chg' }, out);
}

// diff is a file's unified diff, wrapped; a tap on a line picks it (Reply
// shows), a long press replies at once.
function diff(pid, f) {
  if (f.binary) return empty('data', 'Binary file', 'no text diff');
  if (!f.diff) return empty('info', 'No diff to show', f.cut ? 'too large: cut' : 'only the mode or nothing readable changed');
  const bar = h('div', { class: 'creply' });
  const rows = diffLines(f.diff).map((l, i) => {
    const key = f.tree.dir + '\0' + f.path + '\0' + i;
    const q = f.path + ':' + l.n + '\n> ' + l.text + '\n\n';
    const el = h('div', { class: 'dl ' + l.kind + (sel && sel.key === key ? ' on' : ''), 'data-n': l.n || '' }, l.text || ' ');
    if (l.n) {
      el.addEventListener('click', () => { sel = sel && sel.key === key ? null : { key, quote: q, at: f.path + ':' + l.n }; el.parentNode.querySelectorAll('.dl.on').forEach((x) => x.classList.remove('on')); if (sel) el.classList.add('on'); drawBar(bar, pid); });
      el.addEventListener('contextmenu', (e) => { e.preventDefault(); reply(pid, q); });
    }
    return el;
  });
  drawBar(bar, pid);
  return h('div', { class: 'chg cdiff' }, h('div', { class: 'dls' }, rows), f.cut ? h('p', { class: 'muted' }, 'cut at 64 KB') : null, bar);
}
function drawBar(bar, pid) {
  replace(bar, sel ? h('button', { class: 'btn primary', type: 'button', onclick: () => reply(pid, sel.quote) }, icon('chat'), 'Reply about ' + sel.at) : null);
}

// reply opens the composer of the project's live conversation (the most
// recently active one; several: a picker) with q quoted.
export function reply(pid, q) {
  const cs = ((S.data && S.data.convs) || []).map((c) => convOf(c.id)).filter((c) => c && c.project === pid && !c.archived && LIVE.includes(c.state)).sort((a, b) => (b.at || 0) - (a.at || 0));
  const open = (c) => go('#/c/' + enc(c.id) + '?quote=' + enc(q));
  if (!cs.length) { toast('warn', 'No live conversation in ' + pid, 'start or resume one first'); return; }
  if (cs.length === 1) { open(cs[0]); return; }
  pick('Reply in which conversation?', cs.map((c) => ({ label: c.label, right: c.tool + ' · ' + c.state, icon: 'chat', c })), (it) => it && open(it.c), 'answer');
}

export default {
  route: changesRoute,
  head,
  panel: () => true,
  panelBody: body,
};
