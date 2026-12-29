import { defineMock, fault } from '@/mock';
import type { Change, Details, Listing, Service, Verb } from './types.ts';

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const svc = (name: string, x: Partial<Service> = {}): Service => ({
  unit: `${name}.service`, name, title: name, group: 'mine', state: 'running', since: ago(86_400), memory: 60 << 20, can: ['restart', 'stop'], triggers: [], restarts: 0, atStart: 'enabled', ...x,
});
const short = (unit: unknown) => String(unit).replace(/\.service$/, '');

export default defineMock(({ handle, stream, emit, job, server }) => {
  const list = new Map<string, Service>([
    svc('shop-worker', { title: 'Sends the mails of the shop', project: { id: 'shop', name: 'shop' } }),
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
});
