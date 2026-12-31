import { defineMock, fault } from '@/mock';
import type { Detail, Listing, Look, Scope, Secret, StoreOut, Use } from './types.ts';

const day = 86_400_000;
const at = (days: number) => new Date(Date.now() + days * day).toISOString();

export const scopes: Scope[] = [
  { id: 'website1', name: 'website', mine: true, programs: [{ id: 'web', name: 'web' }, { id: 'worker', name: 'worker' }] },
  { id: 'shopapi1', name: 'shop-api', mine: true, programs: [{ id: 'web', name: 'web' }] },
];

export default defineMock(({ handle, emit, job }) => {
  const make = (s: Partial<Secret> & Pick<Secret, 'id' | 'name'>): Secret => ({
    project: 'website1', projectName: 'website', env: 'development', kind: 'password', owner: 'p1', ownerName: 'Robin Example', note: '', hidden: false, off: false, version: 1, createdAt: at(-40), changedAt: at(-40), usedAt: at(-1), uses: [], unused: false, old: false, copies: 0, ...s,
  });
  const web: Use = { env: 'development', kind: 'part', target: 'web', name: 'web', form: 'variable', under: 'DB_PASSWORD', running: true, stale: false };
  let list: Secret[] = [
    make({ id: 's1', name: 'DB_PASSWORD', uses: [web], version: 2 }),
    make({ id: 's2', name: 'STRIPE_KEY', env: 'production', kind: 'key', origin: 'Stripe', ends: at(5), left: 5 }),
    make({ id: 's3', name: 'MAIL_TOKEN', project: 'shopapi1', projectName: 'shop-api', kind: 'token', old: true, changedAt: at(-300), copies: 1 }),
  ];
  const find = (i: unknown): Secret => {
    const s = list.find((x) => x.id === (i as { secret: string }).secret);
    if (!s) throw fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404 });
    return s;
  };
  const steps = new Map<string, Detail['steps']>();
  handle('secrets.list', (): Listing => ({ secrets: list, projects: scopes, server: true }));
  handle('secrets.get', (i): Detail => {
    const s = find(i);
    return {
      ...s, versions: Array.from({ length: s.version }, (_, n) => ({ n: s.version - n, at: s.changedAt, person: 'Robin Example', current: n === 0 })), seen: s.id === 's2' ? [{ person: 'Alex Example', at: at(-3), reason: 'Moving to the new account', n: 1 }] : [],
      same: [], files: s.copies ? [{ file: 'backup.conf', line: 4 }] : [], searched: at(-2), steps: steps.get(s.id), outside: !!s.origin || s.kind === 'token', hide: 30, reason: s.env === 'production',
    };
  });
  handle('secrets.store', (i): StoreOut => {
    const x = i as { project?: string; envs?: ('development')[]; name: string; value?: string; replace?: boolean; anyway?: boolean; use?: string[] };
    if (x.value === 'changeme' && !x.anyway) throw fault('SCR-01-E1', 'This value looks like a placeholder.', { status: 409, next: 'Let NOVA generate a strong one, or save it anyway.' });
    const envs = x.project ? x.envs! : (['' as const]);
    const twin = list.find((s) => s.name === x.name && s.project === (x.project ?? '') && (envs as string[]).includes(s.env));
    if (twin && !x.replace) throw fault('SCR-01-E2', `“${x.name}” already exists in ${twin.env}.`, { status: 409, next: 'Save it as a new version, or choose another name.' });
    const made = envs.map((env, n) => make({ id: twin?.id ?? `new${list.length + n}`, name: x.name, project: x.project ?? '', projectName: scopes.find((s) => s.id === x.project)?.name ?? '', env, changedAt: at(0), version: (twin?.version ?? 0) + 1 }));
    list = [...list.filter((s) => s !== twin), ...made];
    emit('secret.created', { kind: 'secret', id: made[0]!.id, name: x.name });
    return { secrets: made.map((s) => ({ id: s.id, env: s.env, version: s.version, new: !twin })), hints: [] };
  });
  handle('secrets.withdraw', (i) => { const l = (i as { secrets: { id: string }[] }).secrets.map((x) => x.id); list = list.filter((s) => !l.includes(s.id)); return {}; });
  handle('secrets.edit', (i) => { const { secret, ...more } = i as { secret: string; ends?: string }; list = list.map((s) => (s.id === secret ? { ...s, ...more } : s)); return find(i); });
  handle('secrets.assign', (i) => {
    const x = i as { name: string; env: string; target: string; form?: 'file'; under?: string; remove?: boolean };
    list = list.map((s) => (s.name === x.name && s.env === x.env ? { ...s, uses: [...s.uses.filter((u) => u.target !== x.target), ...(x.remove ? [] : [<Use>{ ...web, target: x.target, name: x.target, form: x.form ?? 'variable', under: x.under ?? x.name, running: false }])] } : s));
    return {};
  });
  handle('secrets.delete', (i, c) => { const s = find(i); c.confirm('Destroy', s.name); c.fresh(); list = list.filter((x) => x !== s); return {}; });
  handle('secrets.reveal', (i, c) => { const s = find(i); c.confirm('Critical', s.name); c.fresh(); return { value: 'example-value-of-the-mock', hide: 30 }; });
  handle('secrets.rotate', (i, c) => {
    const s = find(i);
    c.confirm('Critical', s.name); c.fresh();
    const back = (i as { how?: string }).how === 'back';
    list = list.map((x) => (x === s ? { ...x, version: back ? s.version - 1 : s.version + 1, changedAt: at(0) } : x));
    steps.set(s.id, { old: s.version, new: s.version + 1, state: back ? 'failed' : 'done', at: at(0), steps: s.uses.map((u) => ({ program: u.target, name: u.name, state: back ? 'undone' : 'done' })) });
    const o = { kind: 'secret', id: s.id, name: s.name };
    emit('secret.rotated', o);
    return job({ id: `rotate${Date.now()}`, kind: 'secrets.rotate', title: `Change “${s.name}”`, feature: 'SCR-04', object: o, state: 'succeeded', endedAt: at(0), result: {} });
  });
  handle('secrets.files', () => ({ files: ['.env', '.env.production'], kept: [] }));
  handle('secrets.look', (): Look => ({
    entries: [
      { name: 'PUBLIC_URL', line: 1, secret: false, kind: 'other', empty: false, example: false, known: 'new' },
      { name: 'DB_PASSWORD', line: 2, secret: true, kind: 'password', empty: false, example: false, known: 'same' },
      { name: 'SESSION_SECRET', line: 4, secret: true, kind: 'key', empty: false, example: true, known: 'new' },
    ], wrong: [9], version: 'v1', open: true,
  }));
  handle('secrets.import', (i) => ({ secrets: [{ id: 'x', env: 'development', version: 1, new: true }], plain: 1, same: 1, ...((i as { replace?: boolean }).replace && { kept: { id: 'k', file: '.env', until: at(7) } }) }));
  handle('secrets.file-back', () => ({}));
  handle('secrets.search', () => ({ found: 0, files: 214, whole: true }));
});
