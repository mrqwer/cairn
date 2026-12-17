// The conversation screen's route (run by TestScreensRouteChat with node):
// #/c/<id> is the chat, #/c/<id>/screen its pane; nothing else is.
import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';

const { chatRoute } = await import(pathToFileURL(process.argv[2]).href);
assert.deepEqual(chatRoute(['c', '01ABC']), { view: 'chat', id: '01ABC', tab: 'chat' });
assert.deepEqual(chatRoute(['c', '01ABC', 'screen']), { view: 'chat', id: '01ABC', tab: 'screen' });
assert.deepEqual(chatRoute(['c', '01ABC', 'other']), { view: 'chat', id: '01ABC', tab: 'chat' });
for (const p of [['c'], ['conversations', 'all'], [], ['project', 'c']]) assert.ok(!chatRoute(p), JSON.stringify(p));
console.log('ok');
