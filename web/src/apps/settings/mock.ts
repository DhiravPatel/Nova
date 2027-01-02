import { defineMock, fault } from '@/mock';
import type { BackIn } from './Back.tsx';
import type { Change, Copy, Memory, Records, Setting, Usage, Value } from './types.ts';

const at = (hours: number) => new Date(Date.now() - hours * 3600_000).toISOString();
const S = (key: string, name: string, kind: Setting['kind'], start: Value, more: Partial<Setting> = {}): Setting => ({
  key, module: key.slice(0, 3).toUpperCase(), name, meaning: name, kind, default: start, value: start, changed: false, personal: false, mayChange: true, light: false, ...more,
});

export default defineMock(({ handle, emit, job, server }) => {
  let settings: Setting[] = [
    S('fil.hidden-files', 'Hidden files', 'bool', false, { personal: true, light: true }),
    S('trm.font-and-size', 'Font and size', 'int', 14, { personal: true, light: true, min: 8, max: 32, unit: 'pixels' }),
    S('trm.ask-before-pasting', 'Ask before pasting', 'choice', 'several-lines', { personal: true, light: true, options: ['several-lines', 'always', 'never'] }),
    S('iam.idle-limit-in-a-tunnel', 'Idle limit in a tunnel', 'int', 720, { min: 5, max: 43_200, unit: 'min' }),
    S('iam.absolute-limit-in-a-tunnel', 'Absolute limit in a tunnel', 'int', 720, { min: 1, max: 2160, unit: 'h' }),
    S('iam.second-factor', 'Second factor', 'choice', 'public', { options: ['public', 'everywhere'], value: 'everywhere', changed: true, by: 'Sam Miller', at: at(52) }),
    S('iam.shortest-password', 'Shortest password', 'int', 12, { min: 8, max: 64 }),
    S('iam.never-block', 'Never block', 'text', '10.0.0.0/8, 192.168.0.0/16'),
    S('fil.trash-keeping-time', 'Trash keeping time', 'int', 30, { value: 60, changed: true, by: 'Sam Miller', at: at(30), min: 1, max: 90, unit: 'days' }),
    S('mon.measuring-interval', 'Measuring interval', 'int', 5, { value: 10, changed: true, by: 'Sam Miller', at: at(30), min: 1, max: 60, unit: 's', light: true }),
    S('sto.warn-at', 'Warn at', 'int', 80, { value: 75, changed: true, by: 'Sam Miller', at: at(20), min: 50, max: 95, unit: 'percent', light: true }),
    S('aud.keep-entries', 'Keep entries', 'int', 365, { min: 30, max: 3650, unit: 'days' }),
    S('bkp.copies-of-nova-s-records', 'Copies of NOVA’s records', 'int', 14, { min: 7, max: 90, unit: 'days' }),
    S('set.low-memory-mode', 'Low-memory mode', 'choice', 'automatic', { options: ['automatic', 'on', 'off'], light: true }),
    S('set.time-zone', 'Time zone', 'text', '', { personal: true, light: true }),
    S('set.region', 'Region', 'text', '', { personal: true, light: true }),
    S('set.clock', 'Clock', 'choice', '24', { personal: true, light: true, options: ['24', '12', 'region'] }),
    S('set.dates', 'Dates', 'choice', 'region', { personal: true, light: true, options: ['region', 'day-month', 'month-day', 'year-first'] }),
    S('set.numbers', 'Numbers', 'choice', 'region', { personal: true, light: true, options: ['region', 'point', 'comma', 'space'] }),
    S('set.time-zone-of-the-server', 'Time zone of the server', 'text', '', { light: true }),
    S('upd.usage-facts', 'Usage facts', 'choice', 'nothing', { options: ['nothing', 'anonymous-facts'], light: true }),
  ];
  let past: Change[] = [
    { id: 5, at: at(20), by: 'p2', byName: 'Sam Miller', key: 'sto.warn-at', name: 'Warn at', known: true, old: 200, new: 75 },
    { id: 4, at: at(30), by: 'p2', byName: 'Sam Miller', key: 'mon.measuring-interval', name: 'Measuring interval', known: true, new: 10, batch: 'b1' },
    { id: 3, at: at(30), by: 'p2', byName: 'Sam Miller', key: 'fil.trash-keeping-time', name: 'Trash keeping time', known: true, new: 60, batch: 'b1' },
    { id: 2, at: at(52), by: 'p2', byName: 'Sam Miller', key: 'iam.second-factor', name: 'Second factor', known: true, new: 'everywhere', reason: 'We work from hotels.' },
    { id: 1, at: at(300), by: '', byName: '', key: 'git.old-setting', name: 'git.old-setting', known: false, old: 3, new: 4 },
  ];
  const may = () => server.me.permissions.includes('server.settings');
  handle('settings.list', () => ({
    settings: settings.map((s) => (s.personal || may() ? s : { ...s, mayChange: false, by: undefined, at: undefined, ...(s.kind === 'text' ? { value: undefined, default: null, hidden: true } : {}) })),
  }));
  const set = (key: string, value: Value, reason?: string) => {
    const s = server.need(settings.find((x) => x.key === key));
    const before = s.changed ? s.value! : null;
    const now = value === null ? s.default : value;
    if (typeof now === 'number' && (now < s.min! || now > s.max!)) throw fault('INVALID', `Enter a number from ${s.min} to ${s.max}.`, { status: 400, data: { field: key } });
    if (key === 'iam.idle-limit-in-a-tunnel' && Number(now) > 43_200 / 2) throw fault('SET-02-E1', 'The idle limit cannot be longer than the absolute limit.', { data: { idleMin: now, absoluteHours: 720 }, next: 'Both are shown.' });
    settings = settings.map((x) => (x === s ? { ...s, value: now, changed: now !== s.default, by: server.me.person.name, at: at(0) } : x));
    past = [{ id: past[0]!.id + 1, at: at(0), by: 'p1', byName: server.me.person.name, key, name: s.name, known: true, old: before ?? undefined, new: value ?? undefined, reason }, ...past];
    emit('setting.changed', { kind: 'setting', id: key, name: s.name });
    return { before, value: now };
  };
  handle('settings.personal.set', ({ key, value }) => set(key, value));
  handle('settings.server.adjust', ({ key, value }) => set(key, value));
  handle('settings.server.set', ({ key, value, reason }, c) => {
    c.confirm('Critical', settings.find((s) => s.key === key)!.name);
    c.fresh();
    return set(key, value, reason);
  });
  handle('settings.history', ({ scope, key }) => {
    const personal = new Set(settings.filter((s) => s.personal).map((s) => s.key));
    return { changes: past.filter((c) => (scope === 'own') === personal.has(c.key) && (!key || c.key === key)) };
  });

  handle('settings.region.get', () => {
    const v = (key: string) => settings.find((s) => s.key === key)!.value;
    return { region: v('set.region'), zone: v('set.time-zone'), clock: v('set.clock'), dates: v('set.dates'), numbers: v('set.numbers'), serverZone: v('set.time-zone-of-the-server') || 'Asia/Kolkata' };
  });

  // The server makes the plan; here the same in small.
  const connection = ['iam.never-block'];
  const copies: { id: string; at: string; by: string; count: number; area: string; values: Record<string, Value> }[] = [];
  const plan = (i: BackIn) => {
    const to = new Map<string, { value: Value; later: number }>();
    const mine = settings.filter((s) => s.personal === (i.area === 'own'));
    const start = (l: Setting[]) => l.forEach((s) => to.set(s.key, { value: null, later: 0 }));
    const before = (l: Change[]) => l.forEach((c) => to.set(c.key, { value: c.old ?? null, later: to.has(c.key) ? to.get(c.key)!.later + 1 : 0 }));
    const own = past.filter((c) => mine.some((s) => s.key === c.key) || (!c.known && i.area === 'server'));
    const one = own.find((c) => c.id === i.id);
    if (i.to === 'start') start(i.scope === 'all' ? mine : mine.filter((s) => (i.scope === 'one' ? s.key === i.key : s.module === i.group)));
    else if (i.to === 'copy') mine.forEach((s) => to.set(s.key, { value: server.need(copies.find((c) => c.id === i.copy)).values[s.key] ?? null, later: 0 }));
    else if (i.scope === 'since') before(own.filter((c) => c.at >= i.since!));
    else if (i.scope === 'group') before(own.filter((c) => own.some((x) => x.batch === one!.batch && x.key === c.key && x.id <= c.id)));
    else before(own.filter((c) => c.key === one!.key && c.id >= one!.id));
    const items = [], left = [];
    for (const [key, x] of to) {
      const s = settings.find((y) => y.key === key);
      if (!s) { left.push({ key, name: key, why: 'gone' }); continue; }
      let value = x.value ?? s.default;
      const nearest = typeof value === 'number' && value > s.max!;
      if (nearest) value = s.max!;
      if (value === s.value) continue;
      if (connection.includes(key) && i.scope !== 'one' && !i.connection) { left.push({ key, name: s.name, why: 'connection' }); continue; }
      items.push({ key, name: s.name, now: s.value ?? null, value, start: value === s.default, nearest, was: nearest ? x.value : undefined, later: x.later });
    }
    return { items, left, light: items.every((x) => settings.find((s) => s.key === x.key)!.light), mark: JSON.stringify(items.map((x) => [x.key, x.now, x.value])) };
  };
  handle('settings.back.look', (i) => plan(i as BackIn));
  const back = (i: BackIn & { mark: string; reason?: string }) => {
    const p = plan(i);
    if (p.mark !== i.mark) throw fault('SET-PLAN-CHANGED', 'Somebody has changed a setting in the meantime.', { status: 409, next: 'Look at the new list and decide again.' });
    const copy = `c${copies.length + 1}`;
    const mine = settings.filter((s) => s.personal === (i.area === 'own') && s.changed);
    copies.unshift({ id: copy, at: at(0), by: server.me.person.name, count: mine.length, area: i.area, values: Object.fromEntries(mine.map((s) => [s.key, s.value!])) });
    for (const x of p.items) set(x.key, x.start ? null : x.value, i.reason);
    return { done: p.items.length, failed: [], copy };
  };
  handle('settings.back.own', back);
  handle('settings.back.server', back);
  handle('settings.back.important', (i, c) => {
    c.confirm('Critical', 'settings of this server');
    c.fresh();
    return back(i);
  });
  handle('settings.copies', ({ area }) => ({ copies: copies.filter((c) => c.area === area).map(({ values: _, area: __, ...c }) => c) }));

  const M = (code: string, needs: string[] = [], background = 'goes-on', uses = 0, memory?: number) => ({ code, state: 'on', needs, background, uses, last: uses ? at(7) : undefined, memory, leftOut: false });
  let modules = [M('AUT', [], 'stops'), M('CTR', [], 'goes-on', 12, 46 * 1024 ** 2), M('DBS', ['SCR'], 'goes-on', 0, 31 * 1024 ** 2), M('DEP', ['PRJ', 'DOM', 'SCR'], 'goes-on', 4), M('DOM', [], 'goes-on', 2), M('EDT', ['FIL'], 'nothing', 90), M('FIL', [], 'goes-on', 210), M('GIT', ['FIL'], 'nothing', 8), M('PRJ', ['FIL'], 'goes-on', 6), M('SCR', ['PRJ'], 'goes-on', 3), M('TRM', [], 'goes-on', 55)];
  handle('settings.modules.get', () => ({ modules }));
  handle('settings.modules.set', ({ states }: { states: Record<string, string> }) => {
    const before = Object.fromEntries(modules.filter((m) => states[m.code] && states[m.code] !== m.state).map((m) => [m.code, m.state]));
    const next = modules.map((m) => ({ ...m, state: states[m.code] ?? m.state }));
    const off = (c: string) => next.find((m) => m.code === c)?.state === 'off';
    const missing = next.flatMap((m) => (m.state === 'off' ? [] : m.needs.filter(off).map((needs) => ({ module: m.code, needs }))));
    if (missing.length) throw fault('SET-06-E1', 'Another module needs this one.', { status: 409, next: 'Switch both.', data: { missing } });
    modules = next;
    for (const code of Object.keys(before)) emit('module.switched', { kind: 'module', id: code, name: code }, { module: code, state: states[code] });
    return { before };
  });

  let memory: Memory = {
    mode: 'automatic', low: false, below: 1536 * 1024 ** 2, total: 4 * 1024 ** 3, available: 1.2 * 1024 ** 3, own: 41 * 1024 ** 2,
    decisions: [{ id: 'measuring', normal: 5, low: 15, unit: 's' }, { id: 'cache', normal: 2000, low: 256, unit: 'KB' }, { id: 'connections', normal: 2, low: 1, unit: '' }, { id: 'garbage', normal: 100, low: 40, unit: 'percent' }],
  };
  handle('settings.memory.get', () => memory);
  handle('settings.memory.set', ({ mode }) => (memory = { ...memory, mode, low: mode === 'on', suggest: mode === 'on' ? 'automatic' : undefined }));

  let usage: Usage = {
    choice: 'nothing', sending: false, ask: true, added: [], bytes: 318,
    content: JSON.stringify({ version: '0.1.0', distribution: 'ubuntu 24.04', architecture: 'arm64', processorsAbout: 4, memoryGBAbout: 4, modules: ['AUD', 'FIL', 'IAM'], lastUpdate: 'none' }, null, 2),
  };
  handle('settings.usage.get', () => usage);
  handle('settings.usage.set', ({ choice }) => (usage = { ...usage, choice, ask: false, added: [], at: at(0) }));

  const copyOf = (hours: number, why: string): Copy => ({ name: `records-${hours}-${why}.db`, at: at(hours), why, size: 1_240_000 });
  let records: Records = { copies: [copyOf(9, 'nightly'), copyOf(33, 'nightly'), copyOf(40, 'set-aside'), copyOf(57, 'nightly')], keepDays: 14, bytes: 4_960_000, folder: '/var/lib/nova/core/copies', next: at(-15) };
  handle('records.copies', () => records);
  handle('records.copy', () => {
    const id = `copy-${Date.now()}`;
    setTimeout(() => {
      records = { ...records, copies: [copyOf(0, 'by-hand'), ...records.copies] };
      job({ id, state: 'succeeded' });
    }, 300);
    return job({ id, kind: 'records.copy', title: 'Copy NOVA’s records', feature: 'BKP-14', canStop: false });
  });
  handle('records.check', ({ name }) => (String(name).startsWith('records-57') ? { sound: false, problem: 'file is not a database', chainOK: false, entries: 0, keyFits: false, keyKnown: false } : { sound: true, chainOK: true, entries: 1204, keyFits: true, keyKnown: true }));
});
