import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, invalidate, isCancelled, listApps, notify, openApp, toFault, useStream, useWindow, wish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Button, EnvLabel, FaultNotice, Select, State, streamState, type Act } from '@/ui';
import { DatabaseSteps } from './DatabaseSteps.tsx';
import type { App, Change, Env, Release, Run, RunState, RunStep, Style, Version } from './types.ts';

export const events = ['app.*', 'deployment.*', 'environment.*', 'build.*'];
export const has = (id: string) => listApps().some((a) => a.id === id);

/** All applications the person may see, as they are now. */
export function useApps() {
  const [list, setList] = useState<App[]>();
  const live = useStream<{ apps: App[] }>('apps.watch', {}, (m) => setList(m.apps), { shared: true });
  return streamState(live, list);
}

export const tabs = ['overview', 'history', 'output', 'settings'] as const;
export const parts = ['build', 'checks', 'database', 'triggers', 'environments', 'switch', 'storage', 'end'] as const;
export interface Params {
  [key: string]: unknown;
  app?: string; env?: string; run?: string; tab?: string; part?: string; project?: string; dir?: string; ask?: string; from?: string; anyway?: string;
  search?: string; result?: string; person?: string; days?: number; a?: string; b?: string;
}
const nothing: Params = { app: undefined, env: undefined, run: undefined, tab: undefined, part: undefined, project: undefined, dir: undefined, ask: undefined, from: undefined, anyway: undefined, search: undefined, result: undefined, person: undefined, days: undefined, a: undefined, b: undefined };
export function useParams() {
  const w = useWindow();
  const { setParams } = w;
  /** Goes to another place. Everything that is not named is forgotten. */
  const go = useCallback((to: Params, o?: { replace?: boolean }) => setParams({ ...nothing, ...to }, o), [setParams]);
  return { p: w.params as Params, set: setParams as (p: Params, o?: { replace?: boolean }) => void, go };
}

/** What a change makes old; the list of applications is a stream and needs nothing. */
export const reads = ['apps.*', 'releases.*'];

export interface Sure<In, Out> { go(input: In): Promise<Out | undefined>; busy: boolean; fault: Fault | null; clear(): void }
/**
 * A change whose dialog has already named the object and what stops, so the
 * server's question is answered by it. An identity check is still asked for.
 */
export function useSure<In extends object, Out = unknown>(action: string, object: string, done?: (out: Out, input: In) => void): Sure<In, Out> {
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const latest = useRef(done);
  latest.current = done;
  const go = useCallback(async (input: In) => {
    setBusy(true);
    setFault(null);
    try {
      const out = await wish<Out>(action, input, { confirm: { object } });
      invalidate(reads);
      latest.current?.(out, input);
      return out;
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) setFault(f);
      return undefined;
    } finally {
      setBusy(false);
    }
  }, [action, object]);
  return { go, busy, fault, clear: useCallback(() => setFault(null), []) };
}

/** Says that something was changed, with a way back to the former values of the same fields. */
export function saved<In extends object>(text: string, action: string, back: In) {
  invalidate(reads);
  notify({ tone: 'success', text, undo: async () => { await wish(action, back); invalidate(reads); } });
}

/** Applications that a person deletes here: they vanish before their job ends, and then the overview is the right place. */
export const leaving = new Set<string>();

// ---- Words -----------------------------------------------------------------------

export const EnvMark = ({ env }: { env: Pick<Env, 'label' | 'colour' | 'values'> }) => <EnvLabel label={display(env.label)} colour={env.colour} kind={env.values} />;
export const short = (commit: string) => commit.slice(0, 7);
export const whole = (r: Release | string | undefined): Release | undefined => (typeof r === 'object' ? r : undefined);

/** The shortest name of a release that people recognise: its tag, otherwise its commit or image. */
export function nameOf(r: Release | string | undefined): string {
  const x = whole(r);
  if (!x) return typeof r === 'string' ? short(r) : '';
  if (x.ref && /\d/.test(x.ref)) return display(x.ref);
  if (x.commit) return short(x.commit);
  return x.image ? display(x.image.replace(/@?sha256:([0-9a-f]{12})[0-9a-f]*$/, ' $1').trim()) : short(x.id);
}
/** "3f2a9c1, Show the delivery date". */
export const titleOf = (r: Release | string | undefined): string => { const x = whole(r); return x?.subject ? `${nameOf(x)}, ${display(x.subject)}` : nameOf(r); };
/** The environments that a release serves now. One can be live in several, so its own state does not say it. */
export const servesIn = (app: App, r: Release | string): Env[] => { const id = typeof r === 'string' ? r : r.id; return app.envs.filter((e) => e.live?.id === id); };

/** Why nothing is released automatically: a word of the server, or what a person wrote. */
export const frozenWhy = (t: T, why: string) => (t.has(`freeze.why.${why}`) ? t(`freeze.why.${why}`) : display(why));

export const isOn = (r: Run | undefined): r is Run => !!r && ['waiting', 'running', 'watching'].includes(r.state);
const runTone = { waiting: 'neutral', running: 'busy', watching: 'busy', done: 'success', failed: 'danger', stopped: 'off', reversed: 'warning' } as const satisfies Record<RunState, string>;
export function RunMark({ run }: { run: Pick<Run, 'state' | 'kind'> }) {
  const t = useT('dep');
  return <State tone={runTone[run.state]}>{t(run.kind === 'trial' && run.state === 'done' ? 'run.state.tried' : `run.state.${run.state}`)}</State>;
}
const stepTone = { waiting: 'neutral', running: 'busy', done: 'success', failed: 'danger', skipped: 'off' } as const satisfies Record<RunStep['state'], string>;
export function StepMark({ state }: { state: RunStep['state'] }) {
  const t = useT('dep');
  return <State tone={stepTone[state]}>{t(`step.state.${state}`)}</State>;
}
/** The name of a step: the person's own words, or those of NOVA for its own steps. */
export const stepTitle = (t: T, s: Pick<RunStep, 'title' | 'kind'>) => (s.title ? display(s.title) : t(`step.kind.${s.kind}`));

/** What an environment does now, the most important thing first. */
export function EnvState({ env: e }: { env: Env }) {
  const t = useT('dep');
  if (e.maintenance) return <State tone={e.maintenance.over ? 'warning' : 'info'}>{t(e.maintenance.over ? 'env.state.over' : 'env.state.maintenance')}</State>;
  if (e.run && ['waiting', 'running'].includes(e.run.state)) return <State tone={e.run.state === 'waiting' ? 'neutral' : 'busy'}>{t(e.run.kind === 'back' || e.run.kind === 'automatic' ? 'env.state.back' : e.run.state === 'waiting' ? 'env.state.waiting' : 'env.state.releasing')}</State>;
  if (e.stopped) return <State tone="off">{t('env.state.stopped')}</State>;
  if (!e.live) return <State tone="off">{t('env.state.empty')}</State>;
  if (e.now && !['ready', 'starting', ''].includes(e.now.phase)) return <State tone="danger">{t('env.state.down')}</State>;
  if (e.run?.state === 'watching') return <State tone="busy">{t('env.state.watching')}</State>;
  if (e.frozen) return <State tone="warning">{t('env.state.frozen')}</State>;
  return <State tone="success">{t('env.state.live')}</State>;
}

export const styleName = (t: T, s: Style) => t(`style.${s}`);
export const langName = (lang: string) => ({ node: 'Node.js', python: 'Python', npm: 'npm', pip: 'pip', go: 'Go', php: 'PHP', ruby: 'Ruby', java: 'Java', bun: 'Bun', deno: 'Deno' })[lang] ?? lang;

export function EnvPicker({ app, value, onChange }: { app: App; value: string; onChange: (v: string) => void }) {
  const t = useT('dep');
  return <Select small label={t('env.title')} value={value} onChange={onChange} options={app.envs.map((e) => ({ value: e.name, label: display(e.label) }))} />;
}
/** The environment that is offered first: the asked one, then one for trying, never production by accident. */
export const firstEnv = (app: App, asked?: string): Env | undefined => app.envs.find((e) => e.name === asked) ?? app.envs.find((e) => e.values !== 'production') ?? app.envs[0];

export const versionOf = (r: Release): Version => ({ kind: 'release', value: r.id });
export const openVariables = (app: Pick<App, 'project'>) => openApp('projects', { project: app.project, tab: 'settings', part: undefined });
export const openDomains = (app: App, env: Env) => openApp('domains', { connect: true, address: undefined, tab: undefined, part: undefined, project: app.project, app: app.id, env: env.name });

/** Ticks while something runs, so that a duration grows. */
export function useNow(on: boolean, ms = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) return;
    setNow(Date.now());
    const x = setInterval(() => setNow(Date.now()), ms);
    return () => clearInterval(x);
  }, [on, ms]);
  return now;
}
export function Took({ from, to }: { from: string; to?: string }) {
  const now = useNow(!to);
  return <span className="tabular-nums">{format.duration(Math.max(to ? 0 : 1000, (to ? Date.parse(to) : Math.floor(now / 1000) * 1000) - Date.parse(from)))}</span>;
}

// ---- Faults ----------------------------------------------------------------------

/** What the server refuses until a person says "anyway", and the word for that (docs/api-releases.md). */
export const refusals: Record<string, string> = { 'DEP-12-E1': 'variables', 'DEP-07-E1': 'memory', 'DEP-DANGEROUS-STEP': 'dangerous', 'DEP-22-E1': 'disk', 'DEP-NO-COPY': 'copy' };
const changesIn = (v: unknown): Change[] => (Array.isArray(v) ? v.filter((x): x is Change => typeof x === 'object' && x !== null && Array.isArray((x as Change).dangers)) : []);

const texts = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string | number => typeof x === 'string' || typeof x === 'number').map((x) => display(String(x))) : []);

/** A fault of this module with the step that helps, where the server's sentence alone does not lead further. */
export function ReleaseFault({ fault: f, app, env, act, children }: { fault: Fault; app?: App; env?: string; act?: Act; children?: ReactNode }) {
  const t = useT('dep');
  const { p, go } = useParams();
  const d = f.data ?? {};
  const word = (k: string) => (typeof d[k] === 'string' || typeof d[k] === 'number' ? display(String(d[k])) : '');
  const settings = (part: string): Act | undefined => (app && can('apps.manage') ? { label: t(`fault.to.${part}`), run: () => go({ app: app.id, tab: 'settings', part, env }) } : undefined);
  const run = typeof d['run'] === 'string' && d['run'] !== p.run ? d['run'] : '';
  const steps = changesIn(d['steps']);
  const release = (label: string, anyway?: string): Act | undefined => (app && can('apps.deploy') ? { label: t(label), run: () => go({ app: app.id, env, ask: 'release', anyway }) } : undefined);
  const project = app?.project ?? (typeof d['project'] === 'string' ? d['project'] : '');
  const backups: Act | undefined = has('backups') && project ? { label: t('ready.backup'), run: () => openApp('backups', { start: true, project, tab: undefined, plan: undefined, copy: undefined }) } : undefined;
  let second: Act | undefined;
  let more = '';
  let help = act;
  switch (f.code) {
    case 'DEP-01-E1': more = texts(d['real']).length ? t('fault.realPort', { ports: format.list(texts(d['real'])) }) : t('fault.noPort'); help ??= settings('build'); break;
    case 'DEP-01-E2': case 'DEP-04-E1': if (run) help ??= { label: t(f.code === 'DEP-04-E1' ? 'fault.watch' : 'fault.log'), run: () => go({ run }) }; break;
    case 'DEP-04-E2': if (!can('apps.manage')) more = t('fault.frozenAsk'); break;
    case 'DEP-05-E1': more = t('fault.memory'); help ??= settings('build'); break;
    case 'DEP-05-E2': if (word('step')) more = t('fault.stoodStill', { step: word('step') }); help ??= settings('build'); break;
    case 'DEP-08-E1': more = t('fault.redirect', { to: word('to') }); help ??= settings('checks'); break;
    case 'DEP-08-E2': case 'DEP-12-E1': if (texts(d['names']).length) more = t('fault.names', { names: format.list(texts(d['names'])) }); if (app && has('projects')) help ??= { label: t('variables.open'), run: () => openVariables(app) }; break;
    case 'DEP-11-E1': more = word('copy') ? t('fault.copy') : t('fault.noCopy'); if (word('copy') && has('backups')) help ??= { label: t('fault.openCopy'), run: () => openApp('backups', { tab: 'copies', copy: String(d['copy']) }) }; break;
    case 'DEP-11-E2': if (word('program')) more = t('fault.lock', { program: word('program'), pid: word('pid') }); break;
    case 'DEP-18-E1': if (texts(d['folders']).length) more = t('fault.folders', { folders: format.list(texts(d['folders'])) }); help ??= settings('build'); break;
    case 'DEP-22-E1': help ??= settings('storage'); second = p.run ? release('fault.anyway', 'disk') : undefined; break;
    case 'DEP-NOT-TRUSTED': if (project && has('projects')) help ??= { label: t('ready.project'), run: () => openApp('projects', { project, tab: undefined }) }; break;
    case 'DEP-NO-COMMIT': if (project && has('git')) help ??= { label: t('prepare.openGit'), run: () => openApp('git', { project }) }; break;
    case 'DEP-NO-CHECK': help ??= settings('checks'); break;
    case 'DEP-DANGEROUS-STEP': if (p.run) help ??= release('fault.anyway', 'dangerous'); break;
    case 'DEP-NO-COPY': help ??= backups; second = p.run ? release('fault.anyway', 'copy') : undefined; break;
    case 'DEP-BUILD-FAILED': case 'DEP-PROGRAM-ENDED': case 'DEP-UNHEALTHY':
      if (run) help ??= { label: t('fault.log'), run: () => go({ run }) };
      else if (app && !p.run) help ??= { label: t('output.open'), run: () => go({ app: app.id, env, tab: 'output' }) };
      break;
    case 'DEP-INTERRUPTED': help ??= release('run.again'); break;
    case 'DEP-NOTHING-BEFORE': help ??= release('fault.repaired'); break;
    case 'DEP-HOST-ACCESS': case 'DEP-HOST-CHANGED': help ??= settings('triggers'); break;
    case 'DEP-SECRET-IN-IMAGE': if (texts(d['names']).length) more = t('fault.names', { names: format.list(texts(d['names'])) }); help ??= settings('build'); break;
    case 'DEP-SECRET-FILES': if (texts(d['names']).length) more = t('fault.names', { names: format.list(texts(d['names'])) }); if (app && has('projects')) help ??= { label: t('variables.open'), run: () => openVariables(app) }; break;
    case 'DEP-09-E1': if (word('copy') && has('backups')) help ??= { label: t('fault.openCopy'), run: () => openApp('backups', { tab: 'copies', copy: String(d['copy']) }) }; break;
    case 'DEP-10-E2': if (texts(d['names']).length) more = t('fault.names', { names: format.list(texts(d['names'])) }); break;
    case 'DEP-23-E1': if (texts(d['apps']).length) more = format.list(texts(d['apps'])); break;
  }
  return (
    <div className="flex flex-col gap-2">
      <FaultNotice fault={f} />
      {more && <p>{more}</p>}
      {steps.length > 0 && <DatabaseSteps list={steps} label={t('database.steps')} />}
      {children}
      {(help || second) && <div className="flex flex-wrap gap-2">{help && <ActButton act={help} />}{second && <ActButton act={second} />}</div>}
    </div>
  );
}
const ActButton = ({ act }: { act: Act }) => <Button icon={act.icon} onClick={() => void act.run()}>{act.label}</Button>;

/** Pages of settings and dialogs show this to people who may only look. */
export const useMay = () => ({ manage: can('apps.manage'), deploy: can('apps.deploy'), remove: can('apps.delete') });
