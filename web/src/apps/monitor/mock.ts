import { defineMock, fault } from '@/mock';
import type { Disk, Program, Unit } from './types.ts';

const GB = 2 ** 30;
/** An invented server with four cores and 8 GB, for the look of the application and for tests. */
export default defineMock(({ handle, stream, emit }) => {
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
    program(2001, 1, 'bash', 'u:1000', 'robin', 0, 5, '-bash', { file: '/usr/bin/bash', read: 0, write: 0 }), program(2044, 2001, 'python3', 'u:1000', 'robin', 3.2, 180, 'python3 import.py orders.csv', { file: '/usr/bin/python3.12', read: 120_000, write: 48_000 }),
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
