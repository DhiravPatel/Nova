import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import services from './mock.ts';

const user = userEvent.setup();
async function start(params = {}, permissions?: string[]) {
  const s = await mock(services, ({ stream }) => stream('logs.follow', (_, x) => x.send({ seq: 1, live: true, entries: [{ id: '1', text: 'exec: /opt/import: not found' }] })));
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  startFeeds();
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}
const menuOf = async (name: string, item: string) => {
  await user.click(await screen.findByRole('button', { name: `Actions for ${name}` }));
  await user.click(await screen.findByRole('menuitem', { name: item }));
};

it('SVC01 T01 T03: shows own and failed services first, and waiting is not off', async () => {
  await start();
  expect(await screen.findByText('Nightly import')).toBeTruthy();
  expect(screen.getAllByText('Failed')).toHaveLength(2);
  expect(screen.getByText('Waits for requests')).toBeTruthy();
  expect(screen.queryByText('SSH access')).toBeNull();
  expect(await problems()).toEqual([]);
});

it('SVC01 T04: explains known services, marks vital ones, and keeps the own area apart', async () => {
  await start();
  await user.click(await screen.findByRole('tab', { name: /System/ }));
  expect(await screen.findByText('SSH access')).toBeTruthy();
  expect(screen.getAllByText('Protected')).toHaveLength(2);
  await user.click(screen.getByRole('tab', { name: /Own area/ }));
  expect(await screen.findByText('Syncthing')).toBeTruthy();
});

it('SVC02 T01 T10: one dialog names the target and what is interrupted', async () => {
  const { server } = await start({ group: 'applications' });
  await menuOf('Database PostgreSQL', 'Stop');
  const d = await screen.findByRole('alertdialog', { name: 'Stop postgresql?' });
  expect(await within(d).findByText('shop-worker.service')).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Stop postgresql' }));
  expect(await screen.findByText('postgresql is off.')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'services.stop')).toMatchObject({ input: { unit: 'postgresql.service' }, confirm: { object: 'postgresql' } });
});

it('SVC02 T02 T03: a failure shows the place of the mistake, or the last lines', async () => {
  await start({ group: 'applications' });
  await menuOf('Web server nginx', 'Read settings again');
  expect(await screen.findByText('nginx would not start again: line 14 contains an error.')).toBeTruthy();
  expect(screen.getByText('/etc/nginx/sites-enabled/shop, line 14')).toBeTruthy();
  await user.click(screen.getByRole('tab', { name: /Failed/ }));
  await menuOf('Nightly import', 'Start');
  expect(await screen.findByText('The service ended after 1 second.')).toBeTruthy();
  expect(await screen.findByText('exec: /opt/import: not found')).toBeTruthy();
});

it('SVC02 T05: names what would wake a stopped service, and can stop it as well', async () => {
  const { server } = await start();
  await menuOf('Weekly report', 'Stop');
  const d = await screen.findByRole('alertdialog', { name: 'Stop report?' });
  await user.click(within(d).getByRole('checkbox', { name: 'Also stop report.timer' }));
  await user.click(within(d).getByRole('button', { name: 'Stop report' }));
  expect(await screen.findByText('report is off.')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'services.stop')?.input).toEqual({ unit: 'report.service', also: ['report.timer'] });
});

it('SVC02 T04 SVC11: a protected service has no stop, only the restart with the timer', async () => {
  await start({ group: 'system' });
  await user.click(await screen.findByRole('button', { name: 'Actions for SSH access' }));
  expect(await screen.findByRole('menuitem', { name: 'Restart with safety timer' })).toBeTruthy();
  expect(screen.queryByRole('menuitem', { name: 'Stop' })).toBeNull();
  expect(screen.queryByRole('menuitem', { name: 'Take the protection off' })).toBeNull();
  await user.keyboard('{Escape}');
  await user.click(await screen.findByRole('button', { name: 'Actions for Message bus' }));
  expect(screen.queryByRole('menuitem', { name: 'Restart with safety timer' })).toBeNull();
});

it('SVC11 T01 T02: the change counts down, needs a new connection, and its return is explained', async () => {
  const { server } = await start({ service: 'ssh.service' });
  await user.click(await screen.findByRole('button', { name: 'Restart with safety timer' }));
  const d = await screen.findByRole('dialog', { name: 'Restart ssh with the safety timer' });
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Continue' }));
  const sure = await screen.findByRole('alertdialog', { name: 'Restart ssh now?' });
  await user.type(within(sure).getByRole('textbox'), 'ssh');
  await user.click(within(sure).getByRole('button', { name: 'Restart ssh' }));
  expect(await screen.findByText('ssh was restarted. Can you still get in?')).toBeTruthy();
  expect(await screen.findByRole('timer')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Confirm that I can get in' }));
  expect(await screen.findByText(/No new connection has arrived since the change/)).toBeTruthy();
  await act(async () => void (await server.answer('mock.timeUp', {}, undefined, undefined, 'http')));
  expect(await screen.findByText('Nobody confirmed, so the old state was restored.')).toBeTruthy();
  await waitFor(() => expect(screen.queryByRole('timer')).toBeNull());
});

it('SVC02 T08: without the right there are no actions', async () => {
  await start({ service: 'shop-worker.service' }, ['services.read']);
  expect((await screen.findAllByText('Sends the mails of the shop')).length).toBeGreaterThan(0);
  expect(screen.queryByRole('button', { name: 'Restart' })).toBeNull();
  expect(screen.queryByRole('tab', { name: 'Log' })).toBeNull();
});
