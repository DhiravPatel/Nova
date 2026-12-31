import { act } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { drafts } from '@/sdk';
import { notices } from '@/testing';
import { fault } from '@/mock';
import { mock } from '@/testing';
import databases from './mock.ts';
import { add, change, close, decide, find, reset, restore, run, setText, stop, watched, wrongPlace } from './windows.ts';

const d = { rows: 1000, timeoutMs: 30_000 };
const later = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
const begin = async (text: string, connection = 'shop') => {
  const id = add(connection, d, { text });
  run(id, text, 0);
  await later(50);
  return id;
};
beforeEach(async () => { reset(); localStorage.clear(); });
afterEach(() => { reset(); vi.useRealTimers(); });
const fake = async () => { const s = await mock(databases); vi.useFakeTimers(); return s; };

it('finds the wrong word, the wrong line, or nothing', () => {
  expect(wrongPlace('select emial from x', 1, 7)).toEqual({ from: 7, to: 12 });
  expect(wrongPlace('a\n  bc d', 2, -1)).toEqual({ from: 4, to: 8 });
  expect(wrongPlace('a ) b', 1, 2)).toEqual({ from: 2, to: 3 });
  expect(wrongPlace('a', undefined, -1)).toBeNull();
});

it('DBS-07: rows arrive in portions and are all there at the end', async () => {
  await fake();
  const id = await begin('select * from orders');
  await later(500);
  expect(find(id)).toMatchObject({ running: false, failure: undefined });
  expect(find(id)!.results[0]!.rows).toHaveLength(240);
  expect(find(id)!.results[0]!.done).toMatchObject({ rows: 240, cut: false });
});

it('DBS-07: a query goes on without a view, and can be stopped', async () => {
  await fake();
  const id = await begin('select pg_sleep(9)');
  expect(find(id)!.running).toBe(true);
  stop(id);
  expect(find(id)).toMatchObject({ running: false, stopped: true });
});

it('DBS-07: the error is marked in the whole text, not only in the part that ran', async () => {
  await fake();
  const id = add('shop', d, { text: 'select 1;\nselect emial from customers' });
  run(id, 'select emial from customers', 10);
  await later(50);
  expect(find(id)!.failure).toMatchObject({ from: 17, to: 22, fault: { code: 'DBS-07-E1' } });
});

it('DBS-08: an open change blocks the window, and ends by itself after two minutes', async () => {
  await fake();
  const id = await begin("update orders set paid = 'true' where status = 'new'");
  expect(find(id)!.open).toMatchObject({ affected: 80, verb: 'update' });
  close(id);
  expect(find(id)).toBeTruthy();
  await later(100_000);
  expect(find(id)!.open).toBeTruthy();
  await later(25_000);
  expect(find(id)).toMatchObject({ open: undefined, ended: 'expired' });
});

it('DBS-08: a decision that comes too late says that the change was taken back', async () => {
  const s = await fake();
  const id = await begin("update orders set paid = 'true' where status = 'new'");
  s.handle('databases.step', () => { throw fault('DBS-EXPIRED', 'The open change was taken back.'); });
  let f: unknown;
  await act(async () => { const p = decide(id, true).then((x) => { f = x; }); await vi.advanceTimersByTimeAsync(50); await p; });
  expect(f).toMatchObject({ code: 'DBS-EXPIRED' });
  expect(find(id)).toMatchObject({ open: undefined, ended: 'expired' });
});

it('DBS-08: without a visible window a notice asks for the decision', async () => {
  await fake();
  const away = watched((w) => ({ text: `open ${w.open!.affected}`, body: '', action: 'Decide' }));
  const id = await begin("update orders set paid = 'true' where status = 'new'");
  expect(notices.get()).toHaveLength(0);
  away();
  await later(10);
  expect(notices.get()).toMatchObject([{ text: 'open 80' }]);
  await act(async () => { const p = decide(id, false); await vi.advanceTimersByTimeAsync(50); await p; });
  expect(find(id)).toMatchObject({ open: undefined, ended: 'back' });
  expect(notices.get().filter((n) => n.text === 'open 80')).toHaveLength(0);
});

it('DBS-07: texts are kept for the next visit, values and results are not', async () => {
  await fake();
  const id = add('shop', d);
  change(id, { values: { secret: 'x1' } });
  setText(id, 'select 1');
  await later(400);
  const kept = drafts.get<unknown[]>('databases.queries.shop')!.value;
  expect(kept).toMatchObject([{ id, text: 'select 1' }]);
  expect(JSON.stringify(kept)).not.toContain('x1');
  reset();
  const p = restore('shop', d);
  await later(50);
  await p;
  expect(find(id)).toMatchObject({ text: 'select 1', running: false });
});

it('DBS-08: finds a change again that is still open after the page was loaded anew', async () => {
  await fake();
  const id = await begin("update orders set paid = 'true' where status = 'new'");
  setText(id, "update orders set paid = 'true' where status = 'new' ");
  await later(400);
  reset();
  const p = restore('shop', d);
  await later(50);
  await p;
  expect(find(id)!.open).toMatchObject({ affected: 80 });
});
