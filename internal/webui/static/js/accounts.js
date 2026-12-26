// Accounts: the logins of each tool, their plan usage, adding one (then
// its login in a tmux window, watched until it shows logged in), the
// default of a project, continuing a conversation on another account.
import { S, age, btn, can, cap, count, empty, fact, h, head, icon, kv, loadAccounts, loadUsage, matches, meter, meters, pathText, pvHead, replace, resetsIn, stateIcon, tip, toolIcon, toolMark, two, usageOf, words } from './core.js';
import { PREVIEW, renderMain } from './table.js';
import { form, pick } from './palette.js';
import { act, convObject, toast, whenDone } from './commands.js';
export function projectAccounts(pid) { return ((S.accounts && S.accounts.accounts) || []).filter((a) => !a.default && a.projects.includes(pid)); }
export function accountTools() { return [...new Set(((S.accounts && S.accounts.accounts) || []).map((a) => a.tool))]; }
export async function login(tool, name) {
  const job = await act('accounts.login', { tool, account: name });
  whenDone(job, (j) => {
    if (j.code !== 0) return;
    S.logins.set(tool + '/' + name, { tool, name });
    toast('info', 'complete the login in tmux window "login ' + name + '"', 'cairn account login ' + tool + ' ' + name);
    loadAccounts(true);
  });
}
export function addAccount() {
  const tools = accountTools().length ? accountTools() : ['claude', 'codex'];
  form('Add account', [{ name: 'tool', label: 'Tool', choices: tools }, { name: 'account', label: 'Name', placeholder: 'work', pattern: '^[a-z0-9][a-z0-9_-]*$' }], async (v) => {
    const job = await act('accounts.add', v);
    whenDone(job, (j) => { if (j.code === 0) login(v.tool, v.account); });
  });
}
export function defaultAccount(pid) {
  const as = (S.accounts && S.accounts.accounts) || [];
  pick('Default account of ' + pid, as.map((a) => ({ label: a.tool + ' · ' + a.name + (a.projects.includes(pid) ? '  (now)' : ''), right: a.logged_in ? '' : 'not logged in', value: a })),
    (a) => act('accounts.default', { tool: a.tool, account: a.name, project: pid }));
}
export function switchAccount(c) {
  const as = ((S.accounts && S.accounts.accounts) || []).filter((a) => a.tool === c.tool && a.name !== (c.account || 'main'));
  if (!as.length) { toast('warn', 'no other ' + c.tool + ' account: add one in Accounts'); loadAccounts(true); return; }
  pick('Continue ' + convObject([c]) + ' on', as.map((a) => ({ label: a.name, right: a.logged_in ? '' : 'not logged in', value: a })),
    (a) => act('agents.switch', { conv: c.id, account: a.name }, [c]));
}
// newOn starts a conversation in project pid on an account the person
// picks (cairn-desk: its new conversations take an account; cairn web's
// use the project's default).
export function newOn(pid) {
  const as = (S.accounts && S.accounts.accounts) || [];
  pick('New conversation in ' + pid + ' on', as.map((a) => ({ label: a.tool + ' · ' + a.name, right: a.logged_in ? '' : 'not logged in', value: a })),
    (a) => act('agents.new', { project: pid, tool: a.tool, account: a.name }));
}
export function accountRows() {
  const ws = words();
  return ((S.accounts && S.accounts.accounts) || []).filter((a) => matches([a.tool, a.name, a.projects.join(' ')], ws))
    .map((a) => ({ key: 'a:' + a.tool + '/' + a.name, kind: 'account', id: a.tool + '/' + a.name, a }));
}
// usagePreview: an account's windows, note, tokens and a refresh.
export function usagePreview(u) {
  return [h('h3', {}, icon('pulse', 'sm'), 'Plan usage', h('span', { class: 'muted' }, S.usage && S.usage.updated_at ? ' · ' + age(S.usage.updated_at) + ' ago' : '')),
    u && u.windows.length ? h('div', { class: 'umeters' }, u.windows.flatMap((w) => [meter(w, u.stale), h('span', { class: 'muted' }, resetsIn(w.resets_at))])) : null,
    u && u.note ? h('p', { class: u.state === 'not-running' ? 'muted' : 'warn' }, u.note) : null,
    u && u.tokens_7d ? h('p', { class: 'muted' }, 'tokens: ' + u.tokens_today.toLocaleString() + ' today · ' + u.tokens_7d.toLocaleString() + ' in 7 days') : null,
    h('div', { class: 'pvbtns' }, btn('Refresh usage', 'sync', '', () => { loadUsage(true); setTimeout(loadUsage, 9000); }))];
}
export function accountsHead() {
  const as = (S.accounts && S.accounts.accounts) || [];
  const tools = [...new Set(as.map((a) => a.tool))];
  const out = as.filter((a) => !a.logged_in).length;
  return head('Accounts', icon('users', 'lead'), 'Accounts', [fact(as.length, 'accounts'), fact(tools.length, 'tools'), fact(as.length - out, 'logged in', as.length - out ? 'ok' : ''), out ? fact(out, 'logged out', 'warn') : null], can('accounts.add') ? [btn('Add account', 'plus', '', addAccount, 'primary')] : []);
}
export function accountCells(r) {
  if (r.kind === 'account') {
    const a = r.a;
    // projects lists every project launching on it (the default's too).
    const n = a.projects.length, many = n + (n === 1 ? ' project' : ' projects');
    const where = a.default ? two('default', n ? many : null) : n ? tip(two(a.projects.slice(0, 2).join(', '), n > 2 ? many : ''), a.projects.join(', ')) : h('span', { class: 'faint' }, '—');
    const st = a.logged_in ? h('span', { class: 'pill ok' }, icon('okc'), 'logged in') : S.logins.has(r.id) ? h('span', { class: 'pill info' }, h('span', { class: 'spin xs' }), 'waiting for login…') : h('span', { class: 'pill warn' }, icon('alert'), 'logged out');
    const u = usageOf(a.tool, a.name);
    const who = [a.tool, u && u.email, u && u.plan].filter(Boolean).join(' · ');
    return [h('td', { class: 'g' }, icon('user', 'muted')), h('td', { class: 'strong' }, two(h('span', {}, toolMark(a.tool, true), ' ' + a.name, a.default ? h('span', { class: 'tag' }, 'default') : null), who)),
      h('td', {}, st), cap('usage') ? h('td', {}, meters(u)) : null,
      h('td', { class: 'num' }, a.running ? count(a.running, 'info', h('span', { class: 'spin xs' }), a.running + ' running') : h('span', { class: 'faint' }, '—')), h('td', {}, where)];
  }
}
export function accountSig(r) {
  if (r.kind === 'account') return JSON.stringify([r.a, S.logins.has(r.id), usageOf(r.a.tool, r.a.name), Math.floor(Date.now() / 60000)]);
}
export function accountPreview(r) {
  if (r.kind === 'account') {
    const a = r.a;
    const live = S.data.convs.filter((c) => !c.archived && c.tool === a.tool && (c.account || 'main') === a.name);
    replace(PREVIEW, pvHead(h('span', { class: 'av tool' }, toolIcon(a.tool)), a.tool + ' · ' + a.name,
      h('span', { class: 'pill ' + (a.logged_in ? 'ok' : 'warn') }, a.logged_in ? 'logged in' : 'logged out')),
    kv(['running', String(a.running)], ['default', a.default ? 'yes, where a project names none' : '—'], ['projects', a.projects.join(', ') || '—'], ['directory', pathText(a.dir)]),
    cap('usage') ? usagePreview(usageOf(a.tool, a.name)) : null,
    h('div', { class: 'pvbtns' }, can('accounts.login') ? btn(a.logged_in ? 'Log in again' : 'Log in', 'login', '', () => login(a.tool, a.name), a.logged_in ? '' : 'primary') : null,
      a.default || !can('accounts.default') ? null : btn('Default everywhere', 'key', '', () => act('accounts.default', { tool: a.tool, account: a.name }))),
    h('h3', {}, icon('chat', 'sm'), 'Conversations on it', h('span', { class: 'count' }, live.length)), live.length ? h('div', { class: 'mini' }, live.slice(0, 8).map((c) => h('div', { class: 'mrow' }, stateIcon(c), h('span', { class: 'lab' }, c.label), h('span', { class: 'muted' }, c.project || 'unassigned'), h('span', { class: 'age' }, age(c.at)))))
      : h('p', { class: 'muted' }, 'none'), live.length > 8 ? h('p', { class: 'muted' }, '+' + (live.length - 8) + ' more') : null);
    return true;
  }
  return false;
}
export function accountsEmpty() {
  const r = S.route;
  if (r.view === 'accounts') return S.accounts && S.accounts.error ? empty('alert', 'Cannot list the accounts', S.accounts.error, null, 'crit')
    : S.accounts ? empty('users', 'No accounts', 'Add account logs a second claude or codex in, beside main.', can('accounts.add') ? btn('Add account', 'plus', '', addAccount, 'primary') : null)
      : empty('users', 'Loading the accounts…', '');
}
// accountsBadge is the rail's count: the logged-out ones, else all.
export function accountsBadge() {
  const accts = (S.accounts && S.accounts.accounts) || [];
  const out = accts.filter((a) => !a.logged_in).length;
  return accts.length ? (out ? count(out + ' out', 'warn', null, out + ' not logged in') : count(accts.length)) : null;
}
export default {
  hash: '#/accounts',
  rail: { label: 'Accounts', icon: 'users', order: 0, section: 'system', badge: accountsBadge },
  jump: { key: 'u', label: 'accounts', icon: 'users', order: 3 },
  route: (p) => p[0] === 'accounts' && { view: 'accounts' },
  enter: (r) => { if (r.kind !== 'account' || !can('accounts.login')) return false; login(r.a.tool, r.a.name); return true; },
  load: () => loadAccounts(),
  onEvent: (kind) => { if (kind !== 'changed') { S.mainKey = ''; if (kind === 'usage') renderMain(); } },
  head: accountsHead, cells: accountCells, sig: accountSig, previewRow: accountPreview, empty: accountsEmpty,
  rows: accountRows, preview: () => true,
  cols: () => [['', 'g'], ['Account', 'name'], ['Status', 'state', '144px'], cap('usage') ? ['Limits', 'limits'] : null, ['Running', 'num', '92px'], ['Default for', 'projects', '152px']].filter(Boolean),
};
