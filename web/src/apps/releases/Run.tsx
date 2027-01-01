import { ArrowLeft, Rocket, Square, Undo2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, invalidate, useAction, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Empty, IconButton, KeyValue, Notice, Page, PlainTable, Section, State, Tabs, Time, Toolbar, View } from '@/ui';
import { AskReason } from './Back.tsx';
import { canGoBack } from './Home.tsx';
import { DatabaseSteps } from './DatabaseSteps.tsx';
import { CommitList } from './Release.tsx';
import { RunLog } from './RunLog.tsx';
import type { App, Checked, Curves, Env, Run, RunDetails, Signs } from './types.ts';
import { EnvMark, events, has, isOn, langName, nameOf, reads, ReleaseFault, RunMark, titleOf, Took, useNow, useParams } from './work.tsx';

const pages = ['steps', 'changes', 'checks', 'about'] as const;

export function RunPage({ id, apps }: { id: string; apps: App[] }) {
  const { go } = useParams();
  const { setTitle } = useWindow();
  const state = useWish<RunDetails>('releases.get', { run: id }, { on: events });
  // The list of applications arrives by itself; when the run changes there, its details are asked again.
  const seen = apps.flatMap((a) => a.envs).flatMap((e) => [e.run, e.last]).find((r) => r?.id === id);
  const mark = seen ? `${seen.state} ${seen.step} ${seen.switchedAt ?? ''}` : '';
  useEffect(() => { if (mark) invalidate('releases.get', { run: id }); }, [mark, id]);
  const title = state.data ? nameOf(state.data.release) : '';
  useEffect(() => { setTitle(title); return () => setTitle(''); }, [title, setTitle]);
  return <View state={state} skeleton="text">{(r) => <Inside r={r} app={apps.find((a) => a.id === r.app)} leave={(x) => go(x)} />}</View>;
}

function Inside({ r, app, leave }: { r: RunDetails; app?: App; leave: (p: { app: string; env?: string }) => void }) {
  const t = useT('dep');
  const { p, set, go } = useParams();
  const page = pages.find((x) => x === p.part) ?? 'steps';
  const env = app?.envs.find((e) => e.name === r.env);
  const on: boolean = isOn(r);
  const deploy = can('apps.deploy');
  const [full, setFull] = useState(false);
  const stop = useAction<{ run: string }>('releases.stop', { invalidate: reads, done: () => t('run.stopping') });
  const live = env?.live?.id === r.release.id;
  return (
    <Page toolbar={
      <Toolbar label={t('run.title')}>
        <IconButton icon={ArrowLeft} label={t('run.back')} onClick={() => leave({ app: r.app, env: r.env })} />
        <h1 className="min-w-0 truncate font-semibold">{t(`run.kind.${r.kind}`, { release: nameOf(r.release) })}</h1>
        {env ? <EnvMark env={env} /> : r.envLabel && <span className="text-soft">{display(r.envLabel)}</span>}
        <RunMark run={r} />
        <span className="text-small text-soft"><Took from={r.startedAt} to={r.endedAt ?? (on ? undefined : r.startedAt)} /></span>
        <Toolbar.Space />
        {deploy && (r.state === 'waiting' || r.state === 'running') && !r.switchedAt && <Button icon={Square} busy={stop.busy} onClick={() => stop.run({ run: r.id })}>{t('run.stop')}</Button>}
        {deploy && env && live && canGoBack(env) && r.kind !== 'trial' && <Button icon={Undo2} onClick={() => go({ app: r.app, env: r.env, ask: 'back' })}>{t('back.open')}</Button>}
        {deploy && env && !on && !live && r.kind !== 'trial' && <Button icon={Rocket} onClick={() => go({ app: r.app, env: r.env, ask: 'release' })}>{t('run.again')}</Button>}
      </Toolbar>
    }>
      <div className="flex h-full min-h-0 flex-col">
        {!full && <div className="max-h-[45%] shrink-0 overflow-y-auto border-b border-line empty:hidden"><Told r={r} app={app} env={env} /></div>}
        <div className="min-h-0 flex-1">
          <Tabs label={t('run.parts')} value={page} onChange={(part) => set({ part: part === 'steps' ? undefined : part }, { replace: true })} tabs={pages.map((x) => ({ id: x, label: t(`run.page.${x}`) }))}
            extra={page === 'steps' && <Button small variant="quiet" aria-pressed={full} onClick={() => setFull(!full)}>{t(full ? 'run.less' : 'run.full')}</Button>}>
            {page === 'steps' ? <RunLog run={r} app={app} full={full} />
              : page === 'changes' ? <div className="p-(--pad)">{r.changes.length ? <CommitList list={r.changes} label={t('changes.list')} /> : <Empty title={t('changes.none')} />}{!!r.database?.length && <Section title={t('database.steps')}><DatabaseSteps list={r.database} label={t('database.steps')} /></Section>}</div>
                : page === 'checks' ? <div className="p-(--pad)"><Checks list={r.checks} /></div> : <div className="p-(--pad)"><About r={r} /></div>}
          </Tabs>
        </div>
      </div>
    </Page>
  );
}

/** Everything before the switch is done, so some visitors try the new version now. */
const untilSwitch = (l: RunDetails['steps']) => { const at = l.findIndex((s) => s.kind === 'switch'); return at > 0 && l[at]!.state === 'waiting' && l.slice(0, at).every((s) => s.state === 'done' || s.state === 'skipped'); };

/** What a person has to know or do now, above the steps. */
function Told({ r, app, env }: { r: RunDetails; app?: App; env?: Env }) {
  const t = useT('dep');
  const trying = env && env.trial > 0 && r.state === 'running' && !r.switchedAt && !!r.former && env.addresses.length > 0 && untilSwitch(r.steps);
  // The explained cause stands right below, and on a phone there is no room for both.
  const error = r.error?.code === 'DEP-BUILD-FAILED' && r.steps.some((s) => s.cause?.key && t.has(`known.${s.cause.key}.title`)) ? undefined : r.error;
  const told = r.error || r.warnings?.some((w) => t.has(`run.warn.${w}`)) || r.asksReason || r.state === 'waiting' || r.state === 'watching' || trying || r.skipped?.length || r.state === 'reversed' || (r.state === 'done' && r.kind !== 'trial' && env && !env.addresses.length);
  if (!told) return null;
  return (
    <div className="flex flex-col gap-3 p-(--pad)">
      {error && <ReleaseFault fault={error} app={app} env={r.env} />}
      {r.error && env?.live && env.live.id !== r.release.id && <p>{t('run.oldRuns', { release: nameOf(env.live) })}</p>}
      {r.state === 'reversed' && !r.error && <Notice tone="warning" title={t('run.reversed')}>{r.reason && display(r.reason)}</Notice>}
      {r.state === 'waiting' && <Notice title={t('run.waiting')}>{t('run.waitingBody')}</Notice>}
      {trying && <Notice title={t('watch.trial', { share: format.percent(env.trial / 100) })}>{t('watch.trialBody')}</Notice>}
      {(r.state === 'watching' || trying) && env && app && <WatchNumbers run={r} app={app} env={env} />}
      {r.dbCopy && r.error && <p>{t('run.copy')}</p>}
      {!!r.skipped?.length && <p>{t('run.skipped', { count: r.skipped.length })}</p>}
      {r.warnings?.filter((w) => t.has(`run.warn.${w}`)).map((w) => <p key={w}><State tone="warning">{t(`run.warn.${w}`)}</State></p>)}
      <AskReason run={r} />
    </div>
  );
}

/** Errors in percent and the time of answers, from the hour before the switch and since then (DEP-09). */
export function rates(d: Curves, switched: number): { before: Signs; since: Signs } {
  const part = (from: number, to: number): Signs => {
    const l = d.points.filter((x) => { const at = Date.parse(x.at); return x.requests > 0 && at >= from && at < to; });
    const requests = l.reduce((n, x) => n + x.requests, 0);
    const mean = (f: (x: Curves['points'][number]) => number) => l.reduce((n, x) => n + f(x) * x.requests, 0) / requests;
    return { requests, errors: mean((x) => x.errors), ms: mean((x) => x.ms) };
  };
  return { before: part(switched - 3_600_000, switched), since: part(switched, Infinity) };
}
const FEW = 50;
export function WatchNumbers({ run, app, env }: { run: Run; app: App; env: Env }) {
  const t = useT('dep');
  const state = useWish<Curves>('releases.look', { app: app.id, env: env.name }, { everyMs: 15_000 });
  const from = Date.parse(run.switchedAt ?? run.startedAt);
  const now = useNow(true, 15_000);
  const left = Math.max(0, (run.watchUntil ? Date.parse(run.watchUntil) : from + env.watch.minutes * 60_000) - now);
  if (!state.data && !run.after) return state.fault ? <p className="text-soft">{state.fault.message}</p> : null;
  // What the run itself has measured is exact; the curves have steps of half an hour.
  const drawn = rates(state.data ?? { points: [], marks: [] }, from);
  const before = run.before ?? drawn.before;
  const since = run.after ?? drawn.since;
  return (
    <div>
      <p className="mb-1">{run.state === 'watching' && t(env.watch.then === 'back' ? 'watch.back' : 'watch.tell', { time: format.duration(Math.ceil(left / 60_000) * 60_000) })}</p>
      <PlainTable label={t('watch.title')} head={[t('watch.what'), t('watch.before'), t('watch.since')]} rows={[
        { key: 'errors', cells: [t('watch.errors'), format.percent(before.errors / 100, 1), <strong key="e" className={since.errors > Math.max(before.errors + 1, before.errors * 2) ? 'text-danger' : ''}>{format.percent(since.errors / 100, 1)}</strong>] },
        { key: 'ms', cells: [t('watch.speed'), format.duration(before.ms), <strong key="m" className={since.ms > before.ms * 2 ? 'text-warning' : ''}>{format.duration(since.ms)}</strong>] },
        { key: 'requests', cells: [t('watch.requests'), format.number(before.requests), format.number(since.requests)] },
      ]} />
      {since.requests < FEW && <p className="mt-1 text-small text-soft">{t('watch.few')}</p>}
    </div>
  );
}

function Checks({ list }: { list: Checked[] }) {
  const t = useT('dep');
  if (!list.length) return <Empty title={t('checks.notYet')} />;
  return (
    <ul className="flex flex-col gap-3">
      {list.map((c, i) => (
        <li key={i}>
          <State tone={c.ok ? 'success' : 'danger'}>{c.ok ? t('checks.passed', { time: format.duration(c.ms) }) : t(`checks.result.${c.why || 'exit'}`, { status: String(c.status ?? ''), to: display(c.to ?? ''), time: format.duration(c.ms) })}</State>
          {c.easy && <p className="text-warning">{t('point.easy-check')}</p>}
          {c.database && <p className="text-danger">{t('checks.database')}</p>}
          {c.text && !c.ok && <pre tabIndex={0} className="mt-1 max-h-40 overflow-auto rounded-sm bg-sunken p-2 text-small whitespace-pre-wrap">{c.text.split('\n').map(display).join('\n')}</pre>}
        </li>
      ))}
    </ul>
  );
}

function About({ r }: { r: RunDetails }) {
  const t = useT('dep');
  const x = r.release;
  return (
    <Section title={t('run.page.about')}>
      <KeyValue items={[
        { label: t('about.release'), value: titleOf(x) },
        ...(x.commit ? [{ label: t('about.commit'), value: <span className="font-mono">{x.commit}</span>, copy: x.commit }] : []),
        ...(x.image ? [{ label: t('about.image'), value: <span className="font-mono">{display(x.image)}</span>, copy: x.image }] : []),
        { label: t('about.by'), value: r.person ? display(r.person) : t(`run.origin.${r.origin}`) },
        { label: t('about.started'), value: <Time at={r.startedAt} as="dateTime" /> },
        ...(r.switchedAt ? [{ label: t('about.switched'), value: <Time at={r.switchedAt} as="dateTime" /> }] : []),
        ...(r.former ? [{ label: t('about.former'), value: titleOf(r.former) }] : []),
        ...(r.reason ? [{ label: t('about.reason'), value: display(r.reason) }] : []),
        ...(x.tools.length ? [{ label: t('about.tools'), value: format.list(x.tools.map((v) => `${langName(v.lang)} ${v.version}`)) }] : []),
        ...(x.size ? [{ label: t('about.size'), value: t('about.files', { size: format.bytes(x.size), count: x.files }) }] : []),
        ...(x.builtMs ? [{ label: t('about.built'), value: format.duration(x.builtMs) }] : []),
        ...(x.digest ? [{ label: t('about.digest'), value: <span className="font-mono text-small">{x.digest}</span>, copy: x.digest }] : []),
        ...(r.dbCopy && has('backups') ? [{ label: t('about.copy'), value: t('about.copyThere') }] : []),
      ]} />
    </Section>
  );
}
