import { RotateCcw } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { isCancelled, notify, notifyFault, wish } from '@/sdk';
import { Badge, Button, Dialog, Disclosure, Field, FileButton, IconButton, Keys, Notice, NumberInput, SearchInput, Segmented, Select, Switch, TextInput } from '@/ui';
import { palette } from './palette.ts';
import { choices, groups, keyOf, limits, presets, start, translate, winner, type Command, type Key, type Style, type StyleOut } from './style.ts';
import { baseName, type Style as FileStyle } from './types.ts';

type Value = Style[Key];
const MAX_IMPORT = 1 << 20;

/** Every setting with its value, where it comes from and the way back to the start (EDT-15). Changes count at once. */
export function StyleDialog({ style, root, file, onStyle, onClose }: { style: StyleOut; root: string | null; file?: FileStyle; onStyle: (o: StyleOut) => void; onClose: () => void }) {
  const t = useT('edt');
  const [here, setHere] = useState(false);
  const [words, setWords] = useState('');
  const [brought, setBrought] = useState<{ taken: string[]; left: string[] } | null>(null);
  const [broken, setBroken] = useState(false);
  const save = async (values: Partial<Record<Key, Value | null>>) => {
    try {
      onStyle(await wish<StyleOut>('editor.style.save', { ...(root ? { path: root } : {}), here, values }));
      return true;
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
      return false;
    }
  };
  const bring = async (f: File) => {
    setBroken(false);
    setBrought(null);
    const r = f.size <= MAX_IMPORT ? translate(await f.text()) : null;
    if (!r || !(r.taken.length + r.left.length)) return setBroken(true);
    if (!r.taken.length || (await save(r.values as Partial<Record<Key, Value>>))) setBrought(r);
  };
  const layer = here ? style.here : style.mine;
  const given = (k: Key): Value => layer[k] ?? (here ? style.mine[k] : undefined) ?? start[k];
  const typed = words.toLowerCase().split(/\s+/).filter(Boolean);
  const found = (k: Key) => { const s = `${t(`style.${k}`)} ${t(`style.${k}-words`)} ${(choices[k] ?? []).map((c) => t(`style.${k}-${c}`)).join(' ')}`.toLowerCase(); return typed.every((w) => s.includes(w)); };
  const shown = groups.map(([g, keys]) => [g, keys.filter(found)] as const).filter(([, l]) => l.length);
  return (
    <Dialog open size="large" onClose={onClose} title={t('style.title')} description={t('style.about')}>
      <div className="flex flex-col gap-4">
        <div className="flex flex-wrap items-center gap-2">
          <div className="min-w-0 flex-1 basis-48"><SearchInput landmark={false} label={t('style.search')} value={words} onChange={setWords} /></div>
          {root && <Segmented label={t('style.scope')} value={here ? 'here' : 'me'} onChange={(v) => setHere(v === 'here')} options={[{ value: 'me', label: t('style.scope-me') }, { value: 'here', label: t('style.scope-here', { name: baseName(style.root ?? root) }) }]} />}
          <FileButton accept=".json,.jsonc,.sublime-settings" onFiles={(f) => f[0] && void bring(f[0])}>{t('style.import')}</FileButton>
        </div>
        {broken && <Notice tone="warning" title={t('style.notSettings')} onClose={() => setBroken(false)}>{t('style.notSettingsBody')}</Notice>}
        {brought && (
          <Notice tone={brought.left.length ? 'warning' : 'success'} title={brought.left.length ? t('style.left', { left: brought.left.length, all: brought.left.length + brought.taken.length }) : t('style.brought', { count: brought.taken.length })} onClose={() => setBrought(null)}>
            {brought.left.length > 0 && <Disclosure title={t('style.leftList')}><ul aria-label={t('style.leftList')} className="max-h-40 overflow-auto font-mono text-small">{brought.left.slice(0, 500).map((n) => <li key={n} className="[overflow-wrap:anywhere]">{n}</li>)}</ul></Disclosure>}
          </Notice>
        )}
        <Example style={Object.fromEntries((Object.keys(start) as Key[]).map((k) => [k, here ? winner(k, style, file).value : given(k)])) as unknown as Style} />
        {shown.map(([g, keys]) => (
          <section key={g} aria-label={t(`style.group-${g}`)} className="flex flex-col gap-3">
            <h3 className="font-semibold">{t(`style.group-${g}`)}</h3>
            {keys.map((k) => {
              const w = winner(k, style, file);
              return (
                <div key={k} className="flex items-start gap-2">
                  <div className="min-w-0 flex-1">
                    <Row k={k} value={given(k)} onChange={(v) => void save({ [k]: v })} />
                    <p className="mt-1 text-small text-soft">{t(`style.from-${w.from}`)}{w.from === 'project' && ` ${t('style.projectWins')}`}</p>
                  </div>
                  {layer[k] !== undefined && <IconButton small plain icon={RotateCcw} label={t('style.reset', { name: t(`style.${k}`) })} onClick={() => void save({ [k]: null })} />}
                </div>
              );
            })}
          </section>
        ))}
        {!shown.length && <p role="status" className="text-soft">{t('style.none')}</p>}
        <Disclosure title={t('style.keysList')}>
          <ul aria-label={t('style.keysList')} className="divide-y divide-line">
            {(Object.keys(presets.nova) as Command[]).map((c) => {
              const k = keyOf(c, given('keys') as Style['keys']);
              return <li key={c} className="flex flex-wrap items-center gap-2 py-1"><span className="min-w-0 flex-1">{t(`style.key-${c}`)}</span>{k.instead && <Badge>{t('style.taken')}</Badge>}<Keys keys={k.keys} /></li>;
            })}
          </ul>
        </Disclosure>
        {Object.keys(layer).length > 0 && <div><Button small variant="quiet" icon={RotateCcw} onClick={() => void save(Object.fromEntries((Object.keys(layer) as Key[]).map((k) => [k, null]))).then((ok) => ok && notify({ text: t('style.cleared'), undo: () => void save(layer as Partial<Record<Key, Value>>) }))}>{t('style.clear')}</Button></div>}
      </div>
    </Dialog>
  );
}

/** What is typed counts a moment after the last key, so that half a number is not kept. */
function useLater<V>(value: V, onChange: (v: V) => void): [V, (v: V) => void] {
  const [now, setNow] = useState(value);
  const wait = useRef<ReturnType<typeof setTimeout>>(undefined);
  const latest = useRef(onChange);
  latest.current = onChange;
  const key = JSON.stringify(value);
  useEffect(() => { setNow(JSON.parse(key) as V); }, [key]);
  useEffect(() => () => clearTimeout(wait.current), []);
  return [now, (v) => { setNow(v); clearTimeout(wait.current); wait.current = setTimeout(() => latest.current(v), 400); }];
}
function Row({ k, value, onChange }: { k: Key; value: Value; onChange: (v: Value) => void }) {
  const t = useT('edt');
  const label = t(`style.${k}`);
  const c = choices[k];
  if (c) return <Field label={label} required><Select value={value as string} onChange={(v) => onChange(v as Value)} options={c.map((v) => ({ value: v, label: t(`style.${k}-${v}`) }))} /></Field>;
  if (typeof value === 'boolean') return <Switch label={label} checked={value} onChange={onChange} />;
  if (k === 'rulers') return <Rulers value={value as number[]} onChange={onChange} />;
  if (typeof value === 'number') return <Number_ k={k} value={value} onChange={onChange} />;
  return <Font value={String(value)} onChange={onChange} />;
}
function Number_({ k, value, onChange }: { k: Key; value: number; onChange: (v: number) => void }) {
  const t = useT('edt');
  const [min, max, step] = limits[k]!;
  const ok = (v: number | null) => v !== null && v >= min && v <= max && (step < 1 || Number.isInteger(v));
  const [now, set] = useLater<number | null>(value, (v) => ok(v) && onChange(v!));
  return <Field label={t(`style.${k}`)} required hint={k === 'tabLimit' ? t('style.tabLimit-hint') : undefined} error={now !== null && !ok(now) ? t('style.range', { min, max }) : undefined}><NumberInput value={now} onChange={set} min={min} max={max} step={step} /></Field>;
}
const fontRule = /^[\p{L}\p{N} ,"'_-]{0,200}$/u;
function Font({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const t = useT('edt');
  const [now, set] = useLater(value, (v) => fontRule.test(v) && onChange(v.trim()));
  return <Field label={t('style.font')} hint={t('style.font-hint')} error={fontRule.test(now) ? undefined : t('style.font-wrong')}><TextInput value={now} onChange={set} /></Field>;
}
function Rulers({ value, onChange }: { value: number[]; onChange: (v: number[]) => void }) {
  const t = useT('edt');
  const parse = (s: string): number[] | null => { const l = s.split(/[\s,]+/).filter(Boolean).map(Number); return l.length <= 5 && l.every((n) => Number.isInteger(n) && n >= 1 && n <= 400) ? l : null; };
  const [now, set] = useLater(value.join(', '), (v) => { const l = parse(v); if (l) onChange(l); });
  return <Field label={t('style.rulers')} hint={t('style.rulers-hint')} error={parse(now) ? undefined : t('style.rulers-wrong')}><TextInput value={now} onChange={set} /></Field>;
}

const sample = ['function greet(name) {', '\tconst words = ["Hello", name];', '\treturn words.join(" ") + "!"; // one long line shows how wrapping looks', '}'];
/** A few lines that look as the text will look. */
function Example({ style: s }: { style: Style }) {
  const t = useT('edt');
  const c = palette(s.colours);
  const blank = (l: string) => { const x = s.insertSpaces ? l.replaceAll('\t', ' '.repeat(s.tabSize)) : l; return s.whitespace === 'none' ? x : s.whitespace === 'all' ? x.replaceAll(' ', '·').replaceAll('\t', '→\t') : x.replace(/^[ \t]+/, (b) => b.replaceAll(' ', '·').replaceAll('\t', '→\t')); };
  return (
    <figure aria-label={t('style.example')} className="overflow-hidden rounded-md border border-line bg-panel p-3 font-mono" style={{ fontFamily: s.font || undefined, fontSize: s.fontSize, lineHeight: s.lineHeight, letterSpacing: s.letterSpacing, tabSize: s.tabSize, ...(c ? { background: c.panel, color: c.ink } : {}) }}>
      {sample.map((l, i) => (
        <div key={i} className={`flex gap-3 ${s.wrap ? '' : 'whitespace-nowrap'}`}>
          {s.lineNumbers !== 'off' && <span aria-hidden className="w-6 shrink-0 text-end opacity-70">{s.lineNumbers === 'relative' ? (i === 1 ? 2 : Math.abs(i - 1)) : i + 1}</span>}
          <code className={`min-w-0 bg-transparent ${s.wrap ? 'whitespace-pre-wrap' : 'whitespace-pre'}`}>{blank(l)}</code>
        </div>
      ))}
    </figure>
  );
}
