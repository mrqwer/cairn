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
      if (on(s.rail || {})) jumps.push({ view, hash: s.hash, ...s.jump });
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
export const chatRoute = (p) => p[0] === 'c' && !!p[1] && { view: 'chat', id: p[1], tab: p[2] === 'screen' ? 'screen' : 'chat' };
