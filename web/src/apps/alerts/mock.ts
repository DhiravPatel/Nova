import { defineMock, fault, type MockApi, type MockStream } from '@/mock';
import type { Alert, AlertDetail, Channel, Choices, Delivery, Floods, Life, Own, OwnIn, Preview, QuietTime, Report, Rule, Step } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const HOUR = 3_600_000;
const wave = (base: number, rise: number): [number, number][] => Array.from({ length: 60 }, (_, i) => [Date.now() - (60 - i) * 120_000, base + (i / 60) * rise + Math.sin(i / 4) * 2]);

/** The first own rule, so that every menu has something to show. */
const ownRule: Own = {
  id: 'own-1', name: 'Queue of the shop', condition: 'above', value: 'container:shop.mem', threshold: 400_000_000, margin: 0, forSeconds: 300, severity: 'warning', missing: 'quiet', explanation: 'The shop answers slowly above this.', first: 'Look at the queue of the shop', people: [], channels: [], on: true,
  title: 'Memory of shop-web', unit: 'bytes', object: { kind: 'container', id: 'shop', name: 'shop-web', project: 'shop' }, version: 2, at: ago(3000), by: 'Robin Example',
};
const shown = (o: Own): Rule => ({ id: o.id, name: o.name, module: 'own', severity: o.severity, first: o.first, on: o.on, threshold: o.threshold, standard: o.threshold, changed: false, unit: o.unit, min: 0, max: 0, afterMs: o.forSeconds * 1000, learning: false, open: 0, own: o, change: true });

const steps: Record<string, Step[]> = {
  a1: [
    { id: 'usage', text: 'See what fills it', app: 'disks', params: { tab: 'usage' }, risk: 'view', may: true },
    { id: 'clean', text: 'Clean up', app: 'disks', params: { tab: 'cleanup' }, risk: 'view', may: true },
  ],
  a2: [
    { id: 'logs', text: 'Read its log', app: 'logs', params: { unit: 'mailer.service' }, risk: 'view', may: true },
    { id: 'restart', text: 'Restart mailer', action: 'services.restart', input: { unit: 'mailer.service' }, risk: 'disrupt', effect: 'It is away for some seconds.', may: true },
    { id: 'settings', text: 'Change its settings', app: 'services', risk: 'change', may: false, who: ['Kim Example'] },
  ],
};

/** What an alert offers and how people answer together (ALR-04, 05). */
function respond({ handle }: MockApi, one: (id: string) => Alert, put: (id: string, more: Partial<Alert>) => Alert) {
  const notes: Record<string, AlertDetail['history']> = {};
  handle('alerts.get', ({ id }): AlertDetail => {
    const a = one(id);
    const list = steps[id] ?? [];
    return {
      ...a, earlier: [], below: id === 'a2' ? [{ id: 'a4', title: 'The address "shop.example.org" does not answer.', state: 'open', severity: 'warning', object: { kind: 'check', id: 'c1', name: 'shop.example.org' } }] : [],
      history: [{ at: ago(39), before: 'pending', after: 'open' }, ...(a.resolved ? [{ at: a.resolved, before: 'open', after: 'resolved', note: 'The cause is gone.' }] : []), ...(notes[id] ?? [])],
      steps: list.map((s) => ({ ...s, tried: a.tried?.step === s.id })), books: id === 'a2' ? [{ id: 'rb1', name: 'Mail does not leave' }] : [], contact: a.tried ? ['Kim Example'] : [], own: false,
      ...(a.tried ? { notice: { code: 'ALR-04-E1', message: 'The step was done, but the cause is still there.', next: 'Try the next step.' }, next: 'logs' } : {}),
      changes: { list: id === 'a2' ? [{ at: ago(195), title: 'Package updated', object: { kind: 'package', id: 'postfix', name: 'postfix' }, by: 'Kim Example', near: true }] : [] },
      curve: a.unit === 'percent' ? wave(80, 16) : [],
    };
  });
  handle('alerts.join', ({ id }) => put(id, { with: [...(one(id).with ?? []), 'Robin Example'] }));
  handle('alerts.give-back', ({ id }) => put(id, { state: 'open', by: undefined, byId: undefined, until: undefined, with: undefined }));
  const write = (id: string, note: string) => {
    notes[id] = [...(notes[id] ?? []), { at: ago(0), before: one(id).state, after: one(id).state, person: 'Robin Example', note }];
    return put(id, {});
  };
  handle('alerts.note', ({ id, note }) => write(id, note));
  handle('alerts.step', ({ id, step }) => {
    const s = steps[id]!.find((x) => x.id === step)!;
    put(id, { tried: { step, text: s.text, at: ago(0), by: 'Robin Example' } });
    return write(id, s.text);
  });
  handle('services.restart', () => ({}));
}

/** Own rules and what they would have done (ALR-02). */
function rulesOfOnesOwn({ handle }: MockApi, all: () => Rule[], put: (r: Rule[]) => void) {
  const versions: Record<string, (Own & { removed: boolean })[]> = { [ownRule.id]: [{ ...ownRule, removed: false }, { ...ownRule, version: 1, threshold: 300_000_000, at: ago(9000), removed: false }] };
  const curves: Choices['curves'] = [
    { name: 'cpu', title: 'Processor of the server', unit: 'percent', group: 'server', coarse: false, object: { kind: 'server', id: 'server', name: '' } },
    { name: ownRule.value, title: ownRule.title, unit: 'bytes', group: 'container', coarse: false, object: ownRule.object },
  ];
  const events = [{ id: 'release.live', name: 'A release went live' }, { id: 'backup.failed', name: 'A backup failed' }];
  handle('alerts.choices', (): Choices => ({
    curves, events, people: [{ id: 'p1', name: 'Robin Example' }, { id: 'p2', name: 'Kim Example' }], channels: [], projects: [{ id: 'shop', name: 'Shop' }], logs: true,
  }));
  handle('logs.list', () => ({ projects: [{ id: 'shop', name: 'Shop' }], sources: [{ key: 'journal', kind: 'journal', name: 'journal' }, { key: 'service:nginx.service', kind: 'service', name: 'nginx.service' }] }));
  const times = (i: OwnIn) => (i.condition === 'log' ? 7 : i.value === 'cpu' ? (i.threshold < 50 ? 400 : 3) : 0);
  handle('alerts.own.preview', (i: OwnIn): Preview => {
    const n = times(i);
    return { since: ago(43_200), times: n, totalMs: n * 600_000, firings: [], curve: i.value === 'cpu' ? wave(40, 10) : [], limit: i.condition === 'above' || i.condition === 'below' ? i.threshold : undefined, gaps: i.value !== 'cpu', now: 42, ...(n > 100 ? { better: 72 } : {}) };
  });
  handle('alerts.own.save', ({ anyway, ...i }: OwnIn & { anyway: boolean }) => {
    if (!i.first.trim()) throw fault('INVALID', 'Write what the person should do first.', { status: 400, data: { field: 'first' } });
    if (!anyway && times(i) > 100) throw fault('ALR-02-E1', 'This rule would have spoken 400 times in the last 30 days.', { status: 409, next: 'Choose a higher limit, or save it anyway.', data: { better: 72 } });
    const old = all().find((r) => r.id === i.id)?.own;
    const curve = curves.find((c) => c.name === i.value);
    const next: Own = { ...i, id: i.id || `own-${all().length}`, title: i.condition === 'log' ? 'Entries in the logs' : curve?.title ?? events.find((e) => e.id === i.value)?.name ?? '', unit: curve?.unit ?? '', object: curve?.object ?? { kind: 'server', id: 'server', name: '' }, version: (old?.version ?? 0) + 1, at: ago(0), by: 'Robin Example' };
    versions[next.id] = [{ ...next, removed: false }, ...(versions[next.id] ?? [])];
    put([...all().filter((r) => r.id !== next.id), shown(next)]);
    return next;
  });
  handle('alerts.own.versions', ({ id }) => versions[id] ?? []);
  handle('alerts.own.remove', ({ id }) => put(all().filter((r) => r.id !== id)));
  handle('alerts.own.restore', ({ id, version }) => {
    const o = versions[id]!.find((v) => !version || v.version === version)!;
    put([...all().filter((r) => r.id !== id), shown({ ...o, version: versions[id]![0]!.version + 1 })]);
    return o;
  });
  handle('alerts.own.test', () => ({}));
}

/** Combining, quiet times and the sign of life (ALR-06, 08, 09). */
function calm({ handle }: MockApi) {
  let floods: Floods = { by: 'cause', repeat: 'often', minutes: 60 };
  handle('alerts.floods.set', (i: Floods) => {
    const before = floods;
    floods = i;
    return { before };
  });
  handle('alerts.report', (): Report => ({ from: ago(10_080), total: 31, noisy: [{ rule: 'memory-pressure', name: 'Memory pressure', own: false, times: 24, ignored: 23, short: 20, worst: 31, threshold: 10, better: 32 }] }));

  let windows: QuietTime[] = [
    { id: 'w1', for: 'project', target: { kind: 'project', id: 'shop', name: 'Shop' }, from: ago(20), until: ago(-40), end: ago(-40), hold: false, reason: 'Moving the database.', by: 'Kim Example', kept: [{ at: ago(10), rule: 'service-failed', title: 'The service "shop-db" has failed.', severity: 'warning', object: { kind: 'service', id: 'shop-db.service', name: 'shop-db' } }], open: true, next: ago(20), nextUntil: ago(-40), still: 1, change: true },
    { id: 'w2', for: 'server', target: { kind: 'server', id: 'server', name: '' }, from: ago(-600), until: ago(-840), repeat: 'weekly', days: [0], zone: 'Europe/Berlin', end: ago(-130_000), hold: false, reason: 'Weekly restart of the test systems.', by: 'Robin Example', kept: [], open: false, next: ago(-600), nextUntil: ago(-840), still: 0, change: true },
  ];
  const put = (id: string, more: Partial<QuietTime>) => {
    windows = windows.map((w) => (w.id === id ? { ...w, ...more } : w));
    return windows.find((w) => w.id === id)!;
  };
  handle('alerts.windows', () => windows);
  handle('alerts.window.set', (i) => {
    if (!i.reason.trim()) throw fault('INVALID', 'Say in a few words why it is quiet, so that others understand it.', { status: 400, data: { field: 'reason' } });
    const from = i.from || ago(0);
    const until = new Date(Date.parse(from) + i.minutes * 60_000).toISOString();
    const w: QuietTime = { id: i.id || `w${windows.length + 1}`, for: i.for, target: { kind: i.for, id: i.target, name: i.target === 'shop' ? 'Shop' : i.target }, from, until, ...(i.repeat ? { repeat: i.repeat, days: i.days, zone: i.zone } : {}), end: i.end || until, hold: i.hold, reason: i.reason, by: 'Robin Example', kept: [], open: !i.from, next: from, nextUntil: until, still: 0, change: true };
    windows = [...windows.filter((x) => x.id !== w.id), w];
    return w;
  });
  handle('alerts.window.extend', ({ id, minutes }) => {
    const until = new Date(Date.parse(windows.find((w) => w.id === id)!.until) + minutes * 60_000).toISOString();
    return put(id, { until, end: until, nextUntil: until });
  });
  handle('alerts.window.end', ({ id }) => put(id, { open: false, next: undefined }));

  let life: Life = { on: false, minutes: 5, proof: 'new', failed: 0, example: '{"nova":"alive","at":"2030-01-01T12:00:00Z"}' };
  handle('alerts.life', () => life);
  handle('alerts.life.set', ({ url, minutes }) => {
    if (!url && !life.on || url && !url.startsWith('https://')) throw fault('INVALID', 'Enter an address that begins with https://.', { status: 400, data: { field: 'url' } });
    life = { ...life, on: true, minutes, hint: url ? new URL(url).host : life.hint, good: ago(0), proof: 'new' };
    return life;
  });
  handle('alerts.life.off', () => (life = { ...life, on: false, proof: 'new' }));
  handle('alerts.life.try', () => (life = { ...life, proof: 'trying', tried: ago(0), alarm: new Date(Date.now() + HOUR / 4).toISOString() }));
  handle('alerts.life.confirm', ({ arrived }) => (life = { ...life, proof: arrived ? 'proven' : 'failed', proven: arrived ? ago(0) : undefined, notice: arrived ? undefined : { code: 'ALR-09-E1', message: 'The other place did not raise an alarm.', next: 'Look at its settings, then try again.' } }));
  return { floods: () => floods };
}

export default defineMock((api) => {
  const { handle, stream } = api;
  const alert = (a: Partial<Alert> & Pick<Alert, 'id' | 'rule' | 'title' | 'first'>): Alert => ({
    object: { kind: 'server', id: 'server', name: '' }, severity: 'warning', state: 'open', value: 0, worst: 0, threshold: 0, unit: '', began: ago(40), opened: ago(39), returned: 0, ...a,
  });
  let alerts: Alert[] = [
    alert({ id: 'a1', rule: 'disk-almost-full', title: 'The disk "/srv" is 96 percent full.', first: 'Clean up or make the disk larger', severity: 'critical', object: { kind: 'disk', id: '/srv', name: '/srv' }, value: 96, worst: 96.4, threshold: 95, unit: 'percent' }),
    alert({ id: 'a2', rule: 'service-failed', title: 'The service "mailer" has failed.', first: 'Look at the last lines of its log', object: { kind: 'service', id: 'mailer.service', name: 'mailer.service' }, returned: 2, began: ago(190), count: 3 }),
    alert({ id: 'a4', rule: 'address-down', title: 'The address "shop.example.org" does not answer.', first: 'Look at the last answer', object: { kind: 'check', id: 'c1', name: 'shop.example.org' }, began: ago(188), cause: 'a2' }),
    alert({ id: 'a3', rule: 'memory-pressure', title: 'Programs wait for memory in 14 percent of the time.', first: 'Look at what uses the most memory', state: 'resolved', resolved: ago(600), began: ago(660), opened: ago(655), value: 14, worst: 31, threshold: 10, unit: 'percent', detail: 'The most memory is used by "shop-db".' }),
  ];
  const rule = (id: string, name: string, more: Partial<Rule> = {}): Rule => ({ id, name, module: 'MON', severity: 'warning', first: 'Look at the cause', on: true, threshold: 0, standard: 0, changed: false, unit: '', min: 0, max: 0, afterMs: 0, learning: false, open: 0, change: true, ...more });
  let rules = [
    rule('disk-almost-full', 'Disk almost full', { severity: 'critical', first: 'Clean up or make the disk larger', threshold: 95, standard: 95, unit: 'percent', min: 50, max: 99, afterMs: 60_000, lastAt: ago(39), open: 1 }),
    rule('memory-pressure', 'Memory pressure', { threshold: 10, standard: 10, unit: 'percent', min: 1, max: 90, afterMs: 300_000, lastAt: ago(655) }),
    rule('processor-busy-without-a-break', 'Processor busy without a break', { threshold: 95, standard: 95, unit: 'percent', min: 50, max: 100, afterMs: 900_000, learning: true }),
    rule('container-near-its-limit', 'Container near its limit', { module: 'CTR', first: 'Raise the limit, or look for what uses so much', threshold: 90, standard: 90, unit: 'percent', min: 50, max: 99, afterMs: 300_000 }),
    rule('service-failed', 'Service failed', { afterMs: 60_000, lastAt: ago(190), open: 1 }), rule('sustained-attack-on-the-sign-in', 'Sustained attack on the sign-in'), rule('channel-fails', 'Channel does not work', { severity: 'critical' }), shown(ownRule),
  ];
  let set = 'by-label';
  let channels: Channel[] = [];
  let removed: Channel[] = [];
  const log: Delivery[] = [];
  const listeners = new Set<MockStream>();
  const counts = () => ({ open: alerts.filter((a) => a.state === 'open').length, critical: 1 });
  const tell = () => listeners.forEach((s) => s.send(counts()));
  const proven = () => channels.some((c) => c.state === 'works');
  handle('alerts.overview', () => ({
    open: alerts.filter((a) => !['resolved', 'closed'].includes(a.state)), recent: alerts.filter((a) => ['resolved', 'closed'].includes(a.state)), outside: proven(),
    reminder: proven() ? undefined : { code: 'ALR-01-E1', message: 'Alerts are only visible while you look at this page.' },
  }));
  stream('alerts', (_, s) => {
    listeners.add(s);
    s.send(counts());
    return () => void listeners.delete(s);
  });
  const one = (id: string) => {
    const a = alerts.find((x) => x.id === id);
    if (!a) throw fault('NOT-FOUND', 'This does not exist any more.', { status: 404 });
    return a;
  };
  const put = (id: string, more: Partial<Alert>) => {
    one(id);
    alerts = alerts.map((a) => (a.id === id ? { ...a, ...more } : a));
    tell();
    return one(id);
  };
  respond(api, one, put);
  handle('alerts.take', ({ id }) => {
    if (one(id).state === 'taken') throw fault('ALR-05-E1', `${one(id).by} was faster.`, { status: 409, next: 'You can join instead.' });
    return put(id, { state: 'taken', by: 'Robin Example', byId: 'p1' });
  });
  handle('alerts.postpone', ({ id, minutes }) => put(id, { state: 'postponed', until: ago(-minutes) }));
  handle('alerts.close', ({ id, note }) => put(id, { state: 'closed', note }));
  const { floods } = calm(api);
  handle('alerts.rules', () => ({ set, effective: set === 'by-label' ? 'normal' : set, rules, missing: 9, floods: floods() }));
  rulesOfOnesOwn(api, () => rules, (r) => void (rules = r));
  handle('alerts.set.choose', (i) => {
    const before = set;
    set = i.set;
    return { before };
  });
  handle('alerts.rule.set', (i: { id: string; on: boolean; threshold: number }) => {
    const r = rules.find((x) => x.id === i.id)!;
    rules = rules.map((x) => (x === r ? { ...x, on: i.on, threshold: i.threshold || x.standard, changed: !i.on || !!i.threshold } : x));
    return { before: { id: r.id, on: r.on, threshold: r.changed ? r.threshold : 0 } };
  });
  handle('alerts.channels', () => channels);
  handle('alerts.deliveries', ({ channel }) => log.filter((d) => d.id.startsWith(channel)));
  handle('alerts.channel.save', ({ secret, ...i }, c) => {
    c.fresh();
    if (i.kind === 'email' && !i.config.host.includes('.')) throw fault('INVALID', 'Enter the name of the mail server, such as mail.example.org.', { status: 400, data: { field: 'host' } });
    const old = channels.find((x) => x.id === i.id);
    const next: Channel = { ...i, id: i.id || `ch${channels.length + 1}`, hasKey: !!secret || !!old?.hasKey, state: old && !secret ? old.state : 'new', owner: 'Robin Example', hint: secret?.url ? new URL(secret.url).host : old?.hint };
    channels = [...channels.filter((x) => x !== old), next];
    return next;
  });
  const change = (id: string, more: Partial<Channel>) => {
    channels = channels.map((c) => (c.id === id ? { ...c, ...more } : c));
    return channels.find((c) => c.id === id)!;
  };
  handle('alerts.channel.test', ({ id }) => {
    log.unshift({ id: `${id}-${log.length}`, at: ago(0), kind: 'test', severity: 'notice', state: 'sent', title: 'web-1: test message from NOVA', attempts: 1, sentAt: ago(0) });
    return change(id, { state: 'asked', testedAt: ago(0), goodAt: ago(0) });
  });
  handle('alerts.channel.confirm', ({ id, code }) => {
    if (code !== '123456') throw fault('INVALID', 'This is not the number of the last test message.', { status: 400, data: { field: 'code' } });
    const c = change(id, { state: 'works', provenAt: ago(0) });
    tell();
    return c;
  });
  handle('alerts.channel.remove', ({ id }, c) => {
    c.fresh();
    removed = [...removed, ...channels.filter((x) => x.id === id)];
    channels = channels.filter((x) => x.id !== id);
  });
  handle('alerts.channel.restore', ({ id }) => {
    channels = [...channels, ...removed.filter((x) => x.id === id)];
    removed = removed.filter((x) => x.id !== id);
  });
});
