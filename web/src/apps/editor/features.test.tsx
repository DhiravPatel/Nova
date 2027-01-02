import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it, vi } from 'vitest';
import { mock, pressShortcut, problems, renderApp, startFeeds } from '@/testing';
import { entryOf, fits, linkOf, type Desktop } from './DesktopDialog.tsx';
import texts from './en.json';
import { fake } from './fake.ts';
import app from './index.ts';
import editorMock from './mock.ts';

vi.mock('./engine.ts', () => import('./fake.ts'));
const user = userEvent.setup();
const ROOT = '/srv/shop';
const files = () => (globalThis as unknown as { mockFiles: { outside(p: string, t: string | null): void; text(p: string): string | undefined } }).mockFiles;
const area = (n = 1) => screen.findByRole<HTMLTextAreaElement>('textbox', { name: `Text ${n}` });
const begin = async (params: Record<string, unknown> = {}, trusted = false) => {
  const s = await mock(editorMock);
  if (trusted) await s.answer('editor.trust', { trusted: true }, undefined, undefined, 'http');
  return { s, w: await renderApp(app, { texts, params: { root: ROOT, ...params } }) };
};
beforeEach(() => localStorage.clear());

it('EDT-04: searches the project, leaves one place out, replaces and brings everything back', async () => {
  const { s } = await begin();
  pressShortcut('mod+shift+f');
  await user.type(await screen.findByRole('textbox', { name: 'Search for' }), 'shop');
  expect(await screen.findByRole('treeitem', { name: /^\.env/ })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Replace' }));
  await user.type(screen.getByRole('textbox', { name: /Replace with/ }), 'store');
  expect(await problems()).toEqual([]);
  await user.click(await screen.findByRole('button', { name: /^Replace 2 places in 2 files$/ }));
  await waitFor(() => expect(files().text(`${ROOT}/.env`)).toContain('localhost/store'));
  expect(s.log.findLast((l) => l.action === 'editor.replace')!.input).toMatchObject({ path: ROOT, with: 'store' });
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(files().text(`${ROOT}/.env`)).toContain('localhost/shop'));
});

it('EDT-04-E1: names the file that changed in the meantime', async () => {
  await begin({ find: true });
  await user.type(await screen.findByRole('textbox', { name: 'Search for' }), 'shop');
  await screen.findByRole('treeitem', { name: /^\.env/ });
  act(() => files().outside(`${ROOT}/.env`, 'NAME=shop\n'));
  await user.click(screen.getByRole('button', { name: 'Replace' }));
  await user.click(await screen.findByRole('button', { name: /^Replace 2 places/ }));
  expect(await screen.findByText(/left as it is: \.env/)).toBeTruthy();
  expect(files().text(`${ROOT}/.env`)).toBe('NAME=shop\n');
});

it('EDT-05: jumps to a file by a few letters and, without a helper, says that a definition is a text match', async () => {
  await begin();
  pressShortcut('mod+p');
  await user.type(await screen.findByRole('combobox', { name: /Part of the name/ }), 'srv{ArrowDown}{Enter}');
  expect(await screen.findByRole('tab', { name: /server\.ts/, selected: true })).toBeTruthy();
  await waitFor(async () => expect((await area()).value).toContain('listen'));
  fake.spot = { key: `${ROOT}/src/server.ts`, at: { line: 2, character: 1 }, end: { line: 2, character: 1 }, word: 'port' };
  act(() => fake.engine!.onWanted('define'));
  expect(await screen.findByText('Exact jumps are not available. These are text matches.')).toBeTruthy();
  expect(await screen.findByRole('tab', { name: /app\.ts/, selected: true })).toBeTruthy();
  await waitFor(() => expect(fake.went.at(-1)).toBe(12));
  pressShortcut('ctrl+alt+ArrowLeft');
  expect(await screen.findByRole('tab', { name: /server\.ts/, selected: true })).toBeTruthy();
});

it('EDT-05: a definition in a dependency opens only for reading and is not kept', async () => {
  const { s, w } = await begin({ path: `${ROOT}/src/server.ts` });
  s.handle('editor.define', () => ({ symbols: [{ name: 'pad', kind: 'function', path: 'node_modules/left/index.js', line: 1, col: 0, dep: true }] }));
  await waitFor(async () => expect((await area()).value).toContain('listen'));
  fake.spot = { key: `${ROOT}/src/server.ts`, at: { line: 0, character: 1 }, end: { line: 0, character: 1 }, word: 'pad' };
  act(() => fake.engine!.onWanted('define'));
  expect(await screen.findByText(/belongs to a dependency/)).toBeTruthy();
  await waitFor(async () => expect((await area()).value).toContain('pad'));
  expect((await area()).readOnly).toBe(true);
  expect(screen.queryByRole('button', { name: 'Save file' })).toBeNull();
  expect(w.params()['files']).toEqual([`${ROOT}/src/server.ts`]);
});

// Before the tests that change src/app.ts: an unsaved text stays as a draft, and then the place in it counts as old.
it('EDT-18: runs a task, leads from its output to the line and puts the mistake into the list', async () => {
  await begin({ panel: 'tasks' }, true);
  await user.click(await screen.findByRole('button', { name: 'Run test' }));
  expect(await screen.findByText('Failed with code 2')).toBeTruthy();
  expect(await screen.findByRole('log', { name: 'Output of test' })).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(screen.getByRole('list', { name: 'Places with mistakes' })).getByRole('button'));
  expect(await screen.findByRole('tab', { name: /app\.ts/, selected: true })).toBeTruthy();
  await waitFor(() => expect(fake.marks.get(`${ROOT}/src/app.ts`)).toMatchObject([{ line: 12, source: 'TypeScript' }]));
});

it('EDT-06: runs nothing before the folder is trusted, then starts the helper with its costs and shows its marks', async () => {
  const { s } = await begin({ path: `${ROOT}/src/server.ts` });
  const asked: unknown[] = [];
  s.stream('editor.help', (input, x) => {
    asked.push(input);
    x.send({ state: { kind: 'typescript', title: 'TypeScript', phase: 'ready', memoryMB: 180, limitMB: 375, triggers: ['.'], signature: ['('] } });
    x.onIn((m) => {
      const d = m as { do: string; path: string; version: number };
      if (d.do === 'open') x.send({ problems: { path: d.path, version: d.version, items: [{ range: { start: { line: 2, character: 0 }, end: { line: 2, character: 3 } }, severity: 'error', message: 'Cannot find app.', source: 'TypeScript' }] } });
    });
  });
  await user.click(await screen.findByRole('button', { name: 'Trust this project' }));
  const go = await screen.findByRole('button', { name: 'Start help for TypeScript' });
  expect(asked).toEqual([]);
  expect(screen.getByText(/It needs about 400.* of memory/)).toBeTruthy();
  await user.click(go);
  expect(await screen.findByRole('button', { name: /Language helper: TypeScript 180/ })).toBeTruthy();
  await waitFor(() => expect(fake.marks.get(`${ROOT}/src/server.ts`)).toMatchObject([{ line: 3, col: 1, message: 'Cannot find app.' }]));
  expect(await problems()).toEqual([]);
});

it('EDT-07: lists what the checker found, names the missing one, and fades entries after a change', async () => {
  await begin({ path: `${ROOT}/src/server.ts`, panel: 'problems' }, true);
  await user.click(await screen.findByRole('button', { name: 'Check project' }));
  expect(await screen.findByRole('treeitem', { name: /Unexpected console statement/ })).toBeTruthy();
  expect(screen.getByText('This project uses a checker that is not installed.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  const a = await area();
  fireEvent.input(a, { target: { value: `// new\n${a.value}` } });
  expect(await screen.findByText('Changed since')).toBeTruthy();
  expect(fake.marks.get(`${ROOT}/src/server.ts`)).toEqual([]);
});

it('EDT-07: the errors of a failed build stand in the list', async () => {
  const s = await mock(editorMock);
  s.handle('apps.list', () => ({ apps: [{ name: 'shop', project: 'p1', envs: [{ last: { id: 'r1', state: 'failed', startedAt: '2026-01-01T00:00:00Z' } }] }] }));
  s.stream('releases.log', (_, x) => x.send({ lines: [{ n: 1, step: 'build', at: '', text: 'src/app.ts(12,7): error' }] }));
  await renderApp(app, { texts, params: { root: ROOT, panel: 'problems' } });
  await user.click(await screen.findByRole('button', { name: 'Show its errors here' }));
  expect(await screen.findByRole('treeitem', { name: /Type is not a number/ })).toBeTruthy();
  expect(s.log.findLast((l) => l.action === 'editor.output.read')!.input).toEqual({ path: ROOT, lines: ['src/app.ts(12,7): error'] });
});

it('EDT-08: asks once which tool counts, shows the first change and leaves the text alone on an error', async () => {
  await begin({ path: `${ROOT}/src/server.ts` }, true);
  const a = await area();
  await waitFor(() => expect(a.value).toContain('listen'));
  fireEvent.input(a, { target: { value: "const a = 'x';   \n" } });
  pressShortcut('alt+shift+f');
  await user.click(within(await screen.findByRole('dialog', { name: /Which tool/ })).getByRole('button', { name: 'Prettier' }));
  const d = await screen.findByRole('dialog', { name: 'Format server.ts with Prettier?' });
  expect(a.value).toContain("'x'");
  await user.click(within(d).getByRole('button', { name: 'Format text' }));
  await waitFor(() => expect(a.value).toBe('const a = "x";\n'));
  fireEvent.input(a, { target: { value: 'broken (  \n' } });
  pressShortcut('alt+shift+f');
  expect(await screen.findByText(/cannot be formatted, because line 1/)).toBeTruthy();
  expect(a.value).toBe('broken (  \n');
});

it('EDT-09: shows one text in two parts, keeps the arrangement, pins and opens a closed tab again', async () => {
  const { w } = await begin({ files: [`${ROOT}/README.md`, `${ROOT}/src/app.ts`], on: `${ROOT}/src/app.ts` });
  await waitFor(async () => expect((await area()).value).toContain('process.env'));
  pressShortcut('mod+\\');
  const two = await area(2);
  await waitFor(() => expect(two.value).toContain('process.env'));
  fireEvent.input(two, { target: { value: '// both\n' } });
  expect((await area()).value).toBe('// both\n');
  await waitFor(() => expect(w.params()['layout']).toMatchObject({ panes: [{ tabs: [`${ROOT}/README.md`, `${ROOT}/src/app.ts`] }, { tabs: [`${ROOT}/src/app.ts`] }], at: 1 }));
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'More for this file' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Put all files into one part' }));
  await waitFor(() => expect(screen.getAllByRole('tablist')).toHaveLength(1));
  const tab = screen.getByRole('tab', { name: /README/ });
  tab.focus();
  await user.keyboard('{Delete}');
  await waitFor(() => expect(screen.queryByRole('tab', { name: /README/ })).toBeNull());
  pressShortcut('alt+shift+t');
  expect(await screen.findByRole('tab', { name: /README/, selected: true })).toBeTruthy();
});

it('EDT-12-E2: watches the service after a change and shows both versions when the old one came back', async () => {
  const conf = '/etc/nginx/nginx.conf';
  const s = await mock(editorMock);
  const end = startFeeds();
  const save = { path: conf, version: 'v2', size: 5, kept: 'k1', service: 'nginx.service', checker: 'nginx' };
  s.handle('files.elevated.save', () => save);
  s.handle('editor.config.take', () => {
    setTimeout(() => s.job({ id: 'j1', state: 'failed', error: { code: 'EDT-12-E2', message: 'The site stopped answering after the change. The old version was put back.' } }), 30);
    return s.job({ id: 'j1', title: 'Apply the settings of nginx' });
  });
  await renderApp(app, { texts, params: { path: conf, raised: true } });
  await screen.findByText('You change a file of root with raised rights.');
  const a = await area();
  fireEvent.input(a, { target: { value: '# new\n' } });
  pressShortcut('mod+s');
  await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Save file' }));
  await user.click(await screen.findByRole('button', { name: 'Reload and watch for a minute' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'editor.config.take')!.input).toEqual({ path: conf, service: 'nginx.service', kept: 'k1', version: 'v2', watch: true }));
  expect(await screen.findByText(/The old version was put back/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Compare both versions' }));
  expect(await screen.findByRole('region', { name: 'Two versions of nginx.conf' })).toBeTruthy();
  end();
});

it('EDT-14: shows a document beside its source and a picture as a picture', async () => {
  const { w } = await begin({ path: `${ROOT}/README.md` });
  await user.click(await screen.findByRole('button', { name: 'Show preview' }));
  expect(await screen.findByRole('region', { name: 'Preview of README.md' })).toBeTruthy();
  const frame = screen.getByTitle<HTMLIFrameElement>('Preview of README.md');
  expect(frame.getAttribute('sandbox')).toBe('allow-same-origin'); // and no scripts
  w.unmount();
  await renderApp(app, { texts, params: { path: `${ROOT}/logo.png` } });
  expect(await screen.findByRole('img', { name: 'Preview of logo.png' })).toBeTruthy();
});

it('EDT-15: a setting counts at once, can be reset, and an import names what has no counterpart', async () => {
  const { s } = await begin({ ask: 'style' });
  const d = await screen.findByRole('dialog', { name: 'Look and keys' });
  await user.type(within(d).getByRole('textbox', { name: 'Search settings' }), 'minimap');
  await user.click(await within(d).findByRole('switch', { name: 'Overview strip' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'editor.style.save')!.input).toEqual({ path: ROOT, here: false, values: { minimap: true } }));
  await user.click(await within(d).findByRole('button', { name: 'Reset Overview strip' }));
  await waitFor(() => expect(within(d).getByText('Standard value.')).toBeTruthy());
  expect(await problems()).toEqual([]);
  const input = d.querySelector<HTMLInputElement>('input[type=file]')!;
  await user.upload(input, new File(['{ "editor.fontSize": 18, "workbench.colorTheme": "X" }'], 'settings.json', { type: 'application/json' }));
  expect(await within(d).findByText('1 of 2 settings have no counterpart.')).toBeTruthy();
});

const desktop: Desktop = { account: 'robin', port: 2222, path: '/srv/a b#?&x', name: 'Shop\nHost *', ssh: 'open' };
it('EDT-17: strange names can add nothing to the link or to the entry for SSH', () => {
  expect(linkOf('vscode', desktop, 'shop.example.com')).toBe('vscode://vscode-remote/ssh-remote+robin@shop.example.com:2222/srv/a%20b%23%3F%26x');
  expect(linkOf('jetbrains', desktop, 'shop.example.com')).toContain('projectPath=%2Fsrv%2Fa%20b%23%3F%26x');
  expect(entryOf(desktop, 'shop.example.com').split('\n').filter((l) => l.startsWith('Host '))).toEqual(['Host nova-shop-host']);
  for (const bad of ['', '-oProxyCommand=x', 'a b', 'a\nb', 'a/b', 'a@b', '$(x)']) expect(fits(bad)).toBe(false);
  expect(fits('shop.example.com') && fits('10.0.0.1') && fits('2001:db8::1')).toBe(true);
});
it('EDT-17: explains the manual way and where the connection ends', async () => {
  await begin({ ask: 'desktop' });
  const d = await screen.findByRole('dialog', { name: 'Open in a desktop editor' });
  expect(await within(d).findByRole('button', { name: 'Open in Visual Studio Code' })).toBeTruthy();
  expect(within(d).getByText(/It can neither limit nor record it/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});
