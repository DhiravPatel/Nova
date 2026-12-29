import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import type { MockStream } from '@/mock';
import { mock, problems, renderIn } from '@/testing';
import { fold, LogView, type LogEntry } from './logview.tsx';

const user = userEvent.setup();
const line = (n: number, text: string, more: Partial<LogEntry> = {}): LogEntry => ({ id: `l${n}`, at: new Date(1_700_000_000_000 + n).toISOString(), text, ...more });

async function start(first: LogEntry[], more: object = {}) {
  let s!: MockStream;
  const inputs: Record<string, unknown>[] = [];
  const server = await mock(({ stream }) => stream('logs.follow', (i, x) => {
    inputs.push(i);
    s = x;
    x.send({ seq: 1, entries: first, sources: ['app'], live: true, ...more });
  }));
  renderIn(<LogView label="Log of app" stream="logs.follow" input={{ name: 'app' }} empty={{ title: 'Nothing was written yet.' }} fileName="app" />);
  return { server, inputs, send: (entries: LogEntry[], m: object = {}) => act(async () => { s.send({ seq: 2, entries, ...m }); await new Promise((r) => setTimeout(r, 120)); }) };
}

it('LOG02 T01: shows lines, folds repeats and traces, and marks errors with a word', async () => {
  await start([line(1, 'ready'), line(2, 'ready'), line(3, 'ERROR it broke', { level: 'error' }), ...[4, 5, 6, 7].map((n) => line(n, `    at file.js:${n}`))]);
  expect(await screen.findByText('ready')).toBeTruthy();
  expect(screen.getByText('2 times')).toBeTruthy();
  expect(screen.getByText('Error:')).toBeTruthy();
  expect(screen.queryByText(/file.js:4/)).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Show 4 more lines' }));
  expect(screen.getByText(/file.js:4/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('LOG02 T01: stops when the person scrolls up and counts what arrives', async () => {
  const s = await start([line(1, 'one')]);
  const log = await screen.findByRole('log');
  fireEvent.wheel(log, { deltaY: -50 });
  await s.send([line(2, 'two'), line(3, 'three')]);
  await user.click(await screen.findByRole('button', { name: '2 new lines' }));
  expect(screen.getByText('New lines appear at the end')).toBeTruthy();
});

it('LOG02 T02: fills the gap without showing a line twice', async () => {
  const s = await start([line(1, 'one')]);
  await screen.findByText('one');
  await act(async () => { s.server.drop(); await new Promise((r) => setTimeout(r, 30)); });
  await act(async () => s.server.restore());
  await waitFor(() => expect(s.inputs.length).toBeGreaterThan(1));
  await s.send([line(1, 'one'), line(2, 'two')], { resumed: true, live: true });
  expect(await screen.findByText(/^The stream was interrupted for \d+ seconds?\. The gap was filled\.$/)).toBeTruthy();
  expect(screen.getAllByText('one')).toHaveLength(1);
});

it('LOG02 T05: names what a sample leaves out and can show everything', async () => {
  const s = await start([line(1, 'one')]);
  await screen.findByText('one');
  await s.send([line(2, '', { skipped: 1234 })], { rate: 9000 });
  expect(screen.getByText('1,234 lines came too fast and are not shown.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Show everything' }));
  await waitFor(() => expect(s.inputs.at(-1)).toMatchObject({ speed: 'all' }));
});

it('searches on the server and says when nothing matches or nothing exists', async () => {
  const s = await start([]);
  expect(await screen.findByText('Nothing was written yet.')).toBeTruthy();
  await user.type(screen.getByLabelText('Mark words'), 'shop');
  await user.click(await screen.findByRole('button', { name: 'Only these lines' }));
  await waitFor(() => expect(s.inputs.at(-1)).toMatchObject({ text: 'shop' }));
  expect(await screen.findByText('No line matches.')).toBeTruthy();
});

it('foreign text stays text', async () => {
  await start([line(1, '<img src=x onerror=alert(1)>')]);
  expect(await screen.findByText('<img src=x onerror=alert(1)>')).toBeTruthy();
  expect(document.querySelector('[role=log] img')).toBeNull();
});

it('folds 20,000 lines quickly', () => {
  const l = Array.from({ length: 20_000 }, (_, i) => line(i, `line ${i}`));
  const t = performance.now();
  expect(fold(l)).toHaveLength(20_000);
  expect(performance.now() - t).toBeLessThan(200);
});
