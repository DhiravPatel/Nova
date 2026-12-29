import { useState } from 'react';
import { defaultLook, setLook, useLook, type Look } from '@/sdk/look.ts';
import { isMac, shortcuts } from '@/sdk/window.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';
import { Button, Dialog, Empty, Field, Keys, NumberInput, SearchInput, Segmented, Switch } from '@/ui';
import { desk, frontOf } from './desk.ts';
import { resetDock } from './Dock.tsx';
import { keysOpen, lookOpen } from './panels.ts';

/** The personal settings of the desktop. They take effect at once and can be changed back in the same place. */
export function LookDialog() {
  const c = useCore();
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
        <Switch label={c('look.restore')} checked={l.restore === 'everything'} onChange={(v) => setLook({ restore: v ? 'everything' : 'nothing' })} />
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

const global: [string, string, string][] = [
  ['everywhere', 'openSearch', 'mod+k'], ['everywhere', 'launcher', isMac ? 'ctrl+Space' : 'mod+Space'], ['everywhere', 'this', '?'], ['everywhere', 'notifications', 'alt+n'], ['everywhere', 'jobs', 'alt+j'],
  ['everywhere', 'dialog', 'Escape'], ['everywhere', 'confirm', 'mod+Enter'], ['everywhere', 'undo', 'mod+z'],
  ['windows', 'next', 'alt+Backquote'], ['windows', 'previous', 'alt+shift+Backquote'], ['windows', 'overview', 'alt+o'], ['windows', 'close', 'alt+w'], ['windows', 'max', 'alt+ArrowUp'], ['windows', 'min', 'alt+ArrowDown'], ['windows', 'left', 'alt+ArrowLeft'], ['windows', 'right', 'alt+ArrowRight'], ['windows', 'out', 'ctrl+shift+Escape'],
  ['lists', 'listOpen', 'Enter'], ['lists', 'listMenu', 'alt+Enter'], ['lists', 'listSelect', 'Space'], ['lists', 'listAll', 'mod+a'],
];

export function KeysDialog() {
  const c = useCore();
  const open = useStore(keysOpen);
  const front = useStore(desk, (d) => frontOf(d)?.id);
  const mine = useStore(shortcuts);
  const [text, setText] = useState('');
  const rows = [...mine.filter((s) => s.window === front).map((s) => ({ group: 'window', label: s.label, keys: s.keys })), ...global.map(([group, k, keys]) => ({ group, label: c(`keys.${k}`), keys }))]
    .filter((r) => r.label.toLowerCase().includes(text.trim().toLowerCase()));
  return (
    <Dialog open={open} onClose={() => { keysOpen.set(false); setText(''); }} title={c('keys.title')}>
      <div className="mb-3"><SearchInput label={c('keys.search')} value={text} onChange={setText} delayMs={0} autoFocus /></div>
      {!rows.length && <Empty title={c('keys.none')} action={{ label: c('view.clear'), run: () => setText('') }} />}
      {['window', 'everywhere', 'windows', 'lists'].map((g) => {
        const l = rows.filter((r) => r.group === g);
        return l.length > 0 && (
          <section key={g} className="mb-4"><h3 className="mb-1 text-small font-semibold text-soft">{c(`keys.${g}`)}</h3>
            <dl>{l.map((r) => <div key={r.label + r.keys} className="flex items-center justify-between gap-4 border-b border-line py-1.5"><dt>{r.label}</dt><dd><Keys keys={r.keys} /></dd></div>)}</dl>
          </section>
        );
      })}
    </Dialog>
  );
}
