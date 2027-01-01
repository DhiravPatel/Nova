import { useT } from '@/i18n';
import { canOpenObject, format, openObject, useWindow, useWish } from '@/sdk';
import { Button, List, Notice, Page, Section, Segmented, Time, View } from '@/ui';
import { Shares } from './Shares.tsx';
import { binary, percent, plainId, shareName, type MemoryOut } from './types.ts';

const views = ['project', 'kind', 'program'] as const;

/** Where memory really goes (MON-05). */
export function Memory() {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const view = views.find((v) => v === params.view) ?? 'project';
  const out = useWish<MemoryOut>('mon.memory', { view }, { everyMs: 10_000, on: 'memory.emergency-stop', keep: true });
  return (
    <Page padded>
      <View state={out} skeleton="cards">
        {(m) => (
          <>
            <Notice tone={m.tight ? 'warning' : 'success'} title={m.tight ? t('memory.tight') : t('memory.fine', { free: binary(m.parts.available) })}>
              {m.waits === undefined ? t('memory.noPressure') : t('memory.waits', { value: percent(m.waits) })}{' '}
              {m.tight && t('memory.tightHint')}
            </Notice>
            <div className="mt-6"><Parts m={m} /></div>
            <Section title={t('memory.who')} description={t('memory.fair')}>
              <div className="mb-4"><Segmented label={t('memory.view')} value={view} onChange={(v) => setParams({ view: v })} options={views.map((v) => ({ value: v, label: t(`memory.by.${v}`) }))} /></div>
              <Shares label={t('memory.who')} items={m.shares} total={m.parts.total} text={(s) => binary(s.value)} />
            </Section>
            {m.growth.length > 0 && (
              <Section title={t('memory.growth')}>
                <List label={t('memory.growth')} items={m.growth} itemKey={(g) => g.object.id || g.name}
                  render={(g) => t('memory.grows', { name: shareName(t, { kind: g.object.kind, name: g.name }), perDay: binary(g.perDay), day: format.date(g.day), days: g.days })} />
              </Section>
            )}
            {m.advice.length > 0 && (
              <Section title={t('memory.advice')}>
                <ul className="flex flex-col gap-3">
                  {m.advice.map((a) => {
                    const o = a.object && plainId(a.object);
                    return (
                      <li key={a.kind} className="flex flex-wrap items-center justify-between gap-2">
                        <span className="min-w-0 flex-1 basis-60">{t(`memory.advise.${a.kind}`, { name: a.object ? shareName(t, a.object) : '', value: binary(a.value) })}</span>
                        {o && canOpenObject(o) && <Button small onClick={() => openObject(o)}>{t('health.object', { name: shareName(t, o) })}</Button>}
                      </li>
                    );
                  })}
                </ul>
              </Section>
            )}
            <Section title={t('memory.stops')}>
              {m.stops.length === 0 ? <p className="text-soft">{t('memory.noStops')}</p> : (
                <List label={t('memory.stops')} items={m.stops} itemKey={(s) => s.at + s.victim}
                  render={(s) => (
                    <div>
                      <p className="flex flex-wrap justify-between gap-x-4"><span>{s.notice.message}</span><span className="text-soft"><Time at={s.at} as="dateTime" /></span></p>
                      <p className="text-soft">{s.limit ? t('memory.ownLimit') : s.largest && s.largest !== s.victim && s.largest !== s.object.name ? t('memory.culprit', { name: s.largest }) : t('memory.selfLargest')}</p>
                      <Button small variant="quiet" onClick={() => setParams({ tab: 'changes', around: s.at, project: s.object.project })}>{t('memory.before')}</Button>
                    </div>
                  )} />
              )}
            </Section>
          </>
        )}
      </View>
    </Page>
  );
}

function Parts({ m }: { m: MemoryOut }) {
  const t = useT('mon');
  const p = m.parts;
  // What programs hold, what the system itself needs, the file store, and nothing at all.
  const cache = Math.min(p.cache, p.total);
  const kernel = Math.min(p.kernel, Math.max(0, p.total - p.free - cache));
  const programs = Math.max(0, p.total - p.free - cache - kernel);
  const parts = [
    { id: 'programs', value: programs, color: 'bg-(--c1)' }, { id: 'system', value: kernel, color: 'bg-(--c2)' }, { id: 'cache', value: cache, color: 'bg-(--c3)' }, { id: 'free', value: p.free, color: 'bg-hover' },
  ];
  return (
    <Section title={t('memory.parts', { total: binary(p.total) })}>
      <div aria-hidden className="mb-3 flex h-4 gap-px overflow-hidden rounded-md bg-sunken">
        {parts.map((x) => <div key={x.id} className={x.color} style={{ width: `${(100 * x.value) / Math.max(1, p.total)}%` }} />)}
      </div>
      <dl className="grid grid-cols-1 gap-x-6 gap-y-3 @md:grid-cols-2">
        {parts.map((x) => (
          <div key={x.id}>
            <dt className="flex items-center gap-2"><span aria-hidden className={`size-3 rounded-sm border border-edge ${x.color}`} />{t(`memory.part.${x.id}`)}<span className="ml-auto tabular-nums">{binary(x.value)}</span></dt>
            <dd className="text-small text-soft">{t(`memory.partHint.${x.id}`)}</dd>
          </div>
        ))}
      </dl>
      <p className="mt-4">{t(`memory.swap.${m.swap}`, { used: binary(p.swapUsed), total: binary(p.swapTotal) })}</p>
    </Section>
  );
}
