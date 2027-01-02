import { defineMock, fault } from '@/mock';
import type { Channel, FactFile, Facts, Safe, Self, Status } from './types.ts';

const day = 86_400_000;
const at = (days: number) => new Date(Date.now() + days * day).toISOString();

export default defineMock(({ handle, emit, job }) => {
  let s: Status = {
    version: '0.1.0', channel: 'stable', repository: 'https://repository.invalid/nova', updates: true, checkedAt: at(-0.2), supportedUntil: at(180), unsupported: false, earlier: [],
    offer: {
      version: '0.2.0', channel: 'stable', date: at(-1), security: true, supportedUntil: at(360),
      notes: [
        { kind: 'new', text: 'The file manager shows sizes of folders.' },
        { kind: 'changed', text: 'Terminals close after 24 hours without use instead of 12.' },
        { kind: 'security', text: 'A link in a file name could open a foreign page.' },
      ],
    },
    notices: [{
      id: 'NOVA-2026-001', date: at(-1), severity: 'critical', urgency: 'high', title: 'Previews could show foreign ports', text: 'Someone signed in could reach a port of another person.', fixed: '0.2.0',
      concerned: true, why: 'This server is affected, because it runs version 0.1.0.', closed: true, lifted: false, message: 'Previews are closed for safety.',
    }],
  };
  handle('api.uses.list', () => [{ token: 'tb', name: 'Build system', person: 'Robin Example', action: 'services.start-again', state: 'ending', ends: { version: '2', after: '2028-01-31' }, count: 12, firstAt: at(-30), lastAt: at(-1) }]);
  handle('upd.status', () => s);
  handle('upd.check', () => (s = { ...s, checkedAt: at(0) }));
  handle('upd.upload-list', ({ content }) => {
    if (!content.trim().startsWith('{')) throw fault('UPD-LIST', 'This is not a signed list of NOVA.', { next: 'Download the file again.' });
    return (s = { ...s, checkedAt: at(0), problem: undefined, detail: undefined });
  });
  handle('upd.lift', ({ id }) => (s = { ...s, notices: s.notices.map((n) => (n.id === id ? { ...n, closed: false, lifted: true } : n)) }));
  const exchange = (version: string, back: boolean) => {
    const id = `job-${Date.now()}`, from = s.version;
    setTimeout(() => {
      s = { ...s, version, offer: back ? s.offer : undefined, notices: back ? s.notices : [], paused: back, earlier: [{ version: from, until: at(30), at: at(0), newer: back, holes: [] }, ...s.earlier.filter((e) => e.version !== version)].slice(0, 3), update: { id, phase: 'kept', from, to: version, back, changed: at(0) } };
      job({ id, state: 'succeeded' });
      emit('nova.updated', { kind: 'version', id: version, name: version });
    }, 1500);
    return job({ id, kind: 'upd.install', title: back ? `Go back to NOVA ${version}` : `Update NOVA to ${version}`, feature: back ? 'UPD-07' : 'UPD-02', step: 'Fetching and checking the new version', object: { kind: 'version', id: version, name: version } });
  };
  handle('upd.install', ({ version }, c) => {
    c.confirm('Critical', version);
    c.fresh();
    return exchange(version, false);
  });
  handle('upd.back', ({ version }, c) => {
    c.confirm('Critical', version);
    c.fresh();
    return exchange(version, true);
  });
  handle('upd.go-on', () => (s = { ...s, paused: false }));
  handle('upd.look-back', ({ version }) => ({ version, from: s.version, at: at(0), translated: true, unknown: [], lost: { since: at(-3), days: 3, people: 1, projects: 2, entries: 140 } }));

  let chosen = 'stable';
  const channels = (): Channel[] => ['stable', 'long-term', 'early', 'nightly'].map((id) => ({
    id, chosen: id === chosen, behind: id === 'long-term',
    ...(id === 'long-term' ? { message: 'This channel is older than this server. It takes effect once it catches up.' } : { newest: { version: '0.2.0', date: at(-1) }, offer: { version: '0.2.0', date: at(-1) } }),
  }));
  handle('upd.channels', channels);
  handle('upd.set-channel', ({ channel }) => { chosen = channel; s = { ...s, channel }; return channels(); });

  const parts: Self['parts'] = (['records', 'web', 'helper', 'broker', 'sender', 'data', 'names'] as const).map((id) => ({
    id, state: id === 'names' ? 'asleep' : 'ok', ms: 2, memory: 12_000_000, canStart: ['broker', 'sender', 'data', 'names'].includes(id),
  }));
  const self = (details?: boolean): Self => ({
    ok: true, at: at(0), version: s.version, parts, waiting: 0, running: 1,
    memory: { used: 84_000_000, promised: 200_000_000, people: 1, shells: 2, over: false, known: true },
    records: { size: 5_200_000, copy: at(-0.4), tooOld: false },
    errors: details ? [{ at: at(-0.1), level: 'warning', text: 'The list of versions could not be fetched.' }] : [],
  });
  handle('upd.self', ({ details }) => self(details));
  handle('upd.restart-part', ({ part }, c) => { c.confirm('Disrupt', part); return self(); });
  handle('upd.repair-check', () => ({ version: s.version, at: at(0), files: 42, findings: [{ kind: 'file', name: '/usr/lib/systemd/system/nova-web.service', problem: 'edited', choice: true }], kept: [] }));
  handle('upd.safe-mode', (): Safe => ({ active: false, on: [], left: [], broken: [], off: [], missed: [] }));

  let files: FactFile[] = [];
  const texts = new Map<string, string>();
  let facts: Facts | null = null;
  handle('upd.facts.collect', ({ contains, hours }) => (facts = {
    id: `facts-${Date.now()}`, at: at(0), hours,
    parts: contains.map((id: string) => ({ id, text: id === 'errors' ? 'A job of [person 1] failed.\nThe address [address 1] did not answer.' : `NOVA ${s.version}` })),
  }));
  handle('upd.facts.store', ({ id, parts: kept, without = [] }) => {
    if (facts?.id !== id) throw fault('UPD-FACTS', 'These facts are no longer here.', { next: 'Collect them again.' });
    const text = facts!.parts.filter((p) => kept.includes(p.id)).map((p) => p.text).join('\n').split('\n').filter((l) => !without.some((w: string) => l.toLowerCase().includes(w.toLowerCase()))).join('\n');
    const file = { name: `nova-facts-${files.length + 1}.txt`, at: at(0), size: text.length };
    texts.set(file.name, text);
    files = [file, ...files];
    return file;
  });
  handle('upd.facts.list', () => files);
  handle('upd.facts.get', ({ name }) => ({ ...files.find((f) => f.name === name)!, text: texts.get(name) ?? '' }));
  handle('upd.facts.delete', ({ name }) => (files = files.filter((f) => f.name !== name)));
});
