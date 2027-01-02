import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import previews from './mock.ts';

const user = userEvent.setup();
async function start(params = {}, permissions?: string[]) {
  const s = await mock(previews);
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}

it('PRV08 T01 T02: warns above the ports, and offers both remedies', async () => {
  const r = await start();
  await user.click(await screen.findByRole('button', { name: 'Look at it' }));
  expect(r.params()['tab']).toBe('world');
  const list = await screen.findByRole('list', { name: 'Open to the internet' });
  expect(within(list).getByText(/Robots find such ports within hours/)).toBeTruthy();
  expect(screen.getByText("The server's firewall is open, but the cloud firewall is unknown.")).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Test from outside' })).toBeTruthy();
  expect(within(list).getByRole('button', { name: 'Close port 6379 in the firewall' })).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(list).getByRole('button', { name: 'Reach port 6379 privately' }));
  expect(await screen.findByText(/set bind 127\.0\.0\.1 and protected-mode yes/)).toBeTruthy();
  expect(screen.getByText(/ssh -L 6379:127\.0\.0\.1:6379/)).toBeTruthy();
});

it('PRV08 T03: a port is marked as expected with a reason, and back again', async () => {
  const { server } = await start({ tab: 'world' });
  await user.click(await screen.findByRole('button', { name: 'Port 6379 is meant to be open' }));
  const d = await screen.findByRole('dialog');
  await user.click(within(d).getByRole('button', { name: 'Stop warning' }));
  expect(await within(d).findByText('Say in one line why it is open.')).toBeTruthy();
  await user.type(within(d).getByRole('textbox', { name: /Reason/ }), 'For the partner');
  await user.click(within(d).getByRole('button', { name: 'Stop warning' }));
  expect(await screen.findByText(/For the partner \(by Robin Example\)/)).toBeTruthy();
  expect(server.log.find((l) => l.action === 'ports.expected.set')!.input).toEqual({ port: 6379, on: true, reason: 'For the partner' });
  await user.click(screen.getByRole('button', { name: 'Warn about port 6379 again' }));
  await waitFor(() => expect(screen.queryByText(/For the partner/)).toBeNull());
});

it('PRV08 T06: who may not change the firewall is told whom to ask', async () => {
  await start({ tab: 'world' }, ['ports.read', 'previews.open']);
  expect((await screen.findAllByText('Ask somebody who may change the firewall.')).length).toBe(2);
  expect(screen.queryByRole('button', { name: /meant to be open/ })).toBeNull();
  expect(screen.queryByRole('button', { name: /in the firewall/ })).toBeNull();
});

it('PRV08: somebody agrees that new ports are closed at once, and withdraws it', async () => {
  const { server } = await start({ tab: 'world' });
  Object.assign(server, { confirmed: Date.now() + 300_000 });
  await user.click(await screen.findByRole('button', { name: 'Close new ports at once' }));
  const d = await screen.findByRole('alertdialog');
  await user.type(within(d).getByRole('textbox'), 'new ports');
  await user.click(within(d).getByRole('button', { name: 'Close new ports at once' }));
  expect(await screen.findByText(/Robin Example agreed to it/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Only tell' }));
  expect(await screen.findByText('NOVA only tells you when a port opens by accident.')).toBeTruthy();
});
