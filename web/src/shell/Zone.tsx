import { Clock } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useAction } from '@/sdk/action.ts';
import { invalidateAll } from '@/sdk/cache.ts';
import { format } from '@/sdk/format.ts';
import { deviceZone, knownZone, knowZone, region, takeRegion, zoneName } from '@/sdk/region.ts';
import { useStore } from '@/sdk/store.ts';
import { onEvent } from '@/sdk/streams.ts';
import { wish } from '@/sdk/wish.ts';
import { Button } from '@/ui';
import { useShell } from './texts.ts';

/** Fetches the forms of this person. Open views draw again, so that no old form stays beside a new one. */
async function load() {
  try {
    if (takeRegion(await wish('settings.region.get', {}, { interactive: false, reading: true }))) invalidateAll();
  } catch {
    // The forms of the last visit stay.
  }
}
export function startRegion(): () => void {
  void load();
  return onEvent('setting.changed', (e) => { if (e.object.id.startsWith('set.')) void load(); }, () => void load());
}

/** A person who travels is asked and not surprised (SET-07). */
export function ZoneBanner() {
  const t = useShell();
  const { zone } = useStore(region);
  const known = useStore(knownZone);
  const [here, setHere] = useState(deviceZone);
  useEffect(() => {
    // The device may move while the page sleeps.
    const look = () => setHere(deviceZone());
    addEventListener('focus', look);
    document.addEventListener('visibilitychange', look);
    return () => { removeEventListener('focus', look); document.removeEventListener('visibilitychange', look); };
  }, []);
  const stay = useAction<{ key: string; value: string }>('settings.personal.set', { onDone: () => knowZone(here) });
  if (zone || known === here) return null;
  return (
    <div role="status" className="drop relative z-(--z-bar) flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-raised px-3 py-1.5">
      <Clock size={17} aria-hidden className="text-info" />
      <p className="min-w-0 flex-1">{t('zone.moved', { zone: zoneName(here), known: zoneName(known), time: format.time(Date.now()) })}</p>
      <Button small onClick={() => { knowZone(here); invalidateAll(); }}>{t('zone.use', { zone: zoneName(here) })}</Button>
      <Button small busy={stay.busy} onClick={() => void stay.run({ key: 'set.time-zone', value: known })}>{t('zone.stay', { zone: zoneName(known) })}</Button>
    </div>
  );
}
