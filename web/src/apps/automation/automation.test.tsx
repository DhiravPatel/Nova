import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import automation from './mock.ts';

const user = userEvent.setup();
async function start(params = {}, permissions?: string[]) {
  const s = await mock(automation);
  startFeeds();
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}
const menuOf = async (name: string, item: string) => {
  await user.click(await screen.findByRole('button', { name: `Actions for ${name}` }));
  await user.click(await screen.findByRole('menuitem', { name: item }));
};
const sent = (s: { log: { action: string; input?: unknown }[] }, action: string) => s.log.filter((l) => l.action === action).at(-1)?.input;

it('AUT03 T01: shows every schedule with its last result, and why one does not run', async () => {
  await start();
  expect(await screen.findByText('Nightly report')).toBeTruthy();
  expect(screen.getByText('Failed')).toBeTruthy();
  expect(screen.getByText('Paused')).toBeTruthy();
  expect(screen.getByText('Does not run')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('AUT01 T01: schedules a command with the next times beside it, and offers the way back', async () => {
  const { server } = await start({ edit: 'new' });
  await user.type(await screen.findByLabelText(/^Name/), 'Count orders');
  await user.type(screen.getByLabelText(/^Command/, { selector: 'textarea' }), './count.sh');
  expect(await screen.findByText('The next five times')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Save schedule' }));
  expect(await screen.findByText('Count orders is scheduled.')).toBeTruthy();
  expect(sent(server, 'automation.save')).toMatchObject({ name: 'Count orders', when: 'every day at 03:00', missed: 'once', what: { kind: 'command', command: './count.sh', vars: [] }, limits: { seconds: 3600, retries: 0, overlap: 'skip', priority: 'low' } });
  await user.click(screen.getByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'automation.remove')).toBe(true));
});

it('AUT01 T05: a wrong time is explained with an example, and a time near heavy work is pointed out', async () => {
  await start({ edit: 'new' });
  const time = await screen.findByLabelText(/^Time(?! zone)/);
  await user.clear(time);
  await user.type(time, 'every day at 25:00');
  expect(await screen.findByText(/“25:00” is not a time. Write it like this: 23:30./)).toBeTruthy();
  await user.clear(time);
  await user.type(time, 'every day at 04:00');
  expect(await screen.findByText(/Nightly backup begins at nearly the same time/)).toBeTruthy();
});

it('AUT01 T02: a failed trial says the usual cause and shows the output', async () => {
  await start({ edit: 'new' });
  await user.type(await screen.findByLabelText(/^Name/), 'x');
  await user.type(screen.getByLabelText(/^Command/, { selector: 'textarea' }), 'cat orders.csv');
  await user.click(screen.getByRole('button', { name: 'Try it now' }));
  expect(await screen.findByText('The trial ended with an error: file not found.')).toBeTruthy();
  expect(screen.getByText(/Your terminal may have been in another folder/)).toBeTruthy();
  expect(await screen.findByText('cat: orders.csv: No such file or directory')).toBeTruthy();
});

it('a password in a command is refused at the field', async () => {
  await start({ edit: 'new' });
  await user.type(await screen.findByLabelText(/^Name/), 'x');
  await user.type(screen.getByLabelText(/^Command/, { selector: 'textarea' }), 'dump --password=abc');
  await user.click(screen.getByRole('button', { name: 'Save schedule' }));
  expect((await screen.findAllByText(/This looks like it contains a password or a key./)).length).toBeGreaterThan(0);
});

it('says that somebody who changes the work of another person becomes its owner', async () => {
  await start({ edit: 'clean' });
  const command = await screen.findByLabelText(/^Command/, { selector: 'textarea' });
  expect(screen.queryByText(/it will belong to you instead of Kim/)).toBeNull();
  await user.type(command, ' --all');
  expect(await screen.findByText(/it will belong to you instead of Kim/)).toBeTruthy();
});

it('AUT08 T01 T04: one dialog names identity and work, and values count for one run', async () => {
  const { server } = await start();
  await menuOf('Nightly report', 'Run now');
  const d = await screen.findByRole('alertdialog', { name: 'Run Nightly report now?' });
  expect(within(d).getByText(/It runs as Dana \(dana\)/)).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  const day = within(d).getByLabelText(/^DAY/);
  await user.clear(day);
  await user.type(day, 'monday');
  await user.click(within(d).getByRole('button', { name: 'Run Nightly report' }));
  expect(await screen.findByRole('button', { name: 'Stop this run' })).toBeTruthy();
  expect(sent(server, 'automation.run')).toEqual({ id: 'report', name: 'Nightly report', as: 'real', counts: true, inputs: { DAY: 'monday' } });
  // AUT-08-T08: the way back.
  await user.click(screen.getByRole('button', { name: 'Stop this run' }));
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Stop this run' }));
  expect(await screen.findByText('Stopped')).toBeTruthy();
});

it('AUT08 T02: a trial names what it could not try', async () => {
  await start();
  await menuOf('Nightly report', 'Show what it would do');
  const d = await screen.findByRole('dialog', { name: 'What Nightly report would do' });
  expect(await within(d).findByText('1 of 2 steps cannot be tried without real effect.')).toBeTruthy();
  expect(within(d).getByText('Not tried')).toBeTruthy();
  expect(await problems(d)).toEqual([]);
});

it('AUT03: a failed run shows its reason, its attempts and its output', async () => {
  await start({ tab: 'runs', show: 'failed' });
  await user.click(await screen.findByText('Nightly report'));
  await user.keyboard('{Enter}');
  expect(await screen.findByText('It ended with code 1.')).toBeTruthy();
  expect(await screen.findByText('report: no such table: orders')).toBeTruthy();
  await user.click(screen.getByRole('tab', { name: 'About this run' }));
  expect(await screen.findByText('Its schedule')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('AUT02: explains old jobs, takes one over and gives it back', async () => {
  const { server } = await start({ tab: 'tables' });
  expect(await screen.findByText('This line has an unusual form.')).toBeTruthy();
  expect(screen.getByText('The account tom does not exist any more')).toBeTruthy();
  expect(screen.getByText('Output is thrown away')).toBeTruthy();
  expect(screen.getByText('Adopted with shop-api')).toBeTruthy(); // INS-13
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Take over' }));
  const d = await screen.findByRole('dialog', { name: 'Take over this job?' });
  await user.click(within(d).getByRole('button', { name: 'Take over job' }));
  expect(await screen.findByText('count.sh >/dev/null 2>&1 runs in NOVA now.')).toBeTruthy();
  expect(sent(server, 'automation.adopt')).toMatchObject({ print: 'p1', line: 4, collect: true });
  await menuOf('count.sh >/dev/null 2>&1', 'Give back to the old table');
  await user.click(await screen.findByRole('button', { name: 'Give it back' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'automation.give-back')).toBe(true));
});

it('shows a viewer everything and no way to change it', async () => {
  const { server } = await start({}, ['automation.read']);
  expect(await screen.findByText('Nightly report')).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Old tables' })).toBeNull();
  act(() => server.emit('run.finished', { kind: 'schedule', id: 'clean', name: 'Clean up uploads' }, {}));
  expect(screen.getByText('Clean up uploads')).toBeTruthy();
});

it('CTR24 T12: of work that NOVA does itself only the times can be changed', async () => {
  const { server } = await start({ edit: 'images' });
  expect(await screen.findByText('Clean up Docker: images, if unused and older than 7 days')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Try it now' })).toBeNull();
  expect(screen.queryByText('What it runs')).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Save schedule' }));
  await waitFor(() => expect(sent(server, 'automation.save')).toMatchObject({ id: 'images', what: { kind: 'nova', source: 'containers.clean', input: '{"engine":"docker"}' } }));
});
