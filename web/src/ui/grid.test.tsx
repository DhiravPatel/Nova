import { fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Pencil } from 'lucide-react';
import { useState } from 'react';
import { expect, it, vi } from 'vitest';
import { mock, problems, renderIn } from '@/testing';
import { DataGrid, PlainTable, TextInput, type GridPlace } from './index.ts';

const user = userEvent.setup();
const columns = Array.from({ length: 100 }, (_, i) => ({ id: `c${i}`, header: `Column ${i}`, sub: 'text', width: 160 }));
const base = { label: 'Values', columns, rows: 5000, rowKey: (r: number) => `k${r}`, cell: (r: number, c: number) => `${r}/${c}`, text: (r: number, c: number) => `${r}/${c}` };
const grid = () => screen.getByRole('grid', { name: 'Values' });
const active = () => document.getElementById(grid().getAttribute('aria-activedescendant')!)?.textContent;

it('draws only what is visible in both directions', async () => {
  await mock();
  renderIn(<DataGrid {...base} />);
  expect(grid().getAttribute('aria-rowcount')).toBe('5001');
  expect(grid().getAttribute('aria-colcount')).toBe('101');
  expect(screen.getAllByRole('row').length).toBeLessThan(50);
  expect(screen.getAllByRole('columnheader').length).toBeLessThan(20);
  expect(await problems()).toEqual([]);
});

it('moves from field to field, opens and selects with the keyboard alone', async () => {
  await mock();
  const open = vi.fn();
  const pick = vi.fn();
  renderIn(<DataGrid {...base} onOpen={open} selection={new Set()} onSelection={pick} />);
  await user.tab();
  while (document.activeElement !== grid()) await user.tab();
  expect(active()).toBe('0/0');
  await user.keyboard('{ArrowDown}{ArrowDown}{ArrowRight}');
  expect(active()).toBe('2/1');
  await user.keyboard('{Enter} ');
  expect(open).toHaveBeenCalledWith({ row: 2, col: 1 });
  expect(pick).toHaveBeenCalledWith(new Set(['k2']));
});

it('sorts up, down and not at all, names marked rows, and gives the keyboard back after typing', async () => {
  await mock();
  const sorted: unknown[] = [];
  function V() {
    const [sort, setSort] = useState<{ by: string; desc: boolean } | null>(null);
    const [at, setAt] = useState<GridPlace | null>(null);
    return <DataGrid {...base} sort={sort} onSort={(s) => { sorted.push(s); setSort(s); }} mark={(r) => (r === 1 ? { tone: 'warning', icon: Pencil, label: 'Changed' } : undefined)} editing={at} onOpen={setAt} editor={() => <TextInput label="Value" value="" onChange={() => {}} autoFocus onEnter={() => setAt(null)} />} />;
  }
  renderIn(<V />);
  for (let i = 0; i < 3; i++) await user.click(screen.getByRole('button', { name: /^Column 0/ }));
  expect(sorted).toEqual([{ by: 'c0', desc: false }, { by: 'c0', desc: true }, null]);
  expect(within(screen.getAllByRole('row')[2]!).getByRole('img', { name: 'Changed' })).toBeTruthy();
  fireEvent.doubleClick(screen.getByText('1/0'));
  await user.keyboard('{Enter}');
  expect(document.activeElement).toBe(grid());
});

it('compares a few values side by side, each row named by its first cell', async () => {
  await mock();
  renderIn(<PlainTable label={columns[0]!.header} head={['a', 'b']} rows={[{ key: '1', cells: ['x', 'y'] }]} />);
  expect(screen.getByRole('rowheader', { name: 'x' })).toBeTruthy();
  expect(screen.getAllByRole('columnheader')).toHaveLength(2);
  expect(await problems()).toEqual([]);
});
