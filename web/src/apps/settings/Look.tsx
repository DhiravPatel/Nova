import { useState } from 'react';
import { useT } from '@/i18n';
import { defaultLook, setLook, useLook, type Look } from '@/sdk';
import { Badge, Field, LinkButton, NumberInput, Select, Switch, TextInput } from '@/ui';
import { Line } from './Row.tsx';

const choices = {
  theme: ['device', 'light', 'dark', 'contrast'],
  density: ['comfortable', 'normal', 'compact'],
  motion: ['device', 'full', 'reduced', 'none'],
  windowStyle: ['windows', 'single'],
  dockPosition: ['bottom', 'left', 'right'],
  restore: ['everything', 'nothing'],
  connectionDetail: ['symbol', 'delay'],
  interrupting: ['errors', 'normal', 'everything'],
} as const;
const pages = { look: ['theme', 'density', 'textSize', 'motion', 'windowStyle', 'dockPosition', 'dockHides', 'restore', 'connectionDetail'], messages: ['interrupting', 'quiet'] } as const;
type Key = (typeof pages)['look' | 'messages'][number];

/** The desktop itself: it takes effect while one looks at it, and lives with the layout. */
export function LookPage({ page, marked }: { page: 'look' | 'messages'; marked?: string }) {
  return <div>{pages[page].map((k) => <One key={k} k={k} marked={marked === `look.${k}`} />)}</div>;
}

function One({ k, marked }: { k: Key; marked: boolean }) {
  const t = useT('settings');
  const l = useLook();
  const name = t(`look.${k}.name`);
  const changed = JSON.stringify(l[k]) !== JSON.stringify(defaultLook[k]);
  const text = (v: Look[Key]): string => {
    if (typeof v === 'boolean') return t(v ? 'on' : 'off');
    if (typeof v === 'number') return t('unit.percent', { count: v });
    if (v === null) return t('off');
    return typeof v === 'object' ? t('look.quiet.value', v) : t(`look.${k}.${v}`);
  };
  return (
    <Line name={name} text={t(`look.${k}.about`)} marked={marked} badge={changed && <Badge tone="info">{t('changed')}</Badge>}
      control={k === 'textSize' ? <TextSize key={l.textSize} name={name} />
        : k === 'quiet' ? <Quiet />
          : k === 'dockHides' ? <Switch label={t(l.dockHides ? 'on' : 'off')} checked={l.dockHides} onChange={(v) => setLook({ dockHides: v })} />
            : <Select label={name} value={l[k] as string} options={choices[k].map((v) => ({ value: v as string, label: t(`look.${k}.${v}`) }))} onChange={(v) => setLook({ [k]: v })} />}>
      <div className="flex flex-wrap gap-x-4 text-small text-soft">
        <span>{t('start', { value: text(defaultLook[k]) })}</span>
        {changed && <LinkButton onClick={() => setLook({ [k]: defaultLook[k] })}>{t('put')}</LinkButton>}
      </div>
    </Line>
  );
}

function TextSize({ name }: { name: string }) {
  const t = useT('settings');
  const { textSize } = useLook();
  const [draft, setDraft] = useState<number | null>(textSize);
  const fits = draft !== null && draft >= 80 && draft <= 200;
  return (
    <div>
      <NumberInput label={name} value={draft} min={80} max={200} step={10} unit={t('units.percent')} onChange={(v) => { setDraft(v); if (v !== null && v >= 80 && v <= 200) setLook({ textSize: Math.round(v) }); }} />
      {!fits && <p role="alert" className="text-small text-danger">{t('dialog.whole', { min: 80, max: 200 })}</p>}
    </div>
  );
}

const time = /^([01]\d|2[0-3]):[0-5]\d$/;

function Quiet() {
  const t = useT('settings');
  const { quiet } = useLook();
  return (
    <div className="flex flex-col gap-2">
      <Switch label={t(quiet ? 'on' : 'off')} checked={!!quiet} onChange={(v) => setLook({ quiet: v ? { from: '22:00', to: '07:00' } : null })} />
      {quiet && <div className="flex gap-3">{(['from', 'to'] as const).map((k) => <Hour key={k} label={t(`look.quiet.${k}`)} value={quiet[k]} onChange={(v) => setLook({ quiet: { ...quiet, [k]: v } })} />)}</div>}
    </div>
  );
}

function Hour({ label, value, onChange }: { label: string; value: string; onChange: (v: string) => void }) {
  const t = useT('settings');
  const [draft, setDraft] = useState(value);
  return (
    <div className="w-28">
      <Field label={label} required check={() => (time.test(draft) ? null : t('look.quiet.time'))}>
        <TextInput value={draft} mono maxLength={5} onChange={(v) => { setDraft(v); if (time.test(v)) onChange(v); }} />
      </Field>
    </div>
  );
}
