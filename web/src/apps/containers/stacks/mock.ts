import { fault, type MockApi } from '@/mock';
import type { Checked, File, FromProject, Issue, Part, Stack, StackDetail, StackPlan, Version, Wish } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const id = (n: number) => String(n).padStart(2, '0').repeat(32);
const text = 'services:\n  web:\n    image: ghcr.io/example/shop-web:2.4\n    depends_on: [db]\n  db:\n    image: postgres:17\n    environment:\n      POSTGRES_PASSWORD: ${DB_PASSWORD}\n';

/** Stacks of the invented server. Its reader understands just enough for tests. */
export function stacks({ handle, emit, job }: MockApi) {
  let n = 0;
  const seen: Stack[] = [{ engine: 'docker', name: 'mail', version: 0, folder: '/srv/mail', files: ['/srv/mail/compose.yaml'], services: ['mailer'], running: 0, all: 1 }];
  const version = (x: number, files: File[], by: string, at: string, result: Record<string, string>): Version => ({ n: x, files, profiles: [], values: {}, print: `p${x}`, result, at, by });
  const kept = new Map<string, StackDetail>([['docker/shop', {
    engine: 'docker', name: 'shop', version: 2, at: ago(300), by: 'Robin Example', files: [], services: ['web', 'db'], running: 2, all: 2, secrets: ['DB_PASSWORD'],
    current: version(2, [{ name: 'compose.yaml', text }], 'Robin Example', ago(300), { web: 'healthy', db: 'healthy' }),
    versions: [version(2, [{ name: 'compose.yaml', text }], 'Robin Example', ago(300), { web: 'healthy', db: 'healthy' }), version(1, [{ name: 'compose.yaml', text: text.replace('2.4', '2.3') }], 'Robin Example', ago(3000), { web: 'healthy', db: 'healthy' })],
  }]]);
  const services = (files: File[]) => [...new Map(files.flatMap((f) => [...f.text.matchAll(/^ {2}([\w-]+):\n((?: {4}.*\n?)*)/gm)].map((m) => [m[1]!, /image: *(\S+)/.exec(m[2]!)?.[1] ?? ''] as const))).entries()];
  const check = (i: Wish): Checked => {
    const old = kept.get(`${i.engine}/${i.name}`);
    const files = i.from ? old!.versions.find((v) => v.n === i.from)!.files! : i.files;
    const issues: Issue[] = files.flatMap((f) => f.text.split('\n').flatMap((l, k): Issue[] => (/^ {4}imge:/.test(l) ? [{ file: f.name, line: k + 1, column: 5, code: 'unknown', message: '“imge” is not known here.', next: 'Did you mean “image”?', word: 'imge', suggest: 'image' }] : [])));
    const has = { ...i.values, ...i.secrets, ...Object.fromEntries((old?.secrets ?? []).map((s) => [s, 'x'])) };
    const variables = files.flatMap((f) => [...f.text.matchAll(/\$\{(\w+)\}/g)].map((m) => ({ name: m[1]!, file: f.name, line: 1, ...(!has[m[1]!] && { missing: true }) })));
    const now = services(files);
    const before = old ? services(old.current.files!) : [];
    const foreign = seen.find((s) => s.name === i.name);
    const parts = now.map(([service, image], k): Part => {
      const o = before.find(([s]) => s === service);
      return { service, image, action: !o ? 'create' : o[1] !== image ? 'image' : i.all ? 'again' : 'keep', changed: o && o[1] !== image ? ['image'] : [], findings: [], ...(o && { container: { engine: i.engine, id: id(k + 1), name: `${i.name}-${service}` }, running: true }), ...(service === 'db' && byHand && { byHand: true }) };
    });
    parts.push(...before.filter(([s]) => !now.some(([x]) => x === s)).map(([service, image]): Part => ({ service, image, action: i.orphans ? 'remove' : 'orphan', changed: [], findings: [] })));
    const full = files.some((f) => f.text.includes('privileged: true'));
    if (full) parts[0]!.findings = [{ rule: 'privileged', setting: 'HostConfig.Privileged', value: 'true', others: 'refused', admins: 'asks', critical: true }];
    const plan: StackPlan = { parts, networks: old ? [] : [`${i.name}_default`], volumes: [], mark: 'm', taken: [], ...(full && { verdict: 'asks', critical: true }), ...(foreign && !old && { adopt: true }) };
    return { name: i.name, issues, variables, profiles: [], services: now.map(([s]) => s), print: 'p', ...(!issues.length && !variables.some((v) => 'missing' in v) && { plan }) };
  };
  let byHand = false;
  handle('stacks.list', () => ({ stacks: [...[...kept.values()].map(({ current: _c, versions: _v, secrets: _s, ...s }) => s), ...seen.filter((s) => !kept.has(`docker/${s.name}`))].sort((a, b) => a.name.localeCompare(b.name)) }));
  handle('stacks.get', (i) => {
    const d = kept.get(`${i.engine}/${i.name}`);
    const v = d?.versions.find((x) => x.n === (i.version || d.version));
    if (!d || !v) throw fault('NOT-FOUND', 'This no longer exists.', { status: 404 });
    return { ...d, current: v, versions: d.versions.map((x) => ({ ...x, files: undefined })) };
  });
  handle('stacks.check', check);
  handle('stacks.files', (): FromProject => ({ folders: [{ folder: 'deploy', files: [{ name: 'compose.yaml', text: text.replace('2.4', '2.9') }], more: ['compose.prod.yaml'] }], repository: true, writable: true }));
  const apply = (risky: boolean) => (i: Wish, c: { confirm(risk: string, object: string): void; fresh(): void }) => {
    const old = kept.get(`${i.engine}/${i.name}`);
    const p = check(i);
    if ((old?.version ?? 0) !== i.base) throw fault('CTR-22-E1', 'Sam Example changed this stack 2 minutes ago.', { next: 'Compare both versions, and apply yours again.', data: { version: old!.version, by: 'Sam Example' } });
    if (p.plan?.verdict && (!i.reason || !risky)) throw fault('CTR-GUARD-ASKS', 'This stack asks for rights over the server.', { data: { findings: p.plan.parts.flatMap((x) => x.findings), critical: true } });
    c.confirm(risky ? 'Critical' : 'Disrupt', i.name);
    if (risky) c.fresh();
    const j = { id: `stk${++n}`, kind: 'stacks.apply', title: `Update the stack ${i.name}`, canStop: true };
    const first = job({ ...j, state: 'running', step: 'web: create' });
    setTimeout(() => {
      const files = i.from ? old!.versions.find((v) => v.n === i.from)!.files! : i.files;
      const bad = files.some((f) => f.text.includes('broken'));
      const result = Object.fromEntries(p.services.map((s, k) => [s, bad && k === 0 ? 'failed' : 'healthy']));
      const v = version((old?.version ?? 0) + 1, files, 'Robin Example', ago(0), result);
      kept.set(`${i.engine}/${i.name}`, { engine: i.engine, name: i.name, project: i.project, env: i.env, folder: i.folder, files: [], services: p.services, running: p.services.length - (bad ? 1 : 0), all: p.services.length, version: v.n, at: v.at, by: v.by, secrets: [...new Set([...(old?.secrets ?? []), ...Object.keys(i.secrets ?? {})])], current: v, versions: [v, ...(old?.versions ?? [])] });
      emit('stack.deployed', { kind: 'stack', id: `${i.engine}/${i.name}`, name: i.name });
      if (bad) job({ ...j, state: 'failed', error: { code: 'CTR-21-E3', message: `${p.services.length - 1} of ${p.services.length} parts are running. “${p.services[0]}” stopped with an error.`, next: 'Read its last lines, or go back to the earlier version.', status: 422, data: { version: v.n, parts: p.services.map((s) => ({ service: s, action: 'create', state: result[s], container: { engine: i.engine, id: id(7), name: s }, ...(result[s] === 'failed' && { detail: 'exec: not found' }) })) } } });
      else job({ ...j, state: 'succeeded', result: { id: 's', version: v.n, parts: [], written: i.write ? files.map((f) => `${i.folder ? `${i.folder}/` : ''}${f.name}`) : [], repository: !!i.write } });
    }, 30);
    return first;
  };
  handle('stacks.apply', apply(false));
  handle('stacks.apply.risky', apply(true));
  handle('stacks.remove', (i, c) => {
    c.confirm('Destroy', i.name);
    c.fresh();
    const j = { id: `stk${++n}`, kind: 'stacks.remove', title: `Remove the stack ${i.name}`, canStop: false };
    const first = job({ ...j, state: 'running' });
    setTimeout(() => {
      kept.delete(`${i.engine}/${i.name}`);
      const k = seen.findIndex((s) => s.name === i.name);
      if (k >= 0) seen.splice(k, 1);
      emit('stack.changed', { kind: 'stack', id: i.name, name: i.name });
      job({ ...j, state: 'succeeded', result: { containers: [], networks: [], volumes: [], kept: ['shop_data'] } });
    }, 30);
    return first;
  });
  /** For tests: somebody else was faster, or changed a container in a terminal. */
  handle('test.stack', (i: { version?: number; byHand?: boolean; event?: boolean }) => {
    if (i.byHand) byHand = true;
    const d = kept.get('docker/shop')!;
    if (i.version) { const v = version(i.version, [{ name: 'compose.yaml', text: text.replace('2.4', '2.5') }], 'Sam Example', ago(2), {}); kept.set('docker/shop', { ...d, version: i.version, at: v.at, by: v.by, current: v, versions: [v, ...d.versions] }); }
    if (i.event) emit('stack.deployed', { kind: 'stack', id: 'docker/shop', name: 'shop' });
    return {};
  });
}
