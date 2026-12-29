import { defineMock, fault } from '@/mock';
import type { Check, Entry, LogState, Result } from './types.ts';

const minute = 60_000;
const at = (min: number) => new Date(Date.now() - min * minute).toISOString();
type Row = [action: string, title: string, risk: string, object: string, result: Result, who?: string, detail?: Record<string, unknown>, says?: string];
const rows: Row[] = [
  ['files.trash', 'Move to trash and restore', 'Change', 'old-photos', 'done', 'Robin Example', { count: 214, size: 1_204_000_000 }],
  ['settings.server.set', 'Change server settings', 'Critical', 'Shortest password', 'done', 'Robin Example', { old: 12, new: 14, reason: 'New rule of the company' }],
  ['containers.restart', 'Start, stop, restart and pause', 'Disrupt', 'shop-db', 'unknown', 'Sam Miller'],
  ['files.delete', 'Delete permanently', 'Destroy', '/etc/nginx', 'refused', 'Sam Miller', { error: 'NO-PERMISSION' }, 'You are not allowed to do this.'],
  ['iam.password.sign-in', 'Sign in with a password', 'View', '', 'done', 'Sam Miller'],
  ['editor.save', 'Edit and save safely', 'Change', 'docker-compose.yml', 'failed', 'Robin Example', { error: 'EDT-04-E1' }, 'The file was changed by someone else.'],
  ['garden.water', 'Water the garden', 'Change', 'roses', 'done', 'Robin Example'],
  ['iam.block', 'Slow down password guessing', 'Change', '203.0.113.0/24', 'done', undefined, { failures: 40 }],
];
const all: Entry[] = Array.from({ length: 460 }, (_, i) => {
  const [action, title, risk, name, result, who, detail, says] = rows[i % rows.length]!;
  const module = { files: 'FIL', settings: 'SET', containers: 'CTR', iam: 'IAM', editor: 'EDT', garden: 'GDN' }[action.split('.')[0]!]!;
  return {
    seq: 2000 - i, id: `e${2000 - i}`, at: at(3 + i * 7), endedAt: result === 'unknown' ? undefined : at(3 + i * 7), tookMs: 14, person: who ? (who.startsWith('Robin') ? 'p1' : 'p2') : '', personName: who ?? '',
    way: who ? 'screen' : 'nova', ip: who ? '127.0.0.1' : '', action, module, title, risk, object: { kind: name ? 'thing' : '', id: name && `${module}:${name}`, name }, result, says, error: detail?.error as string | undefined, detail: detail ?? null,
  };
});

export default defineMock(({ handle, job, emit }) => {
  const good: Check = { at: at(300), ok: true, checked: 920, missing: 0, hash: '8f1c0c7a4d3b2e190a77c6f0b1d2e3f48f1c0c7a4d3b2e190a77c6f0b1d2e3f4', breaks: [] };
  let state: LogState = { entries: 920, firstAt: at(60 * 24 * 364), keepDays: 365, looks: 'sensitive', check: good, removed: { count: 1204, to: at(60 * 24 * 365) } };
  handle('audit.list', (i) => {
    const words = String(i.text ?? '').toLowerCase();
    const l = all.filter((e) => (!i.before || e.seq < i.before) && (!i.result || e.result === i.result) && (!i.module || e.module === i.module) && (!i.object || e.object.id === i.object)
      && (!i.person || (i.person === 'nova' ? e.way === 'nova' : e.person === i.person)) && (!i.from || e.at >= i.from)
      && (!words || i.actions?.includes(e.action) || `${e.object.name} ${e.personName} ${JSON.stringify(e.detail)}`.toLowerCase().includes(words)));
    const page = l.slice(0, i.limit || 100);
    return { entries: page, next: l.length > page.length ? page.at(-1)!.seq : 0 };
  });
  handle('audit.get', ({ id }) => {
    const e = all.find((x) => x.id === id);
    if (!e) throw fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404 });
    return { ...e, steps: ['intent', e.result === 'done' ? 'done' : 'failed'].map((phase, i) => ({ seq: e.seq + i, at: e.at, phase, hash: `${i}a4d3b2e190a77c6f0b1d2e3f4` })) };
  });
  handle('audit.choices', () => ({ people: [{ id: 'p1', name: 'Robin Example' }, { id: 'p2', name: 'Sam Miller' }], modules: ['CTR', 'EDT', 'FIL', 'GDN', 'IAM', 'SET'] }));
  handle('audit.state', () => state);
  handle('audit.check', () => {
    const id = `check-${Date.now()}`;
    setTimeout(() => {
      state = { ...state, check: { ...good, at: at(0) } };
      job({ id, state: 'succeeded' });
      emit('audit.checked');
    }, 400);
    return job({ id, kind: 'audit.check', title: 'Check the audit log', feature: 'AUD-01', done: 300, total: 920, unit: 'entries' });
  });
});
