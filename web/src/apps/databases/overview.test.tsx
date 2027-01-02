import { screen, waitFor, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { fault } from '@/mock';
import { mock, onlyPermissions, problems, setDesktop, startFeeds } from '@/testing';
import { confirm, press, sent, show, start, until, user } from './kit.fixture.tsx';
import { databases } from './mock.ts';
import base from './mock.ts';

const card = async (name: string) => (await screen.findByRole('heading', { name })).closest('li')!;

it('DBS-01: shows what is connected and what was found, warnings first', async () => {
  await start();
  expect(await screen.findByText('legacy-db can be reached from the whole internet.')).toBeTruthy();
  const rows = within(await screen.findByRole('grid', { name: 'Connected' })).getAllByRole('row').slice(1);
  expect(rows.map((r) => /^(reports|archive|shop-test|shop)/.exec(r.textContent!)?.[0])).toEqual(['reports', 'archive', 'shop', 'shop-test']);
  expect(within(await card('legacy-db')).getByText('NOVA found PostgreSQL but has no access data.')).toBeTruthy();
  expect(within(await card('data-2026.db')).getByText(/copy made for safety/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-01: says what to do when there is nothing', async () => {
  await start({}, databases({ empty: true }));
  expect(await screen.findByText('No database found on this server. Install one or connect to another.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Install' })).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-01: searches, and offers the way out if nothing matches', async () => {
  await start();
  await user.type(await screen.findByLabelText('Search databases'), 'zzz');
  expect(await screen.findByText('No database matches.')).toBeTruthy();
  await user.click(screen.getAllByRole('button', { name: 'Clear the search' }).at(-1)!);
  expect(await screen.findByRole('grid', { name: 'Connected' })).toBeTruthy();
});

it('DBS-01: names what could not be looked at', async () => {
  const s = await mock(base);
  s.handle('databases.find', () => ({ found: [], partial: ['containers'] }));
  await show();
  await press('Look again');
  expect(await screen.findByText('NOVA could not look everywhere. Missing: containers.')).toBeTruthy();
});

it('DBS-01: opens a connection with the keyboard', async () => {
  const { w } = await start();
  const g = await screen.findByRole('grid', { name: 'Connected' });
  await user.click(within(g).getByText('shop'));
  await user.keyboard('{Enter}');
  await waitFor(() => expect(w.params().db).toBe('shop'));
});

it('DBS-01: keeps buttons away from people who may only look', async () => {
  const s = await mock(base);
  onlyPermissions(s, ['databases.read']);
  await show();
  await screen.findByRole('grid', { name: 'Connected' });
  expect(screen.queryByRole('button', { name: 'Connect' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Install' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Delete for good' })).toBeNull();
});

it('DBS-01: on a phone there are cards with state and backup', async () => {
  await mock(base);
  await show({}, true);
  const c = (await screen.findByRole('button', { name: 'reports' })).closest('article,section,li,div')!;
  expect(c).toBeTruthy();
  expect(screen.queryByRole('grid')).toBeNull();
  expect(screen.getByText('Not reachable')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-01: shows a fault with a way to try again', async () => {
  const s = await mock(base);
  s.handle('databases.overview', () => { throw fault('INTERNAL', 'NOVA could not read this.', { status: 500 }); });
  await show();
  expect(await screen.findByText('NOVA could not read this.')).toBeTruthy();
  base(s);
  await press(/again/i);
  expect(await screen.findByRole('grid', { name: 'Connected' })).toBeTruthy();
});

it('DBS-02: takes a line apart, tests each step, and connects', async () => {
  const { s, w } = await start({ connect: true });
  await user.type(await screen.findByLabelText('Address in one line'), 'postgresql://reader:secret@db.example.org:5432/shop');
  await press('Take it apart');
  expect(await screen.findByText(/its password is used/)).toBeTruthy();
  expect((screen.getByLabelText('Address') as HTMLInputElement).value).toBe('db.example.org');
  await press('Test connection');
  const steps = await screen.findByRole('list', { name: 'The way to the database' });
  expect(within(steps).getAllByRole('listitem').map((x) => x.textContent)).toEqual(expect.arrayContaining([expect.stringContaining('Find the address')]));
  expect(await screen.findByText('It works: PostgreSQL 17.4.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('Connect');
  await waitFor(() => expect(w.params().db).toBeTruthy());
  expect(sent(s, 'databases.connect')[0]).toMatchObject({ name: 'shop', host: 'db.example.org', user: 'reader' });
  // The line with its password never becomes part of the window.
  expect(JSON.stringify(w.params())).not.toContain('secret');
});

const fill = async (host: string, more: () => Promise<void> = () => Promise.resolve()) => {
  await user.click(await screen.findByRole('radio', { name: 'Field by field' }));
  await user.type(screen.getByLabelText('Address'), host);
  await user.type(screen.getByLabelText('Database'), 'shop');
  await user.type(screen.getByLabelText('Account'), 'app');
  await more();
  await press('Test connection');
};

it('DBS-02-E1: says at which step it stopped, and may be saved anyway', async () => {
  const { s } = await start({ connect: true });
  await fill('nowhere.example.org');
  expect(await screen.findByText('The name “nowhere.example.org” is not known.')).toBeTruthy();
  expect(screen.getByText(/Everything after it could not be tried/)).toBeTruthy();
  expect(screen.getAllByText('Not reached').length).toBeGreaterThan(0);
  await press('Save it anyway');
  await until(s, 'databases.connect');
  expect(sent(s, 'databases.connect')[0]).toMatchObject({ anyway: true });
});

it('NET-02: leads from a failed connection to the test of it, without the password', async () => {
  const go = vi.fn(() => true);
  setDesktop({ open: go, apps: () => [{ id: 'network' }] } as never);
  await start({ connect: true });
  await fill('nowhere.example.org');
  await press('Find out where it fails');
  expect(go).toHaveBeenCalledWith('network', { tab: 'test', target: 'nowhere.example.org', port: 5432 }, { newWindow: true });
});

it('DBS-02-E1: marks the password that was not accepted', async () => {
  await start({ connect: true });
  await fill('db.example.org', () => user.type(screen.getByLabelText(/^Password/, { selector: 'input' }), 'wrong'));
  expect(await screen.findByText('The database did not accept this password.')).toBeTruthy();
});

it('DBS-02-E3: accepts a certificate only after its fingerprint was compared', async () => {
  const { s } = await start({ connect: true });
  await fill('self.example.org');
  expect(await screen.findByText('AB:CD:EF:01')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Save it anyway' })).toBeNull();
  await press('It is the same fingerprint');
  expect(await screen.findByText('It works: PostgreSQL 17.4.')).toBeTruthy();
  expect(sent(s, 'databases.test')[1]!['ca']).toContain('BEGIN CERTIFICATE');
});

it('DBS-02: goes through another server after its key was compared', async () => {
  const { s } = await start({ connect: true });
  await fill('10.0.0.5', async () => {
    await user.click(screen.getByRole('switch', { name: 'Go through another server' }));
    await user.type(screen.getByLabelText('Server in between'), 'jump.example.org');
    await user.type(screen.getByLabelText('Account there'), 'kim');
  });
  expect(await screen.findByText('SHA256:exampleHostKey')).toBeTruthy();
  await press('It is the same key');
  expect(await screen.findByText('It works: PostgreSQL 17.4.')).toBeTruthy();
  expect((sent(s, 'databases.test')[1]!['tunnel'] as { hostKey: string }).hostKey).toContain('ssh-ed25519');
});

it('DBS-02: uses the access data of a project without showing them', async () => {
  const { s } = await start();
  await press('Connect', await card('mariadb'));
  expect(await screen.findByText(/You do not see the password/)).toBeTruthy();
  await press('Test connection');
  await screen.findByText(/^It works/);
  await press('Connect');
  await until(s, 'databases.connect');
  expect(sent(s, 'databases.connect')[0]!['from']).toMatchObject({ name: 'DATABASE_URL' });
  expect(sent(s, 'databases.connect')[0]).not.toHaveProperty('password');
});

it('DBS-02: a changed field makes the old test worthless', async () => {
  await start({ connect: true });
  await fill('db.example.org');
  await screen.findByText(/^It works/);
  await user.type(screen.getByLabelText('Database'), '2');
  expect(screen.queryByText(/^It works/)).toBeNull();
  expect(screen.getByRole('button', { name: 'Test connection' })).toBeTruthy();
});

it('DBS-02: forgets a connection and brings it back', async () => {
  const { s } = await start();
  await press('Actions for shop-test');
  await user.click(await screen.findByRole('menuitem', { name: 'Remove connection' }));
  expect(await screen.findByText('The connection was removed.')).toBeTruthy();
  await press('Undo');
  await until(s, 'databases.forget.back');
});

it('DBS-03: installs a database and shows it', async () => {
  const stop = startFeeds();
  const { s } = await start({ install: true });
  await user.type(await screen.findByLabelText('Name'), 'Shop');
  await press('Install PostgreSQL');
  expect(await screen.findByText(/Begin with a small letter/)).toBeTruthy();
  await user.clear(screen.getByLabelText('Name'));
  await user.type(screen.getByLabelText('Name'), 'shop-new');
  expect(await problems()).toEqual([]);
  await press('Install PostgreSQL');
  expect(await screen.findByText('shop-new runs.')).toBeTruthy();
  expect(screen.getByText('It has no backup yet.')).toBeTruthy();
  expect(sent(s, 'databases.install')[0]).toMatchObject({ kind: 'postgresql', version: '18', name: 'shop-new' });
  stop();
});

it('DBS-03: warns about a version that ends soon', async () => {
  await start({ install: true });
  await user.click(await screen.findByRole('combobox', { name: 'Version' }));
  expect((await screen.findByRole('option', { name: /^14/ })).textContent).toMatch(/Support ends on/);
});

it('DBS-03: deletes the content of a removed database only after typing its name', async () => {
  const { s } = await start();
  await press('Delete for good');
  await confirm('Delete for good', 'trial');
  await until(s, 'databases.remove');
  expect(sent(s, 'databases.remove')[0]).toMatchObject({ data: true });
});

it('DBS-21: opens a SQLite file for reading, and asks before it is changed', async () => {
  const { s } = await start({ file: '/srv/website/data.db' });
  await user.click(await screen.findByRole('option', { name: /^Table ?orders/ }));
  await screen.findByRole('grid', { name: /orders/ });
  expect(screen.queryByRole('button', { name: 'Add row' })).toBeNull();
  await press('Change rows');
  await confirm('Change rows');
  expect(await screen.findByText('An application has this file open. It may not expect your changes.')).toBeTruthy();
  expect(sent(s, 'databases.file.open').at(-1)).toMatchObject({ write: true });
  expect(await problems()).toEqual([]);
});

it('DBS-21-E1: waits for a file that is being written', async () => {
  await start({ file: '/srv/busy.db' });
  expect(await screen.findByText('The application is writing right now.')).toBeTruthy();
  expect(await screen.findByRole('heading', { name: 'busy.db' }, { timeout: 5000 })).toBeTruthy();
}, 10_000);

it('DBS-21-E2: offers to rescue a damaged file', async () => {
  const { s } = await start({ file: '/srv/broken.db' });
  expect(await screen.findByText('This file is damaged.')).toBeTruthy();
  await press('Rescue what is readable');
  const d = await screen.findByRole('dialog');
  await press('Rescue what is readable', d);
  await until(s, 'databases.file.rescue');
  expect(await screen.findByText('These could not be made again.')).toBeTruthy();
  expect(screen.getByText(/10 rows were lost/)).toBeTruthy();
  expect(screen.getByText(/some rows were lost/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-21: a check that finds damage says where and offers to rescue', async () => {
  await start({ file: '/srv/sick.db' });
  await press('Check for damage');
  expect(await screen.findByText('row 12 missing from index orders_name')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Rescue what is readable' })).toBeTruthy();
});

it('DBS-21: a file with an interrupted change can be opened for changes', async () => {
  const s = await mock(base);
  s.handle('databases.file.open', () => { throw fault('DBS-FILE-UNSETTLED', 'A change to this file was interrupted and is still half done.', { status: 409 }); });
  await show({ file: '/srv/half.db' });
  expect(await screen.findByText('A change to this file was interrupted and is still half done.')).toBeTruthy();
  await press('Change rows');
  await confirm('Change rows');
  await until(s, 'databases.file.open', 2);
  expect(sent(s, 'databases.file.open').at(-1)).toMatchObject({ write: true });
});

it('DBS-21: warns when the companion files are missing', async () => {
  await start({ file: '/srv/lonely.db' });
  expect(await screen.findByText('A companion file may be missing.')).toBeTruthy();
});
