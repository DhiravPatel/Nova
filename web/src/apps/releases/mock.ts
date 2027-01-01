import { defineMock, fault, type MockStream } from '@/mock';
import type { App, BackPlan, Build, CleanPlan, CommitInfo, Compared, Curves, EndPlan, Env, EnvCompared, Fault, Looked, LogLine, Mark, Plan, Point, Preview, Release, RunDetails, RunStep, Version } from './types.ts';

const MIN = 60_000;
const HOUR = 60 * MIN;
const at = (ms: number) => new Date(Date.now() + ms).toISOString();
const hex = (s: string) => { let h = 7; let out = ''; while (out.length < 40) { for (const c of s) h = (h * 33 + c.charCodeAt(0)) >>> 0; out += h.toString(16).padStart(8, '0'); } return out.slice(0, 40); };
const commit = (subject: string, hours: number, author = 'Robin Example'): CommitInfo => ({ id: hex(subject), subject, author, at: at(-hours * HOUR) });

/** What happens with a commit when it is released. */
type Fate = 'ok' | 'build' | 'health' | 'worse';
const news: [CommitInfo, Fate][] = [
  [commit('Show the delivery date', 1), 'ok'],
  [commit('Sort the orders by date', 3, 'Sam Example'), 'build'],
  [commit('Ask the new address service', 5), 'health'],
  [commit('Round prices up', 9, 'Sam Example'), 'worse'],
];
const olds = [commit('Add a search for products', 30), commit('Remember the basket', 80, 'Sam Example'), commit('Add the basket', 200)];
const commits = [...news.map(([c]) => c), ...olds];

const plans = {
  node: { style: 'folder', method: 'automatic', runtimes: [{ lang: 'node', version: '22.11.0' }], steps: [{ id: 'install', title: 'Install the packages', command: 'npm ci' }, { id: 'build', title: 'Build the application', command: 'npm run build' }], start: 'npm start', kept: [{ path: 'uploads' }], assets: [], memoryMB: 512, store: true },
  pages: { style: 'static', method: 'automatic', runtimes: [{ lang: 'node', version: '22.11.0' }], steps: [{ id: 'build', title: 'Build the pages', command: 'npm run build' }], output: 'dist', single: true, kept: [], assets: ['assets'], store: true },
  python: { style: 'folder', method: 'commands', runtimes: [{ lang: 'python', version: '3.12.7' }], steps: [{ id: 'install', title: 'Install the packages', command: 'pip install -r requirements.txt' }], start: 'gunicorn ledger.wsgi --bind 127.0.0.1:$PORT', kept: [], assets: [], store: false },
  box: { style: 'container', method: 'file', runtimes: [], steps: [], file: 'Dockerfile', port: 8080, kept: [], assets: [], store: true },
} satisfies Record<string, Plan>;

let count = 0;
const release = (app: string, c: CommitInfo, plan: Plan, more: Partial<Release> = {}): Release => ({
  id: `r-${app}-${c.id.slice(0, 7)}`, app, commit: c.id, subject: c.subject, author: c.author, state: 'stored', star: false, worked: true, size: 84_000_000 + 3_100_000 * (++count % 7), files: 4120, digest: hex(`${app}${c.id}`).slice(0, 32), builtMs: 74_000, createdAt: c.at, plan, tools: plan.runtimes, ...more,
});
const env = (name: string, more: Partial<Env> = {}): Env => ({
  name, label: name === 'production' ? 'Production' : 'Test', colour: name === 'production' ? 'red' : 'teal', strict: name === 'production', values: name === 'production' ? 'production' : 'test', data: 'own', strategy: 'beside', finishSec: 30, trial: 0,
  watch: { minutes: 10, signs: ['checks', 'restarts'], then: name === 'production' ? 'back' : 'tell' }, addresses: [], stopped: false, ...more,
});
const usualBuild: Build = { memoryMB: 0, minutes: 0, variables: [], packages: true };
const app = (id: string, name: string, project: string, projectName: string, plan: Plan, envs: Env[], more: Partial<App> = {}): App => ({
  id, name, project, projectName, folder: `/home/robin/projects/${projectName}`, account: 'robin', mine: true, style: plan.style, plan, checks: [{ kind: 'address', path: '/health', seconds: 5 }], health: { row: 3, withinSec: 120 },
  keep: { working: 5, failed: 2 }, build: usualBuild, state: envs.some((e) => e.live) ? 'live' : 'new', envs, removed: [], createdAt: at(-900 * HOUR), ...more,
});

const stepsOf = (a: App, kind: RunDetails['kind']): RunStep[] => {
  const s = (id: string, k: RunStep['kind'], title = ''): RunStep => ({ id, title, kind: k, state: 'waiting', lines: 0 });
  const program = a.style !== 'static';
  const builds = kind === 'release' || kind === 'trial';
  return [
    ...(builds ? [s('fetch', 'fetch'), ...a.plan.steps.map((x) => s(`build-${x.id}`, 'build', x.title)), s('store', 'store')] : []),
    ...(a.database && kind !== 'back' && kind !== 'automatic' && kind !== 'trial' ? [s('database', 'database')] : []),
    ...(program ? [s('start', 'start'), s('check', 'check')] : []),
    ...(kind === 'trial' ? [] : [s('switch', 'switch'), ...(program ? [s('finish', 'finish')] : []), ...(kind === 'release' || kind === 'promote' ? [s('watch', 'watch')] : [])]),
  ];
};
const G = '\u001b[32m';
const R = '\u001b[31m';
const D = '\u001b[2m';
const O = '\u001b[0m';
/** What the steps write; the last lines are those before the step ends. */
const written = (step: RunStep, r: RunDetails, fate: Fate): string[] => {
  switch (step.kind) {
    case 'fetch': return [`Commit ${r.release.commit?.slice(0, 12)}: ${r.release.subject}`];
    case 'build':
      if (step.id === 'build-install') return ['$ npm ci', `${D}npm warn deprecated inflight@1.0.6: This module is not supported${O}`, ...Array.from({ length: 24 }, (_, i) => `${G}+${O} package-${i + 1}@${(i % 5) + 1}.${i % 9}.0`), 'added 412 packages in 9s'];
      return ['$ npm run build', `${G}✓${O} 148 modules transformed.`, ...(fate === 'build' ? ['Checking types …', `${R}src/orders/list.ts:42:17 - error TS2345: Argument of type 'string' is not assignable to parameter of type 'Date'.${O}`, '', '42   return sort(orders, order.at);', '                         ~~~~~~~~', 'Found 1 error in src/orders/list.ts:42'] : ['dist/index.html   0.61 kB', 'dist/assets/index-3f2a9c1.js   142.80 kB │ gzip: 46.13 kB', `${G}✓ built in 3.42s${O}`])];
    case 'store': return ['4120 files, 84112 KB, fingerprint 3f2a9c1be0774d01'];
    case 'database': return ['Making a copy of the project and its databases', 'Copy c-20 is complete', '$ npx prisma migrate deploy', '1 migration found', 'All migrations have been applied.'];
    case 'start': return ['Starting on port 41873', 'Server listens on 127.0.0.1:41873'];
    case 'check': return fate === 'health' ? ['Not yet: the answer had the status 503', 'Not yet: the answer had the status 503', "Error: connect ECONNREFUSED 127.0.0.1:5432", 'Not yet: the answer had the status 503'] : ['Healthy, 1 of 3 (41 ms)', 'Healthy, 2 of 3 (18 ms)', 'Healthy, 3 of 3 (17 ms)'];
    case 'switch': return ['Visitors are led to the new version (12 ms)'];
    case 'finish': return ['The former version finishes its requests and waits for an hour in case you go back.'];
    default: return ['Watching for 10 minutes'];
  }
};
const LONG = 100_000;

/** What each action takes, as in docs/api-releases.md. */
const fields: Record<string, string> = {
  'apps.get': 'app', 'apps.look': 'project dir', 'apps.create': 'project name plan checks health env database test', 'apps.try': 'app', 'apps.ready': 'app env', 'apps.edit': 'app name plan checks checksPaused database test health keep build group order',
  'apps.database.set': 'app name database', 'apps.triggers.set': 'app env trigger', 'apps.triggers.pause': 'app env paused frozen', 'apps.triggers.test': 'app env', 'apps.host.set': 'app user secret',
  'apps.env.set': 'app env label colour strict values strategy finishSec trial watch data new anyway', 'apps.env.compare': 'app a b', 'apps.env.remove': 'app env name', 'apps.env.back': 'app env name', 'apps.maintenance': 'app name env on text until people',
  'apps.stop': 'app name env visitors to', 'apps.start': 'app name env', 'apps.end.plan': 'app', 'apps.delete': 'app name backup visitors to addresses secrets kept anyway', 'apps.forget': 'app',
  'releases.versions': 'app fetch', 'releases.preview': 'app env version', 'releases.start': 'app name env version anyway reason short group', 'releases.promote': 'app name from to anyway', 'releases.back.plan': 'app env release', 'releases.back': 'app name env release settings group',
  'releases.reason': 'run reason', 'releases.list': 'app env person result from to search after limit', 'releases.get': 'run', 'releases.compare': 'app a b', 'releases.stop': 'run', 'releases.star': 'release star', 'releases.clean.plan': 'app', 'releases.clean': 'app releases store', 'releases.look': 'app env',
  'releases.log': 'run step after only', 'releases.output': 'app env release speed text levels', 'releases.log.save': 'run',
};

/** `none`: nothing was prepared yet. `pace`: milliseconds between two groups of lines. */
export const releases = (how: 'ready' | 'none' = 'ready', { pace = 350 }: { pace?: number } = {}) => defineMock((api) => {
  const { emit, job } = api;
  const strange = (action: string, i: unknown) => {
    const l = Object.keys((i ?? {}) as object).filter((k) => !fields[action]?.split(' ').includes(k));
    if (l.length) throw fault('INVALID', `The mock server does not know the field ${l.join(', ')} of ${action}.`, { status: 422 });
  };
  /** Refuses fields that the real server does not know, so that a difference shows in the tests. */
  const handle: typeof api.handle = (action, fn) => api.handle(action, (i, c) => { strange(action, i); return fn(i, c); });
  const none = () => fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404 });

  const store = new Map<string, Release>();
  const keep = (r: Release) => { store.set(r.id, r); return r; };
  const runs: RunDetails[] = [];
  const lines = new Map<string, LogLine[]>();
  const removed = new Map<string, Env>();
  let apps: App[] = [];

  const ended = (a: App, e: Env, r: Release, hours: number, more: Partial<RunDetails> = {}): RunDetails => {
    const kind = more.kind ?? 'release';
    const from = Date.now() - hours * HOUR;
    const failed = more.state === 'failed';
    const steps = stepsOf(a, kind);
    const stop = failed ? steps.findIndex((s) => s.id === 'build-build') : -1;
    const run: RunDetails = {
      id: `run-${runs.length + 1}`, app: a.id, env: e.name, envLabel: e.label, kind, origin: 'person', person: 'Robin Example', release: r, state: 'done', step: '', startedAt: new Date(from).toISOString(), ...(!failed && { switchedAt: new Date(from + 96_000).toISOString() }), endedAt: new Date(from + 128_000).toISOString(),
      steps: [], database: [], warnings: [], changes: [commits.find((c) => c.id === r.commit)!].filter(Boolean), checks: failed ? [] : [{ ok: true, ms: 18 }], ...more,
    };
    const l: LogLine[] = [];
    run.steps = steps.map((s, i) => {
      if (stop >= 0 && i > stop) return { ...s, state: 'skipped' };
      const text = written(s, run, failed ? 'build' : 'ok');
      const first = l.length;
      text.forEach((x, n) => l.push({ n: l.length + 1, step: s.id, at: new Date(from + i * 9000 + n * 40).toISOString(), text: x, ...(/error/i.test(x) && { bad: true }) }));
      const cause = i === stop ? l.slice(first).find((x) => /error TS/.test(x.text)) : undefined;
      return { ...s, state: i === stop ? 'failed' : 'done', startedAt: new Date(from + i * 9000).toISOString(), ms: 9000, lines: text.length, ...(cause && { cause: { n: cause.n, key: 'types', text: cause.text } }) };
    });
    lines.set(run.id, l);
    runs.push(run);
    return run;
  };

  if (how === 'ready') {
    const cs = olds;
    const shop = app('shop', 'Shop', 'shopapi1', 'shop-api', plans.node, [env('test'), env('production')], { group: 'Shop', order: 1, database: { step: { id: 'database', title: '', command: 'npx prisma migrate deploy' }, when: 'before', copy: true, minutes: 10 }, host: { kind: 'github', name: 'GitHub', user: 'robin' } });
    const s = cs.map((c) => keep(release('shop', c, plans.node)));
    const tried = keep(release('shop', news[0]![0], plans.node));
    keep(release('shop', news[1]![0], plans.node, { worked: false, state: 'rejected' }));
    ended(shop, shop.envs[1]!, s[2]!, 198);
    ended(shop, shop.envs[1]!, s[1]!, 79, { former: s[2], person: 'Sam Example' });
    ended(shop, shop.envs[1]!, s[2]!, 78, { kind: 'back', former: s[1], reason: 'The basket was empty after signing in.' });
    ended(shop, shop.envs[1]!, s[1]!, 60, { former: s[2], person: 'Sam Example' });
    ended(shop, shop.envs[0]!, keep(release('shop', news[1]![0], plans.node, { worked: false, state: 'rejected' })), 2.8, { state: 'failed', person: 'Sam Example', error: { code: 'DEP-BUILD-FAILED', message: 'The build failed in the step “Build the application”.', next: 'The log opens at the line that looks like the cause. The present version keeps running.' } });
    const last = ended(shop, shop.envs[1]!, s[0]!, 29, { former: s[1] });
    const test = ended(shop, shop.envs[0]!, tried, 0.7, { origin: 'push', person: undefined });
    s[2]!.star = true;
    const trigger = { paths: [], how: 'message' as const, paused: false, seenAt: at(-0.7 * HOUR), last: news[0]![0].id, refused: 0 };
    Object.assign(shop.envs[0]!, { live: tried, last: test, now: { phase: 'ready', code: 0, restarts: 0, since: at(-0.7 * HOUR) }, trigger: { ...trigger, when: 'push', branch: 'main', refused: 2, refusals: [{ at: at(-5 * HOUR), why: 'signature' }, { at: at(-9 * HOUR), why: 'branch' }] }, addresses: [{ id: 'd1', name: 'test.shop.example', state: 'works' }] } satisfies Partial<Env>);
    Object.assign(shop.envs[1]!, { live: s[0], standby: undefined, last, now: { phase: 'ready', code: 0, restarts: 0, since: at(-29 * HOUR) }, addresses: [{ id: 'd2', name: 'shop.example', state: 'works' }, { id: 'd3', name: 'www.shop.example', state: 'works' }] } satisfies Partial<Env>);
    shop.state = 'live';

    const c1 = commit('Explain the new prices', 50);
    const book = app('handbook', 'Handbook', 'website1', 'website', plans.pages, [env('production')]);
    const b = keep(release('handbook', c1, plans.pages, { size: 4_200_000 }));
    Object.assign(book.envs[0]!, { live: b, last: ended(book, book.envs[0]!, b, 49, { changes: [c1] }), addresses: [{ id: 'd4', name: 'handbook.example', state: 'works' }] } satisfies Partial<Env>);
    book.state = 'live';

    const ledger = app('ledger', 'Ledger', 'shopapi1', 'shop-api', plans.python, [env('production', { data: 'shared' })], { group: 'Shop', order: 2 });
    const [l2, l1] = [commit('Close the year', 6, 'Sam Example'), commit('Print invoices', 90)];
    const [r2, r1] = [keep(release('ledger', l2, plans.python)), keep(release('ledger', l1, plans.python))];
    ended(ledger, ledger.envs[0]!, r1, 89, { changes: [l1] });
    ended(ledger, ledger.envs[0]!, r2, 5, { state: 'reversed', former: r1, changes: [l2], person: 'Sam Example' });
    Object.assign(ledger.envs[0]!, { live: r1, last: ended(ledger, ledger.envs[0]!, r1, 4.9, { kind: 'automatic', origin: 'watch', person: undefined, former: r2, asksReason: true, changes: [] }), now: { phase: 'ready', code: 0, restarts: 0, since: at(-4.9 * HOUR) }, frozen: { since: at(-4.9 * HOUR), why: 'automatic' } } satisfies Partial<Env>);
    ledger.state = 'live';
    apps = [shop, book, ledger, app('tools', 'Tools', 'website1', 'website', plans.box, [env('test')], { checks: [] })];
    // A run with a very long log.
    const long = ended(book, book.envs[0]!, b, 48, { kind: 'release', changes: [c1] });
    long.id = 'run-long';
    lines.set('run-long', Array.from({ length: LONG }, (_, i) => ({ n: i + 1, step: 'build-build', at: long.startedAt, text: `${G}✓${O} page ${i + 1} of ${LONG}: /handbook/${i % 40}/chapter-${i}.html` })));
    long.steps = long.steps.map((x) => (x.id === 'build-build' ? { ...x, lines: LONG } : { ...x, lines: 0 }));
  }

  // ---- telling ------------------------------------------------------------------------
  const watchers = new Set<MockStream>();
  const tell = () => { const list = structuredClone(apps); watchers.forEach((s) => s.send({ apps: list })); };
  interface Reader { s: MockStream; step?: string; only: string }
  const readers = new Map<string, Set<Reader>>();
  const say = (run: string, m: { lines?: LogLine[]; step?: RunStep }) => readers.get(run)?.forEach((x) => {
    if (m.step) x.s.send({ step: { ...m.step } });
    const l = x.only === 'steps' ? [] : (m.lines ?? []).filter((y) => (!x.step || y.step === x.step) && (x.only !== 'errors' || y.bad));
    if (l.length) x.s.send({ lines: l });
  });
  const find = (id: string): App => { const a = apps.find((x) => x.id === id); if (!a) throw none(); return a; };
  const envOf = (a: App, name: string): Env => { const e = a.envs.find((x) => x.name === name); if (!e) throw none(); return e; };
  const runOf = (id: string): RunDetails => { const r = runs.find((x) => x.id === id); if (!r) throw none(); return r; };
  const named = (a: App, name: string) => { if (a.name !== name) throw fault('DEP-RENAMED', 'This application has another name by now.', { next: 'Look at it again and confirm the present name.' }); };
  const changed = (a: App, event = 'app.changed') => { tell(); emit(event, { kind: 'app', id: a.id, name: a.name }); };
  const small = (r: RunDetails) => { const { steps: _s, changes: _c, checks: _k, database: _d, ...x } = r; return x; };

  // ---- a run, step by step --------------------------------------------------------------
  const timers = new Map<string, ReturnType<typeof setTimeout>>();
  const over = (r: RunDetails, more: Partial<RunDetails>) => {
    Object.assign(r, { endedAt: at(0), step: '', ...more });
    clearTimeout(timers.get(r.id));
    const a = apps.find((x) => x.id === r.app);
    const e = a?.envs.find((x) => x.name === r.env);
    if (e?.run?.id === r.id) { delete e.run; if (r.kind !== 'trial') e.last = small(r); }
    if (r.job) job({ id: r.job, state: r.state === 'failed' ? 'failed' : r.state === 'stopped' ? 'stopped' : 'succeeded', result: { run: r.id }, ...(r.error && { error: r.error }) });
    if (a) changed(a, r.state === 'failed' ? 'deployment.failed' : 'deployment.done');
    const next = runs.find((x) => x.state === 'waiting' && x.app === r.app);
    if (next) play(next);
  };
  const fateOf = (r: RunDetails): Fate => (r.kind === 'release' || r.kind === 'trial' ? news.find(([c]) => c.id === r.release.commit)?.[1] ?? 'ok' : 'ok');
  const play = (r: RunDetails) => {
    const a = find(r.app);
    const e = envOf(a, r.env);
    const fate = fateOf(r);
    const log = lines.get(r.id) ?? [];
    lines.set(r.id, log);
    r.state = 'running';
    const step = (i: number) => {
      const s = r.steps[i];
      if (!s) return over(r, { state: 'done' });
      Object.assign(s, { state: 'running', startedAt: at(0) });
      r.step = s.id;
      if (s.kind === 'watch') {
        r.state = 'watching';
        r.watchUntil = at(e.watch.minutes * MIN);
        if (r.before) r.after = fate === 'worse' ? { requests: 210, errors: 14, ms: 240, restarts: 0 } : { requests: 210, errors: 0.5, ms: 61, restarts: 0 };
      }
      if (e.run?.id === r.id) e.run = small(r);
      if (r.job) job({ id: r.job, step: s.title || s.kind, done: i, total: r.steps.length, unit: 'steps' });
      say(r.id, { step: s });
      changed(a, 'deployment.step');
      const text = written(s, r, fate);
      const part = Math.max(1, Math.ceil(text.length / 4));
      const write = (from: number) => {
        const now = text.slice(from, from + part).map((x, k): LogLine => ({ n: log.length + k + 1, step: s.id, at: at(0), text: x, ...(/\berror\b/i.test(x) && { bad: true }) }));
        log.push(...now);
        s.lines += now.length;
        say(r.id, { lines: now });
        timers.set(r.id, setTimeout(() => (from + part < text.length ? write(from + part) : done()), s.kind === 'watch' ? pace * 12 : pace));
      };
      const done = () => {
        s.ms = Date.now() - Date.parse(s.startedAt!);
        const bad = (fate === 'build' && s.id === 'build-build') || (fate === 'health' && s.kind === 'check');
        s.state = bad ? 'failed' : 'done';
        if (bad) {
          const l = log.findLast((x) => x.step === s.id && x.bad)!;
          s.cause = { n: l.n, key: fate === 'build' ? 'types' : 'database', text: l.text };
          r.steps.slice(i + 1).forEach((x) => { x.state = 'skipped'; });
          r.release.state = 'rejected';
          r.release.worked = false;
          if (fate === 'health') r.checks = [{ ok: false, why: 'status', status: 503, text: 'Service unavailable: the database does not answer', ms: 12, database: true }];
        }
        say(r.id, { step: s });
        if (bad) {
          return over(r, { state: 'failed', error: fate === 'build' ? { code: 'DEP-BUILD-FAILED', data: { run: r.id, step: s.title, code: 1 }, message: `The build failed in the step “${s.title}”.`, next: 'The log opens at the line that looks like the cause. The present version keeps running.' }
            : { code: 'DEP-UNHEALTHY', data: { run: r.id, status: 503 }, message: 'The new version did not become healthy: the answer had the status 503.', next: 'The log shows what the program said. The present version keeps running.' } });
        }
        if (s.kind === 'check') r.checks = [{ ok: true, ms: 17 }];
        if (s.kind === 'switch') {
          r.switchedAt = at(0);
          if (a.style !== 'static' && e.addresses.length) r.before = { requests: 960, errors: 0.4, ms: 72, restarts: 0 };
          e.standby = e.live;
          e.live = r.release;
          e.stopped = false;
          e.now = { phase: 'ready', code: 0, restarts: 0, since: at(0) };
          Object.assign(r.release, { state: 'live', worked: true });
          a.state = 'live';
          if (r.kind === 'back' || r.kind === 'automatic') e.frozen = { since: at(0), why: r.kind };
        }
        if (s.kind === 'watch' && fate === 'worse' && e.standby) {
          const former = e.standby;
          over(r, { state: 'reversed', reason: 'Errors rose from 0.4 to 14.0 percent.' });
          begin(a, e, 'automatic', former, { origin: 'watch', person: undefined, asksReason: true });
          return;
        }
        step(i + 1);
      };
      write(0);
    };
    step(0);
  };
  const begin = (a: App, e: Env, kind: RunDetails['kind'], rel: Release, more: Partial<RunDetails> = {}) => {
    const id = `run-${runs.length + 1}`;
    const r: RunDetails = { id, app: a.id, env: e.name, envLabel: e.label, kind, origin: 'person', person: 'Robin Example', release: rel, ...(e.live && { former: e.live }), state: 'waiting', step: '', startedAt: at(0), job: `job-${id}`, steps: stepsOf(a, kind), changes: commits.filter((c) => c.id === rel.commit), checks: [], database: [], warnings: [], ...more };
    runs.push(r);
    if (kind !== 'trial') e.run = small(r);
    const j = job({ id: r.job!, kind: 'releases.run', title: `${a.name}: ${rel.subject ?? ''}`, feature: 'DEP-04', object: { kind: 'app', id: a.id, name: a.name }, state: 'running' });
    if (runs.some((x) => x !== r && x.app === a.id && x.state === 'running')) changed(a, 'deployment.waiting');
    else play(r);
    return { run: r.id, job: j.id };
  };
  const free = (a: App, e: Env) => {
    const r = runs.find((x) => x.app === a.id && x.env === e.name && (x.state === 'running' || x.state === 'waiting') && x.kind !== 'trial');
    if (r) throw fault('DEP-04-E1', `${r.person ?? 'NOVA'} is releasing this application right now.`, { data: { person: r.person ?? 'NOVA', run: r.id }, next: 'Wait until it is done, or watch it.' });
  };
  const releaseOf = (a: App, v: Version): Release => {
    if (v.kind === 'release') { const r = store.get(v.value); if (!r) throw none(); return r; }
    const list = a.id === 'shop' ? commits : [commit('Explain the new prices', 50)];
    const c = v.kind === 'commit' ? commits.concat(list).find((x) => x.id.startsWith(v.value)) : v.kind === 'tag' ? olds[0] : v.kind === 'branch' && v.value === 'main' ? list[0] : undefined;
    if (v.kind === 'image') return keep(release(a.id, { ...commits[0]!, id: hex(v.value) }, a.plan, { commit: undefined, subject: undefined, image: v.value }));
    if (!c) throw fault('NOT-FOUND', `There is no commit or branch “${v.value}”.`, { status: 404 });
    return store.get(`r-${a.id}-${c.id.slice(0, 7)}`) ?? release(a.id, c, a.plan, { state: 'building', worked: false, createdAt: at(0), ...(v.kind === 'tag' && { ref: v.value }) });
  };
  const newerThan = (e: Env, r: Release) => {
    const to = commits.findIndex((c) => c.id === r.commit);
    const from = e.live ? commits.findIndex((c) => c.id === e.live!.commit) : -1;
    if (to < 0) return { list: [], back: false };
    if (from < 0) return { list: e.live ? [] : commits.slice(to, to + 3), back: false };
    return to <= from ? { list: commits.slice(to, from), back: false } : { list: commits.slice(from, to), back: true };
  };
  const danger = { name: '20261230_remove_old_price', file: 'prisma/migrations/20261230_remove_old_price/migration.sql', dangers: ['drop-column'], what: 'orders.old_price' };
  const pointsOf = (a: App, e: Env): Point[] => {
    const p = (id: string, ok: boolean, required = false): Point => ({ id, state: ok ? 'ok' : required ? 'open' : 'warning', required });
    return [p('health', a.checks.length > 0, e.strict), p('address', e.addresses.length > 0), ...(a.style === 'static' ? [] : [{ ...p('variables', a.id !== 'tools', true), data: { names: a.id === 'tools' ? ['DATABASE_URL'] : [] } }]), ...(a.database ? [p('database', true)] : []), p('backup', a.id === 'shop'), p('alert', a.id !== 'handbook'), p('tested', a.envs.length > 1), p('memory', true), p('disk', true), p('trusted', true, true)];
  };
  const room = { memoryMB: 1900, needMB: 700, diskMB: 41_000, needDiskMB: 900, tight: false };

  // ---- applications -----------------------------------------------------------------------
  api.stream('apps.watch', (_, s) => { watchers.add(s); s.send({ apps: structuredClone(apps) }); return () => watchers.delete(s); });
  handle('apps.list', () => ({ apps }));
  handle('apps.get', (i: { app: string }) => find(i.app));
  handle('apps.look', (i: { project: string }): Looked => {
    const health = { why: 'vite', weight: 80, health: '/' };
    const theme = i.project === 'theme111';
    return {
      look: { repository: true, branch: 'main', commit: commits[0]!.id, unsent: !theme, deployed: theme ? ['pm2'] : [], apps: [
        { dir: '', choices: theme ? [{ ...health, plan: plans.pages, name: 'Vite' }, { plan: plans.node, name: 'Node.js', why: 'node', weight: 74, health: '/' }]
          : [{ plan: plans.node, name: 'Next.js', why: 'next', weight: 90, health: '/', test: { id: 'test', title: '', command: 'npm test' } }, { ...health, weight: 40, plan: plans.pages, name: 'Vite' }, { plan: plans.box, name: 'Dockerfile', why: 'build-file', weight: 30, health: '/', port: 8080 }] },
        ...(theme ? [] : [{ dir: 'admin', choices: [{ ...health, plan: plans.pages, name: 'Vite' }] }]),
      ] },
      engine: true, room, variables: [{ name: 'DATABASE_URL', needed: true, asked: true, envs: { test: 'missing', production: 'secret' } }, { name: 'PORT', needed: false, asked: false, envs: {} }], names: apps.filter((a) => a.project === i.project).map((a) => a.name),
    };
  });
  handle('apps.create', (i: Pick<App, 'project' | 'name' | 'plan' | 'checks' | 'health' | 'database' | 'test'> & { env: Pick<Env, 'name' | 'label' | 'colour'> }) => {
    if (apps.some((a) => a.project === i.project && a.name === i.name)) throw fault('DEP-NAME-TAKEN', `This project already has an application called “${i.name}”.`, { next: 'Choose another name.' });
    const names: Record<string, string> = { website1: 'website', shopapi1: 'shop-api', theme111: 'theme' };
    const a = app(`app${apps.length + 1}`, i.name, i.project, names[i.project] ?? i.project, i.plan, [env(i.env.name, i.env)], { checks: i.checks, health: i.health, database: i.database, test: i.test, createdAt: at(0) });
    apps = [...apps, a];
    changed(a, 'app.created');
    return a;
  });
  handle('apps.try', (i: { app: string }) => { const a = find(i.app); return begin(a, a.envs[0]!, 'trial', releaseOf(a, { kind: 'commit', value: commits[0]!.id })); });
  handle('apps.ready', (i: { app: string; env: string }) => { const a = find(i.app); return { points: pointsOf(a, envOf(a, i.env)) }; });
  handle('apps.edit', ({ app: id, checksPaused, test, group, ...more }: { app: string; checksPaused?: { on: boolean; reason: string }; test?: App['test'] | null; group?: string }) => {
    const a = find(id);
    if (checksPaused) { if (checksPaused.on) a.checksPaused = { reason: checksPaused.reason, by: 'Robin Example', at: at(0) }; else delete a.checksPaused; }
    if (test === null) delete a.test; else if (test) a.test = test;
    if (group !== undefined) { if (group) a.group = group; else delete a.group; }
    Object.assign(a, more);
    a.style = a.plan.style;
    changed(a);
    return a;
  });
  handle('apps.database.set', (i: { app: string; name: string; database: App['database'] | null }, c) => { const a = find(i.app); named(a, i.name); c.confirm('Critical', a.name); if (i.database) a.database = i.database; else delete a.database; changed(a); return a; });
  handle('apps.triggers.set', (i: { app: string; env: string; trigger: NonNullable<Env['trigger']> }, c) => {
    c.fresh();
    const a = find(i.app);
    envOf(a, i.env).trigger = { ...i.trigger, refused: 0 };
    changed(a);
    return { app: a, ...(i.trigger.how === 'message' && { address: `https://web-1.example/hook/${a.id}-${i.env}`, secret: 'whsec-example-5d1c9f0a72' }) };
  });
  handle('apps.triggers.pause', (i: { app: string; env: string; paused?: boolean; frozen?: boolean }) => {
    const a = find(i.app);
    const e = envOf(a, i.env);
    if (i.paused !== undefined) {
      if (!e.trigger) throw fault('DEP-NO-TRIGGER', 'There are no automatic releases here.', { next: 'Set them up first.' });
      e.trigger.paused = i.paused;
    }
    if (i.frozen === false) delete e.frozen;
    changed(a);
    return a;
  });
  handle('apps.triggers.test', (i: { app: string }) => { const a = find(i.app); return { host: { kind: 'github', name: 'GitHub', can: !!a.host }, asks: !a.host, reached: at(0) }; });
  handle('apps.host.set', (i: { app: string; user?: string; secret: string }, c) => { c.fresh(); const a = find(i.app); a.host = { kind: 'github', name: 'GitHub', ...(i.user && { user: i.user }) }; changed(a); return a; });
  handle('apps.env.set', ({ app: id, env: name, new: isNew, anyway, ...more }: { app: string; env: string; new?: boolean; anyway?: boolean } & Partial<Env>) => {
    const a = find(id);
    if (more.data === 'shared' && !anyway && (isNew || envOf(a, name).data !== 'shared')) throw fault('DEP-ENV-SHARED', `What is tried in “${more.label ?? name}” would change the data of another environment.`, { next: 'Give it a database of its own, or confirm that this is wanted.' });
    if (isNew) a.envs.push(env(name, more)); else Object.assign(envOf(a, name), more); changed(a, 'environment.changed'); return a; });
  handle('apps.env.compare', (i: { app: string; a: string; b: string }): EnvCompared => {
    const a = find(i.app);
    return { variables: [{ name: 'DATABASE_URL', a: 'secret', b: 'secret' }, { name: 'LOG_LEVEL', a: 'differs', b: 'differs' }, { name: 'MAIL_FROM', a: 'missing', b: 'same' }], plan: [], release: { a: envOf(a, i.a).live, b: envOf(a, i.b).live } };
  });
  handle('apps.env.remove', (i: { app: string; env: string; name: string }, c) => {
    c.confirm('Disrupt', i.name);
    const a = find(i.app);
    const e = envOf(a, i.env);
    removed.set(`${a.id} ${e.name}`, e);
    a.envs = a.envs.filter((x) => x !== e);
    a.removed = [...(a.removed ?? []), { name: e.name, label: e.label, until: at(7 * 24 * HOUR) }];
    changed(a, 'environment.removed');
  });
  handle('apps.env.back', (i: { app: string; env: string }) => { const a = find(i.app); const e = removed.get(`${a.id} ${i.env}`); if (!e) throw none(); a.envs.push(e); a.removed = a.removed?.filter((x) => x.name !== i.env); changed(a, 'environment.changed'); });
  handle('apps.maintenance', (i: { app: string; name: string; env: string; on: boolean; text?: string; until?: string }, c) => {
    const a = find(i.app);
    named(a, i.name);
    c.confirm('Disrupt', a.name);
    const e = envOf(a, i.env);
    if (i.on && !e.addresses.length) throw fault('DEP-20-E1', 'No address leads to this environment, so nobody would see the page.', { next: 'Connect an address first.' });
    if (i.on) e.maintenance = { since: e.maintenance?.since ?? at(0), text: i.text ?? '', until: i.until, over: false }; else delete e.maintenance;
    changed(a);
    return a;
  });
  handle('apps.stop', (i: { app: string; name: string; env: string }, c) => { const a = find(i.app); named(a, i.name); c.confirm('Disrupt', a.name); const e = envOf(a, i.env); e.stopped = true; delete e.now; a.state = a.envs.every((x) => x.stopped || !x.live) ? 'stopped' : a.state; changed(a); return job({ id: `stop-${Date.now()}`, title: `Stop ${a.name}`, state: 'succeeded' }); });
  handle('apps.start', (i: { app: string; name: string; env: string }) => { const a = find(i.app); const e = envOf(a, i.env); e.stopped = false; e.now = { phase: 'ready', code: 0, restarts: 0, since: at(0) }; a.state = 'live'; changed(a); return job({ id: `start-${Date.now()}`, title: `Start ${a.name}`, state: 'succeeded' }); });
  const usage = (a: App) => { const l = [...store.values()].filter((r) => r.app === a.id && r.state !== 'removed'); return { releases: Object.fromEntries(l.map((r) => [r.id, r.size])), total: l.reduce((n, r) => n + r.size, 0), store: 310_000_000, kept: { production: a.plan.kept.length ? 1_200_000_000 : 0 }, free: 41e9 }; };
  handle('apps.end.plan', (i: { app: string }): EndPlan => {
    const a = find(i.app);
    return { addresses: a.envs.flatMap((e) => e.addresses.map(({ id, name }) => ({ id, name }))), callers: a.id === 'shop' ? [{ id: 'ledger', name: 'Ledger' }] : [], databases: a.database ? [{ id: 'db1', name: 'shop' }] : [], secrets: a.id === 'shop' ? [{ id: 's1', name: 'PAYMENT_KEY' }] : [], kept: usage(a), triggers: a.envs.flatMap((e) => (e.trigger ? [{ env: e.name, where: 'GitHub' }] : [])), releases: Object.keys(usage(a).releases).length };
  });
  handle('apps.delete', (i: { app: string; name: string; anyway?: boolean }, c) => {
    const a = find(i.app);
    named(a, i.name);
    if (a.id === 'shop' && !i.anyway) throw fault('DEP-23-E1', 'Another application still uses this one.', { data: { apps: ['Ledger'] } });
    c.confirm('Destroy', a.name);
    c.fresh();
    apps = apps.filter((x) => x !== a);
    tell();
    emit('app.deleted', { kind: 'app', id: a.id, name: a.name });
    return job({ id: `del-${Date.now()}`, title: `Delete ${a.name}`, state: 'succeeded', result: { removed: [], stayed: [] } });
  });
  handle('apps.forget', (i: { app: string }) => { const a = find(i.app); if (a.envs.some((e) => e.live)) throw fault('DEP-RELEASED', 'This application was already released.', { next: 'Delete it instead.' }); runs.filter((r) => r.app === a.id).forEach((r) => clearTimeout(timers.get(r.id))); apps = apps.filter((x) => x !== a); tell(); });

  // ---- releases ------------------------------------------------------------------------------
  handle('releases.versions', (i: { app: string }) => {
    const a = find(i.app);
    return { refs: [{ name: 'main', commit: commits[0]!.id }, { name: 'v2.3.0', tag: true, commit: olds[0]!.id }], commits: a.id === 'handbook' ? [commit('Explain the new prices', 50)] : commits, releases: [...store.values()].filter((r) => r.app === a.id && r.worked).sort((x, y) => y.createdAt.localeCompare(x.createdAt)) };
  });
  const previewOf = (a: App, e: Env, v: Version): Preview => {
    const r = releaseOf(a, v);
    const { list, back } = newerThan(e, r);
    const production = e.values === 'production';
    // The database danger belongs to everything newer than the prices.
    const risky = !!a.database && production && !back && list.some((c) => c.id === news[3]![0].id);
    const busy = runs.find((x) => x.app === a.id && x.env === e.name && (x.state === 'running' || x.state === 'waiting') && x.kind !== 'trial');
    return {
      commit: r.commit ?? '', commits: { commit: r.commit ?? '', commits: list, total: list.length, files: [], ...(back && { back }) }, plan: [], variables: { missing: production && risky ? [{ name: 'DELIVERY_URL', in: ['test'] }] : [], changed: production && a.id === 'shop' ? ['LOG_LEVEL'] : [], shared: [] },
      database: { tool: a.database ? 'prisma' : '', new: risky ? [danger] : [], gone: [] }, points: pointsOf(a, e), warnings: [...(risky ? ['dangerous'] : []), ...(back ? ['older'] : []), ...(e.data === 'shared' ? ['shared'] : [])], ...(store.has(r.id) && r.worked && { built: r.id }), room, ...(busy && { running: small(busy) }), ...(e.frozen && { frozen: e.frozen }),
    };
  };
  handle('releases.preview', (i: { app: string; env: string; version: Version }) => { const a = find(i.app); return previewOf(a, envOf(a, i.env), i.version); });
  const read = (a: App, e: Env, v: Version, anyway: string[] = []) => {
    const p = previewOf(a, e, v);
    if (p.variables.missing.length && !anyway.includes('variables')) throw fault('DEP-12-E1', '“DELIVERY_URL” has a value in Test but not in Production.', { data: { names: ['DELIVERY_URL'], from: 'test', to: 'production' }, next: 'Add the value first.' });
    if (p.warnings.includes('dangerous') && !anyway.includes('dangerous')) throw fault('DEP-DANGEROUS-STEP', `“${danger.name}” changes the database in a way that the live version may not understand.`, { data: { steps: [danger] }, next: 'Release in two steps: first stop using what is removed, then remove it. Or confirm that this is wanted.' });
    const strange = anyway.filter((w) => !['variables', 'memory', 'dangerous', 'disk', 'copy'].includes(w));
    if (strange.length) throw fault('INVALID', `The mock server does not know the warning ${strange.join(', ')}.`, { status: 422 });
  };
  handle('releases.start', (i: { app: string; name: string; env: string; version: Version; anyway?: string[]; reason?: string }, c) => {
    const a = find(i.app);
    const e = envOf(a, i.env);
    named(a, i.name);
    free(a, e);
    read(a, e, i.version, i.anyway);
    c.confirm('Critical', a.name);
    return begin(a, e, 'release', keep(releaseOf(a, i.version)), { ...(i.reason && { reason: i.reason }) });
  });
  handle('releases.promote', (i: { app: string; name: string; from: string; to: string; anyway?: string[] }, c) => {
    const a = find(i.app);
    const e = envOf(a, i.to);
    const r = envOf(a, i.from).live;
    if (!r) throw none();
    named(a, i.name);
    free(a, e);
    read(a, e, { kind: 'release', value: r.id }, i.anyway);
    c.confirm('Critical', a.name);
    return begin(a, e, 'promote', r);
  });
  const formers = (a: App, e: Env) => [...store.values()].filter((r) => r.app === a.id && r.worked && r.state !== 'removed' && r.id !== e.live?.id).sort((x, y) => y.createdAt.localeCompare(x.createdAt));
  handle('releases.back.plan', (i: { app: string; env: string; release?: string }): BackPlan => {
    const a = find(i.app);
    const e = envOf(a, i.env);
    const back = formers(a, e);
    const was = runs.findLast((r) => r.env === e.name && r.app === a.id && r.state !== 'failed' && r.former)?.former;
    const usual = back.find((r) => r.id === (typeof was === 'object' ? was.id : '')) ?? back.find((r) => r.createdAt < (e.live?.createdAt ?? '')) ?? back[0];
    const r = i.release ? back.find((x) => x.id === i.release) : usual;
    const { list, back: older } = r ? newerThan(e, r) : { list: [], back: false };
    return { release: r, back, lost: older ? list : [], database: [], settings: a.id === 'shop' && r ? [{ name: 'LOG_LEVEL', change: 'value' }, { name: 'DELIVERY_URL', change: 'added' }] : [], ...(!r && usual && { nearest: usual }) };
  });
  handle('releases.back', (i: { app: string; name: string; env: string; release?: string }, c) => {
    const a = find(i.app);
    const e = envOf(a, i.env);
    named(a, i.name);
    free(a, e);
    c.confirm('Disrupt', a.name);
    const r = i.release ? store.get(i.release) : formers(a, e)[0];
    if (!r || r.state === 'removed') throw fault('DEP-10-E1', 'This release was cleaned up.', { data: {} });
    const seen = runs.find((x) => x.app === a.id && x.state === 'watching');
    if (seen) over(seen, { state: 'reversed' });
    return begin(a, e, 'back', r, { asksReason: true });
  });
  handle('releases.reason', (i: { run: string; reason: string }) => {
    const r = runOf(i.run);
    Object.assign(r, { reason: i.reason, asksReason: false });
    const a = find(r.app);
    a.envs.forEach((e) => { if (e.last?.id === r.id) e.last = small(r); if (e.run?.id === r.id) e.run = small(r); });
    changed(a);
  });
  handle('releases.list', (i: { app: string; env?: string; person?: string; result?: string; from?: string; to?: string; search?: string; after?: string; limit?: number }) => {
    const words = i.search?.toLowerCase() ?? '';
    const l = runs.filter((r) => r.app === i.app && (!i.env || r.env === i.env) && (!i.person || r.person === i.person) && (!i.result || r.state === i.result) && (!i.from || r.startedAt >= i.from) && (!i.to || r.startedAt <= i.to) && `${r.release.subject} ${r.release.commit} ${r.release.ref ?? ''}`.toLowerCase().includes(words)).sort((a, b) => b.startedAt.localeCompare(a.startedAt));
    const n = i.limit && i.limit <= 200 ? i.limit : 50;
    if (i.after) l.splice(0, l.findIndex((r) => r.id === i.after) + 1);
    return { runs: l.slice(0, n).map(small), more: l.length > n };
  });
  handle('releases.get', (i: { run: string }) => runOf(i.run));
  handle('releases.compare', (i: { a: string; b: string }): Compared => {
    const of = (id: string) => { const r = store.get(id); if (!r) throw none(); return commits.findIndex((c) => c.id === r.commit); };
    const [x, y] = [of(i.a), of(i.b)];
    const l = commits.slice(Math.min(x, y), Math.max(x, y));
    return { commits: { commit: '', commits: l, total: l.length, files: [], ...(y > x && { back: true }) }, variables: [{ name: 'LOG_LEVEL', change: 'value' }, { name: 'DELIVERY_URL', change: 'added' }], packages: [{ name: 'zod', from: '3.23.8', to: '4.0.1' }, { name: 'left-pad', from: '1.3.0' }], runtimes: [], files: ['src/orders/list.ts', 'src/orders/date.ts', 'package.json'] };
  });
  handle('releases.stop', (i: { run: string }) => {
    const r = runOf(i.run);
    if (r.switchedAt) throw fault('DEP-SWITCHED', 'Visitors already use this version.', { next: 'Go back instead.' });
    r.steps.forEach((s) => { if (s.state === 'running' || s.state === 'waiting') { s.state = 'skipped'; say(r.id, { step: s }); } });
    over(r, { state: 'stopped' });
  });
  handle('releases.star', (i: { release: string; star: boolean }) => { const r = store.get(i.release); if (!r) throw none(); r.star = i.star; return r; });
  handle('releases.clean.plan', (i: { app: string }): CleanPlan => {
    const a = find(i.app);
    const used = new Set(a.envs.flatMap((e) => [e.live?.id, e.standby?.id]));
    return { usage: usage(a), removable: [...store.values()].filter((r) => r.app === a.id && !used.has(r.id) && !r.star && r.state !== 'removed').map((r) => ({ release: r, frees: r.size })), room };
  });
  handle('releases.clean', (i: { app: string; releases: string[] }) => {
    const a = find(i.app);
    if (i.releases.some((id) => store.get(id)?.star || a.envs.some((e) => e.live?.id === id || e.standby?.id === id))) throw fault('DEP-GUARDED', 'One of these releases is live, needed for going back, or has a star.', { next: 'Look at the list again.' });
    i.releases.forEach((id) => { const r = store.get(id); if (r) r.state = 'removed'; }); emit('app.changed', { kind: 'app', id: i.app }); return job({ id: `clean-${Date.now()}`, title: 'Clean up', state: 'succeeded' }); });
  handle('releases.look', (i: { app: string; env: string }): Curves => {
    const a = find(i.app);
    if (!envOf(a, i.env).addresses.length) return { points: [], marks: [] };
    const step = 10 * MIN;
    const t0 = Math.floor(Date.now() / step) * step - 36 * HOUR;
    const mine = runs.filter((r) => r.app === a.id && r.env === i.env && r.switchedAt && Date.parse(r.switchedAt) > t0);
    const marks = mine.map((r): Mark => ({ at: r.switchedAt!, kind: r.kind === 'back' || r.kind === 'automatic' ? 'back' : 'release', title: r.release.subject ?? '', run: r.id }));
    const watched = runs.find((r) => r.app === a.id && r.env === i.env && r.state === 'watching');
    const worse = watched && fateOf(watched) === 'worse' ? Date.parse(watched.switchedAt!) : Infinity;
    const points = Array.from({ length: 36 * 6 + 1 }, (_, k) => { const x = t0 + k * step; const requests = Math.round(220 + 160 * Math.sin(k / 23) + (k % 5) * 9); return { at: new Date(x).toISOString(), requests, errors: 0.4, ms: 64 + (k % 7) * 4, memoryMB: 180 }; });
    const since = watched ? [{ at: at(0), requests: 210, errors: Number.isFinite(worse) ? 14 : 0.5, ms: Number.isFinite(worse) ? 240 : 61, memoryMB: 190 }] : [];
    return { points: [...points, ...since], marks: [...marks, ...(a.id === 'shop' && i.env === 'production' ? [{ at: at(-12 * HOUR), kind: 'alert' as const, title: 'The server is slow', alert: 'al1' }] : [])] };
  });
  api.stream('releases.log', (i: { run: string; step?: string; after?: number; only?: string }, s) => {
    strange('releases.log', i);
    const r = runs.find((x) => x.id === i.run);
    if (!r) return s.end({ code: 'NOT-FOUND', message: 'This does not exist, or you do not have access to it.', status: 404 } satisfies Fault);
    const me: Reader = { s, step: i.step, only: i.only ?? 'all' };
    r.steps.forEach((x) => s.send({ step: { ...x } }));
    if (me.only !== 'steps') {
      const l = (lines.get(r.id) ?? []).filter((y) => (!i.step || y.step === i.step) && (me.only !== 'errors' || y.bad) && y.n > (i.after ?? 0));
      for (let k = 0; k < l.length; k += 1000) s.send({ lines: l.slice(k, k + 1000) });
    }
    const all = readers.get(r.id) ?? new Set();
    readers.set(r.id, all.add(me));
    return () => all.delete(me);
  });
  api.stream('releases.output', (_, s) => {
    let seq = 1;
    const entry = (text: string) => ({ id: `o${seq}`, at: at(0), text, level: 'info' });
    s.send({ seq, live: true, entries: ['Server listens on 127.0.0.1:41873', 'GET /health 200 3 ms', 'GET /products 200 21 ms'].map((x, k) => ({ ...entry(x), id: `f${k}` })) });
    const x = setInterval(() => { seq++; s.send({ seq, live: true, entries: [entry(`GET /products/${seq} 200 ${8 + (seq % 30)} ms`)] }); }, 2000);
    return () => clearInterval(x);
  });
  // Tests play the beginning of a run that comes from elsewhere.
  Object.assign(api.server, { releases: { push: (id: string, name: string) => { const a = find(id); const e = envOf(a, name); return begin(a, e, 'release', keep(releaseOf(a, { kind: 'branch', value: 'main' })), { origin: 'push', person: undefined }); } } });
});

export default releases();
