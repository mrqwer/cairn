// Harness: what each AI tool is set up with (cairn config ls), a
// project's memory chain (cairn config memory) and cairn's hooks (cairn
// agent hooks status); I installs the hooks after showing the diff.
// Read-only otherwise: nothing here runs or edits a tool's file.
import { S, btn, card, empty, fact, getJSON, h, head, icon, kv, pathText, pvHead, replace, store, tip, words, matches } from './core.js';
import { PREVIEW, renderMain } from './table.js';
import { pick } from './palette.js';
import { act, copyBtn, toast, whenDone } from './commands.js';

// proj is read at the first load: core.js is not evaluated yet when this
// module is (screens.js is imported by it).
let H = null, busy = false, at = 0, proj = null;
const KIND_ICON = { memory: 'note', skill: 'target', command: 'term', plugin: 'layers', mcp: 'link', hook: 'bell' };
const TONE = { '✓': 'ok', '✗': 'faint', '≠': 'warn' };
const cols = () => (H && H.inventory.columns) || [];
const quote = (p) => "'" + p.replace(/'/g, "'\\''") + "'";
const openCmd = (p) => '${EDITOR:-vi} ' + quote(p);

export async function loadHarness(force) {
  if (busy || (H && !force)) return;
  if (proj === null) proj = store.getItem('cairn.harness.project') || '';
  busy = true;
  at = Date.now();
  try { H = await getJSON('/ui/harness' + (proj ? '?project=' + encodeURIComponent(proj) : '')); } catch (e) { H = { error: e.message, inventory: { columns: [], rows: [], drift: [] }, hooks: [] }; } finally { busy = false; }
  S.mainKey = '';
  renderMain();
}
function pickProject() {
  const ps = (S.data && S.data.projects) || [];
  pick('Project of the memory chain', [{ label: 'none (user items only)', value: '' }, ...ps.map((p) => ({ label: p.id, right: p.root, value: p.id }))], (v) => {
    proj = v;
    store.setItem('cairn.harness.project', v);
    loadHarness(true);
  });
}
// install is I: the diff first (agent hooks install --plan), then the write.
function install() {
  const tools = [...new Set(((H && H.hooks) || []).map((x) => x.tool))];
  const items = ((H && H.hooks) || []).flatMap((x) => x.accounts.map((a) => ({ label: x.tool + ' · ' + a, right: x.state, value: { tool: x.tool, account: a } })));
  if (!tools.length) { toast('warn', 'no tool with hooks found here (claude, codex)'); return; }
  pick('Install cairn hooks in', items, async (v) => {
    const job = await act('harness.install', v.account === 'main' ? { tool: v.tool } : v);
    whenDone(job, () => loadHarness(true));
  });
}
function openFile(r) {
  const c = Object.values(r.r.cells).find((x) => x.path);
  if (!c) { toast('warn', 'no file: absent everywhere'); return; }
  navigator.clipboard.writeText(openCmd(c.path)).then(() => toast('info', 'copied: run it in a terminal', openCmd(c.path)), () => toast('info', openCmd(c.path)));
}
// hookFacts are the head's facts for cairn's hooks, one per file, and the
// commands that failed.
function hookFacts() {
  const errs = ((H && H.errors) || []).map((e) => tip(h('span', { class: 'crit' }, icon('alert', 'sm'), 'cannot read'), e));
  const mark = { installed: ['✓', 'ok'], outdated: ['≠', 'warn'], broken: ['⚠', 'crit'] };
  const short = (as) => (as.length > 2 ? as.slice(0, 2).join(',') + ' +' + (as.length - 2) : as.join(','));
  // Short on purpose (the header must not wrap): the state and why are in the tooltip.
  return [...errs, ...((H && H.hooks) || []).map((x) => { const [m, tone] = mark[x.state] || ['✗', 'faint'];
    return tip(h('span', {}, icon('bell', 'sm'), x.tool + ' ' + short(x.accounts) + ' ', h('b', { class: tone }, m)), 'cairn hooks ' + x.tool + '@' + x.accounts.join(',') + ': ' + x.state + ' — ' + x.target + (x.detail ? ' — ' + x.detail : '')); })];
}
function memoryPanel() {
  const m = H && H.memory;
  if (!proj) return empty('note', 'No project picked', 'The memory chain is per project: every CLAUDE.md and AGENTS.md from ~ to its root.', btn('Project…', 'folder', '', pickProject, 'primary'));
  if (!m) return empty('note', 'Reading the memory chain…', '');
  const th = (t, cls) => h('th', { class: cls || '' }, t);
  const lines = (f) => (f.warn ? tip(h('span', { class: 'warn' }, icon('alert', 'sm'), ' ' + f.lines), f.warn) : String(f.lines));
  return h('div', { class: 'cards' }, card('note', 'Memory chain of ' + proj, [
    h('p', { class: 'muted' }, Object.entries(m.tokens || {}).map(([t, n]) => t + ' loads ≈ ' + n + ' tokens').join(' · ') || 'nothing loaded'),
    m.files.length ? h('table', { class: 'grid' }, h('thead', {}, h('tr', {}, th('File'), th('Tools'), th('Lines', 'num'), th('≈ tokens', 'num'), th(''))),
      h('tbody', {}, m.files.map((f) => h('tr', { class: 'row' }, h('td', {}, pathText(f.path)), h('td', { class: 'mono muted' }, f.tools.join(',')),
        h('td', { class: 'num' }, lines(f)), h('td', { class: 'num' }, String(f.tokens)), h('td', { class: 'act' }, copyBtn(openCmd(f.path))))))) : h('p', { class: 'muted' }, 'no memory file from ~ to ' + m.root),
    (m.drift || []).map((d) => tip(h('p', { class: 'warn' }, icon('alert', 'sm'), ' ' + d), d))], 'wide'));
}
export function harnessHead() {
  const inv = (H && H.inventory) || { rows: [], columns: [], drift: [] };
  const mods = S.data && S.data.modules, hub = !mods || mods.includes('hub');
  return head('Harness', icon('sliders', 'lead'), 'Harness', [fact(inv.rows.length, 'items'), fact(inv.columns.length, 'columns'), inv.drift.length ? fact(inv.drift.length, 'drift', 'warn') : null, ...hookFacts()],
    [hub ? btn('Config hub', 'link', '', () => { location.href = '/config'; }) : null, btn(proj ? 'Project: ' + proj : 'Project…', 'folder', '', pickProject), btn('Install hooks', 'bell', 'I', install, 'primary')]);
}
function rows() {
  const ws = words();
  return ((H && H.inventory.rows) || []).filter((r) => matches([r.kind, r.id, r.scope, ...Object.values(r.cells).map((c) => c.detail || '')], ws))
    .map((r) => ({ key: 'i:' + r.scope + ':' + r.kind + ':' + r.id, kind: 'hitem', id: r.id, r }));
}
function cells(x) {
  if (x.kind !== 'hitem') return undefined;
  const r = x.r, detail = Object.values(r.cells).map((c) => c.detail).find(Boolean) || '';
  return [h('td', { class: 'g' }, icon(KIND_ICON[r.kind] || 'dash', 'muted')),
    h('td', { class: 'strong' }, h('span', {}, r.kind + ' · ' + r.id), r.scope === 'project' ? h('span', { class: 'tag' }, 'project') : null),
    ...cols().map((c) => { const s = (r.cells[c.key] || {}).state || '✗'; return h('td', { class: 'mark ' + (TONE[s] || '') }, s); }),
    h('td', { class: r.drift ? 'warn' : 'muted' }, r.drift ? 'drift: ' + r.drift : detail)];
}
function preview(x) {
  if (x.kind !== 'hitem') return false;
  const r = x.r;
  replace(PREVIEW, pvHead(icon(KIND_ICON[r.kind] || 'dash'), r.kind + ' · ' + r.id, h('span', { class: 'pill quiet idle' }, r.scope)),
    kv(...cols().map((c) => { const cl = r.cells[c.key] || {}; return [c.key, cl.path ? h('span', {}, cl.state + ' ', pathText(cl.path)) : cl.state || '✗']; })),
    r.drift ? h('p', { class: 'warn' }, icon('alert', 'sm'), ' drift: ' + r.drift) : null,
    Object.values(r.cells).some((c) => c.path) ? h('div', { class: 'pvbtns' }, btn('Copy the open command', 'copy', 'Enter', () => openFile(x))) : null,
    h('p', { class: 'muted' }, (H && H.commands || []).join(' · ')));
  return true;
}
// I on the Harness screen (the shared key table has no screen keys).
addEventListener('keydown', (e) => {
  if (S.route.view !== 'harness' || e.key !== 'I' || e.ctrlKey || e.metaKey || e.altKey || S.prefix || e.target.closest('input, textarea, select') || document.querySelector('.scrim')) return;
  e.preventDefault();
  install();
});
export default {
  hash: '#/harness',
  // Below the divider once it was opened (spec §3.2); g c and the palette always reach it.
  get rail() { return store.getItem('cairn.harness.seen') ? { label: 'Harness', icon: 'sliders', order: 2, section: 'system' } : null; },
  jump: { key: 'c', label: 'harness', icon: 'sliders', order: 6 },
  route: (p) => p[0] === 'harness' && { view: 'harness', tab: p[1] === 'memory' ? 'memory' : 'items' },
  tabs: () => [{ id: 'items', label: 'Items', n: H ? H.inventory.rows.length : undefined, icon: 'layers', hash: '#/harness' },
    { id: 'memory', label: 'Memory chain', n: H && H.memory ? H.memory.files.length : undefined, icon: 'note', hash: '#/harness/memory' }],
  panel: () => S.route.tab === 'memory', panelBody: memoryPanel,
  load: () => loadHarness(),
  // A route change renders without loading the state: load here too.
  before: () => { if (!store.getItem('cairn.harness.seen')) store.setItem('cairn.harness.seen', '1'); if (!H) loadHarness(); },
  onEvent: (kind) => { if (kind === 'changed' && Date.now() - at > 5000) loadHarness(true); },
  head: harnessHead, rows, cells, previewRow: preview, preview: () => S.route.tab !== 'memory', sortable: () => false,
  sig: (x) => (x.kind === 'hitem' ? JSON.stringify([x.r, cols().length]) : undefined),
  cols: () => [['', 'g'], ['Item', 'name'], ...cols().map((c) => [c.key, 'mark', Math.max(72, c.key.length * 9 + 28) + 'px']), ['Detail', 'detail']],
  enter: (x) => { if (x.kind !== 'hitem') return false; openFile(x); return true; },
  actions: (x, add) => { add('I', 'Install cairn hooks…', install, '', 'cairn agent hooks install --tool <t>', 'bell'); if (x && x.kind === 'hitem') add('Enter', 'Copy the command that opens it', () => openFile(x), '', '', 'copy'); },
  empty: () => (H && H.error ? empty('alert', 'Cannot read the harness', H.error, null, 'crit') : H ? empty('sliders', 'No AI tool set up here', 'cairn config ls finds nothing in ~/.claude, ~/.codex or ~/.gemini/config.') : empty('sliders', 'Reading the harness…', '')),
};
