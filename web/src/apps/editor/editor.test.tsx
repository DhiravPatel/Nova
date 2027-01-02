import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { mock, onlyPermissions, pressShortcut, problems, renderApp } from '@/testing';
import type { Engine } from './engine.ts';
import texts from './en.json';
import app from './index.ts';
import editorMock from './mock.ts';

// Monaco and CodeMirror need a real browser; a text field does the same work here.
vi.mock('./engine.ts', () => ({
  isTouch: () => false,
  loadEngine: () => {
    const docs = new Map<string, { text: string; readOnly: boolean }>();
    const area = Object.assign(document.createElement('textarea'), { ariaLabel: 'Text' });
    area.setAttribute('aria-label', 'Text');
    let now: string | null = null;
    const draw = () => { const d = now ? docs.get(now) : undefined; area.value = d?.text ?? ''; area.readOnly = d?.readOnly ?? true; };
    const e: Engine = {
      sides: true, helper: null, onChange() {}, onCursor() {}, onPane() {}, onScroll() {}, onWanted() {}, onEdits() {}, unmount() {}, use() {}, mount: (el) => el.append(area), create(k, text, _, o) { docs.set(k, { text, readOnly: o.readOnly }); draw(); }, has: (k) => docs.has(k), show(k) { now = k; draw(); }, text: (k) => docs.get(k)?.text ?? '',
      replace(k, text) { docs.get(k)!.text = text; draw(); e.onEdits(k, null); e.onChange(k); }, edit() {}, setIndent() {}, marks() {}, spot: () => null, top: () => 1, scrollTo() {}, setReadOnly(k, on) { docs.get(k)!.readOnly = on; draw(); }, setLanguage() {}, drop: (k) => void docs.delete(k), goTo: vi.fn(), selection: () => '', insert() {}, run() {}, focus: () => area.focus(), look() {}, recolour() {},
      compare(el, o) { el.textContent = o.theirs; return { mine: () => o.mine, dispose() { el.textContent = ''; } }; }, dispose() {},
    };
    area.addEventListener('input', () => { if (!now) return; docs.get(now)!.text = area.value; e.onEdits(now, null); e.onChange(now); });
    return Promise.resolve(e);
  },
}));
const user = userEvent.setup();
const files = () => (globalThis as unknown as { mockFiles: { outside(p: string, t: string | null): void; text(p: string): string | undefined } }).mockFiles;
const APP = '/srv/shop/src/server.ts';
const area = () => screen.findByRole<HTMLTextAreaElement>('textbox', { name: 'Text' });
const type = async (text: string) => { const a = await area(); fireEvent.input(a, { target: { value: a.value + text } }); };

it('EDT-01: shows the tree, opens a file from it and saves with Control and S', async () => {
  await mock(editorMock);
  await renderApp(app, { texts, params: { root: '/srv/shop' } });
  await user.click(await screen.findByRole('treeitem', { name: /README\.md/ }));
  await waitFor(async () => expect((await area()).value).toContain('# Shop'));
  await type('More.\n');
  expect(await screen.findByRole('tab', { name: /README\.md.*Unsaved/ })).toBeTruthy();
  pressShortcut('mod+s');
  await waitFor(() => expect(files().text('/srv/shop/README.md')).toContain('More.'));
  await waitFor(() => expect(screen.queryByText('Unsaved')).toBeNull());
  expect(await problems()).toEqual([]);
});

it('EDT-01-E1: a file that is not text is not drawn as letters', async () => {
  await mock(editorMock);
  await renderApp(app, { texts, params: { path: '/srv/shop/data.bin' } });
  expect(await screen.findByText('This file is not text.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Show raw view' }));
  await waitFor(async () => expect((await area()).readOnly).toBe(true));
});

it('EDT-02-T02: a change elsewhere is compared and nothing is overwritten unasked', async () => {
  await mock(editorMock);
  await renderApp(app, { texts, params: { path: APP } });
  await waitFor(async () => expect((await area()).value).toContain('listen'));
  await type('// mine\n');
  act(() => files().outside(APP, '// other\n'));
  expect(await screen.findByText('This file was changed on the server.')).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: 'Save file' }));
  expect(await screen.findByRole('region', { name: 'Two versions of server.ts' })).toBeTruthy();
  expect(files().text(APP)).toBe('// other\n');
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Save your text' }));
  await waitFor(() => expect(files().text(APP)).toContain('// mine'));
});

it('EDT-02-E2: a file of somebody else can be read and copied', async () => {
  await mock(editorMock);
  await renderApp(app, { texts, params: { path: '/etc/nginx/nginx.conf' } });
  expect(await screen.findByText('This file belongs to root.')).toBeTruthy();
  expect((await area()).readOnly).toBe(true);
  expect(screen.queryByRole('button', { name: 'Save file' })).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Save a copy' }));
  expect(await screen.findByRole('dialog', { name: /Save/ })).toBeTruthy();
});

it('without the right to write nothing offers to write', async () => {
  const s = await mock(editorMock);
  onlyPermissions(s, ['files.read']);
  await renderApp(app, { texts, params: { path: APP } });
  await waitFor(async () => expect((await area()).value).toContain('listen'));
  expect((await area()).readOnly).toBe(true);
  expect(screen.queryByRole('button', { name: 'Save file' })).toBeNull();
});

it('asks before a tab with unsaved text is closed', async () => {
  await mock(editorMock);
  await renderApp(app, { texts, params: { path: APP } });
  await waitFor(async () => expect((await area()).value).toContain('listen'));
  await type('// mine\n');
  await user.click(await screen.findByRole('button', { name: /Close/, hidden: true }));
  const q = await screen.findByRole('alertdialog', { name: 'Save server.ts before closing?' });
  await user.click(within(q).getByRole('button', { name: 'Keep it open' }));
  expect((await area()).value).toContain('// mine');
});

it('large files open in the viewer and can be searched', async () => {
  await mock(editorMock);
  await renderApp(app, { texts, params: { path: '/srv/shop/access.log' } });
  expect(await screen.findByText(/It opens in the viewer for large files/)).toBeTruthy();
  expect(await screen.findByText(/GET \/item\/0 200/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

const CONF = '/etc/nginx/nginx.conf';
const saveWith = async (reason: string) => {
  pressShortcut('mod+s');
  const d = await screen.findByRole('dialog', { name: /Save nginx.conf with raised rights/ });
  if (reason) await user.type(within(d).getByRole('textbox', { name: /Reason/ }), reason);
  await user.click(within(d).getByRole('button', { name: 'Save file' }));
};
it('FIL-13: changes a protected file with a mark, a reason, a test, a way back and a reload', async () => {
  const s = await mock(editorMock);
  s.handle('services.reload', () => ({ id: 'j' }));
  const w = await renderApp(app, { texts, params: { path: CONF } });
  await user.click(await screen.findByRole('button', { name: 'Change with raised rights' }));
  expect(await screen.findByText('You change a file of root with raised rights.')).toBeTruthy();
  expect(screen.getByText('This file belongs to the package nginx-common.')).toBeTruthy();
  expect(w.params().files).toBeUndefined(); // it is not opened again by itself
  const before = files().text(CONF)!;
  await type('broken {\n');
  await saveWith('');
  expect(await screen.findByText(/Line 7 is not closed/)).toBeTruthy(); // E1
  expect(files().text(CONF)).toBe(before);
  fireEvent.input(await area(), { target: { value: `${before}# more\n` } });
  await waitFor(() => expect(screen.queryByText(/is not closed/)).toBeNull());
  await saveWith('More for the sale');
  await waitFor(() => expect(files().text(CONF)).toBe(`${before}# more\n`));
  expect(s.log.findLast((l) => l.action === 'files.elevated.save')!.input).toMatchObject({ path: CONF, reason: 'More for the sale' });
  expect(s.log.some((l) => l.action.startsWith('editor.draft.store'))).toBe(false);
  await user.click(await screen.findByRole('button', { name: 'Reload nginx.service' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'services.reload')?.input).toEqual({ unit: 'nginx.service' }));
  await user.click(screen.getByRole('button', { name: 'Earlier versions' }));
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('More for the sale')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: /Restore the version from/ }));
  await user.click(within(d).getByRole('button', { name: 'Restore' }));
  await waitFor(() => expect(files().text(CONF)).toBe(before));
  await waitFor(async () => expect((await area()).value).toBe(before));
  expect(await problems()).toEqual([]);
}, 60_000);

it('FIL-13-E2: shows both versions when somebody else changed the protected file', async () => {
  await mock(editorMock);
  await renderApp(app, { texts, params: { path: CONF, raised: true } });
  await screen.findByText('You change a file of root with raised rights.');
  await type('# mine\n');
  act(() => files().outside(CONF, '# theirs\n'));
  await saveWith('');
  expect(await screen.findByText(/This file was changed on the server/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Save your text' }));
  const d = await screen.findByRole('dialog', { name: /Save nginx.conf/ });
  await user.click(within(d).getByRole('button', { name: 'Save file' }));
  await waitFor(() => expect(files().text(CONF)).toContain('# mine'));
});

it('FIL-13: additions go into a new file beside the one of the package', async () => {
  const s = await mock(editorMock);
  await renderApp(app, { texts, params: { path: CONF, raised: true } });
  await user.click(await screen.findByRole('button', { name: 'Write additions there' }));
  await screen.findByRole('tab', { name: /local\.conf/, selected: true });
  await type('gzip on;\n');
  pressShortcut('mod+s');
  await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Save file' }));
  await waitFor(() => expect(files().text('/etc/nginx/conf.d/local.conf')).toBe('gzip on;\n'));
  expect(s.log.findLast((l) => l.action === 'files.elevated.save')!.input).toMatchObject({ version: '' });
});

it('FIL-13: without the right nothing is offered', async () => {
  onlyPermissions(await mock(editorMock), ['files.read', 'files.write']);
  await renderApp(app, { texts, params: { path: CONF } });
  expect(await screen.findByText('This file belongs to root.')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Change with raised rights' })).toBeNull();
});
