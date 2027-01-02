import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import monitorMock from './mock.ts';
import { join, tree } from './Programs.tsx';
import type { Program, ProgramsMsg } from './types.ts';

const user = userEvent.setup();
const p = (id: number, parent: number, more: Partial<Program> = {}) => ({ id, parent, start: id, name: `p${id}`, line: '', cpu: 0, memory: 1, ...more }) as Program;
const msg = (m: Partial<ProgramsMsg>): ProgramsMsg => ({ seq: 1, kind: 'change', at: '', total: 9, programs: [], units: [], cores: 4, memory: 1, ...m });

it('MON01 T01: says that all is fine, with four values', async () => {
  await mock(monitorMock);
  await renderApp(app, { texts });
  expect(await screen.findByRole('heading', { name: 'All fine.' })).toBeTruthy();
  for (const n of ['Processor', 'Memory', 'Disk', 'Network']) expect(screen.getByRole('group', { name: n })).toBeTruthy();
  expect(within(screen.getByRole('group', { name: 'Disk' })).getByText(/78/)).toBeTruthy(); // the fullest one
  expect(await screen.findByText('shop-web: restarted, by Robin')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('MON01 T02: names the cause and offers the next step', async () => {
  const s = await mock(monitorMock, ({ handle }) => {
    const machine = { cores: 2, memory: 4e9, swap: 0, pressure: true, simulated: true };
    handle('mon.health', () => ({
      state: 'critical', reason: 'memory', value: 42, object: { kind: 'server', id: '', name: '' }, cause: { id: 'x', kind: 'container', name: 'shop-web', projectName: 'shop', project: 'shop', cpu: 1, memory: 1, read: 0, write: 0 },
      since: new Date().toISOString(), at: new Date().toISOString(), values: { cpu: 12, 'mem.used': null }, usual: {}, learning: 3, machine, uptimeMs: 1e9, disks: [], top: [], intervalMs: 5000,
    }));
  });
  void s;
  const r = await renderApp(app, { texts });
  expect(await screen.findByRole('heading', { name: /Memory is short: .*42/ })).toBeTruthy();
  expect(screen.getByText(/Most of it is used by shop\./)).toBeTruthy();
  expect(screen.getByText('These values are invented.')).toBeTruthy(); // simulated values are never shown as real ones
  await user.click(screen.getByRole('button', { name: 'Show programs' }));
  expect(r.params()).toMatchObject({ tab: 'programs', show: 'all' });
});

it('MON02: period, comparison and marks', async () => {
  const s = await mock(monitorMock);
  const r = await renderApp(app, { texts, params: { tab: 'history' } });
  expect(await screen.findByRole('application', { name: 'Processor' })).toBeTruthy();
  expect(screen.getByRole('list', { name: 'Restarts and changes' })).toBeTruthy();
  await user.click(screen.getByLabelText('Compare with the period before'));
  await waitFor(() => expect(s.log.some((l) => l.action === 'mon.history' && (l.input as { compare?: boolean }).compare)).toBe(true));
  await user.click(screen.getByRole('button', { name: 'Show a longer period' }));
  expect(Number(r.params().to) - Number(r.params().from)).toBe(48 * 3_600_000);
  expect(await problems()).toEqual([]);
});

it('MON03 T01: programs by group, as list and as tree', async () => {
  await mock(monitorMock);
  const r = await renderApp(app, { texts, params: { tab: 'programs', show: 'all' } });
  const shop = await screen.findByText('shop'); // two containers of one project are one group
  expect(shop).toBeTruthy();
  await user.click(screen.getByRole('radio', { name: 'List' }));
  expect(await screen.findByText('postgres')).toBeTruthy();
  await user.click(screen.getByRole('radio', { name: 'Tree' }));
  expect(await screen.findByText('dockerd')).toBeTruthy();
  expect(r.params().view).toBe('tree');
  expect(await problems()).toEqual([]);
});

it('MON04: ends a program after one question and explains a vital one', async () => {
  const s = await mock(monitorMock);
  await renderApp(app, { texts, params: { tab: 'programs', view: 'list', show: 'all', search: 'import.py' } });
  await user.click(await screen.findByRole('button', { name: 'Actions for python3' }));
  await user.click(await screen.findByRole('menuitem', { name: 'End program' }));
  expect(await screen.findByText(/It belongs to Session of robin\./)).toBeTruthy();
  expect(screen.getByText(/2 connections are open and would end with it\./)).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: 'End python3' }));
  expect(await screen.findByText('python3 has ended.')).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'mon.program.end').at(-1)!.input).toMatchObject({ id: 2044, how: 'ask', name: 'python3' });
});

it('MON03: details keep the last values of a program that ended', async () => {
  await mock(monitorMock);
  await renderApp(app, { texts, params: { tab: 'programs', view: 'list', show: 'all', program: '2050-205000' } });
  const d = await screen.findByRole('dialog', { name: 'vim' });
  expect(within(d).getByText('/usr/bin/vim.basic')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('hides programs and actions without the right', async () => {
  const s = await mock(monitorMock);
  onlyPermissions(s, ['metrics.read']);
  await renderApp(app, { texts, params: { tab: 'programs' } });
  await screen.findByRole('heading', { name: 'All fine.' });
  expect(screen.queryByRole('tab', { name: 'Programs' })).toBeNull();
});

it('joins changes to the picture and forgets what is gone', () => {
  let d = join(undefined, msg({ kind: 'all', programs: [p(1, 0), p(2, 1), p(3, 2)] }));
  d = join(d, msg({ values: [[2, 50, 9, 0, 0, 4]], gone: [3], programs: [p(4, 1)] }));
  expect([...d.programs.keys()]).toEqual([1, 2, 4]);
  expect(d.programs.get(2)).toMatchObject({ cpu: 50, memory: 9, threads: 4 });
  // The same number for another program in one message.
  expect(join(d, msg({ gone: [2], programs: [p(2, 1, { start: 99 })] })).programs.get(2)!.start).toBe(99);
});

it('draws a tree without losing anybody', () => {
  const t = tree([p(5, 77), p(3, 1), p(1, 0), p(2, 1), p(4, 3), p(8, 9), p(9, 8)]);
  expect(t.map((x) => [x.id, x.depth])).toEqual([[1, 0], [2, 1], [3, 1], [4, 2], [5, 0], [8, 0], [9, 0]]);
});
