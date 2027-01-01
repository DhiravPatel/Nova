import { ArrowUp, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Choice, Code, Field, IconButton, NumberInput, Select, Switch, TextArea, TextInput } from '@/ui';
import type { Check, Health, Method, Plan, Style } from './types.ts';
import { langName } from './work.tsx';

const methods: Record<Style, Method[]> = { folder: ['automatic', 'commands'], static: ['automatic', 'commands', 'plain'], container: ['automatic', 'file', 'image'] };
export const below = (p: string) => !p || (!p.startsWith('/') && !p.split('/').some((x) => x === '..' || x === '.' || x === '') && !/[\u0000-\u001f]/.test(p));
const lines = (s: string) => s.split('\n').map((x) => x.trim().replace(/\/+$/, '')).filter(Boolean);
/** A name for a step that the server takes: small letters, digits and dashes. */
const idOf = (used: string[]) => { let n = used.length + 1; while (used.includes(`step-${n}`)) n++; return `step-${n}`; };

/** The plan as sentences: this version, these steps, this start. */
export function PlanWords({ plan: p }: { plan: Plan }) {
  const t = useT('dep');
  return (
    <div className="flex flex-col gap-2">
      <p>{t(`plan.style.${p.style}`)}{p.dir ? ` ${t('plan.dir', { dir: display(p.dir) })}` : ''}</p>
      {p.runtimes.length > 0 && <p>{t('plan.runtimes', { list: format.list(p.runtimes.map((r) => `${langName(r.lang)} ${r.version}`)) })}</p>}
      {p.method === 'image' && p.image && <p>{t('plan.image')} <Code>{display(p.image)}</Code></p>}
      {p.method === 'file' && p.file && <p>{t('plan.file')} <Code>{display(p.file)}</Code></p>}
      {p.steps.length > 0 ? (
        <div>
          <p>{t('plan.steps', { count: p.steps.length })}</p>
          <ol className="mt-1 flex list-decimal flex-col gap-1 pl-6">{p.steps.map((s) => <li key={s.id}>{s.title && `${display(s.title)}: `}<Code>{display(s.command)}</Code></li>)}</ol>
        </div>
      ) : p.method === 'plain' && <p>{t('plan.plain')}</p>}
      {p.style === 'static' ? <p>{t(p.output ? 'plan.output' : 'plan.outputAll', { folder: display(p.output ?? '') })} {t(p.single ? 'plan.single' : 'plan.pages')}</p>
        : p.start ? <p>{t('plan.start')} <Code>{display(p.start)}</Code></p> : p.style === 'container' && <p>{t('plan.startImage')}</p>}
      {p.style === 'container' && !!p.port && <p>{t('plan.port', { port: String(p.port) })}</p>}
      {p.kept.length > 0 && <p>{t('plan.kept', { count: p.kept.length, list: format.list(p.kept.map((k) => display(k.path))) })}</p>}
      {!!p.memoryMB && <p>{t('plan.memory', { size: format.bytes(p.memoryMB * 2 ** 20, { binary: true }) })}</p>}
    </div>
  );
}

/** What a check proves, as a sentence. */
export function CheckWords({ checks, health }: { checks: Check[]; health: Health }) {
  const t = useT('dep');
  return (
    <div>
      {checks.map((c, i) => (
        <p key={i}>{c.kind === 'port' ? t('checks.words.port') : c.kind === 'command' ? <>{t('checks.words.command')} <Code>{display(c.command ?? '')}</Code></> : t(c.word ? 'checks.words.word' : 'checks.words.address', { path: display(c.path ?? '/'), word: display(c.word ?? ''), status: c.status ? String(c.status) : t('checks.success') })}</p>
      ))}
      <p className="text-soft">{checks.length ? t('checks.words.row', { count: health.row, time: format.duration(health.withinSec * 1000) }) : t('checks.none')}</p>
    </div>
  );
}

/** Changes a plan. Whoever changes a step of the automatic way has a plan of their own from then on. */
export function PlanFields({ plan: p, onChange, engine }: { plan: Plan; onChange: (p: Plan) => void; engine: boolean }) {
  const t = useT('dep');
  const put = (more: Partial<Plan>) => onChange({ ...p, ...more });
  const steps = (list: Plan['steps']) => put({ steps: list, ...(p.style !== 'container' && { method: 'commands' as const }) });
  const step = (i: number, more: object) => steps(p.steps.map((s, n) => (n === i ? { ...s, ...more } : s)));
  const offers = methods[p.style].filter(() => p.style !== 'container' || engine);
  const program = p.style !== 'static';
  return (
    <div className="flex flex-col gap-4">
      {offers.length > 0 && <Field label={t('method.title')} required><Choice<Method> label={t('method.title')} value={p.method} onChange={(method) => put({ method, ...(method === 'plain' && { steps: [] }) })} options={offers.map((value) => ({ value, label: t(`method.${value}`), hint: t(`method.${value}Hint`) }))} /></Field>}
      {p.runtimes.map((r, i) => (
        <Field key={r.lang} label={t('plan.version', { lang: langName(r.lang) })} required check={() => (/^[0-9][0-9A-Za-z.+-]{0,40}$/.test(r.version) ? null : t('plan.versionWrong'))}>
          <TextInput mono value={r.version} onChange={(version) => put({ runtimes: p.runtimes.map((x, n) => (n === i ? { ...x, version: version.trim() } : x)) })} />
        </Field>
      ))}
      {p.style !== 'container' && p.method !== 'plain' && (
        <fieldset className="flex flex-col gap-3">
          <legend className="mb-1 font-semibold">{t('plan.stepsTitle')}</legend>
          {p.steps.map((s, i) => (
            <div key={s.id} className="flex items-end gap-1">
              <div className="min-w-0 flex-1"><Field label={t('plan.command', { n: i + 1, title: display(s.title) })} required><TextInput mono value={s.command} onChange={(command) => step(i, { command })} /></Field></div>
              <IconButton icon={ArrowUp} label={t('plan.up', { n: i + 1 })} disabledReason={i ? undefined : t('plan.first')} onClick={() => steps(p.steps.map((x, n) => (n === i - 1 ? s : n === i ? p.steps[i - 1]! : x)))} />
              <IconButton icon={Trash2} label={t('plan.removeStep', { n: i + 1 })} onClick={() => steps(p.steps.filter((_, n) => n !== i))} />
            </div>
          ))}
          {p.steps.length < 20 && <div><Button small icon={Plus} onClick={() => steps([...p.steps, { id: idOf(p.steps.map((s) => s.id)), title: '', command: '' }])}>{t('plan.addStep')}</Button></div>}
        </fieldset>
      )}
      {p.method === 'image' && <Field label={t('plan.imageName')} hint={t('plan.imageHint')} required check={() => (/\s/.test(p.image ?? '') ? t('plan.imageWrong') : null)}><TextInput mono value={p.image ?? ''} onChange={(v) => put({ image: v.trim() })} /></Field>}
      {p.method === 'file' && <Field label={t('plan.fileName')} hint={t('plan.fileHint')} required check={() => (below(p.file ?? '') ? null : t('plan.folderWrong'))}><TextInput mono value={p.file ?? ''} onChange={(file) => put({ file })} /></Field>}
      {program && <Field label={t('plan.startTitle')} hint={t(p.style === 'folder' ? 'plan.startHint' : 'plan.startHintImage')} required={p.style === 'folder'}><TextInput mono value={p.start ?? ''} onChange={(start) => put({ start })} /></Field>}
      {p.style === 'container' && <Field label={t('plan.portTitle')} hint={t('plan.portHint')} required check={() => (p.port && p.port >= 1 && p.port <= 65535 ? null : t('plan.portWrong'))}><NumberInput value={p.port ?? null} onChange={(v) => put({ port: v ?? undefined })} min={1} max={65535} /></Field>}
      {p.style === 'static' && (
        <>
          <Field label={t('plan.outputTitle')} hint={t('plan.outputHint')} check={() => (below(p.output ?? '') ? null : t('plan.folderWrong'))}><TextInput mono value={p.output ?? ''} onChange={(output) => put({ output })} /></Field>
          <Switch label={t('plan.singleTitle')} hint={t('plan.singleHint')} checked={!!p.single} onChange={(single) => put({ single })} />
          <ListField label={t('plan.assets')} hint={t('plan.assetsHint')} value={p.assets} onChange={(assets) => put({ assets })} check={(l) => (l.every(below) ? null : t('plan.folderWrong'))} />
        </>
      )}
      {program && <ListField label={t('plan.keptTitle')} hint={t(p.style === 'container' ? 'plan.keptHintImage' : 'plan.keptHint')} value={p.kept.map((k) => k.path)} onChange={(l) => put({ kept: l.map((path) => ({ path })) })}
        check={(l) => (l.every((x) => (p.style === 'container' ? x.startsWith('/') && x.length > 1 && below(x.slice(1)) : below(x))) ? null : t('plan.keptWrong'))} />}
      {program && <Field label={t('plan.memoryTitle')} hint={t('plan.memoryHint')} check={() => (p.memoryMB && p.memoryMB < 32 ? t('plan.memoryWrong') : null)}><NumberInput value={p.memoryMB || null} onChange={(v) => put({ memoryMB: v ?? 0 })} min={32} step={64} unit="MB" /></Field>}
      {p.method !== 'image' && p.method !== 'plain' && <Checkbox label={t('plan.store')} hint={t('plan.storeHint')} checked={p.store} onChange={(store) => put({ store })} />}
    </div>
  );
}

/** Several short values, one in each line. */
export function ListField({ label, hint, value, onChange, check }: { label: string; hint: string; value: string[]; onChange: (l: string[]) => void; check?: (l: string[]) => string | null }) {
  const [text, setText] = useTyped(value);
  return <Field label={label} hint={hint} check={() => check?.(lines(text)) ?? null}><TextArea mono rows={Math.min(6, Math.max(2, value.length + 1))} value={text} onChange={(v) => { setText(v); onChange(lines(v)); }} /></Field>;
}
/** Keeps the text as typed, unless the value changes from outside. */
function useTyped(value: string[]) {
  const [text, setText] = useState(value.join('\n'));
  return [lines(text).join('\n') === value.join('\n') ? text : value.join('\n'), setText] as const;
}

const path = /^\/[A-Za-z0-9._~/%?=&+,:@-]{0,300}$/;
/** The proofs of health (DEP-08). */
export function CheckFields({ checks, health, onChange }: { checks: Check[]; health: Health; onChange: (c: Check[], h: Health) => void }) {
  const t = useT('dep');
  const put = (i: number, more: Partial<Check>) => onChange(checks.map((c, n) => (n === i ? { ...c, ...more } : c)), health);
  return (
    <div className="flex flex-col gap-4">
      {checks.map((c, i) => (
        <fieldset key={i} className="flex flex-col gap-3 rounded-md border border-line p-3">
          <legend className="px-1 font-semibold">{t('checks.number', { n: i + 1 })}</legend>
          <div className="flex items-end gap-2">
            <div className="min-w-0 flex-1"><Field label={t('checks.kind')} required><Select value={c.kind} onChange={(kind) => put(i, { kind, path: kind === 'address' ? '/' : undefined, command: kind === 'command' ? '' : undefined, word: undefined, status: undefined })} options={(['address', 'port', 'command'] as const).map((value) => ({ value, label: t(`checks.${value}`) }))} /></Field></div>
            <IconButton icon={Trash2} label={t('checks.remove', { n: i + 1 })} onClick={() => onChange(checks.filter((_, n) => n !== i), health)} />
          </div>
          {c.kind === 'address' && (
            <>
              <Field label={t('checks.path')} hint={t('checks.pathHint')} required check={() => (path.test(c.path ?? '') ? null : t('checks.pathWrong'))}><TextInput mono value={c.path ?? ''} onChange={(v) => put(i, { path: v.trim() })} /></Field>
              <Field label={t('checks.word')} hint={t('checks.wordHint')}><TextInput value={c.word ?? ''} maxLength={200} onChange={(word) => put(i, { word: word || undefined })} /></Field>
              <Field label={t('checks.status')} hint={t('checks.statusHint')} check={() => (c.status && (c.status < 100 || c.status > 599) ? t('checks.statusWrong') : null)}><NumberInput value={c.status || null} onChange={(v) => put(i, { status: v ?? undefined })} min={100} max={599} /></Field>
            </>
          )}
          {c.kind === 'command' && <Field label={t('checks.commandTitle')} hint={t('checks.commandHint')} required><TextInput mono value={c.command ?? ''} onChange={(command) => put(i, { command })} /></Field>}
          <Field label={t('checks.seconds')} required check={() => within(t('checks.range', { from: 1, to: 60 }), c.seconds, 1, 60)}><NumberInput value={c.seconds || null} onChange={(v) => put(i, { seconds: v ?? 0 })} min={1} max={60} unit={t('unit.seconds')} /></Field>
        </fieldset>
      ))}
      {checks.length < 10 && <div><Button small icon={Plus} onClick={() => onChange([...checks, { kind: 'address', path: '/', seconds: 5 }], health)}>{t('checks.add')}</Button></div>}
      <Field label={t('checks.row')} hint={t('checks.rowHint')} required check={() => within(t('checks.range', { from: 1, to: 10 }), health.row, 1, 10)}><NumberInput value={health.row || null} onChange={(v) => onChange(checks, { ...health, row: v ?? 0 })} min={1} max={10} /></Field>
      <Field label={t('checks.within')} hint={t('checks.withinHint')} required check={() => within(t('checks.range', { from: 10, to: 900 }), health.withinSec, 10, 900)}><NumberInput value={health.withinSec || null} onChange={(v) => onChange(checks, { ...health, withinSec: v ?? 0 })} min={10} max={900} step={10} unit={t('unit.seconds')} /></Field>
    </div>
  );
}
export const within = (text: string, v: number, min: number, max: number) => (Number.isInteger(v) && v >= min && v <= max ? null : text);
