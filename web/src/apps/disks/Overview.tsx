import { Broom, ChartPie, HardDrive, LifeBuoy, MemoryStick, Network, Usb } from 'lucide-react';
import { useT } from '@/i18n';
import { can, format, useWindow, type WishState } from '@/sdk';
import { Badge, Button, Card, Code, Disclosure, KeyValue, List, Meter, Notice, Page, Section, Select, State, Toolbar, View } from '@/ui';
import { display } from './areas.ts';
import { More, Unmount, Unused } from './Prepare.tsx';
import type { Block, Devices, Disk, Disks } from './types.ts';

const icons = { ssd: HardDrive, hdd: HardDrive, virtual: HardDrive, unknown: HardDrive, removable: Usb, network: Network, memory: MemoryStick };
const health = { good: 'success', errors: 'danger', readOnly: 'warning', unknown: 'neutral' } as const;

export function Overview({ state, days, devices }: { state: WishState<Disks>; days: number; devices: WishState<Devices> }) {
  const t = useT('sto');
  const { setParams } = useWindow();
  const changed = () => { state.retry(); devices.retry(); };
  return (
    <Page padded toolbar={
      <Toolbar label={t('app.title')}>
        <span className="text-soft">{t('forecast.from')}</span>
        <Select small label={t('forecast.from')} value={String(days)} onChange={(v) => setParams({ days: v === '30' ? undefined : Number(v) }, { replace: true })} options={[7, 30, 90].map((d) => ({ value: String(d), label: t('forecast.days', { count: d }) }))} />
      </Toolbar>}>
      <View state={state} skeleton="cards" isEmpty={(d) => !d.disks.length} empty={{ icon: HardDrive, title: t('none') }}>
        {(d) => (
          <>
            <div className="grid grid-cols-1 gap-4 pb-6 @3xl:grid-cols-2">{d.disks.map((x) => <One key={x.id + x.mount} d={x} warnAt={d.warnAt} block={devices.data?.blocks.find((b) => b.mounts.includes(x.mount))} changed={changed} />)}</div>
            <Unused state={{ ...devices, retry: changed }} />
            {!devices.data && d.unmounted.length > 0 && (
              <Section title={t('unmounted.title')} description={t('unmounted.body')}>
                <List label={t('unmounted.title')} items={d.unmounted} itemKey={(u) => u.device} render={(u) => <span className="flex flex-wrap justify-between gap-3"><span><Code>{u.device}</Code> {t(`kind.${u.kind}`)} {u.model}</span><span className="tabular-nums">{format.bytes(u.size)}</span></span>} />
              </Section>
            )}
            {d.reserve.possible && <p className="text-small text-soft">{d.reserve.size ? t('reserve.there', { size: format.bytes(d.reserve.size) }) : t('reserve.missing', { size: format.bytes(d.reserve.want) })}</p>}
          </>
        )}
      </View>
    </Page>
  );
}

function One({ d, warnAt, block, changed }: { d: Disk; warnAt: number; block?: Block; changed: () => void }) {
  const t = useT('sto');
  const { setParams } = useWindow();
  const f = d.forecast;
  const when = d.readOnly ? t('forecast.readOnly') : f.days < 3 ? t('forecast.early') : f.fullAt
    ? t('forecast.full', { date: format.date(f.fullAt), count: f.inDays ?? 0, rate: format.bytes(f.perDay) })
    : f.perDay > 0 ? t('forecast.far', { rate: format.bytes(f.perDay) }) : t('forecast.steady');
  const held = d.held.reduce((n, h) => n + h.size, 0);
  const name = d.mount === '/' ? t('system') : display(d.label || d.mount);
  return (
    <Card title={name} icon={icons[d.kind]} actions={d.system ? <Badge>{t('systemBadge')}</Badge> : undefined}>
      <p className="text-soft">{t('where', { kind: t(`kind.${d.kind}`), type: d.type })} <Code>{display(d.mount)}</Code></p>
      {d.silent ? <Notice tone="danger" title={t('silent')}>{t('silentNote')}</Notice> : (
        <>
          <Meter label={t('space')} value={d.used} max={d.used + d.free} warnAt={warnAt / 100} dangerAt={0.95} text={t('used', { percent: format.number(d.percent), free: format.bytes(d.free), total: format.bytes(d.total) })} />
          <p className={d.warn && f.fullAt ? 'font-semibold' : ''}>{when}</p>
          {d.emergency && <Notice tone="danger" title={t('emergency')} action={can('storage.clean') ? { label: t('rescue.open'), icon: LifeBuoy, run: () => setParams({ tab: 'rescue' }) } : undefined} />}
          {d.warn && !d.emergency && can('storage.clean') && <div><Button small icon={Broom} onClick={() => setParams({ tab: 'clean', on: d.mount })}>{t('clean.open')}</Button></div>}
          {block && <More b={block} changed={changed} />}
          {d.noMoreFiles && <Notice tone="danger" title={t('noFiles')} action={{ label: t('noFilesShow'), run: () => setParams({ tab: 'map', path: d.mount }) }}>{t('noFilesNote')}</Notice>}
          {held > 0 && <Notice tone="warning" title={t('held', { size: format.bytes(held) })}>{t('heldBy', { names: format.list([...new Set(d.held.map((h) => h.program))]) })}</Notice>}
          <div className="flex flex-wrap items-center gap-3">
            <State tone={health[d.health.state]}>{t(`health.${d.health.state}`, { count: d.health.errors })}</State>
            <Button small icon={ChartPie} className="ml-auto" onClick={() => setParams({ tab: 'map', path: d.mount })}>{t('map.show')}</Button>
          </div>
          <Disclosure title={t('more')}>
            <KeyValue items={[
              { label: t('device'), value: <Code>{d.device}</Code> },
              ...(d.model ? [{ label: t('model'), value: d.model }] : []),
              ...(d.also?.length ? [{ label: t('also'), value: format.list(d.also.map(display)) }] : []),
              ...(d.files ? [{ label: t('files'), value: t('filesOf', { used: format.number(d.files - d.filesFree), total: format.number(d.files) }) }] : []),
              ...(d.reserved ? [{ label: t('reserved'), value: t('reservedNote', { size: format.bytes(d.reserved) }) }] : []),
            ]} />
            {block && !block.grow && <p className="mt-2 text-soft">{t('grow.nothing')}</p>}
            <p className="mt-2 text-soft">{t('grow.smaller')}</p>
            {block?.ours && can('storage.manage') && <div className="mt-2"><Unmount b={block} changed={changed} /></div>}
          </Disclosure>
        </>
      )}
    </Card>
  );
}
