import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { mock, onlyPermissions, problems, renderApp, setDesktop, startFeeds } from '@/testing';
import texts from '../en.json';
import app from '../index.ts';
import containers from '../mock.ts';

const user = userEvent.setup();
async function start(section: string, params = {}, permissions?: string[]) {
  const s = await mock(containers, ({ handle }) => handle('projects.list', () => ({ projects: [{ id: 'p1', name: 'Shop' }] })));
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  startFeeds();
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params: { section, ...params } }), { server: s, last: (a: string) => s.log.findLast((l) => l.action === a) });
}
const menu = async (name: string, item: string) => { await user.click(await screen.findByRole('button', { name: `Actions for ${name}` })); await user.click(await screen.findByRole('menuitem', { name: item })); };
const off = (name: string | RegExp) => screen.getByRole('button', { name }).getAttribute('aria-disabled') === 'true';
const typed = async (name: string) => user.type(await screen.findByLabelText(new RegExp(`Type ${name} to confirm`)), name);

it('CTR14: lists images with their users, and asks before one goes', async () => {
  const r = await start('images');
  expect(await screen.findByText('postgres:17')).toBeTruthy();
  expect(screen.getByText('Kept for a release')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await menu('redis:7', 'Remove the image');
  await user.click(await screen.findByRole('button', { name: 'Remove redis:7' }));
  await waitFor(() => expect(r.last('images.remove')).toMatchObject({ input: { names: ['redis:7'] }, confirm: { object: 'redis:7' } }));
  await waitFor(() => expect(screen.queryByText('redis:7')).toBeNull());
});

it('CTR14: an image in use cannot be removed, and the reason is shown', async () => {
  await start('images');
  await user.click(await screen.findByRole('button', { name: 'Actions for postgres:17' }));
  expect(await screen.findByText('shop-db uses it. Remove the containers first.')).toBeTruthy();
});

it('CTR12 T01: fetching shows what the registry says, and a look-alike needs a yes', async () => {
  const r = await start('images', { fetch: '1' });
  await user.type(await screen.findByLabelText(/^Name of the image/), 'ngnix');
  expect(await screen.findByText('Do you mean nginx?', undefined, { timeout: 3000 })).toBeTruthy();
  expect(off('Fetch the image')).toBe(true);
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('checkbox', { name: 'I mean exactly ngnix' }));
  await user.click(screen.getByRole('button', { name: 'Fetch the image' }));
  expect(await screen.findByText(/^ngnix is here\./)).toBeTruthy();
  expect(r.last('images.pull')).toMatchObject({ input: { image: 'ngnix', sure: true } });
});

it('CTR12 E2: an image for other processors is not fetched', async () => {
  await start('images', { fetch: 'intel' });
  expect(await screen.findByText('It exists only for: linux/amd64.', undefined, { timeout: 3000 })).toBeTruthy();
  expect(off('Fetch the image')).toBe(true);
});

it('CTR16 T01: updates only what fits, with the way back', async () => {
  const r = await start('images', { page: 'updates' });
  expect(await screen.findByText('mailer:1.2.4')).toBeTruthy();
  expect(screen.getByText('The registry asks for a sign-in')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('checkbox', { name: 'Choose mailer' }));
  await user.click(screen.getByRole('button', { name: 'Update 1 container' }));
  await user.click(await screen.findByRole('button', { name: 'Update mailer' }));
  expect(await screen.findByText('mailer was updated.')).toBeTruthy();
  expect(r.last('images.update')).toMatchObject({ input: { targets: [{ name: 'mailer' }] } });
});

it('CTR16: a new main version is a decision of its own', async () => {
  const r = await start('images', { page: 'updates' });
  await user.click(await screen.findByRole('button', { name: 'Another version for mailer' }));
  const d = await screen.findByRole('dialog');
  await user.click(within(d).getByRole('button', { name: 'Update mailer' }));
  await user.click(await within(d).findByRole('checkbox', { name: 'I want the new main version' }));
  await user.click(within(d).getByRole('button', { name: 'Update mailer' }));
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Update mailer' }));
  await waitFor(() => expect(r.last('images.update')).toMatchObject({ input: { to: 'mailer:2.0.0', large: true } }));
});

it('CTR16: the rule for updates without anybody present needs a health check', async () => {
  await start('images', { page: 'updates' });
  await user.click(await screen.findByRole('button', { name: 'Updates of worker' }));
  await user.click(await screen.findByRole('radio', { name: /Update by itself/ }));
  await user.click(screen.getByRole('button', { name: 'Save' }));
  expect(await screen.findByText('Updates without anybody present need a health check.')).toBeTruthy();
});

it('CTR17: a token is tried, and is nowhere to be seen afterwards', async () => {
  const r = await start('images', { page: 'registries' });
  await user.click(await screen.findByRole('button', { name: 'New token for ghcr.io' }));
  await user.type(await screen.findByLabelText(/^Token or password/), 'wrong');
  await user.click(screen.getByRole('button', { name: 'Try and store' }));
  expect(await screen.findByText('The registry did not accept this token.')).toBeTruthy();
  await user.clear(screen.getByLabelText(/^Token or password/));
  await user.type(screen.getByLabelText(/^Token or password/), 'invented-token');
  await user.click(screen.getByRole('button', { name: 'Try and store' }));
  expect(await screen.findByText('The access to ghcr.io works and is stored.')).toBeTruthy();
  expect(JSON.stringify(r.params()) + document.body.innerHTML).not.toContain('invented-token');
});

it('CTR19 T01 T02: looks into a volume, removes a file and takes that back', async () => {
  const r = await start('volumes', { volume: 'uploads' });
  expect(await screen.findByText('a.txt')).toBeTruthy();
  expect(screen.getAllByText('node:1000').length).toBe(2);
  expect(await problems()).toEqual([]);
  await menu('a.txt', 'Remove');
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(r.last('volumes.files.change')).toMatchObject({ input: { path: 'a.txt', do: 'undo', to: 'mark' } }));
  expect(await screen.findByText('a.txt')).toBeTruthy();
});

it('CTR19: changes a text file, and keeps its line ends', async () => {
  const r = await start('volumes', { volume: 'uploads' });
  await screen.findByText('a.txt');
  await menu('a.txt', 'Change the text');
  const box = await screen.findByLabelText('Text of a.txt') as HTMLTextAreaElement;
  expect(await problems()).toEqual([]);
  expect(screen.getByRole('button', { name: 'Save' }).getAttribute('aria-disabled')).toBe('true');
  await user.type(box, 'three');
  await user.click(screen.getByRole('button', { name: 'Save' }));
  // one and two with both signs of their line ends, and five new letters
  await waitFor(() => expect(r.last('volumes.files.write')).toMatchObject({ input: { path: 'a.txt', size: 15, version: 'v10' } }));
});

it('CTR17 T03: takes over a password that lies readable in a file', async () => {
  const r = await start('images', { page: 'registries' });
  expect(await screen.findByText('A password for a registry lies readable in a file.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Take over the access to docker.io' }));
  await waitFor(() => expect(r.last('registries.take')).toMatchObject({ input: { file: '.docker/config.json', forget: true } }));
  await waitFor(() => expect(screen.queryByText('A password for a registry lies readable in a file.')).toBeNull());
});

it('CTR19 E1: files of a running database can only be looked at', async () => {
  await start('volumes', { volume: 'shop_data' });
  expect(await screen.findByText('The database shop-db works with these files.')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Send files' })).toBeNull();
});

it('CTR18 T02: a volume with data goes only after two decisions', async () => {
  const r = await start('volumes');
  expect(await screen.findByText('PostgreSQL 17')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await menu('Database of 2024', 'Remove the volume');
  const d = await screen.findByRole('dialog');
  expect(within(d).getByText('ibdata1, shop')).toBeTruthy();
  expect(within(d).getByRole('button', { name: 'Remove the volume' }).getAttribute('aria-disabled')).toBe('true');
  await user.click(within(d).getByRole('checkbox', { name: 'These data may be lost' }));
  await user.click(within(d).getByRole('button', { name: 'Remove the volume' }));
  await typed('old_db');
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Remove the volume' }));
  await waitFor(() => expect(r.last('volumes.remove')).toMatchObject({ input: { name: 'old_db', data: true }, confirm: { object: 'old_db' } }));
});

it('CTR18 T11: a volume is backed up, and a copy comes back as a new one', async () => {
  const r = await start('volumes');
  await menu('Database of 2024', 'Back up now');
  await waitFor(() => expect(r.last('volumes.backup')).toMatchObject({ input: { engine: 'docker', name: 'old_db' } }));
  await menu('Database of 2024', 'Restore from a backup');
  const d = await screen.findByRole('dialog');
  await user.click(await within(d).findByRole('button', { name: 'Restore as a new volume' }));
  expect(await within(d).findByText('The copy old_db-restored is ready.')).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  expect(r.last('volumes.restore')).toMatchObject({ input: { engine: 'docker', name: 'old_db', copy: 'c1', to: 'old_db-restored' } });
});

it('CTR18 T11: a copy that was chosen in Backups is restored although the volume is gone', async () => {
  const r = await start('volumes', { restore: 'docker/gone', copy: 'c7' });
  const d = await screen.findByRole('dialog', { name: 'Restore gone' });
  await user.click(within(d).getByRole('button', { name: 'Restore as a new volume' }));
  await waitFor(() => expect(r.last('volumes.restore')).toMatchObject({ input: { name: 'gone', copy: 'c7' } }));
});

it('CTR20 T01: a failed connection names the step and what to do', async () => {
  await start('networks');
  expect(await screen.findByText('shop_default')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Test a connection to shop-db' }));
  const d = await screen.findByRole('dialog');
  expect((within(d).getByLabelText(/^Port/) as HTMLInputElement).value).toBe('5432');
  await user.type(within(d).getByRole('combobox', { name: /^From/ }), 'shop-web');
  await user.click(await screen.findByRole('option', { name: 'shop-web' }));
  await user.clear(within(d).getByLabelText(/^Port/));
  await user.type(within(d).getByLabelText(/^Port/), '81');
  await user.click(within(d).getByRole('button', { name: 'Test it' }));
  expect(await within(d).findByText('Nothing listens on this port.')).toBeTruthy();
});

it('CTR20 E1: a range that collides is refused in the form', async () => {
  await start('networks');
  await user.click(await screen.findByRole('button', { name: 'New network' }));
  await user.type(await screen.findByLabelText(/^Name/), 'lab');
  await user.type(screen.getByLabelText(/^Range of addresses/), '10.0.0.0/8');
  await user.click(screen.getByRole('button', { name: 'Create the network' }));
  expect(await screen.findByText('This range is used by your VPN.')).toBeTruthy();
});

it('CTR24 T01: volumes and containers are never chosen beforehand, and data need a yes', async () => {
  const r = await start('cleanup');
  expect((await screen.findByRole('checkbox', { name: 'Choose redis:7' })).getAttribute('aria-checked')).toBe('true');
  expect(screen.getByRole('checkbox', { name: 'Choose Database of 2024' }).getAttribute('aria-checked')).toBe('false');
  expect(screen.getByRole('checkbox', { name: 'Choose shop-import' }).getAttribute('aria-checked')).toBe('false');
  expect(screen.queryByRole('checkbox', { name: 'Choose nova/a1' })).toBeNull();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('checkbox', { name: 'Choose Database of 2024' }));
  expect(off(/^Clean up, /)).toBe(true);
  await user.click(screen.getByRole('checkbox', { name: 'These data may be lost' }));
  await user.click(screen.getByRole('button', { name: /^Clean up, / }));
  await typed('Docker');
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Clean up' }));
  expect(await screen.findByText(/^2 things were removed\./)).toBeTruthy();
  expect(r.last('clean.run')).toMatchObject({ input: { data: true, items: [{ name: 'redis:7' }, { name: 'old_db' }] }, confirm: { object: 'Docker' } });
});

it('CTR24 T12: the clean-up is scheduled only with what can be made again', async () => {
  const r = await start('cleanup');
  const opened = vi.fn();
  setDesktop({ open: opened, app: () => undefined, apps: () => [], pin() {} });
  await user.click(await screen.findByRole('button', { name: 'Clean up regularly' }));
  const d = await screen.findByRole('dialog');
  expect(within(d).queryByText('Volumes')).toBeNull();
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Schedule it' }));
  await typed('Docker');
  await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Schedule it' }));
  await waitFor(() => expect(opened).toHaveBeenCalledWith('automation', { schedule: 'clean1' }, undefined));
  expect(r.last('clean.schedule')).toMatchObject({ input: { engine: 'docker', days: 7, images: true, networks: false, store: true, when: '0 3 * * 0' }, confirm: { object: 'Docker' } });
});

it('CTR13 T01 E3: builds from a project, shows the failed step, and names files that leak', async () => {
  await start('images', { page: 'build', project: 'p1' });
  const name = await screen.findByLabelText(/^Name of the image/);
  await user.clear(name);
  await user.type(name, 'broken:1');
  await user.click(screen.getByRole('button', { name: 'Build the image' }));
  expect(await screen.findByText('Step 2 of 2 failed.')).toBeTruthy();
  await user.clear(name);
  await user.type(name, 'leak:1');
  await user.click(screen.getByRole('button', { name: 'Build the image' }));
  await user.click(await screen.findByRole('checkbox', { name: 'These files may get into the image' }));
  await user.click(screen.getByRole('button', { name: 'Build the image' }));
  expect(await screen.findByText(/^leak:1 is built\./)).toBeTruthy();
});
