// cairn-desk's own parts of the app (caps.desk): adding a project (a
// folder), the desk's settings screen (hub notifications), joining a hub,
// and Start review / Start work on a handoff. They call the desk's JSON API
// (/api/…, the CSRF token in X-Cairn-Csrf). cairn web never shows them.
import { CSRF, S, card, h, head, icon, refreshSoon } from './core.js';
import { act, toast } from './commands.js';
import { ask } from './palette.js';

// api is one call of the desk's JSON API.
export async function api(method, path, body) {
  const o = { method, headers: {}, credentials: 'same-origin' };
  if (method !== 'GET') o.headers['X-Cairn-Csrf'] = CSRF;
  if (body !== undefined) { o.headers['Content-Type'] = 'application/json'; o.body = JSON.stringify(body); }
  const r = await fetch(path, o);
  const out = await r.json().catch(() => null);
  if (!r.ok) throw new Error((out && out.error) || r.statusText);
  return out;
}

// addProject asks for a folder and adds it.
export function addProject() {
  ask('Add project', '', 'folder (absolute path)', (path) => act('project.add', { path }));
}

const field = (label, input) => h('label', { class: 'field' }, h('span', { class: 'small muted' }, label), input);
const guard = (fn) => async (e) => {
  if (e) e.preventDefault();
  try { await fn(); } catch (err) { toast('crit', err.message); }
};

// pickers are a project and a tool select (Start review, Start work).
function pickers() {
  const ps = (S.data && S.data.projects) || [];
  return {
    proj: h('select', { 'aria-label': 'Project' }, ps.map((p) => h('option', { value: p.key || p.id }, p.id))),
    tool: h('select', { 'aria-label': 'Tool' }, h('option', { value: 'claude' }, 'claude'), h('option', { value: 'codex' }, 'codex')),
  };
}
let pick = null;

// hubJoin is the form that joins this desk to a team hub.
export function hubJoin(done) {
  const url = h('input', { type: 'text', class: 'mono', required: true, placeholder: 'the URL from hub invite', 'aria-label': 'Hub URL' });
  const code = h('input', { type: 'text', class: 'mono', required: true, placeholder: 'ABCDE-FGHIJ', 'aria-label': 'Join code', autocomplete: 'off' });
  return card('send', 'Join a team hub', [h('p', { class: 'muted small wrap' }, 'Handoffs between you and your teammates: specs, bugs, verify requests. Your agents only draft; you send, accept and decide.'),
    h('form', { class: 'form', onsubmit: guard(async () => {
      const r = await api('POST', '/api/hub/join', { url: url.value, code: code.value });
      toast('ok', 'Joined as ' + r.member + (r.role ? ' (' + r.role + ')' : '') + (r.warning ? ' — ' + r.warning : ''));
      if (done) done();
    }) }, field('Hub URL', url), field('Join code (from whoever runs `hub invite`)', code), h('button', { class: 'btn primary' }, 'Join'))], 'wide');
}

// startWork is Start work on a completed handoff (the inbox's button): a
// board task and a conversation whose composer holds the build prompt.
export async function startWork(v) {
  if (!pick || !pick.proj.value) throw new Error('Add a project first: Start work opens a conversation in one.');
  const s = await api('POST', '/api/projects/' + encodeURIComponent(pick.proj.value) + '/work', { tool: pick.tool.value, handoff: v.id });
  toast('ok', s.task ? 'Board task #' + s.task.id + ' added' : 'No board task: ' + (s.task_error || 'board unavailable'));
  refreshSoon(0);
  location.hash = '#/c/' + encodeURIComponent(s.key);
}

// reviewCard is Agent first pass: the person starts their own agent on a
// handoff; the prompt waits in the composer until they send it.
export function reviewCard(open) {
  pick = pickers();
  const id = h('input', { type: 'text', class: 'mono', required: true, placeholder: 'id', 'aria-label': 'Handoff id', size: 6, value: /^\d+$/.test(open || '') ? open : null });
  return card('chat', 'Agent first pass', [h('p', { class: 'muted small wrap' }, 'Opens a conversation in the project with a prompt asking your agent to check the handoff against your code. You read the prompt and send it. Start work on a completed handoff uses the same project and tool.'),
    h('form', { class: 'row', onsubmit: guard(async () => {
      const s = await api('POST', '/api/projects/' + encodeURIComponent(pick.proj.value) + '/review', { tool: pick.tool.value, handoff: id.value });
      refreshSoon(0);
      location.hash = '#/c/' + encodeURIComponent(s.key);
    }) }, id, pick.proj, pick.tool, h('button', { class: 'btn' }, 'Start review'))], 'wide');
}

// The Settings screen: when the hub may interrupt.
let form = null;
async function load() {
  form = h('div', {}, h('p', { class: 'muted' }, 'loading…'));
  let s;
  try { s = await api('GET', '/api/settings'); } catch (e) { form.replaceChildren(h('p', { class: 'crit' }, e.message)); return; }
  const digest = h('input', { type: 'text', class: 'mono', value: s.hub.digest, placeholder: '09:00,14:00', 'aria-label': 'Digest times' });
  const quiet = h('input', { type: 'text', class: 'mono', value: s.hub.quiet, placeholder: '19:00-09:00', 'aria-label': 'Quiet hours' });
  const mode = h('select', { 'aria-label': 'Default mode' }, [['facts-auto', 'facts-auto: agents settle facts'], ['review', 'review: I send every agent reply'], ['manual', 'manual: agents only draft']]
    .map(([v, l]) => h('option', { value: v, selected: v === s.hub.mode }, l)));
  form.replaceChildren(card('bell', 'Hub notifications', [h('p', { class: 'muted small wrap' }, 'At once only when you block someone: a point needs you, a final call, a new handoff due within a day. The rest comes in the digest. Quiet hours hold even those.'),
    h('form', { class: 'form', onsubmit: guard(async () => { await api('PUT', '/api/settings', { hub: { digest: digest.value, quiet: quiet.value, mode: mode.value } }); toast('ok', 'Settings saved'); }) },
      field('Digest times (HH:MM, comma-separated; empty = no digest)', digest), field('Quiet hours (HH:MM-HH:MM; empty = none)', quiet),
      field('Mode for handoffs your agent drafted', mode), h('button', { class: 'btn primary' }, 'Save'))], 'wide'));
}
export default {
  hash: '#/settings',
  rail: { label: 'Settings', icon: 'sliders', order: 3, section: 'system', module: 'desk' },
  route: (p) => p[0] === 'settings' && { view: 'settings' },
  head: () => head('Settings', icon('sliders', 'lead'), 'Settings', [h('span', {}, 'this desk')], []),
  load: () => { if (!form) load(); },
  panel: () => true,
  panelBody: () => { if (!form) load(); return h('div', { class: 'cards' }, form); },
};
