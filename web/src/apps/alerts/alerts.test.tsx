import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { fault } from '@/mock';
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
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'alerts.rule.set')!.input).toEqual({ id: 'disk-almost-full', on: true, threshold: 85 }));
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

it('ALR04: a cause stands for what follows, and its steps open the place or do the work', async () => {
  const s = await start();
  await renderApp(app, { texts });
  const a = await screen.findByRole('article', { name: 'The service "mailer" has failed.' });
  expect(within(a).getByText('3 times')).toBeTruthy();
  expect(within(a).getByText('One alert follows from it')).toBeTruthy();
  expect(screen.queryByRole('article', { name: /shop\.example\.org/ })).toBeNull();
  await user.click(within(a).getByRole('button', { name: 'What to do' }));
  const d = await screen.findByRole('dialog', { name: /mailer/ });
  expect(await within(d).findByRole('button', { name: 'Read its log' })).toBeTruthy();
  expect(within(d).queryByRole('button', { name: 'Change its settings' })).toBeNull();
  expect(within(d).getByText(/Kim Example can do it/)).toBeTruthy();
  expect(within(d).getByText(/Package updated: postfix/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Restart mailer' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'alerts.step')?.input).toEqual({ id: 'a2', step: 'restart' }));
  expect(s.log.find((l) => l.action === 'services.restart')!.input).toEqual({ unit: 'mailer.service' });
  expect(await within(d).findByText('The step was done, but the cause is still there.')).toBeTruthy();
  expect(within(d).getByText(/Ask Kim Example/)).toBeTruthy();
});

it('ALR05: joins who was faster, writes notes and closes only with a reason', async () => {
  const s = await start();
  await renderApp(app, { texts });
  const a = await screen.findByRole('article', { name: 'The disk "/srv" is 96 percent full.' });
  s.handle('alerts.take', () => {
    throw fault('ALR-05-E1', 'Kim Example was faster.', { status: 409, next: 'You can join instead.' });
  });
  await user.click(within(a).getByRole('button', { name: 'Take' }));
  await within(a).findByText('Kim Example was faster.');
  await user.click(within(a).getByRole('button', { name: 'Join' }));
  await waitFor(() => expect(s.log.some((l) => l.action === 'alerts.join')).toBe(true));
  await user.click(within(a).getByRole('button', { name: 'What to do' }));
  const d = await screen.findByRole('dialog', { name: /srv/ });
  await user.type(await within(d).findByLabelText(/Note for the others/), 'I am deleting old images.');
  await user.click(within(d).getByRole('button', { name: 'Add note' }));
  expect(await within(d).findByText(/I am deleting old images/, { selector: 'span' })).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Close although the cause is still there' }));
  await user.click(await within(d).findByRole('button', { name: 'Close alert' }));
  expect(s.log.some((l) => l.action === 'alerts.close')).toBe(false);
  await user.type(within(d).getByLabelText(/Why may it be closed/), 'The disk goes away today.');
  await user.click(within(d).getByRole('button', { name: 'Close alert' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'alerts.close')?.input).toEqual({ id: 'a1', note: 'The disk goes away today.' }));
});

it('ALR02: an own rule shows its past, warns when it speaks too often, and can be brought back', async () => {
  const s = await start();
  await renderApp(app, { texts, params: { tab: 'rules', rule: 'new' } });
  const d = await screen.findByRole('dialog', { name: 'Write own rule' });
  expect(await within(d).findByText(/It would have spoken 3 times since/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  expect(within(d).getByRole('combobox', { name: 'Value' })).toHaveProperty('value', 'Processor of the server');
  const limit = within(d).getByRole('spinbutton');
  await user.clear(limit);
  await user.type(limit, '30');
  await user.type(within(d).getByLabelText(/^Rule/, { selector: 'input[type=text]' }), 'Busy processor');
  await user.type(within(d).getByLabelText(/^First step/), 'Look at the programs');
  await user.click(within(d).getByRole('button', { name: 'Save rule' }));
  await within(d).findByText('This rule would have spoken 400 times in the last 30 days.');
  await user.click(within(d).getByRole('button', { name: /^Use 72/ }));
  await user.click(within(d).getByRole('button', { name: 'Save rule' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(s.log.findLast((l) => l.action === 'alerts.own.save')!.input).toMatchObject({ id: '', value: 'cpu', threshold: 72, name: 'Busy processor', anyway: false });
  await user.click(screen.getByRole('button', { name: 'Actions for Queue of the shop' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Show earlier forms' }));
  await user.click(await screen.findByRole('button', { name: 'Bring back form 1' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'alerts.own.restore')?.input).toEqual({ id: 'own-1', version: 1 }));
});

it('ALR02 T11: a search of the Log Center becomes a rule', async () => {
  const s = await start();
  await renderApp(app, { texts, params: { tab: 'rules', rule: 'new', search: { sources: ['service:nginx.service'], text: 'refused', levels: ['error'] } } });
  const d = await screen.findByRole('dialog', { name: 'Write own rule' });
  expect(await within(d).findByText(/It would have spoken 7 times since/)).toBeTruthy();
  expect((await within(d).findByRole('checkbox', { name: 'nginx.service' })).getAttribute('aria-checked')).toBe('true');
  expect(within(d).getByLabelText(/^Look for/)).toHaveProperty('value', 'refused');
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('checkbox', { name: 'Everything of Shop' }));
  await user.clear(within(d).getByRole('spinbutton'));
  await user.type(within(d).getByRole('spinbutton'), '5');
  await user.type(within(d).getByLabelText(/^Rule/, { selector: 'input[type=text]' }), 'Refused');
  await user.type(within(d).getByLabelText(/^First step/), 'Look at the shop');
  await user.click(within(d).getByRole('button', { name: 'Save rule' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(s.log.findLast((l) => l.action === 'alerts.own.save')!.input).toMatchObject({ condition: 'log', threshold: 5, forSeconds: 300, search: { sources: ['service:nginx.service', 'project:shop'], text: 'refused', levels: ['error'] } });
  expect(await screen.findByText(/5 entries fit “refused” within 5 min/)).toBeTruthy();
});

it('ALR08: combines alerts and names rules that nobody listens to', async () => {
  const s = await start();
  await renderApp(app, { texts, params: { tab: 'rules' } });
  await user.click(await screen.findByRole('button', { name: 'Combine alerts' }));
  const d = await screen.findByRole('dialog', { name: 'Combine alerts' });
  expect(await within(d).findByText(/“Memory pressure” spoke 24 times in a week, and nobody reacted 23 times/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('radio', { name: /^Project/ }));
  await user.click(within(d).getByRole('button', { name: 'Save choice' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'alerts.floods.set')?.input).toEqual({ by: 'project', repeat: 'often', minutes: 60 }));
});

it('ALR06: quiet times always end, show what they held back and can be extended', async () => {
  const s = await start();
  await renderApp(app, { texts, params: { tab: 'quiet' } });
  const w = await screen.findByRole('article', { name: 'Project Shop' });
  expect(within(w).getByText('One alert was held back')).toBeTruthy();
  expect(within(w).getByText('One thing is broken at the moment.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(w).getByRole('button', { name: 'Extend' }));
  await user.click((await screen.findAllByRole('menuitem'))[1]!);
  await waitFor(() => expect(s.log.find((l) => l.action === 'alerts.window.extend')?.input).toEqual({ id: 'w1', minutes: 60 }));
  await user.click(screen.getByRole('button', { name: 'Plan quiet time' }));
  const d = await screen.findByRole('dialog', { name: 'Plan quiet time' });
  await user.type(await within(d).findByLabelText(/^Reason/), 'New disk');
  await user.click(within(d).getByRole('button', { name: 'Save quiet time' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'alerts.window.set')?.input).toEqual({ id: '', for: 'project', target: 'shop', from: '', minutes: 60, repeat: '', days: [], zone: '', end: '', hold: false, reason: 'New disk' }));
});

it('ALR09: the sign of life counts as proven only after a trial', async () => {
  await start();
  await renderApp(app, { texts, params: { tab: 'life' } });
  await user.type(await screen.findByLabelText(/Address of the other place/), 'https://beat.example.org/abc');
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Switch on' }));
  expect(await screen.findByText('Not proven yet.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Try the alarm' }));
  await user.click(await screen.findByRole('button', { name: 'The alarm arrived' }));
  expect(await screen.findByText(/^The alarm works\. Tried on/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});
