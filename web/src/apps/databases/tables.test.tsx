import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { expect, it } from 'vitest';
import { fault } from '@/mock';
import { mock, onlyPermissions, problems } from '@/testing';
import { choose, confirm, orders, press, sent, show, start, until, user } from './kit.fixture.tsx';
import base from './mock.ts';

const grid = () => screen.findByRole('grid', { name: 'Rows of public.orders' });
/** The fields of a row of the sheet, the first is the row's mark. */
const cells = async (n: number) => { await grid(); return within(await waitFor(() => { const r = screen.getAllByRole('row')[n]; if (!r) throw new Error('no row'); return r; })).getAllByRole('gridcell'); };
const STATUS = 3;
const NOTE = 5;
const type = async (row: number, col: number, text: string) => {
  fireEvent.doubleClick((await cells(row))[col]!);
  const f = await screen.findByLabelText(/^Value of/);
  await user.clear(f);
  await user.type(f, `${text}{Enter}`);
};
const review = async () => { await press(/^Review/); return screen.findByRole('dialog'); };

it('DBS-04: searches and orders the list, and opens a table', async () => {
  const { s, w } = await start({ db: 'shop' });
  expect(await screen.findByText('6 entries')).toBeTruthy();
  await choose('Order', 'By size');
  await waitFor(() => expect(screen.getAllByRole('option')[0]!.textContent).toContain('events'));
  await user.type(screen.getByLabelText('Search tables'), 'ord');
  await waitFor(() => expect(sent(s, 'databases.structure').at(-1)).toMatchObject({ search: 'ord', sort: 'size' }));
  await user.click(await screen.findByRole('option', { name: /^Table ?orders/ }));
  await waitFor(() => expect(w.params()).toMatchObject({ table: 'orders', schema: 'public' }));
});

it('DBS-04: shows structure, relations and indexes that nobody uses', async () => {
  await start({ ...orders, view: 'structure' });
  const columns = await screen.findByRole('grid', { name: 'Columns' });
  expect(within(columns).getByText('numeric(10,2)')).toBeTruthy();
  expect(await screen.findByRole('grid', { name: 'Indexes' })).toBeTruthy();
  expect(screen.getAllByText('Refers to').length).toBeGreaterThan(0);
  expect(screen.getAllByText('Referred to by').length).toBeGreaterThan(0);
  expect(await problems()).toEqual([]);
});

it('DBS-05: tells no value from empty text, and covers nothing by accident', async () => {
  await start(orders);
  expect((await cells(1))[NOTE]!.textContent).toBe('no value');
  expect((await cells(2))[NOTE]!.textContent).toBe('empty text');
  expect((await cells(1))[8]!.textContent).toMatch(/^Binary/);
  expect(await problems()).toEqual([]);
});

it('DBS-05: moves, sorts and opens with the keyboard alone', async () => {
  const { w } = await start(orders);
  const g = await grid();
  g.focus();
  await user.keyboard('{ArrowDown}{ArrowRight}{ArrowRight}{ArrowRight}{F2}');
  const f = await screen.findByLabelText('Value of status');
  await user.clear(f);
  await user.type(f, 'done{Enter}');
  expect(await screen.findByRole('button', { name: 'Review 1 change' })).toBeTruthy();
  expect(document.activeElement).toBe(g);
  await user.keyboard('{Delete}');
  expect(await screen.findByRole('img', { name: 'Deleted' })).toBeTruthy();
  await press(/^total/);
  await waitFor(() => expect(w.params().sort).toEqual({ column: 'total', down: false }));
});

it('DBS-05: warns about a slow sort and offers an index', async () => {
  await start({ ...orders, sort: { column: 'total', down: false } });
  expect(await screen.findByText('Sorting this column takes long, because it has no index.')).toBeTruthy();
  await press('Add an index on total');
  const d = await screen.findByRole('dialog');
  expect(within(d).getByRole('checkbox', { name: /^total/ }).getAttribute('aria-checked')).toBe('true');
});

it('DBS-05: a sort that takes long can be stopped', async () => {
  const s = await mock(base);
  const w = await show(orders);
  await grid();
  s.handle('databases.rows', () => new Promise(() => {}));
  await press(/^total/);
  await user.click(await screen.findByRole('button', { name: 'Stop sorting' }, { timeout: 4000 }));
  expect(w.params().sort).toBeUndefined();
});

it('DBS-05: filters, says that nothing matches, and leads out again', async () => {
  const { s, w } = await start(orders);
  await grid();
  await press('Add filter');
  const pop = await screen.findByRole('dialog');
  await choose('Column', /^status/, pop);
  await choose('Condition', 'contains', pop);
  await user.type(within(pop).getByLabelText('Value'), 'zzz');
  await press('Use filter', pop);
  expect(await screen.findByText('No row matches these filters.')).toBeTruthy();
  expect(sent(s, 'databases.rows').at(-1)!['filters']).toEqual([{ column: 'status', op: 'contains', value: 'zzz' }]);
  expect(screen.getByText('status contains zzz')).toBeTruthy();
  await press('Remove all filters');
  expect(await grid()).toBeTruthy();
  expect(w.params().filters).toBeUndefined();
});

it('DBS-05: an empty table offers a row and an import', async () => {
  await start({ ...orders, table: 'drafts' });
  expect(await screen.findByText('This table is empty. Add a row or import a file.')).toBeTruthy();
  expect(screen.getAllByRole('button', { name: 'Add row' }).length).toBeGreaterThan(0);
  expect(await problems()).toEqual([]);
});

it('DBS-05: follows a relation to the row it means', async () => {
  const { w } = await start(orders);
  await user.click((await screen.findAllByRole('button', { name: 'Go to public.customers' }))[0]!);
  await waitFor(() => expect(w.params()).toMatchObject({ table: 'customers', filters: [{ column: 'id', op: 'is', value: '1' }] }));
  expect(await screen.findByRole('grid', { name: 'Rows of public.customers' })).toBeTruthy();
});

it('DBS-05: covers personal data until somebody asks for them', async () => {
  const { s } = await start({ ...orders, table: 'customers' });
  expect(await screen.findByText(/Covered, because they seem to hold personal data: email/)).toBeTruthy();
  await press('Show');
  expect(await screen.findByText('Personal data are shown for ten minutes.')).toBeTruthy();
  await waitFor(() => expect(sent(s, 'databases.rows').at(-1)).toMatchObject({ uncover: true }));
  expect(sent(s, 'databases.uncover')[0]).toMatchObject({ columns: ['email'] });
  await press('Cover again');
  expect(await screen.findByText(/^Covered, because/)).toBeTruthy();
  expect(screen.queryByText('Personal data are shown for ten minutes.')).toBeNull();
});

it('DBS-05: turns pages by key and counts only when asked', async () => {
  const { s } = await start(orders);
  expect(await screen.findByText(/About 12,400 rows/)).toBeTruthy();
  await press('Count exactly');
  expect(await screen.findByText('Exactly 12,407 rows.')).toBeTruthy();
  await press('Next');
  await waitFor(() => expect(sent(s, 'databases.rows').at(-1)!['after']).toEqual(['100']));
  await waitFor(async () => expect((await cells(1))[0]!.textContent).toBe('101'));
  await press('Previous');
  await waitFor(() => expect(sent(s, 'databases.rows').at(-1)).toMatchObject({ back: true, after: ['101'] }));
});

it('DBS-05-E2: builds the view anew when the structure changed', async () => {
  const { s } = await start(orders);
  await grid();
  const table = { schema: 'public', name: 'orders', kind: 'table', rows: 1, bytes: 1, indexBytes: 1, columns: [{ name: 'gift', type: 'text', class: 'text', nullable: false, hasDefault: false, key: 1 }], indexes: [], from: [], to: [], checks: [], triggers: [], users: [], unique: ['gift'], mark: 'm2', canInsert: true, canUpdate: true, canDelete: true, personal: [] };
  s.handle('databases.table', () => table);
  s.handle('databases.rows', ({ mark }: { mark: string }) => {
    if (mark !== 'm2') throw fault('DBS-05-E2', 'This table has a new structure.', { data: { mark: 'm2' } });
    return { columns: [{ name: 'gift', type: 'text', class: 'text' }], rows: [['ribbon']], covered: [], estimate: 1, noIndex: false, mark: 'm2' };
  });
  await choose('Rows on a page', '50 rows');
  expect(await screen.findByText('This table has a new structure.')).toBeTruthy();
  expect(within(await grid()).getByText('ribbon')).toBeTruthy();
});

it('DBS-05: shows a long value and a picture in the side panel', async () => {
  await start(orders);
  fireEvent.doubleClick((await cells(1))[7]!);
  const panel = await screen.findByRole('region', { name: 'Row 1' });
  expect(await within(panel).findByRole('tree')).toBeTruthy();
  expect(await problems()).toEqual([]);
  fireEvent.click((await cells(1))[8]!);
  expect(await within(panel).findByRole('img', { name: 'Picture from receipt' })).toBeTruthy();
  await press('Next row', panel);
  expect(await screen.findByRole('region', { name: 'Row 2' })).toBeTruthy();
});

it('DBS-06: collects changes, shows them, and writes all together', async () => {
  const { s } = await start(orders);
  await type(1, STATUS, 'done');
  await type(2, NOTE, 'Gift');
  expect(await screen.findAllByRole('img', { name: 'Changed' })).toHaveLength(2);
  await waitFor(() => expect((sent(s, 'databases.draft.set').at(-1)!['changes'] as unknown[]).length).toBe(2), { timeout: 3000 });
  const d = await review();
  expect(within(d).getByText('0 new, 2 changed, 0 deleted. All of it is written together, or nothing.')).toBeTruthy();
  expect(await within(d).findByText(/UPDATE orders SET status = 'done'/)).toBeTruthy();
  expect(within(d).getByText('This is production.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('Write 2 changes', d);
  expect(await screen.findByText('2 changes were written to public.orders.')).toBeTruthy();
  expect(sent(s, 'databases.changes.write')[0]).toMatchObject({ mark: 'm1', copy: true, changes: [{ kind: 'update', key: { id: '1' }, old: { status: 'new' }, new: { status: 'done' } }, { kind: 'update', key: { id: '2' }, old: { note: '' }, new: { note: 'Gift' } }] });
  await press('Undo');
  expect(await screen.findByText('The old rows are back.')).toBeTruthy();
  await waitFor(async () => expect((await cells(1))[STATUS]!.textContent).toBe('new'));
});

it('DBS-06: Escape leaves the old value, a wrong value is named at once', async () => {
  await start(orders);
  fireEvent.doubleClick((await cells(1))[2]!);
  const f = await screen.findByLabelText('Value of total');
  await user.clear(f);
  await user.type(f, '12,5{Enter}');
  expect(await screen.findByRole('alert')).toHaveProperty('textContent', 'This is not a number.');
  await user.keyboard('{Escape}');
  await waitFor(() => expect(screen.queryByLabelText('Value of total')).toBeNull());
  expect(screen.queryByRole('button', { name: /^Review/ })).toBeNull();
});

it('DBS-06: sets a field to no value and to empty text', async () => {
  const { s } = await start(orders);
  fireEvent.doubleClick((await cells(2))[NOTE]!);
  await screen.findByLabelText('Value of note');
  await press('no value');
  await waitFor(async () => expect((await cells(2))[NOTE]!.textContent).toBe('no value'));
  fireEvent.contextMenu((await cells(1))[NOTE]!);
  await user.click(await screen.findByRole('menuitem', { name: 'Set to empty text' }));
  await waitFor(() => expect(sent(s, 'databases.draft.set').at(-1)!['changes']).toEqual([
    expect.objectContaining({ old: { note: '' }, new: { note: null } }), expect.objectContaining({ old: { note: null }, new: { note: '' } }),
  ]), { timeout: 3000 });
});

it('DBS-06: a draft is there again, and only then can be typed', async () => {
  const s = await mock(base);
  s.handle('databases.draft', () => ({ changes: [{ kind: 'update', key: { id: '1' }, old: { status: 'new' }, new: { status: 'sent' } }], at: new Date(Date.now() - 3_600_000).toISOString() }));
  await show(orders);
  expect(await screen.findByText(/One change from .* is still here and not written yet/)).toBeTruthy();
  expect((await cells(1))[STATUS]!.textContent).toBe('sent');
});

it('DBS-06: without the earlier draft nothing can be changed', async () => {
  const s = await mock(base);
  s.handle('databases.draft', () => { throw fault('INTERNAL', 'No.', { status: 500 }); });
  await show(orders);
  expect(await screen.findByText(/could not check for earlier changes/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Add row' })).toBeNull();
});

it('DBS-06-E1: a conflict shows both versions, and each row gets a decision', async () => {
  const { s } = await start(orders);
  await type(1, STATUS, 'done');
  let n = 0;
  const write = sent(s, 'databases.changes.write');
  expect(write).toHaveLength(0);
  s.handle('databases.changes.write', () => {
    if (n++) return { changed: 1, rows: [] };
    throw fault('DBS-06-E1', 'Somebody else has changed this row in the meantime.', { data: { conflicts: [{ change: 0, now: { id: '1', status: 'sent' } }] } });
  });
  await press('Write 1 change', await review());
  expect(await screen.findByText('Somebody else has changed this row in the meantime.')).toBeTruthy();
  const d = await screen.findByRole('dialog', { name: /Somebody else/ });
  const line = within(d).getByRole('row', { name: /status/ });
  expect(line.textContent).toBe('statusnewsentdone');
  expect(within(d).getByRole('button', { name: 'Continue' }).getAttribute('aria-disabled')).toBe('true');
  expect(await problems()).toEqual([]);
  await press('Take mine', d);
  await press('Continue', d);
  await press('Write 1 change');
  await until(s, 'databases.changes.write', 2);
  expect(sent(s, 'databases.changes.write')[1]!['changes']).toEqual([{ kind: 'update', key: { id: '1' }, old: { status: 'sent' }, new: { status: 'done' } }]);
});

it('DBS-06-E2: a rule of the database is shown at the field, and nothing was written', async () => {
  await start(orders);
  await type(1, STATUS, 'forbidden');
  await press('Write 1 change', await review());
  expect(await screen.findByText('One value does not fit.')).toBeTruthy();
  expect(screen.getByText(/orders_status_check/)).toBeTruthy();
  expect(screen.getByText('Nothing was written.')).toBeTruthy();
  await press('Not yet');
  expect((await cells(1))[STATUS]!.getAttribute('aria-invalid')).toBe('true');
});

it('DBS-06: a new row names what it still needs', async () => {
  await start(orders);
  await grid();
  await press('Add row');
  expect(await screen.findByRole('img', { name: 'New' })).toBeTruthy();
  const d = await review();
  expect((await within(d).findAllByText(/needs a value/)).length).toBeGreaterThan(0);
  expect(within(d).getByRole('button', { name: 'Write 1 change' }).getAttribute('aria-disabled')).toBe('true');
});

it('DBS-06: deletes several rows after a look', async () => {
  const { s } = await start(orders);
  await user.click(await screen.findByRole('checkbox', { name: 'Select row 1' }));
  await user.click(screen.getByRole('checkbox', { name: 'Select row 2' }));
  await press('Delete 2 rows');
  await press('Write 2 changes', await review());
  await until(s, 'databases.changes.write');
  expect((sent(s, 'databases.changes.write')[0]!['changes'] as { kind: string }[]).map((c) => c.kind)).toEqual(['delete', 'delete']);
});

it('DBS-06: says why rows cannot be changed', async () => {
  await start({ ...orders, table: 'events' });
  expect(await screen.findByText('Rows cannot be changed here.')).toBeTruthy();
  expect(screen.getByText(/no unique key/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Add row' })).toBeNull();
});

it('DBS-06: whoever may only read, and an old version, get no way to change rows', async () => {
  const s = await mock(base);
  onlyPermissions(s, ['databases.read']);
  const w = await show(orders);
  await grid();
  expect(screen.queryByRole('button', { name: 'Add row' })).toBeNull();
  w.unmount();
  await mock(base);
  await show({ ...orders, db: 'old' });
  await grid();
  expect(screen.getByText(/NOVA only reads, copies and moves it/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Add row' })).toBeNull();
});

it('DBS-05: on a phone rows are a list, and one row fills the page', async () => {
  await mock(base);
  await show(orders, true);
  await press('Show row 1');
  const panel = await screen.findByRole('region', { name: 'Row 1' });
  expect(await problems()).toEqual([]);
  await press('Back to the rows', panel);
  expect(await screen.findByRole('button', { name: 'Show row 1' })).toBeTruthy();
});

it('DBS-11: adds a column after showing steps, locks and both versions', async () => {
  const { s } = await start({ ...orders, view: 'structure' });
  await press('Add column');
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText('Name of the column'), 'gift');
  await press('Check the change', d);
  expect(await within(d).findByText(/ALTER TABLE orders ADD COLUMN gift/)).toBeTruthy();
  expect(within(d).getByRole('row', { name: /gift/ })).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('radio', { name: /Only here/ }));
  await press('Change now', d);
  await confirm('Change now', 'orders');
  await until(s, 'databases.edit');
  expect(sent(s, 'databases.edit')[0]).toMatchObject({ mark: 'm1', edits: [{ do: 'add-column', name: 'gift' }] });
  expect(await screen.findByText('The structure of public.orders was changed.')).toBeTruthy();
});

it('DBS-11: writes a step file when the project has such files', async () => {
  const { s } = await start({ ...orders, view: 'structure' });
  await press('Add index');
  const d = await screen.findByRole('dialog');
  await user.click(within(d).getByRole('checkbox', { name: /^placed/ }));
  await press('Check the change', d);
  expect(await within(d).findByText('Others can go on working.')).toBeTruthy();
  await press('Write the file', d);
  await until(s, 'databases.edit.file');
  expect(await screen.findByText(/migration.sql was written/)).toBeTruthy();
});

it('DBS-11-E1: rows that do not fit need a value first', async () => {
  const { s } = await start({ ...orders, view: 'structure' });
  await press('Actions for note');
  await user.click(await screen.findByRole('menuitem', { name: /Require a value/ }));
  const d = await screen.findByRole('dialog');
  const again = within(d).queryByRole('button', { name: 'Check the change' });
  if (again) await user.click(again);
  expect(await within(d).findByText('214 rows have no value, but the column requires one.')).toBeTruthy();
  await user.type(within(d).getByLabelText(/Value for these rows/), 'none');
  await press('Use this value', d);
  await waitFor(() => expect(within(d).queryByText(/214 rows/)).toBeNull());
  expect((sent(s, 'databases.edit.look').at(-1)!['edits'] as { fill: string }[])[0]!.fill).toBe('none');
});
