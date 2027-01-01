import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { expect, it, vi } from 'vitest';
import type { ScreenProps, ShellInfo } from '@/shared/terminal';
import { mock, onlyPermissions, problems, renderApp, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import containers from './mock.ts';

const shells = new Map<string, ScreenProps>();
vi.mock('@/shared/terminal', async (original) => {
  function TerminalScreen(p: ScreenProps) {
    useEffect(() => void shells.set(p.id, p));
    return <div data-testid={p.id} />;
  }
  return { ...(await original<object>()), TerminalScreen };
});

const user = userEvent.setup({ delay: null });
const id = (n: number) => String(n).padStart(2, '0').repeat(32);
async function start(params = {}, permissions?: string[]) {
  const s = await mock(containers);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  startFeeds();
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}
const last = (r: { server: { log: { action: string }[] } }, action: string) => r.server.log.findLast((l) => l.action === action);
const type = async (label: RegExp | string, text: string) => {
  const e = (await screen.findAllByLabelText(label)).find((x) => x.tagName === 'INPUT' || x.tagName === 'TEXTAREA')!;
  await user.clear(e);
  await user.type(e, text);
};
/** Types the name into the question of the server. */
const confirm = async (name: string, verb: string) => {
  await user.type(await screen.findByLabelText(new RegExp(`Type ${name} to confirm`)), name);
  await user.click(screen.getAllByRole('button', { name: verb }).at(-1)!);
};

it('CTR05 T01: an image fills the form in, its data get a volume, and the container starts', async () => {
  const r = await start({ view: 'create' });
  await user.type(await screen.findByRole('combobox', { name: /^Image/ }), 'postgres:17');
  await user.keyboard('{Escape}');
  await waitFor(() => expect(screen.getAllByLabelText(/^Name\b/)[0]).toHaveProperty('value', 'postgres'), { timeout: 3000 });
  expect(screen.getByLabelText(/^Port inside/)).toHaveProperty('value', '5432');
  expect(await screen.findByText('Data of this image would be lost.', {}, { timeout: 3000 })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Add a volume' }));
  await waitFor(() => expect(screen.queryByText('Data of this image would be lost.')).toBeNull(), { timeout: 3000 });
  expect(screen.getByLabelText(/^Folder inside/)).toHaveProperty('value', '/var/lib/postgresql/data');
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Create container' }));
  await confirm('postgres', 'Create postgres');
  await waitFor(() => expect(r.params()).toMatchObject({ container: expect.any(String) }));
  expect(last(r, 'containers.create')).toMatchObject({ input: { engine: 'docker', plan: { name: 'postgres', memory: 512 * 2 ** 20, mounts: [{ kind: 'volume', source: 'postgres-data' }] } }, confirm: { object: 'postgres' } });
}, 60_000);

it('CTR05 T03: a taken name, a moving version and another processor are said before', async () => {
  const r = await start({ view: 'create', image: 'other/mailer' });
  expect(await screen.findByText('The image has no fixed version.')).toBeTruthy();
  expect(await screen.findByText('The image is made for amd64, but this server is arm64.', {}, { timeout: 3000 })).toBeTruthy();
  expect(await screen.findByText('The name mailer is taken.', {}, { timeout: 3000 })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Use mailer-2' }));
  await waitFor(() => expect(screen.queryByText('The name mailer is taken.')).toBeNull(), { timeout: 3000 });
  expect(last(r, 'containers.create')).toBeUndefined();
}, 60_000);

it('CTR05 T02: the guard asks for a reason, and what is covered is not sent while typing', async () => {
  const r = await start({ view: 'create', image: 'postgres:17' });
  await screen.findByText('Data of this image would be lost.', {}, { timeout: 3000 });
  await type(/^Value/, 'an-invented-password');
  await user.click(screen.getByRole('button', { name: 'Add a volume' }));
  await user.click(screen.getByRole('button', { name: 'More for experts' }));
  await user.click(screen.getByRole('switch', { name: /^Full rights of the server/ }));
  expect(await screen.findByText('These settings give full control of the server.', {}, { timeout: 3000 })).toBeTruthy();
  expect(await problems()).toEqual([]);
  expect(JSON.stringify(r.server.log.filter((l) => l.action === 'containers.judge'))).not.toContain('invented');
  await user.click(screen.getByRole('button', { name: 'Create container' }));
  const d = await screen.findByRole('dialog', { name: 'postgres has rights over the server' });
  await user.type(within(d).getByLabelText(/^Reason/), 'Needs the disks');
  await user.click(within(d).getByRole('button', { name: 'Create postgres' }));
  await confirm('postgres', 'Create postgres');
  await waitFor(() => expect(last(r, 'containers.create')).toMatchObject({ input: { reason: 'Needs the disks' }, confirm: { object: 'postgres' } }));
}, 60_000);

it('CTR10 T01: differences are shown, a new container takes the place, and there is a way back', async () => {
  const r = await start({ container: id(5), view: 'change' });
  const image = await screen.findByRole('combobox', { name: /^Image/ });
  await user.clear(image);
  await user.type(image, 'mailer:2');
  await user.keyboard('{Escape}');
  const table = await screen.findByRole('table', { name: 'What is different' }, { timeout: 3000 });
  expect(within(table).getByText('mailer:2')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Change container' }));
  await user.click(await screen.findByRole('button', { name: 'Change mailer' }));
  expect(await screen.findByText('Robin Example changed this container.')).toBeTruthy();
  expect(last(r, 'containers.change')).toMatchObject({ input: { ifFails: 'back' }, confirm: { object: 'mailer' } });
  await user.click(screen.getByRole('button', { name: 'Go back' }));
  await user.click(await screen.findByRole('button', { name: 'Put mailer back' }));
  await waitFor(() => expect(r.params()).toMatchObject({ container: id(5) }));
}, 60_000);

it('CTR10 T02: both logs are shown if the new one fails', async () => {
  await start({ container: id(5), view: 'change' });
  const image = await screen.findByRole('combobox', { name: /^Image/ });
  await user.clear(image);
  await user.type(image, 'mailer:broken');
  await user.keyboard('{Escape}');
  await screen.findByRole('table', { name: 'What is different' }, { timeout: 3000 });
  await user.click(screen.getByRole('button', { name: 'Change container' }));
  await user.click(await screen.findByRole('button', { name: 'Change mailer' }));
  expect(await screen.findByText('The new version did not become healthy. The old one runs again.')).toBeTruthy();
  expect(screen.getByText(/new: cannot start/)).toBeTruthy();
  expect(screen.getByText(/old: ready/)).toBeTruthy();
}, 60_000);

it('CTR10 T03: files inside go into a volume with one click', async () => {
  const r = await start({ container: id(7), view: 'change' });
  await user.type(await screen.findByLabelText(/^Processors/), '1');
  await screen.findByRole('table', { name: 'What is different' }, { timeout: 3000 });
  await user.click(screen.getByRole('button', { name: 'Change container' }));
  await user.click(await screen.findByRole('button', { name: 'Copy them into a volume' }));
  await user.click(screen.getByRole('button', { name: 'Change container' }));
  await user.click(await screen.findByRole('button', { name: 'Change worker' }));
  await waitFor(() => expect(last(r, 'containers.change')).toMatchObject({ input: { plan: { mounts: [{}, { target: '/var/cache/worker', fill: true }] } }, confirm: { object: 'worker' } }));
}, 60_000);

it('CTR10: a container of a stack leads to its Compose file', async () => {
  await start({ container: id(1), view: 'change' });
  expect(await screen.findByText('It belongs to the stack shop.')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Change container' })).toBeNull();
});

it('CTR09 T01 T02: suggests limits, warns below the present use, and can be undone', async () => {
  const r = await start({ container: id(7), tab: 'limits' });
  expect(await screen.findByText('The limit for memory ended it once within seven days.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await type(/^Memory/, '100');
  await user.click(screen.getByRole('button', { name: 'Set limits' }));
  expect(await screen.findByText('It uses 200 MB now. A limit of 100 MB would stop it.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Use these' }));
  await user.click(screen.getByRole('button', { name: 'Set limits' }));
  await user.click(await screen.findByRole('button', { name: 'Change limits of worker' }));
  await user.click(await screen.findByRole('button', { name: 'Earlier limits' }));
  expect(screen.getByText('Memory: No limit. Processors: No limit.')).toBeTruthy();
  expect(last(r, 'containers.limits')).toMatchObject({ input: { memory: 320 * 2 ** 20, cpus: 0.5 }, confirm: { object: 'worker' } });
}, 60_000);

it('CTR25 T01 T02: ten runs say what is wrong, and the rule is saved for the next change', async () => {
  const r = await start({ container: id(5), tab: 'health' });
  await user.click(await screen.findByRole('combobox', { name: /How is it checked/ }));
  await user.click(await screen.findByRole('option', { name: 'Ask a web address inside' }));
  expect(screen.getByRole('button', { name: /^Try it ten times/ }).getAttribute('aria-disabled')).toBe('true');
  await user.click(screen.getByRole('radio', { name: /^Restart it, but not without end/ }));
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Save' }));
  await user.click(await screen.findByRole('button', { name: 'Change rules of mailer' }));
  expect(await screen.findByText('A check waits for the next change of this container.')).toBeTruthy();
  expect(last(r, 'containers.health.set')).toMatchObject({ input: { check: { kind: 'web', port: 80, path: '/', everySec: 30, failures: 3 }, rule: { do: 'limited', times: 3, minutes: 10 } } });
  r.unmount();
  await start({ container: id(6), tab: 'health' });
  await user.click(await screen.findByRole('combobox', { name: /How is it checked/ }));
  await user.click(await screen.findByRole('option', { name: 'Ask a web address inside' }));
  await type(/^Path/, '/login');
  await user.click(screen.getByRole('button', { name: 'Try it ten times' }));
  expect(await screen.findByText('No run passed.')).toBeTruthy();
  expect(screen.getByText('It answers with a redirect to /login/. Use that path.')).toBeTruthy();
}, 60_000);

it('CTR11 T01 T02: volumes stay unless they are named, and the settings can be used again', async () => {
  const r = await start({ container: id(1) });
  await user.click(await screen.findByRole('button', { name: 'Actions' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Remove' }));
  const d = await screen.findByRole('dialog', { name: 'Remove shop-web?' });
  expect(await within(d).findByText('shop.example.com')).toBeTruthy();
  expect(within(d).getByText(/Kept, because others use it: shop-api./)).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('checkbox', { name: 'Stop first, then remove' }));
  await user.click(within(d).getByRole('checkbox', { name: /^Also delete shop_data/ }));
  expect(within(d).getByText('One volume is deleted for good.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Remove shop-web' }));
  await confirm('shop-web', 'Remove shop-web');
  expect(await screen.findByText('shop-web was removed.')).toBeTruthy();
  expect(last(r, 'containers.remove')).toMatchObject({ input: { targets: [{ name: 'shop-web' }], volumes: ['shop_data'], stop: true }, confirm: { object: 'shop-web' } });
  await user.click(screen.getByRole('button', { name: 'Show removed' }));
  await user.click(await screen.findByRole('button', { name: 'Create shop-web again' }));
  await waitFor(() => expect(screen.getAllByLabelText(/^Name\b/)[0]).toHaveProperty('value', 'shop-web'));
}, 60_000);

it('CTR11 T03: files that exist only inside must be given up on purpose', async () => {
  await start({ container: id(5) });
  await user.click(await screen.findByRole('button', { name: 'Actions' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Remove' }));
  const d = await screen.findByRole('dialog', { name: 'Remove mailer?' });
  expect(await within(d).findByText('/var/spool/mail/1')).toBeTruthy();
  expect(within(d).getByRole('button', { name: 'Save the files of mailer' })).toBeTruthy();
  expect(within(d).getByRole('button', { name: /^Remove mailer/ }).getAttribute('aria-disabled')).toBe('true');
});

it('CTR08 T01 T02: a shell opens through its door, and a stopped container leads to the log', async () => {
  const r = await start({ container: id(6), tab: 'shell' });
  expect(await screen.findByText('Changes inside are lost when this container is made anew.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Open shell' }));
  await user.type(await screen.findByLabelText(/^Reason/), 'Looking at its files');
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Open shell' }));
  await confirm('portainer-agent', 'Open a shell in portainer-agent');
  await screen.findByTestId('shell-door');
  const p = shells.get('shell-door')!;
  expect(p.stream).toBe('containers.shell');
  p.onInfo!({ state: 'ended', reason: 'container' } as ShellInfo);
  expect(await screen.findByText('The container stopped, so this shell ended.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Open the log from the start' }));
  await waitFor(() => expect(r.params()).toMatchObject({ tab: 'logs' }));
  expect(last(r, 'containers.shell.open')).toMatchObject({ input: { user: 'own', reason: 'Looking at its files' } });
}, 60_000);

it('CTR02 T01 T02: advises the engine that fits, keeps addresses free, and removes what NOVA installed', async () => {
  const r = await start({ view: 'install' });
  expect(await screen.findByRole('radio', { name: /^Podman \(fits this server\)/ })).toBeTruthy();
  expect(screen.getByText('The usual addresses 172.17.0.0/16 are in use here.')).toBeTruthy();
  expect(screen.getByText('The firewall ufw is on. It does not guard published ports.')).toBeTruthy();
  await user.click(screen.getByRole('radio', { name: /^Docker/ }));
  expect(screen.getByText('Older packages stand in the way: docker.io.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('radio', { name: /^Podman/ }));
  await user.click(screen.getByRole('button', { name: 'Keep other addresses free' }));
  await type(/^Address ranges/, '10.8.0.0/24');
  await user.click(screen.getByRole('button', { name: 'Check addresses' }));
  expect(await screen.findByText('10.200.0.0/16')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Install Podman' }));
  await confirm('Podman', 'Install Podman');
  expect(await screen.findByText('Podman 5.4.2 is installed and connected.')).toBeTruthy();
  expect(last(r, 'containers.engine.install')).toMatchObject({ input: { kind: 'podman', avoid: ['10.8.0.0/24'] }, confirm: { object: 'Podman' } });
  await user.click(await screen.findByRole('button', { name: 'Remove Podman' }));
  await confirm('Podman', 'Remove Podman');
  expect(await screen.findByText('/var/lib/containers')).toBeTruthy();
}, 60_000);

it('people who may only look see no buttons for changes', async () => {
  await start({}, ['containers.read']);
  await user.click(await screen.findByRole('button', { name: 'Actions for mailer' }).catch(() => screen.findByRole('button', { name: 'Actions for shop-db' })));
  expect((await screen.findByRole('menuitem', { name: /^Remove/ })).getAttribute('aria-disabled')).toBe('true');
  expect(screen.queryByRole('button', { name: 'New container' })).toBeNull();
});
