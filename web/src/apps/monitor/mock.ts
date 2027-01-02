import { defineMock, fault } from '@/mock';
import type { Answer, Change, Check, CheckRow, Disk, Program, Share, Unit } from './types.ts';

const GB = 2 ** 30;
const MB = 2 ** 20;
const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();

/** The explaining pages of the same invented server (MON-05 to MON-14). */
const explain = defineMock(({ handle, server }) => {
  const part = (kind: string, id: string, name: string, value: number): Share => ({ id, name, kind, object: { kind, id, name }, value });
  const shop: Share = { ...part('project', 'shop', 'shop', 2150 * MB), parts: [part('container', 'docker/shop-db', 'shop-db', 1240 * MB), part('container', 'docker/shop-web', 'shop-web', 910 * MB)] };
  const none: Share = { ...part('none', '', '', 524 * MB), object: {} as Share['object'] /* Core leaves out what is empty */, parts: [part('session', 'u:1000', 'robin', 264 * MB), part('service', 'docker.service', 'docker.service', 118 * MB), { ...part('rest', '', '', 142 * MB) }] };
  handle('mon.memory', ({ view }) => ({
    parts: { total: 8 * GB, available: 4.4 * GB, used: 3.6 * GB, cache: 2.6 * GB, free: 1.9 * GB, kernel: 0.3 * GB, shared: 0.1 * GB, swapTotal: 2 * GB, swapUsed: 0.2 * GB }, waits: 0.3, waitsAll: 0, tight: false, view: view || 'project', swap: 'harmless',
    shares: view === 'kind' ? [part('container', 'container', '', 2150 * MB), part('session', 'session', '', 264 * MB), part('service', 'service', '', 171 * MB)]
      : view === 'program' ? [{ ...part('program', 'c:db/postgres', 'postgres', 1240 * MB), parts: [part('container', 'docker/shop-db', 'shop-db', 0)] }, { ...part('program', 'c:web/node', 'node', 910 * MB), parts: [part('container', 'docker/shop-web', 'shop-web', 0)] }] : [shop, none],
    stops: [{ at: ago(1900), victim: 'node', object: { kind: 'container', id: 'docker/shop-web', name: 'shop-web', project: 'shop' }, largest: 'shop-db', limit: false, notice: { code: 'MON-05-E1', message: 'At 03:12 the system stopped "node", because memory was used up.' } }],
    growth: [{ name: 'shop-web', object: { kind: 'container', id: 'docker/shop-web', name: 'shop-web' }, perDay: 120 * MB, now: 910 * MB, day: ago(-9 * 1440), days: 9 }],
    advice: [{ kind: 'limit', object: { kind: 'container', id: 'docker/shop-db', name: 'shop-db' }, value: 1240 * MB }],
  }));
  handle('mon.disk', ({ for: of }) => ({
    for: of || 'disk', waits: 31, slow: true, work: [{ kind: 'backup', title: 'Back up every night' }], causes: [part('container', 'docker/shop-db', 'shop-db', 9e6), part('service', 'docker.service', 'docker.service', 4e5)],
    disks: [{ name: 'vda', kind: 'virtual', model: 'Cloud volume', size: 60 * GB, read: 2.1e6, write: 7.3e6, ops: 3000, wait: 24, queue: 8.2, busy: 99, limit: { kind: 'gp3', ops: 3000, bytes: 125e6 }, brake: 'ops', brakeAt: 3000, sure: true }],
    shares: of === 'program' ? [part('service', 'docker.service', 'docker.service', 4e5)] : of === 'project' ? [{ ...shop, value: 9e6, parts: [] }] : [],
    notice: of === 'program' ? { code: 'MON-06-E1', message: 'This system does not record this for single programs.', next: 'Values for each service are shown instead.' } : undefined,
  }));
  handle('mon.network', ({ period }) => {
    const live = !period || period === 'live';
    const k = live ? 1 : 86_400;
    return {
      period: period || 'live', from: live ? undefined : ago(1440), kinds: { internet: { in: 6e4 * k, out: 9e4 * k }, private: { in: 2e3 * k, out: 1e3 * k }, inside: { in: 4e5 * k, out: 4e5 * k } }, before: live ? {} : { internet: { in: 5e4 * k, out: 8e4 * k } },
      shares: [{ ...shop, value: 1.2e5 * k, in: 5e4 * k, out: 7e4 * k, parts: [] }, { ...none, value: 1e4 * k, in: 5e3 * k, out: 5e3 * k, parts: [] }], unassigned: 12, notice: { code: 'MON-07-E1', message: '12 percent of the traffic could not be assigned.' }, estimate: 240e9, work: [],
      backups: live ? [] : [{ at: ago(700), name: 'backup.finished', object: { kind: 'backup-plan', id: 'p', name: 'Every night' } }],
    };
  });
  let assigned: string[] = [];
  handle('mon.use', ({ period, shared }) => {
    const row = { read: 9e9, write: 4e9, in: 2e9, out: 8e9, peakAt: ago(3000) };
    return {
      period: period || 'week', shared: shared || 'separate', from: ago(7 * 1440), until: ago(0), unassigned: 8, notice: { code: 'MON-08-E1', message: '8 percent belongs to no project.' },
      list: [
        { kind: 'project', id: 'shop', name: 'shop', cpu: 81_000, memory: 1.9 * GB, cpuShare: 71, memoryShare: 62, cpuTrend: 22, memoryTrend: -2, peakMemory: 2.6 * GB, peakCpu: 190, disk: 4.2 * GB, diskMore: 0.6 * GB, diskAt: ago(300), ...row },
        { kind: 'shared', id: 'x', name: 'postgresql', projects: ['shop', 'blog'], cpu: 9000, memory: 0.4 * GB, cpuShare: 8, memoryShare: 13, peakMemory: 0.5 * GB, peakCpu: 40, ...row }, { kind: 'none', cpu: 7000, memory: 0.3 * GB, cpuShare: 6, memoryShare: 10, peakMemory: 0.4 * GB, peakCpu: 20, ...row },
      ],
      loose: [{ unit: 'service/mailer', kind: 'service', name: 'mailer', cpu: 7000, memory: 0.3 * GB, projects: assigned }],
    };
  });
  handle('mon.space.count', () => server.job({ id: 'space', kind: 'mon.space', title: 'Count the space of projects', state: 'succeeded', result: { projects: 1, missed: 0 } }));
  handle('mon.use.assign', ({ projects }: { projects: string[] }) => void (assigned = projects));
  let warn = { unit: 'minutes', value: 30 };
  handle('mon.cloud', () => ({ shown: true, provider: 'Amazon', machine: 't3.small', allowance: true, base: 20, credit: 34, leftMinutes: 94, brakeAt: ago(-94), estimated: true, unlimited: false, maybeUnlimited: true, stolen: 0.4, brakes: [], warn, quietHour: 3, notice: { code: 'MON-09-E1', message: 'The credit is not visible without the cloud link.' } }));
  handle('mon.cloud.warn', (i: typeof warn) => (warn = i));

  const answer = (ms: number, more: Partial<Answer> = {}): Answer => ({ at: ago(1), ok: true, status: 200, name: 4, connect: 9, encrypt: 21, wait: ms - 38, read: 4, total: ms, ends: ago(-61 * 1440), ...more });
  const check = (c: Partial<CheckRow> & Pick<CheckRow, 'id' | 'name' | 'target'>): CheckRow => ({ kind: 'web', port: 0, expect: '', everySeconds: 60, project: 'shop', inner: false, paused: false, from: 'here', state: 'up', since: ago(9000), last: answer(120), recent: Array.from({ length: 40 }, (_, i) => 100 + 30 * Math.sin(i / 3)), may: true, ...c });
  let list = [
    check({ id: 'k1', name: 'Shop', target: 'https://shop.example.org/' }),
    check({ id: 'k2', name: 'Blog', target: 'https://blog.example.org/', state: 'down', since: ago(12), last: answer(40, { ok: false, reason: 'robots', status: 403 }), recent: [90, 95, -1, -1], notice: { code: 'MON-13-E1', message: 'The page answers people but refuses this check.', next: 'The usual cause is a protection against robots.' } }),
  ];
  let gone: CheckRow[] = [];
  const one = (id: string) => {
    const c = list.find((x) => x.id === id);
    if (!c) throw fault('NOT-FOUND', 'This does not exist any more.', { status: 404 });
    return c;
  };
  handle('mon.checks', () => ({ list, suggestions: [{ name: 'api.example.org', target: 'https://api.example.org/', project: 'shop' }].filter((s) => !list.some((c) => c.target === s.target)), most: 100, network: false, mayInner: true }));
  handle('mon.check.get', ({ id }) => ({
    ...one(id), period: { percent: 99.91, downMs: 540_000, gapMs: 0 }, months: [{ month: '2026-12', percent: 99.91, downMs: 540_000, gapMs: 3_600_000 }, { month: '2026-11', percent: 100, downMs: 0, gapMs: 0 }],
    hours: Array.from({ length: 48 }, (_, i) => [Date.now() - (48 - i) * 3_600_000, 4, 9, 21, i === 30 ? -1 : 80, 4, 300].map((v, j) => (i === 30 && j ? -1 : v))), failures: [{ began: ago(1100), ended: ago(1091), reason: 'timeout' }, { began: ago(9000), ended: ago(8990), reason: 'status', status: 502 }],
  }));
  const known = (c: Check) => {
    if (c.kind === 'web' && !/^https?:\/\/[^/]+\.[^/]+/.test(c.target)) throw fault('INVALID', 'Enter a complete address, such as https://shop.example.org/.', { status: 400, data: { field: 'target' } });
  };
  handle('mon.check.try', (c: Check) => {
    known(c);
    return c.target.includes('private') ? answer(20, { ok: false, reason: 'sign-in', status: 401 }) : answer(131);
  });
  handle('mon.check.save', (c: Check) => {
    known(c);
    const next = check({ ...c, id: c.id || `k${list.length + 1}`, name: c.name || c.target, state: 'new', recent: [], last: undefined });
    list = c.id ? list.map((x) => (x.id === c.id ? next : x)) : [...list, next];
    return next;
  });
  handle('mon.check.run', ({ id }) => one(id).last);
  handle('mon.check.pause', ({ id, paused }) => {
    one(id);
    list = list.map((c) => (c.id === id ? { ...c, paused, state: paused ? 'paused' : 'up' } : c));
  });
  handle('mon.check.remove', ({ id }) => {
    gone = [...gone, one(id)];
    list = list.filter((c) => c.id !== id);
  });
  handle('mon.check.restore', ({ id }) => void (list = [...list, ...gone.filter((c) => c.id === id)]));

  const change = (min: number, kind: string, name: string, title: string, o: Partial<Change['object']>, more: Partial<Change> = {}): Change => ({ at: ago(min), count: 1, kind, name, title, object: { kind: '', id: '', name: '', ...o }, source: 'nova', small: false, near: false, ...more });
  handle('mon.changes', ({ around, show, all }: { around: string; show: string[]; all: boolean }) => {
    const off = around ? (Date.now() - Date.parse(around)) / 60_000 : 0;
    const l = [
      change(off + 4, 'release', 'deployment.switched', 'A new release went live', { kind: 'app', id: 'shop', name: 'shop' }, { by: 'Robin', near: true }),
      change(off + 22, 'package', 'outside.packages', 'Packages were changed in a terminal', { kind: 'package', id: 'openssl', name: 'openssl' }, { source: 'outside', count: 3, more: ['libssl3', 'curl'] }),
      change(off + 40, 'setting', 'settings.set', 'Change settings', { kind: 'setting', id: 'x', name: 'Name of the server' }, { source: 'audit', by: 'Robin' }),
      change(off + 45, 'run', 'run.finished', 'A schedule ran', { kind: 'schedule', id: 's', name: 'Tidy up' }, { small: true }),
    ].filter((c) => (!show?.length || show.includes(c.kind)));
    const list = all ? l : l.filter((c) => !c.small);
    return { around: around || ago(0), from: ago(off + 60), until: ago(Math.max(0, off - 10)), list, small: l.length - list.length, hidden: false, notice: list.length ? undefined : { code: 'MON-14-E1', message: 'Nothing was changed in the hour before.' } };
  });
});

/** An invented server with four cores and 8 GB, for the look of the application and for tests. */
export default defineMock((api) => {
  const { handle, stream, emit } = api;
  explain(api);
  const wave = (at: number, period: number, phase = 0) => (Math.sin((at / period) * 2 * Math.PI + phase) + 1) / 2;
  const value = (n: string, at: number): number | null => {
    const day = wave(at, 86_400_000, 1);
    switch (n) {
      case 'cpu': return 8 + 30 * day + 12 * wave(at, 1_700_000) + 6 * wave(at, 41_000);
      case 'mem.used': return (3.4 + 0.8 * day + 0.2 * wave(at, 900_000)) * GB;
      case 'mem.cache': return 2.6 * GB;
      case 'press.cpu': return 3 * day + 2 * wave(at, 700_000);
      case 'press.mem': return 0.4 * wave(at, 1_100_000);
      case 'press.io': return 4 * wave(at, 2_300_000);
      case 'disk.read': return 9e5 * wave(at, 1_300_000) * day;
      case 'disk.write': return 2.1e6 * wave(at, 800_000) + 1e5;
      case 'net.in': return 1.4e6 * day * wave(at, 600_000) + 6e4;
      case 'net.out': return 3.2e6 * day * wave(at, 500_000, 1) + 9e4;
      case 'load': return 0.4 + 1.5 * day;
      case 'fs:/': return 61;
      case 'fs:/srv': return 74 + 8 * wave(at, 30 * 86_400_000);
      default: return 0;
    }
  };
  const fixed = ['cpu', 'mem.used', 'mem.cache', 'press.cpu', 'press.mem', 'press.io', 'disk.read', 'disk.write', 'net.in', 'net.out', 'load'];
  const values = (at: number) => Object.fromEntries(fixed.map((n) => [n, value(n, at)]));
  const disk = (mount: string, total: number, used: number): Disk => ({ device: '/dev/vda1', mount, type: 'ext4', total: total * GB, used: used * GB, free: (total - used) * GB, readOnly: false });
  const unit = (id: string, kind: string, name: string, cpu: number, mb: number, more: Partial<Unit> = {}): Unit => ({ id, kind, name, cpu, memory: mb * 2 ** 20, read: 0, write: 0, ...more });
  const units = [
    unit('c:web', 'container', 'shop-web', 22.4, 910, { project: 'shop', projectName: 'shop' }), unit('c:db', 'container', 'shop-db', 9.1, 1240, { project: 'shop', projectName: 'shop' }),
    unit('s:nginx', 'service', 'nginx.service', 1.8, 42), unit('s:docker', 'service', 'docker.service', 0.9, 118), unit('s:ssh', 'service', 'ssh.service', 0, 11), unit('u:1000', 'session', 'robin', 3.2, 264), unit('sys', 'system', '', 0.3, 31), unit('nova', 'nova', 'NOVA', 0.6, 58),
  ];
  const started = Date.now() - 6 * 86_400_000;
  const program = (id: number, parent: number, name: string, group: string, account: string, cpu: number, mb: number, line = `/usr/bin/${name}`, more: Partial<Program> = {}): Program => ({
    id, start: id * 100, parent, name, line, uid: account === 'robin' ? 1000 : 0, account, state: cpu > 5 ? 'running' : 'sleeping', threads: 1 + (id % 7), nice: 0, cpu, memory: mb * 2 ** 20, read: -1, write: -1,
    started: new Date(started + id * 1000).toISOString(), group, vital: false, ...more,
  });
  let list = [
    program(1, 0, 'systemd', 'sys', 'root', 0, 12, '/sbin/init', { vital: true }), program(402, 1, 'sshd', 's:ssh', 'root', 0, 6, 'sshd: /usr/sbin/sshd -D', { vital: true }), program(610, 1, 'dockerd', 's:docker', 'root', 0.9, 96, '/usr/bin/dockerd -H fd://'),
    program(811, 1, 'nginx', 's:nginx', 'root', 0, 9, 'nginx: master process /usr/sbin/nginx'), program(812, 811, 'nginx', 's:nginx', 'www-data', 1.8, 33, 'nginx: worker process'),
    program(1201, 610, 'node', 'c:web', 'root', 22.4, 910, 'node server.js --token=•••'), program(1302, 610, 'postgres', 'c:db', 'root', 9.1, 1240, 'postgres'),
    program(2001, 1, 'bash', 'u:1000', 'robin', 0, 5, '-bash', { file: '/usr/bin/bash', read: 0, write: 0 }), program(2044, 2001, 'python3', 'u:1000', 'robin', 3.2, 180, 'python3 import.py orders.csv', { file: '/usr/bin/python3.12', read: 120_000, write: 48_000, connections: 2 }),
    program(2050, 2001, 'vim', 'u:1000', 'robin', 0, 24, 'vim notes.md', { file: '/usr/bin/vim.basic', read: 0, write: 0 }),
  ];
  const machine = { cores: 4, memory: 8 * GB, swap: 2 * GB, pressure: true, groups: true, simulated: false };
  handle('mon.health', () => ({
    state: 'ok', reason: '', value: 0, object: { kind: '', id: '', name: '' }, since: new Date(started).toISOString(), at: new Date().toISOString(), values: values(Date.now()), usual: { cpu: 58, 'mem.used': 5.1 * GB }, learning: 0,
    machine, uptimeMs: Date.now() - started, disks: [disk('/', 60, 36.6), disk('/srv', 250, 195)], top: units.toSorted((a, b) => b.memory - a.memory).slice(0, 5), intervalMs: 5000,
  }));
  stream('mon.live', (_, s) => {
    const send = () => s.send({ seq: Date.now(), at: new Date().toISOString(), values: values(Date.now()), state: 'ok' });
    send();
    const t = setInterval(send, 2000);
    return () => clearInterval(t);
  });
  const marks = () => [
    { at: new Date(Date.now() - 5 * 3_600_000).toISOString(), name: 'container.state-changed', object: { kind: 'container', id: 'c:web', name: 'shop-web' }, by: 'Robin', detail: 'restarted' },
    { at: new Date(Date.now() - 19 * 3_600_000).toISOString(), name: 'setting.changed', object: { kind: 'setting', id: 'x', name: 'Name of the server' }, by: 'Robin' },
    { at: new Date(started).toISOString(), name: 'server.started', object: { kind: 'server', id: 'server', name: '' } },
  ];
  handle('mon.marks', marks);
  handle('mon.history', ({ series, from, to, points, compare }: { series: string[]; from: string; to: string; points: number; compare?: boolean }) => {
    const [a, b] = [Date.parse(from), Date.parse(to)];
    const step = Math.max(5000, (b - a) / points);
    const off = [a + (b - a) * 0.62, a + (b - a) * 0.66]; // the server was off for a while
    const rows = (n: string, shift: number) => Array.from({ length: Math.floor((b - a) / step) }, (_, i) => {
      const at = a + i * step;
      if (at > off[0]! && at < off[1]! && !shift) return [at, null, null, null];
      const v = value(n, at - shift)!;
      return [at, v * 0.86, v, n.startsWith('fs:') ? v : Math.min(v * (1.12 + (i % 61 === 7 ? 0.9 : 0)), n === 'cpu' ? 100 : Infinity)];
    });
    return {
      stepMs: step, began: new Date(started).toISOString(), series: Object.fromEntries(series.map((n) => [n, rows(n, 0)])), before: compare ? Object.fromEntries(series.map((n) => [n, rows(n, b - a)])) : undefined,
      marks: marks().filter((m) => Date.parse(m.at) >= a && Date.parse(m.at) < b),
    };
  });
  stream('mon.programs', ({ show }: { show: string }, s) => {
    let seq = 0;
    let before = new Map<number, Program>();
    const send = () => {
      const now = list.filter((p) => show === 'all' || p.account === 'robin');
      const at = Date.now();
      s.send({
        seq: ++seq, kind: seq === 1 ? 'all' : 'change', at: new Date(at).toISOString(), total: list.length, cores: 4, memory: machine.memory,
        programs: now.filter((p) => before.get(p.id) !== p), gone: [...before.keys()].filter((id) => !now.some((p) => p.id === id)),
        values: now.filter((p) => p.cpu > 1).map((p) => [p.id, Math.round(p.cpu * (0.8 + 0.4 * wave(at, 17_000, p.id)) * 10) / 10, p.memory, p.read, p.write, p.threads]), units: units.filter((u) => now.some((p) => p.group === u.id)),
      });
      before = new Map(now.map((p) => [p.id, p]));
    };
    send();
    const t = setInterval(send, 2000);
    return () => clearInterval(t);
  });
  const find = (id: number, start: number) => {
    const p = list.find((x) => x.id === id && x.start === start);
    if (!p) throw fault('MON-03-E1', 'This program has just ended.', { status: 404 });
    return p;
  };
  handle('mon.program.end', ({ id, start, name, how }, c) => {
    const p = find(id, start);
    c.confirm('Disrupt', name);
    if (how === 'pause') list = list.map((x) => (x === p ? { ...x, state: 'stopped' } : x));
    else {
      list = list.filter((x) => x !== p);
      emit('process.ended', { kind: 'program', id: String(id), name });
    }
    return { state: how === 'pause' ? 'paused' : 'ended', count: 1, left: 0 };
  });
  handle('mon.program.priority', ({ id, start, how }) => {
    const p = find(id, start);
    list = list.map((x) => (x === p ? { ...x, state: how === 'continue' ? 'sleeping' : x.state, nice: how === 'lower' ? 10 : how === 'normal' ? 0 : x.nice } : x));
    return { state: how === 'continue' ? 'running' : how === 'lower' ? 'lowered' : 'normal', count: 1, left: 0 };
  });
});
