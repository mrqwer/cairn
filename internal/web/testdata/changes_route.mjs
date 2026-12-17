// The changes screen's route and the line numbers of a diff (run by
// TestChangesScreenWired with node): #/changes/<project> is its file list,
// #/changes/<project>/<n> the n-th file's diff.
import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';

const { changesRoute, diffLines } = await import(pathToFileURL(process.argv[2]).href);
assert.deepEqual(changesRoute(['changes', 'api']), { view: 'changes', id: 'api', tab: '' });
assert.deepEqual(changesRoute(['changes', 'api', '3']), { view: 'changes', id: 'api', tab: '3' });
assert.deepEqual(changesRoute(['changes']), { view: 'changes', id: '', tab: '' });
for (const p of [['c', 'x'], [], ['project', 'changes']]) assert.ok(!changesRoute(p), JSON.stringify(p));
const ls = diffLines('@@ -3,3 +3,4 @@ fn\n a\n-b\n+B\n+C\n c\n\\ No newline at end of file\n');
assert.deepEqual(ls.map((l) => [l.kind, l.n, l.text]), [['hunk', 0, '@@ -3,3 +3,4 @@ fn'], ['ctx', 3, ' a'], ['del', 4, '-b'], ['add', 4, '+B'], ['add', 5, '+C'], ['ctx', 6, ' c'], ['note', 0, '\\ No newline at end of file']]);
console.log('ok');
