import { History } from 'lucide-react';
import { useT } from '@/i18n';
import { canOpenObject, format, openObject, useAction, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Page, Segmented, Select, Switch, Time, Toolbar, View } from '@/ui';
import type { Activity, Entry, Project } from './types.ts';

const periods = ['7', '30', '90'] as const;

/** Choosing a project, as all pages of this application do it. */
export function ProjectSelect({ projects, value, choose, all }: { projects: Project[]; value: string; choose: (id: string) => void; all: string }) {
  const t = useT('col');
  // A project that was hidden or deleted since is still the chosen one, and the server says what it is.
  const list = projects.some((p) => p.id === value) || !value ? projects : [...projects, { id: value, name: t('project.other') }];
  return <Select small label={t('project.label')} value={value} onChange={choose} options={[{ value: '', label: all }, ...list.map((p) => ({ value: p.id, label: p.name }))]} />;
}

/** What happened in one's projects, in sentences that the server makes (COL-06). */
export function ActivityPage({ projects, project, choose }: { projects: Project[]; project: string; choose: (id: string) => void }) {
  const t = useT('col');
  const { params, setParams } = useWindow();
  const days = periods.find((d) => d === params.days) ?? '7';
  const person = typeof params.person === 'string' ? params.person : '';
  const all = params.all === true;
  const state = useWish<Activity>('activity.list', { days: Number(days), ...(project && { project }), ...(person && { person }), ...(!all && { people: true }) }, { on: ['project.*', 'deployment.*', 'comment.*', 'share.*', 'guest.*', 'backup.*', 'alert.*', 'job.finished'], keep: true });
  const weekly = useAction<{ on: boolean }>('activity.weekly', { invalidate: 'activity.list', done: (_, i) => t(i.on ? 'activity.weeklyOn' : 'activity.weeklyOff'), undo: (_, i) => ({ action: 'activity.weekly', input: { on: !i.on } }) });
  const people = state.data?.people ?? [];
  const filtered = !!person || !!project;
  const longer = state.data?.longer;
  return (
    <Page toolbar={
      <Toolbar label={t('tab.activity')}>
        <ProjectSelect projects={projects} value={project} choose={choose} all={t('project.all')} />
        {(people.length > 1 || person) && <Select small label={t('activity.person')} value={person} onChange={(v) => setParams({ person: v || undefined }, { replace: true })} options={[{ value: '', label: t('activity.everybody') }, ...[...new Set([...people, ...(person ? [person] : [])])].map((n) => ({ value: n, label: n }))]} />}
        <Segmented label={t('activity.period')} value={days} onChange={(v) => setParams({ days: v === '7' ? undefined : v }, { replace: true })} options={periods.map((d) => ({ value: d, label: t('activity.days', { count: Number(d) }) }))} />
        <Checkbox checked={all} onChange={(v) => setParams({ all: v || undefined }, { replace: true })} label={t('activity.machines')} />
      </Toolbar>} footer={state.data && <Switch checked={state.data.weekly} onChange={(on) => weekly.run({ on })} label={t('activity.weekly')} hint={t('activity.weeklyHint')} />}>
      <View state={state} isEmpty={(d) => !d.entries.length}
        empty={{ icon: History, title: filtered ? t('activity.noMatch') : state.data?.empty?.message ?? t('activity.empty'), body: filtered ? undefined : t('activity.emptyBody'), ...(longer ? { action: { label: t('activity.longer', { count: longer }), run: () => setParams({ days: String(longer) }, { replace: true }) } } : {}), ...(filtered && { more: { label: t('activity.clear'), run: () => setParams({ person: undefined, project: undefined }, { replace: true }) } }) }}>
        {(d) => (
          <div className="p-(--pad)">
            {byDay(d.entries).map(([day, l]) => (
              <section key={day} className="mb-6">
                <h2 className="mb-2 font-semibold text-soft">{format.date(l[0]!.at)}</h2>
                <ul className="flex flex-col divide-y divide-line">{l.map((e) => <Line key={`${e.at}${e.name}${e.object.id}${e.by}`} e={e} />)}</ul>
              </section>
            ))}
            {d.more && <p className="text-soft">{t('activity.more')}</p>}
          </div>
        )}
      </View>
    </Page>
  );
}

function byDay(l: Entry[]): [string, Entry[]][] {
  const out = new Map<string, Entry[]>();
  for (const e of l) { const d = format.date(e.at); out.set(d, [...(out.get(d) ?? []), e]); }
  return [...out];
}

function Line({ e }: { e: Entry }) {
  const t = useT('col');
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
      <span className="min-w-0 flex-1 basis-48 [overflow-wrap:anywhere]">{e.says} {e.count > 1 && <Badge>{t('activity.times', { count: e.count })}</Badge>}</span>
      <span className="text-small text-soft"><Time at={e.at} as="time" /></span>
      {canOpenObject(e.object) && <Button small variant="quiet" aria-label={t('activity.openName', { name: e.object.name })} onClick={() => openObject(e.object)}>{t('activity.open')}</Button>}
    </li>
  );
}
