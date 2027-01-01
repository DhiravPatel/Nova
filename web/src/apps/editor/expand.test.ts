import { expect, it } from 'vitest';
import { expand } from './expand.ts';
import { fit, rank } from './Jump.tsx';

it('EDT-04-T01: the preview of a replacement is what the server will write', () => {
  const g = ['name(a, b)', 'a', 'b'];
  for (const [put, out] of [['$2, $1', 'b, a'], ['<$&>', '<name(a, b)>'], ['$$1', '$1'], ['a\\nb\\t\\\\', 'a\nb\t\\'], ['$9', '$9'], ['$10', 'a0'], ['$', '$'], ['\\d', '\\d']] as const) expect(expand(put, true, g)).toBe(out);
  expect(expand('$1\\n', false, g)).toBe('$1\\n');
});
it('EDT-05-T01: names are found with gaps, and files of the last hour stand in front', () => {
  expect(fit('src/tools/style.ts', 'sts')).not.toBeNull();
  expect(fit('src/app.ts', 'zzz')).toBeNull();
  const l = ['docs/server.md', 'src/server.ts', 'src/observer.ts', 'test/server.ts'];
  expect(rank(l, (x) => x, 'server')).toEqual(['src/server.ts', 'docs/server.md', 'test/server.ts', 'src/observer.ts']);
  expect(rank(l, (x) => x, 'server', (x) => (x === 'test/server.ts' ? 0 : 9))[0]).toBe('test/server.ts');
});
