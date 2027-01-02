import type { Job } from '@/sdk';
import { defineMock, fault, type MockStream } from '@/mock';
import { versions } from './versions.fixture.ts';
import type { DepsOut, Env, Environment, Look, LivePart, Member, Members, MemberSet, Needs, Plan, Project, Ready, ReadyPoint, RestPlan, Runtimes, Row, Template, VariableSet } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const home = '/home/robin/projects';

const template = (id: string, title: string, summary: string, language: string, framework: string, memoryMB: number, buildMB: number, seconds: number, command: string, dependencies: string[] = []): Template => ({
  id, version: '1.0.0', title, summary, stack: { language, framework }, memoryMB, buildMB, seconds, questions: id === 'empty' ? [] : [{ id: 'title', label: 'Title of the page', start: 'Hello' }], dependencies,
  parts: id === 'empty' ? [] : [{ id: 'web', name: 'web', ...(command ? {} : { kind: 'static' }), command, port: true, health: '/' }], contains: [],
});
const templates = [
  template('static', 'Static page', 'A page of plain HTML and CSS.', 'html', 'static', 32, 0, 3, ''),
  template('react', 'React', 'An interface with React, TypeScript and Vite.', 'node', 'vite', 300, 500, 40, 'npm run dev', ['react', 'vite']),
  template('nextjs', 'Next.js', 'A website with pages on the server.', 'node', 'nextjs', 700, 1024, 90, 'npm run dev', ['next', 'react']),
  template('node-service', 'Node.js service', 'A small interface for programs with Fastify.', 'node', 'fastify', 120, 300, 20, 'npm run dev', ['fastify']),
  template('python-service', 'Python service', 'A small interface for programs with FastAPI.', 'python', 'fastapi', 120, 300, 30, '.venv/bin/python -m uvicorn app:app', ['fastapi', 'uvicorn']),
  template('empty', 'Empty project', 'A folder and nothing else.', '', '', 0, 0, 0, ''),
];
const running = (port: number): LivePart['now'] => ({ phase: 'ready', code: 0, restarts: 0, port, listen: [{ port, open: false }], startedAt: ago(50), readyAt: ago(50) });

/** Three invented projects: one runs, one has crashed, one came from outside. */
export default defineMock((api) => {
  const { handle, stream, emit, job } = api;
  versions(api);
  const make = (p: Partial<Project> & Pick<Project, 'id' | 'name'>): Project => ({
    dir: `${home}/${p.name}`, account: 'robin', source: 'template', origin: 'static', language: 'node', framework: 'nextjs', state: 'ready', trusted: true, readOnly: false, autoStart: false, decided: false,
    createdAt: ago(9000), activeAt: ago(30), parts: [], owner: 'Robin Example', mine: true, busy: false, ports: [], ...p,
  });
  const web = (n: number, more: Partial<LivePart> = {}): LivePart => ({ id: 'web', name: 'web', command: 'npm run dev', port: true, health: '/', number: n, wanted: false, ...more });
  let list: Project[] = [
    make({ id: 'website1', name: 'website', origin: 'nextjs', state: 'running', parts: [web(3000, { wanted: true, now: running(3000) })], ports: [{ port: 3000, part: 'web', name: 'web', running: true, open: false }] }),
    make({ id: 'shopapi1', name: 'shop-api', source: 'repository', origin: 'https://github.com/robin/shop-api.git', language: 'python', framework: 'fastapi', state: 'degraded',
      parts: [web(3001, { command: '.venv/bin/python -m uvicorn app:app', wanted: true, now: { phase: 'ended', reason: 'crash', code: 1, restarts: 5, startedAt: ago(9), endedAt: ago(8), detail: "ModuleNotFoundError: No module named 'orders'" } })], ports: [{ port: 3001, part: 'web', name: 'web', running: false, open: false }] }),
    make({ id: 'theme111', name: 'theme', source: 'archive', origin: 'theme.zip', framework: 'vite', state: 'incomplete', missing: 'trust', trusted: false, parts: [web(3002)], ports: [{ port: 3002, part: 'web', name: 'web', running: false, open: false }] }),
  ];
  const watchers = new Set<MockStream>();
  const tell = () => watchers.forEach((s) => s.send({ projects: list }));
  const need = (i: unknown): Project => {
    const p = list.find((x) => x.id === (i as { project: string }).project);
    if (!p) throw fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404 });
    return p;
  };
  const put = (p: Project, more: Partial<Project>): Project => {
    const next = { ...p, ...more };
    list = list.map((x) => (x.id === p.id ? next : x));
    tell();
    emit('project.changed', { kind: 'project', id: p.id, name: p.name });
    return next;
  };
  let n = 0;
  const done = (p: Pick<Project, 'id' | 'name'>, kind: string, title: string, result: unknown): Job =>
    job({ id: `prj${++n}`, kind, title, object: { kind: 'project', id: p.id, name: p.name }, state: 'succeeded', result, endedAt: ago(0) });
  const up = (p: Project) => put(p, { state: 'running', missing: undefined, parts: p.parts.map((x) => ({ ...x, wanted: true, now: running(x.number ?? 3000) })), ports: p.ports.map((x) => ({ ...x, running: true })) });

  handle('projects.list', () => ({ projects: list }));
  stream('projects.watch', (_, s) => { watchers.add(s); s.send({ projects: list }); return () => watchers.delete(s); });
  handle('projects.get', need);
  handle('projects.templates', () => templates);
  handle('projects.template', (i) => ({ ...templates.find((x) => x.id === (i as { template: string }).template)!, files: [{ path: 'README.md', content: '# Hello\n\nStart it in NOVA, or see below.\n' }, { path: '.gitignore', content: '.env\nnode_modules/\n' }] }));
  handle('projects.room', () => ({ parent: home, memory: 600 * 2 ** 20, total: 2 ** 31, disk: 2 ** 34 }));
  handle('projects.create', (i) => {
    const { template: id, name, anyway } = i as { template: string; name: string; anyway?: boolean };
    const x = templates.find((y) => y.id === id)!;
    if (list.some((p) => p.name === name)) throw fault('PRJ-01-E2', `There is already a folder called “${name}”.`, { next: 'Bring it in as a project, or choose another name.', data: { name, path: `${home}/${name}` } });
    if (x.buildMB > 600 && !anyway) throw fault('PRJ-01-E3', 'This template needs 1 GB while building, and 600 MB are free.', { next: 'Choose a lighter template, or end something first.' });
    const port = 3010 + list.length;
    const p = make({ id: `new${++n}`.padEnd(8, '0'), name, origin: id, ...x.stack, activeAt: ago(0), createdAt: ago(0), parts: x.parts.map((y) => ({ ...y, number: port, wanted: true })), ports: x.parts.map((y) => ({ port, part: y.id, name: y.name, running: true, open: false })) });
    list = [p, ...list];
    if (p.parts.length) up(p); else tell();
    emit('project.created', { kind: 'project', id: p.id, name });
    return { project: p.id, job: done(p, 'projects.create', `Create “${name}”`, { project: p.id, port: p.parts.length ? port : undefined, repository: 'made' }) };
  });
  const remove = (p: Project) => { list = list.filter((x) => x.id !== p.id); tell(); emit('project.deleted', { kind: 'project', id: p.id, name: p.name }); };
  handle('projects.undo', (i) => { const p = need(i); remove(p); return { removed: [{ kind: 'entry', name: p.name }], stayed: [], undo: 'u1' }; });
  handle('projects.look', (i): Look => {
    const dir = (i as { dir: string }).dir;
    if (dir.includes('nowhere')) throw fault('PRJ-FOLDER', 'This folder does not exist.', { next: 'Look at the path.', status: 404 });
    return {
      path: dir, name: dir.split('/').pop()!, owner: 'robin', mine: true, writable: true, repo: true, existing: list.find((p) => p.dir === dir)?.id, partial: false, ms: 12,
      apps: [{ dir: '', name: 'web', language: 'node', framework: 'express', weight: 80, evidence: [{ file: 'package.json', says: 'dependency', value: 'express' }], parts: [{ id: 'web', name: 'web', command: 'npm start', port: true }], others: [], services: ['postgresql'], manager: 'npm' }],
      variables: [{ name: 'DATABASE_URL', set: false, needed: true, file: '.env.example', line: 1 }], running: [{ port: 4000, pid: 77, name: 'node', dir }],
    };
  });
  handle('projects.import', (i) => {
    const { source, dir, address, name, trusted } = i as { source: Project['source']; dir?: string; address?: string; name?: string; trusted?: boolean };
    const p = make({ id: `imp${++n}`.padEnd(8, '0'), name: name ?? 'shop', source, origin: address ?? dir ?? '', dir: dir ?? `${home}/shop`, framework: 'express', trusted: !!trusted, state: 'incomplete', missing: trusted ? 'dependencies' : 'trust', parts: [web(3005, { command: 'npm start' })], ports: [{ port: 3005, part: 'web', name: 'web', running: false, open: false }] });
    list = [p, ...list];
    tell();
    return source === 'folder' ? { projects: [p.id] } : { projects: [], job: done(p, 'projects.import', 'Bring in shop', { projects: [p.id] }) };
  });
  handle('projects.trust', (i) => put(need(i), { trusted: (i as { trusted: boolean }).trusted, missing: undefined, state: 'ready' }));
  handle('projects.detect', () => ({ apps: [] }));
  handle('projects.edit', (i) => {
    const { project: _, detected: __, parts, ...rest } = i as Partial<Project> & { project: string; detected?: boolean };
    const p = need(i);
    return put(p, { ...rest, ...(parts && { parts: parts.map((x) => ({ ...p.parts.find((y) => y.id === x.id), ...x, wanted: false })) }) });
  });
  let rows: Row[] = [
    { name: 'DATABASE_URL', needed: true, asked: true, file: '.env.example', line: 2 }, { name: 'API_URL', from: 'nova', value: 'api.example/v1', needed: false, asked: true, file: 'app.py', line: 4, hint: 'address' },
    { name: 'LOG_LEVEL', from: 'file', needed: false, asked: true, file: 'app.py', line: 9 }, { name: 'MAIL_TOKEN', from: 'secret', secret: 's3', needed: false, asked: false, private: true },
  ];
  handle('projects.environment', (i): Environment => {
    const env = (i as { env?: Env }).env ?? 'development';
    const mine = need(i).id === 'shopapi1' && env === 'development' ? rows : [];
    return { env, rows: mine, stale: mine.some((r) => r.name === 'API_URL' && r.value !== 'api.example/v1') ? ['web'] : [], counts: { development: mine.length && rows.filter((r) => r.from).length } };
  });
  handle('projects.variables.set', (i): VariableSet => {
    const x = i as { name: string; value?: string; secret?: boolean; remove?: boolean };
    const was = rows.find((r) => r.name === x.name);
    const { value: _, ...rest } = was ?? { name: x.name, needed: false, asked: false };
    rows = [...rows.filter((r) => r !== was), ...(x.remove ? [] : [{ ...rest, needed: false, ...(x.secret ? { from: 'secret' as const, secret: 's9' } : { from: 'nova' as const, value: x.value }) }])];
    const p = need(i);
    emit('project.variables-changed', { kind: 'project', id: p.id, name: p.name });
    return x.secret ? { stored: [{ id: 's9', env: 'development', version: 1, new: true }] } : { before: { development: was?.value ?? null } };
  });
  handle('projects.variables.earlier', () => ({ values: [
    { value: 'https://shop.example', at: new Date(Date.now() - 3_600_000).toISOString(), by: 'Ada' },
    { value: 'http://localhost:3000', at: new Date(Date.now() - 86_400_000).toISOString(), by: 'Ben' },
  ] }));
  handle('projects.variables.file', (i) => ({ file: (i as { file: string }).file, count: 1, absent: ['MAIL_TOKEN'] }));
  handle('projects.start', (i) => {
    const p = need(i);
    if (p.id === 'shopapi1' && !(i as { freePorts?: boolean }).freePorts) throw fault('PRJ-04-E1', 'Port 3001 is already used by “node”.', { next: 'Use another port, or end that program.', data: { port: 3001, part: 'web', project: p.id, free: 3003 } });
    up(p);
    return done(p, 'projects.start', `Start “${p.name}”`, { project: p.id, port: p.parts[0]?.number });
  });
  handle('projects.stop', (i, c) => { const p = need(i); c.confirm('Disrupt', p.name); return put(p, { state: 'ready', parts: p.parts.map((x) => ({ ...x, wanted: false, now: { phase: 'ended', reason: 'stop', code: 0, restarts: 0, startedAt: ago(5), endedAt: ago(0) } })), ports: p.ports.map((x) => ({ ...x, running: false })) }); });
  handle('projects.restart', (i, c) => { c.confirm('Disrupt', need(i).name); const p = up(need(i)); return done(p, 'projects.start', `Restart “${p.name}”`, { project: p.id }); });
  stream('projects.log', (_, s) => {
s.send({ seq: 1, live: true, entries: ['▲ Next.js 16', '✓ Ready in 1.2 s', 'GET / 200'].map((text, k) => ({ id: String(k), at: ago(50 - k), text, level: 'info' })) });
  });
  handle('projects.ports.set', (i) => {
    const { part, port } = i as { part: string; port: number };
    const p = need(i);
    const other = list.find((x) => x.id !== p.id && x.ports.some((y) => y.port === port));
    if (other) throw fault('PRJ-14-E1', `Port ${port} belongs to the project “${other.name}”.`, { next: 'Choose another one.' });
    const to = port || 3042;
    put(p, { ports: p.ports.map((x) => (x.part === part ? { ...x, port: to } : x)) });
    return { port: to, restart: p.state === 'running' };
  });
  handle('projects.delete.plan', (i): Plan => {
    const p = need(i);
    return { project: p.id, name: p.name, parts: p.parts.filter((x) => x.now?.phase === 'ready').map((x) => x.name), ports: p.ports.map((x) => x.port), folder: p.dir, canFolder: true, with: [], bytes: 48_200_000, files: 1312, newest: ago(90), partial: false, git: { known: true, host: 'github.com', unsent: 2, changed: 1 } };
  });
  handle('projects.delete', (i, c) => {
    const p = need(i);
    c.confirm('Destroy', p.name);
    c.fresh();
    const { folder } = i as { folder?: boolean };
    remove(p);
    const f = { kind: 'folder', name: p.dir, bytes: 48_200_000 };
    return done(p, 'projects.delete', `Delete “${p.name}”`, { removed: [{ kind: 'programs' }, { kind: 'ports' }, ...(folder ? [f] : []), { kind: 'entry', name: p.name }], stayed: folder ? [] : [f], ...(folder && { undo: 'u2' }) });
  });

  let members: Member[] = [
    { person: 'robin', name: 'Robin Example', role: 'Owner', account: true, whole: true, single: false, self: true, may: false }, { person: 'kim', name: 'Kim Example', role: 'Developer', account: true, whole: false, single: false, self: false, may: true },
  ];
  const others: Member[] = [{ person: 'lee', name: 'Lee Example', account: false, whole: false, single: false, self: false, may: true }];
  handle('projects.members', (): Members => ({ members, may: true, roles: ['Developer', 'Operator', 'Viewer', 'Guest'], people: others.filter((o) => !members.some((x) => x.person === o.person)), roster: true, account: 'robin' }));
  handle('projects.members.set', (i): MemberSet => {
    const x = i as { person: string; role: string; anyway?: boolean };
    const was = members.find((y) => y.person === x.person) ?? others.find((y) => y.person === x.person)!;
    if (x.role === 'Developer' && !was.account && !x.anyway) throw fault('PRJ-07-E1', `${was.name} has no account on this server.`, { next: 'Terminal and files need one.', status: 409, data: { name: was.name, manage: true } });
    members = [...members.filter((y) => y !== was), { ...was, role: x.role }];
    emit('project.member-changed', { kind: 'project', id: need(i).id, name: '' });
    return { person: was.person, name: was.name, before: was.role ?? '', role: x.role };
  });
  handle('projects.members.remove', (i, c): MemberSet => {
    const was = members.find((y) => y.person === (i as { person: string }).person)!;
    c.confirm('Disrupt', was.name);
    members = members.filter((y) => y !== was);
    emit('project.member-changed', { kind: 'project', id: need(i).id, name: '' });
    return { person: was.person, name: was.name, before: was.role ?? '', role: '' };
  });
  let points: ReadyPoint[] = [{ id: 'backup', state: 'open' }, { id: 'secrets', state: 'ok' }, { id: 'logs', state: 'ok' }, { id: 'certificate', state: 'unknown', reason: { code: 'PRJ-13-E1', message: 'The certificate could not be checked.' } as never }];
  let level: Ready['level'] | '' = '';
  const ready = (): Ready => ({ level: level || 'public', own: !!level, ready: points.every((x) => x.state === 'ok' || x.decided), points });
  handle('projects.readiness', ready);
  handle('projects.readiness.level', (i) => { level = (i as { level: Ready['level'] }).level; return ready(); });
  handle('projects.readiness.decide', (i) => {
    const x = i as { point: string; as: string; note: string };
    points = points.map((y) => (y.id === x.point ? { ...y, decided: x.as ? { as: x.as as 'elsewhere', note: x.note, by: 'Robin Example', at: ago(0) } : undefined } : y));
    return ready();
  });
  handle('projects.rest.look', (i): RestPlan => { const p = need(i); return { project: p.id, name: p.name, parts: p.parts.map((x) => x.name), ports: p.ports.map((x) => x.port), apps: [], addresses: ['www.example.org'], depends: p.id === 'website1' ? [{ name: 'shop-api', what: 'port', says: 'shop-api uses port 3000 of website.' }] : [], uses: [], backups: true }; });
  handle('projects.rest', (i, c) => {
    const p = need(i);
    c.confirm('Disrupt', p.name);
    put(p, { state: 'archived', parts: p.parts.map((x) => ({ ...x, wanted: false, now: undefined })) });
    return done(p, 'projects.rest', `Put “${p.name}” to rest`, { project: p.id, copy: 'c1', stopped: ['web'], ports: [3000], notes: [] });
  });
  handle('projects.wake', (i) => { const p = need(i); up(p); return done(p, 'projects.wake', `Wake “${p.name}”`, { project: p.id, stopped: [], ports: [], notes: [] }); });

  let last: DepsOut = { manager: 'npm', changed: 312, total: 312, ms: 18_400, ran: [], asks: [{ package: 'sharp', commands: ['node install/check'], known: false }], weaknesses: [{ package: 'lodash', severity: 'high', fix: true }], checked: true, loose: false, undo: true };
  let use = '24.1.0';
  handle('projects.runtimes', (i): Needs => {
    const p = need(i);
    if (p.language === 'python') return { needs: [{ lang: 'python', name: 'Python', wish: '3.11', files: [], clash: false, use: '3.11.9' }], sets: [], confined: true, last: {}, env: { state: 'broken', place: 'inside', path: `${p.dir}/.venv`, name: '.venv', yours: false } };
    if (p.language !== 'node') return { needs: [], sets: [], confined: true, last: {} };
    return { needs: [{ lang: 'node', name: 'Node.js', wish: '24', file: '.node-version', files: [{ lang: 'node', file: '.node-version', text: '24' }], clash: false, use }], sets: [{ manager: 'npm', file: 'package.json', lock: 'package-lock.json', lang: 'node', state: 'ok', works: true }], confined: true, last: p.trusted ? { npm: last } : {} };
  });
  handle('projects.runtimes.set', (i) => { use = (i as { version: string }).version; emit('project.changed', { kind: 'project', id: need(i).id, name: '' }); return { before: [] }; });
  handle('projects.dependencies.plan', () => ({ plan: 'plan1', changes: [{ name: 'next', from: '16.0.0', to: '16.1.2' }, { name: 'zod', to: '4.2.0' }] }));
  handle('projects.dependencies.install', (i) => {
    const { allow } = i as { allow?: string[] };
    if (allow) last = { ...last, ran: allow, asks: [] };
    emit('project.dependencies-installed', { kind: 'project', id: need(i).id, name: '' });
    return done(need(i), 'projects.dependencies', 'Install dependencies', last);
  });
  handle('projects.dependencies.restore', () => ({}));

  const offer = (lang: string, version: string, more = {}) => ({ lang, version, lts: false, recommended: false, supported: true, end: '2028-04-30T00:00:00Z', size: 30e6, installed: false, noBuild: false, ...more });
  let runtimes: Runtimes = {
    installed: [
      { lang: 'node', version: '24.1.0', path: '', size: 190e6, supported: true, endsSoon: false, users: [{ id: 'website1', name: 'website', lang: 'node', version: '24.1.0' }] },
      { lang: 'node', version: '20.9.0', path: '', size: 180e6, supported: false, endsSoon: false, users: [] },
      { lang: 'python', version: '3.12.3', path: '/usr/bin', system: true, supported: true, endsSoon: false, users: [] },
    ],
    languages: [
      { id: 'node', name: 'Node.js', source: 'nodejs.org', offers: [offer('node', '26.2.0'), offer('node', '24.1.0', { lts: true, recommended: true, installed: true }), offer('node', '20.9.0', { supported: false, installed: true })] },
      { id: 'python', name: 'Python', source: 'github.com/astral-sh/python-build-standalone', offers: [offer('python', '3.14.2', { recommended: true })] },
    ],
    checked: ago(300), free: 21e9, storeSize: 420e6,
  };
  handle('runtimes.list', () => runtimes);
  handle('runtimes.refresh', () => ({}));
  handle('runtimes.install', (i) => {
    const v = i as { lang: string; version: string };
    runtimes = { ...runtimes, installed: [...runtimes.installed, { ...v, path: '', size: 90e6, supported: true, endsSoon: false, users: [] }], languages: runtimes.languages.map((l) => ({ ...l, offers: l.offers.map((o) => (o.lang === v.lang && o.version === v.version ? { ...o, installed: true } : o)) })) };
    return job({ id: `run${++n}`, kind: 'runtimes.install', title: `Install ${v.version}`, state: 'succeeded', result: {}, endedAt: ago(0) });
  });
  handle('runtimes.remove', (i) => {
    const v = i as { lang: string; version: string };
    const x = runtimes.installed.find((y) => y.lang === v.lang && y.version === v.version);
    if (x?.users.length) throw fault('RUN-06-E1', `Node.js ${v.version} is used by the project “${x.users[0]!.name}”.`, { next: 'Choose another version there first.' });
    runtimes = { ...runtimes, installed: runtimes.installed.filter((y) => y !== x) };
    return { freed: x?.size ?? 0 };
  });
  handle('runtimes.store.clear', () => { const freed = runtimes.storeSize; runtimes = { ...runtimes, storeSize: 0 }; return { freed }; });
});
