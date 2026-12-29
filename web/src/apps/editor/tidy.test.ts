import { expect, it } from 'vitest';
import { languageOf } from './lang.ts';
import { tidyFor, tidyText } from './tidy.ts';
import type { FileInfo } from './types.ts';

const file = (path: string, style?: FileInfo['style']) => ({ path, style }) as FileInfo;
it('tidies as the project says and leaves system files alone', () => {
  expect(tidyFor(file('/srv/a.ts'), 'project')).toBeNull();
  expect(tidyFor(file('/srv/a.ts', { trimSpaces: true }), 'project')).toEqual({ trim: true, finalLine: false });
  expect(tidyFor(file('/srv/a.ts', { trimSpaces: true }), 'off')).toBeNull();
  expect(tidyFor(file('/srv/a.ts'), 'on')).toEqual({ trim: true, finalLine: true });
  expect(tidyFor(file('/etc/fstab'), 'on')).toBeNull();
});
it('counts the lines it changes and keeps line breaks of Markdown', () => {
  expect(tidyText('a \nb\t\nc', { trim: true, finalLine: true }, 'typescript')).toEqual({ text: 'a\nb\nc\n', lines: 3 });
  expect(tidyText('a  \nb', { trim: true, finalLine: false }, 'markdown')).toEqual({ text: 'a  \nb', lines: 0 });
});
it('knows languages by name and first line', () => {
  expect(languageOf('/srv/app.ts')).toBe('typescript');
  expect(languageOf('/usr/bin/deploy', '#!/bin/bash\n')).toBe('shell');
  expect(languageOf('/srv/unknown.zzz')).toBe('plaintext');
});
