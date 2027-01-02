import { defineMock, fault } from '@/mock';
import type { Added, ErrorState, Group, Pattern, SavedView } from './types.ts';

export default defineMock(({ handle, stream }) => {
  let patterns: Pattern[] = [{ id: 'p1', name: 'Customer number', expr: 'KD-[0-9]+-X', at: '2026-05-01T10:00:00Z', by: 'Robin Example' }];
  handle('logs.sources', () => ({ sources: [{ kind: 'kernel' }, ...['cron', 'docker', 'nginx', 'postgresql@17-main', 'ssh', 'systemd-logind'].map((n) => ({ kind: 'service', name: `${n}.service` })), { kind: 'file', name: 'nginx/access.log', service: 'nginx.service', path: '/var/log/nginx/access.log', size: 48_200_000 }, { kind: 'file', name: 'nginx/error.log', service: 'nginx.service', path: '/var/log/nginx/error.log', size: 91_000 }] }));
  stream('logs.follow', (i: { kind: string; name?: string; text?: string; levels?: string[] }, s) => {
    const at = (sec: number) => new Date(Date.now() - sec * 1000).toISOString();
    const lines = [
      { id: 'a', at: at(900), text: 'Started nginx.service - A high performance web server and a reverse proxy server.', from: 'systemd[1]' }, { id: 'b', at: at(600), text: 'worker process 811 started', from: 'nginx[810]' }, { id: 'c', at: at(500), text: 'worker process 811 started', from: 'nginx[810]' },
      { id: 'd', at: at(300), text: 'warning: 1024 worker_connections are not enough', level: 'warning', from: 'nginx[811]' }, { id: 'e', at: at(20), text: 'connect() failed (111: Connection refused) while connecting to upstream, token=[hidden: GitHub token]', level: 'error', from: 'nginx[811]' },
    ].filter((l) => (!i.levels || i.levels.includes(l.level ?? 'none')) && (!i.text || l.text.toLowerCase().includes(i.text.toLowerCase())));
    s.send({ seq: 1, entries: i.name === 'cron.service' ? [] : lines, sources: [i.name ?? ''], live: true });
    let n = 0;
    const t = setInterval(() => !i.levels && !i.text && s.send({ seq: 2 + n, entries: [{ id: `n${n++}`, at: at(0), text: `10.0.0.${n % 250} GET /products/${n} 200`, from: 'nginx[811]' }] }), 2000);
    return () => clearInterval(t);
  });
  const ago = (sec: number) => new Date(Date.now() - sec * 1000).toISOString();
  const lines = [
    { id: 'a', at: ago(900), text: 'Started nginx.service - A high performance web server.', level: 'info', from: 'systemd[1]', pos: 'a' }, { id: 'b', at: ago(600), text: 'worker process 811 started', from: 'nginx[810]', pos: 'b' }, { id: 'c', at: ago(500), text: 'worker process 811 started', from: 'nginx[810]', pos: 'c' },
    { id: 'd', at: ago(300), text: 'warning: 1024 worker_connections are not enough', level: 'warning', from: 'nginx[811]', pos: 'd' }, { id: 'e', at: ago(20), text: 'connect() failed (111: Connection refused) while connecting to upstream, token=[hidden: GitHub token]', level: 'error', from: 'nginx[811]', pos: 'e', fields: { status: '502' } },
  ];
  let added: Added[] = [{ id: 'x1', path: '/srv/shop/logs/app-*.log', name: 'Shop', project: 'shop', helper: false, age: 7 }];
  let kept = false;
  handle('logs.list', () => ({
    projects: [{ id: 'shop', name: 'Shop' }], formats: ['json', 'pairs', 'access', 'nginx-error', 'plain'],
    sources: [{ key: 'journal', kind: 'journal', name: 'journal' }, { key: 'kernel', kind: 'kernel', name: 'kernel' }, ...['cron', 'docker', 'nginx', 'ssh'].map((n) => ({ key: `service:${n}.service`, kind: 'service', name: `${n}.service`, running: true })), { key: 'file:nginx/access.log', kind: 'file', name: 'nginx/access.log', path: '/var/log/nginx/access.log', size: 48_200_000, kept }, { key: 'container:docker/c1', kind: 'container', name: 'shop-web-1', project: 'shop', projectName: 'Shop' }, ...added.map((a) => ({ key: `added:${a.id}`, kind: 'added', name: a.name, path: a.path, project: a.project, projectName: a.project ? 'Shop' : undefined, helper: a.helper, age: a.age }))],
  }));
  stream('logs.view', (i: { sources: string[]; levels?: string[] }, s) => {
    const names = i.sources.map((k) => k.slice(k.indexOf(':') + 1));
    if (i.sources.includes('service:ssh.service')) s.send({ seq: 0, entries: [], unread: [{ source: -1, key: 'service:ssh.service', fault: { code: 'LOG-01-E1', message: `One of ${i.sources.length} sources cannot be read: missing right, or it is gone.`, next: 'The others are shown. You can ask for the right.' } }] });
    s.send({ seq: 1, sources: names, keys: i.sources, live: true, entries: i.sources.includes('service:cron.service') ? [] : lines.filter((l) => !i.levels || i.levels.includes(l.level ?? 'none')), ...(i.sources[0]?.startsWith('added:') && { local: [0] }) });
    return () => {};
  });
  handle('logs.entry', ({ pos, before, after }: { pos: string; before: number; after: number }) => {
    const n = lines.findIndex((l) => l.pos === pos);
    if (n < 0) throw fault('LOG-ENTRY-GONE', 'This entry is not in the log any more.', { next: 'It was removed by the rotation, or its file has another name now. Search for it again.' });
    const from = Math.max(0, n - before);
    return { at: n - from, entries: lines.slice(from, n + after + 1).map((l) => ({ ...l, format: 'nginx-error', message: l.text, details: [{ name: 'program', value: l.from }, { name: 'status', value: '502', as: 'code' }, { name: 'request', value: '{"id":7}', nested: true }], spot: { file: '/srv/shop/src/pay.ts', line: 42 } })) };
  });
  stream('logs.search', (i: { sources: string[]; text?: string; levels?: string[]; last?: number }, s) => {
    const hits = lines.filter((l) => (!i.text || l.text.toLowerCase().includes(i.text.toLowerCase())) && (!i.levels || i.levels.includes(l.level ?? 'none'))).reverse();
    const long = (i.last ?? 0) >= 90 * 86_400;
    s.send({ hits, more: false, found: hits.length, stepMs: 60_000, from: ago(3600), to: ago(0), bars: [60, 40, 20, 1].map((n) => ({ at: ago(n * 60), errors: n === 1 ? 1 : 0, warnings: n === 20 ? 1 : 0, others: 1 })), sources: i.sources.map((k) => ({ key: k, name: k.slice(k.indexOf(':') + 1), found: hits.length, looked: 5, read: 10, all: 100, done: !long })), unread: [], done: !long, ...(long && { leftMs: 240_000, notice: { code: 'LOG-03-E1', message: 'Searching 90 days will take about 4 minutes.', next: 'It runs in the background, and the first hits appear at once.' } }) });
    return () => {};
  });
  handle('logs.format', ({ own, format: f }: { own?: string; format?: string }) => ({
    format: own ? 'own' : f || 'nginx-error', fits: own ? 64 : 100, of: 100, not: own ? ['something else'] : [], text: lines[4]!.text, example: { format: 'nginx-error', message: 'connect() failed', fields: [{ name: 'status', value: '502' }, { name: 'path', value: '/pay' }] },
    ...(own && { warning: { code: 'LOG-04-E1', message: 'This pattern fits 64 of 100 lines.', next: 'Lines that do not fit are shown.' } }),
  }));
  handle('logs.source.set', (i: { kept?: boolean }) => { kept = i.kept ?? kept; return {}; });

  const hours = Array.from({ length: 24 }, (_, i) => (i * 7) % 5);
  let groups: Group[] = [
    { id: 'g1', project: 'shop', projectName: 'Shop', title: 'TypeError: Cannot read properties of undefined', level: 'error', spot: { file: '/srv/shop/src/pay.ts', line: 42 }, source: 'container:docker/c1', sourceName: 'shop-web-1', state: 'open', firstAt: ago(7200), lastAt: ago(60), count: 9120, release: { id: 'r1', app: 'web', env: 'production', title: 'Add vouchers', at: ago(7500) }, returned: true, hours },
    { id: 'g2', title: 'connect() failed while connecting to upstream', level: 'error', source: 'service:nginx.service', sourceName: 'nginx', state: 'open', firstAt: ago(80_000), lastAt: ago(20), count: 12, hours },
  ];
  handle('logs.errors', ({ state, text }: { state?: ErrorState; text?: string }) => {
    const l = groups.filter((g) => !text || g.title.toLowerCase().includes(text.toLowerCase()));
    const count = (s: ErrorState) => l.filter((g) => g.state === s).length;
    return { groups: l.filter((g) => !state || g.state === state), counts: { open: count('open'), seen: count('seen'), solved: count('solved') }, more: false, lookedAt: ago(30) };
  });
  handle('logs.errors.get', ({ id }) => ({ ...groups.find((g) => g.id === id)!, samples: [{ at: ago(20), source: 'service:nginx.service', pos: 'e', text: lines[4]!.text }], ...(id === 'g2' && !groups[1]!.split && { mixed: { code: 'LOG-05-E1', message: 'Two different problems are in this group.', next: 'You can split it.' } }) }));
  handle('logs.errors.set', ({ ids, state }: { ids: string[]; state: ErrorState }) => { groups = groups.map((g) => (ids.includes(g.id) ? { ...g, state, by: 'Robin Example', byAt: ago(0) } : g)); return groups.filter((g) => ids.includes(g.id)); });
  handle('logs.errors.split', ({ id, split }) => { groups = groups.map((g) => (g.id === id ? { ...g, split } : g)); return groups.find((g) => g.id === id); });
  let tell = { new: true, returned: true, many: false };
  handle('logs.errors.tell', () => tell);
  handle('logs.errors.tell.set', (i: typeof tell) => (tell = i));

  const base = { owner: 'Robin Example', mine: true, canChange: true, changedAt: ago(86_400), changedBy: 'Robin Example' };
  let views: SavedView[] = [
    { ...base, id: 'v1', name: 'Payments that fail', description: 'For the runbook', sources: ['service:nginx.service', 'container:gone'], text: 'refused', levels: ['error'], columns: ['status'], last: 86_400, live: false, project: 'shop', projectName: 'Shop', home: true, version: 2, usedAt: ago(4000) },
    { ...base, id: 'v2', name: 'Web server', sources: ['service:nginx.service'], last: 3600, live: true, home: false, version: 1 },
  ];
  let gone: SavedView[] = [];
  handle('logs.views', () => ({ views }));
  handle('logs.views.open', ({ id }) => {
    const v = views.find((x) => x.id === id);
    if (!v) throw fault('NOT-FOUND', 'This view does not exist any more.', { status: 404 });
    return { ...v, lost: v.sources.filter((k) => k === 'container:gone').map((key) => ({ key, name: 'shop-old-1', instead: 'container:docker/c1', insteadName: 'shop-web-1', fault: { code: 'LOG-06-E1', message: 'One source of this view is gone.', next: 'Choose another one, or leave it out.' } })) };
  });
  handle('logs.views.versions', ({ id }) => { const v = views.find((x) => x.id === id)!; return Array.from({ length: v.version }, (_, i) => ({ ...v, version: v.version - i, at: ago(86_400 * (i + 1)), by: 'Robin Example' })); });
  handle('logs.views.save', (i) => { const v: SavedView = { ...base, ...i, id: i.id ?? `v${views.length + 2}`, version: (views.find((x) => x.id === i.id)?.version ?? 0) + 1, projectName: i.project ? 'Shop' : undefined }; views = [...views.filter((x) => x.id !== v.id), v]; return v; });
  handle('logs.views.back', ({ id }) => { views = views.map((v) => (v.id === id ? { ...v, version: v.version + 1 } : v)); return views.find((v) => v.id === id); });
  handle('logs.views.remove', ({ id }) => { const v = views.find((x) => x.id === id)!; gone = [...gone, v]; views = views.filter((x) => x !== v); return v; });
  handle('logs.views.restore', ({ id }) => { const v = gone.find((x) => x.id === id)!; views = [...views, v]; return v; });

  handle('logs.files.find', () => ({ files: [{ path: '/srv/shop/logs/app-1.log', size: 4000, mod: Date.now() * 1e6, program: 'node', growing: true, readable: true, like: 30, project: 'shop', projectName: 'Shop', added: added.some((a) => a.id === 'x1') ? 'x1' : undefined }, { path: '/opt/mail/out.log', size: 3_000_000_000, mod: Date.now() * 1e6, program: 'mailer', growing: true, readable: false }] }));
  handle('logs.files.look', ({ path, helper }: { path: string; helper?: boolean }) => {
    if (path.startsWith('/opt/') && !helper) throw fault('LOG-07-E1', 'This file may only be read by its service.', { next: 'NOVA can read this single file through the helper.', data: { helper: true } });
    return { files: 1, size: 3_000_000_000, newest: path, format: 'plain', fits: 0, of: 20, zoned: false, sample: ['10:02 sent', '10:03 sent'], name: path.split('/').at(-1), helper: !!helper, large: true };
  });
  handle('logs.files.add', (i: Omit<Added, 'id'>) => { const a = { ...i, id: `x${added.length + 2}` }; added = [...added, a]; return a; });
  handle('logs.files.change', (i: Added) => { added = added.map((a) => (a.id === i.id ? { ...a, ...i } : a)); return added.find((a) => a.id === i.id); });
  let away: Added[] = [];
  handle('logs.files.remove', ({ id }) => { const a = added.find((x) => x.id === id)!; away = [...away, a]; added = added.filter((x) => x !== a); return a; });
  handle('logs.files.restore', ({ id }) => { const a = away.find((x) => x.id === id)!; added = [...added, a]; return a; });
  handle('logs.storage', () => ({
    limit: 1_073_741_824, days: 14, since: ago(86_400),
    sources: [
      { key: 'file:nginx/access.log', kind: 'file', name: 'nginx/access.log', path: '/var/log/nginx/access.log', size: 5_200_000_000, hour: 260_000_000, day: 5_000_000_000, entries: 9_000_000, kept, above: true, flood: true, rule: !kept },
      { key: 'journal', kind: 'journal', name: 'journal', size: 300_000_000, hour: 1000, day: 20_000_000, entries: 12_000, kept: false, above: false, flood: false, rule: true },
      { key: 'container:docker/c1', kind: 'container', name: 'shop-web-1', projectName: 'Shop', size: -1, hour: 0, day: 400, entries: 4, kept: false, above: false, flood: false, rule: false },
    ],
  }));
  handle('logs.storage.noisy', () => ({ messages: [{ title: 'GET /health <number>', from: 'nginx', level: 'debug', count: 8000, share: 0.8 }], looked: 10_000, hours: 1, short: true }));
  handle('logs.storage.rule', ({ key }) => (key === 'journal' ? { path: '/etc/systemd/journald.conf.d/50-nova.conf', text: '[Journal]\nSystemMaxUse=1024M\n', then: 'journal' } : { path: '/etc/logrotate.d/nova-access', text: '"/var/log/nginx/access.log" {\n    daily\n}\n', then: 'rotate' }));

  handle('logs.hiding', () => ({ patterns, finds: [{ source: 'nginx.service', kind: 'GitHub token', firstAt: '2026-05-01T10:00:00Z', lastAt: new Date().toISOString() }] }));
  handle('logs.hiding.test', ({ expr }) => ({ lines: 1000, hidden: expr.includes('KD') ? 3 : 400, share: expr.includes('KD') ? 0.003 : 0.4, own: true, examples: ['paid by [hidden: own]'], allowed: expr.includes('KD') }));
  handle('logs.hiding.add', ({ name, expr }) => {
    if (!expr.includes('KD')) throw fault('LOG-10-E1', 'This pattern would hide 40 percent of all lines.', { next: 'It was not added. Describe the secret more exactly.' });
    const p = { id: `p${patterns.length + 2}`, name, expr, at: new Date().toISOString(), by: 'Robin Example' };
    patterns = [...patterns, p];
    return p;
  });
  handle('logs.hiding.remove', ({ id }) => {
    const p = patterns.find((x) => x.id === id)!;
    patterns = patterns.filter((x) => x !== p);
    return p;
  });
});
