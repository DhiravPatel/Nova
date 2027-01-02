import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import network, { failed } from './mock.ts';
import { fits } from './Test.tsx';
import type { Tested } from './types.ts';

let user = userEvent.setup();
beforeEach(() => { user = userEvent.setup(); });
async function start(params = {}, permissions?: string[]) {
  const s = await mock(network);
  s.handle('security.blocks.add', (i) => i);
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}

it('NET01 T01 T04: shows each address with its purpose, and that one will change', async () => {
  await start();
  const list = await screen.findByRole('list', { name: 'Addresses' });
  expect(within(list).getByText('203.0.113.7')).toBeTruthy();
  expect(within(list).getByText(/which passes visitors on to 10\.0\.0\.5/)).toBeTruthy();
  expect(within(list).getByText('May change at the next stop')).toBeTruthy();
  expect(screen.getByText(/Reserve one there before you connect a domain/)).toBeTruthy();
  expect(await screen.findByText('Works, answers within 4 ms')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('switch', { name: 'Show 1 more of containers' }));
  expect(await screen.findByText('docker0')).toBeTruthy();
});

it('NET01 T02: without a way out, what still works stays visible', async () => {
  const s = await mock(network);
  s.handle('network.path', () => ({ at: new Date().toISOString(), v4: { state: 'silent', ms: 0 }, v6: { state: 'no-way', ms: 0 }, inward6: 'unknown', v4Seen: [], v6Seen: [], behind: false, asked: true, problem: { code: 'NET-01-E1', status: 503, message: 'This server has no way to the internet.' } }));
  await renderApp(app, { texts });
  expect(await screen.findByText('This server has no way to the internet.')).toBeTruthy();
  expect(screen.getByText('10.0.0.5')).toBeTruthy();
});

it('NET02 T01 T04: the first failure is one sentence, and a test over ten minutes is offered', async () => {
  const { server } = await start({ tab: 'test' });
  expect(await screen.findByText('Enter an address that does not work.')).toBeTruthy();
  await user.type(screen.getByRole('textbox', { name: /Target/ }), 'db.example.com:5432{Enter}');
  const r = await screen.findByRole('region', { name: 'Result' });
  expect(within(r).getAllByText(/closed by a firewall on the way/).length).toBeGreaterThan(0);
  expect(within(r).getByText(/silence means that something swallows/)).toBeTruthy();
  expect(within(within(r).getByRole('list', { name: 'Links of the connection' })).getAllByText('Not tested')).toHaveLength(2);
  expect(await problems()).toEqual([]);
  await user.click(within(r).getByRole('button', { name: 'Test for ten minutes' }));
  expect(await screen.findByText('2 of 60 tries failed.')).toBeTruthy();
  expect(screen.getByText('Port: silence')).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'network.test.long')).toHaveLength(1);
});

it('NET02 T02 T03: explains the missing echo, and compares a container with the server', async () => {
  const { server } = await start({ tab: 'test', target: 'shop.example', from: 'container', container: 'c1' });
  await user.click(await screen.findByRole('button', { name: 'Test connection' }));
  expect(await screen.findByText('The name lookup inside of shop-web is different.')).toBeTruthy();
  expect(screen.getByText('Seen from this server')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'network.test')!.input).toEqual({ target: 'shop.example', from: 'container', container: 'c1' });
  await user.click(screen.getByRole('radio', { name: 'This server' }));
  await user.click(screen.getByRole('button', { name: 'Test connection' }));
  expect(await screen.findByText('This target does not answer this kind of test, which is normal.')).toBeTruthy();
});

it('NET02 T05: refuses unfitting targets on the screen and begins nothing by itself', async () => {
  for (const s of ['', '-c evil', 'a b', 'a;id', 'a|b', '$(id)', '`id`', '<x>', '/etc/passwd']) expect(fits(s), s).toBe(false);
  for (const s of ['a.example', 'a.example:5432', '10.0.0.5', '[2001:db8::1]:443', '2001:db8::1', 'https://a.example/x?y=1']) expect(fits(s), s).toBe(true);
  const { server } = await start({ tab: 'test', target: 'a.example; id' });
  await user.click(await screen.findByRole('button', { name: 'Test connection' }));
  expect(await screen.findByText('Enter a name or an address without spaces or special signs.')).toBeTruthy();
  expect(server.log.some((l) => l.action === 'network.test')).toBe(false);
});

it('NET02: silence on a mail port names the usual cause', async () => {
  const { server } = await start({ tab: 'test', target: 'mx.example', port: 25 });
  server.handle('network.test', (): Tested => ({ from: 'server', server: failed('mx.example', 25, 'door', 'silent'), networks: [], names: [], again: true, left: 2 }));
  await user.click(await screen.findByRole('button', { name: 'Test connection' }));
  expect(await screen.findByText(/Most cloud providers block outgoing mail/)).toBeTruthy();
  expect(screen.getByText('2 tests are left in this minute.')).toBeTruthy();
});

it('NET03 T01 T03 T04: groups, what was not closed, and the shield', async () => {
  const { server } = await start({ tab: 'talks' });
  const list = await screen.findByRole('list', { name: 'Open connections' });
  expect(screen.getByText('23 connections were ended by the other side and never closed here.')).toBeTruthy();
  expect(screen.getByText('Visitors come through Cloudflare.')).toBeTruthy();
  expect(within(list).getByText('Without a project')).toBeTruthy();
  await user.click(within(list).getByRole('button', { name: /^shop/ }));
  expect(await screen.findByText(/Node\.js application uses old-db\.example\.com \(port 5432\)/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Actions for 104.16.0.9' }));
  expect((await screen.findByRole('menuitem', { name: /Block this address/ })).getAttribute('aria-disabled')).toBe('true');
  await user.keyboard('{Escape}');
  await user.click(within(list).getByRole('button', { name: /^Without a project/ }));
  await user.click(await screen.findByRole('button', { name: 'Actions for 2001:db8::9' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Block this address for a day' }));
  await waitFor(() => expect(server.log.find((l) => l.action === 'security.blocks.add')!.input).toMatchObject({ net: '2001:db8::9/128', minutes: 1440 }));
});

it('NET03 T02: a search finds single ones', async () => {
  const r = await start({ tab: 'talks' });
  await user.type(await screen.findByRole('textbox', { name: /Search an address/ }), 'old-db');
  expect(await screen.findByText('1 connection found')).toBeTruthy();
  expect(r.params()['search']).toBe('old-db');
});

it('NET T06: without the right to test there is no diagnosis', async () => {
  await start({ tab: 'test' }, ['network.read']);
  expect(await screen.findByRole('tab', { name: 'Addresses' })).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Diagnosis' })).toBeNull();
});
