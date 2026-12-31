import { expect, it } from 'vitest';
import { after, canEdit, idOf, inverse, keepMine, setCell, setNew, toggleDelete, wrongValue } from './edits.ts';
import type { Change, Column, Table } from './types.ts';

const col = (name: string, cls: Column['class'], p: Partial<Column> = {}): Column => ({ name, type: 'x', class: cls, nullable: false, hasDefault: false, ...p });
const key = { id: '1' };

it('DBS-06: a change keeps the value that was read, and going back to it leaves nothing', () => {
  let l = setCell([], key, 'status', 'new', 'sent');
  expect(l).toEqual([{ kind: 'update', key, old: { status: 'new' }, new: { status: 'sent' } }]);
  l = setCell(l, key, 'status', 'sent', 'done');
  expect(l[0]).toMatchObject({ old: { status: 'new' }, new: { status: 'done' } });
  l = setCell(l, key, 'note', null, '');
  expect(l).toHaveLength(1);
  l = setCell(l, key, 'note', '', null);
  l = setCell(l, key, 'status', 'done', 'new');
  expect(l).toEqual([]);
});

it('DBS-06: no value and empty text are two different things', () => {
  expect(setCell([], key, 'note', null, '')).toHaveLength(1);
  expect(setCell([], key, 'note', '', null)).toHaveLength(1);
  expect(setCell([], key, 'note', null, null)).toEqual([]);
  expect(idOf({ a: null })).not.toBe(idOf({ a: '' }));
  expect(idOf({ a: '1', b: '2' })).toBe(idOf({ b: '2', a: '1' }));
});

it('DBS-06: marking for deletion drops what was typed, and can be taken back', () => {
  const typed = setCell([], key, 'status', 'new', 'sent');
  const l = toggleDelete(typed, key, { id: '1', status: 'new', details: { text: 'x', size: 9000 } });
  expect(l).toEqual([{ kind: 'delete', key, old: { id: '1', status: 'new' } }]);
  expect(toggleDelete(l, key, {})).toEqual([]);
});

it('DBS-06: a new row can hold a value, no value, or leave the column to the database', () => {
  const l: Change[] = [{ kind: 'insert', new: {} }];
  const typed = setNew(l, 0, 'note', null);
  expect(typed[0]!.new).toEqual({ note: null });
  expect(setNew(typed, 0, 'note', undefined)[0]!.new).toEqual({});
});

it('DBS-06-E1: taking mine once more begins from what is there now', () => {
  const l = setCell([], key, 'status', 'new', 'sent');
  expect(keepMine(l, { change: 0, now: { id: '1', status: 'done' } })).toEqual([{ kind: 'update', key, old: { status: 'done' }, new: { status: 'sent' } }]);
  // A row that is gone cannot be written again.
  expect(keepMine(l, { change: 0, now: null })).toEqual(l);
});

it('DBS-06: builds the way back only if nothing is missing', () => {
  const columns = [col('id', 'number'), col('status', 'text'), col('twice', 'number', { computed: 'x' as never })];
  expect(inverse(setCell([], key, 'status', 'new', 'sent'), columns)).toEqual([{ kind: 'update', key, old: { status: 'sent' }, new: { status: 'new' } }]);
  expect(inverse([{ kind: 'delete', key, old: { id: '1', status: 'new' } }], columns)).toEqual([{ kind: 'insert', new: { id: '1', status: 'new' } }]);
  expect(inverse([{ kind: 'delete', key, old: { id: '1' } }], columns)).toBeNull();
  expect(inverse([{ kind: 'insert', new: {} }], columns)).toBeNull();
  // A changed key is found under its new value.
  expect(inverse(setCell([], key, 'id', '1', '9'), columns)![0]!.key).toEqual({ id: '9' });
});

it('DBS-06: rows without a unique key and views cannot be edited', () => {
  const t = { unique: ['id'], kind: 'table' } as Table;
  expect(canEdit(t)).toBe(true);
  expect(canEdit({ ...t, unique: [] })).toBe(false);
  expect(canEdit({ ...t, kind: 'view' })).toBe(false);
});

it('DBS-06: names what is certainly wrong while typing', () => {
  const n = col('total', 'number');
  expect(['12', '-1.5', '.5', '1e9', 'NaN'].map((v) => wrongValue(n, v))).toEqual([null, null, null, null, null]);
  expect(['12,5', 'x', ''].map((v) => wrongValue(n, v))).toEqual(['value.number', 'value.number', 'value.number']);
  expect(wrongValue(n, null)).toBe('value.needed');
  expect(wrongValue({ ...n, nullable: true }, null)).toBeNull();
  expect(wrongValue(col('j', 'json'), '{"a":')).toBe('value.json');
  expect(wrongValue(col('t', 'text', { length: 2 }), 'äöü')).toBe('value.long');
  expect(wrongValue(col('t', 'text', { length: 2 }), '😀😀')).toBeNull();
});

it('DBS-11: shows the structure as it will be', () => {
  const now = [col('id', 'number', { type: 'bigint' }), col('note', 'text', { type: 'text', nullable: true })];
  expect(after(now, [{ do: 'add-column', name: 'gift', column: { name: 'gift', type: 'boolean' } }, { do: 'rename-column', name: 'note', to: 'remark' }, { do: 'require', name: 'remark' }, { do: 'drop-column', name: 'id' }])).toEqual([
    { ...now[1], name: 'remark', nullable: false }, { name: 'gift', type: 'boolean' },
  ]);
});
