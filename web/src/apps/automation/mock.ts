import { defineMock, fault } from '@/mock';
import type { Brief, Details, Draft, Listing, OldTables, Preview, Run, Runs, Schedule } from './types.ts';

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const limits: Draft['limits'] = { seconds: 3600, retries: 0, repeatable: false, overlap: 'skip', priority: 'low', keepDays: 90, keepMb: 50 };
const schedule = (id: string, name: string, x: Partial<Schedule> = {}): Schedule => ({
  id, name, what: { kind: 'command', command: '/srv/shop/report.sh', vars: [] }, when: '0 3 * * *', words: 'Every day at 03:00', zone: 'Europe/Berlin', spread: 0, missed: 'once', limits,
  owner: 'owner', ownerName: 'Dana', account: 'dana', mine: true, paused: false, created: ago(9e6), changed: ago(9e5), next: ago(-30_000), waiting: 0, usualMs: 42_000, manage: true, run: true, ...x,
});
const brief = (r: Run): Brief => ({ id: r.id, state: r.state, at: r.began ?? r.planned, ended: r.ended, ms: r.ms, slow: r.slow, says: r.error?.message });

export default defineMock(({ handle, stream, emit, job, server }) => {
  const all = new Map<string, Schedule>([
    schedule('report', 'Nightly report', { project: 'shop', projectName: 'shop', what: { kind: 'command', command: './report.sh "$DAY"', vars: [{ name: 'DAY', value: 'yesterday', ask: true }], env: 'production' } }),
    schedule('clean', 'Clean up uploads', { words: 'Every 15 minutes', when: '*/15 * * * *', ownerName: 'Kim', owner: 'kim', account: 'kim', mine: false }),
    schedule('images', 'Clean up Docker', { what: { kind: 'nova', command: 'Clean up Docker: images, if unused and older than 7 days', source: 'containers.clean', input: '{"engine":"docker"}', vars: [] } }),
    schedule('refresh', 'Refresh prices', { what: { kind: 'request', request: { method: 'GET', url: 'https://shop.example.org/refresh' }, vars: [] }, paused: true, next: undefined, usualMs: 0 }),
    schedule('old', 'Count visitors', { ownerName: 'Lee', owner: 'lee', account: 'lee', mine: false, held: 'owner', says: 'It did not run, because the person whom it belongs to has no access any more.', next: undefined }),
  ].map((s) => [s.id, s]));
  const removed = new Map<string, Schedule>();
  let n = 0;
  const run = (of: string, state: Run['state'], s: number, x: Partial<Run> = {}): Run => ({
    id: `r${++n}`, schedule: of, name: all.get(of)!.name, ownerName: all.get(of)!.ownerName, state, planned: ago(s), began: ago(s), ended: ago(s - 42), ms: 42_000, account: all.get(of)!.account, counts: true, attempts: [{ began: ago(s), ended: ago(s - 42), code: 0 }], code: 0, cpuMs: 9000, peak: 80 << 20, size: 2000, last: ['12 orders'], ...x,
  });
  const runs: Run[] = [
    run('report', 'failed', 3600 * 9, { code: 1, attempts: [{ began: ago(32_400), code: 1, error: 'It ended with code 1.' }, { began: ago(32_300), code: 1, error: 'It ended with code 1.' }], error: { code: 'AUT-FAILED', message: 'It ended with code 1.', next: 'Look at the last lines of its output.', status: 409 } as Run['error'] }),
    ...[1, 2, 3, 4, 5].map((d) => run('report', 'succeeded', 32_400 + d * 86_400, d === 3 ? { slow: true, ms: 190_000 } : {})),
    run('clean', 'succeeded', 600), run('clean', 'skipped', 1500, { began: undefined, attempts: [], ms: 0, times: 3, last: [] }),
  ];
  const sorted = () => [...runs].sort((a, b) => b.planned.localeCompare(a.planned));
  const shown = (s: Schedule): Schedule => {
    const mine = sorted().filter((r) => r.schedule === s.id);
    const live = mine.find((r) => r.state === 'running');
    const last = mine.find((r) => ['succeeded', 'failed', 'missed', 'interrupted'].includes(r.state));
    return { ...s, running: live && brief(live), last: last && brief(last) };
  };
  const find = (id: unknown) => server.need(all.get(String(id)));
  const watchers = new Set<() => void>();
  const tell = () => watchers.forEach((f) => f());
  handle('automation.list', (): Listing => ({ schedules: [...all.values()].map(shown).sort((a, b) => a.name.localeCompare(b.name)), zone: 'Europe/Berlin', new: true, commands: true, missed: 'once', seconds: 3600, keepDays: 90 }));
  handle('automation.get', ({ id }): Details => {
    const s = shown(find(id));
    return { ...s, written: s.words, times: [1, 2, 3, 4, 5].map((d) => ago(-d * 86_400)), chart: sorted().filter((r) => r.schedule === s.id && r.ms > 0).reverse().map((r) => ({ id: r.id, at: r.planned, ms: r.ms, state: r.state, slow: r.slow })), trend: 0, suggest: 300, differs: false };
  });
  stream('automation.watch', (_, s) => {
    let i = 0;
    const send = () => s.send({ n: ++i });
    watchers.add(send);
    send();
    return () => watchers.delete(send);
  });
  handle('automation.preview', ({ when }): Preview => {
    if (/25:00/.test(String(when))) throw fault('AUT-TIME', '“25:00” is not a time.', { next: 'Write it like this: 23:30.', status: 422, data: { field: 'when' } });
    return { when: '0 3 * * *', words: String(when), times: [1, 2, 3, 4, 5].map((d) => ago(-d * 86_400)), start: false, close: /04:00/.test(String(when)) ? [{ name: 'Nightly backup', at: ago(-86_400), usualMs: 900_000 }] : [] };
  });
  handle('automation.sources', () => ({ snippets: [], tasks: [] }));
  const change = (s: Schedule, what: string) => { emit('schedule.changed', { kind: 'schedule', id: s.id, name: s.name }, { change: what }); tell(); return shown(s); };
  handle('automation.save', (i) => {
    const d = i as unknown as Draft & { seen?: string };
    if (/password=/.test(d.what.command ?? '')) throw fault('AUT-SECRET', 'This looks like it contains a password or a key.', { next: 'Store it as a secret of the project.', status: 422, data: { field: 'command' } });
    const old = d.id ? find(d.id) : undefined;
    const s = schedule(d.id ?? `n${++n}`, d.name, { ...old, ...d, id: d.id ?? `n${n}`, words: d.when, changed: ago(0), ...(!old && { usualMs: 0 }) });
    all.set(s.id, s);
    return change(s, old ? 'changed' : 'created');
  });
  handle('automation.pause', ({ id, paused }) => { const s = find(id); Object.assign(s, { paused, next: paused ? undefined : ago(-9000) }); return change(s, paused ? 'paused' : 'resumed'); });
  handle('automation.remove', ({ id }) => { const s = find(id); all.delete(s.id); removed.set(s.id, s); change(s, 'removed'); return {}; });
  handle('automation.restore', ({ id }) => { const s = server.need(removed.get(String(id))); all.set(s.id, s); return change(s, 'restored'); });
  handle('automation.runs', ({ id, show = 'all', before, limit = 50 }): Runs => {
    const l = sorted().filter((r) => (!id || r.schedule === id) && (!before || r.planned < String(before)) && (show === 'all' || (show === 'slow' ? r.slow : ['failed', 'missed', 'interrupted'].includes(r.state))));
    return { runs: l.slice(0, Number(limit)), more: l.length > Number(limit) };
  });
  handle('automation.runs.get', ({ run: id }) => server.need(runs.find((r) => r.id === id)));
  stream('automation.log', (_, s) => { s.send({ seq: 2, live: true, entries: [{ id: '1', text: 'started' }, { id: '2', text: 'report: no such table: orders', level: 'error' }] }); });
  stream('automation.try.log', (_, s) => { s.send({ seq: 1, live: true, entries: [{ id: '1', text: 'cat: orders.csv: No such file or directory' }] }); });
  const end = (r: Run, state: Run['state']) => { Object.assign(r, { state, ended: ago(0), ms: 1200 }); emit('run.finished', { kind: 'schedule', id: r.schedule, name: r.name }, { result: state }); tell(); };
  handle('automation.run', ({ id, as, name, inputs }, ask) => {
    ask.confirm('Disrupt', String(name));
    const s = find(id);
    if (as === 'trial') {
      return { look: { as: s.account!, steps: [{ name: 'Surroundings', tried: true, ok: true, says: ['It would run in /srv/shop.', 'It would be ended after 1 hour.'] }, { name: s.what.command ?? 'GET', tried: false, ok: false, says: ['The command would be run. It cannot say beforehand what it does.'] }], note: { code: 'AUT-08-E1', message: '1 of 2 steps cannot be tried without real effect.', next: `It was skipped: ${s.what.command}`, status: 409 } } };
    }
    const live = runs.find((r) => r.schedule === s.id && r.state === 'running');
    if (live) throw fault('AUT-RUNNING', 'It is running already.', { next: 'Watch the run that is there, or wait for its end.', data: { run: live.id } });
    const r = run(s.id, 'running', 0, { ended: undefined, ms: 0, by: 'owner', byName: 'Dana', inputs: inputs as Record<string, string>, last: [] });
    runs.push(r);
    tell();
    setTimeout(() => r.state === 'running' && end(r, 'succeeded'), server.delayMs * 40 + 8000);
    return { run: r.id, job: job({ id: `aut-${r.id}`, kind: 'automation.run', title: `Running “${s.name}”`, object: { kind: 'schedule', id: s.id, name: s.name }, canStop: true, stopEffect: '', state: 'succeeded' }) };
  });
  handle('automation.stop', ({ run: id, name }, ask) => { ask.confirm('Disrupt', String(name)); end(server.need(runs.find((r) => r.id === id)), 'stopped'); return {}; });
  handle('automation.try', (i) => {
    const d = i as unknown as Draft;
    const id = `try-${++n}`;
    const j = job({ id, kind: 'automation.try', title: `Trying “${d.name}”`, object: { kind: 'schedule', id: d.id ?? '', name: d.name }, canStop: true, stopEffect: '' });
    setTimeout(() => job(/missing|orders/.test(d.what.command ?? '')
      ? { id, state: 'failed', error: { code: 'AUT-01-E1', message: 'The trial ended with an error: file not found.', next: 'It ran in your home folder. Your terminal may have been in another folder: choose it, or write complete paths.', status: 409, data: { trial: id } } }
      : { id, state: 'succeeded', result: { trial: id, ms: 850 } }), server.delayMs * 4);
    return j;
  });
  const tables: OldTables = { watched: ago(6 * 86_400), tables: [
    { kind: 'own', path: 'crontab', account: 'dana', print: 'p1', jobs: [
      { line: 4, text: '0 3 * * * /home/dana/bin/count.sh >/dev/null 2>&1', when: '0 3 * * *', words: 'Every day at 03:00', next: ago(-9000), account: 'dana', command: '/home/dana/bin/count.sh >/dev/null 2>&1', silent: true, ran: ago(32_400), ranCount: 6, adopt: true },
      { line: 5, text: '99 * * * * broken', silent: false, ranCount: 0, adopt: false, odd: { code: 'AUT-02-E1', message: 'This line has an unusual form.', next: 'It is shown as it is.', status: 409 } },
    ] },
    { kind: 'system', path: '/etc/cron.d/reports', jobs: [{ line: 1, text: '0 6 * * 1 tom /opt/reports/run', when: '0 6 * * 1', words: 'Every Monday at 06:00', next: ago(-90_000), account: 'tom', command: '/opt/reports/run', silent: false, ranCount: 0, adopt: false, left: 'gone', found: true, project: 'shop', projectName: 'shop-api' }] },
  ] };
  handle('automation.tables', () => tables);
  handle('automation.adopt', ({ line, name, collect }) => {
    const j = server.need(tables.tables[0]!.jobs.find((x) => x.line === line));
    const s = schedule(`a${++n}`, String(name), { what: { kind: 'command', command: collect ? '/home/dana/bin/count.sh' : j.command, vars: [{ name: 'PATH', value: '/usr/bin:/bin' }] }, origin: { path: 'crontab', where: 'taken', at: ago(0) }, missed: 'never', usualMs: 0 });
    Object.assign(j, { schedule: s.id, adopt: false });
    all.set(s.id, s);
    return change(s, 'adopted');
  });
  handle('automation.give-back', ({ id }) => {
    const s = find(id);
    for (const j of tables.tables[0]!.jobs) if (j.schedule === id) Object.assign(j, { schedule: undefined, adopt: true });
    all.delete(s.id);
    change(s, 'given-back');
    return { appended: false };
  });
});
