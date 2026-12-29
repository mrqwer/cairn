// cairn app: the home (projects with their conversations), the
// conversations (triage) and the command dock, over /ui/state, /ui/jobs
// and /events. Every action is an allowlisted id the server builds into a
// cairn argv (view.WebAction); the dock shows that argv before it runs
// and its output after. The modules are in js/: core (DOM, state,
// server, shell), router, keys, table, palette, commands and one per
// screen (listed in js/screens.js).
import { S, TOP, connect, loadJobs, loadState, render, setDensity, shell, store } from './js/core.js';
import { onRoute, parseRoute } from './js/router.js';
import { BUILTIN_JUMPS, onKey } from './js/keys.js';
import * as SCREENS from './js/screens.js';
import { navOf } from './js/nav.js';
import { renderMain } from './js/table.js';
import { renderDock } from './js/commands.js';
// Two screens on one g key would break every render: say so on the page
// once, now, instead.
try { navOf(SCREENS, null, Object.keys(BUILTIN_JUMPS)); } catch (e) { document.querySelector('.boot').textContent = 'cairn: ' + e.message; throw e; }
shell();
setDensity(store.getItem('cairn.density') === 'compact');
addEventListener('hashchange', onRoute);
let resizeT = 0;
addEventListener('resize', () => { clearTimeout(resizeT); resizeT = setTimeout(() => { if (S.data) renderMain(); }, 120); });
addEventListener('keydown', onKey);
S.route = parseRoute();
render();
loadState();
loadJobs();
connect();
// Installable: the worker only shows a note when the laptop is unreachable.
if ('serviceWorker' in navigator) navigator.serviceWorker.register('/sw.js').catch(() => {});
setInterval(() => {
  TOP.querySelector('.clock').textContent = new Date().toTimeString().slice(0, 5);
  if (S.data) renderMain();
  renderDock();
}, 15000);
setInterval(() => { if (S.jobs.some((j) => !j.done) || S.pend.length) renderDock(); }, 1000);
TOP.querySelector('.clock').textContent = new Date().toTimeString().slice(0, 5);
