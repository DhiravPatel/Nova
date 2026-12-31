import type { Cell, Change, Column, Conflict, Edit, Table, Values } from './types.ts';
import { isBinary, isCut, sameCell, textOf } from './work.tsx';

/** What tells one row from every other, as text. */
export const idOf = (key: Values | undefined) => JSON.stringify(Object.entries(key ?? {}).sort(([a], [b]) => (a < b ? -1 : 1)).map(([k, v]) => [k, textOf(v), v === null]));
export const keyOf = (d: Pick<Table, 'unique'>, row: Values): Values => Object.fromEntries(d.unique.map((u) => [u, row[u] ?? null]));

/** Without a unique key it cannot be said which of two equal rows is meant. */
export const canEdit = (d: Table) => d.unique.length > 0 && d.kind !== 'view' && d.kind !== 'materialized';

/** A new value for one field. The value that was read stays in `old`, so that a conflict is noticed. */
export function setCell(list: Change[], key: Values, column: string, was: Cell, value: Cell): Change[] {
  const id = idOf(key);
  const at = list.findIndex((c) => c.kind === 'update' && idOf(c.key) === id);
  const c = at < 0 ? { kind: 'update' as const, key, old: {}, new: {} } : list[at]!;
  const old = { ...c.old, [column]: c.old?.[column] === undefined ? was : c.old[column]! };
  const next = { ...c.new, [column]: value };
  if (sameCell(old[column], value)) { delete old[column]; delete next[column]; }
  if (!Object.keys(next).length) return list.filter((_, i) => i !== at);
  const now: Change = { ...c, old, new: next };
  return at < 0 ? [...list, now] : list.map((x, i) => (i === at ? now : x));
}
/** Marks a row for deletion, or takes the mark away. What was typed into it is dropped. */
export function toggleDelete(list: Change[], key: Values, row: Values): Change[] {
  const id = idOf(key);
  if (list.some((c) => c.kind === 'delete' && idOf(c.key) === id)) return list.filter((c) => idOf(c.key) !== id || c.kind !== 'delete');
  return [...list.filter((c) => c.kind === 'insert' || idOf(c.key) !== id), { kind: 'delete', key, old: Object.fromEntries(Object.entries(row).filter(([, v]) => !isCut(v))) }];
}
export function setNew(list: Change[], at: number, column: string, value: Cell | undefined): Change[] {
  return list.map((c, i) => {
    if (i !== at) return c;
    const n = { ...c.new };
    if (value === undefined) delete n[column];
    else n[column] = value;
    return { ...c, new: n };
  });
}
/** My version once more, on top of what is there now. */
export function keepMine(list: Change[], c: Conflict): Change[] {
  return list.map((x, i) => {
    if (i !== c.change || !c.now) return x;
    return { ...x, old: Object.fromEntries(Object.keys(x.old ?? {}).map((k) => [k, c.now![k] ?? null])) };
  });
}

/** The way back for a few rows, or null if it cannot be built from what is known here. */
export function inverse(list: Change[], columns: Column[]): Change[] | null {
  const out: Change[] = [];
  for (const c of list) {
    if (c.kind === 'insert') return null;
    if (Object.values(c.old ?? {}).some((v) => isCut(v))) return null;
    if (c.kind === 'update') out.push({ kind: 'update', key: Object.fromEntries(Object.entries(c.key ?? {}).map(([k, v]) => [k, c.new?.[k] === undefined ? v : c.new[k]!])), old: c.new, new: c.old });
    else {
      if (columns.some((x) => !x.computed && c.old?.[x.name] === undefined)) return null;
      out.push({ kind: 'insert', new: Object.fromEntries(columns.filter((x) => !x.computed).map((x) => [x.name, c.old![x.name]!])) });
    }
  }
  return out.reverse();
}

/** A problem that is certain without asking the server; a key of the texts. */
export function wrongValue(col: Column, v: Cell | undefined): string | null {
  if (v === null || v === undefined) return v === null && !col.nullable ? 'value.needed' : null;
  if (isBinary(v)) return null;
  const s = textOf(v);
  if (col.class === 'number' && !/^\s*[+-]?(\d+([.]\d*)?|[.]\d+)([eE][+-]?\d+)?\s*$/.test(s) && !/^(nan|-?infinity)$/i.test(s)) return 'value.number';
  if (col.length && [...s].length > col.length) return 'value.long';
  if (col.class === 'json') try { JSON.parse(s); } catch { return 'value.json'; }
  return null;
}

/** The columns as they will be after a change of the structure, for the comparison beside each other. */
export function after(now: Partial<Column>[], edits: Edit[]): Partial<Column>[] {
  let l = now;
  const put = (name: string | undefined, p: Partial<Column>) => { l = l.map((c) => (c.name === name ? { ...c, ...p } : c)); };
  for (const e of edits) {
    switch (e.do) {
      case 'create-table': l = e.columns ?? []; break;
      case 'add-column': if (e.column) l = [...l, e.column]; break;
      case 'drop-column': l = l.filter((c) => c.name !== e.name); break;
      case 'rename-column': put(e.name, { name: e.to }); break;
      case 'change-type': put(e.name, { type: e.column?.type }); break;
      case 'set-default': put(e.name, { default: e.text, hasDefault: true }); break;
      case 'drop-default': put(e.name, { default: undefined, hasDefault: false }); break;
      case 'require': put(e.name, { nullable: false }); break;
      case 'allow-empty': put(e.name, { nullable: true }); break;
    }
  }
  return l;
}
