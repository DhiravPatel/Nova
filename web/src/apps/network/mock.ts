import { defineMock, fault } from '@/mock';
import type { Group, Overview, Path, Row, Talks, Tested, TestIn, View } from './types.ts';

const unit = (name: string) => ({ id: `service:${name}.service`, kind: 'service', name: `${name}.service` });
const row = (x: Partial<Row>): Row => ({
  direction: 'in', door: 443, other: '203.0.113.50', inner: false, account: 'www-data', id: 900, start: 1, program: 'nginx', unit: unit('nginx'), count: 12, open: 12, opening: 0, closing: 0, left: 0,
  received: 2_400_000, sent: 88_000_000, sinceMs: 3_600_000, exact: true, idleMs: 200, title: 'Web server', world: true, ...x,
});
const sum = (key: string, title: string, rows: Row[], x: Partial<Group> = {}): Group => {
  const add = (f: (r: Row) => number) => rows.reduce((n, r) => n + f(r), 0);
  return {
    key, title, count: add((r) => r.count), incoming: add((r) => (r.direction === 'in' ? r.count : 0)), outgoing: add((r) => (r.direction === 'out' ? r.count : 0)), closing: add((r) => r.closing), left: add((r) => r.left),
    others: rows.length, received: add((r) => r.received), sent: add((r) => r.sent), sinceMs: Math.max(...rows.map((r) => r.sinceMs)), forgets: add((r) => r.left) >= 20, rows, more: 0, ...x,
  };
};

export const worked = (host: string, port: number): View => ({
  host, port, works: true, step: '', why: '', tookMs: 84, servers: [{ server: '127.0.0.53', addresses: ['198.51.100.7'] }], addresses: [{ address: '198.51.100.7', from: '10.0.0.5', card: 'eth0', echoMs: 0, door: 'open', tookMs: 12 }],
  certificate: { names: [host], issuer: 'Example CA', end: new Date(Date.now() + 60 * 86_400_000).toISOString(), days: 60 },
  links: [{ step: 'name', state: 'good', tookMs: 4 }, { step: 'way', state: 'note', why: 'no-echo', tookMs: 0 }, { step: 'door', state: 'good', tookMs: 12 }, { step: 'tls', state: 'good', tookMs: 30 }, { step: 'service', state: 'good', tookMs: 38, status: 200 }],
});
export const failed = (host: string, port: number, step: string, why: string): View => {
  const w = worked(host, port);
  const at = w.links.findIndex((l) => l.step === step);
  return { ...w, works: false, step, why, certificate: undefined, addresses: step === 'name' ? [] : w.addresses.map((a) => ({ ...a, door: step === 'door' ? why : a.door })), links: [...w.links.slice(0, at), { step, state: 'bad', why, tookMs: 4000 }] };
};

export default defineMock(({ handle, stream, server }) => {
  const at = new Date(Date.now() - 5000).toISOString();
  const path: Path = { at, v4: { state: 'works', ms: 4, from: '10.0.0.5' }, v6: { state: 'no-way', ms: 0 }, inward6: 'unknown', v4Seen: ['203.0.113.7'], v6Seen: [], behind: true, asked: true };
  const overview: Overview = {
    host: 'box', folded: 1, servers: ['127.0.0.53'], search: [], provider: 'Amazon Web Services', path,
    addresses: [
      { address: '203.0.113.7', family: 4, use: 'outside', inner: '10.0.0.5', changes: 'maybe', nova: true },
      { address: '10.0.0.5', bits: 24, card: 'eth0', family: 4, use: 'private', nova: false },
    ],
    cards: [{ name: 'eth0', kind: 'network', up: true, internet: true, devices: [], speedMb: 0, mtu: 9001, hardware: '02:00:00:00:00:01', received: 8_100_000_000, sent: 3_200_000_000, errors: 0, gateway4: '10.0.0.1', addresses: [{ address: '10.0.0.5', bits: 24, given: true, passing: false }] }],
    hints: [{ id: 'address-changes', tone: 'warning', data: { address: '203.0.113.7', provider: 'Amazon Web Services' } }, { id: 'behind', tone: 'info', data: { public: '203.0.113.7', private: '10.0.0.5' } }],
  };
  handle('network.path', () => path);
  handle('network.get', ({ show }) => (show === 'all' ? { ...overview, folded: 0, cards: [...overview.cards, { ...overview.cards[0]!, name: 'docker0', kind: 'containers', internet: false, gateway4: undefined }] } : overview));
  handle('network.places', () => ({ containers: [{ id: 'c1', name: 'shop-web', project: 'shop' }, { id: 'c2', name: 'grafana' }] }));
  let left = 10;
  handle('network.test', (i: TestIn): Tested => {
    if (left === 0) throw fault('NET-MANY', 'These are many tests in a short time.', { status: 429, next: 'Wait a minute. The limit keeps this server from being used against others.' });
    left--;
    const m = /^(?:https?:\/\/)?(.*?)(?::(\d+))?(?:\/.*)?$/.exec(i.target)!;
    const host = m[1]!, port = i.port ?? Number(m[2] ?? 443);
    const base = { from: i.from, networks: [], names: [], left };
    if (host.startsWith('169.254.')) throw fault('NET-TARGET', 'This target may not be tested.', { status: 422, next: 'Choose another target.' });
    if (host.startsWith('db.')) return { ...base, server: failed(host, port, 'door', 'silent'), again: true };
    if (i.from !== 'server') return { ...base, name: 'shop-web', networks: ['shop_default'], server: worked(host, port), container: failed(host, port, 'name', 'missing'), compare: 'names', again: false };
    return { ...base, server: worked(host, port), again: true, notice: { code: 'NET-02-E1', status: 200, message: 'This target does not answer this kind of test, which is normal.', next: 'The door is tested directly.' } };
  });
  handle('network.test.long', (i: TestIn) => {
    const end = { id: 'long-1', state: 'succeeded' as const, done: 60, result: { host: i.target, port: 443, tries: 60, failed: 2, fastMs: 9, middleMs: 12, slowMs: 340, missed: [{ at, step: 'door', why: 'silent' }, { at: new Date().toISOString(), step: 'name', why: 'no-answer' }] } };
    const job = server.job({ id: 'long-1', kind: 'network.test', title: `Test the connection to ${i.target} for ten minutes`, state: 'running', total: 60, done: 1, canStop: true });
    if (!server.delayMs) return server.job(end); // a test has no shell that follows jobs
    setTimeout(() => server.job(end), 4000);
    return job;
  });
  const shop = sum('shop', 'shop', [
    row({ direction: 'out', door: 5432, other: '198.51.100.20', name: 'old-db.example.com', program: 'node', title: 'Node.js application', project: 'shop', id: 1200, account: 'robin', count: 24, open: 1, left: 23 }),
    row({ door: 3000, other: '104.16.0.9', owner: 'Cloudflare', program: 'node', title: 'Node.js application', project: 'shop', id: 1200, account: 'robin' }),
  ], { kind: 'project' });
  const web = sum('', '', [row({}), row({ other: '2001:db8::9', count: 3, open: 3 })], { kind: 'project' });
  stream('network.talks.watch', (i: { inner?: boolean; search?: string; group?: string }, s) => {
    const all: Talks = { seq: 1, total: 51, inner: i.inner ? 0 : 9, closing: 0, left: 23, groups: [shop, web], more: 0, shields: ['Cloudflare'], singles: [], found: 0 };
    if (i.search) {
      const singles = [...shop.rows, ...web.rows].filter((r) => `${r.other} ${r.name ?? ''} ${r.door} ${r.title}`.toLowerCase().includes(i.search!.toLowerCase())).map((r) => ({ ...r, count: 1, local: '10.0.0.5:443', port: 50_000, state: r.left ? 'left' : 'open' }));
      Object.assign(all, { singles, found: singles.length });
    }
    if (i.group === 'door') all.groups = [sum('in443', '443', web.rows, { kind: 'in', door: 443 })];
    s.send(all);
  });
});
