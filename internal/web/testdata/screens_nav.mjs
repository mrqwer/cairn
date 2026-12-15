// A behaviour test of nav.js (run by TestJSScreensNav with node): a screen
// added to the screens gets its rail item, its g jump and its palette
// "go:" entry; a module gate hides them; two screens on one g key, or a
// screen on a built-in key, throw.
import assert from 'node:assert/strict';

import { pathToFileURL } from 'node:url';

const { navOf, goEntries } = await import(pathToFileURL(process.argv[2]).href);
const home = { hash: '#/', rail: { label: 'Home', icon: 'home', order: 0, section: 'top' }, jump: { key: 'w', label: 'home', icon: 'home', order: 0 } };
const fake = { hash: '#/fake', rail: { label: 'Fake', icon: 'pulse', order: 2, section: 'system', module: 'servers' }, jump: { key: 'f', label: 'fake', icon: 'pulse', order: 9 } };
const plain = { hash: '#/plain' }; // no rail item, no jump

let n = navOf({ home, fake, plain }, null, ['g', 'd']);
assert.deepEqual(n.rail.map((x) => [x.view, x.label, x.hash, x.section]), [['home', 'Home', '#/', 'top'], ['fake', 'Fake', '#/fake', 'system']]);
assert.deepEqual(goEntries(n.jumps), [{ key: 'g w', label: 'go: home', hash: '#/', icon: 'home' }, { key: 'g f', label: 'go: fake', hash: '#/fake', icon: 'pulse' }]);

n = navOf({ home, fake }, ['servers'], []);
assert.equal(n.rail.length, 2);
n = navOf({ home, fake }, ['notes'], []);
assert.deepEqual(n.rail.map((x) => x.view), ['home'], 'a screen of a module that is off has no rail item');
assert.deepEqual(n.jumps.map((x) => x.view), ['home'], 'nor a jump');

assert.throws(() => navOf({ home, fake, dup: { hash: '#/dup', jump: { key: 'f', label: 'dup', order: 1 } } }, null, []), /g f of dup is taken by fake/);
assert.throws(() => navOf({ home, fake }, null, ['f']), /g f of fake is taken by a built-in jump/);
console.log('ok');
