import { defineMock, fault } from '@/mock';
import type { Status } from './types.ts';

const day = 86_400_000;
const at = (days: number) => new Date(Date.now() + days * day).toISOString();

export default defineMock(({ handle, emit, job }) => {
  let s: Status = {
    version: '0.1.0', channel: 'stable', repository: 'https://repository.invalid/nova', updates: true, checkedAt: at(-0.2), supportedUntil: at(180), unsupported: false,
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
      s = { ...s, version, offer: back ? s.offer : undefined, notices: back ? s.notices : [], previous: back ? undefined : { version: from, until: at(30) }, update: { id, phase: 'kept', from, to: version, back, changed: at(0) } };
      job({ id, state: 'succeeded' });
      emit('nova.updated', { kind: 'version', id: version, name: version });
    }, 1500);
    return job({ id, kind: 'upd.install', title: back ? `Go back to NOVA ${version}` : `Update NOVA to ${version}`, feature: 'UPD-02', step: 'Fetching and checking the new version', object: { kind: 'version', id: version, name: version } });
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
});
