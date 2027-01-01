import { ArrowLeft, Construction, Ellipsis, ExternalLink, Play, Rocket, SquareStop, Undo2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { ask, can, format, notify, openApp, useAction, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Card, Checkbox, Choice, Dialog, Field, Form, IconButton, LogView, Menu, Notice, Page, Section, Select, State, Tabs, TextArea, TextInput, Time, Toolbar, View, type Act, type MenuItem } from '@/ui';
import { AskReason } from './Back.tsx';
import { History } from './History.tsx';
import { canGoBack } from './Home.tsx';
import { pointWord } from './Release.tsx';
import { SettingsPage } from './Settings.tsx';
import type { App, Env, Point, Run, Runs } from './types.ts';
import { EnvMark, EnvPicker, EnvState, events, firstEnv, frozenWhy, has, isOn, nameOf, openDomains, openVariables, reads, ReleaseFault, RunMark, styleName, tabs, titleOf, Took, useParams, useSure } from './work.tsx';
import { WatchNumbers } from './Run.tsx';

export function AppPage({ app }: { app: App }) {
  const t = useT('dep');
  const { p, set, go } = useParams();
  const { setTitle } = useWindow();
  useEffect(() => { setTitle(app.name); return () => setTitle(''); }, [app.name, setTitle]);
  const tab = tabs.find((x) => x === p.tab) ?? 'overview';
  const env = firstEnv(app, p.env)!;
  return (
    <Page toolbar={
      <Toolbar label={app.name}>
        <IconButton icon={ArrowLeft} label={t('home.all')} onClick={() => go({})} />
        <h1 className="max-w-60 truncate font-semibold">{display(app.name)}</h1>
        <span className="text-soft">{t('app_.of', { project: display(app.projectName), style: styleName(t, app.style) })}</span>
        <Toolbar.Space />
        {can('apps.deploy') && app.state !== 'ended' && app.envs.length > 0 && <Button icon={Rocket} variant="primary" onClick={() => set({ ask: 'release', from: undefined })}>{t('release.open')}</Button>}
      </Toolbar>
    }>
      <Tabs label={t('app_.parts')} value={tab} onChange={(v) => go({ app: app.id, env: p.env, tab: v === 'overview' ? undefined : v })} tabs={tabs.filter((x) => x !== 'output' || app.style !== 'static').map((x) => ({ id: x, label: t(`tab.${x}`) }))}>
        {tab === 'overview' ? <Overview app={app} /> : tab === 'history' ? <History app={app} /> : tab === 'settings' ? <SettingsPage app={app} />
          : env && (
            <LogView key={env.name} label={t('output.title', { env: display(env.label) })} stream="releases.output" input={{ app: app.id, env: env.name }} empty={{ title: t('output.empty'), body: t('output.emptyBody') }} again={env.now?.since} fileName={`${app.name}-${env.name}`}>
              {app.envs.length > 1 && <EnvPicker app={app} value={env.name} onChange={(v) => set({ env: v }, { replace: true })} />}
            </LogView>
          )}
      </Tabs>
    </Page>
  );
}

function Overview({ app }: { app: App }) {
  const t = useT('dep');
  const { p } = useParams();
  const never = !app.envs.some((e) => e.live);
  const ask = app.envs.flatMap((e) => [e.run, e.last]).find((r): r is Run => !!r?.asksReason && !r.reason);
  const [env, setEnv] = useState(p.env);
  const at = app.envs.find((e) => e.name === env) ?? app.envs.find((e) => e.values === 'production') ?? app.envs[0];
  return (
    <Page padded>
      {ask && <AskReason run={ask} />}
      {never && app.state !== 'ended' && <FirstSteps app={app} />}
      {app.state === 'ended' && <div className="mb-4"><Notice title={t('app_.ended')}>{t('app_.endedBody')}</Notice></div>}
      <Section title={t('env.all')}>
        <div className="grid gap-4 @min-[680px]:grid-cols-2 @min-[1020px]:grid-cols-3">{app.envs.map((e) => <EnvCard key={e.name} app={app} env={e} />)}</div>
      </Section>
      {at && <Section title={t('ready.title')} description={t('ready.body')} actions={app.envs.length > 1 && <EnvPicker app={app} value={at.name} onChange={setEnv} />}><Readiness app={app} env={at} /></Section>}
    </Page>
  );
}

/** From the description to the first release: trial, what is open, release. */
function FirstSteps({ app }: { app: App }) {
  const t = useT('dep');
  const { go, set } = useParams();
  const tryIt = useAction<{ app: string }, { run?: string | Run }>('apps.try', { faults: 'inline', invalidate: reads, onDone: (o) => o.run && go({ run: typeof o.run === 'string' ? o.run : o.run.id }) });
  const forget = useAction<{ app: string }>('apps.forget', { invalidate: reads, done: () => t('forget.done', { app: app.name }), onDone: () => go({}) });
  // Nothing was released, so the server does not ask.
  const sure = async () => { if (await ask({ title: t('forget.ask', { app: app.name }), body: t('forget.body'), verb: t('forget.verb'), keep: t('forget.keep'), danger: true }) === 'yes') void forget.run({ app: app.id }); };
  // A trial belongs to no environment that visitors see, so only the list of runs has it.
  const runs = useWish<Runs>('releases.list', { app: app.id, limit: 20 }, { on: events, keep: true });
  const trial = runs.data?.runs.find((r) => r.kind === 'trial');
  const deploy = can('apps.deploy');
  const manage = can('apps.manage');
  return (
    <Section title={t('first.title')} description={t('first.body')} actions={manage && <Button small variant="quiet" busy={forget.busy} onClick={sure}>{t('forget.verb')}</Button>}>
      <ol className="flex flex-col gap-3">
        <li><Card title={t('first.trial')} actions={trial && <RunMark run={trial} />}>
          <p className="text-soft">{t('first.trialBody')}</p>
          {trial?.error && <ReleaseFault fault={trial.error} app={app} env={trial.env} />}
          {tryIt.fault && <ReleaseFault fault={tryIt.fault} app={app} />}
          <div className="flex flex-wrap gap-2">
            {trial && <Button onClick={() => go({ run: trial.id })}>{t('first.steps')}</Button>}
            {manage && !isOn(trial) && <Button busy={tryIt.busy} onClick={() => tryIt.run({ app: app.id })}>{t(trial ? 'first.tryAgain' : 'first.try')}</Button>}
          </div>
        </Card></li>
        <li><Card title={t('first.ready')}><p className="text-soft">{t('first.readyBody')}</p></Card></li>
        <li><Card title={t('first.release')}><p className="text-soft">{t('first.releaseBody')}</p>{deploy && <div><Button icon={Rocket} onClick={() => set({ ask: 'release' })}>{t('release.open')}</Button></div>}</Card></li>
      </ol>
    </Section>
  );
}

function EnvCard({ app, env: e }: { app: App; env: Env }) {
  const t = useT('dep');
  const { go, set } = useParams();
  const [dialog, setDialog] = useState<'maintenance' | 'stop'>();
  const deploy = can('apps.deploy');
  const manage = can('apps.manage');
  const thaw = useAction<{ app: string; env: string; frozen: false }>('apps.triggers.pause', { invalidate: reads, done: () => t('freeze.ended') });
  const page = useAction<{ app: string; name: string; env: string; on: boolean; text?: string; until?: string }>('apps.maintenance', {
    invalidate: reads, done: (_, i) => (i.on ? t('maintenance.longer') : t('maintenance.off')), ask: (i) => (i.on ? { title: t('maintenance.longerAsk'), verb: t('maintenance.extend'), keep: t('maintenance.leave') } : { title: t('maintenance.offAsk', { env: display(e.label) }), body: t('maintenance.offBody'), verb: t('maintenance.end'), keep: t('maintenance.leave') }),
  });
  const start = useAction<{ app: string; name: string; env: string }>('apps.start', { invalidate: reads, done: () => t('stop.starting') });
  const busy = !!e.run && ['waiting', 'running'].includes(e.run.state);
  const next = e.live && !busy && deploy ? app.envs.find((x) => x !== e && x.live?.id !== e.live!.id && (x.values === 'production') !== (e.values === 'production')) : undefined;
  const more: MenuItem[] = [
    { label: t('history.open'), run: () => go({ app: app.id, env: e.name, tab: 'history' }) },
    ...(app.style !== 'static' && e.live ? [{ label: t('output.open'), run: () => go({ app: app.id, env: e.name, tab: 'output' }) }] : []),
    ...(deploy && !e.maintenance ? [{ label: t('maintenance.open'), icon: Construction, run: () => setDialog('maintenance') }] : []),
    ...(deploy && e.live && !e.stopped ? [{ label: t('stop.open'), icon: SquareStop, danger: true, run: () => setDialog('stop') }] : []),
  ];
  const longer = () => page.run({ app: app.id, name: app.name, env: e.name, on: true, text: e.maintenance?.text, until: new Date(Date.now() + 1_800_000).toISOString() });
  return (
    <Card title={display(e.label)} actions={<><EnvMark env={e} /><Menu align="end" label={t('env.more', { env: display(e.label) })} items={more} trigger={<IconButton small icon={Ellipsis} label={t('env.more', { env: display(e.label) })} />} /></>}>
      <EnvState env={e} />
      {e.data === 'shared' && <p><Badge tone="danger">{t('env.shared')}</Badge></p>}
      {e.live ? <p className="[overflow-wrap:anywhere]"><strong>{titleOf(e.live)}</strong> <span className="text-small text-soft"><Time at={e.last?.switchedAt ?? e.live.createdAt} /></span></p> : <p className="text-soft">{t('env.nothingYet')}</p>}
      {e.addresses.length ? (
        <ul>{e.addresses.map((a) => <li key={a.id}><Button small variant="quiet" icon={ExternalLink} onClick={() => window.open(`https://${a.name}`, '_blank', 'noopener,noreferrer')}>{display(a.name)}</Button></li>)}</ul>
      ) : has('domains') && can('domains.manage') ? <div><Button small onClick={() => openDomains(app, e)}>{t('address.connect')}</Button></div> : <p className="text-soft">{t('address.none')}</p>}
      {e.run && busy && (
        <div className="rounded-md bg-sunken p-2">
          <p className="flex flex-wrap items-center gap-2"><RunMark run={e.run} /><span className="min-w-0 truncate">{t(`run.kind.${e.run.kind}`, { release: nameOf(e.run.release) })}</span><span className="text-small text-soft"><Took from={e.run.startedAt} /></span></p>
          <Button small className="mt-2" onClick={() => go({ run: e.run!.id })}>{t('run.follow')}</Button>
        </div>
      )}
      {e.run?.state === 'watching' && <div><WatchNumbers run={e.run} app={app} env={e} /><Button small className="mt-2" onClick={() => go({ run: e.run!.id })}>{t('run.follow')}</Button></div>}
      {!busy && e.last?.state === 'failed' && e.last.kind !== 'trial' && <Notice tone="danger" title={t('run.lastFailed')} action={{ label: t('fault.log'), run: () => go({ run: e.last!.id }) }}>{e.last.error?.message}</Notice>}
      {e.frozen && (
        <Notice tone="warning" title={e.frozen.until ? t('freeze.until', { time: format.dateTime(e.frozen.until) }) : t('freeze.title')} action={manage ? { label: t('freeze.end'), run: () => thaw.run({ app: app.id, env: e.name, frozen: false }) } : undefined}>{frozenWhy(t, e.frozen.why)}</Notice>
      )}
      {e.maintenance && (
        <Notice tone={e.maintenance.over ? 'warning' : 'info'} title={t(e.maintenance.over ? 'maintenance.over' : 'maintenance.on')} action={deploy ? { label: t('maintenance.end'), run: () => page.run({ app: app.id, name: app.name, env: e.name, on: false }) } : undefined}>
          {!e.maintenance.over && e.maintenance.until && <p>{t('maintenance.until', { time: format.dateTime(e.maintenance.until) })}</p>}
          {e.maintenance.over && deploy && <Button small className="mt-1" onClick={longer}>{t('maintenance.extend')}</Button>}
        </Notice>
      )}
      {deploy && (
        <div className="mt-auto flex flex-wrap gap-2 pt-1">
          {e.stopped ? <Button icon={Play} busy={start.busy} onClick={() => start.run({ app: app.id, name: app.name, env: e.name })}>{t('stop.start')}</Button>
            : <Button icon={Rocket} aria-label={t('release.verb', { env: display(e.label) })} disabledReason={busy ? t('release.running') : undefined} onClick={() => set({ ask: 'release', env: e.name, from: undefined })}>{t('release.open')}</Button>}
          {canGoBack(e) && <Button icon={Undo2} aria-label={t('back.openName', { app: display(app.name), env: display(e.label) })} onClick={() => set({ ask: 'back', env: e.name, from: undefined })}>{t('back.open')}</Button>}
          {next && e.values !== 'production' && <Button onClick={() => set({ ask: 'release', env: next.name, from: e.name })}>{t('promote.open', { env: display(next.label) })}</Button>}
        </div>
      )}
      {dialog === 'maintenance' && <MaintenanceDialog app={app} env={e} onClose={() => setDialog(undefined)} />}
      {dialog === 'stop' && <StopDialog app={app} env={e} onClose={() => setDialog(undefined)} />}
    </Card>
  );
}

const lengths = ['15', '30', '60', '120', '240', ''] as const;
function MaintenanceDialog({ app, env, onClose }: { app: App; env: Env; onClose: () => void }) {
  const t = useT('dep');
  const [text, setText] = useState(t('maintenance.template', { app: app.name }));
  const [minutes, setMinutes] = useState<(typeof lengths)[number]>('30');
  const [people, setPeople] = useState(true);
  const on = useSure<{ app: string; name: string; env: string; on: boolean; text: string; until?: string; people: boolean }>('apps.maintenance', app.name, () => { notify({ tone: 'success', text: t('maintenance.done', { env: display(env.label) }) }); onClose(); });
  return (
    <Dialog open sticky onClose={onClose} title={t('maintenance.title', { app: display(app.name), env: display(env.label) })} description={t('maintenance.body')}>
      <Form submit={t('maintenance.show')} busy={on.busy} onCancel={onClose} cancel={t('maintenance.leave')} onSubmit={() => on.go({ app: app.id, name: app.name, env: env.name, on: true, text: text.trim(), people, ...(minutes && { until: new Date(Date.now() + Number(minutes) * 60_000).toISOString() }) })}>
        <Field label={t('maintenance.text')} required><TextArea rows={3} value={text} onChange={setText} /></Field>
        <Field label={t('maintenance.time')} hint={t('maintenance.timeHint')} required><Select value={minutes} onChange={setMinutes} options={lengths.map((value) => ({ value, label: value ? format.duration(Number(value) * 60_000) : t('maintenance.open_') }))} /></Field>
        <Checkbox label={t('maintenance.people')} hint={t('maintenance.peopleHint')} checked={people} onChange={setPeople} />
        {people && !!env.noPass?.length && <Notice tone="warning">{t('maintenance.noPass', { list: env.noPass.join(', ') })}</Notice>}
        {on.fault && <ReleaseFault fault={on.fault} app={app} env={env.name} act={on.fault.code === 'DEP-20-E1' && has('domains') ? { label: t('address.connect'), run: () => openDomains(app, env) } : undefined} />}
      </Form>
    </Dialog>
  );
}

export type Visitors = 'notice' | 'redirect' | 'nothing';
export const webAddress = (s: string) => /^https?:\/\/[^\s/]+\S*$/.test(s.trim());
/** What visitors see afterwards; shared by stopping and deleting. */
export function VisitorFields({ value, to, onChange }: { value: Visitors; to: string; onChange: (v: Visitors, to: string) => void }) {
  const t = useT('dep');
  return (
    <>
      <Field label={t('visitors.title')} required><Choice<Visitors> label={t('visitors.title')} value={value} onChange={(v) => onChange(v, to)} options={(['notice', 'redirect', 'nothing'] as const).map((x) => ({ value: x, label: t(`visitors.${x}`), hint: t(`visitors.${x}Hint`) }))} /></Field>
      {value === 'redirect' && <Field label={t('visitors.to')} hint={t('visitors.toHint')} required check={() => (webAddress(to) ? null : t('visitors.toWrong'))}><TextInput mono inputMode="url" value={to} onChange={(x) => onChange(value, x)} /></Field>}
    </>
  );
}

export function StopDialog({ app, env, onClose }: { app: App; env: Env; onClose: () => void }) {
  const t = useT('dep');
  const [v, setV] = useState<Visitors>('notice');
  const [to, setTo] = useState('');
  const stop = useSure<{ app: string; name: string; env: string; visitors: Visitors; to?: string }>('apps.stop', app.name, () => { notify({ text: t('stop.done', { env: display(env.label) }) }); onClose(); });
  return (
    <Dialog open sticky onClose={onClose} title={t('stop.title', { app: display(app.name), env: display(env.label) })} description={t('stop.body')}>
      <Form danger submit={t('stop.verb', { env: display(env.label) })} cancel={t('stop.keep')} busy={stop.busy} onCancel={onClose} onSubmit={() => stop.go({ app: app.id, name: app.name, env: env.name, visitors: v, ...(v === 'redirect' && { to: to.trim() }) })}>
        <VisitorFields value={v} to={to} onChange={(x, y) => { setV(x); setTo(y); }} />
        {stop.fault && <ReleaseFault fault={stop.fault} app={app} env={env.name} />}
      </Form>
    </Dialog>
  );
}

/** What is still open for this environment, each with the way to it (DEP-01). */
export function Readiness({ app, env }: { app: App; env: Env }) {
  const t = useT('dep');
  const { go } = useParams();
  const state = useWish<{ points: Point[] }>('apps.ready', { app: app.id, env: env.name }, { on: [...events, 'domain.*', 'secret.*', 'backup.*', 'alert.*', 'project.*'], keep: true });
  const manage = can('apps.manage');
  const help = (id: string): Act | undefined => {
    const settings = (part: string): Act | undefined => (manage ? { label: t('ready.settings'), run: () => go({ app: app.id, env: env.name, tab: 'settings', part }) } : undefined);
    switch (id) {
      case 'health': case 'easy-check': case 'foreign-check': return settings('checks');
      case 'address': return has('domains') && can('domains.manage') ? { label: t('address.connect'), run: () => openDomains(app, env) } : undefined;
      case 'variables': case 'secrets': case 'mail': case 'container-address': return has('projects') ? { label: t('variables.open'), run: () => openVariables(app) } : undefined;
      case 'database': return settings('database');
      case 'backup': return has('backups') ? { label: t('ready.backup'), run: () => openApp('backups', { start: true, project: app.project, tab: undefined, plan: undefined, copy: undefined }) } : undefined;
      case 'alert': return has('alerts') ? { label: t('ready.alert'), run: () => openApp('alerts', { tab: 'channels' }) } : undefined;
      case 'memory': case 'tested': return settings('build');
      case 'disk': return settings('storage');
      case 'trusted': return has('projects') ? { label: t('ready.project'), run: () => openApp('projects', { project: app.project, tab: undefined }) } : undefined;
      default: return undefined;
    }
  };
  return (
    <View state={state} skeleton="text" isEmpty={(d) => !d.points.length} empty={{ title: t('ready.none') }}>
      {(d) => (
        <ul aria-label={t('ready.title')} className="divide-y divide-line rounded-md border border-line">
          {d.points.toSorted((a, b) => order(a) - order(b)).map((x) => {
            const act = x.state === 'ok' ? undefined : help(x.id);
            return (
              <li key={x.id} className="flex flex-wrap items-center gap-2 px-3 py-2">
                <State tone={x.state === 'ok' ? 'success' : x.required ? 'danger' : 'warning'}>{t(`ready.state.${x.state}`)}</State>
                <span className="min-w-0 flex-1 basis-40 [overflow-wrap:anywhere]">{x.state === 'ok' && t.has(`point.ok.${x.id}`) ? t(`point.ok.${x.id}`) : pointWord(t, x)}{x.state !== 'ok' && names(x).length > 0 && <span className="ml-1 font-mono text-small">{names(x).join(', ')}</span>}</span>
                {x.required && x.state !== 'ok' && <Badge tone="danger">{t('ready.needed')}</Badge>}
                {act && <Button small onClick={() => void act.run()}>{act.label}</Button>}
              </li>
            );
          })}
        </ul>
      )}
    </View>
  );
}
const names = (p: Point): string[] => (Array.isArray(p.data?.['names']) ? p.data['names'].filter((n): n is string => typeof n === 'string').map(display) : []);
const order = (p: Point) => (p.state === 'ok' ? 2 : p.required ? 0 : 1);
