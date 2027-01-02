import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { fault } from '@/mock';
import type { AppDef } from '@/sdk';
import { mock, onlyPermissions, problems, renderApp, startFeeds, setDesktop } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import filesMock from './mock.ts';
import { clipboard } from './state.ts';
import { uploads } from './uploads.ts';

const user = userEvent.setup();
const shop = '/home/robin/shop';
let stop = () => {};
const show = (params: Record<string, unknown> = {}) => {
  stop = startFeeds();
  return renderApp(app, { texts, params: { path: shop, ...params } });
};
const row = (name: string) => screen.findByRole('row', { name: new RegExp(name.replace(/[.()]/g, '\\$&')) });
const act = async (name: string, item: string | RegExp) => {
  await user.click(await screen.findByRole('button', { name: `Actions for ${name}` }));
  await user.click(await screen.findByRole('menuitem', { name: typeof item === 'string' ? new RegExp(`^${item}`) : item }));
};
const sent = (s: Awaited<ReturnType<typeof mock>>, action: string) => s.log.filter((l) => l.action === action).map((l) => l.input as Record<string, unknown>);

afterEach(() => stop());
beforeEach(() => {
  uploads.set([]);
  clipboard.set(null);
  localStorage.clear();
});

it('FIL-01-T01: opens the home folder and goes into folders', async () => {
  await mock(filesMock);
  const w = await renderApp(app, { texts });
  await user.dblClick(await row('shop'));
  expect(await row('package.json')).toBeTruthy();
  expect(w.params().path).toBe(shop);
  // Folders first, and a word about what is hidden.
  expect(screen.getAllByRole('row').map((r) => r.dataset['key']).filter(Boolean).slice(0, 2)).toEqual(['node_modules', 'src']);
  expect(await screen.findByText('6 items · 1 hidden item')).toBeTruthy();
  expect(await screen.findByText(/9.4 GB of 64 GB free/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('FIL-01-T02: explains a folder that may not be read', async () => {
  await mock(filesMock);
  await show({ path: '/root' });
  expect(await screen.findByText(/This folder belongs to root/)).toBeTruthy();
  expect(screen.getByText(/group root, with the mode 0700/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('FIL-01-T03: opens the nearest parent of a folder that is gone', async () => {
  await mock(filesMock);
  const w = await show({ path: `${shop}/old/deeper` });
  expect(await row('package.json')).toBeTruthy();
  expect(w.params().path).toBe(shop);
  expect(screen.getByText('This folder was moved or deleted.')).toBeTruthy();
});

it('FIL-01: remembers the view and the hidden files', async () => {
  const s = await mock(filesMock);
  await show();
  await row('package.json');
  await user.click(screen.getByRole('button', { name: 'View and order' }));
  await user.click(await screen.findByRole('menuitemcheckbox', { name: 'Show hidden files' }));
  expect(await row('.env')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'View and order' }));
  await user.click(await screen.findByRole('menuitemcheckbox', { name: 'Grid' }));
  expect(await screen.findByRole('option', { name: /package\.json/ })).toBeTruthy();
  expect(sent(s, 'files.prefs.set')).toEqual([{ hidden: true }, { kind: 'usual', view: 'grid', sort: 'name', descending: false, mixed: false }]);
  expect(await problems()).toEqual([]);
});

it('FIL-01: follows changes made elsewhere', async () => {
  const s = await mock(filesMock);
  await show();
  await row('package.json');
  await s.answer('files.create', { folder: shop, name: 'elsewhere.txt', kind: 'file' }, undefined, undefined, 'http');
  expect(await row('elsewhere.txt')).toBeTruthy();
});

it('FIL-02: shows text beside the list and offers to follow it', async () => {
  await mock(filesMock);
  await show({ show: 'app.log' });
  expect(await screen.findByText(/GET \/cart 200/)).toBeTruthy();
  await user.click(screen.getByRole('checkbox', { name: 'Follow new lines' }));
  expect(await screen.findByText(/12:00:04 GET/, {}, { timeout: 3000 })).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('FIL-02-T04: covers secrets until the person decides', async () => {
  const s = await mock(filesMock);
  await show({ show: '.env' });
  expect(await screen.findByText(/STRIPE_KEY=•/)).toBeTruthy();
  expect(document.body.textContent).not.toContain('sk_live_1');
  await user.click(screen.getByRole('button', { name: 'Show the values' }));
  expect(await screen.findByText(/sk_live_1/)).toBeTruthy();
  expect(sent(s, 'files.reveal')).toHaveLength(1);
});

it('FIL-02-T02: says when an image is damaged', async () => {
  await mock(filesMock);
  await show({ path: '/home/robin/photos', show: 'photo-1.jpg' });
  fireEvent.error(await screen.findByRole('img', { name: 'Picture photo-1.jpg' }));
  expect(await screen.findByText('This image could not be shown. The file may be damaged.')).toBeTruthy();
});

it('FIL-03: creates, points out duplicates and takes it back', async () => {
  const s = await mock(filesMock);
  await show();
  await row('package.json');
  await user.click(screen.getByRole('button', { name: 'Create' }));
  const field = await screen.findByRole('textbox', { name: /^Name/ });
  await user.type(field, 'src');
  await user.tab();
  expect(await screen.findByText('There is already a folder called “src”.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Create folder' }));
  expect(sent(s, 'files.create')).toHaveLength(0);
  expect(await problems()).toEqual([]);
  await user.clear(field);
  await user.type(field, '.cache');
  expect(await screen.findByText(/stays visible until you leave/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Create folder' }));
  expect(await row('.cache')).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(screen.queryByRole('row', { name: /\.cache/ })).toBeNull());
});

const pick = async (files: File[]) => {
  await user.click(await screen.findByRole('button', { name: 'Upload' }));
  await screen.findByRole('button', { name: 'Choose files' });
  fireEvent.change(document.querySelector('input[type=file]')!, { target: { files } });
};
it('FIL-04-T01: sends small files in one pack and large ones in pieces', async () => {
  const s = await mock(filesMock);
  await show();
  await row('package.json');
  await pick([new File(['a'], 'a.txt'), new File(['bb'], 'b.txt'), new File([new Uint8Array(9 << 20)], 'big.bin')]);
  expect(await screen.findByText('3 files were uploaded.', {}, { timeout: 20_000 })).toBeTruthy();
  expect(await row('big.bin')).toBeTruthy();
  expect(sent(s, 'files.upload.pack')).toHaveLength(1);
  expect(sent(s, 'files.upload.piece').map((p) => p.index).sort()).toEqual([0, 1]);
  expect(uploads.get()[0]).toMatchObject({ state: 'done', doneFiles: 3, sent: 3 + (9 << 20) });
});

it('FIL-04-T07: asks once about names in use', async () => {
  const s = await mock(filesMock);
  await show();
  await row('package.json');
  await pick([new File(['{}'], 'package.json'), new File(['x'], 'README.md')]);
  expect(await screen.findByText(/2 names are already in use/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('radio', { name: /Skip them/ }));
  await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Upload' }));
  await waitFor(() => expect(sent(s, 'files.upload.begin')[0]).toMatchObject({ conflict: 'skip', files: 2 }));
});

it('FIL-04-T02: pauses without a connection and sends only what is missing', async () => {
  const s = await mock(filesMock);
  let cut = true;
  s.handle('files.upload.piece', ({ index }) => {
    if (index === 1 && cut) throw fault('OFFLINE', 'gone');
    return { index };
  });
  await show({ tab: 'transfers' });
  const { start } = await import('./uploads.ts');
  start(shop, [{ path: 'big.bin', file: new File([new Uint8Array(17 << 20)], 'big.bin') }]);
  expect(await screen.findByText('Upload paused. It continues when you are back online.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  cut = false;
  await waitFor(() => expect(uploads.get()[0]).toMatchObject({ state: 'done', sent: 17 << 20 }));
  // Only the piece that was cut off is sent again.
  expect(sent(s, 'files.upload.piece').map((p) => p.index).filter((i) => i !== 1).sort()).toEqual([0, 2]);
});

it('FIL-04-T04: sends a damaged piece again and gives up after three times', async () => {
  const s = await mock(filesMock);
  s.handle('files.upload.piece', () => { throw fault('FIL-04-E3', 'It arrived damaged.', { status: 422 }); });
  const { start } = await import('./uploads.ts');
  await show({ tab: 'transfers' });
  start(shop, [{ path: 'video.mp4', file: new File([new Uint8Array(2 << 20)], 'video.mp4') }, { path: 'ok.txt', file: new File(['x'], 'ok.txt') }]);
  expect(await screen.findByText('1 file did not arrive.')).toBeTruthy();
  expect(sent(s, 'files.upload.piece')).toHaveLength(3);
  await waitFor(() => expect(uploads.get()[0]).toMatchObject({ state: 'done', doneFiles: 1, failed: [{ path: 'video.mp4' }] }));
});

it('FIL-05-T04: names secrets before a download', async () => {
  await mock(filesMock);
  await show({ path: '/home/robin' });
  await act('shop', 'Download');
  expect(await screen.findByText('1 file looks like it holds keys or passwords.')).toBeTruthy();
  expect(screen.getByRole('checkbox', { name: /Leave out dependency folders/ })).toBeTruthy();
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
    expect(JSON.parse(new URL(this.href).searchParams.get('input')!)).toEqual({ paths: [shop], format: 'zip', leaveOut: ['dependencies', 'builds'] });
  });
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Download' }));
  expect(click).toHaveBeenCalledOnce();
  click.mockRestore();
});

it('FIL-06: shows every new name before it renames', async () => {
  const s = await mock(filesMock);
  await show({ path: '/home/robin/photos' });
  // A folder of pictures starts as a grid.
  await user.click(await screen.findByRole('option', { name: /photo-1\.jpg/ }));
  await user.keyboard('{Control>}a{/Control}');
  await user.click(screen.getByRole('button', { name: 'Actions' }));
  await user.click(await screen.findByRole('menuitem', { name: /^Rename/ }));
  await user.type(await screen.findByRole('textbox', { name: /^Find/ }), 'photo');
  await user.type(screen.getByRole('textbox', { name: /^Replace with/ }), 'trip');
  expect(await screen.findByText('trip-12.jpg')).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: 'Rename 12 items' }));
  expect(await screen.findByRole('option', { name: /trip-7\.jpg/ })).toBeTruthy();
  expect(sent(s, 'files.rename')[0]).toMatchObject({ pattern: 'replace' });
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  expect(await screen.findByRole('option', { name: /photo-7\.jpg/ })).toBeTruthy();
});

it('FIL-06-T03: names the program that uses the file', async () => {
  await mock(filesMock);
  await show();
  await act('app.log', 'Rename');
  expect(await screen.findByText(/“app.log” is open in node, which will keep writing/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('FIL-07: copies through the clipboard and asks about names once', async () => {
  const s = await mock(filesMock);
  const w = await show();
  await act('README.md', /^Copy(⌘|Ctrl| ?\W|$)(?!.*(or|path))/);
  expect(await screen.findByText('1 item is ready to be pasted as a copy.')).toBeTruthy();
  await user.dblClick(await row('src'));
  await waitFor(() => expect(w.params().path).toBe(`${shop}/src`));
  await user.click(await screen.findByRole('button', { name: 'Paste 1 item' }));
  expect(await row('README.md')).toBeTruthy();
  expect(await screen.findByText('1 item is in its new place.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Paste 1 item' }));
  const d = await screen.findByRole('dialog', {}, { timeout: 3000 }).catch(() => null);
  expect(d).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d!).getByRole('radio', { name: /Keep both/ }));
  await user.click(within(d!).getByRole('button', { name: 'Copy 1 item' }));
  expect(await row('README (2).md')).toBeTruthy();
  expect(sent(s, 'files.transfer')).toHaveLength(3);
});

it('FIL-08: moves to the trash, brings back, and helps when the old folder is gone', async () => {
  await mock(filesMock);
  await show();
  await user.click(await row('README.md'));
  await user.click(await screen.findByRole('button', { name: 'Move to trash' }));
  await waitFor(() => expect(screen.queryByRole('row', { name: /README/ })).toBeNull());
  await user.click(screen.getByRole('tab', { name: /Trash/ }));
  expect(await row('README.md')).toBeTruthy();
  expect(screen.getByText('30 days')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await act('README.md', /^Restore$/);
  expect(await screen.findByText('README.md is back in /home/robin/shop.')).toBeTruthy();
  expect(await screen.findByText('The trash is empty.')).toBeTruthy();
});

it('FIL-08-T03: offers to create the old folder again', async () => {
  const s = await mock(filesMock);
  for (const p of [`${shop}/src/main.ts`, `${shop}/src`]) await s.answer('files.trash', { paths: [p] }, undefined, undefined, 'http');
  await show({ tab: 'trash' });
  await act('main.ts', /^Restore$/);
  expect(await screen.findByText('The folder this came from is gone.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Restore 1 item' }));
  expect(await screen.findByText(/main\.ts is back/)).toBeTruthy();
});

it('FIL-09: names what will be lost and wants the name typed', async () => {
  const s = await mock(filesMock);
  await show();
  await act('src', 'Delete permanently');
  const d = await screen.findByRole('alertdialog');
  expect(within(d).getByText(/1 file in 1 folder/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.type(within(d).getByRole('textbox'), 'src');
  await user.click(within(d).getByRole('button', { name: 'Delete src' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  expect(await screen.findByText(/1 file was deleted/)).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'files.delete').at(-1)!.confirm).toEqual({ object: 'src' });
  await waitFor(() => expect(screen.queryByRole('row', { name: /^src/ })).toBeNull());
});

it('shows only what the person may do', async () => {
  const s = await mock(filesMock);
  onlyPermissions(s, ['files.read']);
  await show();
  await user.click(await screen.findByRole('button', { name: 'Actions for README.md' }));
  expect((await screen.findAllByRole('menuitem')).map((m) => m.textContent)).toEqual(['OpenEnter', 'Download', 'Label', 'Add to favourites', 'PropertiesAlt+Enter', 'Copy path']);
  expect(screen.queryByRole('button', { name: 'Upload' })).toBeNull();
});

it('CTR-19: shows the volumes of containers among the places', async () => {
  const s = await mock(filesMock, ({ handle }) => {
    handle('containers.list', () => ({ engines: [{ kind: 'docker', name: 'Docker', use: 'full' }], rows: [] }));
    handle('volumes.list', () => ({ volumes: [{ name: 'shop_data', kind: 'local', label: 'Orders' }, { name: 'nas', kind: 'network' }] }));
  });
  const open = vi.fn(() => true);
  setDesktop({ open, app: () => undefined, apps: () => [{ id: 'containers' } as AppDef], pin() {} });
  await show();
  await screen.findByRole('navigation', { name: 'Places' });
  expect(s.log.some((l) => l.action === 'volumes.list')).toBe(false); // the engine is asked when somebody looks
  await user.click(await screen.findByRole('button', { name: 'Volumes of containers' }));
  await user.click(await screen.findByRole('button', { name: 'Orders' }));
  expect(open).toHaveBeenCalledWith('containers', expect.objectContaining({ section: 'volumes', volume: 'shop_data' }), undefined);
  expect(screen.queryByRole('button', { name: 'nas' })).toBeNull();
  setDesktop({ open: () => false, app: () => undefined, apps: () => [], pin() {} });
});

it('DBS-21: opens a SQLite file as a database', async () => {
  await mock(filesMock);
  const open = vi.fn(() => true);
  setDesktop({ open, app: () => undefined, apps: () => [{ id: 'databases' } as AppDef], pin() {} });
  await show({ path: '/srv/website' });
  await act('data.db', 'Open as database');
  expect(open).toHaveBeenCalledWith('databases', expect.objectContaining({ file: '/srv/website/data.db' }), undefined);
  setDesktop({ open: () => false, app: () => undefined, apps: () => [], pin() {} });
});
