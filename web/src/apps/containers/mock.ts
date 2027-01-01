import { defineMock, fault, type MockStream } from '@/mock';
import { things } from './images/mock.ts';
import { stacks } from './stacks/mock.ts';
import type { Finding, Guard, Health, ImageFacts, Judged, Kept, Needs, Plan, Policy, RemovedOne, Row, State, TryStep, Verb } from './types.ts';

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

export default defineMock(({ handle, stream, emit, job, server }) => {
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
  making();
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
  // ---- Creating, changing and removing ----
  function making() {
    const now = (title: string, kind: string, step: string, end: () => unknown) => {
      const j = { id: `ctr${++n}`, kind, title, canStop: false };
      const first = job({ ...j, state: 'running', step });
      setTimeout(() => {
        try {
          job({ ...j, state: 'succeeded', result: end() });
        } catch (e) {
          const { code, message, next, data } = e as ReturnType<typeof fault>;
          job({ ...j, state: 'failed', error: { code, message, next, data, status: 409 } });
        }
      }, 30);
      return first;
    };
    const planOf = (r: Row): Plan => ({
      name: r.name, image: r.image, variables: [{ name: 'NODE_ENV', value: 'production' }, { name: 'DB_PASSWORD', value: '', secret: true, keep: true }], ports: [], mounts: [{ kind: 'volume', source: 'shop_data', target: '/data' }],
      networks: ['shop_default'], memory: r.memoryLimit ?? 0, cpus: r.cpuLimit ?? 0, restart: 'unless-stopped', check: checks.get(r.id)?.check ?? { kind: 'image' },
    });
    const checks = new Map<string, Health>();
    const limits = new Map<string, { memory: number; cpus: number }>();
    let kept: Kept[] = [];
    let gone: RemovedOne[] = [];
    let installed = false;
    const judge = (i: { plan: Plan; id?: string }): Judged => {
      const p = i.plan;
      const before = i.id ? planOf(one({ id: i.id })) : undefined;
      const findings = [...(p.memory ? [] : [f('memory', 'HostConfig.Memory')]), ...(p.privileged ? [f('privileged', 'HostConfig.Privileged', 'true', { others: 'refused', admins: 'asks', critical: true })] : []), ...(p.ports.some((x) => x.reach === 'all') ? [f('ports', 'HostConfig.PortBindings')] : [])];
      const diffs = before ? (['image', 'memory', 'cpus', 'user'] as const).filter((k) => (before[k] ?? '') !== (p[k] ?? '')).map((k) => ({ field: k, before: String(before[k] ?? ''), after: String(p[k] ?? '') })) : [];
      if (before && p.mounts.length !== before.mounts.length) diffs.push({ field: 'mount' as 'image', before: '', after: p.mounts.at(-1)!.target });
      const lost = p.image.startsWith('postgres') && !p.mounts.some((m) => m.target === '/var/lib/postgresql/data') ? ['/var/lib/postgresql/data'] : [];
      const taken = !i.id && rows.some((r) => r.name === p.name);
      return { verdict: p.privileged ? 'asks' : '', critical: !!p.privileged, findings, lost, taken, ...(taken && { free: `${p.name}-2` }), small: true, diffs, compose: `services:\n  ${p.name || 'app'}:\n    image: ${p.image}\n` };
    };
    handle('containers.describe', (i): ImageFacts => ({
      name: i.image, present: !i.image.startsWith('far/'), size: 120e6, ports: i.image.startsWith('postgres') ? [{ inside: 5432, protocol: 'tcp', reach: 'server' }] : [], folders: [], variables: i.image.startsWith('postgres') ? [{ name: 'POSTGRES_PASSWORD', value: '', secret: true }] : [],
      user: '', users: ['app'], command: [], entrypoint: [], arch: i.image.startsWith('other/') ? 'amd64' : 'arm64', serverArch: 'arm64',
    }));
    handle('containers.judge', judge);
    handle('containers.create', (i: { plan: Plan; reason?: string; lose?: boolean; unlimited?: boolean }, c) => {
      const j = judge(i);
      if (j.taken) throw fault('CTR-05-E3', 'The name is taken.', { next: 'Choose another one.', data: { free: j.free, field: 'name' } });
      if (j.verdict === 'asks' && !i.reason) throw fault('CTR-GUARD-ASKS', 'These settings give the container rights over the server.', { data: { findings: j.findings, critical: j.critical } });
      if (!i.plan.memory && !i.unlimited) throw fault('CTR-NO-LIMIT', 'This server has little memory, and the container has no limit.', {});
      if (j.lost.length && !i.lose) throw fault('CTR-05-E2', 'Data of this container would be lost.', { next: 'Add a volume.', data: { folders: j.lost } });
      c.confirm('Critical', i.plan.name);
      c.fresh();
      return now(`Create ${i.plan.name}`, 'containers.create', 'Creating the container', () => {
        const r = row(20 + rows.length, i.plan.name, 'running', { image: i.plan.image, memoryLimit: i.plan.memory || undefined });
        rows = [...rows, r];
        tell();
        return { engine: 'docker', id: r.id, name: r.name, state: 'running' };
      });
    });
    handle('containers.plan', (i) => {
      const r = one(i);
      return { plan: planOf(r), image: { name: r.image, present: true, size: 120e6, ports: [], folders: [], variables: [], user: 'node', users: ['node'], command: [], entrypoint: [], arch: 'arm64', serverArch: 'arm64' }, sharing: [], keepFor: 24, ...(r.project && { stack: { project: r.project, service: r.service, folder: `/srv/${r.project}` } }) };
    });
    handle('containers.change', (i: { id: string; plan: Plan; lose?: boolean }, c) => {
      const r = one(i);
      if (r.name === 'worker' && !i.lose && !i.plan.mounts.some((m) => m.fill)) throw fault('CTR-10-E2', 'This container holds files that exist only inside.', { next: 'Copy them into a volume first.', data: { folders: ['/var/cache/worker'] } });
      c.confirm('Disrupt', r.name);
      return now(`Change ${r.name}`, 'containers.change', 'Exchanging the containers', () => {
        if (i.plan.image.includes('broken')) throw fault('CTR-10-E1', 'The new version did not become healthy. The old one runs again.', { next: 'Compare both logs.', data: { lines: ['new: cannot start'], oldLines: ['old: ready'] } });
        const next = { ...r, id: id(40 + n), image: i.plan.image, memoryLimit: i.plan.memory || undefined };
        kept = [{ id: 'k1', container: { engine: 'docker', id: next.id, name: r.name }, old: { engine: 'docker', id: r.id, name: `${r.name}.nova-kept` }, diffs: judge(i).diffs, until: new Date(Date.now() + 864e5).toISOString(), at: ago(0), by: 'Robin Example' }];
        rows = rows.map((x) => (x.id === r.id ? next : x));
        tell();
        return { engine: 'docker', id: next.id, name: r.name, state: 'healthy' };
      });
    });
    handle('containers.kept', (i) => kept.filter((k) => !i.container || k.container.id === i.container));
    handle('containers.change.back', (i, c) => {
      const r = one(i);
      c.confirm('Disrupt', r.name);
      return now(`Put ${r.name} back`, 'containers.change.back', 'Exchanging the containers', () => {
        const old = kept[0]!.old.id;
        rows = rows.map((x) => (x.id === r.id ? { ...x, id: old } : x));
        kept = [];
        tell();
        return { engine: 'docker', id: old, name: r.name, state: 'healthy' };
      });
    });
    handle('containers.needs', (i): Needs => {
      const r = one(i);
      const at = Array.from({ length: 24 }, (_, x) => ({ at: ago(600 - x * 25), cpu: 0.1 + (x % 5) / 20, memory: (180 + (x % 7) * 10) * 1e6 }));
      return { memory: r.memoryLimit ?? 0, cpus: r.cpuLimit ?? 0, ...(r.status === 'running' && { now: { cpu: 12, memory: 200 << 20 } }), points: at, peakMemory: 240 << 20, peakCpu: 0.3, since: ago(600), suggestMemory: 320 << 20, suggestCpus: 0.5, kills: r.reason === 'memory' ? [ago(12)] : [], before: limits.get(r.id), reads: r.image.startsWith('postgres') };
    });
    handle('containers.limits', (i, c) => {
      const r = one(i);
      if (i.memory && i.memory < 200 << 20) throw fault('CTR-09-E1', 'It uses 200 MB now. A limit of 100 MB would stop it.', { next: 'Choose a higher limit.', data: { suggest: 256 << 20 } });
      c.confirm('Disrupt', r.name);
      const before = { memory: r.memoryLimit ?? 0, cpus: r.cpuLimit ?? 0 };
      limits.set(r.id, before);
      put(r.id, { ...(i.memory && { memoryLimit: i.memory }), ...(i.cpus && { cpuLimit: i.cpus }) });
      return { before, after: { memory: i.memory ?? before.memory, cpus: i.cpus ?? before.cpus } };
    });
    handle('containers.limits.back', (i, c) => {
      c.confirm('Disrupt', one(i).name);
      const b = limits.get(i.id)!;
      limits.delete(i.id);
      put(i.id, { memoryLimit: b.memory || undefined, cpuLimit: b.cpus || undefined });
      return { before: b, after: b };
    });
    const health = (i: { id: string }): Health => checks.get(i.id) ?? { check: { kind: 'image' }, rule: { do: 'tell' }, forced: false, restarts: one(i).state === 'unhealthy' ? 2 : 0 };
    handle('containers.health', health);
    handle('containers.health.set', (i, c) => {
      const r = one(i);
      c.confirm('Disrupt', r.name);
      const rule = { ...i.rule, ...(i.check && !i.now && { pending: i.check }) };
      checks.set(r.id, { ...health(i), ...(i.check && i.now && { check: i.check }), rule });
      return { rule, ...(i.now && i.check && { job: now(`Change ${r.name}`, 'containers.change', 'Exchanging the containers', () => ({ engine: 'docker', id: r.id, name: r.name, state: 'healthy' })) }) };
    });
    stream('containers.health.try', (i: { check: { path?: string } }, s) => {
      const bad = i.check.path === '/login';
      for (let x = 1; x <= 10; x++) s.send({ n: x, good: !bad, code: bad ? 1 : 0, tookMs: 12 + x, ...(bad && { status: 302, to: '/login/', output: '302 Found' }) } satisfies TryStep);
      s.send({ n: bad ? 0 : 10, good: !bad, code: 0, tookMs: 0, over: true, ...(bad && { why: 'redirect' }) } satisfies TryStep);
    });
    handle('containers.holds', (i) => {
      const r = one(i);
      return { inside: r.name === 'mailer' ? 4_200_000 : 0, files: r.name === 'mailer' ? 12 : 0, some: r.name === 'mailer' ? ['/var/spool/mail/1'] : [], volumes: r.project ? [{ name: 'shop_data', target: '/data', size: 1.5e9, users: [r.name] }, { name: 'shop_shared', target: '/shared', size: 2e6, users: [r.name, 'shop-web', 'shop-api'] }] : [], sharing: [], running: r.status === 'running', addresses: r.name === 'shop-web' ? ['shop.example.com'] : [], kept: 0 };
    });
    handle('containers.remove', (i, c) => {
      const l = (i.targets as Row[]).map(one);
      c.confirm('Destroy', l.length === 1 ? l[0]!.name : `${l.length} containers`);
      c.fresh();
      return now('Remove', 'containers.remove', l[0]!.name, () => {
        rows = rows.filter((r) => !l.some((x) => x.id === r.id));
        gone = [...l.map((r) => ({ id: `g${r.id}`, engine: 'docker', name: r.name, project: undefined, plan: planOf(r), removed: i.volumes ?? [], kept: r.project ? ['shop_shared'] : [], at: ago(0), by: 'Robin Example' })), ...gone];
        tell();
        return l.map((r) => ({ name: r.name, removed: i.volumes ?? [], kept: r.project ? ['shop_shared'] : [] }));
      });
    });
    handle('containers.removed', () => gone);
    handle('containers.shell.open', (i, c) => {
      const r = one(i);
      if (r.name === 'portainer-agent' && !i.reason) throw fault('CTR-SHELL-REASON', 'This container has rights over the server, so a shell in it needs a reason.', { next: 'Enter why you need this shell.', data: { field: 'reason' } });
      c.confirm('Critical', r.name);
      c.fresh();
      return { door: 'shell-door' };
    });
    handle('containers.engine.look', (i) => ({
      system: 'Debian 13', choices: [{ kind: 'docker', source: 'https://download.docker.com/linux/debian' }, { kind: 'podman', version: '5.4.2' }].map((x) => (installed && x.kind === 'podman' ? { ...x, why: 'there' } : x)), older: [{ name: 'docker.io' }], memory: 2 ** 30, free: 8e9, need: 2 ** 30,
      usual: '172.17.0.0/16', used: ['172.17.0.0/16', ...(i.avoid ?? [])], range: i.avoid?.length ? '10.200.0.0/16' : '172.18.0.0/16', firewall: 'ufw', advice: 'podman', containers: [{ engine: 'docker', name: 'shop-web', status: 'running' }],
      ...(installed && { made: { kind: 'podman', at: ago(0), ready: true, packages: ['podman'], replaced: [] } }),
    }));
    handle('containers.engine.install', (i, c) => {
      const name = i.kind === 'docker' ? 'Docker' : 'Podman';
      c.confirm('Critical', name);
      c.fresh();
      return now(`Install ${name}`, 'containers.engine.install', 'Fetching the packages', () => { installed = true; return { kind: i.kind, version: '5.4.2', range: '172.18.0.0/16', packages: ['podman'], left: [] }; });
    });
    handle('containers.engine.remove', (_, c) => {
      c.confirm('Critical', 'Podman');
      c.fresh();
      return now('Remove Podman', 'containers.engine.remove', 'Stopping its containers', () => { installed = false; return { kind: 'podman', packages: ['podman'], left: [{ path: '/var/lib/containers' }] }; });
    });
  }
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
  stacks({ handle, stream, emit, job, server });
  things({ handle, stream, emit, job, server });
});
