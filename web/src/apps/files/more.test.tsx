import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, expect, it } from 'vitest';
import { droppedFiles, filesType, shellQuote, startFileDrag } from '@/sdk';
import { mock, problems, renderApp, setDesktop, startFeeds } from '@/testing';
import texts from './en.json';
import { compare } from './Folders.tsx';
import app from './index.ts';
import filesMock from './mock.ts';
import { clipboard } from './state.ts';
import type { Entry } from './types.ts';

const user = userEvent.setup();
const shop = '/home/robin/shop';
let stop = () => {};
const show = (params: Record<string, unknown> = {}) => {
  stop = startFeeds();
  return renderApp(app, { texts, params: { path: shop, ...params } });
};
const row = (name: string) => screen.findByRole('row', { name: new RegExp(name.replace(/[.()]/g, '\\$&')) });
const act = async (name: string, item: string) => {
  await user.click(await screen.findByRole('button', { name: `Actions for ${name}` }));
  await user.click(await screen.findByRole('menuitem', { name: new RegExp(`^${item}`) }));
};
const sent = (s: Awaited<ReturnType<typeof mock>>, action: string) => s.log.filter((l) => l.action === action).map((l) => l.input as Record<string, unknown>);

afterEach(() => stop());
beforeEach(() => { clipboard.set(null); localStorage.clear(); });

it('FIL-10: finds names and contents, says what was left out, and opens the line', async () => {
  await mock(filesMock);
  const w = await show({ find: true });
  await user.type(await screen.findByRole('textbox', { name: 'Name to search for' }), 'start{Enter}');
  expect(await screen.findByText('Nothing matches.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Search in the contents as well' }));
  expect(await screen.findByRole('button', { name: 'Open main.ts at line 1' })).toBeTruthy();
  expect(await screen.findByText(/2 found\.|1 found\./)).toBeTruthy();
  expect(screen.getByText('Left out: dependency folders.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Search there as well' }));
  await waitFor(() => expect(w.params()).toMatchObject({ find: 'start', q: { inside: true, include: ['dependencies'] } }));
  expect(await problems()).toEqual([]);
});

it('FIL-10-E1, E2: counts while it goes on, can be stopped, and lists closed folders', async () => {
  await mock(filesMock);
  await show({ path: '/', find: 'slow' });
  expect(await screen.findByText(/Still searching\. \d/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Stop' }));
  expect(await screen.findByText(/^Stopped\./)).toBeTruthy();
  await user.clear(screen.getByRole('textbox', { name: 'Name to search for' }));
  await user.type(screen.getByRole('textbox', { name: 'Name to search for' }), 'readme{Enter}');
  const note = await screen.findByText('1 folder was skipped because you may not read it.');
  await user.click(within(note.closest('[role=status]')!).getByRole('button', { name: 'Show them' }));
  expect(await screen.findByText('/root')).toBeTruthy();
});

it('offers the search below when a filter finds nothing', async () => {
  await mock(filesMock);
  const w = await show({ filter: 'main' });
  await user.click(await screen.findByRole('button', { name: 'Search in all subfolders' }));
  expect(await screen.findByText('main.ts')).toBeTruthy();
  expect(w.params().find).toBe('main');
  expect(w.params().filter).toBeUndefined();
});

it('FIL-11: explains, takes the advice for the web server and offers the way back', async () => {
  const s = await mock(filesMock);
  await show();
  await act('src', 'Permissions');
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText(/robin may list the content, add and remove items, and go through\./)).toBeTruthy();
  expect(within(d).getByRole('button', { name: 'Change permissions' }).getAttribute('aria-disabled')).toBe('true');
  await user.click(await within(d).findByRole('button', { name: 'Let www-data read and change this' }));
  await user.click(within(d).getByRole('button', { name: 'Change permissions' }));
  await waitFor(() => expect(sent(s, 'files.rights')).toEqual([{ paths: [`${shop}/src`], inside: true, group: 'www-data', file: { mode: '0060', mask: '0060' }, folder: { mode: '2070', mask: '2070' } }]));
  expect(await screen.findByText('The permissions of 2 items were changed.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(sent(s, 'files.rights.back')).toHaveLength(1));
});

it('FIL-11-E1: asks before every account may change a file, and has a narrower answer', async () => {
  const s = await mock(filesMock);
  await show();
  await act('package.json', 'Permissions');
  const d = await screen.findByRole('dialog');
  await user.click(await within(d).findByRole('button', { name: 'Set single permissions' }));
  await user.click(within(d).getByRole('checkbox', { name: 'Everybody else: Change' }));
  expect(await within(d).findByText('Every account on this server could change these files.')).toBeTruthy();
  expect((within(d).getByRole('textbox', { name: 'Files: Number' }) as HTMLInputElement).value).toBe('646');
  await user.click(within(d).getByRole('button', { name: 'Change permissions' }));
  expect(sent(s, 'files.rights')).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Let only the group change them' }));
  await waitFor(() => expect(within(d).queryByText('Every account on this server could change these files.')).toBeNull());
  expect(await problems()).toEqual([]);
});

it('FIL-12: looks inside, warns, and extracts one entry or everything', async () => {
  const s = await mock(filesMock);
  await show({ path: '/srv/downloads' });
  await act('theme.tar.gz', 'Extract');
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText(/tries to write outside its folder/)).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Choose single entries' }));
  await user.click(within(d).getByRole('checkbox', { name: 'site/logo.svg' }));
  await user.click(within(d).getByRole('button', { name: 'Extract 1 entry' }));
  await waitFor(() => expect(sent(s, 'files.extract')).toEqual([{ path: '/srv/downloads/theme.tar.gz', to: '/srv/downloads', only: ['site/logo.svg'] }]));
  expect(await screen.findByText('1 file was extracted to theme.')).toBeTruthy();
  expect((await screen.findAllByRole('row', { name: /theme/ })).map((x) => x.dataset['key']).sort()).toEqual(['theme', 'theme.tar.gz']);
});

it('FIL-12: compresses what is chosen', async () => {
  const s = await mock(filesMock);
  await show();
  await act('src', 'Compress');
  const d = await screen.findByRole('dialog');
  await user.click(await within(d).findByRole('radio', { name: /Tar with zstd/ }));
  await user.click(within(d).getByRole('button', { name: 'Compress' }));
  await waitFor(() => expect(sent(s, 'files.compress')).toEqual([{ paths: [`${shop}/src`], to: shop, name: 'src.tar.zst', format: 'tar.zst' }]));
  expect(await row('src.tar.zst')).toBeTruthy();
});

it('FIL-14: shows facts and compares a pasted checksum', async () => {
  await mock(filesMock);
  setDesktop({ open: () => true, app: () => undefined, apps: () => [], pin: () => undefined });
  await show();
  await act('app.log', 'Properties');
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText(/Only 4.1 KB/)).toBeTruthy();
  expect(within(d).getByText('node')).toBeTruthy();
  const field = within(d).getByRole('textbox', { name: /Expected value/ });
  await user.click(field);
  await user.paste(`${'cd'.repeat(32)}  app.log`);
  expect(await within(d).findByText('These do not match. The file is different or damaged.')).toBeTruthy();
  await user.clear(field);
  await user.click(field);
  await user.paste(`SHA256: ${'AB'.repeat(32)}`);
  expect(await within(d).findByText('They match. This is exactly the expected file.')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('FIL-16: keeps favourites, labels and recent items', async () => {
  const s = await mock(filesMock);
  await show();
  const side = await screen.findByRole('navigation', { name: 'Places' });
  expect(await within(side).findByText('This folder is gone.')).toBeTruthy();
  await act('src', 'Add to favourites');
  expect(await within(within(side).getByRole('list', { name: 'Favourites' })).findByText('src')).toBeTruthy();
  // The label stands at its file and filters the folder.
  expect(within(await row('README.md')).getByText('Label Later')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'View and order' }));
  (await screen.findByRole('menuitem', { name: 'Only with a label' })).focus();
  await user.keyboard('{ArrowRight}');
  await screen.findByRole('menuitemcheckbox', { name: 'Later' });
  await user.keyboard('{Enter}');
  expect(await screen.findByText('Only items with the label Later')).toBeTruthy();
  await waitFor(() => expect(screen.queryByRole('row', { name: /package\.json/ })).toBeNull());
  await user.dblClick(await row('README.md'));
  await waitFor(() => expect(sent(s, 'files.recent.add')).toEqual([{ path: `${shop}/README.md` }]));
});

it('FIL-22: opens tabs, closes them and brings them back', async () => {
  await mock(filesMock);
  const w = await show();
  fireEvent(await row('src'), new MouseEvent('auxclick', { bubbles: true, button: 1 }));
  expect(await row('main.ts')).toBeTruthy();
  expect(w.params()).toMatchObject({ path: `${shop}/src`, tabs: [shop, `${shop}/src`], at: 1 });
  await user.click(screen.getByRole('tab', { name: 'shop' }));
  expect(await row('package.json')).toBeTruthy();
  fireEvent.keyDown(screen.getByRole('tab', { name: 'src' }), { key: 'Delete' });
  await waitFor(() => expect(w.params().tabs).toBeUndefined());
  await user.click(screen.getByRole('button', { name: 'View and order' }));
  await user.click(await screen.findByRole('menuitem', { name: /Reopen the closed tab/ }));
  expect(await row('main.ts')).toBeTruthy();
});

it('FIL-22: copies and moves to the other side, and not onto itself', async () => {
  const s = await mock(filesMock);
  await show({ two: true, path2: '/home/robin/empty' });
  expect(screen.queryByText('Both sides show the same folder.')).toBeNull();
  const left = screen.getByRole('group', { name: `Left side: ${shop}` });
  await user.click(await within(left).findByRole('row', { name: /package\.json/ }));
  await user.click(within(within(left).getByRole('group', { name: 'To the other side' })).getByRole('button', { name: 'Move to: Right side' }));
  await waitFor(() => expect(sent(s, 'files.transfer')).toEqual([{ paths: [`${shop}/package.json`], to: '/home/robin/empty', move: true }]));
  const right = screen.getByRole('group', { name: 'Right side: /home/robin/empty' });
  expect(await within(right).findByRole('row', { name: /package\.json/ })).toBeTruthy();
});

it('FIL-22-E1: says when both sides show the same folder', async () => {
  const s = await mock(filesMock);
  await show({ two: true });
  expect(await screen.findByText('Both sides show the same folder.')).toBeTruthy();
  const left = screen.getByRole('group', { name: `Left side: ${shop}` });
  await user.click(await within(left).findByRole('row', { name: /package\.json/ }));
  await user.click(within(within(left).getByRole('group', { name: 'To the other side' })).getByRole('button', { name: 'Move to: Right side' }));
  expect(sent(s, 'files.transfer')).toEqual([]);
  expect(await problems()).toEqual([]);
});

it('FIL-22: compares two folders by kind, size and date', () => {
  const e = (name: string, more: Partial<Entry> = {}): Entry => ({ name, kind: 'file', size: 1, modifiedAt: '2026-01-01T00:00:00Z', mode: '0644', owner: 'a', group: 'a', version: '1', ...more });
  expect(compare([e('a'), e('b'), e('c'), e('d')], [e('b'), e('c', { size: 2 }), e('d', { kind: 'folder' }), e('e')]).map((p) => [p.name, p.is])).toEqual([['a', 'left'], ['c', 'differs'], ['d', 'differs'], ['e', 'right']]);
});

it('FIL-23: hands over places and no contents, and quotes them for a shell', () => {
  const data = new Map<string, string>();
  const dataTransfer = { setData: (k: string, v: string) => data.set(k, v), getData: (k: string) => data.get(k) ?? '', types: [filesType], effectAllowed: '' };
  startFileDrag({ dataTransfer } as never, [{ path: '/a b', folder: true }, { path: '/c' }]);
  expect(JSON.parse(data.get(filesType)!)).toEqual(['/a b', '/c']);
  expect(droppedFiles(dataTransfer as never)).toEqual([{ path: '/a b', folder: true }, { path: '/c', folder: false }]);
  data.set(filesType, '[1, "relative", {"a":1}]');
  expect(droppedFiles(dataTransfer as never)).toBeNull();
  expect(shellQuote('/srv/a.txt')).toBe('/srv/a.txt');
  expect(shellQuote('/a; rm -rf $HOME')).toBe("'/a; rm -rf $HOME'");
  expect(shellQuote("/it's")).toBe("'/it'\\''s'");
  expect(shellQuote('/a\nb\x1b')).toBe("$'/a\\x0ab\\x1b'");
  expect(shellQuote('/a\0ffb')).toBe("$'/a\\xffb'");
});
