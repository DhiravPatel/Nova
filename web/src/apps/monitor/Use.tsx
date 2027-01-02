import { FolderSearch } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, invalidate, useAction, useRun, useWindow, useWish } from '@/sdk';
import { Button, Checkbox, Dialog, Disclosure, FaultNotice, Form, JobProgress, Notice, Page, Section, Select, Table, Toolbar, View } from '@/ui';
import { binary, shareName, type Loose, type UseOf, type UseOut } from './types.ts';

const periods = ['day', 'week', 'month', 'year'] as const;
const name = (t: T, u: UseOf) => (u.kind === 'shared' ? t('use.sharedBy', { name: shareName(t, { kind: 'shared', name: u.name }), list: format.list(u.projects ?? []) }) : u.name || t(`use.kind.${u.kind}`));
const hours = (seconds: number) => format.duration(seconds * 1000);
/** Change against the period before, in percent. Small ones are noise. */
const trend = (t: T, v: number | undefined) => (v === undefined || Math.abs(v) < 5 ? '' : t(v > 0 ? 'use.more' : 'use.less', { value: format.percent(Math.abs(v) / 100) }));

/** Which project needs how much of the server (MON-08). */
export function Use() {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const period = periods.find((v) => v === params.use) ?? 'week';
  const shared = params.shared === 'divide' ? 'divide' : 'separate';
  const [edit, setEdit] = useState<Loose | null>(null);
  const out = useWish<UseOut>('mon.use', { period, shared }, { everyMs: 60_000, keep: true });
  const count = useRun<Record<string, never>, unknown>('mon.space.count', () => invalidate('mon.use'));
  return (
    <Page toolbar={
      <Toolbar label={t('tab.use')}>
        <Select small label={t('history.period')} value={period} onChange={(v) => setParams({ use: v })} options={periods.map((v) => ({ value: v, label: t(`use.period.${v}`) }))} />
        <Select small label={t('use.shared')} value={shared} onChange={(v) => setParams({ shared: v })} options={[{ value: 'separate', label: t('use.separate') }, { value: 'divide', label: t('use.divide'), hint: t('use.divideHint') }]} />
        <Toolbar.Space />
        <Button small icon={FolderSearch} busy={count.busy} onClick={() => count.go({})}>{t('use.count')}</Button>
      </Toolbar>}>
      <View state={out} isEmpty={(u) => u.list.length === 0} empty={{ title: t('use.empty'), body: t('use.emptyBody') }}>
        {(u) => (
          <div className="h-full overflow-auto">
            <div style={{ height: `calc(${Math.min(u.list.length, 14) + 3} * max(var(--row), 2.5rem))`, minHeight: '14rem' }}>
              <Table label={t('tab.use')} rows={u.list} rowKey={(x) => `${x.kind}/${x.id ?? ''}/${x.name ?? ''}`} fileName={`${t('tab.use')} ${u.from.slice(0, 10)} ${u.until.slice(0, 10)}`}
                summary={t('use.span', { from: format.dateTime(u.from), until: format.dateTime(u.until) })}
                columns={[
                  { id: 'name', header: t('kind.project'), value: (x) => name(t, x) },
                  { id: 'cpu', header: t('use.cpu'), value: (x) => x.cpu, cell: (x) => hours(x.cpu), align: 'end', width: 120 },
                  { id: 'cpuShare', header: t('use.cpuShare'), value: (x) => x.cpuShare ?? null, cell: (x) => format.percent((x.cpuShare ?? NaN) / 100, 1), align: 'end', width: 100, hideBelow: 560 },
                  { id: 'memory', header: t('use.memory'), value: (x) => x.memory, cell: (x) => binary(x.memory), align: 'end', width: 110 },
                  { id: 'disk', header: t('use.disk'), value: (x) => x.disk ?? null, cell: (x) => <Space of={x} />, align: 'end', width: 150, hideBelow: 480 },
                  { id: 'trend', header: t('use.trend'), value: (x) => [trend(t, x.cpuTrend), trend(t, x.memoryTrend)].map((v, i) => v && t(i ? 'use.trendMemory' : 'use.trendCpu', { value: v })).filter(Boolean).join(', ') || t('use.same'), width: 200, hideBelow: 1040 },
                  { id: 'read', header: t('graph.read'), value: (x) => x.read, cell: (x) => format.bytes(x.read), align: 'end', width: 90, hideBelow: 760 },
                  { id: 'write', header: t('graph.write'), value: (x) => x.write, cell: (x) => format.bytes(x.write), align: 'end', width: 90, hideBelow: 760 },
                  { id: 'in', header: t('graph.in'), value: (x) => x.in, cell: (x) => format.bytes(x.in), align: 'end', width: 90, hideBelow: 860 },
                  { id: 'out', header: t('graph.out'), value: (x) => x.out, cell: (x) => format.bytes(x.out), align: 'end', width: 90, hideBelow: 860 },
                  { id: 'peak', header: t('use.peak'), value: (x) => x.peakMemory, cell: (x) => <span title={x.peakAt && format.dateTime(x.peakAt)}>{binary(x.peakMemory)}</span>, align: 'end', width: 110, hideBelow: 960 },
                ]} />
            </div>
            <div className="flex flex-col gap-4 p-(--pad)">
              {count.job && <JobProgress job={count.job} />}
              {count.fault && <FaultNotice fault={count.fault} />}
              <p className="text-small text-soft">{t('use.saved')}</p>
              {u.notice && <Notice title={u.notice.message}>{u.loose.length > 0 ? t('use.byHand') : u.notice.next}</Notice>}
              {u.loose.length > 0 && (
                <Section title={t('use.loose')}>
                  <Disclosure title={t('use.looseCount', { count: u.loose.length })} open={u.loose.length <= 8}>
                    <ul className="flex flex-col gap-2">
                      {u.loose.map((l) => (
                        <li key={l.unit} className="flex flex-wrap items-center justify-between gap-x-4">
                          <span className="min-w-0 flex-1 basis-40 [overflow-wrap:anywhere]">{shareName(t, l)} <span className="text-soft">{t('use.looseText', { cpu: hours(l.cpu), memory: binary(l.memory) })}</span></span>
                          {can('projects.edit') && <Button small onClick={() => setEdit(l)}>{t('use.assign', { name: shareName(t, l) })}</Button>}
                        </li>
                      ))}
                    </ul>
                  </Disclosure>
                </Section>
              )}
            </div>
          </div>
        )}
      </View>
      {edit && <Assign key={edit.unit} of={edit} onClose={() => setEdit(null)} />}
    </Page>
  );
}

/** The space of the folder, and what came on since the period began. */
function Space({ of: x }: { of: UseOf }) {
  const t = useT('mon');
  if (x.disk === undefined) return <>–</>;
  const more = x.diskMore ?? 0;
  const title = [x.diskAt && t('use.diskAt', { time: format.dateTime(x.diskAt) }), x.diskPart && t('use.diskPart')].filter(Boolean).join(' ');
  return <span title={title || undefined}>{binary(x.disk)}{Math.abs(more) >= 2 ** 20 && <span className="text-soft"> · {t(more > 0 ? 'use.diskMore' : 'use.diskLess', { size: binary(Math.abs(more)) })}</span>}</span>;
}

function Assign({ of, onClose }: { of: Loose; onClose: () => void }) {
  const t = useT('mon');
  const [chosen, setChosen] = useState(of.projects);
  const list = useWish<{ projects: { id: string; name: string }[] }>('projects.list');
  const label = shareName(t, of);
  const save = useAction<{ unit: string; projects: string[] }>('mon.use.assign', {
    faults: 'inline', invalidate: 'mon.use', onDone: onClose, done: (_, i) => t(i.projects.length ? 'use.assigned' : 'use.unassigned', { name: label }), undo: () => ({ action: 'mon.use.assign', input: { unit: of.unit, projects: of.projects } }),
  });
  return (
    <Dialog open onClose={onClose} size="small" title={t('use.assignTitle', { name: label })} description={t('use.assignHint')}>
      <View state={list} skeleton="text" isEmpty={(l) => l.projects.length === 0} empty={{ title: t('use.noProjects') }}>
        {(l) => (
          <Form submit={t('use.assignSave')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ unit: of.unit, projects: chosen })}>
            <div role="group" aria-label={t('use.projects')} className="flex max-h-72 flex-col gap-1 overflow-y-auto p-1">
              {l.projects.map((p) => <Checkbox key={p.id} label={p.name} checked={chosen.includes(p.id)} onChange={(on) => setChosen((c) => (on ? [...c, p.id] : c.filter((x) => x !== p.id)))} />)}
            </div>
          </Form>
        )}
      </View>
    </Dialog>
  );
}
