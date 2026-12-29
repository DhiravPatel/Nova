import { CirclePause, CirclePlay, LifeBuoy, Trash2 } from 'lucide-react';
import { useRef } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWindow, useWish } from '@/sdk';
import { Button, Code, Empty, List, Meter, Notice, Page, Section, State, View } from '@/ui';
import { display } from './areas.ts';
import type { Gain, Rescue as Shape, Writer } from './types.ts';

/** Only what helps at once: the reserve, three quick gains, and who fills the disk. */
export function Rescue() {
  const t = useT('sto');
  const { setParams } = useWindow();
  const state = useWish<Shape>('disks.rescue', {}, { on: ['disk.*'], everyMs: 5000, keep: true });
  const refresh = { onDone: () => state.retry() };
  const release = useAction('disks.reserve.release', { ...refresh, done: () => t('rescue.released') });
  const chosen = useRef<Gain | null>(null);
  const clean = useAction<{ mount: string; ids: string[] }, { freed: number; left: number }>('disks.clean', {
    ...refresh,
    done: (o) => (o.left ? t('rescue.freedSome', { size: format.bytes(o.freed), count: o.left }) : t('rescue.freed', { size: format.bytes(o.freed) })),
    ask: () => { const g = chosen.current!; return { title: t(`gain.${g.kind}.ask`), body: <>{t(`gain.${g.kind}.why`, { keeps: format.bytes(g.keeps ?? 0) })} {t('rescue.noWayBack')}</>, losses: [{ name: display(g.path), size: format.bytes(g.size) }], verb: t('rescue.free', { size: format.bytes(g.size) }), keep: t('rescue.leave'), danger: true }; },
  });
  const hold = useAction<Omit<Writer, 'perSecond' | 'held'> & { hold: boolean }>('disks.hold', {
    ...refresh,
    done: (_, w) => t(w.hold ? 'writer.pausedNow' : 'writer.goesOn', { name: w.name }),
    ask: (w) => (w.hold
      ? { title: t('writer.askPause', { name: w.name }), body: t('writer.pauseNote'), verb: t('writer.pause', { name: w.name }), keep: t('writer.leave') }
      : { title: t('writer.askGoOn', { name: w.name }), body: t('writer.goOnNote'), verb: t('writer.goOn', { name: w.name }), keep: t('writer.leavePaused') }),
  });
  return (
    <Page padded>
      <View state={state} skeleton="text">
        {(r) => (!r.open
          ? <Empty icon={LifeBuoy} title={t('rescue.notNeeded')} body={t('rescue.notNeededBody', { percent: format.number(r.disk.percent), name: display(r.disk.mount) })} action={{ label: t('map.show'), run: () => setParams({ tab: 'map', path: r.disk.mount }) }} />
          : (
            <div className="mx-auto max-w-2xl">
              <Section title={t('rescue.title', { name: display(r.disk.mount) })} description={t('rescue.intro')}>
                <Meter label={t('space')} value={r.disk.used} max={r.disk.used + r.disk.free} text={t('used', { percent: format.number(r.disk.percent), free: format.bytes(r.disk.free), total: format.bytes(r.disk.total) })} dangerAt={0.95} />
              </Section>
              {r.reserveHere && (
                <Section title={t('rescue.first')}>
                  {r.reserve.size > 0
                    ? <Notice title={t('rescue.reserve', { size: format.bytes(r.reserve.size) })} action={{ label: t('rescue.release'), icon: LifeBuoy, run: () => release.run({}) }}>{t('rescue.reserveNote')}</Notice>
                    : <State tone="success">{t('rescue.reserveGone')}</State>}
                </Section>
              )}
              {r.writers.length > 0 && (
                <Section title={t('writer.title')}>
                  <List label={t('writer.title')} items={r.writers} itemKey={(w) => `${w.pid}:${w.start}`} render={(w) => (
                    <div className="flex flex-wrap items-center gap-3">
                      <span className="min-w-0 flex-1">{w.held ? t('writer.held', { name: w.name }) : t('writer.writes', { name: w.name, rate: format.bytes(w.perSecond) })}</span>
                      <Button small icon={w.held ? CirclePlay : CirclePause} busy={hold.busy} onClick={() => void hold.run({ pid: w.pid, start: w.start, name: w.name, hold: !w.held })}>{t(w.held ? 'writer.goOn' : 'writer.pause', { name: w.name })}</Button>
                    </div>
                  )} />
                </Section>
              )}
              <Section title={t('rescue.gains')} description={t('rescue.gainsNote')}>
                {r.gains.length
                  ? <List label={t('rescue.gains')} items={r.gains} itemKey={(g) => g.id} render={(g) => (
                    <div className="flex flex-wrap items-center gap-3">
                      <div className="min-w-0 flex-1"><p className="font-semibold">{t(`gain.${g.kind}.name`)}</p><p className="text-soft">{t(`gain.${g.kind}.why`, { keeps: format.bytes(g.keeps ?? 0) })}</p><Code>{display(g.path)}</Code></div>
                      <Button icon={Trash2} busy={clean.busy} onClick={() => { chosen.current = g; void clean.run({ mount: r.disk.mount, ids: [g.id] }); }}>{t('rescue.free', { size: format.bytes(g.size) })}</Button>
                    </div>
                  )} />
                  : <p className="text-soft">{t('rescue.noGains')}</p>}
              </Section>
              <Button onClick={() => setParams({ tab: 'map', path: r.disk.mount })}>{t('rescue.more')}</Button>
            </div>
          ))}
      </View>
    </Page>
  );
}
