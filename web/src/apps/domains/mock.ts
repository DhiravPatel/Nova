import { defineMock, fault } from '@/mock';
import type { Address, Authority, Certificate, Dns, FoundSite, Overview, Period, Redirect, Route, Server, Target, Targets, Token, Traffic, Version } from './types.ts';

const HOUR = 3_600_000;
const at = (hours: number) => new Date(Date.now() + hours * HOUR).toISOString();
const own = '198.51.100.4';
const other = '203.0.113.9';

const targets: Targets = {
  releases: [{ app: 'app1', env: 'production', name: 'shop', label: 'Production', style: 'node', live: true, project: 'shop', projectName: 'shop', suggest: 'shop.example' }, { app: 'app1', env: 'test', name: 'shop', label: 'Test', style: 'node', live: false, project: 'shop', projectName: 'shop' }],
  apps: [
    { project: 'shop', projectName: 'shop', service: 'web', port: 3000, running: true, suggest: 'shop.example' }, { project: 'shop', projectName: 'shop', service: 'api', port: 4000, running: false },
    { project: 'website1', projectName: 'website', service: 'web', port: 5173, running: true },
  ],
  containers: [{ name: 'grafana', ports: [3000] }, { name: 'worker', ports: [] }], ports: [{ port: 3000, program: 'node', project: 'shop' }, { port: 8090, program: 'grafana' }], folders: ['/srv/www', '/home/robin/projects/website/dist'],
};
const label = (x: Target) => ({ app: `${x.service} of ${x.project}`, container: `${x.container}:${x.port}`, port: `Port ${x.port}`, folder: x.folder, redirect: x.to, release: targets.releases.filter((r) => r.app === x.app && r.env === x.env).map((r) => `${r.name}: ${r.label}`)[0], closed: 'Closed (410)', last: x.title })[x.kind] ?? '';
const seen = (x: Target): Route['seen'] => (x.kind === 'release' && x.env === 'test' ? { label: label(x), state: 'unknown', project: 'shop', projectName: 'shop', notice: 'empty' } : x.kind === 'app' && x.service === 'api' ? { label: label(x), address: '127.0.0.1:3001', state: 'silent', project: 'shop', projectName: 'shop' } : { label: label(x), address: '127.0.0.1:3000', state: 'answers', ...(x.kind === 'app' && { project: x.project, projectName: x.project === 'website1' ? 'website' : x.project }) });
const route = (path: string, target: Target, strip = false): Route => ({ id: `r${path}`, path, strip, target, weight: 1, seen: seen(target), more: [] });
const web: Target = { kind: 'app', project: 'shop', service: 'web' };

const certificate = (names: string[], more: Partial<Certificate> = {}): Certificate => ({ id: `c-${names[0]}`, names, authority: 'Let’s Encrypt', method: 'web', start: at(-24 * 20), end: at(24 * 70), state: 'valid', next: at(24 * 40), attempts: 0, own: false, former: { id: 'old', end: at(24 * 12) }, ...more });
const base = (name: string, more: Partial<Address> = {}): Address => ({
  id: name.split('.')[0]!, name, shown: name, names: [name], toMain: false, project: '', projectName: '', state: 'works', target: 'web of shop', routes: [route('/', web)], redirects: 0, certificate: certificate([name]),
  protection: { kind: 'none', roles: [], people: [], open: [], passName: false, tokens: 0 }, record: true, notice: 'none', traffic: { requests: 4210, failed: 0, series: Array.from({ length: 24 }, (_, i) => Math.round(120 + 100 * Math.sin((i - 6) / 4) + (i % 5) * 9)) }, at: at(-24 * 30), by: 'Robin Example', ...more,
});
const look = (real: string[], world: string[], ttl = 2400): Dns['look'] => ({
  zone: 'example', servers: ['ns1.provider.example'], provider: 'Example DNS', allowed: [], shield: '',
  real: [{ server: 'ns1.provider.example', where: '', v4: real, v6: [], ttl: 3600, missing: !real.length }],
  world: ['Cloudflare', 'Google', 'Quad9'].map((where, i) => ({ server: `192.0.2.${i + 1}`, where, v4: world, v6: [], ttl, missing: !world.length, ...(i === 2 && { failed: 'timeout' }) })),
});
/** The states of a record in the domain, by name. */
export const dnsOf = (name: string, state: Dns['state']): Dns => {
  const d: Dns = { state, self: { v4: [own], v6: [], behind: false }, at: at(0), provider: { name: 'Example DNS', help: 'Open “Domains”, choose the domain, and then “DNS records”.' }, records: [{ type: 'A', name, value: own, is: [own], state: 'right' }], look: look([own], [own]) };
  if (state === 'wrong') {
    return { ...d, look: look([other], [other]), records: [{ type: 'A', name, value: own, is: [other], state: 'wrong' }, { type: 'AAAA', name, value: '', is: ['2001:db8::9'], state: 'extra' }],
      problem: { code: 'DOM-01-E1', message: `“${name}” leads to ${other}, but this server is ${own}.`, next: 'The wrong record is shown beside the right one.' } };
  }
  if (state === 'spreading') return { ...d, look: look([own], [other]), readyAt: at(0.67), problem: { code: 'DOM-01-E3', message: 'The new record is not visible everywhere. The old one may live for another 40 minutes.', next: 'The page waits and sends a message when it is done.' } };
  if (state === 'missing') return { ...d, look: look([], []), records: [{ type: 'A', name, value: own, is: [], state: 'missing' }] };
  if (state === 'shield') return { ...d, look: { ...look(['192.0.2.200'], ['192.0.2.200']), shield: 'Cloudflare' }, records: [{ type: 'A', name, value: own, is: ['192.0.2.200'], state: 'right' }] };
  return d;
};

const site = (names: string[], line: number, more: Partial<FoundSite> = {}): FoundSite => ({ file: `/etc/nginx/sites-enabled/${names[0]}`, line, names, ports: [80, 443], targets: ['127.0.0.1:8090'], certificate: `/etc/letsencrypt/live/${names[0]}/fullchain.pem`, as: {}, ...more });

/** What each action takes, as in docs/api-domains.md. Actions without a line take nothing. */
const fields: Record<string, string> = {
  'domains.entrance.install': 'kind', 'domains.entrance.role': 'kind role', 'domains.entrance.compare': 'kind file', 'domains.entrance.adopt': 'kind file names', 'domains.entrance.return': 'address name',
  'domains.get': 'id', 'domains.dns': 'id', 'domains.check': 'name www project', 'domains.connect': 'name www main target project move', 'domains.disconnect': 'id', 'domains.disconnect.back': 'id',
  'domains.routes.look': 'id routes redirects url', 'domains.routes.set': 'id name routes anyway', 'domains.redirects.set': 'id name add remove all token', 'domains.redirects.find': 'id text after limit', 'domains.redirects.read': 'id body',
  'domains.versions': 'id', 'domains.versions.back': 'id name version', 'domains.notice.set': 'id name notice text', 'domains.certificate.renew': 'id', 'domains.certificate.back': 'id',
  'domains.authority.set': 'authority directory root keyId keyMac contact', 'domains.protection.look': 'id kind', 'domains.protection.set': 'id name kind password roles people open passName',
  'domains.protection.tokens': 'id', 'domains.protection.token.make': 'id name days', 'domains.protection.token.end': 'id token', 'domains.gate.pass': 'site to', 'domains.record.set': 'id on', 'domains.traffic': 'id period',
};

/** `none`: nothing receives visitors. `watch`: beside an nginx that NOVA only looks at. */
export const domains = (how: 'ready' | 'none' | 'watch' = 'ready') => defineMock(({ handle: answer, emit, job }) => {
  /** Refuses fields that the real server does not know, so that a difference shows in the tests. */
  const handle: typeof answer = (action, fn) => answer(action, (i, c) => {
    const strange = Object.keys((i ?? {}) as object).filter((k) => !fields[action]?.split(' ').includes(k));
    if (strange.length) throw fault('INVALID', `The mock server does not know the field ${strange.join(', ')} of ${action}.`, { status: 422 });
    return fn(i, c);
  });
  const nginx: Server = {
    kind: 'nginx', version: '1.24.0', unit: 'nginx.service', running: true, config: '/etc/nginx/nginx.conf', role: how === 'watch' ? 'watch' : 'add', installed: false, state: how === 'watch' ? 0 : 7, can: ['gate', 'traffic'],
    sites: [site(['intranet.example', 'wiki.example'], 4), site(['legacy.example'], 12, { as: undefined, special: { file: '/etc/nginx/sites-enabled/legacy.example', line: 23, text: 'if ($http_user_agent ~* "old") { rewrite ^ /old; }' } })],
  };
  let servers: Server[] = how === 'none' ? [] : [nginx];
  let kind = how === 'ready' ? 'nginx' : undefined;
  let addresses: Address[] = how !== 'ready' ? [] : [
    base('shop.example', { names: ['shop.example', 'www.shop.example'], toMain: true, project: 'shop', projectName: 'shop', routes: [route('/', web), route('/api', { kind: 'app', project: 'shop', service: 'api' }, true)], redirects: 3, traffic: { requests: 12_480, failed: 37, series: Array.from({ length: 24 }, (_, i) => Math.round(520 + 380 * Math.sin((i - 8) / 4) + (i % 4) * 40)) } }),
    base('tools.example', { target: 'grafana:3000', routes: [route('/', { kind: 'container', container: 'grafana', port: 3000 })], protection: { kind: 'people', roles: ['Owner', 'Administrator'], people: [], open: ['/webhooks'], passName: true, tokens: 1 }, traffic: { requests: 310, failed: 0, series: Array.from({ length: 24 }, (_, i) => (i > 7 && i < 19 ? 20 + (i % 3) * 8 : 0)) } }),
    base('xn--bcher-kva.example', { id: 'books', shown: 'bücher.example', state: 'waiting', certificate: undefined, traffic: undefined, target: 'web of website', routes: [route('/', { kind: 'app', project: 'website1', service: 'web' })], project: 'website1', projectName: 'website', at: at(-0.5) }),
    base('old.example', { state: 'failing', target: '/srv/www', routes: [route('/', { kind: 'folder', folder: '/srv/www' })], record: false, traffic: undefined, problem: { code: 'DOM-03-E1', message: 'The authority could not open the test address.', next: 'Port 80 seems to be closed. Look at the firewall of this server and at that of your provider.' }, certificate: certificate(['old.example'], { state: 'failing', end: at(24 * 9), next: at(4), attempts: 3, former: undefined, problem: { code: 'DOM-03-E1', message: 'The authority could not open the test address.', next: 'Port 80 seems to be closed. Look at the firewall of this server and at that of your provider.' } }) }),
    base('blog.example', { file: '/etc/nginx/sites-enabled/blog.example', kind: 'nginx', target: 'Port 8090', routes: [route('/', { kind: 'port', port: 8090 })], notice: 'maintenance' }),
  ];
  let redirects: Redirect[] = [{ from: '/old', to: '/new', permanent: true }, { from: '/blog/*', to: '/news/{rest}', permanent: false }, { from: '/sale', to: 'https://sale.example/', permanent: false }];
  let versions: Version[] = [{ version: 3, at: at(-2), by: 'Robin Example', what: 'Route /api added' }, { version: 2, at: at(-30), by: 'Sam Example', what: '3 redirects added' }, { version: 1, at: at(-700), by: 'Robin Example', what: 'Connected' }];
  let tokens: Token[] = [{ id: 't1', name: 'Status check', at: at(-200), by: 'Robin Example', lastUsed: at(-1), until: at(24 * 60) }];
  let authority: Authority = { authority: 'default', contact: 'robin@example.org' };

  const none = () => fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404 });
  const waysOf = (r: Route) => [{ target: r.target, weight: r.weight ?? 1 }, ...(r.more ?? [])];
  /** What the server refuses in a route with several targets, as a sentence. */
  const wrongWays = (r: Route) => {
    const l = waysOf(r);
    if (l.length === 1) return '';
    if (l.length > 10) return 'A route can lead to at most 10 targets.';
    if (l.some((w) => w.weight < 1 || w.weight > 100)) return 'A weight is a number from 1 to 100.';
    if (l.some((w) => !['app', 'container', 'port'].includes(w.target.kind))) return 'Visitors can only be spread over applications, containers and ports. A release, a folder or a redirect needs a route of its own.';
    // A project and its port are the same place.
    const place = (x: Target) => (x.kind === 'container' ? label(x) : String(x.kind === 'port' ? x.port : targets.apps.find((a) => a.project === x.project && a.service === x.service)?.port));
    const twice = l.find((w, n) => l.findIndex((y) => place(y.target) === place(w.target)) !== n);
    return twice ? `“${label(twice.target)}” is there twice. Give it a higher weight instead.` : '';
  };
  const find = (id: string): Address => { const a = addresses.find((x) => x.id === id); if (!a) throw none(); return a; };
  const change = (id: string, more: Partial<Address>, event = 'route.changed'): Address => {
    const a = { ...find(id), ...more };
    addresses = addresses.map((x) => (x.id === id ? a : x));
    emit(event, { kind: 'address', id, name: a.name });
    return a;
  };
  const note = (what: string) => { versions = [{ version: versions[0]!.version + 1, at: at(0), by: 'Robin Example', what }, ...versions]; };
  const done = (kindOf: string, title: string, result: unknown = {}) => job({ id: `${kindOf}${Date.now()}${Math.random()}`, kind: kindOf, title, feature: 'DOM-10', object: { kind: 'address', id: '', name: title }, state: 'succeeded', endedAt: at(0), result });
  const stateOf = (a: Address): Dns['state'] => (a.state === 'waiting' ? 'wrong' : 'right');

  handle('domains.overview', (): Overview => ({
    addresses, servers, holders: how === 'none' ? [] : [{ port: 80, address: '0.0.0.0', program: 'nginx', unit: 'nginx.service' }, { port: 443, address: '0.0.0.0', program: 'nginx', unit: 'nginx.service' }], offers: how === 'none' ? ['caddy', 'nginx'] : [],
    entrance: { kind, name: kind ?? '', version: '1.24.0', role: how === 'watch' && !kind ? 'watch' : servers[0]?.role ?? 'replace', running: true, installed: how === 'none', can: ['gate', 'traffic'] },
    self: { v4: [own], v6: [], behind: false }, projects: [{ id: 'shop', name: 'shop' }, { id: 'website1', name: 'website' }],
  }));
  handle('domains.find', () => ({ servers, holders: [], offers: [] }));
  handle('domains.targets', () => targets);
  handle('domains.entrance.install', (i: { kind: string }, c) => {
    c.confirm('Critical', 'Web server'); c.fresh();
    kind = i.kind;
    emit('proxy.adopted', { kind: 'proxy', id: i.kind, name: i.kind });
    return done('domains.entrance.install', `Install ${i.kind}`);
  });
  handle('domains.entrance.role', (i: { kind: string; role: 'watch' | 'add' }, c) => {
    c.confirm('Critical', 'Web server'); c.fresh();
    if (i.role === 'watch' && addresses.length) throw fault('DOM-IN-USE', 'NOVA still has addresses at this web server.', { next: 'Disconnect them or give them back first.' });
    servers = servers.map((s) => ({ ...s, role: i.role }));
    kind = i.role === 'add' ? i.kind : undefined;
    emit('proxy.adopted', { kind: 'proxy', id: i.kind, name: i.kind }, { role: i.role });
    return { entrance: {} };
  });
  const compared = (i: { kind: string; file: string }) => {
    const before = servers.flatMap((s) => s.sites).filter((x) => x.file === i.file);
    return { before, after: before.map((x) => base(x.names[0]!, { names: x.names, kind: i.kind, file: i.file, target: 'Port 8090', routes: [route('/', { kind: 'port', port: 8090 })] })) };
  };
  handle('domains.entrance.compare', compared);
  handle('domains.entrance.adopt', (i: { kind: string; file: string; names: string[] }, c) => {
    c.confirm('Critical', i.names[0]!); c.fresh();
    addresses = [...addresses, ...compared(i).after];
    servers = servers.map((s) => ({ ...s, sites: s.sites.filter((x) => x.file !== i.file) }));
    emit('proxy.adopted', { kind: 'proxy', id: i.kind, name: i.kind });
    return done('domains.entrance.adopt', `Take over ${i.names[0]}`);
  });
  handle('domains.entrance.return', (i: { address: string; name: string }, c) => {
    c.confirm('Critical', i.name); c.fresh();
    addresses = addresses.filter((x) => x.id !== i.address);
    return done('domains.entrance.return', `Give back ${i.name}`);
  });

  handle('domains.get', (i: { id: string }) => { const a = find(i.id); return { address: a, dns: dnsOf(a.name, stateOf(a)), redirects: a.redirects ? redirects : [], more: false, versions }; });
  handle('domains.dns', (i: { id: string }) => { const a = find(i.id); return dnsOf(a.name, stateOf(a)); });
  handle('domains.check', (i: { name: string }) => {
    const a = addresses.find((x) => x.names.includes(i.name));
    const f = servers.flatMap((s) => s.sites).find((x) => x.names.includes(i.name));
    return { name: i.name, shown: i.name, www: i.name.split('.').length === 2, dns: dnsOf(i.name, i.name.startsWith('ready') ? 'right' : 'missing'), suggestions: [], ...(a ? { used: { by: 'address', target: a.target, id: a.id } } : f && { used: { by: 'found', target: f.targets[0], file: f.file } }) };
  });
  handle('domains.connect', (i: { name: string; www: string; main?: string; target: Target; project?: string; move?: boolean }, c) => {
    c.fresh();
    if (i.target.kind === 'closed' || i.target.kind === 'last' || i.target.kind === 'release' && !label(i.target)) throw none();
    if (!kind) throw fault('DOM-NO-ENTRANCE', 'Nothing receives visitors on this server yet.', { next: 'Set up the entrance first.' });
    const names = i.www === 'none' ? [i.name] : i.main === 'www' ? [`www.${i.name}`, i.name] : [i.name, `www.${i.name}`];
    if (i.move) addresses = addresses.filter((x) => !x.names.includes(i.name));
    const a = base(names[0]!, { id: `new${addresses.length}`, names, toMain: i.www === 'redirect', state: 'waiting', certificate: undefined, traffic: undefined, target: label(i.target), routes: [route('/', i.target)], project: i.project ?? '', projectName: i.project ?? '', at: at(0) });
    addresses = [...addresses, a];
    emit('domain.connected', { kind: 'address', id: a.id, name: a.name });
    return { address: a };
  });
  const gone = new Map<string, Address>();
  handle('domains.disconnect', (i: { id: string }) => { gone.set(i.id, find(i.id)); addresses = addresses.filter((x) => x.id !== i.id); return {}; });
  handle('domains.disconnect.back', (i: { id: string }) => { const a = gone.get(i.id); if (!a) throw none(); addresses = [...addresses, a]; return {}; });

  handle('domains.routes.look', (i: { id: string; routes: Route[]; url?: string }) => {
    const l = i.routes.toSorted((x, y) => y.path.length - x.path.length);
    const twice = l.filter((r, n) => l.some((x, m) => m !== n && x.path === r.path));
    const wrong = i.routes.find(wrongWays);
    if (wrong) return { order: [], problems: [{ code: 'INVALID', message: wrongWays(wrong), ids: [wrong.id] }] };
    const path = i.url ? new URL(i.url).pathname : '';
    const hit = path ? l.find((r) => r.path === '/' || path === r.path || path.startsWith(`${r.path}/`)) : undefined;
    return {
      order: l.map((r) => r.id), problems: twice.length ? [{ code: 'DOM-02-E2', message: 'These two rules match the same addresses.', ids: twice.map((r) => r.id) }] : [],
      ...(hit && { answer: { rule: hit.path, kind: hit.target.kind, target: label(hit.target), passed: { url: `http://127.0.0.1:3000${hit.strip ? path.slice(hit.path.length) || '/' : path}`, fields: { Host: find(i.id).name, 'X-Forwarded-Proto': 'https', 'X-Forwarded-For': '192.0.2.7' } } } }),
    };
  });
  handle('domains.routes.set', (i: { id: string; name: string; routes: Route[]; anyway?: boolean }, c) => {
    c.confirm('Disrupt', i.name);
    const twice = i.routes.filter((r, n) => i.routes.some((x, m) => m !== n && x.path === r.path));
    if (twice.length) throw fault('DOM-02-E2', 'These two rules match the same addresses.', { next: 'The one that wins is shown.', data: { routes: twice.map((r) => r.id), wins: twice[0]!.id } });
    const wrong = i.routes.find(wrongWays);
    if (wrong) throw fault('INVALID', wrongWays(wrong), { status: 422, next: 'Correct the value and try again.', data: { field: 'routes', route: wrong.id } });
    if (!i.anyway && i.routes.some((r) => waysOf(r).some((w) => w.target.port === 4000))) throw fault('DOM-02-E1', 'Nothing answers on port 4000.', { next: 'Start the application, or save it anyway.', data: { project: 'website1', name: 'website' } });
    note('Routes changed');
    return { address: change(i.id, { routes: i.routes.map((r) => ({ ...r, id: r.id === 'new' ? `r${r.path}${Date.now()}` : r.id, weight: r.weight ?? 1, seen: seen(r.target), more: (r.more ?? []).map((w) => ({ ...w, seen: seen(w.target) })) })) }), tookMs: 120 };
  });
  handle('domains.redirects.find', (i: { id: string; text?: string; limit?: number }) => {
    const all = find(i.id).redirects ? redirects.filter((r) => `${r.from} ${r.to}`.includes(i.text ?? '')) : [];
    return { redirects: all.slice(0, i.limit ?? 500), total: all.length };
  });
  handle('domains.redirects.set', (i: { id: string; name: string; add?: Redirect[]; remove?: string[]; token?: string }, c) => {
    c.confirm('Disrupt', i.name);
    const add = i.add ?? [];
    const circle = add.filter((r) => redirects.some((x) => x.from === r.to && x.to === r.from));
    if (circle.length) throw fault('DOM-06-E1', 'This rule would send visitors in a circle.', { next: 'Change one of the marked rules.', data: { from: [circle[0]!.from, circle[0]!.to] } });
    redirects = i.token ? [{ from: '/a', to: '/b', permanent: false }, { from: '/c', to: '/d', permanent: false }] : [...redirects.filter((r) => !i.remove?.includes(r.from) && !add.some((x) => x.from === r.from)), ...add];
    change(i.id, { redirects: redirects.length });
    note('Redirects changed');
    return { count: redirects.length, chains: add.filter((r) => redirects.some((x) => x.from === r.to)).length };
  });
  handle('domains.redirects.read', async (i: { body: Blob }) => {
    const text = await new Response(i.body).text();
    const lines = text.split('\n').map((l) => l.trim()).filter(Boolean);
    const good = lines.map((l) => l.split(/[\s,;]+/)).filter((p) => p.length === 2 && p[0]!.startsWith('/'));
    const loops = good.filter(([a, b]) => good.some(([x, y]) => x === b && y === a)).map((p) => p[0]!);
    return { redirects: good.length, problems: lines.flatMap((l, n) => (l.split(/[\s,;]+/).length === 2 ? [] : [{ line: n + 1, text: l }])), loops, sample: good.map(([from, to]) => ({ from, to, permanent: false })), token: 'table1' };
  });
  handle('domains.versions', () => ({ versions }));
  handle('domains.versions.back', (i: { id: string; name: string; version: number }, c) => { c.confirm('Disrupt', i.name); note(`Back to version ${i.version}`); return { address: change(i.id, {}) }; });
  handle('domains.notice.set', (i: { id: string; name: string; notice: 'none' | 'maintenance' }, c) => { c.confirm('Disrupt', i.name); return { address: change(i.id, { notice: i.notice }) }; });

  handle('domains.certificate.renew', (i: { id: string }) => { const a = find(i.id); change(i.id, { state: 'works', problem: undefined, certificate: certificate(a.names, { start: at(0), end: at(24 * 90), next: at(24 * 60) }) }, 'certificate.renewed'); return done('domains.certificate.renew', `Renew the certificate of ${a.name}`); });
  handle('domains.certificate.back', (i: { id: string }) => { const a = find(i.id); return { address: change(i.id, { certificate: { ...a.certificate!, former: undefined, end: a.certificate!.former!.end } }, 'certificate.renewed') }; });
  handle('domains.authority.get', () => authority);
  handle('domains.authority.set', (i: Authority & { keyMac?: string }) => { const { keyMac: _, ...x } = i; authority = x; return authority; });

  handle('domains.protection.look', (i: { id: string }) => {
    const a = find(i.id);
    const bare = !a.certificate;
    const grafana = a.target.startsWith('grafana');
    return { ownSignIn: grafana, sideDoors: grafana ? [{ address: '0.0.0.0', port: 3001, why: 'container' }] : [], hints: [...(bare ? ['not-encrypted'] : []), ...(grafana ? ['own-sign-in', 'side-door'] : []), 'tunnel'], home: 'http://localhost:8443', tunnel: true, able: !bare };
  });
  handle('domains.protection.set', (i: { id: string; name: string } & Address['protection'], c) => {
    c.confirm('Critical', i.name); c.fresh();
    if (!find(i.id).certificate) throw fault('DOM-08-E2', 'Passwords would be readable on the way.', { next: 'Encryption is switched on first.' });
    return { address: change(i.id, { protection: { kind: i.kind, roles: i.roles, people: i.people, open: i.open, passName: i.passName, tokens: tokens.length } }, 'address.protection-changed') };
  });
  handle('domains.protection.tokens', () => ({ tokens }));
  handle('domains.protection.token.make', (i: { name: string; days: number }, c) => { c.fresh(); tokens = [...tokens, { id: `t${tokens.length + 1}`, name: i.name, at: at(0), by: 'Robin Example', lastUsed: '', until: at(24 * i.days) }]; return { token: 'ngt_example_7Qm2' }; });
  handle('domains.protection.token.end', (i: { token: string }) => { tokens = tokens.filter((x) => x.id !== i.token); return {}; });
  handle('domains.gate.pass', (i: { site: string; to: string }) => { const a = find(i.site); return { url: `https://${a.name}/.nova-gate/enter?pass=example&to=${encodeURIComponent(i.to)}` }; });

  handle('domains.record.set', (i: { id: string; on: boolean }) => { change(i.id, { record: i.on, traffic: i.on ? { requests: 0, failed: 0, series: Array.from({ length: 24 }, () => 0) } : undefined }); return {}; });
  handle('domains.traffic', (i: { id: string; period: Period }): Traffic => {
    const a = find(i.id);
    if (!a.record) throw fault('DOM-12-E1', 'This address does not record requests.', { next: 'Switching it on is offered.' });
    const [hours, n] = { hour: [1, 60], day: [24, 96], week: [168, 84], month: [720, 90], quarter: [2160, 90] }[i.period] as [number, number];
    const points = Array.from({ length: n }, (_, k) => {
      const wave = 1 + Math.sin(k / 9);
      return { at: at(-hours + (hours * (k + 1)) / n), people: Math.round(70 * wave + (k % 7) * 6), robots: Math.round(18 + (k % 5) * 5), failed: k % 11 === 0 ? 3 : k === 60 ? 9 : 0, bytes: 900_000, p50: Math.round(42 + (k % 6) * 3 + (k > 60 ? 25 : 0)), p95: Math.round(190 + (k % 9) * 14 + (k > 60 ? 160 : 0)) };
    });
    const sum = (f: (p: (typeof points)[number]) => number) => points.reduce((s, p) => s + f(p), 0);
    const page = (path: string, count: number, meanMs: number, failed = 0, missing = 0) => ({ path, count, missing, failed, meanMs, maxMs: meanMs * 6 });
    return {
      from: at(-hours), step: (hours * HOUR) / n, points, total: { requests: sum((p) => p.people + p.robots), people: sum((p) => p.people), robots: sum((p) => p.robots), visitors: 41, failed: sum((p) => p.failed), bytes: sum((p) => p.bytes), p50: 48, p95: 260 },
      pages: [page('/', 5210, 41), page('/products', 2904, 66), page('/api/cart', 1210, 120, 22), page('/about', 340, 38)], slow: [page('/reports/year', 41, 2300, 3), page('/api/search', 804, 740)],
      missing: [page('/old-catalogue.html', 64, 4, 0, 64), page('/favicon.ico', 31, 3, 0, 31)], origins: [{ host: 'search.example', count: 812 }, { host: 'news.example', count: 77 }],
      releases: i.period === 'hour' ? [] : [{ at: points[Math.floor(n * 0.63)]!.at, name: '2.4.0' }], shield: '', visitors: 'shortened',
    };
  });
});

export default domains();
