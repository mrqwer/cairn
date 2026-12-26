// Hub: the team hub's inbox (handoffs, points, decisions, drafts), drawn by
// the inbox UI shared with cairn-desk (hub/inbox.js: window.cairnInbox) over
// /api/hub. Its unread count badges the rail and the phone's bar; handoffs
// waiting on me (input-required, final call) join Needs you on the home.
import { CSRF, S, cap, count, empty, getJSON, h, head, icon, render } from './core.js';
import { hubJoin, reviewCard, startWork } from './settings.js';
const API = '/api/hub';
// HUB is read by the home and the bars; core's S is not ready when this
// module is evaluated.
export const HUB = { unread: 0, waiting: [], joined: false, polled: false };
let node = null, ui = null, opened = '';
// clean drops control and bidi characters: hub text is written by others.
export const clean = (s) => String(s || '').replace(/[\u0000-\u001f\u007f-\u009f\u200e\u200f\u2028-\u202e\u2066-\u2069]/g, ' ');
export async function pollHub() {
  let sig = JSON.stringify([HUB.unread, HUB.waiting.map((v) => v.id + v.state)]);
  try {
    const st = await getJSON(API + '/status');
    HUB.joined = !!st.joined;
    HUB.polled = true;
    HUB.unread = st.unread || 0;
    // filter=waiting: what waits on me, by the inbox's rule (notifypolicy.WaitsOn): the hub
    // names me or my role nobody took yet, or a decision of mine while agents work.
    HUB.waiting = st.joined ? (await getJSON(API + '/handoffs?filter=waiting')) || [] : [];
  } catch { return; /* no hub here: no badge */ }
  if (sig !== JSON.stringify([HUB.unread, HUB.waiting.map((v) => v.id + v.state)])) render();
}
setTimeout(pollHub, 0);
setInterval(pollHub, 30000);
// hubCard is one handoff waiting on me, in Needs you.
export function hubCard(v, go) {
  const open = () => go('#/hub/' + encodeURIComponent(v.id));
  return h('div', { class: 'need warn', tabindex: '0', onclick: open },
    h('div', { class: 'nt' }, icon('send'), h('span', { class: 'nl' }, '#' + v.id + ' ' + clean(v.title))),
    h('div', { class: 'nf' }, h('span', { class: 'tat' }, v.state === 'final-call' ? 'final call: your accept' : v.state === 'submitted' ? 'new: take it' : 'a point needs you'),
      h('span', { class: 'proj' }, clean(v.kind + (v.ref ? ' · ' + v.ref : '') + ' · from ' + v.from))));
}
let desk = null;
function body() {
  if (!node) node = h('div', { class: 'hubwrap' });
  if (!window.cairnInbox) return empty('alert', 'The hub inbox did not load', 'Reload the page.', null, 'crit');
  const id = S.route.id || '';
  // cairn-desk joins from the page, and starts its own agents on a handoff.
  if (cap('desk') && HUB.polled && !HUB.joined) return h('div', { class: 'cards' }, hubJoin(() => { HUB.polled = false; pollHub(); }));
  if (!ui) ui = window.cairnInbox.mount(node, API, { headers: { 'X-Cairn-Csrf': CSRF }, onUnread: (n) => { HUB.unread = n; }, onStartWork: cap('desk') ? startWork : undefined });
  if (id && id !== opened) ui.open(id);
  opened = id;
  if (!cap('desk')) return node;
  if (!desk || desk.id !== id) desk = { id, el: h('div', { class: 'cards' }, node, reviewCard(id)) };
  return desk.el;
}
export default {
  hash: '#/hub',
  rail: { label: 'Hub', icon: 'send', order: 2, section: 'top', module: 'hub', badge: () => (HUB.unread ? count(HUB.unread, 'warn', icon('bell'), HUB.unread + ' unread') : null) },
  jump: { key: 'b', label: 'hub', icon: 'send', order: 4, module: 'hub' },
  route: (p) => p[0] === 'hub' && { view: 'hub', id: p[1] || '' },
  head: () => head('Hub', icon('send', 'lead'), 'Team hub', [h('span', {}, 'handoffs to and from teammates; agents draft, people decide')], []),
  panel: () => true, panelBody: body,
};
