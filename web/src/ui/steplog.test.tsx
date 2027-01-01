import { act, fireEvent, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderIn } from '@/testing';
import { ansi } from './ansi.ts';
import { MOST_LINES, StepLines, wraps, type StepLine } from './steplines.ts';
import { EnvLabel } from './envlabel.tsx';
import { StepLog } from './steplog.tsx';

const user = userEvent.setup();
const at = '2026-01-01T10:00:00Z';
const many = (n: number, from = 0, step = 'build'): StepLine[] => Array.from({ length: n }, (_, i) => ({ n: from + i, step, at, text: `line ${from + i}` }));
const wait = (ms: number) => act(() => new Promise((r) => setTimeout(r, ms)));

it('DEP-06: keeps colours and takes the effect from everything else', () => {
  expect(ansi('\x1b[31mred\x1b[0m plain')).toEqual({ text: 'red plain', spans: [{ from: 0, to: 3, look: 'text-danger' }] });
  expect(ansi('\x1b[1;38;5;2mok\x1b[39m!').spans).toEqual([{ from: 0, to: 2, look: 'text-success font-semibold' }, { from: 2, to: 3, look: 'font-semibold' }]);
  expect(ansi('10%\r50%\r100%\r').text).toBe('100%');
  expect(ansi('\x1b]0;title\x07a\x1b[2Jb\x1b]8;;https://x.example\x1b\\c').text).toBe('abc');
  expect(ansi('a\u202eb\0c\x07').text).toBe('a\ufffdb␀c␇');
  expect(ansi('a\tb').text).toBe('a       b');
});

it('DEP-06: wraps by width, also with wide signs', () => {
  expect(wraps('abcdefgh', 3)).toEqual([0, 3, 6]);
  expect(wraps('漢字漢字', 4)).toEqual([0, 2]);
  expect(wraps('abcdefgh', 0)).toEqual([0]);
});

it('DEP-06-T07: 100,000 lines and 5,000 more in a second stay cheap', async () => {
  await mock();
  const lines = new StepLines();
  let t = performance.now();
  lines.add(many(100_000));
  expect(performance.now() - t).toBeLessThan(1500);
  renderIn(<StepLog label="Log" lines={lines} steps={[{ id: 'build', title: 'Build', state: 'Runs', open: true }]} onToggle={() => {}} follow />);
  expect(screen.getByText('line 99999')).toBeTruthy();
  expect(screen.queryByText('line 5')).toBeNull();
  expect(document.querySelectorAll('time').length).toBeLessThan(120);
  t = performance.now();
  for (let i = 0; i < 10; i++) lines.add(many(500, 100_000 + i * 500));
  expect(performance.now() - t).toBeLessThan(250);
  await wait(150);
  expect(screen.getByText('line 104999')).toBeTruthy();
});

it('drops the oldest lines beyond the limit and leaves repeated ones out', () => {
  const lines = new StepLines();
  lines.add(many(10));
  lines.add(many(12));
  expect(lines.count('build')).toBe(12);
  lines.add(many(Math.ceil(MOST_LINES * 1.1), 12));
  expect(lines.total).toBe(MOST_LINES);
  expect(lines.dropped('build')).toBeGreaterThan(0);
});

it('DEP-06: folds steps, searches, links, jumps to the cause and stops following', async () => {
  await mock();
  const lines = new StepLines();
  lines.add([...many(300, 0, 'fetch'), ...many(200, 300), { n: 500, step: 'build', at, bad: true, text: 'src/a.ts:3 <img src=x>' }, ...many(200, 501)]);
  const toggled: unknown[] = [];
  let opened = 0;
  const draw = (words = '', key = 1) => (
    <StepLog label="Log" lines={lines} words={words} follow onToggle={(...x) => toggled.push(x)} jump={{ step: 'build', n: 500, key }}
      links={(text) => (text.startsWith('src/a.ts') ? [{ from: 0, to: 10, label: 'Open src/a.ts', run: () => { opened++; } }] : [])}
      steps={[{ id: 'fetch', title: 'Fetch', state: 'Done', open: false }, { id: 'build', title: 'Build', state: 'Failed', open: true, cause: 500, note: 'The beginning is missing.' }]} />
  );
  const r = renderIn(draw());
  expect(await screen.findByText(/<img src=x>/)).toBeTruthy();
  expect(document.querySelector('[role=region] img')).toBeNull();
  await user.click(screen.getByRole('button', { name: /Open src\/a.ts$/ }));
  expect(opened).toBe(1);
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: /^Fetch/ }));
  expect(toggled).toEqual([['fetch', true]]);
  fireEvent.wheel(screen.getByRole('region', { name: 'Log' }), { deltaY: -10 });
  await user.click(screen.getByRole('button', { name: /end/i }));
  expect(screen.getByText('line 700')).toBeTruthy();
  r.unmount();
  renderIn(draw('line 69', 2));
  expect(screen.getAllByText('line 69', { selector: 'mark' })).toHaveLength(10);
});

it('DEP-12: labels carry pattern, colour and word', () => {
  renderIn(<><EnvLabel label="Production" colour="red" kind="production" /><EnvLabel label="Test" colour="strange" kind="test" /></>);
  expect(screen.getByText('Production').parentElement!.style.backgroundColor).toBe('rgb(180, 35, 24)');
  expect(document.querySelectorAll('[data-pattern]')).toHaveLength(2);
});
