import { Broom, ChartPie, FolderOpen } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useRun, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Code, Empty, IconButton, JobProgress, List, Notice, Page, Section, Segmented, Select, Time, Toolbar, View } from '@/ui';
import { display } from './areas.ts';
import type { Disk, Level, Spare, Tidied, Tidy } from './types.ts';

const levels: Level[] = ['harmless', 'sensible', 'thorough'];

/** What can go, from harmless to risky (STO-03). Age alone proves nothing, so old files are never chosen beforehand. */
export function Cleanup({ disks }: { disks?: Disk[] }) {
  const t = useT('sto');
  const { params, setParams } = useWindow();
  const level = levels.find((l) => l === params.level) ?? 'harmless';
  const real = (disks ?? []).filter((d) => !d.readOnly && !d.silent && d.kind !== 'memory');
  const mount = typeof params.on === 'string' ? params.on : '';
  const state = useWish<Tidy>('disks.cleanup.look', { level, ...(mount && { mount }) }, { keep: true });
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const [done, setDone] = useState<Tidied | null>(null);
  const d = state.data;
  const free = (d?.items ?? []).filter((x) => !x.stays);
  const picked = free.filter((x) => chosen.has(x.id));
  const sum = picked.reduce((n, x) => n + x.size, 0);
  const run = useRun<object, Tidied>('disks.cleanup.run', (o) => { setDone(o); state.retry(); }, () => ({
    title: t('clean.askTitle', { name: display(d!.disk.mount) }), body: t(picked.some((x) => x.level !== 'harmless') ? 'clean.askLoses' : 'clean.askHarmless'), verb: t('clean.do', { size: format.bytes(sum) }), keep: t('rescue.leave'), danger: true,
    losses: picked.map((x) => ({ name: `${t(`gain.${x.kind}.name`)}: ${display(x.path)}`, size: format.bytes(x.size) })),
  }));
  const ids = free.map((x) => x.id).join(' ');
  useEffect(() => {
    setChosen(new Set(free.filter((x) => x.level !== 'thorough').map((x) => x.id)));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only another list begins anew
  }, [ids]);
  const toggle = (id: string, on: boolean) => setChosen((c) => { const n = new Set(c); if (on) n.add(id); else n.delete(id); return n; });
  return (
    <Page padded toolbar={(
      <Toolbar label={t('tab.clean')}>
        <Segmented label={t('clean.level')} value={level} onChange={(v) => setParams({ level: v === 'harmless' ? undefined : v }, { replace: true })} options={levels.map((l) => ({ value: l, label: t(`clean.levels.${l}`) }))} />
        {real.length > 1 && d && <Select small label={t('map.from')} value={d.disk.mount} onChange={(v) => setParams({ on: v }, { replace: true })} options={real.map((x) => ({ value: x.mount, label: x.mount === '/' ? t('system') : display(x.mount) }))} />}
        <Toolbar.Space />
        <Button variant="danger" icon={Broom} busy={run.busy} disabledReason={picked.length ? undefined : t('clean.choose')} onClick={() => { setDone(null); void run.go({ mount: d!.disk.mount, level, ids: picked.map((x) => x.id) }); }}>{t('clean.do', { size: format.bytes(sum) })}</Button>
      </Toolbar>
    )}>
      <div className="mx-auto flex max-w-3xl flex-col gap-4">
        <p className="text-soft">{t(`clean.about.${level}`)}</p>
        {run.job && <JobProgress job={run.job} />}
        {run.fault && <Notice tone="danger" title={run.fault.message} onClose={run.clear}>{run.fault.next}</Notice>}
        {done && <Notice tone="success" title={t('clean.done', { size: format.bytes(done.freed), free: format.bytes(done.free) })} onClose={() => setDone(null)}>{done.left > 0 && t('clean.left', { count: done.left })}</Notice>}
        <View state={state} skeleton="text">
          {(x) => (
            <>
              {x.need > x.possible && (
                <Notice tone="warning" title={t(`clean.notEnough.${level}`, { free: format.bytes(x.possible), need: format.bytes(x.need) })} action={{ label: t('map.show'), icon: ChartPie, run: () => setParams({ tab: 'map', path: x.disk.mount }) }}>{t('clean.notEnoughBody')}</Notice>
              )}
              {x.partly && <Notice title={t('clean.partly')} />}
              {x.items.length
                ? levels.map((l) => {
                  const list = x.items.filter((i) => i.level === l);
                  return list.length > 0 && (
                    <Section key={l} title={t(`clean.levels.${l}`)}>
                      <List label={t(`clean.levels.${l}`)} items={list} itemKey={(i) => i.id} render={(i) => <Row i={i} on={chosen.has(i.id)} onChange={(v) => toggle(i.id, v)} />} />
                    </Section>
                  );
                })
                : <Empty icon={Broom} title={t('clean.nothing')} body={t('clean.nothingBody')} />}
            </>
          )}
        </View>
        <Elsewhere weekly={d?.weekly} />
      </div>
    </Page>
  );
}

function Row({ i, on, onChange }: { i: Spare; on: boolean; onChange: (v: boolean) => void }) {
  const t = useT('sto');
  const name = `${t(`gain.${i.kind}.name`)}: ${display(i.path)}`;
  const folder = i.path.slice(0, i.path.lastIndexOf('/')) || '/';
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      {!i.stays && <Checkbox bare label={name} checked={on} onChange={onChange} />}
      <div className="min-w-0 flex-1 basis-56">
        <p className="font-semibold">{t(`gain.${i.kind}.name`)}{i.stays && <> <Badge>{t('clean.stays')}</Badge></>}</p>
        <p className="text-soft">{t(`gain.${i.kind}.why`, { keeps: format.bytes(i.keeps ?? 0) })}{i.stays === 'project' && i.kind === 'forgotten' && ` ${t('clean.inProject')}`}</p>
        <p className="[overflow-wrap:anywhere]"><Code>{display(i.path)}</Code></p>
        {i.owner && <p className="text-small text-soft">{t('clean.owner', { name: i.owner })}{i.changedAt && <> · {t('changed')} <Time at={i.changedAt} /></>} · {i.readAt ? <>{t('clean.read')} <Time at={i.readAt} /></> : t('clean.readUnknown')}</p>}
        {i.kind === 'packages' && <Code>{i.path.includes('/apt/') ? 'sudo apt-get clean' : 'sudo dnf clean packages'}</Code>}
      </div>
      <span className="tabular-nums">{format.bytes(i.size)}</span>
      {(i.kind === 'forgotten' || i.kind === 'newLarge') && can('files.read') && <IconButton icon={FolderOpen} label={t('clean.show', { name: display(i.path) })} onClick={() => void openApp('files', { path: folder })} />}
    </div>
  );
}

interface Engines { engines: { kind: string; name: string; use: string }[] }
interface Look { items: { kind: string; size: number; keep?: string }[]; store: number }

/** What others clean themselves, because they know what is in use. */
function Elsewhere({ weekly }: { weekly?: boolean }) {
  const t = useT('sto');
  const docker = can('containers.delete');
  const engines = (useWish<Engines>('containers.list', {}, { enabled: docker, on: ['engine.*'] }).data?.engines ?? []).filter((e) => e.use === 'full' || e.use === 'view');
  return (
    <Section title={t('clean.elsewhere')} description={t('clean.elsewhereBody')}>
      <div className="flex flex-col gap-3">
        {engines.map((e) => <Engine key={e.kind} kind={e.kind} name={e.name} />)}
        <div className="flex flex-wrap gap-2">
          {can('logs.read') && <Button small onClick={() => void openApp('logs')}>{t('clean.logs')}</Button>}
          {can('projects.read') && <Button small onClick={() => void openApp('projects')}>{t('clean.runtimes')}</Button>}
          {can('apps.read') && <Button small onClick={() => void openApp('releases')}>{t('clean.releases')}</Button>}
          {can('packages.read') && <Button small onClick={() => void openApp('packages')}>{t('clean.packages')}</Button>}
        </div>
        {weekly !== undefined && <p className="text-soft">{t(weekly ? 'clean.weeklyOn' : 'clean.weeklyOff')} {can('settings.manage') && <Button small variant="quiet" onClick={() => void openApp('settings', { group: 'server.STO' })}>{t('clean.settings')}</Button>}</p>}
      </div>
    </Section>
  );
}

function Engine({ kind, name }: { kind: string; name: string }) {
  const t = useT('sto');
  const look = useWish<Look>('clean.look', { engine: kind, days: 7 }, { on: ['engine.cleaned', 'container.*', 'image.*'] });
  const size = (k: string) => (look.data?.items ?? []).filter((i) => i.kind === k && !i.keep).reduce((n, i) => n + Math.max(0, i.size), 0);
  return (
    <div className="flex flex-wrap items-center gap-3">
      <p className="min-w-0 flex-1 basis-56">{look.data ? t('clean.engine', { name, images: format.bytes(size('images')), store: format.bytes(look.data.store), containers: format.bytes(size('containers')) }) : look.fault ? t('clean.engineSilent', { name }) : t('clean.engineLooks', { name })}</p>
      <Button small icon={Broom} onClick={() => void openApp('containers', { section: 'cleanup', on: kind })}>{t('clean.engineOpen', { name })}</Button>
    </div>
  );
}
