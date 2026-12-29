import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import alertsMock from './mock.ts';

const user = userEvent.setup();
/** The mock wants a fresh identity check for channels; here the person has just confirmed. */
const start = async () => {
  const s = await mock(alertsMock);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  return s;
};

it('ALR01: open alerts name object, beginning, severity and next step, and can be taken', async () => {
  await start();
  await renderApp(app, { texts });
  const a = await screen.findByRole('article', { name: 'The disk "/srv" is 96 percent full.' });
  expect(within(a).getByText('Critical')).toBeTruthy();
  expect(within(a).getByText(/^Since /)).toBeTruthy();
  expect(within(a).getByText('First step: Clean up or make the disk larger.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(a).getByRole('button', { name: 'Take' }));
  expect(await within(a).findByText('Taken by Robin Example')).toBeTruthy();
});

it('ALR01 E1: reminds until a channel is proven', async () => {
  await start();
  const r = await renderApp(app, { texts });
  expect(await screen.findByText('Alerts are only visible while you look at this page.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Add channel' }));
  expect(r.params()).toMatchObject({ tab: 'channels', add: true });
});

it('postpones and closes with a note', async () => {
  const s = await start();
  await renderApp(app, { texts, params: { alert: 'a3' } });
  const d = await screen.findByRole('dialog', { name: /Programs wait for memory/ });
  await user.type(await within(d).findByLabelText(/What was it/), 'Import was too large.');
  await user.click(within(d).getByRole('button', { name: 'Close alert' }));
  await waitFor(() => expect(s.log.at(-1)!.action.startsWith('alerts.')).toBe(true));
  expect(s.log.find((l) => l.action === 'alerts.close')!.input).toMatchObject({ id: 'a3', note: 'Import was too large.' });
  await user.click(screen.getAllByRole('button', { name: 'Postpone' })[0]!);
  await user.click(await screen.findByRole('menuitem', { name: 'For eight hours' }));
  expect(await screen.findAllByText(/^Postponed until/)).not.toHaveLength(0);
});

it('ALR01 T02: rules show their limit and can be changed and undone', async () => {
  const s = await start();
  await renderApp(app, { texts, params: { tab: 'rules' } });
  expect(await screen.findByText('Learning')).toBeTruthy();
  expect(screen.getByText(/9 more standard rules follow/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Actions for Disk almost full' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Change rule' }));
  const f = await screen.findByRole('spinbutton');
  await user.clear(f);
  await user.type(f, '85');
  await user.click(screen.getByRole('button', { name: 'Save rule' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'alerts.rule.set')!.input).toMatchObject({ id: 'disk-almost-full', on: true, threshold: 85 }));
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'alerts.rule.set')!.input).toMatchObject({ threshold: 0 }));
});

it('ALR03 T01: a channel works only after its number was entered', async () => {
  const s = await start();
  await renderApp(app, { texts, params: { tab: 'channels' } });
  expect(await screen.findByText('Only the desktop is set up.')).toBeTruthy();
  await user.click(screen.getAllByRole('button', { name: 'Add channel' }).at(-1)!);
  const d = await screen.findByRole('dialog', { name: 'Add channel' });
  expect(await problems()).toEqual([]);
  await user.type(within(d).getByLabelText(/^Mail server/, { selector: 'input[type=text]' }), 'smtp.example.org');
  await user.type(within(d).getByLabelText(/^Sender/), 'nova@example.org');
  await user.type(within(d).getByLabelText(/^Recipients/), 'a@example.org, b@example.org');
  await user.click(within(d).getByRole('button', { name: 'Save and send test' }));
  const c = await screen.findByRole('dialog', { name: 'Has the message arrived?' });
  expect(s.log.find((l) => l.action === 'alerts.channel.save')!.input).toMatchObject({ kind: 'email', config: { host: 'smtp.example.org', port: 587, security: 'starttls', to: ['a@example.org', 'b@example.org'] } });
  await user.type(within(c).getByLabelText(/Number in the message/), '111111');
  await user.click(within(c).getByRole('button', { name: 'Confirm channel' }));
  expect(await within(c).findAllByText('This is not the number of the last test message.')).not.toHaveLength(0);
  await user.clear(within(c).getByLabelText(/Number in the message/));
  await user.type(within(c).getByLabelText(/Number in the message/), '123456');
  await user.click(within(c).getByRole('button', { name: 'Confirm channel' }));
  expect(await screen.findByText('Works')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('hides channels and answers without the right', async () => {
  const s = await start();
  onlyPermissions(s, ['alerts.read']);
  await renderApp(app, { texts });
  await screen.findAllByRole('article');
  expect(screen.queryByRole('tab', { name: 'Channels' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Take' })).toBeNull();
});
