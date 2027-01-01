import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import type { MockApi } from '@/mock';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from '../en.json';
import app from '../index.ts';
import welcomeMock from '../mock.ts';
import type { Profile, Reach } from './types.ts';

const user = userEvent.setup();
const open = () => renderApp(app, { texts, params: { tab: 'connection' } });
const base: Reach = { now: 'tunnel', you: [], active: null, opening: null, kept: [], history: [], v4: ['203.0.113.20'], v6: [], nets: [], move: null };
const way = (more: Partial<Profile>): Profile => ({ id: 'w1', mode: 'domain', name: 'nova.example.com', port: 443, who: 'anyone', allow: [], proxies: [], keep: false, state: 'active', hosts: ['nova.example.com'], origin: 'https://nova.example.com', by: 'Robin', at: '2027-01-01T10:00:00Z', seen: false, ...more });
const answers = (r: Partial<Reach>) => ({ handle }: MockApi) => handle('ins.reach.get', () => ({ ...base, ...r }));

it('INS-06: checks the choices, asks, and keeps the tunnel on the page', async () => {
  const server = await mock(welcomeMock);
  await open();
  await user.click(await screen.findByRole('button', { name: 'Choose another way' }));
  await user.type(await screen.findByRole('textbox', { name: /^Address(?! of| ranges)/ }), 'nova.example.com');
  await user.click(screen.getByRole('button', { name: 'Check these choices' }));
  expect(await screen.findByText('Your own address is allowed.')).toBeTruthy();
  expect(screen.getByRole('heading', { name: 'Connect through an SSH tunnel' })).toBeTruthy();
  expect(server.log.find((l) => l.action === 'ins.reach.check')?.input).toMatchObject({ mode: 'domain', name: 'nova.example.com', port: 443, who: 'list', allow: ['198.51.100.7'] });
  expect(await problems()).toEqual([]);
}, 60_000);

it('INS-06-T04: adds the own address with one click', async () => {
  const server = await mock(welcomeMock);
  await open();
  await user.click(await screen.findByRole('button', { name: 'Choose another way' }));
  await user.type(await screen.findByRole('textbox', { name: /^Address(?! of| ranges)/ }), 'nova.example.com');
  const list = screen.getByRole('textbox', { name: /^Allowed addresses/ });
  await user.clear(list);
  await user.type(list, '192.0.2.1');
  await user.click(screen.getByRole('button', { name: 'Check these choices' }));
  expect(await screen.findByText('This list does not include the address you are using now.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Open it without my address' })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Add my address' }));
  expect(await screen.findByRole('button', { name: 'Open this address' })).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'ins.reach.check').at(-1)?.input).toMatchObject({ allow: ['192.0.2.1', '198.51.100.7'] });
}, 60_000);

it('INS-06: confirms only at the new address', async () => {
  const server = await mock(welcomeMock, answers({ opening: way({ state: 'trying' }), left: 90 }));
  const go = vi.spyOn(window, 'open').mockReturnValue(null);
  await open();
  expect(await screen.findByRole('progressbar', { name: /left$/ })).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Confirm this address' })).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Open the new address' }));
  expect(go).toHaveBeenCalledWith('https://nova.example.com/#/welcome?tab=connection', '_blank', 'noopener');
  go.mockRestore();
  expect(server.log.some((l) => l.action === 'ins.reach.confirm')).toBe(false);
});

it('INS-06: offers the confirmation there', async () => {
  const server = await mock(welcomeMock, answers({ now: 'public', here: 'w1', opening: way({ state: 'trying' }), left: 90 }));
  await open();
  await user.click(await screen.findByRole('button', { name: 'Confirm this address' }));
  await vi.waitFor(() => expect(server.log.some((l) => l.action === 'ins.reach.confirm')).toBe(true));
});

it('INS-06-T02, T03: says why nobody came and names the rule', async () => {
  await mock(welcomeMock, answers({ history: [way({ state: 'failed', problem: { code: 'INS-06-E1', status: 409, message: 'Nobody confirmed the new address within two minutes, so the earlier connection was kept.', data: { cause: 'Port 443 is not reachable from the internet. Your cloud firewall is probably blocking it.', rule: 'Allow incoming TCP port 443 from anywhere.' } } })] }));
  await open();
  const note = (await screen.findByText(/^Nobody confirmed/)).closest('[role=status]') as HTMLElement;
  expect(note.textContent).toContain('Allow incoming TCP port 443 from anywhere.');
  expect(within(note).getByRole('button', { name: 'Check the connection' })).toBeTruthy();
});

it('INS-08-T02: shows the expected and the actual address', async () => {
  await mock(welcomeMock, answers({ opening: way({ state: 'preparing', problem: { code: 'INS-08-E1', status: 409, message: 'This name points to a different server.', data: { value: '203.0.113.20', is: ['192.0.2.9'] } } }) }));
  await open();
  expect(await screen.findByText('192.0.2.9')).toBeTruthy();
  expect(screen.getByText('203.0.113.20')).toBeTruthy();
});

it('INS-06-T08: people without the right only see the tunnel', async () => {
  const server = await mock(welcomeMock);
  onlyPermissions(server, ['projects.read']);
  await open();
  expect(await screen.findByRole('heading', { name: 'Connect through an SSH tunnel' })).toBeTruthy();
  expect(screen.queryByText('How you reach NOVA')).toBeNull();
});
