import { defineMock, fault, type MockStream } from '@/mock';
import type { Finding, Guard, Policy, Row, State, Verb } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const id = (n: number) => String(n).padStart(2, '0').repeat(32);
const f = (rule: string, setting: string, value = '', more: Partial<Finding> = {}): Finding => ({ rule, setting, value, others: 'hint', admins: 'hint', ...more });
const row = (n: number, name: string, state: State, more: Partial<Row> = {}): Row => ({
  engine: 'docker', id: id(n), name, image: `${name}:1`, state, status: ['stopped', 'crashed'].includes(state) ? 'exited' : state === 'paused' ? 'paused' : state === 'looping' ? 'restarting' : 'running', exitCode: 0, restarts: 0, restart: 'unless-stopped',
  createdAt: ago(9000), startedAt: ago(300), ports: [], logDriver: 'json-file', logLimited: true, stopTimeoutSec: 10, findings: [f('memory', 'HostConfig.Memory')], mark: `m${n}`, ...more,
});
const first = (): Row[] => [
  row(1, 'shop-web', 'healthy', { project: 'shop', service: 'web', dependsOn: ['api'], image: 'ghcr.io/example/shop-web:2.4', ports: [{ address: '127.0.0.1', port: 8080, inside: 80, protocol: 'tcp' }] }),
  row(2, 'shop-api', 'unhealthy', { project: 'shop', service: 'api', dependsOn: ['db'], image: 'ghcr.io/example/shop-api:2.4', memoryLimit: 536_870_912 }),
  row(3, 'shop-db', 'healthy', { project: 'shop', service: 'db', image: 'postgres:17', logLimited: false }),
  row(4, 'shop-import', 'stopped', { project: 'shop', service: 'import', reason: 'finished', finishedAt: ago(50) }),
  row(5, 'mailer', 'looping', { exitCode: 1, reason: 'error', crashes: 5, restarts: 12 }),
  row(6, 'portainer-agent', 'running', { image: 'portainer/agent:2.21', findings: [f('engine-socket', 'HostConfig.Binds', '/var/run/docker.sock:/var/run/docker.sock', { others: 'refused', admins: 'asks', critical: true })] }),
  row(7, 'worker', 'crashed', { exitCode: 137, reason: 'memory', finishedAt: ago(12) }),
  row(8, 'nova-a1-production-r1', 'running', { application: 'Newsletter', release: { app: 'a1', env: 'production', release: 'r1' }, image: 'nova/a1:r1', ports: [{ address: '127.0.0.1', port: 41800, inside: 8080, protocol: 'tcp' }] }),
];

export default defineMock(({ handle, stream, emit, job }) => {
  let rows = first();
  let use: 'full' | 'view' | undefined = 'full';
  let policy: Policy = { others: 'strict', own: [], admins: 'ask', registries: [], fixed: false };
  let exceptions: Guard['exceptions'] = [];
  const open = new Set<MockStream>();
  const engines = () => (use ? [{ kind: 'docker', name: 'Docker', use, loaded: true, answeredAt: ago(0) }] : []);
  const all = () => ({ first: true, engines: engines(), rows, use: Object.fromEntries(rows.filter((r) => r.status === 'running').map((r, i) => [r.id, { cpu: 1.5 * i, memory: 80e6 * (i + 1) }])) });
  const tell = () => open.forEach((s) => s.send(all()));
  const one = (i: { id: string }) => {
    const r = rows.find((x) => x.id === i.id);
    if (!r) throw fault('CTR-06-E1', 'This container was removed 10 seconds ago.', { status: 404, next: 'Open its successor.', data: { successor: { engine: 'docker', id: id(1), name: 'shop-web' } } });
    return r;
  };
  const put = (i: string, more: Partial<Row>) => {
    rows = rows.map((r) => (r.id === i ? { ...r, ...more } : r));
    tell();
  };
  handle('containers.engines', () => ({
    engines: [{ kind: 'docker', name: 'Docker', state: 'works', version: '29.1.3', api: '1.52', storage: 'overlayfs', logDriver: 'json-file', weak: ['no-live-restore', 'no-log-limit'], missing: [], use }, { kind: 'podman', name: 'Podman', state: 'absent', weak: [], missing: [] }],
    accounts: ['robin', 'deploy'], risky: 1,
  }));
  handle('containers.connect', (i, c) => {
    c.confirm('Critical', 'Docker');
    c.fresh();
    use = i.use;
    tell();
    emit('engine.connected', { kind: 'engine', id: 'docker', name: 'Docker' });
    return {};
  });
  handle('containers.disconnect', (_, c) => {
    c.confirm('Critical', 'Docker');
    c.fresh();
    use = undefined;
    tell();
    return {};
  });
  handle('containers.list', all);
  stream('containers.live', (_, s) => {
    open.add(s);
    s.send(all());
    return () => void open.delete(s);
  });
  let n = 0;
  const act = (verb: Verb, to: State, status: string) => handle(`containers.${verb}`, (i, c) => {
    const targets = (i.targets as Row[]).map(one);
    const name = i.project ?? targets[0]!.name;
    if (!['start', 'unpause'].includes(verb)) c.confirm('Disrupt', name);
    for (const r of targets) {
      const bad = r.findings.filter((x) => x.others === 'refused');
      if (bad.length && !['stop', 'pause'].includes(verb) && !exceptions.some((x) => x.container === r.id)) throw fault('CTR-GUARD-ASKS', 'This container has rights over the server.', { data: { findings: bad, critical: bad.some((x) => x.critical), name: r.name } });
    }
    const j = { id: `ctr${++n}`, kind: `containers.${verb}`, title: `${verb[0]!.toUpperCase()}${verb.slice(1)} ${name}`, canStop: false };
    const now = job({ ...j, state: 'running', step: targets[0]!.name });
    setTimeout(() => {
      const r = targets[0]!;
      if (r.name === 'mailer' && verb !== 'stop') {
        job({ ...j, state: 'failed', error: { code: 'CTR-04-E2', message: 'It stopped after 2 seconds with code 1.', next: 'Read its last lines.', status: 409, data: { container: r.id, cause: 'program-error', lines: ['Starting mailer 3.1', 'ERROR SMTP_HOST is not set'] } } });
        return;
      }
      targets.forEach((x) => put(x.id, { state: to, status, reason: to === 'stopped' ? 'asked' : undefined, startedAt: to === 'stopped' ? x.startedAt : ago(0), finishedAt: to === 'stopped' ? ago(0) : undefined }));
      job({ ...j, state: 'succeeded', result: { done: targets.map((x) => ({ name: x.name, state: to, tookMs: 1800 })) } });
    }, 30);
    return now;
  });
  act('start', 'healthy', 'running');
  act('unpause', 'healthy', 'running');
  act('restart', 'healthy', 'running');
  act('stop', 'stopped', 'exited');
  act('pause', 'paused', 'paused');
  handle('containers.inspect', (i) => {
    const r = one(i);
    return {
      ...r, imageId: 'sha256:0f1e', command: ['node', 'server.js'], user: 'node', variables: [{ name: 'NODE_ENV', value: 'production' }, { name: 'DB_PASSWORD', value: '', secret: true }],
      mounts: [{ kind: 'volume', name: 'shop_data', target: '/data' }, { kind: 'bind', source: '/srv/shop/conf', target: '/conf', readOnly: true }], networks: [{ name: 'shop_default', address: '172.20.0.3' }], labels: { 'com.docker.compose.project': r.project ?? '' },
      check: ['CMD-SHELL', 'curl -f http://localhost/'], probes: [{ at: ago(1), code: r.state === 'unhealthy' ? 1 : 0, output: r.state === 'unhealthy' ? 'curl: (7) Failed to connect' : 'ok' }],
      raw: i.view === 'raw' ? { Id: r.id, Name: `/${r.name}`, Config: { Env: ['NODE_ENV=production', 'DB_PASSWORD=[hidden]'] } } : undefined, use, exception: exceptions.find((x) => x.container === r.id), dependents: r.service === 'db' ? ['shop-api', 'shop-web'] : [],
    };
  });
  handle('containers.changes', () => ({ total: 1, files: [{ path: '/etc/app.conf', kind: 'changed' }] }));
  handle('containers.history', (i) => [{ at: ago(12), before: 'healthy', state: rows.find((r) => r.id === i.id)?.state ?? 'removed', reason: 'memory', exitCode: 137 }, { at: ago(300), before: 'stopped', state: 'healthy', by: 'Robin Example' }]);
  handle('containers.reveal', (_, c) => {
    c.fresh();
    return { value: 'an-invented-password' };
  });
  stream('containers.logs', (i: { targets: Row[]; levels?: string[]; text?: string }, s) => {
    const lines = i.targets.flatMap((_r, k) => [
      ...Array.from({ length: 40 }, (_, x) => ({ id: `${k}-${x}`, at: new Date(Date.now() - 400_000 + x * 9000 + k).toISOString(), text: `GET /products/${x} 200 ${10 + x} ms`, source: k })),
      { id: `${k}-w`, at: ago(0.6), text: 'WARN slow query 812 ms', level: 'warning', source: k }, { id: `${k}-e`, at: ago(0.5), text: 'ERROR login failed for user=shop password=[hidden: password]', level: 'error', err: true, source: k },
      ...['    at connect (db.js:12:9)', '    at start (server.js:30:3)', '    at main (server.js:44:1)', '    at node:internal/main:1:1'].map((text, x) => ({ id: `${k}-t${x}`, at: ago(0.5), text, source: k })),
    ]).filter((l) => (!i.levels || i.levels.includes((l as { level?: string }).level ?? 'none')) && (!i.text || l.text.toLowerCase().includes(i.text.toLowerCase()))).sort((a, b) => a.at.localeCompare(b.at));
    s.send({ seq: 1, entries: one(i.targets[0]!).name === 'shop-import' ? [] : lines, sources: i.targets.map((r) => r.name), live: true });
  });
  const table: Guard['rows'] = [['privileged', 1, 0], ['host-folder', 1, 0], ['engine-socket', 1, 0], ['ports', 0, 1], ['foreign-network', 1, 1], ['unknown', 1, 0]].map(([rule, border, loose]) => ({ rule: String(rule), others: 'refused', admins: rule === 'unknown' ? 'refused' : 'asks', border: !!border, loose: !!loose }));
  const guard = (): Guard => ({ policy, rows: table, exceptions, risky: rows.filter((r) => r.findings.some((x) => x.others === 'refused')) });
  handle('containers.guard', guard);
  handle('containers.guard.set', (i, c) => {
    c.confirm('Critical', 'container guard');
    c.fresh();
    policy = i.policy;
    return guard();
  });
  handle('containers.guard.allow', (i, c) => {
    c.confirm('Critical', i.name);
    c.fresh();
    exceptions = [{ container: i.id, name: i.name, reason: i.reason, findings: one(i).findings, at: ago(0), by: 'Robin Example' }];
    put(i.id, { allowed: true });
    return guard();
  });
  handle('containers.guard.withdraw', () => {
    exceptions = [];
    return guard();
  });
});
