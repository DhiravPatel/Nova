import { act, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import type { MockApi } from '@/mock';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from '../en.json';
import app from '../index.ts';
import welcomeMock from '../mock.ts';
import type { View } from './types.ts';

const user = userEvent.setup();
const open = () => renderApp(app, { texts, params: { tab: 'found' } });
const view = (more: Partial<View>): View => ({ seq: 1, done: true, partial: false, folders: 3, unread: [], clashes: [], missing: [], items: [], ...more });
const answers = (v: View) => ({ stream }: MockApi) => stream('ins.found.watch', (_, s) => s.send(v));
const fault = (code: string, message: string) => ({ code, message, status: 409 });

it('INS-13: shows groups with their evidence, without problems for aids', async () => {
  await mock(welcomeMock);
  await open();
  const shop = (await screen.findAllByRole('listitem', { name: 'shop' }))[0]!;
  await user.click(within(shop).getByRole('button', { name: 'Why NOVA thinks so' }));
  expect(shop.textContent).toContain('The website shop.example.com forwards to port 3000 (/etc/nginx/sites-enabled/shop).');
  expect(shop.textContent).toContain('These come along: shop.example.com, shop');
  expect(await problems()).toEqual([]);
}, 60_000);

it('INS-13: adopts with what belongs to it and releases again', async () => {
  const server = await mock(welcomeMock);
  await open();
  const row = async () => (await screen.findAllByRole('listitem', { name: 'shop' }))[0]!;
  await user.click(within(await row()).getByRole('button', { name: 'Adopt shop' }));
  expect(await within(await row()).findByText('In NOVA')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'ins.found.adopt')?.input).toMatchObject({ with: ['websites:/etc/nginx/sites-enabled/shop:shop.example.com', 'services:shop.service:shop'] });
  await user.click(within(await row()).getByRole('button', { name: 'Release shop' }));
  expect(await within(await row()).findByRole('button', { name: 'Adopt shop' })).toBeTruthy();
});

it('INS-13-T06: an ignored item stays hidden until it is asked for', async () => {
  await mock(welcomeMock);
  await open();
  await user.click(await screen.findByRole('button', { name: 'Ignore metrics' }));
  expect(screen.queryByRole('listitem', { name: 'metrics' })).toBeNull();
  await user.click(screen.getByRole('checkbox', { name: 'Show 1 ignored item' }));
  await user.click(await screen.findByRole('button', { name: 'Stop ignoring metrics' }));
  expect(await screen.findByRole('button', { name: 'Ignore metrics' })).toBeTruthy();
});

it('INS-13: names an empty server and a filter without a match', async () => {
  await mock(welcomeMock, answers(view({})));
  const r = await open();
  expect(await screen.findByText('This looks like a fresh server. Nothing to adopt.')).toBeTruthy();
  r.unmount();
  await mock(welcomeMock);
  await renderApp(app, { texts, params: { tab: 'found', search: 'zebra' } });
  expect(await screen.findByText('Nothing matches this filter. Clear it to see everything that was found.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Clear filter' }));
  expect(await screen.findByRole('listitem', { name: 'metrics' })).toBeTruthy();
});

it('INS-13-T02 to T04: says what is late, unreadable or claimed twice', async () => {
  await mock(welcomeMock, answers(view({
    done: false, late: fault('INS-13-E1', 'This server has very many files. Showing what was found so far.'),
    unclear: fault('INS-13-E2', 'One web server file could not be read, so its sites are missing here.'), unread: [{ file: '/etc/nginx/x.conf', line: 7 }],
    double: fault('INS-13-E3', 'Two configurations use the same port, so NOVA cannot tell which one is live.'), clashes: [{ port: 3000, claims: [{ kind: 'service', name: 'shop', running: true }, { kind: 'container', name: 'old', running: false }] }],
    missing: [{ kind: 'databases', why: fault('DENIED', 'You may not see these.') }],
  })));
  await open();
  expect(await screen.findByText(/very many files/)).toBeTruthy();
  expect(screen.getByText('/etc/nginx/x.conf, line 7')).toBeTruthy();
  expect(screen.getByText('Service shop').textContent).toContain('Running');
  expect(screen.getByText('Container old').textContent).toContain('Not running');
  expect(screen.getByText('Databases are missing here.')).toBeTruthy();
  expect(screen.queryByText(/fresh server/)).toBeNull();
});

it('INS-13-T07: refuses a path that is not whole and sends the choices', async () => {
  const seen: unknown[] = [];
  await mock(welcomeMock, ({ stream }) => stream('ins.found.watch', (i, s) => { seen.push(i); s.send(view({})); }));
  await open();
  await user.click(await screen.findByRole('button', { name: 'Choose where to look and what for' }));
  await user.click(screen.getByRole('checkbox', { name: 'Chosen folders' }));
  await user.click(screen.getByRole('checkbox', { name: 'Databases' }));
  await user.type(screen.getByLabelText(/^Folders/), 'opt/shop');
  await user.click(screen.getByRole('button', { name: 'Search with these choices' }));
  expect((await screen.findAllByText('Each path begins with “/”.')).length).toBeGreaterThan(0);
  expect(seen).toHaveLength(1);
  await user.clear(screen.getByLabelText(/^Folders/));
  await user.type(screen.getByLabelText(/^Folders/), '/opt/shop');
  await user.click(screen.getByRole('button', { name: 'Search with these choices' }));
  await act(async () => { await new Promise((r) => setTimeout(r, 50)); });
  expect(seen[1]).toEqual({ where: ['home', 'web', 'folders'], folders: ['/opt/shop'], kinds: ['projects', 'websites', 'containers', 'services', 'schedules'] });
});

it('INS-13-T08: does not exist without the right', async () => {
  const server = await mock(welcomeMock);
  onlyPermissions(server, ['projects.read']);
  await open();
  await screen.findByRole('tab', { name: 'First steps' });
  expect(screen.queryByRole('tab', { name: 'What I found' })).toBeNull();
});
