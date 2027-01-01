import { defineMock, fault } from '@/mock';
import type { Asked, Auto, Done, Installed, Overview, Part, Preview, Restarts, Run, Source, Sources, Update, Use } from './types.ts';

const ago = (h: number) => new Date(Date.now() - h * 3_600_000).toISOString();
const KB = 1000, MB = 1_000_000;
const shop: Use = { kind: 'service', name: 'nova-app-shop.service', title: 'shop', project: 'p1', projectName: 'shop' };
const nginx: Use = { kind: 'service', name: 'nginx.service', title: 'nginx' };
const up = (name: string, from: string, to: string, more: Partial<Update> = {}): Update => ({ name, arch: 'amd64', from, to, kind: 'version', size: 420 * KB, summary: '', source: 'ubuntu', kernel: false, uses: [], attacked: false, server: false, ...more });
const has = (name: string, version: string, summary: string, size: number, more: Partial<Installed> = {}): Installed => ({ name, arch: 'amd64', version, summary, size, chosen: true, vital: false, source: 'ubuntu', held: false, ...more });
const from = (id: string, name: string, more: Partial<Source> = {}): Source => ({
  id, name, address: `https://packages.example.org/${id}`, suites: ['noble'], parts: ['main'], file: `/etc/apt/sources.list.d/${id}.sources`, on: true, own: false, nova: false, added: false,
  keys: [{ print: '9DC858229FC7DD38854AE2D88D81803C0EBFCD88', owner: `${name} <packages@example.org>`, created: ago(20_000), expired: false, revoked: false }],
  limited: false, only: [], used: 2, names: [id], lists: ago(3), warnings: [], others: [], ...more,
});

export default defineMock(({ handle, emit, job }) => {
  let updates: Update[] = [
    up('openssl', '3.0.13-0ubuntu3.4', '3.0.13-0ubuntu3.5', { kind: 'security', severity: 'important', attacked: true, summary: 'Encryption for programs', size: 1.6 * MB, uses: [shop, nginx] }),
    up('nginx', '1.24.0-2ubuntu7.1', '1.24.0-2ubuntu7.3', { kind: 'security', severity: 'moderate', summary: 'Small, powerful web server', uses: [nginx] }),
    up('linux-image-generic', '6.8.0-45', '6.8.0-48', { kind: 'security', kernel: true, server: true, size: 48 * MB, summary: 'Linux kernel' }),
    up('tzdata', '2024a', '2024b', { kind: 'repair', summary: 'Time zones' }),
    up('curl', '8.5.0-2ubuntu10.4', '8.5.0-2ubuntu10.5', { waits: 'steps', summary: 'Fetches files from addresses' }),
  ];
  let installed: Installed[] = [
    has('nginx', '1.24.0-2ubuntu7.1', 'Small, powerful web server', 1.5 * MB), has('tzdata', '2024a', 'Time zones', 3.4 * MB), has('htop', '3.3.0-4', 'Shows running programs', 434 * KB),
    has('docker-ce', '5:27.3.1', 'Container engine', 102 * MB, { source: 'docker' }), has('systemd', '255.4-1', 'System manager', 11 * MB, { vital: true }),
    has('libssl3t64', '3.0.13-0ubuntu3.4', 'Encryption library', 6.5 * MB, { chosen: false }),
  ];
  let sources: Source[] = [
    from('ubuntu', 'Ubuntu', { address: 'http://archive.ubuntu.com/ubuntu', own: true, used: 640, names: ['nginx', 'htop'], parts: ['main', 'universe'] }),
    from('docker', 'Docker', { used: 1, names: ['docker-ce'] }),
    from('vendor', 'Database vendor', { used: 0, names: [], warnings: ['key-expired', 'not-used'], problem: { code: 'PKG-08-E1', message: 'The key of “Database vendor” has expired.', next: 'Get the new key from the publisher.' } }),
    from('nova', 'NOVA', { nova: true, used: 1, names: ['nova'] }),
  ];
  const auto: Auto = { mechanism: 'unattended-upgrades', package: 'unattended-upgrades', installed: true, on: true, which: 'security', restart: false, skips: ['docker-ce'], lastAt: ago(6), nextAt: ago(-18), last: ['libxml2'], unit: 'apt-daily-upgrade.timer' };
  let o: Overview = { family: 'apt', system: 'Ubuntu 24.04 LTS', listsAt: ago(3), half: [], cut: false, auto, silent: [] };
  let restarts: Restarts = {
    server: false, kernel: '6.8.0-45-generic', installed: '6.8.0-45-generic', for: [],
    list: [
      { kind: 'service', name: 'cron.service', title: 'cron', programs: ['cron'], files: ['/usr/lib/x86_64-linux-gnu/libc.so.6'], count: 1, alone: true, seen: false },
      { kind: 'service', name: 'ssh.service', title: 'ssh', programs: ['sshd'], files: ['/usr/lib/x86_64-linux-gnu/libcrypto.so.3'], count: 2, alone: false, vital: 'ssh', seen: false },
      { kind: 'service', name: 'nginx.service', title: 'nginx', programs: ['nginx'], files: ['/usr/lib/x86_64-linux-gnu/libssl.so.3'], count: 2, alone: true, seen: true },
      { kind: 'session', name: 'session-4.scope', title: 'session-4', account: 'robin', programs: ['bash'], files: ['/usr/bin/bash'], count: 1, alone: false, seen: false },
    ],
  };
  const history: Run[] = [];
  const plans = new Map<string, Preview>();
  let n = 0;

  handle('packages.overview', () => o);
  handle('packages.refresh', () => { o = { ...o, listsAt: ago(0), lists: undefined, quiet: undefined, silent: [] }; return { at: ago(0), sources: sources.length, silent: [], updates: updates.length }; });
  handle('packages.updates', ({ show, project }) => {
    const list = updates.filter((u) => (show === 'security' ? u.kind === 'security' : show === 'project' ? u.uses.some((x) => x.project === project) : true));
    return { list, security: updates.filter((u) => u.kind === 'security').length, size: list.reduce((s, u) => s + u.size, 0), projects: [{ kind: 'project', id: 'p1', name: 'shop' }] };
  });
  handle('packages.changes', ({ name }) => (name === 'tzdata' ? [] : [{ version: updates.find((u) => u.name === name)?.to ?? '1', text: ['Closes a hole in reading certificates.'], holes: ['CVE-2026-1234'] }]));
  handle('packages.installed', () => installed);
  handle('packages.search', ({ text, from: where }) => {
    const all = [
      { name: 'imagemagick', summary: 'Changes and converts pictures', version: '8:6.9.12', size: 330 * KB, source: 'ubuntu', foreign: false, by: 'words' },
      { name: 'nodejs', summary: 'Runs JavaScript on the server', version: '18.19.1', size: 11 * MB, source: 'ubuntu', foreign: false, by: 'name', newer: 'runtimes' },
      { name: 'pictures-pro', summary: 'Converts pictures', version: '2.0', size: 9 * MB, source: 'docker', foreign: true, by: 'name' },
    ].filter((f) => `${f.name} ${f.summary} picture converter`.toLowerCase().includes(text.toLowerCase()) && (f.name !== 'nodejs' || text.startsWith('node')));
    return { list: all.filter((f) => where === 'all' || !f.foreign).map((f) => ({ ...f, installed: installed.find((i) => i.name === f.name)?.version })), foreign: where === 'all' ? 0 : all.filter((f) => f.foreign).length };
  });
  handle('packages.history', () => history);
  handle('packages.run', ({ id }, c) => c.server.need(history.find((r) => r.id === id)));
  handle('packages.restarts', ({ show }) => ({ ...restarts, list: restarts.list.filter((s) => show === 'all' || (show === 'services' ? s.kind === 'service' : show === 'containers' ? s.kind === 'container' : !!s.problem)) }));

  const part = (name: string, more: Partial<Part> = {}): Part => ({ name, arch: 'amd64', asked: true, size: 300 * KB, disk: MB, source: 'ubuntu', ...more });
  handle('packages.preview', ({ do: what, packages, recommended, purge, unused }: Asked): Preview => {
    const names = packages.map((p) => p.name);
    if (what === 'remove' && names.includes('systemd')) throw fault('PKG-02-E2', 'Without this package the server would not start.', { next: 'There is no way around this.' });
    const p: Preview = {
      id: `plan-${++n}`, do: what, made: ago(0), install: [], update: [], remove: [], idle: [], download: 0, disk: 0, free: 9000 * MB, services: [], parents: [], left: [], confirm: '', uses: [], server: false,
      restore: { copies: false, projects: [], returns: 0, updates: 0 }, ssh: false,
    };
    if (what === 'install') p.install = [...names.map((x) => part(x, { to: '1.0' })), part('libexample1', { to: '2.1', asked: false }), ...(recommended ? [part('example-doc', { to: '2.1', asked: false })] : [])];
    else if (what === 'remove') {
      p.remove = [...names.map((x) => part(x, { from: '1.0' })), ...(unused ? [part('libexample1', { from: '2.1', asked: false, unused: true })] : [])];
      if (!unused) p.idle = [part('libexample1', { from: '2.1', asked: false })];
      if (names.includes('nginx')) {
        p.uses = [shop];
        p.restore.projects = [{ kind: 'project', id: 'p1', name: 'shop' }];
        p.problem = { code: 'PKG-02-E1', message: '“shop” uses this.', next: 'Change the project first, or remove it anyway.' };
      }
      p.kept = purge ? undefined : p.kept;
    } else {
      p.update = names.map((x) => { const u = updates.find((y) => y.name === x); return part(x, { from: u?.from ?? '2', to: u?.to ?? '1', returns: true, size: u?.size ?? MB }); });
      p.uses = [...new Map(updates.filter((u) => names.includes(u.name)).flatMap((u) => u.uses).map((x) => [x.name, x])).values()];
      p.restore = { copies: p.uses.some((x) => x.project), projects: p.uses.some((x) => x.project) ? [{ kind: 'project', id: 'p1', name: 'shop' }] : [], returns: names.length, updates: names.length };
      p.server = names.includes('linux-image-generic');
    }
    const all = [...p.install, ...p.update];
    p.download = all.reduce((s, x) => s + x.size, 0);
    p.disk = (p.install.length - p.remove.length) * MB;
    p.confirm = names.length > 3 ? `${names.length} packages` : names.join(', ');
    plans.set(p.id, p);
    return p;
  });

  const start = (title: string, p?: Preview) => {
    const id = `run-${++n}`, jid = `job-${id}`, parts = p ? [...p.install, ...p.update, ...p.remove] : [];
    const run: Run = { id, do: p?.do ?? 'finish', person: 'robin', at: ago(0), phase: 'changing', percent: 40, now: parts[0]?.name, result: '', parts, broken: [], quiet: [], brought: [], opened: [], settings: [], kept: false, left: [], copies: [], log: ['Reading package lists...', `Setting up ${parts[0]?.name ?? 'the rest'}`] };
    o = { ...o, run, job: jid };
    setTimeout(() => {
      const gone = p?.remove.map((x) => x.name) ?? [], news = p?.update.map((x) => x.name) ?? [];
      const over: Run = { ...run, phase: 'over', percent: 100, now: undefined, result: 'worked', ended: ago(0), ...(news.includes('nginx') && { settings: [{ package: 'nginx', file: '/etc/nginx/nginx.conf', other: '/etc/nginx/nginx.conf.dpkg-dist', kept: true }] }) };
      history.unshift(over);
      updates = updates.filter((u) => !news.includes(u.name));
      installed = [...installed.filter((i) => !gone.includes(i.name)), ...(p?.install ?? []).map((x) => has(x.name, x.to!, '', x.disk, { chosen: x.asked }))];
      o = { ...o, run: over, job: undefined, unfinished: undefined, half: [], cut: false, auto: { ...o.auto, ...(gone.includes(auto.package) && { installed: false, on: false }), ...(p?.install.some((x) => x.name === auto.package) && { installed: true, on: true }) } };
      const done: Done = { ...over, log: [], restarted: [], failed: [], later: [], server: false };
      job({ id: jid, state: 'succeeded', endedAt: ago(0), result: done });
      emit('update.finished', { kind: 'packages', id, name: title });
    }, 1200);
    return job({ id: jid, kind: 'packages.run', title, feature: 'PKG-04', object: { kind: 'packages', id, name: title }, state: 'running', step: `Changing ${parts[0]?.name ?? 'packages'}`, done: 40, total: 100, unit: '%', startedAt: ago(0) });
  };
  for (const [action, risk, word] of [['install', 'Critical', 'Installing'], ['update', 'Critical', 'Updating'], ['remove', 'Destroy', 'Removing'], ['automatic', 'Critical', 'Switching']] as const) {
    handle(`packages.${action}`, ({ plan, name, anyway }, c) => {
      const p = plans.get(plan);
      if (!p) throw fault('PKG-PLAN-OLD', 'This preview is too old.', { next: 'Look at it again and confirm it then.' });
      c.confirm(risk, name);
      c.fresh();
      if (p.problem?.code === 'PKG-02-E1' && !anyway) throw fault('PKG-02-E1', p.problem.message);
      plans.delete(plan);
      return start(`${word} ${name}`, p);
    });
  }
  handle('packages.finish', (_, c) => { c.confirm('Critical', 'last installation'); c.fresh(); return start('Completing the last installation'); });
  handle('packages.renew', ({ units }: { units: string[] }, c) => {
    c.confirm('Disrupt', units.map((u) => u.replace('.service', '')).join(', '));
    const id = `job-renew-${++n}`;
    setTimeout(() => {
      restarts = { ...restarts, list: restarts.list.filter((s) => !units.includes(s.name)) };
      job({ id, state: 'succeeded', endedAt: ago(0), result: { restarted: units, failed: [], left: [] } });
      emit('restart.required', { kind: 'server' });
    }, 800);
    return job({ id, kind: 'packages.renew', title: `Restarting ${units.length} services`, feature: 'SVC-02', object: { kind: 'service', id: units.join(' '), name: units.join(', ') }, state: 'running', step: '', done: 0, total: units.length, unit: 'steps', startedAt: ago(0) });
  });

  handle('packages.sources', (): Sources => ({ list: sources, family: 'apt', system: o.system, unsafe: sources.filter((s) => s.on && s.warnings.includes('key-expired')).length }));
  handle('packages.read-key', ({ key }) => {
    if (!key.includes('BEGIN PGP PUBLIC KEY BLOCK')) throw fault('PKG-KEY', 'This is not a usable public key.', { next: 'Copy the whole key from the page of the publisher, with its first and last line.', status: 422 });
    return [{ print: '35BAA0B33E9EB396F59CA838C0BA5CE6DC6315A3', owner: 'Example Publisher <keys@example.org>', created: ago(9000), expired: false, revoked: false }];
  });
  handle('packages.source-add', ({ name, address, suites = [], parts = [], replace, only = [], instead = [] }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    if (!/^https?:\/\//.test(address)) throw fault('INVALID', 'Enter an address that begins with https://, without an account or a password in it.', { status: 422, data: { field: 'address' } });
    const s = from(`added-${++n}`, name, { address, suites, parts, added: true, limited: replace !== 'everything', only, used: 0, names: [] });
    sources = [...sources.map((x) => (instead.includes(x.id) ? { ...x, on: false } : x)), s];
    emit('package.source-added', { kind: 'package-source', id: s.id, name });
    return s;
  });
  for (const [action, on] of [['source-remove', false], ['source-restore', true]] as const) {
    handle(`packages.${action}`, ({ id, name }, c) => {
      c.confirm('Critical', name);
      c.fresh();
      sources = sources.map((s) => (s.id === id ? { ...s, on } : s));
      return sources.find((s) => s.id === id);
    });
  }
});
