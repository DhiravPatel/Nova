import { defineMock, fault, type MockStream } from '@/mock';
import type { Alert, Channel, Delivery, Rule } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
export default defineMock(({ handle, stream }) => {
  const alert = (a: Partial<Alert> & Pick<Alert, 'id' | 'rule' | 'title' | 'first'>): Alert => ({
    object: { kind: 'server', id: 'server', name: '' }, severity: 'warning', state: 'open', value: 0, worst: 0, threshold: 0, unit: '', began: ago(40), opened: ago(39), returned: 0, ...a,
  });
  let alerts: Alert[] = [
    alert({ id: 'a1', rule: 'disk-almost-full', title: 'The disk "/srv" is 96 percent full.', first: 'Clean up or make the disk larger', severity: 'critical', object: { kind: 'disk', id: '/srv', name: '/srv' }, value: 96, worst: 96.4, threshold: 95, unit: 'percent' }),
    alert({ id: 'a2', rule: 'service-failed', title: 'The service "mailer" has failed.', first: 'Look at the last lines of its log', object: { kind: 'service', id: 'mailer.service', name: 'mailer.service' }, returned: 2, began: ago(190) }),
    alert({ id: 'a3', rule: 'memory-pressure', title: 'Programs wait for memory in 14 percent of the time.', first: 'Look at what uses the most memory', state: 'resolved', resolved: ago(600), began: ago(660), opened: ago(655), value: 14, worst: 31, threshold: 10, unit: 'percent', detail: 'The most memory is used by "shop-db".' }),
  ];
  const rule = (id: string, name: string, more: Partial<Rule> = {}): Rule => ({ id, name, module: 'MON', severity: 'warning', first: 'Look at the cause', on: true, threshold: 0, standard: 0, changed: false, unit: '', min: 0, max: 0, afterMs: 0, learning: false, open: 0, ...more });
  let rules = [
    rule('disk-almost-full', 'Disk almost full', { severity: 'critical', first: 'Clean up or make the disk larger', threshold: 95, standard: 95, unit: 'percent', min: 50, max: 99, afterMs: 60_000, lastAt: ago(39), open: 1 }),
    rule('memory-pressure', 'Memory pressure', { threshold: 10, standard: 10, unit: 'percent', min: 1, max: 90, afterMs: 300_000, lastAt: ago(655) }),
    rule('processor-busy-without-a-break', 'Processor busy without a break', { threshold: 95, standard: 95, unit: 'percent', min: 50, max: 100, afterMs: 900_000, learning: true }),
    rule('service-failed', 'Service failed', { afterMs: 60_000, lastAt: ago(190), open: 1 }), rule('sustained-attack-on-the-sign-in', 'Sustained attack on the sign-in'), rule('channel-fails', 'Channel does not work', { severity: 'critical' }),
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
  handle('alerts.get', ({ id }) => ({ ...one(id), history: [{ at: ago(39), before: 'pending', after: 'open' }, ...(one(id).resolved ? [{ at: one(id).resolved, before: 'open', after: 'resolved', note: 'The cause is gone.' }] : [])], earlier: [] }));
  handle('alerts.take', ({ id }) => put(id, { state: 'taken', by: 'Robin Example' }));
  handle('alerts.postpone', ({ id, minutes }) => put(id, { state: 'postponed', until: ago(-minutes) }));
  handle('alerts.close', ({ id, note }) => put(id, { state: 'closed', note }));
  handle('alerts.rules', () => ({ set, effective: set === 'by-label' ? 'normal' : set, rules, missing: 9 }));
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
