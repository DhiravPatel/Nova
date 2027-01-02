import { useT } from '@/i18n';
import { deviceZone, format, region, useStore, zoneName, zoneNow } from '@/sdk';
import { KeyValue, Section } from '@/ui';
import { Row } from './Row.tsx';
import type { Setting } from './types.ts';
import { groupOf } from './words.ts';

const order = ['set.time-zone', 'set.region', 'set.clock', 'set.dates', 'set.numbers'];

/** Time zone and forms are independent choices; what they do stands above them (SET-07). */
export function RegionPage({ settings, marked }: { settings: Setting[]; marked?: string }) {
  const t = useT('settings');
  const r = useStore(region);
  const own = settings.filter((s) => groupOf(s) === 'region').sort((a, b) => order.indexOf(a.key) - order.indexOf(b.key));
  const now = Date.now();
  return (
    <Section title={t('groups.region')} description={t('about.region')}>
      <div className="mb-3 rounded-md bg-sunken p-3">
        <h3 className="mb-1 font-semibold">{t('region.example')}</h3>
        <KeyValue items={[
          { label: t('region.now'), value: `${format.date(now)}, ${format.time(now)} (${zoneName(zoneNow())})` },
          ...(r.serverZone ? [{ label: t('region.server'), value: new Intl.DateTimeFormat('en', { timeZone: r.serverZone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(now) + ` (${zoneName(r.serverZone)})` }] : []),
          { label: t('region.number'), value: format.number(1_234_567.89, 2) },
          ...(r.zone && r.zone !== deviceZone() ? [{ label: t('region.device'), value: zoneName(deviceZone()) }] : []),
        ]} />
      </div>
      {own.map((s) => <Row key={s.key} s={s} marked={s.key === marked} />)}
      <p className="px-3 pt-4 text-small text-soft">{t('region.language')}</p>
    </Section>
  );
}
