import { useState } from 'react';
import { useT } from '@/i18n';
import { accentFor, defaultLook, deviceKeys, notify, notifyFault, ownDevice, phone, setLook, setOwnDevice, setPhone, upload, useLook, useStore, wish, type Look, type Phone, type Theme } from '@/sdk';
import { Badge, Button, ColourInput, Field, FileButton, LinkButton, Notice, NumberInput, Select, Switch, TextInput } from '@/ui';
import { lookChanged } from './Back.tsx';
import { Line } from './Row.tsx';
import { maxPicture, pictureKinds, smaller } from './picture.ts';

const choices = {
  theme: ['device', 'light', 'dark', 'contrast'],
  density: ['comfortable', 'normal', 'compact'],
  motion: ['device', 'full', 'reduced', 'none'],
  windowStyle: ['windows', 'single'],
  dockPosition: ['bottom', 'left', 'right'],
  arrangement: ['halves', 'thirds', 'quarters', 'main', 'own'],
  restore: ['everything', 'workspace', 'nothing'],
  connectionDetail: ['symbol', 'delay'],
  interrupting: ['errors', 'normal', 'everything'],
  preset: ['nova', 'editor', 'minimal'],
} as const;
export const lookPages = {
  look: ['theme', 'accent', 'background', 'density', 'textSize', 'motion', 'windowStyle', 'dockPosition', 'dockHides', 'arrangement', 'gap', 'restore', 'preset', 'connectionDetail'],
  messages: ['interrupting', 'quiet'],
} as const;
type Key = (typeof lookPages)['look' | 'messages'][number];

/** The desktop itself: it takes effect while one looks at it, and lives with the layout. */
export function LookPage({ page, marked }: { page: 'look' | 'messages'; marked?: string }) {
  const t = useT('settings');
  const l = useLook();
  const own = useStore(ownDevice);
  const all = () => {
    setLook({ ...defaultLook, picture: l.picture });
    notify({ tone: 'success', text: t('look.allDone'), undo: () => setLook(l) });
  };
  return (
    <div>
      {page === 'look' && (
        <div className="mb-2 flex flex-wrap items-center justify-between gap-x-6 gap-y-2 rounded-md bg-sunken px-3 py-2">
          <div className="min-w-0 flex-1 basis-64"><Switch label={t('look.device.name')} hint={t('look.device.about')} checked={own} onChange={setOwnDevice} /></div>
          <Button small disabledReason={lookChanged(l).length ? undefined : t('back.nothing')} onClick={all}>{t('look.all')}</Button>
        </div>
      )}
      {lookPages[page].map((k) => <One key={k} k={k} marked={marked === `look.${k}`} here={own && (deviceKeys as readonly string[]).includes(k)} />)}
      {page === 'look' && <PhonePart marked={marked} />}
    </div>
  );
}

function One({ k, marked, here }: { k: Key; marked: boolean; here: boolean }) {
  const t = useT('settings');
  const l = useLook();
  const name = t(`look.${k}.name`);
  const changed = JSON.stringify(l[k]) !== JSON.stringify(defaultLook[k]) || (k === 'arrangement' && l.arrangement === 'own');
  const text = (v: Look[Key]): string => {
    if (typeof v === 'boolean') return t(v ? 'on' : 'off');
    if (typeof v === 'number') return t(k === 'gap' ? 'unit.pixels' : 'unit.percent', { count: v });
    if (v === null) return t('off');
    return typeof v === 'object' ? t('look.quiet.value', v) : t(`look.${k}.${v || 'theme'}`);
  };
  const control = () => {
    switch (k) {
      case 'textSize': return <Size key={l.textSize} k="textSize" name={name} min={80} max={200} step={10} unit={t('units.percent')} />;
      case 'gap': return <Size key={l.gap} k="gap" name={name} min={0} max={24} step={2} unit={t('units.pixels')} />;
      case 'quiet': return <Quiet />;
      case 'accent': return <Accent name={name} />;
      case 'background': return <Background name={name} />;
      case 'dockHides': return <Switch label={t(l.dockHides ? 'on' : 'off')} checked={l.dockHides} onChange={(v) => setLook({ dockHides: v })} />;
      default: return <Select label={name} value={l[k] as string} options={choices[k].map((v) => ({ value: v as string, label: t(`look.${k}.${v}`) }))} onChange={(v) => setLook({ [k]: v })} />;
    }
  };
  return (
    <Line name={name} text={t(`look.${k}.about`)} marked={marked} badge={<>{changed && <Badge tone="info">{t('changed')}</Badge>}{here && <Badge>{t('look.device.badge')}</Badge>}</>} control={control()}>
      {k === 'accent' && <AccentNote />}
      {k === 'arrangement' && l.arrangement === 'own' && <Grid />}
      <div className="flex flex-wrap gap-x-4 text-small text-soft">
        <span>{t('start', { value: text(defaultLook[k]) })}</span>
        {changed && <LinkButton onClick={() => setLook({ [k]: defaultLook[k] })}>{t('put')}</LinkButton>}
      </div>
    </Line>
  );
}

const colours = { '': 'theme', '#2f6feb': 'blue', '#0f7b8a': 'teal', '#2e7d32': 'green', '#b45309': 'amber', '#c2410c': 'orange', '#be185d': 'pink', '#7c3aed': 'violet' } as const;

function Accent({ name }: { name: string }) {
  const t = useT('settings');
  const { accent } = useLook();
  const preset = Object.hasOwn(colours, accent);
  return (
    <div className="flex items-center gap-2">
      <Select label={name} value={preset ? accent : 'own'} onChange={(v) => setLook({ accent: v === 'own' ? '#5b6cff' : v })}
        options={[...Object.entries(colours).map(([value, k]) => ({ value, label: t(`look.accent.${k}`) })), { value: 'own', label: t('look.accent.own') }]} />
      {accent && <ColourInput label={t('look.accent.pick')} value={accent} onChange={(v) => setLook({ accent: v })} />}
    </div>
  );
}
function AccentNote() {
  const t = useT('settings');
  const { accent, theme } = useLook();
  const now = (document.documentElement.dataset['theme'] ?? 'light') as Theme;
  const a = accent && accentFor(accent, theme === 'device' ? now : theme);
  return a && !a.same ? <p className="flex items-center gap-2 text-small text-soft"><span aria-hidden className="size-4 shrink-0 rounded-full border border-edge" style={{ background: a.text }} />{t('look.accent.adapted')}</p> : null;
}

/** The picture goes to the server, so that every device shows it. */
function Background({ name }: { name: string }) {
  const t = useT('settings');
  const l = useLook();
  const [busy, setBusy] = useState(false);
  const [large, setLarge] = useState<File | null>(null);
  const send = async (f: Blob) => {
    setBusy(true);
    try {
      const { id } = await upload<{ id: string }>('desktop.picture.set', {}, f);
      setLook({ background: 'picture', picture: id });
      setLarge(null);
    } catch (e) {
      notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  const take = ([f]: File[]) => {
    if (!f) return;
    if (!pictureKinds.includes(f.type)) return void notify({ tone: 'warning', text: t('look.background.kind') });
    if (f.size > maxPicture) return setLarge(f);
    void send(f);
  };
  const shrink = async () => {
    setBusy(true);
    try {
      await send(await smaller(large!));
    } catch {
      notify({ tone: 'danger', text: t('look.background.unreadable') });
    } finally {
      setBusy(false);
    }
  };
  const remove = async () => {
    try {
      await wish('desktop.picture.remove');
      setLook({ background: 'chart', picture: '' });
    } catch (e) {
      notifyFault(e);
    }
  };
  return (
    <div className="flex max-w-72 flex-col gap-2">
      <Select label={name} value={l.background} onChange={(v: Look['background']) => setLook({ background: v })}
        options={(['chart', 'plain', 'picture'] as const).map((v) => ({ value: v, label: t(`look.background.${v}`), disabledReason: v === 'picture' && !l.picture ? t('look.background.first') : undefined }))} />
      <div className="flex flex-wrap gap-2">
        <FileButton accept={pictureKinds.join(',')} onFiles={take}>{t(busy ? 'look.background.sending' : 'look.background.upload')}</FileButton>
        {l.picture && <Button variant="quiet" onClick={() => void remove()}>{t('look.background.remove')}</Button>}
      </div>
      {large && <Notice tone="warning" title={t('look.background.large')} action={{ label: t('look.background.shrink'), run: shrink }} onClose={() => setLarge(null)}>{t('look.background.largeNext')}</Notice>}
    </div>
  );
}

function Grid() {
  const t = useT('settings');
  const { grid } = useLook();
  return (
    <div className="flex flex-wrap gap-4">
      {([['cols', 6], ['rows', 4]] as const).map(([k, max]) => (
        <div key={k} className="flex items-center gap-2"><span aria-hidden>{t(`look.grid.${k}`)}</span><Select small label={t(`look.grid.${k}`)} value={String(grid[k])} onChange={(v) => setLook({ grid: { ...grid, [k]: Number(v) } })} options={Array.from({ length: max }, (_, i) => ({ value: String(i + 1), label: String(i + 1) }))} /></div>
      ))}
    </div>
  );
}

/** Belongs to the device and not to the person (DSK-13). */
function PhonePart({ marked }: { marked?: string }) {
  const t = useT('settings');
  const p = useStore(phone);
  return (
    <section className="mt-4">
      <h3 className="px-3 text-small font-semibold text-soft">{t('look.phone')}</h3>
      <Line name={t('look.phoneStart.name')} text={t('look.phoneStart.about')} marked={marked === 'look.phoneStart'} control={<Select label={t('look.phoneStart.name')} value={p.start} onChange={(v: Phone['start']) => setPhone({ start: v })} options={(['overview', 'alerts', 'last'] as const).map((v) => ({ value: v, label: t(`look.phoneStart.${v}`) }))} />} />
      <Line name={t('look.keyRow.name')} text={t('look.keyRow.about')} marked={marked === 'look.keyRow'} control={<Switch label={t(p.keyRow ? 'on' : 'off')} checked={p.keyRow} onChange={(v) => setPhone({ keyRow: v })} />} />
    </section>
  );
}

function Size({ k, name, min, max, step, unit }: { k: 'textSize' | 'gap'; name: string; min: number; max: number; step: number; unit: string }) {
  const t = useT('settings');
  const l = useLook();
  const [draft, setDraft] = useState<number | null>(l[k]);
  const ok = (v: number | null): v is number => v !== null && v >= min && v <= max;
  return (
    <div>
      <NumberInput label={name} value={draft} min={min} max={max} step={step} unit={unit} onChange={(v) => { setDraft(v); if (ok(v)) setLook({ [k]: Math.round(v) }); }} />
      {!ok(draft) && <p role="alert" className="text-small text-danger">{t('dialog.whole', { min, max })}</p>}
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
