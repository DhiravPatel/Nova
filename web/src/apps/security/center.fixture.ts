import { fault, type MockApi } from '@/mock';
import type { Accounts, Aside, AsideIn, Finds, Find, Identity, IdentityIn, LinuxAccount, Point, Score, Visit, Visits, Weak, WeakEntry } from './types.ts';

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const DAY = 86_400;
const aside = (x: AsideIn): Aside => {
  if (x.reason.trim().length < 3) throw fault('INVALID', 'Write a reason, so that others understand it later.', { data: { field: 'reason' } });
  return { until: `${x.until}T00:00:00Z`, reason: x.reason, by: 'Robin', at: ago(0) };
};

/** An invented server for the overview, sign-ins, weaknesses, secrets, accounts and the cloud identity. */
export function center({ handle, emit, job }: MockApi) {
  const point = (check: string, severity: Point['severity'], section: string, object: Point['object'], data: Point['data'] = {}, feature = 'SEC-01'): Point => ({ key: `${check}:${object.id}`, check, severity, section, object, data, feature });
  const score: Score = {
    at: ago(1800), level: 'public', own: false, score: 40, checks: 20, aside: [], lower: [point('ssh-methods', 'low', 'ssh', { kind: 'ssh', id: 'ssh', name: 'SSH' })],
    open: [
      point('door-open', 'critical', 'firewall', { kind: 'port', id: '5432/tcp', name: '5432/tcp' }, { port: 5432, program: 'postgres', kind: 'postgres', container: true }, 'SEC-02'),
      point('secret-was-public', 'high', 'secrets', { kind: 'secret-find', id: 'f1', name: '/srv/shop/public/.env' }, { path: '/srv/shop/public/.env', kinds: ['password', 'key'], who: 'internet', group: '' }, 'SEC-10'),
      point('ssh-passwords', 'high', 'ssh', { kind: 'ssh', id: 'ssh', name: 'SSH' }, {}, 'SEC-04'),
      point('weakness', 'high', 'weaknesses', { kind: 'weakness', id: 'system:openssl', name: 'openssl' }, { name: 'openssl', count: 2, fix: 'update', to: '3.0.13-0ubuntu3.5', reasons: ['reachable', 'severe'] }, 'SEC-08'),
      point('project-without-backup', 'medium', 'backups', { kind: 'project', id: 'p1', name: 'shop' }),
      point('admin-without-person', 'low', 'accounts', { kind: 'account', id: 'ubuntu', name: 'ubuntu' }, { account: 'ubuntu', ways: ['sudo-without-password'], standard: 'aws' }, 'SEC-12'),
    ],
    fine: ['firewall-basis', 'firewall-unread', 'keys', 'blocks', 'sudo', 'signins', 'updates', 'people', 'repositories', 'runtimes', 'nova', 'identity', 'containers'],
    missing: [{ name: 'outside', feature: 'SEC-03', why: 'Nobody has looked from outside yet.' }],
    past: [
      { at: ago(1800), score: 40, complete: false, level: 'public', why: { new: [{ check: 'door-open', severity: 'critical', name: '5432/tcp', data: { port: 5432, program: 'postgres' } }], solved: [], level: false, aside: false } },
      { at: ago(DAY * 3), score: 62, complete: false, level: 'public', why: { new: [], solved: [], level: false, aside: false } },
    ],
  };
  score.problem = { code: 'SEC-01-E1', message: `1 of ${score.checks} checks could not run.`, next: 'The reason is shown, and the score is marked as incomplete.', status: 503, data: { missing: 1, checks: score.checks } };
  const run = (kind: string, title: string, step: string, done: () => void) => {
    const id = `${kind}-${Date.now()}`;
    setTimeout(() => { done(); job({ id, state: 'succeeded', endedAt: ago(0) }); }, 600);
    return job({ id, kind, title, feature: 'SEC-01', object: { kind: 'server', id: 'server', name: title }, state: 'running', step, done: 0, total: 0, unit: '', startedAt: ago(0) });
  };
  handle('security.score.get', () => structuredClone(score));
  handle('security.score.check', () => run('security.score', 'Check the security of this server', 'Looking at the accounts', () => { score.at = ago(0); }));
  handle('security.score.aside', (x: AsideIn) => {
    const p = score.open.find((y) => y.key === x.key);
    if (!p) throw fault('NOT-FOUND', 'This does not exist any more.');
    p.aside = aside(x);
    score.open = score.open.filter((y) => y !== p);
    score.aside.push(p);
    emit('security.score-changed', { kind: 'security-score', id: 'score', name: 'Security score' });
    return {};
  });
  handle('security.score.aside-off', ({ key }) => {
    const p = score.aside.find((y) => y.key === key);
    if (p) { delete p.aside; score.aside = score.aside.filter((y) => y !== p); score.open.push(p); }
    return {};
  });

  handle('cloud.rescue.get', () => ({ due: true }));

  const visit = (id: string, kind: Visit['kind'], account: string, x: Partial<Visit> = {}): Visit => ({ id, kind, account, person: '', name: '', key: false, from: '203.0.113.9', method: 'publickey', as: '', program: '', device: '', at: ago(3600), last: ago(3600), ended: '', count: 1, failed: false, full: false, marks: [], answer: '', mine: false, ...x });
  const visits: Visit[] = [
    visit('v1', 'ssh', 'dana', { person: 'p2', name: 'Dana', from: '198.51.100.77', marks: ['new-place', 'new-key'], full: true, at: ago(900), last: ago(900) }),
    visit('v2', 'nova', 'robin', { person: 'p1', name: 'Robin', method: 'passkey', device: 'Firefox on Linux', marks: ['unusual-hour'], mine: true }),
    visit('v3', 'raise', 'robin', { person: 'p1', name: 'Robin', as: 'root', program: 'sudo', from: '', method: '', mine: true, full: true }),
    visit('v4', 'ssh', 'backup', { count: 1440, at: ago(DAY), last: ago(60), from: '10.0.0.7' }),
    visit('v5', 'ssh', 'test', { failed: true, method: 'password', from: '192.0.2.44' }),
  ];
  handle('security.signins.list', ({ show = 'successful', period = 'week', person = '' }): Visits => {
    if (!['day', 'week', 'month', 'quarter', 'year'].includes(period)) throw fault('INVALID', 'Choose a time from a day to a year.');
    return structuredClone({
      visits: visits.filter((v) => (show === 'all' || v.failed === (show === 'failed')) && (!person || v.person === person)), more: false, since: ago(DAY * 60), trouble: '',
      failures: [{ day: ago(0).slice(0, 10), service: 'ssh', count: 1284, origins: 61 }, { day: ago(0).slice(0, 10), service: 'nova', count: 3, origins: 1 }],
      gaps: [{ from: ago(DAY + 2400), to: ago(DAY + 600), start: false }], problem: { code: 'SEC-07-E1', message: 'There are no records between 02:10 and 02:40.', next: '', status: 409 },
    });
  });
  const answer = (a: Visit['answer']) => ({ id }: { id: string }) => {
    const v = visits.find((x) => x.id === id);
    if (!v) throw fault('NOT-FOUND', 'This does not exist any more.');
    v.answer = a;
    return {};
  };
  handle('security.signins.ask', answer('asked'));
  handle('security.signins.mine', answer('mine'));
  handle('security.signins.other', answer('other'));

  const entry = (layer: WeakEntry['layer'], name: string, x: Partial<WeakEntry>): WeakEntry => ({ key: `${layer}:${name}`, layer, name, version: '', to: '', fix: 'none', packages: [name], count: 1, holes: [], title: '', severity: 'medium', attacked: [], running: 'unknown', world: 'unknown', users: [], programs: [], urgency: 'later', reasons: [], ...x });
  const weak: Weak = {
    at: ago(4000), system: 'Ubuntu:24.04:LTS', compared: 412, left: 0, dataAt: ago(4000), attacks: ago(4000), listsAt: ago(9000), trouble: '', supported: true, settings: { outside: true, urgent: ['attacked', 'reachable', 'severe'] }, unchecked: [],
    entries: [
      entry('system', 'openssl', { version: '3.0.13-0ubuntu3.4', to: '3.0.13-0ubuntu3.5', fix: 'update', packages: ['libssl3t64', 'openssl'], count: 2, holes: ['CVE-2026-0001', 'CVE-2026-0002'], title: 'Reading beyond the end of a message', severity: 'high', attacked: ['CVE-2026-0001'], running: 'yes', world: 'yes', users: ['nginx.service'], urgency: 'now', reasons: ['attacked', 'reachable', 'severe'] }),
      entry('restart', 'php8.3-fpm.service', { fix: 'restart', count: 0, severity: 'unknown', running: 'yes', world: 'yes', users: ['php8.3-fpm.service'], urgency: 'soon', reasons: ['reachable'] }),
      entry('project', 'lodash', { project: { kind: 'project', id: 'p1', name: 'shop' }, version: '4.17.20', to: '4.17.21', fix: 'update', holes: ['GHSA-0000-0000-0001'], severity: 'high', urgency: 'soon', reasons: ['severe'] }),
      entry('system', 'libxml2', { version: '2.9.14', holes: ['CVE-2026-0003'], severity: 'low', running: 'no', world: 'no' }),
    ],
  };
  handle('security.weak.get', () => structuredClone(weak));
  handle('security.weak.check', () => run('security.weak', 'Compare the software with known weaknesses', 'Looking at what runs', () => { weak.at = ago(0); }));
  handle('security.weak.settings', (x) => { weak.settings = x; return {}; });
  const entryOf = (key: string) => { const e = weak.entries.find((x) => x.key === key); if (!e) throw fault('NOT-FOUND', 'This does not exist any more.'); return e; };
  handle('security.weak.aside', (x: AsideIn) => { entryOf(x.key).aside = aside(x); return {}; });
  handle('security.weak.aside-off', ({ key }) => { delete entryOf(key).aside; return {}; });

  const find = (id: string, path: string, x: Partial<Find>): Find => ({ id, path, place: '/srv/shop', kinds: ['password'], line: 3, who: 'accounts', group: '', url: '', example: false, asked: false, account: 'robin', first: ago(DAY * 2), last: ago(7000), state: 'open', closedAt: '', byNova: false, still: false, mine: true, ...x });
  const shop = { kind: 'project', id: 'p1', name: 'shop' };
  const finds: Finds = {
    last: { at: ago(7000), where: ['projects', 'web'], by: 'Robin', files: 18_212, fine: 4, unread: 2, large: 1, cut: false },
    problem: { code: 'SEC-10-E1', message: 'This file can be downloaded by anyone: ".env" of "shop".', next: 'Access is blocked at once, and changing the secrets is the next step.', status: 409 },
    finds: [
      find('f1', '/srv/shop/public/.env', { project: shop, kinds: ['password', 'key'], who: 'internet', url: 'https://shop.example.com/.env', asked: true, state: 'closed', closedAt: ago(7000), byNova: true }),
      find('f2', '/srv/shop/config/mail.ini', { project: shop, line: 12 }),
      find('f3', '/srv/shop/.env.example', { project: shop, example: true }),
      find('f4', '/home/dana/tool/settings.py', { who: 'group', group: 'www-data', account: 'dana', mine: false }),
      find('f5', '/srv/shop/public/config.js', { project: shop, who: 'internet', url: 'https://shop.example.org/config.js', asked: true, account: 'dana', mine: false, blocks: true }),
    ],
  };
  const findOf = (id: string) => { const f = finds.finds.find((x) => x.id === id); if (!f) throw fault('NOT-FOUND', 'This does not exist any more.'); return f; };
  handle('security.secrets.get', () => structuredClone(finds));
  handle('security.secrets.scan', ({ where }) => run('security.secrets', 'Search for exposed secrets', `Searching in ${where.join(', ')}`, () => { finds.last = { ...finds.last!, at: ago(0), where }; }));
  handle('security.secrets.close', ({ id }) => Object.assign(findOf(id), { state: 'closed', closedAt: ago(0), byNova: false }));
  handle('security.secrets.block', ({ id }) => Object.assign(findOf(id), { blocked: 'shop.example.org' }));
  handle('security.secrets.unblock', ({ id }) => { delete findOf(id).blocked; return {}; });
  handle('security.secrets.back', ({ id }) => { Object.assign(findOf(id), { state: 'open', closedAt: '', byNova: false }); return {}; });
  handle('security.secrets.harmless', (x: AsideIn) => { findOf(x.key).harmless = aside(x); return {}; });
  handle('security.secrets.harmless-off', ({ key }) => { delete findOf(key).harmless; return {}; });

  const account = (name: string, uid: number, kind: LinuxAccount['kind'], x: Partial<LinuxAccount> = {}): LinuxAccount => ({ name, uid, kind, full: '', home: `/home/${name}`, shell: '/bin/bash', login: true, password: 'none', ended: false, locked: false, groups: [], strong: [], running: 0, people: [], seen: '', marks: [], ...x });
  const accounts: Accounts = {
    files: ['/etc/sudoers', '/etc/sudoers.d/90-cloud-init-users', '/etc/sudoers.d/old'], changes: [], since: ago(DAY * 120),
    problem: { code: 'SEC-12-E1', message: 'This rule uses names that do not exist any more.', next: 'It is shown and can be removed.', status: 409 },
    accounts: [
      account('root', 0, 'root', { home: '/root', strong: ['uid'], fixed: 'root' }),
      account('robin', 1000, 'person', { full: 'Robin', password: 'set', changed: ago(DAY * 300), strong: ['sudo'], groups: ['sudo'], people: [{ id: 'p1', name: 'Robin', account: 'robin' }], seen: ago(600), fixed: 'me', running: 4 }),
      account('ubuntu', 1001, 'person', { strong: ['sudo-without-password'], standard: 'Amazon Web Services', marks: ['admin-without-person', 'account-unused'] }),
      account('dana', 1002, 'person', { full: 'Dana', strong: ['group:docker'], groups: ['docker'], people: [{ id: 'p2', name: 'Dana', account: 'dana' }], seen: ago(900), running: 2 }),
      account('postgres', 114, 'service', { home: '/var/lib/postgresql', password: 'set', fixed: 'service', marks: ['service-with-shell'], running: 7 }),
      account('www-data', 33, 'service', { home: '/var/www', shell: '/usr/sbin/nologin', login: false, fixed: 'service' }),
    ],
    rules: [
      { kind: 'group', name: 'sudo', missing: false, accounts: ['robin'], as: ['ALL'], commands: [{ text: 'ALL' }], free: false, all: true, root: true, hosts: [], files: ['/etc/sudoers'] },
      { kind: 'user', name: 'ubuntu', missing: false, accounts: ['ubuntu'], as: [], commands: [{ text: 'ALL' }], free: true, all: true, root: true, hosts: [], files: ['/etc/sudoers.d/90-cloud-init-users'] },
      { kind: 'user', name: 'deploy', missing: true, accounts: [], as: [], commands: [{ text: '/usr/bin/vim /etc/motd', root: 'starts' }], free: true, all: false, root: true, hosts: [], files: ['/etc/sudoers.d/old'] },
    ],
  };
  const accountOf = (name: string) => accounts.accounts.find((a) => a.name === name)!;
  handle('security.accounts.list', ({ show }) => structuredClone({ ...accounts, accounts: accounts.accounts.filter((a) => show === 'all' || (show === 'services') === (a.kind === 'service') || (show === 'people' && a.marks.length > 0)) }));
  handle('security.accounts.lock', ({ account: name }, call) => {
    call.confirm('Critical', name);
    call.fresh();
    const a = accountOf(name);
    Object.assign(a, { ended: true, locked: true });
    accounts.changes.unshift({ id: `c${accounts.changes.length}`, at: ago(0), account: name, what: 'locked', by: 'Robin' });
    return { id: accounts.changes[0]!.id, running: a.running };
  });
  handle('security.accounts.group-remove', ({ account: name, group }, call) => {
    call.confirm('Critical', name);
    call.fresh();
    const a = accountOf(name);
    a.strong = a.strong.filter((s) => s !== `group:${group}`);
    accounts.changes.unshift({ id: `c${accounts.changes.length}`, at: ago(0), account: name, what: 'group', group, by: 'Robin' });
    return { id: accounts.changes[0]!.id, running: a.running };
  });
  handle('security.accounts.back', ({ id, account: name }, call) => {
    call.confirm('Critical', name);
    call.fresh();
    const c = accounts.changes.find((x) => x.id === id);
    if (!c) throw fault('NOT-FOUND', 'This does not exist any more.');
    if (c.what === 'locked') Object.assign(accountOf(name), { ended: false, locked: false }); else accountOf(name).strong.push(`group:${c.group}`);
    accounts.changes = accounts.changes.filter((x) => x !== c);
    return {};
  });

  const identity: Identity = {
    provider: 'aws', state: 'there', role: 'web-server', wide: [], older: 'yes', secrets: [], usable: true, active: false, accounts: ['backup', 'dana', 'robin', 'www-data'],
    askers: [{ account: 'root', since: ago(DAY * 9), always: true, allowed: true }, { account: 'backup', since: ago(DAY * 5), always: false, allowed: true }],
  };
  handle('security.identity.get', () => structuredClone(identity));
  handle('security.identity.set', (x: IdentityIn, call) => {
    call.confirm('Critical', 'identity');
    call.fresh();
    const may = (a: string) => x.allow === 'all' || x.accounts.includes(a);
    const lost = identity.askers.find((a) => !a.always && !may(a.account!) && !x.known.includes(a.account!));
    if (lost) throw fault('SEC-17-E1', `"${lost.account}" uses the cloud identity.`, { next: 'It is allowed specifically.', data: { who: lost.account, container: false } });
    Object.assign(identity, { active: true, choice: { allow: x.allow, accounts: x.accounts, containers: x.containers, at: ago(0), by: 'Robin' } });
    for (const a of identity.askers) a.allowed = a.always || may(a.account!);
    return {};
  });
  handle('security.identity.newer', (_, call) => { call.confirm('Critical', 'identity'); call.fresh(); identity.older = 'no'; return {}; });
}
