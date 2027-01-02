import { BellRing, CircleCheck, FolderKanban, Hammer, TriangleAlert } from 'lucide-react';
import type { ReactNode } from 'react';
import { openApp, openObject, canOpenObject } from '@/sdk/apps.ts';
import { useWish } from '@/sdk/cache.ts';
import { isOver, jobs } from '@/sdk/jobs.ts';
import { useMe } from '@/sdk/me.ts';
import { useStore } from '@/sdk/store.ts';
import { cx } from '@/ui/base.ts';
import { Button, FaultNotice, JobProgress, Skeleton } from '@/ui';
import { desk, focusWin, hereOf, winTitle } from './desk.ts';
import { launcherOpen, togglePanel } from './panels.ts';
import { allowedApp } from './registry.ts';
import { useShell } from './texts.ts';

const Card = ({ title, children }: { title: string; children: ReactNode }) => <section className="rounded-lg border border-line bg-panel p-3"><h2 className="mb-2 font-semibold">{title}</h2>{children}</section>;
const line = 'flex min-h-11 w-full min-w-0 items-center gap-3 rounded-md px-2 text-start hover:bg-hover';

/** The first page of a phone: health, alerts, running jobs, projects, and what was open (DSK-13). */
export function StartPage() {
  const t = useShell();
  const me = useMe();
  const d = useStore(desk);
  const open = d.stack.toReversed().flatMap((id) => hereOf(d).filter((w) => w.id === id && allowedApp(w.app)));
  return (
    <div className="absolute inset-0 z-1 overflow-y-auto bg-ground p-3" data-start="">
      <div className="mx-auto flex max-w-lg flex-col gap-3">
        <h1 className="text-title font-semibold">{t('start.title', { server: me.server.name })}</h1>
        {allowedApp('monitor') && <Health />}
        {allowedApp('alerts') && <Alerts />}
        <Running />
        {allowedApp('projects') && <Projects />}
        {open.length > 0 && (
          <Card title={t('start.open')}>
            <ul>{open.slice(0, 6).map((w) => { const a = allowedApp(w.app)!; return <li key={w.id}><button type="button" onClick={() => focusWin(w.id)} className={line}><a.icon size={19} aria-hidden className="text-accent" /><span className="truncate">{winTitle(w)}</span></button></li>; })}</ul>
          </Card>
        )}
        <Button onClick={() => launcherOpen.set(true)}>{t('start.apps')}</Button>
      </div>
    </div>
  );
}

function Health() {
  const t = useShell();
  const s = useWish<{ state: string }>('mon.health', {}, { on: ['alert.*'] });
  const state = s.data?.state;
  const good = state === 'ok';
  const calm = good || state === 'starting' || state === 'waiting';
  const Icon = calm ? CircleCheck : TriangleAlert;
  return (
    <Card title={t('start.health')}>
      {s.fault && !s.data ? <FaultNotice fault={s.fault} retry={s.retry} /> : !state ? <Skeleton /> : (
        <button type="button" onClick={() => openApp('monitor', { tab: 'overview' })} className={line}><Icon size={20} aria-hidden className={cx(good ? 'text-success' : calm ? 'text-info' : state === 'critical' ? 'text-danger' : 'text-warning')} /><span>{t.has(`start.state.${state}`) ? t(`start.state.${state}`) : t('start.state.warning')}</span></button>
      )}
    </Card>
  );
}
function Alerts() {
  const t = useShell();
  const s = useWish<{ open: { id: string; title: string; severity: string }[] }>('alerts.overview', {}, { on: ['alert.*'] });
  const l = s.data?.open;
  return (
    <Card title={t('start.alerts', { count: l?.length ?? 0 })}>
      {s.fault && !l ? <FaultNotice fault={s.fault} retry={s.retry} /> : !l ? <Skeleton /> : !l.length ? <p className="text-soft">{t('start.noAlerts')}</p> : (
        <ul>{l.slice(0, 4).map((a) => <li key={a.id}><button type="button" onClick={() => openApp('alerts', { tab: 'alerts', alert: a.id })} className={line}><BellRing size={19} aria-hidden className={a.severity === 'critical' ? 'text-danger' : 'text-warning'} /><span className="line-clamp-2">{a.title}</span></button></li>)}</ul>
      )}
      {l && l.length > 4 && <Button variant="quiet" onClick={() => openApp('alerts', { tab: 'alerts' })}>{t('start.allAlerts')}</Button>}
    </Card>
  );
}
function Running() {
  const t = useShell();
  const m = useStore(jobs);
  const l = [...m.values()].filter((j) => !isOver(j));
  return (
    <Card title={t('start.jobs')}>
      {!l.length ? <p className="text-soft">{t('start.noJobs')}</p> : <ul className="flex flex-col gap-2">{l.slice(0, 3).map((j) => <li key={j.id}><JobProgress job={j} /></li>)}</ul>}
      <Button variant="quiet" icon={Hammer} className="mt-1" onClick={() => togglePanel('jobs')}>{t('start.allJobs')}</Button>
    </Card>
  );
}
function Projects() {
  const t = useShell();
  const s = useWish<{ projects: { id: string; name: string; createdAt?: string }[] }>('projects.list', {}, { on: 'project.*' });
  const l = s.data?.projects.toSorted((a, b) => (b.createdAt ?? '').localeCompare(a.createdAt ?? ''));
  return (
    <Card title={t('start.projects')}>
      {s.fault && !l ? <FaultNotice fault={s.fault} retry={s.retry} /> : !l ? <Skeleton /> : !l.length ? <p className="text-soft">{t('start.noProjects')}</p> : (
        <ul>{l.slice(0, 4).map((p) => { const o = { kind: 'project', id: p.id, name: p.name }; return <li key={p.id}><button type="button" onClick={() => canOpenObject(o) && openObject(o)} className={line}><FolderKanban size={19} aria-hidden className="text-accent" /><span className="truncate">{p.name}</span></button></li>; })}</ul>
      )}
    </Card>
  );
}
