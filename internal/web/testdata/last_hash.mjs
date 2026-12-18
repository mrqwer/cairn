// The screen remembered for the next start (run by TestLastHashNoQuery
// with node): only the hash path, never a query (?quote= holds pasted
// text, ?sel=&do= a pending action).
import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';

const { lastHash } = await import(pathToFileURL(process.argv[2]).href);
assert.equal(lastHash('#/c/01ABC?quote=' + encodeURIComponent('a secret line')), '#/c/01ABC');
assert.equal(lastHash('#/conversations/all?sel=a,b&do=agents.archive'), '#/conversations/all');
assert.equal(lastHash('#/changes/app'), '#/changes/app');
assert.equal(lastHash('#/c/01ABC/screen'), '#/c/01ABC/screen');
assert.equal(lastHash(''), '#/');
assert.equal(lastHash('#/?x=1'), '#/');
console.log('ok');
