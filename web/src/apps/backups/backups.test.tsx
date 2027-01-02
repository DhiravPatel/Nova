import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { fault } from '@/mock';
import type { AppDef } from '@/sdk';
import { mock, onlyPermissions, problems, renderApp, setDesktop } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import backups, { backups as make } from './mock.ts';
import type { Overview } from './types.ts';
import { reachOf } from './work.tsx';

const user = userEvent.setup();
type Server = Awaited<ReturnType<typeof mock>>;
const sent = (s: Server, action: string) => s.log.filter((l) => l.action === action);
const lastOf = (s: Server, action: string) => sent(s, action).at(-1)?.input;

/** Types the name, confirms, and shows the identity, which then counts for the rest of the test. */
async function confirm(verb: string, name: string, identity = true) {
  const q = await screen.findByRole('alertdialog');
  await user.type(within(q).getByRole('textbox'), name);
  await user.click(within(q).getByRole('button', { name: verb }));
  if (identity) await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
}

it('BKP01 BKP02 BKP04: leads from nothing to a plan in three steps', async () => {
  const s = await mock(make(true));
  await renderApp(app, { texts });
  expect(await screen.findByText('Nothing is protected yet.')).toBeTruthy();
  expect(await problems()).toEqual([]);

  // Step one: the fingerprint is compared before any access data leave the server for good.
  await user.click(screen.getByRole('radio', { name: 'Another server (SFTP)' }));
  await user.type(screen.getByLabelText(/^Address/), 'backup.example.org');
  await user.type(screen.getByLabelText(/^Name for the sign-in/), 'web');
  await user.type(screen.getByLabelText(/^Password/, { selector: 'input' }), 'example');
  await user.click(screen.getByRole('button', { name: 'Check connection' }));
  expect(await screen.findByText(/^SHA256:/)).toBeTruthy();
  expect(sent(s, 'backups.target.set')).toHaveLength(0);
  await user.click(screen.getByRole('button', { name: 'It is the same, continue' }));
  expect(await screen.findByText('The copies survive if this server is lost.')).toBeTruthy();
  expect(lastOf(s, 'backups.target.look')).toMatchObject({ place: { kind: 'sftp', port: 22, hostKey: 'ssh-ed25519 AAAAexample' } });
  await user.click(screen.getByRole('button', { name: 'Save target' }));
  await confirm('Save target', 'Other server');

  // Step two: the words are shown once, and three of them are asked for.
  await user.click(await screen.findByRole('button', { name: 'Create key' }));
  await confirm('Create key', 'Backup key', false);
  expect(await screen.findByText('Write these words down now.')).toBeTruthy();
  expect(screen.getByText('river')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'I have written them down' }));
  expect(screen.queryByText('river')).toBeNull();
  await user.type(screen.getByLabelText(/^Word 2/), 'wrong');
  await user.type(screen.getByLabelText(/^Word 5/), 'tiger');
  await user.type(screen.getByLabelText(/^Word 11/), 'rocket');
  await user.click(screen.getByRole('button', { name: 'Check words' }));
  expect(await screen.findByText('These words are not the right ones.')).toBeTruthy();
  await user.clear(screen.getByLabelText(/^Word 2/));
  await user.type(screen.getByLabelText(/^Word 2/), ' River ');
  await user.click(screen.getByRole('button', { name: 'Check words' }));

  // Step three: the proposal, with sizes that arrive one by one.
  expect(await screen.findByText('The first copy needs about 64 MB at each target.')).toBeTruthy();
  expect(sent(s, 'backups.size').map((l) => l.input)).toEqual([{ project: 'shopapi1' }, { project: 'website1' }]);
  await user.click(screen.getByRole('button', { name: /^What is left out/ }));
  expect(screen.getByText(/^website: node_modules · packages/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Create plan and begin' }));
  await waitFor(() => expect(lastOf(s, 'backups.plan.set')).toMatchObject({ name: 'Everything important', everything: true, records: true, targets: ['t1'], every: 'day' }));
  expect(lastOf(s, 'backups.plan.set')).not.toHaveProperty('at');
  expect(lastOf(s, 'backups.plan.set')).not.toHaveProperty('keep');
  expect(await screen.findByText('Not proven yet')).toBeTruthy();
});

it('BKP04: goes on where somebody stopped, and never shows the words again', async () => {
  const s = await mock(make(true));
  s.handle('backups.overview', () => ({ plans: [], targets: [{ id: 't1', name: 'Box', place: { kind: 'sftp' }, expires: 0, rating: {}, addedAt: '', bytes: 0, copies: 0 }], key: { id: 'k', password: false, createdAt: '', copies: 0, try: false, ask: [1, 2, 3] }, old: [], open: [], waiting: 0, usual: { daily: 7, atLeast: 3 } }));
  await renderApp(app, { texts });
  expect(await screen.findByLabelText(/^Word 1/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'I do not have the words, create new ones' }));
  expect(screen.getByRole('button', { name: 'Create key' })).toBeTruthy();
});

it('NET02: a target that fails leads to the test of the connection, with nothing but its address', async () => {
  const go = vi.fn(() => true);
  setDesktop({ open: go, apps: () => [{ id: 'network' }] } as never);
  expect(reachOf({ kind: 's3', endpoint: 'https://key:word@s3.example.org/x', bucket: 'b', secretKey: 'y' })).toEqual({ target: 'https://s3.example.org' });
  expect(reachOf({ kind: 'folder', folder: '/mnt' })).toEqual({});
  const s = await mock(backups);
  s.handle('backups.target.look', () => { throw fault('BKP-02-E1', 'The target does not answer.', { status: 502 }); });
  await renderApp(app, { texts, params: { tab: 'places' } });
  await user.click(await screen.findByRole('button', { name: 'Add target' }));
  const d = await screen.findByRole('dialog', { name: 'Add target' });
  await user.type(within(d).getByLabelText(/^Address/), 's3.example.org');
  await user.type(within(d).getByLabelText(/^Bucket/), 'old');
  await user.type(within(d).getByLabelText(/^Access key/), 'EXAMPLE');
  await user.type(within(d).getByLabelText(/^Secret key/, { selector: 'input' }), 'example');
  await user.click(within(d).getByRole('button', { name: 'Check connection' }));
  await user.click(await within(d).findByRole('button', { name: 'Find out where it fails' }));
  expect(go).toHaveBeenCalledWith('network', { tab: 'test', target: 'https://s3.example.org' }, { newWindow: true });
});

it('BKP02: a folder on the same disk is only an additional place', async () => {
  const s = await mock(backups);
  await renderApp(app, { texts, params: { tab: 'places' } });
  await user.click(await screen.findByRole('button', { name: 'Add target' }));
  const d = await screen.findByRole('dialog', { name: 'Add target' });
  await user.click(within(d).getByRole('radio', { name: 'Folder or disk of this server' }));
  await user.type(within(d).getByLabelText(/^Path of the folder/), '/mnt/backup');
  await user.click(within(d).getByRole('button', { name: 'Check connection' }));
  await user.click(await within(d).findByRole('button', { name: 'Save target' }));
  await user.click(await within(d).findByRole('button', { name: 'Use it as an additional place' }));
  await confirm('Save target', 'Backup folder');
  await waitFor(() => expect(lastOf(s, 'backups.target.set')).toMatchObject({ anyway: true, place: { kind: 'folder', folder: '/mnt/backup' } }));
  expect(await screen.findByText('Backup folder was added.')).toBeTruthy();
});

it('BKP04: offers the words for a new target that has copies nobody here can open, also with a known key', async () => {
  const s = await mock(backups);
  s.handle('backups.target.look', () => ({ deletes: true, up: 1e6, down: 1e6, free: -1, total: -1, rating: { machine: 'yes', provider: 'yes', mistake: 'no', attack: 'no' }, foreign: 2 }));
  await renderApp(app, { texts, params: { tab: 'places' } });
  await user.click(await screen.findByRole('button', { name: 'Add target' }));
  const d = await screen.findByRole('dialog', { name: 'Add target' });
  await user.type(within(d).getByLabelText(/^Address/), 'https://old.example.org');
  await user.type(within(d).getByLabelText(/^Bucket/), 'old');
  await user.type(within(d).getByLabelText(/^Access key/), 'EXAMPLE');
  await user.type(within(d).getByLabelText(/^Secret key/, { selector: 'input' }), 'example');
  await user.click(within(d).getByRole('button', { name: 'Check connection' }));
  expect(await within(d).findByText('There are 2 copies of another server or of an earlier key.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Save target' }));
  await confirm('Save target', 'Object storage');
  const e = await screen.findByRole('dialog', { name: 'Open copies of another server' });
  await user.type(within(e).getByLabelText(/^Twelve words/), '1 apple river stone cloud tiger lemon piano winter garden silver rocket OCEAN');
  expect(await problems()).toEqual([]);
  await user.click(within(e).getByRole('button', { name: 'Open the copies' }));
  await confirm('Open the copies', 'Backup key', false);
  await waitFor(() => expect(lastOf(s, 'backups.key.enter')).toEqual({ target: 't2', text: 'apple river stone cloud tiger lemon piano winter garden silver rocket ocean' }));
  expect(await screen.findByText('3 copies were found.')).toBeTruthy();
});

it('BKP12: says why a plan needs attention and what helps', async () => {
  const s = await mock(backups);
  const r = await renderApp(app, { texts });
  expect(await screen.findByText(/All copies are in one place/)).toBeTruthy();
  expect(screen.getByText(/this backup works/)).toBeTruthy();
  expect(screen.getByText('Projects without a backup')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'I know why' }));
  await waitFor(() => expect(lastOf(s, 'backups.copy.protect')).toEqual({ plan: 'p1', on: false }));
  await user.click(screen.getByRole('button', { name: 'Back up now' }));
  await waitFor(() => expect(lastOf(s, 'backups.run')).toEqual({ plan: 'p1' }));
  await user.click(screen.getByRole('button', { name: 'Show plan' }));
  expect(r.params().plan).toBe('p1');
  expect(await screen.findByText(/Every day at 02:30/)).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: '2 checks' }));
  expect(screen.getByText(/the database data\.db opens, with 1,200 rows/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Pause plan' }));
  await waitFor(() => expect(lastOf(s, 'backups.plan.set')).toEqual({ plan: 'p1', paused: true }));
  expect(await problems()).toEqual([]);
});

it('BKP06: shows what new keeping times do, and removes copies only after a confirmation', async () => {
  const s = await mock(backups);
  await renderApp(app, { texts, params: { plan: 'p1' } });
  await user.click(await screen.findByRole('button', { name: 'Change keeping times' }));
  const d = await screen.findByRole('dialog', { name: 'Keeping times of Everything important' });
  expect(await within(d).findByText('5 of 5 present copies stay.')).toBeTruthy();
  const days = within(d).getByLabelText(/^Days/);
  await user.clear(days);
  await user.type(days, '1');
  expect(await within(d).findByText('4 of 5 present copies stay.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Save and remove copies' }));
  await confirm('Save and remove copies', 'Everything important');
  await waitFor(() => expect(lastOf(s, 'backups.keep')).toMatchObject({ plan: 'p1', keep: { daily: 1, weekly: 4 } }));
  expect(sent(s, 'backups.plan.set')).toHaveLength(0);
  expect(await screen.findByText('The keeping times were changed.')).toBeTruthy();
});

it('BKP01: deletes a plan with a way back', async () => {
  const s = await mock(backups);
  await renderApp(app, { texts, params: { plan: 'p1' } });
  await user.click(await screen.findByRole('button', { name: 'Delete plan' }));
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(lastOf(s, 'backups.plan.back')).toMatchObject({ plan: { id: 'p1' } }));
});

it('BKP07: browses a copy and restores files, with what did not come back and an undo', async () => {
  const s = await mock(backups);
  const r = await renderApp(app, { texts, params: { tab: 'copies', plan: 'p1' } });
  const list = await screen.findByRole('list', { name: 'Copies' });
  expect(within(list).getByText('Unusual')).toBeTruthy();
  await user.click(within(list).getAllByRole('button')[0]!);
  expect(r.params().copy).toBe('c1');
  await user.click(await screen.findByRole('button', { name: 'Show files' }));
  await user.dblClick(await screen.findByText('public'));
  expect(r.params().path).toBe('public');
  expect(await screen.findByText('index.html')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'website' }));
  await user.dblClick(await screen.findByText('package.json'));
  const look = await screen.findByRole('dialog', { name: 'package.json' });
  expect(await within(look).findByText('{ "name": "website" }')).toBeTruthy();
  await user.click(within(look).getByRole('button', { name: 'Restore …' }));
  const d = await screen.findByRole('dialog', { name: 'Restore package.json' });
  await user.click(await within(d).findByRole('radio', { name: 'Instead of the present files' }));
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Restore' }));
  const q = await screen.findByRole('alertdialog');
  const moment = /\d{4}-\d\d-\d\d \d\d:\d\d/.exec(q.textContent ?? '')![0];
  await confirm('Restore', moment);
  const over = await screen.findByRole('dialog', { name: 'Restored' });
  expect(lastOf(s, 'backups.restore.files')).toMatchObject({ copy: 'c1', name: moment, kind: 'project', id: 'website1', paths: ['package.json'], how: 'replace' });
  expect(within(over).getByText('2 files did not come back.')).toBeTruthy();
  expect(within(over).getByText('data.db: the account may not write there')).toBeTruthy();
  expect(within(over).getByText('old.log')).toBeTruthy();
  await user.click(within(over).getByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(lastOf(s, 'files.undo')).toEqual({ id: 'u1' }));
});

it('BKP07: shows the versions of a file that the file manager names', async () => {
  const s = await mock(backups);
  await renderApp(app, { texts, params: { file: '/home/robin/projects/website/package.json' } });
  expect(await screen.findByText('Versions of package.json')).toBeTruthy();
  expect(await screen.findAllByText(/^In the copies since/)).toHaveLength(2);
  expect(lastOf(s, 'backups.history')).toEqual({ path: '/home/robin/projects/website/package.json' });
  expect(await problems()).toEqual([]);
});

it('BKP09: restores a project as a second one, with the secrets of the copy', async () => {
  const s = await mock(backups);
  await renderApp(app, { texts, params: { copy: 'c2' } });
  await user.click(await screen.findByRole('button', { name: 'Restore project' }));
  const d = await screen.findByRole('dialog', { name: 'Restore website' });
  await user.click(within(d).getByRole('radio', { name: 'Use the values from the copy' }));
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Restore project' }));
  const q = await screen.findByRole('alertdialog');
  const moment = /\d{4}-\d\d-\d\d \d\d:\d\d/.exec(q.textContent ?? '')![0];
  await confirm('Restore project', moment);
  expect(await screen.findByText('website-copy is restored.')).toBeTruthy();
  expect(screen.getByText('Its packages have to be installed.')).toBeTruthy();
  expect(lastOf(s, 'backups.restore.project')).toMatchObject({ copy: 'c2', name: moment, project: 'website1', as: 'copy', newName: 'website-copy', oldSecrets: true });
});

it('people who may only look see the state and no buttons', async () => {
  const s = await mock(backups);
  onlyPermissions(s, ['backups.read']);
  await renderApp(app, { texts });
  expect(await screen.findByText(/All copies are in one place/)).toBeTruthy();
  for (const name of ['Back up now', 'Test now', 'Create plan', 'I know why', 'Add another place']) expect(screen.queryByRole('button', { name })).toBeNull();
  await user.click(screen.getByRole('tab', { name: 'Targets and key' }));
  expect(await screen.findByText('Words last checked')).toBeTruthy();
  for (const name of ['Add target', 'Disconnect', 'Try the words', 'Create new key']) expect(screen.queryByRole('button', { name })).toBeNull();
  await user.click(screen.getByRole('tab', { name: 'Copies' }));
  await user.click(within(await screen.findByRole('list', { name: 'Copies' })).getAllByRole('button')[0]!);
  expect(await screen.findByRole('button', { name: 'Show files' })).toBeTruthy();
  for (const name of ['Restore project', 'Remove copy', 'Protect copy']) expect(screen.queryByRole('button', { name })).toBeNull();
});

it('says what does not work: no answer, a refused backup, a failed copy', async () => {
  const s = await mock(backups);
  s.handle('backups.overview', () => { throw fault('BKP-STORE', 'The list of the backups cannot be read.', { status: 500, next: 'Try again.' }); });
  const r = await renderApp(app, { texts });
  expect(await screen.findByText('The list of the backups cannot be read.')).toBeTruthy();
  r.unmount();
  const s2 = await mock(backups);
  s2.handle('backups.run', () => { throw fault('BKP-05-E1', 'A backup is running already.', { next: 'Wait until it is finished.' }); });
  await renderApp(app, { texts });
  await user.click(await screen.findByRole('button', { name: 'Back up now' }));
  expect(await screen.findByText('Wait until it is finished.')).toBeTruthy();
  await act(async () => {});
});

it('BKP-08: databases with a server of their own are chosen, listed and restored', async () => {
  const s = await mock(make());
  const cache = { kind: 'database', id: 'docker:cache', name: 'cache' };
  const o = (await s.answer('backups.overview', {}, undefined, undefined, 'http')) as Overview;
  s.handle('backups.overview', () => ({ ...o, open: [...o.open, cache] }));
  s.handle('backups.copies', () => ({ more: false, fates: {}, copies: [{ id: 'c1', name: 'today', state: 'complete', at: new Date().toISOString(), why: 'schedule', files: 1, raw: 1, new: 1, known: 0, changed: 0, held: [], parts: [{ ...cache, files: 1, bytes: 4_000_000, new: 0, changed: 0, failed: 0, databases: 0, version: '8.0' }] }] }));
  const open = vi.fn(() => true);
  setDesktop({ open, app: () => undefined, apps: () => [{ id: 'databases' } as AppDef], pin() {} });
  const w = await renderApp(app, { texts, params: { start: true } });
  expect((await screen.findByRole('checkbox', { name: /Database cache/ })).getAttribute('aria-checked')).toBe('true');
  expect(await problems()).toEqual([]);
  w.unmount();
  await renderApp(app, { texts, params: { copy: 'c1' } });
  expect(await screen.findByText('Database cache')).toBeTruthy();
  expect(screen.getByText(/Version 8.0 · 4 MB/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Restore database' }));
  expect(open).toHaveBeenCalledWith('databases', expect.objectContaining({ restore: 'docker:cache', copy: 'c1' }), undefined);
  setDesktop({ open: () => false, app: () => undefined, apps: () => [], pin() {} });
});
