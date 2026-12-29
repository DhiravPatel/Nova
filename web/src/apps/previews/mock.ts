import { defineMock, fault } from '@/mock';
import type { Border, Holder, Open, Port, Separation } from './types.ts';

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const door = (port: number, x: Partial<Port>): Port => ({
  port, addresses: ['127.0.0.1'], own: true, account: 'robin', hidden: false, id: 1000 + port, start: port, started: ago(3600), program: 'node', line: 'node server.js', certain: true,
  unit: { id: 'session:1', kind: 'session', name: '1' }, kind: { id: 'node', class: 'web' }, reach: 'inside', around: false, new: false, ...x,
});
const shop = { id: 'shop', name: 'shop' };

export default defineMock(({ handle, stream, server }) => {
  const ports: Port[] = [
    door(3000, { program: 'node', line: 'node node_modules/.bin/vite --port 3000', project: shop, new: true }),
    door(8000, { program: 'python3', line: 'python3 -m http.server', kind: { id: 'python', class: 'web' }, addresses: ['0.0.0.0'], reach: 'public' }),
    door(5432, { program: 'postgres', kind: { id: 'postgres', class: 'database' }, own: false, account: 'postgres', unit: { id: 'service:postgresql.service', kind: 'service', name: 'postgresql.service' }, closed: 'database' }),
    door(80, { program: 'nginx', kind: { id: 'web-server', class: 'web' }, own: false, account: 'root', addresses: ['0.0.0.0', '::'], reach: 'public', unit: { id: 'service:nginx.service', kind: 'service', name: 'nginx.service' } }),
    door(9000, { program: undefined, hidden: true, own: false, account: undefined, id: undefined, kind: { id: 'program', class: 'other' }, closed: 'foreign' }),
    door(8443, { program: 'nova', own: false, account: 'nova-web', unit: { id: 'nova', kind: 'nova', name: 'nova-web.service' }, kind: { id: 'program', class: 'other' }, closed: 'nova' }),
  ];
  const watchers = new Set<() => void>();
  stream('ports.watch', (input: { show?: string }, s) => {
    const send = () => {
      const l = ports.filter((p) => input.show === 'all' || p.own || p.project);
      s.send({ ports: l, others: ports.length - l.length, gate: 8444 });
    };
    watchers.add(send);
    send();
    return () => watchers.delete(send);
  });
  const separation: Separation = { kind: 'local-ports', ports: [8444], on: true, proven: false };
  let open: Open[] = [];
  let n = 0;
  handle('previews.separation', () => structuredClone(separation));
  handle('previews.border.start', () => ({ id: 'test', canary: 'canary-1', origin: 'http://127.0.0.1:8444', address: 'http://127.0.0.1:8444/.nova-gate/border/x' }));
  handle('previews.border.report', ({ results }): Border => {
    const b: Border = { at: ago(0), by: 'Robin Example', agent: 'test', desktop: 'http://localhost:8443', origin: 'http://127.0.0.1:8444', passed: !results.some((r: { crossed: boolean }) => r.crossed), results };
    separation.last = b;
    separation.proven = b.passed;
    if (!b.passed) separation.off = { reason: 'border', at: b.at, by: b.by };
    return b;
  });
  handle('previews.separation.set', ({ on }, ask) => {
    ask.confirm('Critical', 'previews');
    ask.fresh();
    separation.on = on;
    separation.off = on ? undefined : { reason: 'person', at: ago(0), by: 'Robin Example' };
    return separation;
  });
  handle('previews.open', ({ port, path = '/', where = 'window', name = 'local', replace }): Open => {
    if (!separation.proven) throw fault('PRV-BORDER-UNTESTED', 'The border between previews and NOVA has not been tested in this browser yet.');
    const other = open.find((o) => o.port !== port);
    if (other && !replace) throw fault('PRV-ONE-AT-A-TIME', `Port ${other.port} is open as a preview in this browser.`, { data: { port: other.port, id: other.id } });
    open = open.filter((o) => o.port === port);
    const o: Open = { id: `o${++n}`, address: `http://127.0.0.1:8444/.nova-gate/open/${n}`, origin: 'http://127.0.0.1:8444', port, path, where, name, kind: 'node', silent: false, at: ago(0) };
    open.push(o);
    return o;
  });
  handle('previews.list', () => (server.online ? open : []));
  handle('previews.close', ({ id }) => { open = open.filter((o) => o.id !== id); });
  handle('ports.holder', ({ port, project }): Holder => {
    const p = ports.find((x) => x.port === port);
    const base = { port, earlier: false, suggest: port + 1, setter: !!project };
    if (!p) return { ...base, state: 'free' };
    if (p.unit.kind === 'service') return { ...base, state: 'held', holder: p, can: 'system', notice: { message: `Port ${port} belongs to the web server.`, next: 'Use another port.' } };
    return { ...base, state: 'held', holder: p, can: p.own ? 'stop' : 'unknown', earlier: !!project && p.project?.id === project };
  });
  handle('ports.release', ({ port, name }, ask) => {
    ask.confirm('Disrupt', name);
    ports.splice(ports.findIndex((p) => p.port === port), 1);
    watchers.forEach((f) => f());
    return { state: 'ended', port: 'free', again: false };
  });
  handle('ports.move', () => ({}));
});
