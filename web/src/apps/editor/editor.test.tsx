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
      sides: true, onChange() {}, onCursor() {}, mount: (el) => el.append(area), create(k, text, _, o) { docs.set(k, { text, readOnly: o.readOnly }); draw(); }, has: (k) => docs.has(k), show(k) { now = k; draw(); }, text: (k) => docs.get(k)?.text ?? '',
      replace(k, text) { docs.get(k)!.text = text; draw(); e.onChange(k); }, setReadOnly(k, on) { docs.get(k)!.readOnly = on; draw(); }, setLanguage() {}, drop: (k) => void docs.delete(k), goTo: vi.fn(), selection: () => '', insert() {}, run() {}, focus: () => area.focus(), look() {}, recolour() {},
      compare(el, o) { el.textContent = o.theirs; return { mine: () => o.mine, dispose() { el.textContent = ''; } }; }, dispose() {},
    };
    area.addEventListener('input', () => { if (!now) return; docs.get(now)!.text = area.value; e.onChange(now); });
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
  await renderApp(app, { texts, params: { path: '/srv/shop/logo.png' } });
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
