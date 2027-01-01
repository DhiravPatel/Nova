import { defineMock, type MockStream } from '@/mock';
import type { Item, View } from './found/types.ts';
import type { Findings, Plan, Profile, Reach } from './reach/types.ts';

const thing = (kind: Item['kind'], name: string, place: string, more: Partial<Item> = {}): Item => ({ key: `${kind}:${place}:${name}`, kind, name, place, running: true, ports: [], certainty: 'sure', evidence: [], with: [], adopted: false, ignored: false, ...more });
const things = (): Item[] => [
  thing('projects', 'shop', '/var/www/shop', { about: 'nextjs', account: 'deploy', ports: [3000], evidence: [{ says: 'dependency', file: 'package.json', name: 'next' }, { says: 'site-port', name: 'shop.example.com', file: '/etc/nginx/sites-enabled/shop', port: 3000 }, { says: 'port-holder', name: 'shop', port: 3000 }], with: ['websites:/etc/nginx/sites-enabled/shop:shop.example.com', 'services:shop.service:shop'] }),
  thing('projects', 'notes', '/home/robin/notes', { about: 'python', certainty: 'likely', running: false, evidence: [{ says: 'file', file: 'main.py' }] }),
  thing('websites', 'old.example.com', '/etc/nginx/sites-enabled/old', { certainty: 'unsure', about: '127.0.0.1:9999', evidence: [{ says: 'port-silent', port: 9999, doubt: true }] }),
  thing('websites', 'shop.example.com', '/etc/nginx/sites-enabled/shop', { about: '127.0.0.1:3000', ports: [443] }),
  thing('containers', 'metrics', 'docker', { about: 'grafana/grafana:12', ports: [3001] }),
  thing('databases', 'postgresql', 'service', { about: 'postgres 16', ports: [5432] }),
  thing('services', 'shop', 'shop.service', { about: 'The shop', ports: [3000] }),
  thing('schedules', 'backup.sh', 'crontab:3', { about: '0 3 * * *' }),
];

export default defineMock(({ handle, stream }) => {
  let w = { choice: '', done: [] as string[], project: '', hidden: false, team: false, adopt: true };
  let items = things();
  const open = new Set<MockStream>();
  let seq = 0;
  const view = (): View => ({ seq: ++seq, done: true, partial: false, folders: 412, unread: [], clashes: [], missing: [], items });
  const change = (keys: string[], more: Partial<Item>) => { items = items.map((x) => (keys.includes(x.key) ? { ...x, ...more } : x)); open.forEach((s) => s.send(view())); };
  stream('ins.found.watch', (_, s) => {
    open.add(s);
    s.send(view());
    return () => open.delete(s);
  });
  handle('ins.found.again', () => { items = [...items]; open.forEach((s) => s.send(view())); return {}; });
  handle('ins.found.adopt', ({ key, with: along = [] }) => {
    const project = { id: 'prj1', name: 'shop' };
    change([key, ...along], { adopted: true, ...(key.startsWith('projects:') && { project }) });
    return { adopted: [key, ...along], project };
  });
  handle('ins.found.release', ({ key }) => { change([key], { adopted: false, project: undefined }); return { released: 1 }; });
  handle('ins.found.ignore', ({ key, on }) => { change([key], { ignored: on }); return {}; });
  handle('ins.welcome.get', () => w);
  handle('ins.welcome.set', (n) => (w = { ...w, ...n }));
  handle('ins.connection.get', () => ({
    mode: 'tunnel', address: '203.0.113.20', addresses: ['10.0.0.5'], hostName: 'web-1', sshPort: 2222, port: 8443, previews: 8444, account: 'robin',
    hostKeys: [{ kind: 'ED25519', fingerprint: 'SHA256:uNiVztksCsDhcc0u9e8BrsNfZPeQqW5+2Z1cQfX3n4I' }],
  }));
  handle('ins.doctor.run', ({ address }) => ({
    links: [
      ...(address ? [{ id: 'address', state: 'broken', finding: 'not-local', data: { port: 8443 } }] : []),
      { id: 'ssh', state: 'ok', finding: 'answers', data: { port: 2222 } },
      { id: 'forwarding', state: address ? 'broken' : 'ok', finding: address ? 'forbidden' : 'allowed', data: {} },
      { id: 'clock', state: 'warn', finding: 'not-compared', data: {} },
      { id: 'new', state: 'unknown', finding: 'thing', data: {} },
    ],
    first: address ? 'address' : '', broken: address ? 2 : 0,
  }));

  let n = 0;
  const reach: Reach = {
    now: 'tunnel', you: ['198.51.100.7'], active: null, opening: null, kept: [], history: [], v4: ['203.0.113.20'], v6: [], move: null,
    nets: [
      { name: 'wg0', up: true, addresses: ['10.8.0.1'], kind: 'wireguard', internet: false, devices: [], issues: false },
      { name: 'eth0', up: true, addresses: ['203.0.113.20'], kind: 'network', internet: true, devices: [], issues: false, problem: { code: 'INS-10-E2', message: 'This interface is reachable from the internet.', status: 409 } },
    ],
  };
  const origin = (p: Plan) => `https://${p.name || (p.mode === 'private' ? '10.8.0.1' : '203.0.113.20')}${p.port === 443 ? '' : `:${p.port}`}`;
  const end = (state: Profile['state']) => { if (reach.opening) reach.history = [{ ...reach.opening, state, endedAt: new Date().toISOString() }, ...reach.history]; reach.opening = null; };
  handle('ins.reach.get', () => ({ ...reach }));
  handle('ins.reach.check', (p): Findings => {
    const mine = p.who !== 'list' || p.allow.includes('198.51.100.7');
    return {
      hosts: [p.name], origin: origin(p), passkeys: p.mode !== 'number', people: [], offers: [],
      findings: [{ id: 'people', state: 'ok' }, { id: 'server', state: 'ok' }, { id: 'port', state: 'ok' }, mine ? { id: 'list', state: 'ok' } : { id: 'list', state: 'stops', problem: { code: 'INS-06-E3', message: 'This list does not include the address you are using now.', status: 409 } }],
    };
  });
  handle('ins.reach.begin', ({ without, ...p }, { confirm }) => {
    confirm('Critical', without ? 'without my address' : p.name || (p.mode === 'private' ? p.card : 'public'));
    reach.opening = { ...p, id: `w${++n}`, state: 'ready', hosts: [p.name], origin: origin(p), by: 'Robin', at: new Date().toISOString(), seen: false };
    return reach;
  });
  handle('ins.reach.try', () => { if (reach.opening) { reach.opening = { ...reach.opening, state: 'trying' }; reach.left = 120; } return reach; });
  handle('ins.reach.stop', () => { end('closed'); return reach; });
  handle('ins.reach.confirm', () => { if (reach.opening) reach.active = { ...reach.opening, state: 'active' }; reach.opening = null; return reach; });
  handle('ins.reach.restore', ({ id, address }, { confirm }) => {
    confirm('Critical', address);
    const p = reach.history.find((x) => x.id === id);
    if (p) { reach.history = reach.history.filter((x) => x !== p); reach.opening = { ...p, state: 'ready' }; }
    return reach;
  });
  handle('ins.reach.close', ({ id, address }, { confirm }) => { confirm('Critical', address); reach.kept = reach.kept.filter((x) => x.id !== id); return reach; });
  handle('ins.reach.tunnel', ({ sure }, { confirm }) => {
    confirm('Critical', sure ? 'close this address' : 'tunnel');
    if (reach.active) reach.history = [{ ...reach.active, state: 'closed', endedAt: new Date().toISOString() }, ...reach.history];
    reach.active = null;
    return reach;
  });
  handle('ins.reach.remind', () => ({ people: [] }));
});
