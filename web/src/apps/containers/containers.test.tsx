import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import containers from './mock.ts';

const user = userEvent.setup();
const id = (n: number) => String(n).padStart(2, '0').repeat(32);
async function start(params = {}, permissions?: string[]) {
  const s = await mock(containers);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  startFeeds();
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}
const menuOf = async (name: string, item: string) => {
  await user.click(await screen.findByRole('button', { name: `Actions for ${name}` }));
  await user.click(await screen.findByRole('menuitem', { name: item }));
};

it('CTR03 T01: groups by project, says states in words and counts what is stopped', async () => {
  await start();
  expect(await screen.findByRole('button', { name: 'shop (3, 1 with a problem)' })).toBeTruthy();
  expect(screen.getByText('Restarts again and again, 5 crashes in ten minutes')).toBeTruthy();
  expect(screen.getByText('Crashed, the system ended it because memory ran out')).toBeTruthy();
  expect(screen.getAllByText('Running, health unknown').length).toBeGreaterThan(0);
  expect(screen.queryByText('shop-import')).toBeNull();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('switch', { name: 'Show 1 stopped' }));
  expect(await screen.findByText('shop-import')).toBeTruthy();
});

it('CTR04 T01: one dialog names the target and what needs it, and the end is confirmed', async () => {
  const { server } = await start();
  await menuOf('shop-db', 'Stop');
  const d = await screen.findByRole('alertdialog', { name: 'Stop shop-db?' });
  expect(within(d).getByText('shop-api, shop-web')).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('checkbox', { name: 'Stop these as well' }));
  await user.click(within(d).getByRole('button', { name: 'Stop shop-db' }));
  expect(await screen.findByText(/done after 2 seconds/)).toBeTruthy();
  const w = server.log.filter((l) => l.action === 'containers.stop');
  expect(w).toHaveLength(1);
  expect(w[0]).toMatchObject({ input: { targets: [{ id: id(3), name: 'shop-db' }], include: true }, confirm: { object: 'shop-db' } });
});

it('CTR04 T03: a container that ends at once shows its last lines and a likely cause', async () => {
  const r = await start();
  await menuOf('mailer', 'Restart');
  await user.click(await screen.findByRole('button', { name: 'Restart mailer' }));
  expect(await screen.findByText('It stopped after 2 seconds with code 1.')).toBeTruthy();
  expect(screen.getByText(/ERROR SMTP_HOST is not set/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Open the log from the start' }));
  await waitFor(() => expect(r.params()).toMatchObject({ container: id(5), tab: 'logs', from: 'start' }));
});

it('CTR27 T02 T03: names the danger and needs a typed exception for full control', async () => {
  const r = await start();
  await menuOf('portainer-agent', 'Restart');
  await user.click(await screen.findByRole('button', { name: 'Restart portainer-agent' }));
  const d = await screen.findByRole('dialog', { name: 'The guard does not allow portainer-agent to run' });
  expect(within(d).getByText('The engine\'s socket')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Look at its rights' }));
  await user.click(await screen.findByRole('button', { name: 'Allow it' }));
  await user.type(await screen.findByLabelText(/^Reason/), 'Watches the server');
  await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Allow it' }));
  await user.type(await screen.findByLabelText(/Type portainer-agent to confirm/), 'portainer-agent');
  await user.click(screen.getByRole('button', { name: 'Allow portainer-agent' }));
  expect(await screen.findByText('Allowed by Robin Example')).toBeTruthy();
  expect(r.server.log.findLast((l) => l.action === 'containers.guard.allow')).toMatchObject({ input: { mark: 'm6', reason: 'Watches the server' } });
});

it('CTR06 T01 T04: explains a container and covers secrets', async () => {
  const r = await start({ container: id(2), tab: 'settings' });
  expect(await screen.findByText('DB_PASSWORD')).toBeTruthy();
  expect(screen.getByText('Covered')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Show the value of DB_PASSWORD' }));
  expect(await screen.findByText('an-invented-password')).toBeTruthy();
  await user.click(screen.getByRole('tab', { name: 'Overview' }));
  expect(await screen.findByText('curl: (7) Failed to connect')).toBeTruthy();
  expect(await problems()).toEqual([]);
  expect(r.params()).toMatchObject({ tab: 'overview' });
});

it('a container of a release is only changed under Releases', async () => {
  await start({ container: id(8) });
  expect(await screen.findByText('This container is a release of “Newsletter”.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Actions' }));
  expect((await screen.findByRole('menuitem', { name: /^Stop/ })).getAttribute('aria-disabled')).toBe('true');
});

it('CTR06 T02: a removed container leads to its successor', async () => {
  const r = await start({ container: id(99) });
  expect(await screen.findByText('This container was removed 10 seconds ago.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Open shop-web' }));
  await waitFor(() => expect(r.params()).toMatchObject({ container: id(1) }));
});

it('CTR07 T01 T03: reads a log from the last start, a whole project and an empty one', async () => {
  const r = await start({ container: id(1), tab: 'logs' });
  expect(await screen.findByText('GET /products/0 200 10 ms')).toBeTruthy();
  await user.click(screen.getByRole('combobox', { name: 'Levels' }));
  await user.click(await screen.findByRole('option', { name: 'Only errors' }));
  expect(await screen.findByText(/login failed for user=shop password=\[hidden: password\]/)).toBeTruthy();
  await user.click(screen.getByRole('radio', { name: 'Last start' }));
  await waitFor(() => expect(r.params()).toMatchObject({ from: 'start' }));
  await user.click(screen.getByRole('button', { name: 'Whole project' }));
  expect((await screen.findAllByText('shop-db')).length).toBeGreaterThan(0);
  r.unmount();
  await start({ container: id(4), tab: 'logs' });
  expect(await screen.findByText('This container has not written anything yet.')).toBeTruthy();
});

it('CTR01 T01 T04: shows weaknesses and accounts, and connects after a typed name', async () => {
  const { server } = await start({ view: 'engines' });
  expect(await screen.findByText('Container logs have no size limit.')).toBeTruthy();
  expect(screen.getByText('2 accounts are members of the docker group. They have full control of this server.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Change use' }));
  await user.click(await screen.findByRole('radio', { name: /View only/ }));
  await user.click(screen.getByRole('button', { name: 'Connect' }));
  await user.type(await screen.findByLabelText(/Type Docker to confirm/), 'Docker');
  await user.click(screen.getAllByRole('button', { name: 'Connect' }).at(-1)!);
  await waitFor(() => expect(server.log.findLast((l) => l.action === 'containers.connect')).toMatchObject({ input: { engine: 'docker', use: 'view' }, confirm: { object: 'Docker' } }));
});

it('CTR27 T01: shows rules, risky containers and whom the guard cannot stop', async () => {
  await start({ view: 'guard' });
  expect(await screen.findByText('1 running container has full control of this server.')).toBeTruthy();
  expect(screen.getByText('The guard cannot stop everybody.')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('CTR04 T08, CTR07 T07: people who may only look see why they cannot act', async () => {
  await start({}, ['containers.read']);
  await user.click(await screen.findByRole('button', { name: 'Actions for shop-db' }));
  const item = await screen.findByRole('menuitem', { name: /^Stop/ });
  expect(item.getAttribute('aria-disabled')).toBe('true');
  expect(screen.getByRole('menuitem', { name: /^Logs/ }).textContent).toContain('Your role does not allow reading logs.');
});
