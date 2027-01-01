import { Rocket, Undo2 } from 'lucide-react';
import { Suspense, useState } from 'react';
import { useT } from '@/i18n';
import { can, listApps, openApp, useStream, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, EnvLabel, Notice, Section, State, streamState, Time } from '@/ui';

/** The part of an application that is shown here; docs/api-releases.md has all of it. */
interface Env { name: string; label: string; colour: string; values: 'development' | 'test' | 'production'; live?: { commit?: string; image?: string; subject?: string; createdAt: string }; run?: { id: string; state: string }; frozen?: object; stopped: boolean }
interface App { id: string; name: string; project: string; envs: Env[] }
interface Point { id: string; state: 'ok' | 'open' | 'warning'; required: boolean }

const clear = { app: undefined, env: undefined, run: undefined, tab: undefined, part: undefined, project: undefined, ask: undefined, from: undefined };

interface Props { project: string; trusted: boolean; mine: boolean }
/** What is live from this project, what is still open, and the way to a release. */
export const ProjectReleases = (p: Props) => (can('apps.read') && listApps().some((a) => a.id === 'releases') ? <Suspense fallback={null}><Releases {...p} /></Suspense> : null);

function Releases({ project, trusted, mine }: Props) {
  const t = useT('dep');
  const [list, setList] = useState<App[]>();
  const live = useStream<{ apps: App[] }>('apps.watch', {}, (m) => setList(m.apps), { shared: true });
  const state = streamState(live, list);
  const apps = list?.filter((a) => a.project === project);
  if (state.fault && !list) return <Section title={t('project.title')}><Notice tone="warning" title={t('project.unknown')} action={{ label: t('again'), run: live.retry }} /></Section>;
  if (!apps) return null;
  if (!apps.length) {
    if (!mine || !can('apps.manage')) return null;
    return (
      <Section title={t('project.title')}>
        <p className="mb-3 text-soft">{t('project.none')}</p>
        <Button icon={Rocket} disabledReason={trusted ? undefined : t('project.trust')} onClick={() => openApp('releases', { ...clear, ask: 'prepare', project })}>{t('project.release')}</Button>
      </Section>
    );
  }
  return (
    <Section title={t('project.title')} actions={can('apps.deploy') && <Button icon={Rocket} onClick={() => openApp('releases', { ...clear, ask: 'release', app: apps.length === 1 ? apps[0]!.id : undefined, project })}>{t('project.release')}</Button>}>
      <ul aria-label={t('project.title')} className="flex flex-col gap-3">{apps.map((a) => <li key={a.id}><One app={a} /></li>)}</ul>
    </Section>
  );
}

function One({ app }: { app: App }) {
  const t = useT('dep');
  const env = app.envs.find((e) => e.values === 'production') ?? app.envs[0];
  const ready = useWish<{ points: Point[] }>('apps.ready', { app: app.id, env: env?.name }, { enabled: !!env, on: ['app.*', 'deployment.*', 'domain.*', 'backup.*', 'alert.*'] });
  const open = ready.data?.points.filter((p) => p.state !== 'ok').length ?? 0;
  const go = (more: object) => openApp('releases', { ...clear, app: app.id, ...more });
  return (
    <div className="flex flex-col gap-2 rounded-md border border-line p-3">
      <Button small variant="quiet" className="self-start font-semibold" onClick={() => go({})}>{display(app.name)}</Button>
      {app.envs.map((e) => {
        const busy = !!e.run && ['waiting', 'running'].includes(e.run.state);
        return (
          <div key={e.name} className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <EnvLabel label={display(e.label)} colour={e.colour} kind={e.values} />
            {busy ? <Button small onClick={() => openApp('releases', { ...clear, run: e.run!.id })}>{t('run.follow')}</Button> : null}
            {e.live ? <span className="min-w-0 flex-1 basis-40 truncate">{display(e.live.subject ?? e.live.image ?? '')} <span className="text-small text-soft"><Time at={e.live.createdAt} /></span></span> : <span className="flex-1 text-soft">{t('env.nothing')}</span>}
            {e.frozen && <State tone="warning">{t('env.state.frozen')}</State>}
            {e.live && !busy && can('apps.deploy') && <Button small icon={Undo2} aria-label={t('back.openName', { app: display(app.name), env: display(e.label) })} onClick={() => go({ env: e.name, ask: 'back' })}>{t('back.open')}</Button>}
          </div>
        );
      })}
      {ready.data && <State tone={open ? 'warning' : 'success'}>{open ? t('project.open', { count: open }) : t('project.ready')}</State>}
    </div>
  );
}
