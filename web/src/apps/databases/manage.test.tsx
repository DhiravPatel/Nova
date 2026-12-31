import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { fault } from '@/mock';
import { mock, onlyPermissions, problems, startFeeds } from '@/testing';
import { act, choose, confirm, orders, press, sent, show, start, until, user } from './kit.fixture.tsx';
import base, { databases } from './mock.ts';

let stop = () => {};
beforeEach(() => { stop = startFeeds(); localStorage.clear(); });
afterEach(() => stop());
const radio = async (name: RegExp | string, inside?: HTMLElement) => user.click(await (inside ? within(inside) : screen).findByRole('radio', { name }));

it('DBS-15: explains what is unusual, and leads to who waits', async () => {
  const { w } = await start({ db: 'shop', tab: 'health' });
  expect((await screen.findAllByText(/84 of 100 connections are in use/)).length).toBeGreaterThan(0);
  expect(screen.getByRole('meter', { name: 'Connections' })).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('Show who waits');
  await waitFor(() => expect(w.params().tab).toBe('activity'));
});

it('DBS-15: a healthy database says so, and slow queries tell how to be recorded', async () => {
  await start({ db: 'test', tab: 'health' });
  expect(await screen.findByText('shop-test is healthy.')).toBeTruthy();
  expect(screen.getByText('Slow queries are not being recorded.')).toBeTruthy();
  expect(screen.getByText(/performance schema/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-16: shows who holds up whom, and ends the one in front', async () => {
  const { s } = await start({ db: 'shop', tab: 'activity' });
  const chain = await screen.findByRole('region', { name: '2 connections are held up.' });
  expect(within(within(chain).getByRole('list')).getAllByRole('listitem')).toHaveLength(2);
  expect(within(chain).getByText(/Perhaps it was forgotten/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('End connection', chain);
  await confirm('End connection');
  await waitFor(() => expect(screen.queryByRole('region', { name: '2 connections are held up.' })).toBeNull());
  expect(sent(s, 'databases.end').at(-1)).toMatchObject({ id: 101, user: 'shop_app', how: 'connection' });
});

it('DBS-16: warns before ending a backup, and says when a query is undoing its work', async () => {
  await start({ db: 'shop', tab: 'activity' });
  await act('pg_dump', 'Stop query');
  expect(await within(await screen.findByRole('alertdialog')).findByText(/would then be incomplete/)).toBeTruthy();
  await press('Let it go on');
  await act('psql', 'Stop query');
  await confirm('Stop query');
  expect(await screen.findByText(/The query is undoing its work/)).toBeTruthy();
});

it('DBS-16: without the right to control nothing can be ended', async () => {
  const s = await mock(base);
  onlyPermissions(s, ['databases.read']);
  await show({ db: 'shop', tab: 'activity' });
  await screen.findByRole('grid', { name: 'Activity' });
  expect(screen.queryByRole('button', { name: 'End connection' })).toBeNull();
});

it('DBS-12: makes an account and shows its password once', async () => {
  const { s, w } = await start({ db: 'shop', tab: 'accounts' });
  expect(await screen.findByText('One account has a weak point.')).toBeTruthy();
  await press('New account');
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText('Name'), 'kim report');
  await press('New account', d);
  expect(await within(d).findByText(/Begin with a letter/)).toBeTruthy();
  await user.clear(within(d).getByLabelText('Name'));
  await user.type(within(d).getByLabelText('Name'), 'kim');
  await radio('Only reads', d);
  expect(await problems()).toEqual([]);
  await press('New account', d);
  await confirm('New account', 'kim');
  expect(await screen.findByText('example-password-28-letters')).toBeTruthy();
  expect(sent(s, 'databases.account.make').at(-1)).toMatchObject({ name: 'kim', grant: { kind: 'read', future: true } });
  expect(JSON.stringify(w.params())).not.toContain('example-password');
  await press('I have saved it');
  await waitFor(() => expect(screen.queryByText('example-password-28-letters')).toBeNull());
});

it('DBS-12-E2: shows who uses a password before it is changed', async () => {
  const { s } = await start({ db: 'shop', tab: 'accounts' });
  await act('shop_app', 'New password');
  const d = await screen.findByRole('dialog');
  await press('New password', d);
  await confirm('New password', 'shop_app');
  expect(await screen.findByText(/shop-api: DATABASE_URL/)).toBeTruthy();
  expect(screen.getByText('One more place uses it that you may not see.')).toBeTruthy();
  await press('Change it everywhere');
  await confirm('New password', 'shop_app', false);
  expect(await screen.findByText('These have the new password. Start them anew.')).toBeTruthy();
  expect(sent(s, 'databases.account.password').at(-1)).toMatchObject({ everywhere: true });
});

it('DBS-12-E1: tables of a removed account go to somebody', async () => {
  const { s } = await start({ db: 'shop', tab: 'accounts' });
  await act('old_owner', 'Remove account');
  const d = await screen.findByRole('dialog');
  expect(within(d).getByText(/This account owns 12 tables/)).toBeTruthy();
  await choose('Hand its tables over to', 'shop_app', d);
  await press('Remove account', d);
  await confirm('Remove account', 'old_owner');
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Actions for old_owner' })).toBeNull());
  expect(sent(s, 'databases.account.remove').at(-1)).toMatchObject({ to: 'shop_app' });
});

it('DBS-12: the account of NOVA itself is safe from a slip', async () => {
  await start({ db: 'shop', tab: 'accounts' });
  await press('Actions for nova_shop');
  expect((await screen.findByRole('menuitem', { name: /^Lock/ })).getAttribute('aria-disabled')).toBe('true');
});

it('DBS-20: makes an account, shows the way, and finds out whether it arrives', async () => {
  const { s } = await start({ db: 'shop', tab: 'home' });
  expect(await screen.findByText(/ssh -N -L 127.0.0.1:15432/)).toBeTruthy();
  await press('Make my account');
  await confirm('Make my account');
  expect(await screen.findByText('example-password-28-letters')).toBeTruthy();
  await press('I have saved it');
  expect(await screen.findByText(/Your account is robin_home/)).toBeTruthy();
  await press('Check');
  expect(await screen.findByText('Nothing has arrived yet.')).toBeTruthy();
  await press('Check');
  expect(await screen.findByText('It works. Your computer has reached the database.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await until(s, 'databases.home.make');
});

it('DBS-20-E1: an open port is closed first', async () => {
  await start({ db: 'shop', tab: 'home' }, databases({ home: { open: true } }));
  expect(await screen.findByText('This database can be reached from the whole internet.')).toBeTruthy();
  expect(screen.queryByText(/ssh -N -L/)).toBeNull();
  await press('Continue with the open port');
  expect(await screen.findByText(/ssh -N -L/)).toBeTruthy();
  expect(screen.getByText(/makes no account while the port is open/)).toBeTruthy();
});

it('DBS-08: changes the safety only after a question', async () => {
  const { s } = await start({ db: 'shop', tab: 'settings' });
  await radio('Free');
  expect(await screen.findByText(/This is production. A slip then counts at once/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('Save settings');
  await confirm('Save settings', 'shop');
  expect(await screen.findByText('The settings were saved.')).toBeTruthy();
  expect(sent(s, 'databases.safety').at(-1)).toMatchObject({ level: 'free', name: 'shop' });
});

it('DBS-13: imports a file, asks about dates, and refuses lines that do not fit', async () => {
  const { s } = await start(orders);
  await press('Import a file');
  let d = await screen.findByRole('dialog');
  expect(await problems()).toEqual([]);
  await user.type(within(d).getByLabelText('Or a file on the server'), '/srv/shop/orders.csv');
  await press('Look at the file', d);
  d = await screen.findByRole('dialog');
  expect(await within(d).findByText(/It has 10,000 lines/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  const table = within(d).queryByLabelText('Name of the table');
  if (table) { await user.clear(table); await user.type(table, 'orders_new'); }
  await press('Import', d);
  expect(await within(d).findByText('Choose what the example means.')).toBeTruthy();
  await radio(/Day, month, year|3 April|2026-04-03/, d);
  await press('Import', d);
  await confirm('Import', 'orders_new');
  expect(await screen.findByText('37 of 10,000 lines were rejected.')).toBeTruthy();
  await press('Import the lines that fit');
  await confirm('Import', 'orders_new', false);
  expect(await screen.findByText('9,963 rows were imported.')).toBeTruthy();
  expect(sent(s, 'databases.import').at(-1)).toMatchObject({ badLines: 'leave', format: { dates: 'dmy' }, path: '/srv/shop/orders.csv' });
  await press('Take the import back');
  await until(s, 'databases.import.back');
});

it('DBS-13: a copy of a database runs only after typing the name of the connection', async () => {
  const { s } = await start(orders);
  await press('Import a file');
  await user.type(await screen.findByLabelText('Or a file on the server'), '/srv/shop/all.sql');
  await press('Look at the file');
  expect(await screen.findByText('This file brings its own tables.')).toBeTruthy();
  expect(screen.getByText(/It has 903 statements/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('Import');
  await confirm('Import', 'shop');
  expect(await screen.findByText('903 statements were run.')).toBeTruthy();
  expect(sent(s, 'databases.import').at(-1)).toMatchObject({ name: 'shop' });
});

it('DBS-13: a file that cannot be taken back, or holds what NOVA does not run, is not started like any other', async () => {
  const { s } = await start(orders);
  await press('Import a file');
  await user.type(await screen.findByLabelText('Or a file on the server'), '/srv/final.sql');
  await press('Look at the file');
  expect(await screen.findByText('This cannot be taken back as a whole.')).toBeTruthy();
  await press('Import');
  expect(await screen.findByText(/^Choose to leave bad statements out/)).toBeTruthy();
  await radio(/Leave the statement out/, screen.getByRole('dialog'));
  await press('Import');
  await confirm('Import', 'shop');
  await until(s, 'databases.import');
  expect(sent(s, 'databases.import').at(-1)).toMatchObject({ name: 'shop', badLines: 'leave', map: {} });
  expect(await screen.findByText('903 statements were run.')).toBeTruthy();
  await user.keyboard('{Escape}');
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  await press('Import a file');
  await user.type(await screen.findByLabelText('Or a file on the server'), '/srv/foreign.sql');
  await press('Look at the file');
  expect(await screen.findByText('Line 12: NOVA does not run DROP DATABASE.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Import' }).getAttribute('aria-disabled')).toBe('true');
});

it('DBS-14: writes a file on the server and tells which signs were lost', async () => {
  const { s } = await start({ ...orders, table: 'customers' });
  await press('Data');
  await user.click(await screen.findByRole('menuitem', { name: 'Take data out' }));
  const d = await screen.findByRole('dialog');
  await radio(/To a folder on the server/, d);
  await user.type(within(d).getByLabelText('Folder'), '/srv/out');
  await press('Write file', d);
  expect(await screen.findByText('The file /srv/out/customers.csv was written.')).toBeTruthy();
  expect(screen.getByText(/2 signs do not exist in this character set/)).toBeTruthy();
  expect(sent(s, 'databases.export.file').at(-1)).toMatchObject({ folder: '/srv/out', file: 'customers.csv', filters: [], sort: [] });
});

it('DBS-14: takes data out with covered personal data', async () => {
  const open = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
  const { s } = await start({ ...orders, table: 'customers' });
  await press('Data');
  await user.click(await screen.findByRole('menuitem', { name: 'Take data out' }));
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText(/About 3,100 rows/)).toBeTruthy();
  expect(within(d).getByRole('checkbox', { name: 'Cover personal data: email' }).getAttribute('aria-checked')).toBe('true');
  expect(await problems()).toEqual([]);
  await press('Download', d);
  expect(await screen.findByText('The download begins.')).toBeTruthy();
  expect(sent(s, 'databases.export.file')).toHaveLength(0);
  open.mockRestore();
});

it('DBS-14-E1: very many rows from production do not leave at once', async () => {
  await start({ ...orders, table: 'events' });
  await press('Data');
  await user.click(await screen.findByRole('menuitem', { name: 'Take data out' }));
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('More than 100,000 rows from production may not leave the server at once.')).toBeTruthy();
  expect(within(d).getByRole('button', { name: 'Download' }).getAttribute('aria-disabled')).toBe('true');
});

it('DBS-06: old rows are kept and come back', async () => {
  const s = await mock(base);
  s.handle('databases.copies', () => ({ copies: [{ id: 'copy1', schema: 'public', name: 'orders', at: new Date().toISOString(), by: 'Robin Example', rows: 12, until: new Date(Date.now() + 6e8).toISOString(), why: 'delete', undone: false }] }));
  s.handle('databases.copies.back', () => ({ changed: 12 }));
  await show({ db: 'shop', tab: 'copies' });
  expect(await screen.findByText('12 deleted rows')).toBeTruthy();
  await press('Bring back');
  expect(await screen.findByText('12 rows are as before.')).toBeTruthy();
});

const restore = async (how?: RegExp) => {
  await press('Restore');
  const d = await screen.findByRole('dialog');
  if (how) await radio(how, d);
  return d;
};

it('BKP-08: restores beside the present one, compares, and brings single rows back', async () => {
  const { s } = await start({ db: 'shop', tab: 'copies' });
  const d = await restore();
  expect(await problems()).toEqual([]);
  await press('Restore', d);
  await confirm('Restore', 'shop');
  const c = await screen.findByRole('region', { name: 'shop_20260301' });
  expect(sent(s, 'backups.database.restore').at(-1)).toEqual({ connection: 'shop', name: 'shop', copy: 'c1', how: 'beside' });
  const orders = await within(c).findByRole('row', { name: /public.orders/ });
  expect(orders.textContent).toContain('Other number of rows');
  expect(within(c).getByRole('row', { name: /old_prices/ }).textContent).toContain('Missing now');
  expect(within(c).getByRole('row', { name: /gifts/ }).textContent).toContain('New since then');
  expect(await problems()).toEqual([]);
  await press('Actions for public.orders', c);
  await user.click(await screen.findByRole('menuitem', { name: 'Show differences' }));
  const rows = await screen.findByRole('dialog');
  expect(await within(rows).findByText('status was new, now done')).toBeTruthy();
  await press('Compare more rows', rows);
  expect(await within(rows).findByText('12,400 rows were compared.')).toBeTruthy();
  expect(within(rows).queryByRole('button', { name: 'Compare more rows' })).toBeNull();
  await user.click(within(rows).getByRole('checkbox', { name: 'id 9001' }));
  await user.click(within(rows).getByRole('checkbox', { name: 'id 7' }));
  expect(await problems()).toEqual([]);
  await press('Bring back 2 rows', rows);
  await confirm('Bring back');
  expect(await screen.findByText('1 missing row is back. 1 changed row has its old values.')).toBeTruthy();
  expect(sent(s, 'backups.database.bring').at(-1)).toMatchObject({ restored: 'r1', name: 'shop', table: 'orders', what: 'all', keys: [{ id: '9001' }, { id: '7' }] });
  await press('Undo');
  await until(s, 'databases.copies.back');
});

it('BKP-08: after an exchange the words turn round, and there is a way back', async () => {
  const { s } = await start({ db: 'shop', tab: 'copies' });
  const d = await restore(/Exchange the whole database/);
  expect(within(d).getByText(/is missing afterwards/)).toBeTruthy();
  await press('Restore', d);
  await confirm('Restore', 'shop');
  const c = await screen.findByRole('region', { name: 'shop_20260301' });
  expect(within(c).getByText(/The replaced one, shop_20260301, is kept until/)).toBeTruthy();
  await press('Compare', c);
  expect((await within(c).findByRole('row', { name: /old_prices/ })).textContent).toContain('Only in the replaced one');
  await press('Bring the earlier one back', c);
  await confirm('Bring the earlier one back', 'shop', false);
  expect(await screen.findByText('The earlier database is back.')).toBeTruthy();
  expect(sent(s, 'backups.database.exchange').at(-1)).toEqual({ restored: 'r1', name: 'shop', to: 'original' });
});

it('BKP-08: single tables come back, and a refusal is shown where it belongs', async () => {
  const { s } = await start({ db: 'shop', tab: 'copies' });
  const d = await restore(/Single tables/);
  await press('Restore', d);
  expect(await within(d).findByText('Choose at least one table.')).toBeTruthy();
  await user.click(await within(d).findByRole('checkbox', { name: 'public.items' }));
  await press('Restore', d);
  await confirm('Restore', 'shop');
  expect(await screen.findByText('12 missing rows are back. 3 changed rows have their old values.')).toBeTruthy();
  expect(sent(s, 'backups.database.restore').at(-1)).toMatchObject({ how: 'tables', tables: [{ schema: 'public', name: 'items' }] });
  s.handle('backups.database.exchange', () => { throw fault('BKP-TRIGGERS', 'This database has triggers.', { status: 422 }); });
  const c = await screen.findByRole('region', { name: 'shop_20260301' });
  await press('Exchange both', c);
  expect(await within(c).findByText('This database has triggers.')).toBeTruthy();
});

it('BKP-08: deletes the second database after its name was typed, and never restores into one', async () => {
  const { s, w } = await start({ db: 'shop', tab: 'copies' });
  await press('Restore', await restore());
  await confirm('Restore', 'shop');
  const c = await screen.findByRole('region', { name: 'shop_20260301' });
  await press('Look into it', c);
  await waitFor(() => expect(w.params().db).toBe('beside'));
  expect(await screen.findByText('From a backup')).toBeTruthy();
  await user.click(screen.getByRole('tab', { name: 'Copies' }));
  await screen.findByText('Changes of the last week');
  expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull();
  await press('All databases');
  await user.dblClick(within(await screen.findByRole('grid', { name: 'Connected' })).getByText('shop'));
  await user.click(await screen.findByRole('tab', { name: 'Copies' }));
  await press('Delete it');
  await confirm('Delete it', 'shop', false);
  await waitFor(() => expect(screen.queryByRole('region', { name: 'shop_20260301' })).toBeNull());
  expect(sent(s, 'backups.database.discard').at(-1)).toEqual({ restored: 'r1', name: 'shop' });
});

it('BKP-08: a copy leaves as a file after its name was typed, by a pass and not by a confirmation in the address', async () => {
  const { s } = await start({ restore: 'docker:cache' });
  const links: string[] = [];
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) { links.push(this.href); });
  await press('Save as a file');
  await confirm('Save as a file', 'cache');
  await waitFor(() => expect(links).toHaveLength(1));
  click.mockRestore();
  expect(decodeURIComponent(links[0]!)).toMatch(/\/down\/backups\.database\.fetch\?input=\{"pass":"once"\}$/);
  expect(sent(s, 'backups.database.file').at(-1)).toEqual({ database: 'docker:cache', name: 'cache', copy: 'c9' });
});

it('BKP-08: a link from the backups names the copy, also for a kind that NOVA does not load', async () => {
  const { w } = await start({ restore: 'docker:shop', copy: 'c1' });
  expect(await screen.findByRole('dialog', { name: /Restore the state of/ })).toBeTruthy();
  w.unmount();
  await start({ restore: 'docker:cache', copy: 'c9' });
  expect(await screen.findByText('Valkey loads a copy only with its own program.')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull();
  expect(await problems()).toEqual([]);
});

it('DBS-02: has no list of things that come later', async () => {
  await start({ db: 'shop' });
  await screen.findByText('6 entries');
  expect(document.body.textContent).not.toMatch(/coming soon|later version/i);
  fireEvent.keyDown(document.body, { key: 'Escape' });
});
