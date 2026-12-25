// nav lists what the screens (screens.js) put in the rail, the g jumps and
// the palette's "go:" entries. It touches no DOM: a node test runs it.

// navOf is the rail items and the jumps of screens (view → screen), each
// sorted by its order. A rail item or a jump of a screen whose module is
// not in modules is left out; modules unknown (null) leaves out nothing.
// Two screens on one g key, or a screen on a key in reserved, throw.
export function navOf(screens, modules, reserved) {
  const taken = new Map((reserved || []).map((k) => [k, 'a built-in jump']));
  const on = (x) => !x.module || !modules || modules.includes(x.module);
  const rail = [], jumps = [];
  for (const [view, s] of Object.entries(screens)) {
    if (s.jump) {
      if (taken.has(s.jump.key)) throw new Error('screens: g ' + s.jump.key + ' of ' + view + ' is taken by ' + taken.get(s.jump.key));
      taken.set(s.jump.key, view);
      if (on(s.rail || {}) && on(s.jump)) jumps.push({ view, hash: s.hash, ...s.jump });
    }
    if (s.rail && on(s.rail)) rail.push({ view, hash: s.hash, ...s.rail });
  }
  const byOrder = (a, b) => a.order - b.order;
  return { rail: rail.sort(byOrder), jumps: jumps.sort(byOrder) };
}

// goEntries are the palette's "go:" entries of jumps: key, label, hash, icon.
export const goEntries = (jumps) => jumps.map((j) => ({ key: 'g ' + j.key, label: 'go: ' + j.label, hash: j.hash, icon: j.icon }));

// chatRoute is the conversation screen's route: #/c/<id> (the chat) and
// #/c/<id>/screen (its pane).
// lastHash is the screen kept for the next start: the hash path only. A
// query is dropped: ?quote= holds text pasted from a diff, ?sel=&do= an
// action to ask about; neither may come back on a cold start.
export const lastHash = (hash) => (hash || '').split('?')[0].replace(/^#?\/?$/, '') || '#/';
export const chatRoute = (p) => p[0] === 'c' && !!p[1] && { view: 'chat', id: p[1], tab: p[2] === 'screen' ? 'screen' : 'chat' };

// changesRoute is the changes screen's route: #/changes (a project to
// pick), #/changes/<project> (its files), #/changes/<project>/<n> (the
// n-th file's diff).
export const changesRoute = (p) => p[0] === 'changes' && { view: 'changes', id: p[1] || '', tab: p[2] || '' };
// diffLines are a unified diff's lines, each with its kind (hunk, ctx,
// add, del, note) and its line number: in the new file, in the old for a
// removed line, 0 for a hunk header or a note.
export function diffLines(d) {
  let o = 0, n = 0;
  const out = [];
  for (const text of d.split('\n')) {
    const c = text[0], m = text.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)/);
    if (m) { o = +m[1]; n = +m[2]; out.push({ kind: 'hunk', n: 0, text }); } else if (c === '+') out.push({ kind: 'add', n: n++, text });
    else if (c === '-') out.push({ kind: 'del', n: o++, text });
    else if (c === ' ') out.push({ kind: 'ctx', n: (o++, n++), text });
    else if (text) out.push({ kind: 'note', n: 0, text });
  }
  return out;
}
