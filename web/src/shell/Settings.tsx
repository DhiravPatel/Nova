import { useState } from 'react';
import { defaultLook, setLook, useLook, type Look } from '@/sdk/look.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';
import { Button, Dialog, Field, NumberInput, Segmented, Switch } from '@/ui';
import { openWindow } from './desk.ts';
import { resetDock } from './Dock.tsx';
import { lookOpen } from './panels.ts';
import { useShell } from './texts.ts';

/** The personal settings of the desktop. They take effect at once and can be changed back in the same place. */
export function LookDialog() {
  const c = useCore();
  const t = useShell();
  const open = useStore(lookOpen);
  const l = useLook();
  const one = <K extends 'theme' | 'density' | 'motion' | 'windowStyle' | 'dockPosition' | 'interrupting'>(key: K, title: string, texts: string, values: Look[K][]) => (
    <div className="flex flex-col gap-1"><p className="font-semibold">{c(title)}</p><Segmented label={c(title)} value={l[key]} onChange={(v) => setLook({ [key]: v } as Partial<Look>)} options={values.map((v) => ({ value: v, label: c(`${texts}.${v}`) }))} /></div>
  );
  return (
    <Dialog open={open} onClose={() => lookOpen.set(false)} title={c('look.title')} description={c('look.description')}>
      <div className="flex flex-col gap-5">
        {one('theme', 'look.theme', 'look.themes', ['device', 'light', 'dark', 'contrast'])}
        {one('density', 'look.density', 'look.densities', ['comfortable', 'normal', 'compact'])}
        <TextSize />
        {one('motion', 'look.motion', 'look.motions', ['device', 'full', 'reduced', 'none'])}
        <hr className="border-line" />
        {one('windowStyle', 'look.style', 'look.styles', ['windows', 'single'])}
        {one('dockPosition', 'look.dock', 'look.docks', ['bottom', 'left', 'right'])}
        <Switch label={c('look.dockHides')} hint={c('look.dockHidesHint')} checked={l.dockHides} onChange={(v) => setLook({ dockHides: v })} />
        <div><Button onClick={() => { resetDock(); setLook({ dockPosition: defaultLook.dockPosition, dockHides: false }); }}>{c('look.dockReset')}</Button></div>
        <Switch label={c('look.restore')} checked={l.restore !== 'nothing'} onChange={(v) => setLook({ restore: v ? 'everything' : 'nothing' })} />
        <hr className="border-line" />
        {one('interrupting', 'look.interrupting', 'look.interruptings', ['errors', 'normal', 'everything'])}
        <Switch label={c('look.quiet')} hint={c('look.quietHint')} checked={!!l.quiet} onChange={(v) => setLook({ quiet: v ? { from: '22:00', to: '07:00' } : null })} />
        {l.quiet && (
          <div className="flex gap-4">
            {(['from', 'to'] as const).map((k) => (
              <label key={k} className="flex items-center gap-2">{c(`look.${k}`)}<input type="time" value={l.quiet![k]} onChange={(e) => e.target.value && setLook({ quiet: { ...l.quiet!, [k]: e.target.value } })} className="h-control rounded-md border border-edge bg-raised px-2" /></label>
            ))}
          </div>
        )}
        <Switch label={c('look.delay')} checked={l.connectionDetail === 'delay'} onChange={(v) => setLook({ connectionDetail: v ? 'delay' : 'symbol' })} />
        <div><Button onClick={() => { lookOpen.set(false); openWindow('settings', { group: 'look' }); }}>{t('quick.all')}</Button></div>
      </div>
    </Dialog>
  );
}

function TextSize() {
  const c = useCore();
  const { textSize } = useLook();
  const [draft, setDraft] = useState<number | null>(textSize);
  return (
    <Field label={c('look.textSize')} required>
      <NumberInput value={draft} min={80} max={200} step={10} unit={c('look.percent')} onChange={(v) => { setDraft(v); if (v !== null && v >= 80 && v <= 200) setLook({ textSize: Math.round(v) }); }} />
    </Field>
  );
}
