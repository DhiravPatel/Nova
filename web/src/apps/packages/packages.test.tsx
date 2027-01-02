import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { fault } from '@/mock';
import { mock, onlyPermissions, problems, renderApp, setDesktop, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import packages from './mock.ts';
import type { Overview, Preview, Run } from './types.ts';

const user = userEvent.setup();
const now = () => new Date().toISOString();
const run: Run = { id: 'r1', do: 'update', person: 'robin', at: now(), ended: now(), phase: 'over', percent: 100, result: 'worked', parts: [], broken: [], quiet: [], brought: [], opened: [], settings: [], kept: false, left: [], copies: [], log: [] };
const base: Overview = {
  family: 'apt', system: 'Ubuntu', listsAt: now(), half: [], cut: false, silent: [],
  auto: { mechanism: 'unattended-upgrades', package: 'unattended-upgrades', installed: true, on: true, which: 'security', restart: false, skips: [], lastAt: '0001-01-01T00:00:00Z', nextAt: '0001-01-01T00:00:00Z', last: [], unit: '' },
};
const show = async (params: Record<string, unknown> = {}, o?: Partial<Overview>, more?: Parameters<typeof mock>[1]) => {
  const server = await mock(packages, (api) => { if (o) api.handle('packages.overview', () => ({ ...base, ...o })); more?.(api); });
  const view = await renderApp(app, { texts, params });
  return Object.assign(server, { view });
};
const sent = (s: Awaited<ReturnType<typeof show>>, action: string) => s.log.filter((l) => l.action === action).at(-1);
const click = async (name: string | RegExp, role = 'button') => user.click(await screen.findByRole(role, { name }));
/** Types the name and proves the identity. */
const confirm = async (name: string, verb: string) => {
  const d = await screen.findByRole('alertdialog').catch(() => screen.findAllByRole('dialog').then((l) => l.at(-1)!));
  await user.type(within(d).getByRole('textbox'), name);
  await user.click(within(d).getByRole('button', { name: verb }));
  const code = await screen.findByLabelText(/code/i);
  await user.type(code, '123456{Enter}');
};

it('PKG-03-T01 puts security first, marks attacks and offers the kernel separately', async () => {
  await show();
  const rows = await screen.findAllByRole('row');
  expect(rows[1]!.textContent).toMatch(/openssl.*Attacked now/);
  expect(screen.getByText('A new kernel closes security holes')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Install 2 security updates' })).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Install all 3 updates' })).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('PKG-03-E1 names old lists and the source that does not answer', async () => {
  await show({}, { lists: { code: 'PKG-03-E1', message: 'The lists are 6 days old, because the sources do not answer.' }, silent: [{ address: 'https://packages.example.org/x', why: 'no-answer', detail: '' }] });
  expect(await screen.findByText('The lists are 6 days old, because the sources do not answer.')).toBeTruthy();
  expect(screen.getByText(/it does not answer/)).toBeTruthy();
});

it('PKG-03 says that everything is up to date', async () => {
  await show({}, {}, ({ handle }) => handle('packages.updates', () => ({ list: [], security: 0, size: 0, projects: [] })));
  expect(await screen.findByText('Everything is up to date')).toBeTruthy();
  expect(screen.getByText('Last checked')).toBeTruthy();
});

it('PKG-03-T03 explains an update that is handed out step by step', async () => {
  await show();
  await user.dblClick(await screen.findByText('curl'));
  expect(await screen.findByText(/step by step/)).toBeTruthy();
  expect(await screen.findByText('CVE-2026-1234')).toBeTruthy();
});

it('PKG-04-T01 installs exactly what the preview showed, after the name was typed', async () => {
  const server = await show();
  const end = startFeeds();
  await click('Install 2 security updates');
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('2 packages are updated')).toBeTruthy();
  expect(within(d).getByText(/NOVA makes no snapshot of the whole disk/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Update openssl, nginx' }));
  await confirm('openssl, nginx', 'Update openssl, nginx');
  await waitFor(() => expect(sent(server, 'packages.update')).toMatchObject({ confirm: { object: 'openssl, nginx' }, input: { name: 'openssl, nginx', restore: 'copies', settings: 'show', keep: false } }));
  expect(await screen.findByText('2 packages were updated.', {}, { timeout: 5000 })).toBeTruthy();
  expect(screen.getByText('/etc/nginx/nginx.conf')).toBeTruthy();
  end();
});

it('PKG-04-E1 offers the way back for a service that no longer starts', async () => {
  const server = await show({}, { run: { ...run, result: 'partly', broken: [{ unit: 'php.service', problem: { code: 'PKG-04-E1', message: '“php” did not start after the update.' }, back: [{ name: 'php', version: '8.2' }] }] } });
  expect(await screen.findByText('“php” did not start after the update.')).toBeTruthy();
  await click('Go back with php');
  await waitFor(() => expect(sent(server, 'packages.preview')?.input).toEqual({ do: 'back', packages: [{ name: 'php', version: '8.2' }] }));
});

it('PKG-04-E2 offers only to complete an unfinished installation', async () => {
  const server = await show({}, { half: ['nginx'], unfinished: { code: 'PKG-04-E2', message: 'The last installation was not finished.' } });
  const other = await screen.findByRole('button', { name: /Install 2 security updates/ });
  expect(other.getAttribute('aria-disabled')).toBe('true');
  await click('Complete the installation');
  await confirm('last installation', 'Complete the installation');
  await waitFor(() => expect(sent(server, 'packages.finish')?.confirm).toEqual({ object: 'last installation' }));
});

const preview = (p: Partial<Preview>): Preview => ({
  id: 'x', do: 'install', made: now(), install: [], update: [], remove: [], idle: [], download: 0, disk: 0, free: 1, services: [], parents: [], left: [], confirm: 'x', uses: [], server: false, restore: { copies: false, projects: [], returns: 0, updates: 0 }, ssh: false, ...p,
});
const gone = { name: 'mail-server', arch: 'all', from: '1', asked: false, size: 0, disk: 0 };

it('PKG-04-E3 does not start without enough room', async () => {
  await show({}, {}, ({ handle }) => handle('packages.preview', () => preview({ do: 'update', problem: { code: 'PKG-04-E3', message: 'The update needs 900 MB, and 400 MB are free.' } })));
  await click('Install 2 security updates');
  expect((await screen.findAllByText('The update needs 900 MB, and 400 MB are free.')).length).toBeGreaterThan(0);
  expect((await screen.findByRole('button', { name: 'Update x' })).getAttribute('aria-disabled')).toBe('true');
});

it('PKG-01-T01 finds software by its purpose and keeps new services off', async () => {
  const server = await show({ tab: 'software', view: 'sources' });
  await user.type(await screen.findByLabelText('Search by name, purpose or command'), 'picture converter');
  await user.dblClick(await screen.findByText('imagemagick'));
  await click('Look at the installation');
  await click('Install imagemagick');
  await confirm('imagemagick', 'Install imagemagick');
  await waitFor(() => expect(sent(server, 'packages.install')?.input).toMatchObject({ name: 'imagemagick', start: false }));
});

it('PKG-01-E1 names what an installation would remove', async () => {
  await show({ tab: 'software', view: 'sources', find: 'picture' }, {}, ({ handle }) => {
    handle('packages.preview', () => preview({ remove: [gone], confirm: 'mail-server', problem: { code: 'PKG-01-E1', message: 'Installing this would remove “mail-server”.' } }));
    handle('packages.install', (_, c) => c.confirm('Critical', 'mail-server'));
  });
  await user.dblClick(await screen.findByText('imagemagick'));
  await click('Look at the installation');
  expect(await screen.findByText('Installing this would remove “mail-server”.')).toBeTruthy();
  await click('Install mail-server');
  expect(await screen.findByText(/This removes mail-server/)).toBeTruthy();
});

it('PKG-02 refuses what is essential and asks twice for what a project uses', async () => {
  const server = await show({ tab: 'software' });
  await user.dblClick(await screen.findByText('systemd'));
  expect((await screen.findByRole('button', { name: 'Remove systemd' })).getAttribute('aria-disabled')).toBe('true');
  await user.click(within(screen.getByRole('dialog')).getAllByRole('button', { name: 'Close' })[0]!);
  await user.dblClick(screen.getByText('nginx'));
  await click('Remove nginx');
  expect(await screen.findByText('“shop” uses this.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Remove nginx' }).getAttribute('aria-disabled')).toBe('true');
  await click('Remove it anyway', 'checkbox');
  await click('Remove nginx');
  await confirm('nginx', 'Remove nginx');
  await waitFor(() => expect(sent(server, 'packages.remove')?.input).toMatchObject({ anyway: true, name: 'nginx' }));
});

it('searches the sources instead when nothing installed matches', async () => {
  const { view } = await show({ tab: 'software', find: 'imagem' });
  await click('Search the package sources instead');
  expect(view.params()).toMatchObject({ view: 'sources', find: 'imagem' });
  expect(await screen.findByText('imagemagick')).toBeTruthy();
});

it('PKG-06 restarts what can be restarted alone, and names an open shell', async () => {
  const server = await show({ tab: 'restarts' });
  expect(await screen.findByText('Sign out and in again')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await click('Restart all 2 services');
  const d = await screen.findByRole('alertdialog').catch(() => screen.findByRole('dialog'));
  const box = within(d).queryByRole('textbox');
  if (box) await user.type(box, 'cron, nginx');
  await user.click(within(d).getByRole('button', { name: 'Restart 2 services' }));
  await waitFor(() => expect(sent(server, 'packages.renew')?.confirm).toEqual({ object: 'cron, nginx' }));
});

const due = { list: [], server: true, kernel: '6.8.0-45', installed: '6.8.0-48', for: ['linux-image'] };
it('PKG-06-E1 offers to plan the restart of the server, and to cancel it', async () => {
  let plan: object | undefined;
  const server = await show({ tab: 'restarts' }, {}, ({ handle }) => {
    handle('packages.restarts', () => due);
    handle('server.power.look', () => ({ server: 'nova-1', window: '2030-01-02T03:00:00Z', plan }));
    handle('server.power.set', (_, c) => { c.confirm('Critical', 'nova-1'); return (plan = { at: '2030-01-02T03:00:00Z', state: 'planned', action: 'restart' }); });
    handle('server.power.cancel', () => (plan = { at: '2030-01-02T03:00:00Z', state: 'canceled', action: 'restart' }));
  });
  expect(await screen.findByText('Kernel 6.8.0-45 runs, and 6.8.0-48 is installed.')).toBeTruthy();
  await click(/^Restart the server on/);
  const d = await screen.findByRole('alertdialog').catch(() => screen.findByRole('dialog'));
  await user.type(within(d).getByRole('textbox'), 'nova-1');
  await user.click(within(d).getByRole('button', { name: 'Plan the restart' }));
  expect(await screen.findByText(/^The server will restart on/)).toBeTruthy();
  expect(sent(server, 'server.power.set')).toMatchObject({ confirm: { object: 'nova-1' }, input: { server: 'nova-1', action: 'restart', when: 'window', wait: true } });
  expect(await problems()).toEqual([]);
  await click('Cancel it');
  expect(await screen.findByRole('button', { name: /^Restart the server on/ })).toBeTruthy();
});

it('PKG-06-E1 names the command when NOVA cannot restart the server', async () => {
  await show({ tab: 'restarts' }, {}, ({ handle }) => {
    handle('packages.restarts', () => due);
    handle('server.power.look', () => { throw fault('UNAVAILABLE', 'Not now.'); });
  });
  expect(await screen.findByText('sudo systemctl reboot')).toBeTruthy();
});

it('PKG-08 adds a source only after the fingerprint was compared', async () => {
  const server = await show({ tab: 'sources' });
  expect(await screen.findByText('1 source is not safe')).toBeTruthy();
  await click('Add a source');
  await user.type(await screen.findByLabelText(/Name of the publisher/), 'Example');
  await user.type(screen.getByLabelText(/^Address/), 'https://example.org/apt');
  await user.type(screen.getByLabelText(/Version of the system/), 'noble');
  await user.click(screen.getByLabelText(/Public key/));
  await user.paste('-----BEGIN PGP PUBLIC KEY BLOCK-----\nabc\n-----END PGP PUBLIC KEY BLOCK-----');
  await click('Read the key');
  expect(await screen.findByText('35BA A0B3 3E9E B396 F59C A838 C0BA 5CE6 DC63 15A3')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Add Example' }).getAttribute('aria-disabled')).toBe('true');
  await click('The publisher shows the same fingerprint', 'checkbox');
  expect(await problems()).toEqual([]);
  await click('Add Example');
  await confirm('Example', 'Add Example');
  await waitFor(() => expect(sent(server, 'packages.source-add')?.input).toMatchObject({ name: 'Example', print: '35BAA0B33E9EB396F59CA838C0BA5CE6DC6315A3', replace: 'own', suites: ['noble'], parts: ['main'] }));
});

it('PKG-08-E1 describes the way to a new key, and removes a source', async () => {
  const server = await show({ tab: 'sources' });
  await user.click(await screen.findByText('Database vendor'));
  expect(await screen.findByText(/Find the new key on the page of the publisher/)).toBeTruthy();
  await click('Remove Database vendor');
  await confirm('Database vendor', 'Remove Database vendor');
  await waitFor(() => expect(sent(server, 'packages.source-remove')?.input).toEqual({ id: 'vendor', name: 'Database vendor' }));
});

it('PKG-05 shows the mechanism of the system and why its run failed', async () => {
  await show({ tab: 'automatic' }, { autoProblem: { code: 'PKG-05-E1', message: 'The last automatic updates failed: the disk is full.' } });
  expect(await screen.findByText('The last automatic updates failed: the disk is full.')).toBeTruthy();
  expect(screen.getByText('Only security updates')).toBeTruthy();
  expect(screen.getByText('Not planned')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('PKG-05 tells the command where the system cannot be switched from here', async () => {
  await show({ tab: 'automatic' }, { family: 'dnf', auto: { ...base.auto, mechanism: 'dnf-automatic', package: 'dnf-automatic', installed: false, on: false } });
  expect(await screen.findByText(/dnf-automatic.timer/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Switch on' })).toBeNull();
});

it('offers no change to a person who may only read', async () => {
  const server = await mock(packages);
  onlyPermissions(server, ['packages.read']);
  setDesktop({ apps: () => [], open: () => false, pin: () => undefined } as never);
  await renderApp(app, { texts });
  await screen.findByText('openssl');
  expect(screen.queryByRole('button', { name: /^Install/ })).toBeNull();
});
