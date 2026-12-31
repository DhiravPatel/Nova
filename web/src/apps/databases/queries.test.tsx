import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { mock, onlyPermissions, pressShortcut, problems, type ReactElement } from '@/testing';
import { confirm, press, sent, show, start, until, user } from './kit.fixture.tsx';
import base from './mock.ts';
import { reset } from './windows.ts';

// Typing in the real editor needs a browser; it has its own tests.
vi.mock('@/shared/code', async () => {
  const { useImperativeHandle, useRef } = await import('react');
  function SqlEditor({ ref, value, onChange, label }: { ref?: React.Ref<unknown>; value: string; onChange: (v: string) => void; label: string }): ReactElement {
    const box = useRef<HTMLTextAreaElement>(null);
    useImperativeHandle(ref, () => ({ selection: () => { const e = box.current!; return { text: e.value.slice(e.selectionStart, e.selectionEnd), from: e.selectionStart }; }, insert() {}, focus: () => box.current!.focus(), show() {} }));
    return <textarea ref={box} aria-label={label} value={value} onChange={(e) => onChange(e.target.value)} />;
  }
  return { SqlEditor };
});
beforeEach(() => { reset(); localStorage.clear(); });
afterEach(() => { act(() => reset()); vi.useRealTimers(); });

const desk = { db: 'shop', tab: 'queries' };
const write = async (text: string) => {
  const e = await screen.findByRole('textbox', { name: 'Query' });
  fireEvent.change(e, { target: { value: text } });
  (e as HTMLTextAreaElement).setSelectionRange(0, 0);
  return e as HTMLTextAreaElement;
};
const run = async (text: string) => { await write(text); await press('Run'); };
const bar = () => screen.findByRole('region', { name: 'A change waits for your decision.' });

it('DBS-07: shows rows while they arrive, and how many', async () => {
  const s = await mock(base);
  s.delayMs = 40;
  await show(desk);
  await run('select * from orders');
  expect(await screen.findByText(/rows so far/)).toBeTruthy();
  expect(await screen.findByText('240 rows', {}, { timeout: 4000 })).toBeTruthy();
  expect(await screen.findByRole('grid', { name: 'Values of result 1' })).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-07: begins with examples, and Ctrl+Enter runs only the marked part', async () => {
  const { s } = await start(desk);
  expect(await screen.findByText('Write a query, or choose one from the examples.')).toBeTruthy();
  await press('Count orders');
  const e = await write('select 1; select count(*) from orders');
  e.setSelectionRange(10, 37);
  pressShortcut('mod+Enter');
  expect(await screen.findByText('1 row')).toBeTruthy();
  expect(sent(s, 'databases.query')[0]).toMatchObject({ text: 'select count(*) from orders', rows: 1000 });
});

it('DBS-07: several statements have several results', async () => {
  await start(desk);
  await run('select count(*) from orders; select count(*) from customers');
  expect(await screen.findByRole('grid', { name: 'Values of result 2' })).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-07-E1: names the place of an error and a word that is near', async () => {
  await start(desk);
  await run('select emial from customers');
  expect(await screen.findByText('There is no column “emial”.')).toBeTruthy();
  expect(screen.getByText(/Did you mean “email”/)).toBeTruthy();
});

it('DBS-07: stops a query that takes too long', async () => {
  await start(desk);
  await run('select pg_sleep(100)');
  await press('Stop');
  expect(await screen.findByText('The query was stopped.')).toBeTruthy();
  expect(await screen.findByRole('button', { name: 'Run' })).toBeTruthy();
});

it('DBS-07: says that a query returned nothing', async () => {
  await start(desk);
  await run('select * from drafts');
  expect(await screen.findByText('The query returned nothing.')).toBeTruthy();
});

it('DBS-07: asks for the values of a query', async () => {
  const { s } = await start(desk);
  await run('select * from orders where customer = :customer');
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText(/customer/), '3');
  await press('Run', d);
  await until(s, 'databases.query');
  expect(sent(s, 'databases.query')[0]!['values']).toEqual({ customer: '3' });
});

it('DBS-07: history finds and takes a query again, and is cleared after a question', async () => {
  const { s } = await start(desk);
  await user.click(await screen.findByRole('radio', { name: 'History' }));
  expect(await screen.findByText('select * from orders where id = ?')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('Clear history');
  await confirm('Clear history');
  await until(s, 'databases.history.clear');
  expect(await screen.findByText('You have not run a query here yet.')).toBeTruthy();
});

it('DBS-08: a change waits for a decision, and is kept', async () => {
  const { s } = await start(desk);
  await run("update orders set paid = 'true' where status = 'new'");
  const b = await bar();
  expect(within(b).getByText(/80 rows in orders were changed/)).toBeTruthy();
  expect(b.textContent).toContain('That is what was expected.');
  expect(b.textContent).toMatch(/[12]:\d\d left, then it is taken back/);
  expect(screen.getByRole('button', { name: 'Run' }).getAttribute('aria-disabled')).toBe('true');
  expect(await problems()).toEqual([]);
  await press('Keep', b);
  await until(s, 'databases.step');
  expect(sent(s, 'databases.step')[0]).toMatchObject({ keep: true });
  await waitFor(() => expect(screen.queryByRole('region', { name: 'A change waits for your decision.' })).toBeNull());
  await press('Undo');
  await until(s, 'databases.copies.back');
});

it('DBS-08: says when other rows were expected, and takes the change back', async () => {
  const { s } = await start(desk);
  await run("delete from orders where status = 'sent'");
  const b = await bar();
  expect(b.textContent).toMatch(/80 rows in orders were deleted.*79 rows were expected/);
  await press('Take back', b);
  await until(s, 'databases.step');
  expect(sent(s, 'databases.step')[0]).toMatchObject({ keep: false });
  expect(await screen.findByText('The change was taken back. The rows are as before.')).toBeTruthy();
});

it('DBS-08: the time runs down, is announced, and ends by taking back', async () => {
  await start(desk);
  await write("update orders set paid = 'true' where status = 'new'");
  vi.useFakeTimers();
  const later = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  fireEvent.click(screen.getByRole('button', { name: 'Run' }));
  await later(100);
  const b = screen.getByRole('region', { name: 'A change waits for your decision.' });
  expect(within(b).getByRole('status').textContent).toBe('More than a minute is left.');
  await later(65_000);
  expect(b.textContent).toMatch(/0:5\d left/);
  await later(30_000);
  expect(within(b).getByRole('status').textContent).toBe('Less than half a minute is left. Then the change is taken back.');
  await later(30_000);
  expect(screen.queryByRole('region', { name: 'A change waits for your decision.' })).toBeNull();
  expect(screen.getByText('Nobody decided in time, so the change was taken back. The rows are as before.')).toBeTruthy();
});

it('DBS-08: the bar stays while another page is looked at', async () => {
  await start(desk);
  await run("update orders set paid = 'true' where status = 'new'");
  await bar();
  await user.click(screen.getByRole('tab', { name: 'Tables' }));
  const b = await bar();
  expect(within(b).getByRole('button', { name: 'Show the query' })).toBeTruthy();
  await press('All databases');
  expect(await bar()).toBeTruthy();
});

it('DBS-08-E1: refuses a change without a condition, and lets it through only once and typed', async () => {
  const { s } = await start(desk);
  await run('delete from orders');
  expect(await screen.findByText('Without a condition this would change all 12400 rows.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Add a condition' })).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('I mean all of it');
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText(/Reason/), 'Test data');
  await press('Continue', d);
  await confirm('Allow it once', 'orders');
  await until(s, 'databases.query', 2);
  expect(sent(s, 'databases.allow')[0]).toMatchObject({ text: 'delete from orders', reason: 'Test data' });
  expect(sent(s, 'databases.query')[1]).toMatchObject({ pass: 'pass1' });
  expect((await bar()).textContent).toContain('240 rows in orders were deleted');
});

it('DBS-08: with the level “free” a change counts at once and has a way back', async () => {
  await start({ ...desk, db: 'test' });
  await run("update orders set paid = 'true' where status = 'new'");
  expect(await screen.findByText('80 rows were changed.')).toBeTruthy();
  await press('Bring back');
  expect(await screen.findByText('The old rows are back.')).toBeTruthy();
});

it('DBS-09: runs a saved query with its input', async () => {
  const { s } = await start({ query: 'q1' });
  await user.clear(await screen.findByLabelText('Customer number'));
  await user.type(screen.getByLabelText('Customer number'), '3');
  await press('Run');
  await until(s, 'databases.saved.run');
  expect(sent(s, 'databases.saved.run')[0]).toMatchObject({ query: 'q1', values: { customer: '3' } });
  expect(await screen.findByRole('grid', { name: /Orders of a customer/ })).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-09: draws a chart and gives the same as a table', async () => {
  const s = await mock(base);
  s.handle('databases.saved', () => ({ queries: [{ id: 'q2', name: 'Orders by state', description: '', connection: 'shop', project: '', text: 'select 1', inputs: [], visible: 'everyone', runsAs: 'viewer', show: 'chart', chart: { kind: 'bar', x: 'status', y: ['orders'] }, keepMin: 0, by: 'Kim Example', mine: false, version: 1, changedAt: new Date().toISOString(), broken: false }] }));
  await show({ query: 'q2' });
  await press('Run');
  expect((await screen.findAllByText('7,300')).length).toBeGreaterThan(0);
  await press('Show as a table');
  expect(await screen.findByRole('grid')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('DBS-09: saves a query for others', async () => {
  const { s } = await start(desk);
  await write('select * from orders');
  await press('Save');
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText('Name'), 'All orders');
  expect(await problems()).toEqual([]);
  await press('Save', d);
  await until(s, 'databases.saved.set');
  expect(sent(s, 'databases.saved.set')[0]).toMatchObject({ name: 'All orders', text: 'select * from orders', connection: 'shop' });
});

it('DBS-09: removes a saved query and brings it back', async () => {
  const { s } = await start({ query: 'q1' });
  await press('Remove');
  await until(s, 'databases.saved.remove');
  await press('Undo');
  await until(s, 'databases.saved.remove.back');
});

it('DBS-07: on a phone, and without the right to write queries, there are the saved ones', async () => {
  const s = await mock(base);
  const w = await show(desk, true);
  expect(await screen.findByText(/On a phone you can run saved queries/)).toBeTruthy();
  expect(await screen.findByRole('button', { name: /Orders of a customer/ })).toBeTruthy();
  expect(screen.queryByRole('textbox', { name: 'Query' })).toBeNull();
  w.unmount();
  onlyPermissions(s, ['databases.read']);
  await show(desk);
  expect(await screen.findByRole('button', { name: /Orders of a customer/ })).toBeTruthy();
  expect(screen.queryByRole('textbox', { name: 'Query' })).toBeNull();
});

it('DBS-07: a second window keeps its own text', async () => {
  await start(desk);
  await write('select 1');
  await press('New');
  expect((await screen.findByRole<HTMLTextAreaElement>('textbox', { name: 'Query' })).value).toBe('');
  await user.click(screen.getByRole('tab', { name: /Query 1/ }));
  expect((await screen.findByRole<HTMLTextAreaElement>('textbox', { name: 'Query' })).value).toBe('select 1');
  screen.getByRole('tab', { name: /Query 1/ }).focus();
  await user.keyboard('{Delete}');
  await confirm('Close query');
  await waitFor(() => expect(screen.queryByRole('tab', { name: /Query 1/ })).toBeNull());
});
