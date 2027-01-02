import { AppWindow, ArrowLeft, DatabaseBackup, FileCode, Folder, FolderKanban, GitBranch, LayoutGrid, Moon, Play, RotateCw, SquareStop, SquareTerminal, Trash2 } from 'lucide-react';
import { useEffect, useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { can, format, isOver, openApp, openObject, useAction, useJobs, useRun, useStream, useWindow, useWish, openWorkspace, type WishState } from '@/sdk';
import { display } from '@/shared/names';
import { ProjectReleases } from '@/shared/releases';
import { Badge, Button, Card, IconButton, JobProgress, KeyValue, LogView, Menu, Notice, Page, Section, Segmented, State as Mark, streamState, Tabs, Time, Toolbar, View, type MenuItem } from '@/ui';
import { Dependencies } from './Dependencies.tsx';
import { PeopleTab } from './People.tsx';
import { Readiness } from './Readiness.tsx';
import { RestDialog, Resting } from './Rest.tsx';
import { SettingsTab } from './Settings.tsx';
import type { LivePart, Needs, Project, Started } from './types.ts';
import { isUp, Others, pageOf, PartMark, ProjectMark, StartFault, useProjects, useStack, useStop, type StartIn } from './work.tsx';

const tabs = ['overview', 'log', 'dependencies', 'people', 'settings'] as const;

export function Home({ id, project: p, state, back }: { id: string; project: Project | undefined; state: ReturnType<typeof useProjects>; back: () => void }) {
  const t = useT('prj');
  const { setTitle } = useWindow();
  const name = p?.name ?? '';
  useEffect(() => {
    setTitle(name);
    return () => setTitle('');
  }, [name, setTitle]);
  return (
    <View state={state} isEmpty={() => !p} empty={{ icon: FolderKanban, title: t('home.gone'), body: t('home.goneBody'), action: { label: t('home.all'), run: back } }}>
      {() => p && <Inside key={id} p={p} back={back} />}
    </View>
  );
}

function Inside({ p, back }: { p: Project; back: () => void }) {
  const t = useT('prj');
  const { params, setParams } = useWindow();
  const tab = tabs.find((x) => x === params.tab) ?? 'overview';
  const show = (to: string, part?: string) => setParams({ tab: to === 'overview' ? undefined : to, part });
  const start = useRun<StartIn, Started>('projects.start');
  const again = useAction<{ project: string; name: string }>('projects.restart', { ask: (i) => ({ title: t('restart.ask', { name: i.name }), body: t('stop.body'), verb: t('restart.go'), keep: t('stop.keep') }) });
  const { stop, stopping } = useStop();
  const work = [...useJobs().values()].find((j) => !isOver(j) && j.object.id === p.id);
  const resting = p.state === 'archived';
  const run = (p.mine || p.runs) && !resting && can('projects.run');
  const [rest, setRest] = useState(false);
  const up = isUp(p);
  const page = pageOf(p);
  const more: MenuItem[] = [
    ...(run && up ? [{ label: t('restart.go'), icon: RotateCw, run: () => again.run({ project: p.id, name: p.name }) }] : []),
    ...(p.mine && !resting && p.state !== 'creating' && p.state !== 'incomplete' && can('projects.edit') ? [{ label: t('rest.menu'), icon: Moon, run: () => setRest(true) }] : []),
    ...(p.mine && can('projects.delete') ? [{ label: t('delete.menu'), icon: Trash2, danger: true, run: () => setParams({ remove: p.id }, { replace: true }) }] : []),
  ];
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Toolbar label={p.name}>
        <IconButton icon={ArrowLeft} label={t('home.all')} onClick={back} />
        <strong className="max-w-60 truncate">{p.name}</strong>
        <ProjectMark project={p} />
        <Others id={p.id} />
        <Toolbar.Space />
        {page && can('previews.open') && <Button icon={AppWindow} onClick={() => openApp('previews', { port: page.real ?? page.number })}>{t('home.page')}</Button>}
        {run && (up
          ? <Button icon={SquareStop} busy={stopping} onClick={() => stop({ project: p.id, name: p.name })}>{t('stop.go')}</Button>
          : <Button variant="primary" icon={Play} busy={start.busy || p.busy} disabledReason={p.trusted ? undefined : t('trust.first')} onClick={() => start.go({ project: p.id })}>{t('start.go')}</Button>)}
        {more.length > 0 && <Menu label={t('home.more')} items={more} trigger={<Button>{t('home.more')}</Button>} />}
      </Toolbar>
      {(work || start.fault) && (
        <div className="shrink-0 border-b border-line p-(--pad)">
          {work ? <JobProgress job={work} /> : <StartFault project={p} fault={start.fault!} start={(m) => start.go({ project: p.id, ...m })} onClose={start.clear} show={show} />}
        </div>
      )}
      <div className="min-h-0 flex-1">
        <Tabs label={t('home.parts')} value={tab} onChange={(v) => show(v)} tabs={tabs.filter((x) => p.mine || x === 'overview' || x === 'log' || x === 'people').map((x) => ({ id: x, label: t(`tab.${x}`) }))}>
          {tab === 'overview' ? <Overview p={p} show={show} start={() => start.go({ project: p.id })} /> : tab === 'log' ? <Log p={p} /> : tab === 'dependencies' ? <Dependencies p={p} /> : tab === 'people' ? <PeopleTab p={p} /> : <SettingsTab p={p} />}
        </Tabs>
      </div>
      {rest && <RestDialog p={p} onClose={() => setRest(false)} />}
    </div>
  );
}

/** Broken things first, then what runs, then what is only good to know. Each part has its own failure. */
function Overview({ p, show, start }: { p: Project; show: (tab: string, part?: string) => void; start: () => void }) {
  const t = useT('prj');
  const stackOf = useStack();
  const trust = useAction<{ project: string; trusted: boolean }, Project>('projects.trust', { done: () => t('trust.done') });
  const broken = p.parts.filter((x) => x.now?.phase === 'waiting' || (x.wanted && x.now?.phase === 'ended'));
  const root = p.dir;
  const doors = [
    { app: 'editor', icon: FileCode, params: { root }, on: p.mine && can('files.read') },
    { app: 'terminal', icon: SquareTerminal, params: { project: p.id }, on: p.mine && can('terminal.use') },
    { app: 'files', icon: Folder, params: { path: root }, on: can('files.read') },
    { app: 'git', icon: GitBranch, params: { project: p.id }, on: p.mine && can('git.use') },
  ].filter((d) => d.on);
  return (
    <Page padded>
      <div className="mb-6 flex flex-col gap-2 empty:hidden">
        <Resting p={p} may={p.mine && can('projects.edit')} />
        {!p.trusted && <Notice tone="warning" title={t('trust.title')} {...(p.mine && can('projects.edit') && { action: { label: t('trust.go'), run: () => trust.run({ project: p.id, trusted: true }) } })}>{t('trust.body')}</Notice>}
        {p.trusted && p.missing && p.missing !== 'trust' && (
          <Notice tone="warning" title={t(`missing.${p.missing}`)} action={p.missing === 'choice' || p.missing === 'variables' ? { label: t('missing.settings'), run: () => show('settings') } : p.missing === 'dependencies' || p.missing === 'runtime' ? { label: t('missing.go'), run: start } : undefined}>{t('missing.body')}</Notice>
        )}
        {!p.mine && <Notice title={t('home.foreign', { account: p.account })}>{t(p.runs ? 'home.runsBody' : 'home.foreignBody')}</Notice>}
        {broken.map((x) => (
          <Notice key={x.id} tone="danger" title={t('home.broken', { name: x.name })} action={{ label: t('start.log'), run: () => show('log', x.id) }}>
            <PartMark part={x} />{x.now?.detail && <pre className="mt-1 overflow-auto font-mono text-small whitespace-pre-wrap">{x.now.detail}</pre>}
          </Notice>
        ))}
        {can('alerts.read') && <Alerts project={p.id} />}
      </div>
      {p.parts.length > 0 && <Section title={t('home.programs')}><div className="grid gap-3 @min-[640px]:grid-cols-2">{p.parts.map((x) => <PartCard key={x.id} part={x} show={show} />)}</div></Section>}
      {can('processes.read') && isUp(p) && <Use project={p.id} />}
      {doors.length > 0 && <Section title={t('home.work')}><div className="flex flex-wrap gap-2"><Button icon={LayoutGrid} onClick={() => void openWorkspace({ id: p.id, name: p.name, path: root })}>{t('home.workspace')}</Button>{doors.map((d) => <Button key={d.app} icon={d.icon} onClick={() => openApp(d.app, d.params)}>{t(`home.${d.app}`)}</Button>)}</div></Section>}
      {p.mine && can('git.use') && <Git project={p.id} />}
      {p.mine && <Languages project={p.id} show={show} />}
      {p.state !== 'archived' && <Readiness p={p} show={show} />}
      <ProjectReleases project={p.id} trusted={p.trusted} mine={p.mine} />
      {can('backups.read') && <Backup project={p.id} />}
      <Section title={t('home.about')}>
        <KeyValue items={[
          ...(p.language ? [{ label: t('list.stack'), value: stackOf(p) }] : []),
          { label: t('home.folderLabel'), value: <Button small variant="quiet" onClick={() => openObject({ kind: 'folder', id: p.dir, name: p.name })}>{display(p.dir)}</Button>, copy: p.dir },
          { label: t('home.source'), value: t(`source.${p.source}`, { origin: display(p.origin) }) },
          ...(p.owner ? [{ label: t('home.owner'), value: p.owner }] : []),
          ...(p.startedBy ? [{ label: t('home.startedBy'), value: p.startedBy }] : []),
          { label: t('home.created'), value: <Time at={p.createdAt} as="dateTime" /> },
        ]} />
      </Section>
    </Page>
  );
}

function PartCard({ part: x, show }: { part: LivePart; show: (tab: string, part?: string) => void }) {
  const t = useT('prj');
  const n = x.now;
  const running = !!n && n.phase !== 'ended';
  const open = running && n.listen?.some((l) => l.open);
  return (
    <Card title={x.name} actions={<PartMark part={x} />}>
      <p className="truncate font-mono text-small text-soft" title={x.command}>{x.command || t('create.static')}</p>
      <div className="flex flex-wrap items-center gap-2 text-small">
        {x.port && <span>{t('home.port', { port: String(x.real ?? x.number ?? '') })}</span>}
        {open && <Badge tone="warning">{t('home.open')}</Badge>}
        {running && n.readyAt && <span className="text-soft">{t('home.since')} <Time at={n.readyAt} /></span>}
        {!!n?.restarts && <Badge tone="warning">{t('home.restarts', { count: n.restarts })}</Badge>}
      </div>
      <div><Button small variant="quiet" onClick={() => show('log', x.id)}>{t('start.log')}</Button></div>
    </Card>
  );
}

/** One source of the page. If it does not answer, the others stay as they are. */
function Own<T>({ name, state, children }: { name: string; state: WishState<T>; children: (d: T) => ReactNode }) {
  const t = useT('prj');
  if (state.fault && state.data === undefined) return <Section title={name}><Notice tone="warning" title={t('home.unknown', { name })} action={{ label: t('again'), run: state.retry }}>{state.fault.message}</Notice></Section>;
  if (state.data === undefined) return null;
  const inner = children(state.data);
  return inner ? <Section title={name}>{state.old && <p className="mb-2 text-small text-soft">{t('home.last')} <Time at={new Date(state.updatedAt).toISOString()} /></p>}{inner}</Section> : null;
}

interface GitState { branch: string; subject?: string; total: number; ahead: number; behind: number; unsent: number; remote?: string }
function Git({ project }: { project: string }) {
  const t = useT('prj');
  const state = useWish<GitState>('git.status', { project }, { on: ['git.*', 'file.*'] });
  if (state.fault?.code === 'GIT-NO-REPOSITORY') return null;
  return (
    <Own name={t('home.git')} state={state}>
      {(s) => <p className="flex flex-wrap items-center gap-2"><Badge>{display(s.branch)}</Badge><span>{s.total ? t('home.changes', { count: s.total }) : t('home.clean')}</span>{s.unsent > 0 && <span>{t('home.unsent', { count: s.unsent })}</span>}{s.behind > 0 && <span>{t('home.behind', { count: s.behind })}</span>}{s.subject && <span className="min-w-0 truncate text-soft">{display(s.subject)}</span>}</p>}
    </Own>
  );
}

function Languages({ project, show }: { project: string; show: (tab: string) => void }) {
  const t = useT('prj');
  const state = useWish<Needs>('projects.runtimes', { project }, { on: ['project.*', 'file.*'] });
  return (
    <Own name={t('tab.dependencies')} state={state}>
      {(n) => (n.needs.length || n.sets.length ? (
        <div className="flex flex-wrap items-center gap-3">
          {n.needs.map((x) => (x.use ? <Mark key={x.lang} tone={x.clash ? 'warning' : 'success'}>{`${x.name} ${x.use}`}</Mark> : <Mark key={x.lang} tone="warning">{t('home.lacks', { name: `${x.name} ${x.get ?? x.wish}` })}</Mark>))}
          {n.sets.map((x) => <Mark key={x.manager} tone={x.state === 'ok' ? 'success' : 'warning'}>{t(`deps.state.${x.state}`, { manager: x.manager })}</Mark>)}
          <Button small variant="quiet" onClick={() => show('dependencies')}>{t('home.details')}</Button>
        </div>
      ) : null)}
    </Own>
  );
}

interface Saved { copies: { id: string; at: string; state: string }[] }
interface Plans { plans: { name: string; lastTest?: { at: string; ok: boolean }; covers: { kind: string; id: string }[] | null }[] }
/** Whether this project could be brought back, from the backups. */
function Backup({ project }: { project: string }) {
  const t = useT('prj');
  const on = ['backup.*', 'job.*'];
  const plans = useWish<Plans>('backups.overview', {}, { on });
  const state = useWish<Saved>('backups.copies', { project, limit: 10 }, { on });
  const run = useRun<{ project: string }>('backups.run');
  return (
    <Own name={t('backup.title')} state={state}>
      {(s) => {
        const last = s.copies.find((c) => c.state === 'complete' || c.state === 'tested');
        const cover = plans.data?.plans.filter((x) => x.covers?.some((c) => c.kind === 'project' && c.id === project)) ?? [];
        const test = cover.map((x) => x.lastTest).filter((x) => !!x).sort((a, b) => b.at.localeCompare(a.at))[0];
        return (
          <div className="flex flex-col gap-3">
            {plans.data && cover.length === 0 && <Notice tone="warning" title={t('backup.open')}>{t('backup.openBody')}</Notice>}
            <p className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <Mark tone={last ? 'success' : 'warning'}>{last ? <>{t('backup.last')} <Time at={last.at} /></> : t('backup.none')}</Mark>
              {test ? <Mark tone={test.ok ? 'success' : 'danger'}>{t(test.ok ? 'backup.tested' : 'backup.failed')} <Time at={test.at} /></Mark> : cover.length > 0 && <span className="text-soft">{t('backup.untested')}</span>}
            </p>
            {run.fault && <Notice tone="danger" title={run.fault.message} onClose={run.clear}>{run.fault.next}</Notice>}
            <div className="flex flex-wrap gap-2">
              {can('backups.run') && <Button icon={DatabaseBackup} busy={run.busy} onClick={() => run.go({ project })}>{t('backup.now')}</Button>}
              {last && <Button onClick={() => openApp('backups', { tab: 'copies', project, plan: undefined, copy: undefined, file: undefined, start: undefined })}>{t(can('backups.restore') ? 'backup.restore' : 'backup.copies')}</Button>}
            </div>
          </div>
        );
      }}
    </Own>
  );
}

interface Unit { id: string; cpu: number; memory: number; project?: string }
/** What the project uses now, from the System Monitor. */
function Use({ project }: { project: string }) {
  const t = useT('prj');
  const [sum, setSum] = useState<{ cpu: number; memory: number } | null>();
  const live = useStream<{ units: Unit[] }>('mon.programs', { show: 'own' }, (m) => {
    const l = m.units.filter((u) => u.project === project);
    setSum(l.length ? { cpu: l.reduce((a, u) => a + u.cpu, 0), memory: l.reduce((a, u) => a + u.memory, 0) } : null);
  });
  const state = streamState(live, sum);
  if (sum === null || (!state.fault && !sum)) return null;
  return (
    <Section title={t('home.use')}>
      {sum ? <p className="flex flex-wrap gap-4"><span>{t('home.memory', { size: format.bytes(sum.memory, { binary: true }) })}</span><span>{t('home.cpu', { share: format.percent(sum.cpu / 100) })}</span></p>
        : <Notice tone="warning" title={t('home.unknown', { name: t('home.use') })} action={{ label: t('again'), run: live.retry }} />}
    </Section>
  );
}

interface Alert { id: string; title: string; first: string; severity: string; object: { id?: string; project?: string } }
function Alerts({ project }: { project: string }) {
  const t = useT('prj');
  const state = useWish<{ open: Alert[] }>('alerts.overview', {}, { on: 'alert.*' });
  if (state.fault && !state.data) return <Notice tone="warning" title={t('home.unknown', { name: t('home.alerts') })} action={{ label: t('again'), run: state.retry }} />;
  return state.data?.open.filter((a) => a.object.project === project || a.object.id === project).map((a) => (
    <Notice key={a.id} tone={a.severity === 'critical' ? 'danger' : 'warning'} title={a.title} action={{ label: t('home.alert'), run: () => openApp('alerts', { id: a.id }) }}>{a.first}</Notice>
  ));
}

function Log({ p }: { p: Project }) {
  const t = useT('prj');
  const { params, setParams } = useWindow();
  const part = p.parts.find((x) => x.id === params.part) ?? p.parts[0];
  if (!part) return <div className="p-(--pad)"><Notice title={t('log.none')} /></div>;
  return (
    <LogView key={part.id} label={t('log.label', { name: part.name })} stream="projects.log" input={{ project: p.id, part: part.id }} empty={{ title: t('log.empty'), body: t('log.emptyBody') }}
      ended={part.now?.phase === 'ended' ? t('log.ended') : undefined} again={part.now?.startedAt} fileName={`${p.name}-${part.id}.log`}>
      {p.parts.length > 1 && <Segmented label={t('home.programs')} value={part.id} onChange={(v) => setParams({ part: v }, { replace: true })} options={p.parts.map((x) => ({ value: x.id, label: x.name }))} />}
    </LogView>
  );
}
