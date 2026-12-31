/** Names of a database, for completion. */
export interface Words {
  schemas: string[];
  tables: { schema: string; name: string; columns: string[] }[];
}
export interface Proposal { label: string; kind: 'table' | 'column' | 'schema' | 'join' | 'word'; detail?: string }

const keywords = ['select', 'from', 'where', 'and', 'or', 'not', 'in', 'is', 'null', 'like', 'between', 'exists', 'join', 'left join', 'inner join', 'on', 'group by', 'order by', 'having', 'limit', 'offset', 'as', 'distinct', 'count(*)', 'sum', 'avg', 'min', 'max', 'coalesce', 'case', 'when', 'then', 'else', 'end', 'union', 'with', 'insert into', 'values', 'update', 'set', 'delete from', 'returning', 'asc', 'desc', 'begin', 'commit', 'rollback'];
const plain = (s: string) => s.replace(/^["`[]|["`\]]$/g, '');
const quoted = (s: string) => (/^[a-z_][a-z0-9_$]*$/.test(s) ? s : `"${s.replaceAll('"', '""')}"`);
/** "customers" for "customer", "categories" for "category". */
const many = (s: string) => [s, `${s}s`, `${s}es`, s.replace(/y$/, 'ies')];

/** Tables that stand in the statement, with the short name they got there. */
export function used(text: string, w: Words) {
  const out: { as: string; table: Words['tables'][number] }[] = [];
  const name = '(?:["`][^"`]+["`]|[\\w$]+)';
  for (const m of text.matchAll(new RegExp(`\\b(?:from|join|update|into)\\s+(?:(${name})\\.)?(${name})(?:\\s+(?:as\\s+)?(${name}))?`, 'gi'))) {
    const table = w.tables.find((t) => t.name.toLowerCase() === plain(m[2]!).toLowerCase() && (!m[1] || t.schema.toLowerCase() === plain(m[1]).toLowerCase()));
    if (!table) continue;
    const short = m[3] && !/^(on|where|set|join|left|right|inner|outer|full|cross|group|order|having|limit|values|using|union|returning|select|natural)$/i.test(m[3]) ? plain(m[3]) : table.name;
    out.push({ as: short, table });
  }
  return out;
}

/** What fits at a place: `before` is the text in front of it, `text` the whole statement. Returns the length of the word that is replaced. */
export function complete(before: string, text: string, w: Words): { typed: number; list: Proposal[] } {
  const here = used(text, w);
  const dot = /(["`][^"`]+["`]|[\w$]+)\.([\w$]*)$/.exec(before);
  if (dot) {
    const owner = plain(dot[1]!).toLowerCase();
    const list: Proposal[] = [
      ...new Set([...here.filter((u) => u.as.toLowerCase() === owner).map((u) => u.table), ...w.tables.filter((t) => t.name.toLowerCase() === owner)].flatMap((t) => t.columns)),
    ].map((label) => ({ label: quoted(label), kind: 'column' }));
    list.push(...w.tables.filter((t) => t.schema.toLowerCase() === owner).map((t): Proposal => ({ label: quoted(t.name), kind: 'table' })));
    return { typed: dot[2]!.length, list };
  }
  const typed = /[\w$]*$/.exec(before)![0].length;
  const lead = before.slice(0, before.length - typed);
  const tables = w.tables.map((t): Proposal => ({ label: quoted(t.name), kind: 'table', detail: t.schema }));
  if (/\b(from|join|update|into|table)\s+$/i.test(lead)) return { typed, list: [...tables, ...w.schemas.map((s): Proposal => ({ label: quoted(s), kind: 'schema' }))] };
  const joins: Proposal[] = [];
  if (/\bon\s+$/i.test(lead)) {
    for (const a of here) for (const b of here) if (a !== b) for (const c of a.table.columns) {
      const base = /^(.+)_id$/i.exec(c)?.[1];
      if (base && many(base.toLowerCase()).includes(b.table.name.toLowerCase()) && b.table.columns.includes('id')) joins.push({ label: `${quoted(a.as)}.${quoted(c)} = ${quoted(b.as)}.id`, kind: 'join' });
    }
  }
  const columns = new Map<string, Proposal>();
  for (const u of here) for (const c of u.table.columns) if (!columns.has(c)) columns.set(c, { label: quoted(c), kind: 'column', detail: u.table.name });
  return { typed, list: [...joins, ...columns.values(), ...tables, ...keywords.map((label): Proposal => ({ label, kind: 'word' }))] };
}
