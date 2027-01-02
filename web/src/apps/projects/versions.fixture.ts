import { fault, type MockApi } from '@/mock';
import type { Report, Support, Trashed, Trial, Usage, Weakness } from './types.ts';

const day = (n: number) => new Date(Date.now() + n * 86_400_000).toISOString().slice(0, 10);
const now = () => new Date().toISOString();

/** Support dates, unused versions and weaknesses of the invented projects. */
export function versions({ handle, job }: MockApi) {
  let n = 0;
  const done = (kind: string, title: string, result: unknown) => job({ id: `ver${++n}`, kind, title, state: 'succeeded', result, endedAt: now() });

  let support: Support = {
    checked: day(-70), origin: 'nova', days: 180, warning: { code: 'RUN-05-E1', message: 'The version calendar has not been updated for two months.', status: 409, next: 'Update the calendar.' },
    lines: [{
      lang: 'python', language: 'Python', line: '3.11', end: day(20), official: day(20), left: 20, stage: 'month', versions: ['3.11.9'], services: [{ kind: 'service', id: 'reports.service', name: 'reports' }],
      projects: [{ id: 'shopapi1', name: 'shop-api', version: '3.11.9', days: 180, ownDays: false, stage: 'month', mine: true }],
      next: { line: '3.14', version: '3.14.2', end: day(1400), changes: [{ line: '3.12', changes: ['The module distutils is gone. Use setuptools.'], link: 'https://docs.python.org/3/whatsnew/3.12.html' }] },
    }],
  };
  const project = (id: string, more: object) => { support = { ...support, lines: support.lines.map((l) => ({ ...l, projects: l.projects.map((p) => (p.id === id ? { ...p, ...more } : p)) })) }; };
  handle('runtimes.support', () => support);
  handle('projects.support', (i) => ({ ...support, lines: support.lines.filter((l) => l.projects.some((p) => p.id === (i as { project: string }).project)) }));
  handle('runtimes.calendar.update', () => { const { warning: _, ...rest } = support; support = { ...rest, checked: day(0), origin: 'official' }; return { checked: day(0) }; });
  handle('runtimes.calendar.import', () => { throw fault('RUN-CALENDAR', 'This file is no calendar that NOVA knows.', { next: 'Take the signed calendar of NOVA.' }); });
  handle('runtimes.calendar.date', (i) => { const { day: end, reason } = i as { day: string; reason: string }; support = { ...support, lines: support.lines.map((l) => ({ ...l, end, changed: { day: end, reason, by: 'Robin Example', at: now() } })) }; return {}; });
  handle('projects.support.later', (i) => { const x = i as { project: string; until: string; reason: string }; project(x.project, { later: x.until ? { until: x.until, reason: x.reason, by: 'Robin Example' } : undefined }); return {}; });
  handle('projects.support.warn', (i) => { const x = i as { project: string; days: number }; project(x.project, { days: x.days, ownDays: true }); return {}; });
  handle('projects.runtimes.trial', (i) => done('projects.trial', 'Try a version', { version: (i as { version: string }).version, stage: 'check', check: { command: 'pytest', none: false, ok: false, output: 'ModuleNotFoundError: distutils', ms: 900 }, before: { command: 'pytest', none: false, ok: true, output: '', ms: 800 } } satisfies Trial));
  handle('projects.environment.make', () => done('projects.environment', 'Make the environment anew', {}));
  handle('projects.environment.remove', () => ({ freed: 40e6 }));

  let usage: Usage = {
    free: 21e9, trash: [],
    items: [
      { kind: 'version', id: 'node 24.1.0', lang: 'node', version: '24.1.0', name: 'Node.js 24.1.0', path: '', size: 190e6, users: [{ kind: 'project', id: 'website1', name: 'website' }], state: 'used' },
      { kind: 'version', id: 'node 20.9.0', lang: 'node', version: '20.9.0', name: 'Node.js 20.9.0', path: '', size: 180e6, lastUse: day(-90), users: [], state: 'unused' },
      { kind: 'version', id: 'node 25.1.0', lang: 'node', version: '25.1.0', name: 'Node.js 25.1.0', path: '', size: 185e6, lastUse: day(-2), users: [], state: 'perhaps' },
    ],
  };
  handle('runtimes.unused', () => usage);
  handle('runtimes.unused.remove', (i) => {
    const { items } = i as { items: { kind: string; id: string }[] };
    const gone = usage.items.filter((x) => items.some((y) => y.kind === x.kind && y.id === x.id));
    const trash: Trashed[] = gone.map((x) => ({ id: `t-${x.id}`, kind: x.kind, name: x.name, size: x.size, at: now(), until: day(7), from: x.path }));
    usage = { ...usage, items: usage.items.filter((x) => !gone.includes(x)), trash: [...usage.trash, ...trash] };
    return { items: trash, size: gone.reduce((s, x) => s + x.size, 0), freed: 0 };
  });
  handle('runtimes.trash.return', (i) => {
    const x = usage.trash.find((y) => y.id === (i as { id: string }).id);
    if (!x) throw fault('NOT-FOUND', 'This does not exist.', { status: 404 });
    usage = { ...usage, trash: usage.trash.filter((y) => y !== x), items: [...usage.items, { kind: x.kind, id: x.id.slice(2), name: x.name, path: x.from, size: x.size, users: [], state: 'perhaps' }] };
    return x;
  });
  handle('runtimes.trash.empty', () => { const freed = usage.trash.reduce((s, x) => s + x.size, 0); usage = { ...usage, trash: [] }; return { freed }; });

  const weakness = (id: string, name: string, more: Partial<Weakness>): Weakness => ({ id, names: [], title: `A hole in ${name}`, severity: 'high', link: `https://osv.dev/vulnerability/${id}`, name, version: '1.0.0', file: 'package-lock.json', manager: 'npm', dev: false, direct: true, urgency: 'soon', branch: false, ...more });
  let report: Report = {
    project: '', checked: false, reachable: ['shop.example.com'], level: 'low', dev: 'apart', own: false, locks: [], total: 0, private: 0, unknown: 0, list: [], devList: [], below: 0, aside: [],
  };
  handle('projects.weaknesses', () => report);
  handle('projects.weaknesses.check', () => {
    report = {
      ...report, checked: true, at: now(), tried: now(), locks: [{ file: 'package-lock.json', manager: 'npm' }], total: 312, private: 2, attacks: day(-1),
      list: [
        weakness('GHSA-1111-2222-3333', 'qs', { version: '6.5.1', severity: 'critical', urgency: 'now', attacked: day(-30), direct: false, through: ['express'], to: '6.5.3', fixed: '6.5.3', branch: true }),
        weakness('GHSA-4444-5555-6666', 'left-pad', {}),
      ],
      devList: [weakness('GHSA-7777-8888-9999', 'vite', { dev: true, urgency: 'later', to: '8.1.0' })],
    };
    return done('projects.weaknesses', 'Look for weaknesses', { count: 2 });
  });
  handle('projects.weaknesses.keep', (i) => {
    const x = i as { weakness: string; package: string; kind: 'aside' | 'watch'; reason: string; until: string };
    const kept = { ...x, by: 'Robin Example', at: now() };
    report = x.kind === 'watch' ? { ...report, list: report.list.map((w) => (w.id === x.weakness ? { ...w, watched: kept } : w)) } : { ...report, list: report.list.filter((w) => w.id !== x.weakness), aside: [...report.aside, kept] };
    return {};
  });
  handle('projects.weaknesses.return', (i) => { const x = i as { weakness: string }; report = { ...report, aside: report.aside.filter((k) => k.weakness !== x.weakness) }; return {}; });
  handle('projects.weaknesses.level', (i) => { const x = i as Pick<Report, 'level' | 'dev'>; report = { ...report, level: x.level, dev: x.dev, own: true }; return {}; });
  handle('projects.weaknesses.branch', () => done('projects.weaknesses.branch', 'Prepare a branch', { branch: 'nova/upgrade-qs-6.5.3' }));
}
