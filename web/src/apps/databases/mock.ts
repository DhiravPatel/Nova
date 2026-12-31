import { defineMock, fault, type MockStream } from '@/mock';
import type { Account, Active, BringDone, Cell, Compared, Change, Class, Column, Connection, ConnectIn, Copy, Edit, EditLook, Filter, Found, Format, Home, Kind, Left, Offer, Open, Overview, Relation, Restored, RestoreCopies, RowsCompared, Saved, Sort, Table, Values } from './types.ts';

const minute = 60_000;
const day = 24 * 60 * minute;
const at = (ms: number) => new Date(Date.now() + ms).toISOString();
const stored = (n: number) => new Date(Date.UTC(2026, 2, 1 + (n % 28), n % 24, (n * 7) % 60, 12)).toISOString().replace('T', ' ').replace('.000Z', '+00');

const connection = (p: Partial<Connection>): Connection => ({
  id: 'shop', name: 'shop', kind: 'postgresql', version: '17.4', number: 170004, via: 'network', host: '127.0.0.1', port: 5432, database: 'shop', user: 'nova_shop', tls: 'off', tunnel: null, project: 'shopapi1', projectName: 'shop-api',
  label: 'production', level: 'check', ask: 100, refuseDrop: true, refuseAll: true, account: 'admin', state: 'works', checkedAt: at(-minute), bytes: 2.4e9, load: { connections: 14, max: 100 }, lastBackup: at(-day / 3), by: 'Robin Example', support: 'supported', supportUntil: '2029-11-08T00:00:00Z', stage: false, copied: true, place: `docker:${p.id ?? 'shop'}`, ...p,
});
const column = (name: string, type: string, cls: Class, p: Partial<Column> = {}): Column => ({ name, type, class: cls, nullable: false, hasDefault: false, ...p });
const table = (name: string, columns: Column[], p: Partial<Table> = {}): Table => ({
  schema: 'public', name, kind: 'table', rows: 100, bytes: 8_000_000, indexBytes: 1_000_000, columns, from: [], to: [], checks: [], triggers: [], users: [], unique: columns.filter((c) => c.key).map((c) => c.name), mark: 'm1', canInsert: true, canUpdate: true, canDelete: true, personal: [],
  indexes: columns.some((c) => c.key) ? [{ name: `${name}_pkey`, columns: columns.filter((c) => c.key).map((c) => c.name), unique: true, primary: true, kind: 'btree', bytes: 400_000, uses: 9120 }] : [], ...p,
});
const id = column('id', 'bigint', 'number', { key: 1, counting: true, hasDefault: true });
const relation = (name: string, from: string, col: string, to: string, slow = false): Relation => ({ name, table: { schema: 'public', name: from }, columns: [col], target: { schema: 'public', name: to }, targetColumns: ['id'], onDelete: 'refuse', onUpdate: 'nothing', slow });
const toCustomer = relation('orders_customer_fkey', 'orders', 'customer', 'customers');
const toOrder = relation('items_order_fkey', 'items', 'order_id', 'orders', true);
const picture = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';

/** What this invented server looks like at the beginning. */
export interface Setup { empty?: boolean; connections?: Partial<Connection>[]; found?: Found[]; home?: Partial<Home>; look?: Partial<EditLook> }

export const databases = (setup: Setup = {}) => defineMock(({ handle, stream, emit, job, server }) => {
  const none = () => fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404 });
  let connections: Connection[] = setup.empty ? [] : (setup.connections ?? [
    {}, { id: 'test', name: 'shop-test', kind: 'mysql', version: '8.4.4', port: 3306, label: 'test', level: 'free', bytes: 84e6, lastBackup: undefined, load: null, support: 'supported', supportUntil: '2032-04-30T00:00:00Z' },
    { id: 'old', name: 'archive', kind: 'mysql', version: '8.0.41', port: 3307, label: 'own', level: 'read', bytes: 9e9, project: '', projectName: '', support: 'ended', stage: true, load: null },
    { id: 'far', name: 'reports', host: 'db.example.org', project: '', projectName: '', state: 'failing', bytes: -1, load: null, lastBackup: undefined, support: 'ending', supportUntil: '2026-11-12T00:00:00Z', failure: { code: 'DBS-PORT', message: 'Nothing answers at this address and port.', next: 'Check that the database runs and that the port is right.', status: 502 } },
  ]).map(connection);
  let found: Found[] = setup.empty ? [] : (setup.found ?? [
    { id: 'f1', kind: 'postgresql', version: '15.10', where: 'container', name: 'legacy-db', host: '127.0.0.1', running: true, port: 5433, addresses: ['0.0.0.0'], open: true, project: '', projectName: '', bytes: 120e6, container: 'c1', support: 'supported', access: [] },
    { id: 'f2', kind: 'mariadb', version: '11.4.5', where: 'service', name: 'mariadb', host: '127.0.0.1', running: true, port: 3306, addresses: ['127.0.0.1'], open: false, project: 'website1', projectName: 'website', bytes: 30e6, support: 'supported', access: [{ project: 'website1', projectName: 'website', env: 'production', name: 'DATABASE_URL', user: 'site', database: 'site', host: '127.0.0.1', port: 3306 }] },
    { id: 'f3', kind: 'valkey', version: '8.0', where: 'container', name: 'cache', host: '127.0.0.1', running: true, port: 6379, addresses: ['127.0.0.1'], open: false, project: 'shopapi1', projectName: 'shop-api', bytes: -1, container: 'c2', installed: 'i9', support: 'supported', access: [] },
    { id: 'f4', kind: 'sqlite', version: '3', where: 'file', name: 'data.db', host: '', running: true, port: 0, addresses: [], open: false, project: 'website1', projectName: 'website', bytes: 480_000, path: '/srv/website/data.db', support: 'supported', access: [] },
    { id: 'f5', kind: 'sqlite', version: '3', where: 'file', name: 'data-2026.db', host: '', running: true, port: 0, addresses: [], open: false, project: 'website1', projectName: 'website', bytes: 470_000, path: '/srv/website/data-2026.db', backupCopy: true, support: 'supported', access: [] },
  ]);
  let left: Left[] = setup.empty ? [] : [{ installed: 'i0', name: 'trial', kind: 'postgresql', at: at(-20 * day) }];
  const forgotten = new Map<string, Connection>();
  const find = (x: string) => connections.find((c) => c.id === x) ?? (x === 'file' ? fileOf('/srv/website/data.db', true) : (() => { throw none(); })());
  const set = (x: string, p: Partial<Connection>) => { connections = connections.map((c) => (c.id === x ? { ...c, ...p } : c)); emit('database.changed', { kind: 'database', id: x }); };
  const done = (kind: string, title: string, object: string, result: unknown) => job({ id: `${kind}${Date.now()}${Math.random()}`, kind, title, feature: 'DBS-01', object: { kind: 'database', id: object, name: object }, state: 'succeeded', endedAt: at(0), result });

  // ---- Tables and rows ----
  let tables: Table[] = [
    table('orders', [id, column('customer', 'bigint', 'number'), column('total', 'numeric(10,2)', 'number'), column('status', 'text', 'text', { hasDefault: true, default: "'new'" }), column('paid', 'boolean', 'bool', { hasDefault: true, default: 'false' }), column('note', 'varchar(200)', 'text', { nullable: true, length: 200 }), column('placed', 'timestamptz', 'time', { hasDefault: true, default: 'now()' }), column('details', 'jsonb', 'json', { nullable: true }), column('receipt', 'bytea', 'binary', { nullable: true })], { rows: 12_400, bytes: 96e6, indexBytes: 8e6, from: [toCustomer], to: [toOrder], users: [{ schema: 'public', name: 'paid_orders' }], comment: 'One row for each order.' }),
    table('customers', [id, column('name', 'text', 'text'), column('email', 'text', 'text'), column('since', 'date', 'date')], { rows: 3100, to: [toCustomer], personal: ['email'] }),
    table('items', [id, column('order_id', 'bigint', 'number'), column('product', 'text', 'text')], { rows: 40_000, from: [toOrder] }),
    table('events', [column('at', 'timestamptz', 'time'), column('what', 'text', 'text')], { rows: 900_000, bytes: 1.9e9 }),
    table('drafts', [id, column('title', 'text', 'text')], { rows: 0, bytes: 16_384, indexBytes: 8192 }),
    table('paid_orders', [column('id', 'bigint', 'number'), column('total', 'numeric', 'number')], { kind: 'view', rows: -1, bytes: -1, indexBytes: -1, indexes: [], text: 'select id, total from orders where paid', canInsert: false, canUpdate: false, canDelete: false }),
  ];
  const content: Record<string, Values[]> = {
    orders: Array.from({ length: 240 }, (_, i) => ({ id: String(i + 1), customer: String((i % 7) + 1), total: `${(i * 13) % 400}.50`, status: ['new', 'sent', 'done'][i % 3]!, paid: i % 2 ? 'true' : 'false', note: i % 5 === 0 ? null : i % 5 === 1 ? '' : `Note ${i + 1}`, placed: stored(i), details: i % 4 ? null : { text: `{"gift": true, "lines": [${i}, `, size: 5200 }, receipt: i % 9 ? null : { text: picture, binary: true, size: 70 } })),
    customers: Array.from({ length: 40 }, (_, i) => ({ id: String(i + 1), name: `Customer ${i + 1}`, email: `person${i + 1}@example.org`, since: '2025-05-04' })),
    items: Array.from({ length: 90 }, (_, i) => ({ id: String(i + 1), order_id: String((i % 30) + 1), product: `Product ${i % 11}` })),
    events: Array.from({ length: 150 }, (_, i) => ({ at: stored(i), what: i % 2 ? 'opened' : 'closed' })),
    drafts: [], paid_orders: [{ id: '2', total: '13.50' }],
  };
  const tableOf = (name: string): Table => { const t = tables.find((x) => x.name === name); if (!t) throw none(); return t; };
  const textOf = (c: Cell | undefined) => (c === null || c === undefined ? '' : typeof c === 'string' ? c : c.text);
  const compare = (a: Cell | undefined, b: Cell | undefined, cls?: Class) => (cls === 'number' ? Number(textOf(a)) - Number(textOf(b)) : textOf(a) < textOf(b) ? -1 : textOf(a) > textOf(b) ? 1 : 0);
  const matches = (t: Table, r: Values, f: Filter) => {
    const v = r[f.column] ?? null;
    if (f.op === 'empty' || f.op === 'not-empty') return (v === null) === (f.op === 'empty');
    if (v === null) return false;
    const n = compare(v, f.value, t.columns.find((c) => c.name === f.column)?.class);
    const [s, w] = [textOf(v).toLowerCase(), textOf(f.value).toLowerCase()];
    return { is: n === 0, 'is-not': n !== 0, less: n < 0, 'at-most': n <= 0, more: n > 0, 'at-least': n >= 0, contains: s.includes(w), begins: s.startsWith(w), ends: s.endsWith(w), 'one-of': !!f.values?.some((x) => textOf(x) === textOf(v)) }[f.op];
  };
  const pick = (t: Table, filters: Filter[] = [], sort: Sort[] = []) => {
    const l = (content[t.name] ?? []).filter((r) => filters.every((f) => matches(t, r, f)));
    for (const s of [...sort].reverse()) l.sort((a, b) => (s.down ? -1 : 1) * compare(a[s.column], b[s.column], t.columns.find((c) => c.name === s.column)?.class));
    return l;
  };
  const same = (a: Values, b: Values | undefined) => Object.entries(b ?? {}).every(([k, v]) => textOf(a[k]) === textOf(v) && (a[k] === null) === (v === null));
  let uncovered = 0;

  handle('databases.overview', (): Overview => ({ connections, found: found, partial: [], left, engine: 'docker', projects: [{ id: 'shopapi1', name: 'shop-api' }, { id: 'website1', name: 'website' }], limits: { connections: 5, ask: 100, rows: 1000, timeoutMs: 30_000, hide: 'production', exportRows: 100_000 } }));
  handle('databases.find', () => ({ found, partial: setup.empty ? ['containers'] : [] }));
  handle('databases.take', ({ text }: { text: string }) => {
    const m = /^(postgres(?:ql)?|mysql|mariadb):\/\/([^:@]+)(:[^@]*)?@([^:/]+)(?::(\d+))?\/(\w+)/.exec(text);
    if (!m) throw fault('INVALID', 'NOVA cannot read this line.', { status: 422, next: 'It should begin with postgresql:// or mysql://.' });
    return { kind: m[1]!.startsWith('post') ? 'postgresql' : m[1], host: m[4], port: Number(m[5] ?? (m[1]!.startsWith('post') ? 5432 : 3306)), database: m[6], user: m[2], tls: 'verify', hasPassword: !!m[3], options: [] };
  });
  const names = ['via', 'name', 'port', 'encryption', 'account', 'database'] as const;
  const steps = (failed?: (typeof names)[number], tunnel = false) => { let over = false; return names.filter((n) => n !== 'via' || tunnel).map((name) => { const state = over ? 'skipped' : name === failed ? 'failed' : 'ok'; if (name === failed) over = true; return { name, state, tookMs: 3 }; }); };
  handle('databases.test', (i: ConnectIn) => {
    const base = { account: 'unknown', advice: [] as string[] };
    if (i.tunnel && !i.tunnel.hostKey) return { ...base, steps: steps('via', true), hostKey: 'ssh-ed25519 AAAAexample', fingerprint: 'SHA256:exampleHostKey', failure: { code: 'DBS-HOST-KEY', message: 'The machine in between is not known yet.' } };
    if (i.password === 'wrong') return { ...base, steps: steps('account', !!i.tunnel), failure: { code: 'DBS-02-E1', message: 'The database did not accept the password.', next: 'Check the account and the password.', data: { field: 'password' } } };
    if (i.host === 'nowhere.example.org') return { ...base, steps: steps('name'), failure: { code: 'DBS-NAME', message: 'The name “nowhere.example.org” is not known.', next: 'Check the address.' } };
    if (i.host === 'self.example.org' && !i.ca) return { ...base, steps: steps('encryption'), certificate: '-----BEGIN CERTIFICATE-----\nexample\n-----END CERTIFICATE-----', fingerprint: 'AB:CD:EF:01', failure: { code: 'DBS-02-E3', message: 'The certificate of the database could not be checked.' } };
    return { steps: steps(undefined, !!i.tunnel), hello: { kind: i.kind, version: '17.4' }, account: i.user.includes('read') ? 'read' : 'admin', advice: i.user.includes('read') ? [] : ['admin', ...(i.label === 'production' ? ['read-only'] : [])] };
  });
  handle('databases.connect', (i: ConnectIn) => {
    const x = connection({ ...(i.connection ? find(i.connection) : { id: `n${connections.length}`, bytes: 1e6, lastBackup: undefined, load: null }), name: i.name, kind: i.kind, host: i.host, port: i.port, database: i.database, user: i.user, tls: i.tls, label: i.label, project: i.project ?? '', projectName: i.project ? 'shop-api' : '' });
    connections = [...connections.filter((c) => c.id !== x.id), x];
    emit('database.connected', { kind: 'database', id: x.id, name: x.name });
    return { connection: x };
  });
  handle('databases.admit', (i: { found: string; name: string; label: Connection['label'] }, c) => { c.confirm('Critical', i.name); c.fresh(); const f = found.find((x) => x.id === i.found)!; const x = connection({ id: 'admitted', name: i.name, kind: f.kind, version: f.version, port: f.port, label: i.label }); connections = [...connections, x]; f.connection = x.id; return { connection: x }; });
  handle('databases.forget', (i: { connection: string }) => { forgotten.set(i.connection, find(i.connection)); connections = connections.filter((c) => c.id !== i.connection); return {}; });
  handle('databases.forget.back', (i: { connection: string }) => { connections = [...connections, forgotten.get(i.connection)!]; return {}; });
  handle('databases.safety', (i: Partial<Connection> & { connection: string; name: string }, c) => { c.confirm('Critical', i.name); c.fresh(); const { connection: x, name: _, ...p } = i; set(x, p); return {}; });

  handle('databases.structure', (i: { search?: string; kind?: string; sort?: string; after?: number; limit?: number; system?: boolean }) => {
    const l = tables.filter((t) => (!i.search || t.name.includes(i.search)) && (!i.kind || t.kind === i.kind)).sort((a, b) => (i.sort === 'size' ? b.bytes - a.bytes : a.name < b.name ? -1 : 1));
    const from = i.after ?? 0;
    const part = l.slice(from, from + Math.min(i.limit ?? 200, 200));
    return { objects: part.map(({ schema, name, kind, rows, bytes, indexBytes, comment }) => ({ schema, name, kind, rows, bytes, indexBytes, comment })), schemas: ['public'], total: l.length, more: from + part.length < l.length, hidden: 3, readAt: at(-minute), changed: false };
  });
  handle('databases.table', (i: { name: string }) => tableOf(i.name));
  handle('databases.words', () => ({ schemas: ['public'], tables: tables.map((t) => ({ schema: t.schema, name: t.name, columns: t.columns.map((c) => c.name) })) }));
  handle('databases.rows', (i: { name: string; mark?: string; filters?: Filter[]; sort?: Sort[]; rows: number; after?: Cell[]; back?: boolean; offset?: number; uncover?: boolean }) => {
    const t = tableOf(i.name);
    if (i.mark && i.mark !== t.mark) throw fault('DBS-05-E2', 'This table has a new structure.', { data: { mark: t.mark } });
    if (i.uncover && uncovered < Date.now()) throw fault('DBS-COVERED', 'These columns are covered again.', { status: 403 });
    const l = pick(t, i.filters, i.sort);
    const place = (r: Values) => [...(i.sort ?? []).map((s) => r[s.column] ?? null), ...t.unique.map((u) => r[u] ?? null)];
    const key = i.after && JSON.stringify(i.after.slice(-t.unique.length));
    const known = key ? l.findIndex((r) => JSON.stringify(t.unique.map((u) => r[u] ?? null)) === key) : -1;
    const from = i.offset ?? (known < 0 ? 0 : i.back ? Math.max(0, known - i.rows) : known + 1);
    const part = l.slice(from, i.back && known >= 0 ? known : from + i.rows);
    const covered = i.uncover ? [] : t.personal;
    return {
      columns: t.columns.map(({ name, type, class: cls }) => ({ name, type, class: cls })), rows: part.map((r) => t.columns.map((c) => (covered.includes(c.name) ? 'person…' : (r[c.name] ?? null)))),
      ...(t.unique.length && part.length && from + part.length < l.length && { next: place(part.at(-1)!) }), ...(t.unique.length && part.length && from > 0 && { prev: place(part[0]!) }), covered, estimate: i.filters?.length ? -1 : t.rows, noIndex: i.sort?.some((s) => !t.indexes.some((x) => x.columns[0] === s.column)) ?? false, mark: t.mark, tookMs: 4,
    };
  });
  handle('databases.uncover', () => { uncovered = Date.now() + 10 * minute; return {}; });
  handle('databases.count', (i: { name: string; filters: Filter[] }) => ({ count: i.filters.length ? pick(tableOf(i.name), i.filters).length : tableOf(i.name).rows + 7 }));
  handle('databases.value', (i: { name: string; key: Values; column: string }) => {
    const v = content[i.name]!.find((r) => same(r, i.key))?.[i.column] ?? null;
    return { value: v && typeof v === 'object' && !v.binary ? '{"gift": true, "lines": [1, 2, 3], "to": {"city": "Example"}}' : v, type: '', class: 'json' };
  });

  const drafts = new Map<string, { changes: Change[]; at: string }>();
  let copies: (Copy & { back(): number })[] = [];
  const keepCopy = (name: string, why: string, rows: number) => {
    const old = structuredClone(content[name] ?? []);
    const c = { id: `copy${copies.length + 1}`, schema: 'public', name, at: at(0), by: 'Robin Example', rows, until: at(7 * day), why, undone: false, back: () => { content[name] = old; return rows; } };
    copies = [c, ...copies];
    return c.id;
  };
  handle('databases.draft', (i: { name: string }) => drafts.get(i.name) ?? { changes: [] });
  handle('databases.draft.set', (i: { name: string; changes: Change[] }) => { if (i.changes.length) drafts.set(i.name, { changes: i.changes, at: at(0) }); else drafts.delete(i.name); return {}; });
  const quote = (c: Cell | undefined) => (c === null || c === undefined ? 'NULL' : `'${textOf(c)}'`);
  handle('databases.changes.look', (i: { connection: string; name: string; changes: Change[] }) => ({
    statements: i.changes.map((c) => ({ shown: c.kind === 'insert' ? `INSERT INTO ${i.name} (${Object.keys(c.new ?? {}).join(', ')}) VALUES (${Object.values(c.new ?? {}).map(quote).join(', ')});` : `${c.kind === 'delete' ? `DELETE FROM ${i.name}` : `UPDATE ${i.name} SET ${Object.entries(c.new ?? {}).map(([k, v]) => `${k} = ${quote(v)}`).join(', ')}`} WHERE ${Object.entries(c.key ?? {}).map(([k, v]) => `${k} = ${quote(v)}`).join(' AND ')};` })),
    problems: i.changes.flatMap((c, row) => (c.kind === 'insert' ? tableOf(i.name).columns.filter((x) => !x.nullable && !x.hasDefault && (c.new?.[x.name] ?? null) === null).map((x) => ({ row, column: x.name, code: 'empty', message: 'needs a value.' })) : [])),
    copy: find(i.connection).label === 'production', production: find(i.connection).label === 'production',
  }));
  handle('databases.changes.write', (i: { name: string; changes: Change[]; copy?: boolean }) => {
    const l = content[i.name]!;
    const conflicts = i.changes.flatMap((c, change) => { if (c.kind === 'insert') return []; const r = l.find((x) => same(x, c.key)); return r && same(r, c.old) ? [] : [{ change, now: r ?? null }]; });
    if (conflicts.length) throw fault('DBS-06-E1', 'Somebody else has changed this row in the meantime.', { data: { conflicts } });
    const taken = i.changes.findIndex((c) => c.new?.['status'] === 'forbidden');
    if (taken >= 0) throw fault('DBS-06-E2', 'The rule “orders_status_check” does not allow this value.', { data: { change: taken, column: 'status' } });
    const copy = i.copy ? keepCopy(i.name, 'grid', i.changes.length) : undefined;
    content[i.name] = i.changes.reduce((rows, c) => (c.kind === 'insert' ? [...rows, { ...Object.fromEntries(tableOf(i.name).columns.map((x) => [x.name, null])), id: String(rows.length + 1001), ...c.new }] : c.kind === 'delete' ? rows.filter((r) => !same(r, c.key)) : rows.map((r) => (same(r, c.key) ? { ...r, ...c.new } : r))), l);
    drafts.delete(i.name);
    return { changed: i.changes.length, copy, rows: [] };
  });
  handle('databases.copies', () => ({ copies: copies.map(({ back: _, ...c }) => c) }));
  const back = (i: { copy: string }) => { const c = copies.find((x) => x.id === i.copy); if (!c) throw none(); if (c.undone) throw fault('DBS-UNDONE', 'These rows were brought back already.'); c.undone = true; const changed = c.back(); emit('database.rows-changed'); return { changed }; };
  handle('databases.copies.back', back);
  handle('databases.import.back', back);

  // ---- Queries ----
  const windows = new Map<string, Open & { apply(): string | undefined }>();
  const pass = new Map<string, string>();
  let entries = 3;
  const history = [{ id: 3, at: at(-5 * minute), connection: 'shop', text: 'select * from orders where id = ?', verb: 'select', rows: 1, tookMs: 3, state: 'done' }, { id: 2, at: at(-50 * minute), connection: 'shop', text: 'update orders set paid = ?', verb: 'update', rows: 0, tookMs: 2, state: 'failed', failure: 'DBS-08-E1' }];
  const cut = (text: string) => { const l: { text: string; start: number; end: number; line: number }[] = []; for (const m of text.matchAll(/[^;]+/g)) { const lead = m[0].length - m[0].trimStart().length; if (m[0].trim()) l.push({ text: m[0].trim(), start: m.index + lead, end: m.index + lead + m[0].trim().length, line: text.slice(0, m.index + lead).split('\n').length }); } return l; };
  const verbOf = (s: string) => /^\w+/.exec(s)?.[0].toLowerCase() ?? '';
  const target = (s: string) => /\b(?:from|update|into|table)\s+(?:public\.)?(\w+)/i.exec(s)?.[1] ?? '';
  handle('databases.inputs', ({ text }: { text: string }) => ({
    inputs: [...new Set([...text.matchAll(/(?<![:\w]):([a-z_]\w*)/gi)].map((m) => m[1]!))],
    statements: cut(text).map((s) => ({ line: s.line, start: s.start, end: s.end, verb: verbOf(s.text), reads: verbOf(s.text) === 'select', targets: [target(s.text)].filter(Boolean), noCondition: !/\bwhere\b/i.test(s.text), reversible: verbOf(s.text) !== 'vacuum' })),
  }));
  const query = (i: { connection: string; window: string; text: string; values?: Values; rows?: number; pass?: string }, s: MockStream) => {
    const timers: ReturnType<typeof setTimeout>[] = [];
    const parts = cut(i.text);
    const fail = (code: string, message: string, line: number, position: number, more: object = {}) => { s.send({ failed: { fault: { code, message, status: 422, ...more }, line, position } }); s.end(); };
    const go = (n: number) => {
      const q = parts[n];
      if (!q) return s.end();
      const verb = verbOf(q.text);
      const name = target(q.text);
      history.unshift({ id: ++entries, at: at(0), connection: i.connection, text: q.text, verb, rows: 0, tookMs: 5, state: 'done' });
      s.send({ statement: { index: n, count: parts.length, line: q.line, start: q.start, end: q.end, verb, reads: verb === 'select', limited: false } });
      const typo = i.text.indexOf('emial', q.start);
      if (typo >= 0 && typo < q.end) return fail('DBS-07-E1', 'There is no column “emial”.', q.line, typo, { data: { near: 'email' } });
      if (/sleep/i.test(q.text)) return undefined; // runs until somebody stops it
      if (verb === 'select') {
        const t = tables.find((x) => x.name === name);
        if (/count\(/i.test(q.text)) {
          s.send({ columns: [{ name: 'count', type: 'bigint', class: 'number' }] }); s.send({ rows: [[String(t?.rows ?? 1)]] }); s.send({ done: { rows: 1, affected: 0, cut: false, tookMs: 2 } });
          return go(n + 1);
        }
        if (!t) return fail('DBS-07-E1', `There is no table “${name}”.`, q.line, Math.max(q.start, i.text.indexOf(name, q.start)));
        const wanted = Object.entries(i.values ?? {}).length ? pick(t).filter((r) => Object.values(i.values!).some((v) => Object.values(r).some((x) => textOf(x) === textOf(v)))) : pick(t);
        const l = wanted.slice(0, i.rows ?? 1000).map((r) => t.columns.map((c) => r[c.name] ?? null));
        s.send({ columns: t.columns.map(({ name: x, type, class: cls }) => ({ name: x, type, class: cls })) });
        const portion = (from: number) => {
          if (from < l.length) { s.send({ rows: l.slice(from, from + 100) }); timers.push(setTimeout(() => portion(from + 100), server.delayMs)); return; }
          s.send({ done: { rows: l.length, affected: 0, cut: wanted.length > l.length, tookMs: 12 } });
          go(n + 1);
        };
        return portion(0);
      }
      const bare = !/\bwhere\b/i.test(q.text);
      const t = tables.find((x) => x.name === name);
      if (bare && ['update', 'delete'].includes(verb) && pass.get(i.pass ?? '') !== i.text) return fail('DBS-08-E1', `Without a condition this would change all ${t?.rows ?? 0} rows.`, q.line, q.start, { data: { allow: true, name, rule: 'all' }, next: 'Add a condition, or say that you mean all of it.' });
      const one = /where\s+(\w+)\s*=\s*'?(\w+)'?/i.exec(q.text);
      const hits = (content[name] ?? []).filter((r) => bare || (one && textOf(r[one[1]!]) === one[2]));
      const change = /set\s+(\w+)\s*=\s*'?(\w+)'?/i.exec(q.text);
      const apply = () => { const copy = keepCopy(name, verb, hits.length); content[name] = verb === 'delete' ? content[name]!.filter((r) => !hits.includes(r)) : content[name]!.map((r) => (hits.includes(r) && change ? { ...r, [change[1]!]: change[2]! } : r)); emit('database.rows-changed'); return copy; };
      if (find(i.connection).level === 'free') { s.send({ done: { rows: 0, affected: hits.length, cut: false, tookMs: 3, copy: apply() } }); return go(n + 1); }
      const open = { affected: hits.length, expected: one?.[2] === 'sent' ? hits.length - 1 : hits.length, differs: one?.[2] === 'sent', until: at(2 * minute), verb, targets: [name], blocks: 0, copied: true };
      s.send({ expect: { rows: open.expected } });
      windows.set(i.window, { ...open, apply });
      s.send({ open });
      return s.end();
    };
    go(0);
    return () => timers.forEach(clearTimeout);
  };
  stream('databases.query', query);
  handle('databases.step', (i: { window: string; keep: boolean }) => { const w = windows.get(i.window); if (!w || new Date(w.until).getTime() < Date.now()) throw fault('DBS-EXPIRED', 'The open change was taken back, because nobody decided within two minutes.'); windows.delete(i.window); return i.keep ? { kept: true, copy: w.apply() } : { kept: false }; });
  handle('databases.window', (i: { window: string }) => { const w = windows.get(i.window); if (!w) return {}; const { apply: _, ...open } = w; return { open }; });
  handle('databases.window.close', (i: { window: string }) => { windows.delete(i.window); return {}; });
  handle('databases.allow', (i: { text: string; name: string }, c) => { c.confirm('Destroy', i.name); c.fresh(); pass.set('pass1', i.text); return { pass: 'pass1' }; });
  handle('databases.history', (i: { search?: string; before?: number }) => ({ entries: history.filter((h) => (!i.search || h.text.includes(i.search)) && (!i.before || h.id < i.before)), more: false }));
  handle('databases.history.clear', () => { history.length = 0; return {}; });

  let saved: Saved[] = [
    { id: 'q1', name: 'Orders of a customer', description: 'All orders with this number.', connection: 'shop', project: 'shopapi1', text: 'select * from orders where customer = :customer', inputs: [{ name: 'customer', title: 'Customer number', kind: 'number', options: [], example: '3' }], visible: 'project', runsAs: 'author', show: 'table', keepMin: 0, by: 'Robin Example', mine: true, version: 2, changedAt: at(-day) },
    { id: 'q2', name: 'Orders by state', description: '', connection: 'shop', project: 'shopapi1', text: 'select status, count(*) from orders group by status', inputs: [], visible: 'everyone', runsAs: 'viewer', show: 'chart', chart: { kind: 'bar', x: 'status', y: ['orders'] }, keepMin: 10, by: 'Kim Example', mine: false, version: 1, changedAt: at(-3 * day), broken: 'There is no column “state”.' },
  ];
  const gone = new Map<string, Saved>();
  handle('databases.saved', () => ({ queries: saved }));
  handle('databases.saved.set', (i: Partial<Saved> & { query?: string }) => { const old = saved.find((q) => q.id === i.query); const { query: _, ...p } = i; const q = { ...(old ?? { id: `q${saved.length + 1}`, by: 'Robin Example', mine: true, version: 0 }), ...p, version: (old?.version ?? 0) + 1, changedAt: at(0) } as Saved; saved = [...saved.filter((x) => x.id !== q.id), q]; return { query: q }; });
  handle('databases.saved.remove', (i: { query: string }) => { gone.set(i.query, saved.find((q) => q.id === i.query)!); saved = saved.filter((q) => q.id !== i.query); return {}; });
  handle('databases.saved.remove.back', (i: { query: string }) => { saved = [...saved, gone.get(i.query)!]; return {}; });
  handle('databases.saved.versions', () => ({ versions: [{ version: 2, at: at(-day), by: 'Robin Example', name: '', text: 'select * from orders where customer = :customer' }, { version: 1, at: at(-2 * day), by: 'Robin Example', name: '', text: 'select id from orders' }] }));
  handle('databases.saved.versions.back', (i: { query: string }) => ({ query: saved.find((q) => q.id === i.query) }));
  stream('databases.saved.run', (i: { query: string; values: Values; window: string }, s) => {
    const q = saved.find((x) => x.id === i.query)!;
    if (q.show !== 'chart') return query({ connection: q.connection, window: i.window, text: q.text!, values: i.values }, s);
    s.send({ statement: { index: 0, count: 1, line: 1, start: 0, end: 10, verb: 'select', reads: true, limited: false } });
    s.send({ columns: [{ name: 'status', type: 'text', class: 'text' }, { name: 'orders', type: 'bigint', class: 'number' }] });
    s.send({ rows: [['new', '4120'], ['sent', '980'], ['done', '7300']] });
    s.send({ done: { rows: 3, affected: 0, cut: false, tookMs: 9 } });
    s.end();
    return undefined;
  });

  // ---- Structure ----
  const shown = (name: string, e: Edit) => ({ 'add-column': `ALTER TABLE ${name} ADD COLUMN ${e.name} ${e.column?.type ?? ''}`, 'drop-column': `ALTER TABLE ${name} DROP COLUMN ${e.name}`, 'add-index': `CREATE INDEX CONCURRENTLY ON ${name} (${(e.on ?? []).join(', ')})`, require: `ALTER TABLE ${name} ALTER COLUMN ${e.name} SET NOT NULL`, 'create-table': `CREATE TABLE ${name} (…)` })[e.do] ?? `-- ${e.do} ${name}`;
  handle('databases.edit.look', (i: { name: string; edits: Edit[] }): EditLook => {
    const removes = i.edits.some((e) => e.do.startsWith('drop-') && e.do !== 'drop-index');
    return {
      steps: i.edits.map((e) => ({ shown: `${shown(i.name, e)};`, outside: e.do === 'add-index', blocks: e.do === 'add-index' ? 'nothing' : 'everything', rewrites: e.do === 'change-type', reads: true, bytes: 96e6, removes, undo: e.do === 'add-column' ? 'drop' : undefined })),
      misfits: i.edits.flatMap((e, edit) => (e.do === 'require' && e.fill === undefined ? [{ edit, rows: 214, message: '214 rows have no value, but the column requires one.' }] : [])),
      seconds: 1, blockedSec: 0, blocks: i.edits.every((e) => e.do === 'add-index') ? 'nothing' : 'everything', users: removes ? [{ schema: 'public', name: 'paid_orders' }] : [], final: false, removes, files: { tool: 'Prisma', folder: 'prisma/migrations', writes: true }, ...setup.look,
    };
  });
  handle('databases.edit', (i: { connection: string; name: string; edits: Edit[] }, c) => {
    c.confirm('Critical', i.name); c.fresh();
    for (const e of i.edits) {
      if (e.do === 'create-table') tables = [...tables, table(i.name, (e.columns ?? []).map((x) => column(x.name!, x.type!, 'text', x)), { rows: 0 })];
      else if (e.do === 'drop-table') tables = tables.filter((t) => t.name !== i.name);
      else tables = tables.map((t) => (t.name !== i.name ? t : { ...t, mark: `${t.mark}+`, columns: e.do === 'add-column' ? [...t.columns, column(e.name!, e.column!.type!, 'text', { nullable: true })] : e.do === 'drop-column' ? t.columns.filter((x) => x.name !== e.name) : t.columns, indexes: e.do === 'add-index' ? [...t.indexes, { name: e.name || `${i.name}_${e.on!.join('_')}_idx`, columns: e.on!, unique: !!e.unique, primary: false, kind: 'btree', bytes: 1e6, uses: 0 }] : e.do === 'drop-index' ? t.indexes.filter((x) => x.name !== e.name) : t.indexes }));
    }
    emit('database.structure-changed', { kind: 'table', id: i.connection, name: i.name });
    return done('databases.edit', 'Change', i.connection, {});
  });
  handle('databases.edit.file', () => ({ path: 'prisma/migrations/20260301_change/migration.sql' }));

  // ---- Health and activity ----
  const hours = (n: number) => Array.from({ length: 48 }, (_, i) => ({ at: at(-(n * 3_600_000 * (48 - i)) / 48), connections: 10 + (i % 6), hit: 0.97, bytes: 2.3e9 + i * 1e6, perSecond: 40 + ((i * 7) % 20), waiting: i === 40 ? 4 : 0, dead: 0.1 + i / 400 }));
  handle('databases.health', (i: { connection: string; hours: number }) => {
    const calm = i.connection !== 'shop';
    return {
      state: calm ? 'healthy' : 'watch', small: calm, slowKnown: !calm, growsPerDay: calm ? 0 : 12e6, series: calm ? [] : hours(i.hours), slow: calm ? [] : [{ text: 'select * from events where what = $1', calls: 4100, totalMs: 820_000, meanMs: 200, rows: 90_000 }],
      says: calm ? [] : [{ sign: 'connections', level: 'watch', value: 84, usual: 12, limit: 100 }, { sign: 'dead-rows', level: 'watch', value: 0.34, table: { schema: 'public', name: 'events' } }],
      now: { connections: calm ? 3 : 84, connectionsMax: 100, active: 2, waiting: calm ? 0 : 2, openIdle: 0, oldestOpenSec: 0, longestSec: 2, hit: 0.97, commits: 1, rollbacks: 0, deadlocks: 0, bytes: 2.4e9, dead: calm ? 0 : 0.34, deadTable: calm ? undefined : { schema: 'public', name: 'events' }, counters: calm ? [] : [{ what: 'column', name: 'events.id', used: 0.71 }], followers: [], follows: false, delaySec: -1, slowKnown: !calm },
    };
  });
  const active = (p: Partial<Active>): Active => ({ id: 1, user: 'shop_app', database: 'shop', state: 'running', sinceMs: 1200, openMs: 1200, blockedBy: [], ...p });
  let list: Active[] = [
    active({ id: 101, state: 'open', text: 'update orders set status = ?', sinceMs: 95_000, openMs: 95_000, project: 'shopapi1', projectName: 'shop-api', programName: 'shop-api worker' }),
    active({ id: 102, text: 'update orders set paid = ?', sinceMs: 60_000, blockedBy: [101], waitsFor: 'a row in orders', programName: 'shop-api web' }),
    active({ id: 103, text: 'delete from orders where id = ?', sinceMs: 30_000, blockedBy: [102], waitsFor: 'a row in orders', program: 'psql', user: 'kim' }),
    active({ id: 104, text: 'COPY orders TO STDOUT', backup: true, program: 'pg_dump', user: 'backup' }),
    active({ id: 105, state: 'idle', user: 'nova_shop', nova: true }), active({ id: 106, state: 'idle', programName: 'shop-api web' }),
  ];
  handle('databases.activity', () => { const waiting = list.filter((x) => x.blockedBy.length).map((x) => x.id); return { list, chains: waiting.length ? [{ head: 101, waiting }] : [] }; });
  handle('databases.end', (i: { id: number; user: string; how: string }, c) => {
    const x = list.find((y) => y.id === i.id);
    if (!x || x.user !== i.user) throw fault('DBS-GONE', 'This connection has ended already.', { status: 404 });
    c.confirm('Disrupt', `#${i.id}`);
    if (i.how === 'query' && i.id === 103) { list = list.map((y) => (y.id === 103 ? { ...y, state: 'undoing', blockedBy: [] } : y)); return { ended: false, undoing: true, waiting: 1 }; }
    list = i.how === 'query' ? list.map((y) => (y.id === i.id ? { ...y, state: 'idle', blockedBy: [] } : y)) : list.filter((y) => y.id !== i.id).map((y) => ({ ...y, blockedBy: y.blockedBy.filter((b) => b !== i.id) }));
    return { ended: true, undoing: false, waiting: 0 };
  });

  // ---- Accounts and the own computer ----
  const account = (p: Partial<Account>): Account => ({ name: '', kind: 'app', canLogin: true, password: 'set', owns: 0, databases: ['shop'], members: [], sessions: 0, limit: -1, system: false, me: false, weak: [], rights: ['CONNECT ON DATABASE shop'], ...p });
  let accounts: Account[] = [account({ name: 'nova_shop', kind: 'admin', me: true, sessions: 2 }), account({ name: 'shop_app', sessions: 12 }), account({ name: 'old_owner', kind: 'own', owns: 12 }), account({ name: 'guest', kind: 'admin', password: 'none', weak: ['no-password', 'too-many-rights'] }), account({ name: 'pg_monitor', kind: 'group', canLogin: false, system: true })];
  const change = (name: string, p: Partial<Account>) => { accounts = accounts.map((a) => (a.name === name ? { ...a, ...p } : a)); };
  handle('databases.accounts', (i: { connection: string }) => ({ accounts, admin: find(i.connection).account === 'admin' }));
  handle('databases.account.make', (i: { name: string; grant: { kind: Account['kind'] }; until?: string; keepFor?: { variable: string } }, c) => {
    c.confirm('Critical', i.name); c.fresh();
    if (accounts.some((a) => a.name === i.name)) throw fault('INVALID', 'There is already an account with this name.', { status: 422, data: { field: 'name' } });
    accounts = [...accounts, account({ name: i.name, kind: i.grant.kind, until: i.until })];
    return i.keepFor ? { variable: i.keepFor.variable, notes: [] } : { password: 'example-password-28-letters', notes: ['later-tables:old_owner'] };
  });
  handle('databases.account.grant', (i: { name: string; grant: { kind: Account['kind'] } }, c) => { c.confirm('Critical', i.name); c.fresh(); change(i.name, { kind: i.grant.kind, weak: [] }); return { notes: [] }; });
  handle('databases.account.password', (i: { name: string; anyway?: boolean; everywhere?: boolean }, c) => {
    c.confirm('Critical', i.name); c.fresh();
    const uses = [{ kind: 'connection', id: 'shop', name: 'shop' }, { kind: 'variable', name: 'DATABASE_URL', project: 'shopapi1', projectName: 'shop-api', env: 'production' }];
    if (i.name === 'shop_app' && !i.anyway && !i.everywhere) throw fault('DBS-12-E2', 'Two applications use this password.', { data: { uses, hidden: 1 } });
    return i.everywhere ? { updated: uses, left: [] } : { password: 'example-password-28-letters', updated: [], left: [] };
  });
  handle('databases.account.lock', (i: { name: string; lock: boolean }, c) => { c.confirm('Critical', i.name); c.fresh(); change(i.name, { canLogin: !i.lock }); return {}; });
  handle('databases.account.remove', (i: { name: string; to?: string }, c) => { c.confirm('Critical', i.name); c.fresh(); const a = accounts.find((x) => x.name === i.name)!; if (a.owns && !i.to) throw fault('DBS-12-E1', `This account owns ${a.owns} tables.`, { data: { owns: a.owns } }); accounts = accounts.filter((x) => x !== a); return {}; });
  let mine = '';
  handle('databases.home', (i: { connection: string }): Home => { const c = find(i.connection); return { open: false, address: '127.0.0.1', port: c.port, ssh: { host: 'web-1.example.org', port: 22, account: 'robin' }, ...(mine && { account: mine }), can: c.account === 'admin', clients: ['dbeaver', 'datagrip', 'tableplus', 'pgadmin', 'beekeeper', 'command'], tunnel: `ssh -N -L 127.0.0.1:15432:127.0.0.1:${c.port} robin@web-1.example.org`, ...setup.home }; });
  handle('databases.home.make', (i: { connection: string }, c) => { c.confirm('Disrupt', find(i.connection).name); mine = 'robin_home'; return { user: mine, password: 'example-password-28-letters' }; });
  handle('databases.home.end', () => { mine = ''; return {}; });
  let asked = 0;
  handle('databases.home.test', () => ({ arrived: ++asked > 1 }));

  // ---- In and out ----
  handle('databases.import.upload', (i: { name: string }) => ({ file: `up-${i.name}` }));
  handle('databases.import.look', (i: { file?: string; path?: string; format?: Format }) => {
    const name = i.file ?? i.path ?? '';
    if (name.endsWith('.sql')) return { format: { kind: 'sql' }, columns: [], rows: [], sheets: [], exact: true, bad: [], backRows: 0, statements: { count: 903, exact: true, verbs: { create: 3, insert: 900 }, first: ['CREATE TABLE products (id bigint)', "INSERT INTO products VALUES (1)"], final: name.includes('final'), refused: name.includes('foreign') ? [{ line: 12, reason: 'NOVA does not run DROP DATABASE.' }] : [] } };
    return { format: { kind: 'csv', separator: ';', charset: 'windows-1252', header: true, decimal: ',', ...i.format }, lines: 10_000, exact: true, bad: [], backRows: 5000, sheets: [], columns: [{ name: 'Customer', type: 'bigint', class: 'number', examples: ['3', '4'] }, { name: 'Total', type: 'numeric', class: 'number', examples: ['12,50'] }, { name: 'Placed', type: 'timestamptz', class: 'time', examples: ['03.04.2026'], ...(!i.format?.dates && { ambiguous: { what: 'dates', example: '03.04.2026', readings: [{ as: 'dmy', value: '2026-04-03' }, { as: 'mdy', value: '2026-03-04' }] } }) }, { name: 'Colour', type: 'text', class: 'text', examples: ['red', ''] }], rows: [['3', '12.50', '03.04.2026', 'red'], ['4', '8.00', '05.04.2026', ''], ['4', '9.00', '06.04.2026', null]] };
  });
  handle('databases.import', (i: { connection: string; name: string; badLines: string; map?: Record<string, string>; make?: Partial<Column>[] }, c) => {
    c.confirm('Critical', i.name); c.fresh();
    if (i.badLines === 'refuse' && Object.keys(i.map ?? {}).length) return job({ id: `import${Date.now()}`, kind: 'databases.import', title: 'Import', feature: 'DBS-13', object: { kind: 'table', id: i.connection, name: i.name }, state: 'failed', endedAt: at(0), error: { code: 'DBS-13-E1', message: '37 of 10,000 lines were rejected.', data: { rejected: 37, lines: 10_000, file: 'rejected1', reasons: [{ line: 8, reason: '“abc” is no number.' }] } } });
    if (i.map && !Object.keys(i.map).length) return done('databases.import', 'Import', i.connection, { rows: 0, skipped: 0, rejected: 0, statements: 903, unread: [] });
    if (i.make) tables = [...tables, table(i.name, i.make.map((x) => column(x.name!, x.type!, x.class!, x)))];
    content[i.name] ??= [];
    emit('database.imported', { kind: 'table', id: i.connection, name: i.name });
    return done('databases.import', 'Import', i.connection, { rows: 9963, skipped: 0, rejected: 37, file: 'rejected1', unread: [], copy: keepCopy(i.name, 'import', 9963) });
  });
  handle('databases.export.look', (i: { connection: string; name?: string; filters?: Filter[] }) => { const t = tables.find((x) => x.name === i.name); const rows = !t ? -1 : i.filters?.length ? pick(t, i.filters).length : t.rows; return { rows, exact: !!i.filters?.length, bytes: Math.max(0, rows) * 80, personal: t?.personal ?? [], limit: i.connection === 'shop' ? 100_000 : -1, tooMany: rows > 100_000, approval: false }; });
  handle('databases.export.file', (i: { connection: string; folder: string; file: string }) => done('databases.export', 'Take data out', i.connection, { rows: 3100, bytes: 248_000, path: `${i.folder}/${i.file}`, personal: false, lost: 2 }));

  // ---- SQLite files ----
  function fileOf(path: string, write = false): Connection { return connection({ id: 'file', name: path.split('/').at(-1)!, kind: 'sqlite', version: '3.49', via: 'file', host: '', port: 0, project: '', projectName: '', label: 'own', level: write ? 'check' : 'read', bytes: 480_000, load: null, file: path, lastBackup: undefined }); }
  let tries = 0;
  handle('databases.file.open', (i: { path: string; write?: boolean }) => {
    if (i.path.includes('busy') && ++tries < 2) throw fault('DBS-21-E1', 'The application is writing right now.');
    if (i.path.includes('broken')) throw fault('DBS-21-E2', 'This file is damaged.', { status: 422 });
    return { connection: fileOf(i.path, i.write), look: { path: i.path, bytes: 480_000, modifiedAt: at(3600), owner: 'www-data', writable: true, missing: i.path.includes('lonely'), network: false, used: true } };
  });
  handle('databases.file.check', (i: { path: string }) => done('databases.file.check', 'Check', i.path, i.path.includes('sick') ? { ok: false, problems: ['row 12 missing from index orders_name'] } : { ok: true, problems: [] }));
  handle('databases.file.copy', (i: { path: string; to: string }) => done('databases.file.copy', 'Copy', i.path, { path: i.to, size: 480_000 }));
  handle('databases.file.rescue', (i: { path: string; to: string }) => done('databases.file.rescue', 'Rescue', i.path, { path: i.to, size: 300_000, tables: [{ name: 'orders', rows: 90, lost: 10 }, { name: 'notes', rows: 5, lost: -1 }], left: ['orders_view'] }));

  // ---- Installing, removing, restoring ----
  handle('databases.offer', (): Offer => ({ engine: 'docker', kinds: [{ kind: 'postgresql', name: 'PostgreSQL', needsMB: 300, versions: [{ version: '18', until: '2030-11-14T00:00:00Z' }, { version: '14', until: '2026-11-12T00:00:00Z', ending: true }] }, { kind: 'valkey', name: 'Valkey', needsMB: 60, versions: [{ version: '9', until: '2029-01-01T00:00:00Z' }] }], freeMB: 2100, totalMB: 8000, freeBytes: 60e9, service: ['postgresql'], extensions: ['pgvector', 'postgis'] }));
  handle('databases.install', (i: { kind: Kind; version: string; name: string; project?: string; variable?: string }) => { if (i.kind === 'valkey') return done('databases.install', 'Install', 'i2', { installed: 'i2', notes: ['no-connection'] }); const x = connection({ id: 'fresh', name: i.name, kind: i.kind, version: i.version, installed: 'i1', project: i.project ?? '', lastBackup: undefined }); connections = [...connections, x]; emit('database.created', { kind: 'database', id: x.id, name: x.name }); return done('databases.install', 'Install', x.id, { installed: 'i1', connection: x.id, variable: i.variable, notes: [] }); });
  handle('databases.remove', (i: { connection?: string; installed?: string; name: string; data: boolean }, c) => { c.confirm('Critical', i.name); c.fresh(); connections = connections.filter((x) => x.id !== i.connection); found = found.filter((x) => !i.installed || x.installed !== i.installed); left = left.filter((x) => x.installed !== i.installed); return { data: i.data }; });
  let restored: Restored[] = [];
  const second = (id: string) => { const r = restored.find((x) => x.id === id); if (!r) throw none(); return r; };
  handle('backups.database.copies', (i: { database?: string }): RestoreCopies => (i.database ? { name: 'cache', kind: 'valkey', version: '8.0', ways: ['file'], copies: [{ copy: 'c9', name: '1 March, 03:00', at: at(-day / 3), version: '8.0', bytes: 4e6 }], restored: [], free: -1 } : { name: 'shop', kind: 'postgresql', version: '17.4', ways: ['beside', 'exchange', 'tables', 'structure', 'file'], copies: [{ copy: 'c1', name: '1 March, 03:00', at: at(-day / 3), version: '17.4', bytes: 700e6, tested: at(-day / 4) }], restored, free: 60e9 }));
  handle('backups.database.file', (i: { name: string }, c) => { c.confirm('Critical', i.name); c.fresh(); return { pass: 'once' }; });
  handle('backups.database.restore', (i: { connection: string; name: string; how: string; structure?: boolean; tables?: { schema: string; name: string }[] }, c) => {
    c.confirm('Critical', i.name); c.fresh();
    connections = [...connections.filter((x) => x.id !== 'beside'), connection({ id: 'beside', name: 'shop (1 March)', label: 'own', level: 'read', restored: 'r1' })];
    const r: Restored = { id: 'r1', state: i.how === 'exchange' ? 'exchanged' : 'beside', original: 'shop', other: 'shop_20260301', connection: 'beside', moment: at(-day / 3), at: at(0), by: 'Robin Example', bytes: 700e6, notes: [], ...(i.structure && { structure: true }), ...(i.how === 'exchange' && { until: at(7 * day) }) };
    restored = [r];
    return done('databases.restore', 'Restore', i.connection, { restored: r, tables: i.how === 'tables' ? i.tables!.map((x) => ({ schema: x.schema, table: x.name, made: false, rows: 12, changed: 3, copies: [keepCopy(x.name, 'restore', 15)] })) : [] });
  });
  handle('backups.database.compare', (i: { restored: string }): Compared => { second(i.restored); return { tables: [{ schema: 'public', name: 'orders', state: 'both', then: 12_400, now: 12_300, exact: true }, { schema: 'public', name: 'customers', state: 'both', then: 3100, now: 3100, exact: true }, { schema: 'public', name: 'events', state: 'both', then: 900_000, now: 910_000, exact: false }, { schema: 'public', name: 'old_prices', state: 'only-then', then: 40, now: -1, exact: true }, { schema: 'public', name: 'gifts', state: 'only-now', then: -1, now: 3, exact: true }], onlyThen: [], onlyNow: ['view paid_orders'] }; });
  handle('backups.database.rows', (i: { restored: string; table: string; after?: Cell[] }): RowsCompared => {
    second(i.restored);
    if (i.table === 'events') throw fault('DBS-NO-KEY', 'This table has no unique key, so its rows cannot be compared.', { status: 422 });
    const columns = [{ name: 'id', type: 'bigint', class: 'number' as const }, { name: 'status', type: 'text', class: 'text' as const }, { name: 'note', type: 'text', class: 'text' as const }];
    if (i.table !== 'orders') return { columns, key: ['id'], rows: [], changed: [], covered: [], looked: 3100, next: [], differs: false };
    return i.after ? { columns, key: ['id'], rows: [{ id: '9001', status: 'sent', note: null }], changed: [], covered: [], looked: 2400, next: [], differs: false }
      : { columns, key: ['id'], rows: [{ id: '1001', status: 'new', note: null }, { id: '1002', status: 'sent', note: '' }], changed: [{ key: { id: '7' }, old: { id: '7', status: 'new', note: null }, now: { id: '7', status: 'done', note: null } }], covered: [], looked: 10_000, next: ['8000'], differs: false };
  });
  handle('backups.database.bring', (i: { restored: string; name: string; table: string; schema: string; what: string; keys?: Values[] }, c) => {
    c.confirm('Disrupt', i.name); second(i.restored);
    const changed = i.keys ? i.keys.filter((k) => k['id'] === '7').length : i.what === 'all' ? 1 : 0;
    const rows = i.keys ? i.keys.length - changed : 3;
    return done('databases.bring', 'Bring back', 'shop', { schema: i.schema, table: i.table, made: i.table === 'old_prices', rows, changed, copies: [keepCopy(i.table, 'restore', rows + changed)] } satisfies BringDone);
  });
  handle('backups.database.exchange', (i: { restored: string; name: string; to: string }, c) => {
    c.confirm('Critical', i.name); c.fresh();
    const r = second(i.restored);
    if ((i.to === 'original') !== (r.state === 'exchanged')) throw fault('BKP-EXCHANGED', 'This was exchanged already.', { next: 'Look at the present state.' });
    const { until: _, ...rest } = r;
    const now: Restored = i.to === 'original' ? { ...rest, state: 'beside' } : { ...rest, state: 'exchanged', until: at(7 * day) };
    restored = [now];
    return now;
  });
  handle('backups.database.discard', (i: { restored: string; name: string }, c) => { c.confirm('Critical', i.name); c.fresh(); restored = restored.filter((r) => r !== second(i.restored)); connections = connections.filter((x) => x.id !== 'beside'); return {}; });
});

export default databases();
