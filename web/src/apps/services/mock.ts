import { defineMock, fault } from '@/mock';
import type { Change, Details, Failure, Listing, Plan, Power, Service, Settings, Timer, Told, Trial, Verb } from './types.ts';

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const svc = (name: string, x: Partial<Service> = {}): Service => ({
  unit: `${name}.service`, name, title: name, group: 'mine', state: 'running', since: ago(86_400), memory: 60 << 20, can: ['restart', 'stop'], triggers: [], restarts: 0, atStart: 'enabled', mode: 'server', ...x,
});
const short = (unit: unknown) => String(unit).replace(/\.service$/, '');

export default defineMock(({ handle, stream, emit, job, server }) => {
  const list = new Map<string, Service>([
    svc('shop-worker', { title: 'Sends the mails of the shop', project: { id: 'shop', name: 'shop' }, own: true, missing: true, mode: 'needed' }),
    svc('import', { title: 'Nightly import', state: 'failed', since: ago(700), memory: 0, can: ['start'], restarts: 4, exit: { code: 203, signal: false, at: ago(700), text: 'It ended with code 203.', cause: 'Its program was not found or is not executable.' } }),
    svc('report', { title: 'Weekly report', state: 'waits', memory: 0, can: ['start', 'stop'], triggers: [{ name: 'report.timer', armed: true }], atStart: 'static' }),
    svc('nginx', { title: 'A high performance web server', known: 'nginx', group: 'applications', can: ['reload', 'restart', 'stop'], memory: 24 << 20 }),
    svc('postgresql', { title: 'PostgreSQL RDBMS', known: 'postgres', group: 'applications', state: 'done', memory: 0 }),
    svc('ssh', { title: 'OpenBSD Secure Shell server', known: 'ssh', group: 'system', vital: 'ssh', can: ['reload', 'restart'], memory: 8 << 20, triggers: [{ name: 'ssh.socket', armed: true }] }),
    svc('dbus', { title: 'D-Bus System Message Bus', known: 'dbus', group: 'system', vital: 'core', can: [], atStart: 'static' }),
    svc('cron', { title: 'Regular background program processing daemon', known: 'cron', group: 'system' }),
    svc('ModemManager', { title: 'Modem Manager', known: 'modem', group: 'system', state: 'off', memory: 0, can: ['start'], atStart: 'disabled' }),
    svc('syncthing', { title: 'Syncthing', group: 'personal', can: [] }),
  ].map((s) => [`${s.group === 'personal' ? 'own ' : ''}${s.unit}`, s]));
  let changes: Change[] = [];
  const watchers = new Set<() => void>();
  const tell = () => watchers.forEach((f) => f());
  const find = (unit: string) => server.need(list.get(unit));
  const listing = (group: string, sort: string): Listing => {
    const all = [...list.values()];
    const rank = ['failed', 'stopping', 'starting', 'running', 'waits', 'done', 'off', 'masked'];
    const counts: Record<string, number> = { mine: 0, applications: 0, system: 0, failed: 0, personal: 0 };
    for (const s of all) { counts[s.group]!++; if (s.state === 'failed') counts['failed']!++; }
    const fits = (s: Service) => group === 'all' || group === s.group || ((!group || group === 'failed') && s.state === 'failed') || (!group && s.group === 'mine');
    const now = Date.now();
    return {
      services: all.filter(fits).sort((a, b) => (sort === 'memory' ? b.memory - a.memory : sort === 'state' ? rank.indexOf(a.state) - rank.indexOf(b.state) : 0) || a.name.localeCompare(b.name)),
      counts, changes: changes.map((c) => ({ ...c, left: Math.max(0, Math.round((Date.parse(c.until) - now) / 1000)) })), now: new Date(now).toISOString(), minutes: 2,
    };
  };
  handle('services.list', ({ group = '', sort = 'state' }) => listing(String(group), String(sort)));
  stream('services.watch', (input: Record<string, unknown>, s) => {
    let seq = 0;
    const send = () => s.send({ seq: ++seq, ...listing(String(input['group'] ?? ''), String(input['sort'] ?? 'state')) });
    watchers.add(send);
    send();
    return () => watchers.delete(send);
  });
  handle('services.get', ({ unit }): Details => {
    const s = find(String(unit));
    const others = s.name === 'postgresql' ? ['shop-worker.service'] : [];
    return { ...s, file: `/usr/lib/systemd/system/${s.unit}`, account: 'www-data', aliases: [], needs: [], neededBy: others, conflicts: [], ports: s.name === 'nginx' ? [80, 443] : [], effects: { stop: { others }, restart: { others }, reload: { others: [] } } };
  });
  let n = 0;
  const run = (verb: Verb) => ({ unit, also = [] }: Record<string, unknown>) => {
    const s = find(String(unit));
    if (s.vital) throw fault('SVC-02-E3', 'Stopping SSH could lock everyone out.', { next: 'Only a restart with a timer is offered.' });
    const id = `svc-${++n}`;
    const object = { kind: 'service', id: s.unit, name: s.name };
    const j = job({ id, kind: `services.${verb}`, title: `${verb} ${s.name}`, object, canStop: false, stopEffect: '', step: 'Watching whether it keeps running' });
    setTimeout(() => {
      if (s.name === 'import' && verb === 'start') {
        job({ id, state: 'failed', error: { code: 'SVC-02-E2', message: 'The service ended after 1 second.', next: 'Its program was not found or is not executable.', status: 409, data: { unit: s.unit } } });
        return;
      }
      if (s.name === 'nginx' && verb !== 'stop') {
        job({ id, state: 'failed', error: { code: 'SVC-02-E1', message: 'nginx would not start again: line 14 contains an error.', next: 'The restart does not take place, and the old process keeps running.', status: 409, detail: 'unknown directive "sever"', data: { file: '/etc/nginx/sites-enabled/shop', line: '14' } } });
        return;
      }
      s.triggers = s.triggers.map((x) => ((also as string[]).includes(x.name) ? { ...x, armed: false } : x));
      const wakes = verb === 'stop' ? s.triggers.filter((x) => x.armed).map((x) => x.name) : [];
      Object.assign(s, verb === 'stop' ? { state: wakes.length ? 'waits' : 'off', memory: 0, can: ['start'] } : { state: 'running', memory: 60 << 20, can: ['restart', 'stop'] }, { since: ago(0) });
      job({ id, state: 'succeeded', result: { unit: s.unit, state: s.state, wakes, tested: false, reset: false } });
      emit('service.state-changed', object, { to: s.state, reason: 'asked' });
      tell();
    }, server.delayMs * 4);
    return j;
  };
  for (const v of ['start', 'reload'] as const) handle(`services.${v}`, run(v));
  for (const v of ['stop', 'restart'] as const) handle(`services.${v}`, (i, c) => { c.confirm('Disrupt', short(i.unit)); return run(v)(i); });
  const settle = (state: Change['state'], reason?: Change['reason']) => ({ id }: Record<string, unknown>) => {
    const c = server.need(changes.find((x) => x.id === id));
    if (state === 'confirmed' && !proven) throw fault('SAFETY-NO-PROOF', 'No new connection has arrived since the change.', { next: 'Open a second SSH connection, or sign in at the provider’s console, and confirm again.' });
    Object.assign(c, { state, reason, settled: ago(0) });
    tell();
    return c;
  };
  let proven = false;
  handle('services.confirm', settle('confirmed'));
  handle('services.take-back', settle('returned', 'person'));
  handle('services.restart-vital', ({ unit, minutes = 2 }, ask) => {
    ask.confirm('Critical', short(unit));
    ask.fresh();
    const c: Change = { id: `c${++n}`, unit: String(unit), action: 'restart', began: ago(0), until: ago(-60 * Number(minutes)), left: 60 * Number(minutes), state: 'waiting', restored: [String(unit)] };
    changes = [c, ...changes];
    tell();
    return c;
  });
  // Only for tests: a new connection arrives, or the time is up.
  handle('mock.connect', () => { proven = true; });
  handle('mock.timeUp', () => { Object.assign(changes[0]!, { state: 'returned', reason: 'timer', settled: ago(0) }); tell(); });
  handle('services.protect', ({ unit, on }, ask) => {
    ask.confirm('Critical', short(unit));
    ask.fresh();
    const s = find(String(unit));
    Object.assign(s, on ? { vital: 'chosen', can: ['restart'] } : { vital: undefined, can: ['restart', 'stop'] });
    tell();
    return [];
  });
  handle('services.start-mode', ({ unit, mode }) => {
    const s = find(String(unit));
    const before = s.mode;
    Object.assign(s, { mode, missing: false });
    tell();
    return { unit, before, mode };
  });
  handle('services.remove', ({ unit }, ask) => { ask.confirm('Disrupt', short(unit)); list.delete(String(unit)); tell(); return {}; });
  handle('services.mark-seen', ({ unit, on }) => { find(String(unit)).seen = !!on; return {}; });
  handle('services.failures', () => ({
    failures: [...list.values()].filter((s) => s.state === 'failed').map((s): Failure => ({ ...s, cause: { id: 'missing', text: 'Something that it needs was not found.', next: 'Look for /opt/import, or correct the path.', line: 'exec: /opt/import: not found' }, times: 4, others: [], lines: ['Starting', 'exec: /opt/import: not found'] })),
    past: [{ unit: 'nginx.service', name: 'nginx', times: 2, last: ago(200_000), cause: 'port' }],
  }));
  let stale = true;
  const addition: Record<string, string> = {};
  const older: Record<string, Settings['versions']> = {};
  const printOf = (u: string) => `p${(addition[u] ?? '').length}-${older[u]?.length ?? 0}`;
  handle('services.load', () => { stale = false; return {}; });
  handle('services.explain', ({ unit }): Told => {
    const u = String(unit);
    const file = `/usr/lib/systemd/system/${u}`;
    return {
      unit: u, files: [{ path: file, text: '[Service]\nExecStart=/usr/bin/shop\nMemoryMax=500M\n', kind: 'package' }, { path: `/etc/systemd/system/${u}.d/50-nova.conf`, text: '[Service]\nMemoryMax=1G\nEnvironment=DB_PASSWORD=[hidden]\n', kind: 'nova' }],
      settings: [{ n: 2, section: 'Service', key: 'ExecStart', value: '/usr/bin/shop', path: file }, { n: 3, section: 'Service', key: 'MemoryMax', value: '500M', path: file, over: '50-nova.conf' }, { n: 2, section: 'Service', key: 'MemoryMax', value: '1G', path: `/etc/systemd/system/${u}.d/50-nova.conf` }],
      hidden: [], stale: stale ? { code: 'SVC-04-E1', message: 'The settings on the disk are newer than those in use.', next: 'Load them.', status: 409 } : undefined, programs: ['/usr/bin/shop'], mode: find(u).mode, starters: [],
      past: [{ at: ago(4000), kind: 'restarted', reason: 'asked', by: 'Mira' }, { at: ago(90_000), kind: 'failed', reason: 'memory' }],
    };
  });
  handle('services.settings', ({ unit }): Settings => {
    const u = String(unit);
    const mem = /MemoryMax=(.*)/.exec(addition[u] ?? '')?.[1];
    return {
      unit: u, text: addition[u] ?? '', print: printOf(u), versions: older[u] ?? [], files: [], runs: find(u).state === 'running', vital: find(u).vital, root: false,
      form: [{ key: 'Restart', value: 'on-failure', from: `/usr/lib/systemd/system/${u}`, ours: false }, { key: 'MemoryMax', value: mem ?? '', from: mem && '50-nova.conf', ours: !!mem }, { key: 'PrivateTmp', value: '', ours: false }],
      known: [{ section: 'Service', key: 'Restart', kind: 'choice', list: false, values: ['no', 'on-failure', 'always'], offered: true }, { section: 'Service', key: 'MemoryMax', kind: 'size', list: false, offered: true }, { section: 'Service', key: 'PrivateTmp', kind: 'bool', list: false, offered: true }, { section: 'Service', key: 'Environment', kind: 'variable', list: true, offered: true }],
    };
  });
  handle('services.settings.set', ({ unit, text, values, later, seen }, ask) => {
    const u = String(unit);
    if (seen !== printOf(u)) throw fault('SVC-CHANGED', 'Somebody has changed these settings in the meantime.', { next: 'Look at them again, then make your change.' });
    const mem = (values as Record<string, string> | undefined)?.['MemoryMax'];
    if (mem === 'much') throw fault('INVALID', '“much” is not allowed here. Write a size such as 500M.', { data: { field: 'MemoryMax' } });
    if (String(text ?? '').includes('Banana')) throw fault('SVC-06-E1', 'Line 2: “Banana” is not a setting of systemd.', { next: 'Possible is: ExecStart.', data: { field: 'text', line: 2 } });
    ask.confirm('Critical', short(unit));
    ask.fresh();
    older[u] = [{ id: `v${++n}`, at: ago(0), person: 'Mira', text: addition[u] ?? '' }, ...(older[u] ?? [])];
    addition[u] = text !== undefined ? String(text) : `[Service]\nMemoryMax=${mem ?? ''}\n`;
    const id = `set-${n}`;
    const j = job({ id, kind: 'services.settings', title: `Changing the settings of ${short(u)}`, object: { kind: 'service', id: u, name: short(u) }, canStop: false, stopEffect: '', step: 'Testing the settings' });
    setTimeout(() => job({ id, state: 'succeeded', result: { unit: u, restarted: !later, version: 'v', settings: ['MemoryMax'] } }), server.delayMs * 4);
    return j;
  });
  const timer = (name: string, x: Partial<Timer>): Timer => ({ unit: `${name}.timer`, name, title: '', group: 'system', service: `${name}.service`, on: true, mode: 'server', words: [{ kind: 'text', text: 'every day at 06:00' }], written: 'every day at 06:00', next: [1, 2, 3].map((d) => ago(-86_400 * d)), last: ago(9000), result: 'success', catchUp: true, spread: 0, changed: false, may: ['run', 'pause', 'change'], near: [], ...x });
  const timers = [timer('logrotate', { title: 'Daily rotation of log files', near: ['man-db.timer'] }), timer('man-db', { title: 'Daily man-db regeneration', may: [] }), timer('report', { words: [{ kind: 'boot', minutes: 15 }, { kind: 'every', minutes: 60 }], written: '', result: 'failed' })];
  handle('services.timers', () => timers);
  handle('services.timers.preview', ({ when }) => {
    if (!/every|\*|\d/.test(String(when))) throw fault('SVC-09-E1', 'This time is not understood.', { next: 'Write it like this: every day at 03:00.', data: { field: 'when' } });
    return { words: [{ kind: 'text', text: String(when) }], next: [ago(-3600), ago(-90_000)] };
  });
  handle('services.timers.set', ({ unit, when, every, reset }, ask) => {
    ask.confirm('Critical', String(unit));
    const x = server.need(timers.find((y) => y.unit === unit));
    Object.assign(x, reset ? { changed: false } : { changed: true, written: when ?? '', words: when ? [{ kind: 'text', text: when }] : [{ kind: 'every', minutes: every }] });
    return x;
  });
  handle('services.timers.pause', ({ unit, on }) => Object.assign(server.need(timers.find((y) => y.unit === unit)), { on }));
  handle('services.programs', () => [{ pid: 812, began: '44', dir: '/home/mira/bot', text: '/usr/bin/node bot.js', vars: ['BOT_TOKEN', 'PORT'], ports: [3100] }]);
  handle('services.try', (i) => {
    const id = `try-${++n}`;
    const c = String(i['command']);
    const bad = c.includes('broken');
    const j = job({ id, kind: 'services.try', title: 'Trying', object: { kind: 'service', id: 'trial', name: 'bot' }, canStop: true, stopEffect: 'The program is ended.', step: 'Running the program for ten seconds' });
    const out: Trial = {
      alive: !bad, left: false, code: bad ? 1 : 0, ms: bad ? 120 : 10_000, ports: bad ? [] : [3100], lines: bad ? ['Error: Cannot find module'] : ['Listening on 3100'], command: c.split(' '), shell: false, without: [], suggest: { name: 'bot', dir: String(i['dir'] ?? '') },
      ...(bad && { problem: { code: 'SVC-05-E1', message: 'The program ended with an error during the trial.', next: 'Write the complete path.', status: 409 }, cause: { id: 'missing', text: 'Something that it needs was not found.', next: '' } }),
      ...(c.includes('nginx') && { exists: { unit: 'nginx.service', name: 'nginx', state: 'running' as const } }),
    };
    setTimeout(() => job({ id, state: 'succeeded', result: out }), server.delayMs * 4);
    return j;
  });
  const create = (i: Record<string, unknown>) => {
    const name = String(i['name']);
    const unit = `nova-own-${name}.service`;
    const id = `make-${++n}`;
    const j = job({ id, kind: 'services.create', title: `Creating the service ${name}`, object: { kind: 'service', id: unit, name }, canStop: false, stopEffect: '', step: 'Watching whether it keeps running' });
    setTimeout(() => { list.set(unit, { ...svc(name, { title: String(i['title'] || name), own: true }), unit }); tell(); job({ id, state: 'succeeded', result: { unit, file: `/etc/systemd/system/${unit}`, result: 'success' } }); }, server.delayMs * 4);
    return j;
  };
  handle('services.create', create);
  handle('services.create-as', (i, ask) => { ask.confirm('Critical', String(i['name'])); ask.fresh(); return create(i); });
  let plan: Plan | undefined;
  handle('server.power.look', (): Power => ({
    server: 'atlas', work: [{ title: 'Backup of shop', person: 'Mira', blocks: true }], hindrances: [], people: [{ name: 'Jonas', signed: true, shells: 2 }], missing: [...list.values()].filter((s) => s.missing), encrypted: true, window: ago(-40_000), plan,
    blocked: { code: 'SVC-13-E1', message: 'A backup is running. Restarting now could damage the system.', next: 'Wait for its end.', status: 409 },
  }));
  handle('server.power.set', (i, ask) => {
    ask.confirm('Critical', 'atlas');
    ask.fresh();
    plan = { id: 'p1', action: i['action'] as Plan['action'], at: String(i['at'] ?? ago(-60)), person: 'Mira', reason: String(i['reason'] ?? ''), state: i['wait'] ? 'blocked' : 'planned', waits: i['wait'] ? 'A backup is running.' : undefined, missing: [] };
    return plan;
  });
  handle('server.power.cancel', () => (plan = { ...plan!, state: 'canceled' }));
  // Only for tests: the server goes down.
  handle('mock.goDown', () => { plan = { ...plan!, state: 'going' }; emit('server.restarting', { kind: 'server', id: 'server', name: 'atlas' }, {}); });
});
