import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { mock, onlyPermissions, problems, renderApp, setDesktop, startFeeds } from '@/testing';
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
  await user.click(screen.getByRole('tab', { name: /Mine/ }));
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

it('SVC03: shows what would not return, changes the start, and can undo it', async () => {
  const { server } = await start({ service: 'shop-worker.service' });
  expect(await screen.findByText('Does not return')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Actions for Sends the mails of the shop' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Change how it begins' }));
  const d = await screen.findByRole('dialog', { name: 'How does shop-worker begin?' });
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('radio', { name: /With the server/ }));
  await user.click(within(d).getByRole('button', { name: 'Save' }));
  expect(await screen.findByText('shop-worker starts with the server.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(server.log.filter((l) => l.action === 'services.start-mode').map((l) => l.input)).toEqual([{ unit: 'shop-worker.service', mode: 'server' }, { unit: 'shop-worker.service', mode: 'needed' }]));
});

it('SVC04: explains each line with its origin, marks what no longer counts, and loads newer files', async () => {
  await start({ service: 'shop-worker.service', tab: 'definition' });
  expect(await screen.findByText('The settings on the disk are newer than those in use.')).toBeTruthy();
  expect(screen.getByText('No longer counts, because of 50-nova.conf')).toBeTruthy();
  expect(screen.getAllByText('Above this the system ends it. Such as 500M or 2G.')).toHaveLength(2);
  expect(screen.getByText(/memory was used up/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Load them' }));
  await waitFor(() => expect(screen.queryByText('The settings on the disk are newer than those in use.')).toBeNull());
  await user.click(screen.getByRole('radio', { name: 'Original' }));
  expect(await screen.findByText(/DB_PASSWORD=\[hidden\]/)).toBeTruthy();
});

it('SVC06: changes a value by the form, explains a wrong one, and keeps the earlier version', async () => {
  const { server } = await start({ service: 'shop-worker.service', tab: 'settings' });
  const memory = await screen.findByRole('textbox', { name: /^Most memory/ });
  expect(await problems()).toEqual([]);
  await user.type(memory, 'much');
  await user.click(screen.getByRole('button', { name: 'Save and restart' }));
  expect(await screen.findByText(/“much” is not allowed here/)).toBeTruthy();
  await user.clear(memory);
  await user.type(memory, '800M');
  await user.click(screen.getByRole('button', { name: 'Save and restart' }));
  const d = await screen.findByRole('alertdialog', { name: 'Change the settings of shop-worker?' });
  await user.type(within(d).getByRole('textbox'), 'shop-worker');
  await user.click(within(d).getByRole('button', { name: 'Change settings' }));
  expect(await screen.findByText('shop-worker runs with the new settings.')).toBeTruthy();
  expect(server.log.findLast((l) => l.action === 'services.settings.set')?.input).toMatchObject({ values: { MemoryMax: '800M' }, later: false });
  expect(await screen.findByText('1 earlier version')).toBeTruthy();
});

it('SVC06: the text inserts a known setting into its section and names a wrong line', async () => {
  await start({ service: 'shop-worker.service', tab: 'settings' });
  await user.click(await screen.findByRole('radio', { name: 'Text' }));
  await user.type(screen.getByRole('combobox', { name: /^Find a setting/ }), 'MemoryMax');
  await user.click(await screen.findByRole('button', { name: /Insert/ }));
  const area = screen.getByRole<HTMLTextAreaElement>('textbox', { name: /^Text of the addition/ });
  expect(area.value).toBe('[Service]\nMemoryMax=');
  await user.clear(area);
  await user.type(area, 'Banana=1');
  await user.click(screen.getByRole('button', { name: 'Save and restart' }));
  expect(await screen.findByText(/Line 2: “Banana” is not a setting of systemd/)).toBeTruthy();
});

it('SVC07: a failure has a cause and a way out, and one that does not matter can be marked', async () => {
  const { server } = await start({ group: 'failed' });
  expect(await screen.findByText('Something that it needs was not found.')).toBeTruthy();
  expect(screen.getByText('4 times in 30 days')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'It does not matter' }));
  expect(await screen.findByText('Does not matter')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'services.mark-seen')?.input).toEqual({ unit: 'import.service', on: true });
});

it('SVC09: shows timers in words, changes one with a preview, and leaves foreign ones alone', async () => {
  const { server } = await start({ group: 'timers' });
  expect(await screen.findByText(/15 min.* after the server starts/)).toBeTruthy();
  await menuOf('Daily rotation of log files', 'Show times');
  const d = await screen.findByRole('dialog', { name: 'Daily rotation of log files' });
  const box = within(d).getByRole('textbox', { name: 'Times' });
  await user.clear(box);
  await user.type(box, 'sometime');
  expect(await within(d).findByText('This time is not understood.')).toBeTruthy();
  await user.clear(box);
  await user.type(box, 'every day at 04:00');
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Save times' }));
  const sure = await screen.findByRole('alertdialog', { name: 'Change the times of logrotate?' });
  await user.type(within(sure).getByRole('textbox'), 'logrotate.timer');
  await user.click(within(sure).getByRole('button', { name: 'Change times' }));
  expect(await screen.findByText('The times of logrotate were changed.')).toBeTruthy();
  expect(server.log.findLast((l) => l.action === 'services.timers.set')?.input).toEqual({ unit: 'logrotate.timer', when: 'every day at 04:00', catchUp: true });
  await menuOf('Daily man-db regeneration', 'Show times');
  expect(await screen.findByText(/This timer belongs to the system/)).toBeTruthy();
});

it('SVC05: a program that runs is tried first, then becomes a service', async () => {
  const { server } = await start({ create: 'new' });
  expect((await screen.findByRole('button', { name: 'Create the service' })).getAttribute('aria-disabled')).toBe('true');
  await user.click(await screen.findByText('Take a program that runs now'));
  await user.click(await screen.findByRole('button', { name: 'Take' }));
  await user.click(screen.getByRole('checkbox', { name: 'BOT_TOKEN' }));
  await user.click(screen.getByRole('button', { name: 'Try for ten seconds' }));
  expect(await screen.findByText('The program runs.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Create the service' }));
  expect((await screen.findAllByText('nova-own-bot.service')).length).toBeGreaterThan(0);
  expect(server.log.findLast((l) => l.action === 'services.create')?.input).toMatchObject({ command: '/usr/bin/node bot.js', dir: '/home/mira/bot', name: 'bot', kind: 'person', restart: 'on-failure', protect: 'basic', from: { pid: 812, began: '44', vars: ['BOT_TOKEN'] } });
});

it('SVC05: a trial that fails shows its output and keeps the entries', async () => {
  await start({ create: 'new', command: '/opt/broken' });
  await user.click(await screen.findByRole('button', { name: 'Try for ten seconds' }));
  expect(await screen.findByText('The program ended with an error during the trial.')).toBeTruthy();
  expect(screen.getByText('Error: Cannot find module')).toBeTruthy();
  expect(screen.getByRole<HTMLInputElement>('textbox', { name: 'Program' }).value).toBe('/opt/broken');
  expect(screen.queryByRole('textbox', { name: 'Name' })).toBeNull();
});

it('SVC13: lists what is in the way and what would be missing, waits for a backup, and can be canceled', async () => {
  const { server } = await start({ power: 'look' });
  expect(await screen.findByText('1 service would not come back')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Start with the server' }));
  await waitFor(() => expect(screen.queryByText('1 service would not come back')).toBeNull());
  await user.click(screen.getByRole('checkbox', { name: 'Wait for its end, then go on' }));
  await user.type(screen.getByRole('textbox', { name: /^Reason/ }), 'New kernel');
  await user.click(screen.getByRole('button', { name: 'Restart the server' }));
  const d = await screen.findByRole('alertdialog', { name: 'Restart atlas?' });
  await user.type(within(d).getByRole('textbox'), 'atlas');
  await user.click(within(d).getByRole('button', { name: 'Restart the server' }));
  expect(await screen.findByText('It waits: A backup is running.')).toBeTruthy();
  expect(server.log.findLast((l) => l.action === 'server.power.set')?.input).toEqual({ server: 'atlas', action: 'restart', when: 'now', reason: 'New kernel', wait: true });
  await user.click(screen.getByRole('button', { name: 'Cancel the plan' }));
  expect(await screen.findByText('The plan was canceled.')).toBeTruthy();
});

it('SVC13: nobody without the right sees the way to it', async () => {
  await start({ power: 'look' }, ['services.read']);
  expect(await screen.findByText('Nightly import')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'More' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'New service' })).toBeNull();
});

it('CLD10 T08: says before a restart that nobody has tried the way in for emergencies', async () => {
  const go = vi.fn(() => true);
  setDesktop({ open: go, apps: () => [] } as never);
  const s = await mock(services, ({ handle }) => handle('cloud.rescue.get', () => ({ due: true })));
  startFeeds();
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  await renderApp(app, { texts, params: { power: 'look' } });
  await user.click(await screen.findByRole('button', { name: 'Prepare the emergency way in' }));
  expect(go).toHaveBeenCalledWith('cloud', { tab: 'rescue' }, undefined);
});
