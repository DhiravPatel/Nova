import { Check, ChevronDown, Eye, EyeOff, Search, Upload, X, type LucideIcon } from 'lucide-react';
import { Checkbox as RC, Popover as P, RadioGroup as RG, Select as S, Switch as SW } from 'radix-ui';
import { createContext, useContext, useEffect, useId, useMemo, useRef, useState, type FormEvent, type KeyboardEvent, type ReactNode, type Ref } from 'react';
import type { Fault } from '@/sdk/fault.ts';
import { format } from '@/sdk/format.ts';
import { cx, useCore } from './base.ts';
import { Button, IconButton } from './button.tsx';
import { FaultNotice } from './states.tsx';

interface FieldInfo {
  id: string;
  describedBy?: string;
  invalid: boolean;
  required: boolean;
  empty(e: boolean): void;
}
const FieldContext = createContext<FieldInfo | null>(null);
interface Entry {
  problem(): string | null;
  id: string;
}
const FormContext = createContext<{ add(e: Entry): () => void; tried: boolean } | null>(null);

/**
 * A form that never switches its main button off. Pressed too early, it leads to
 * the first open field. What was typed stays after a fault.
 */
export function Form({ onSubmit, submit, busy, fault, onCancel, cancel, danger, disabledReason, children }: {
  onSubmit: () => unknown;
  /** Verb and object. */
  submit: string;
  busy?: boolean;
  fault?: Fault | null;
  onCancel?: () => void;
  cancel?: string;
  danger?: boolean;
  /** Why it cannot be sent at all, whatever is typed. */
  disabledReason?: string;
  children: ReactNode;
}) {
  const c = useCore();
  const fields = useRef(new Set<Entry>());
  const box = useRef<HTMLFormElement>(null);
  const [tried, setTried] = useState(false);
  const ctx = useMemo(() => ({ tried, add: (e: Entry) => { fields.current.add(e); return () => fields.current.delete(e); } }), [tried]);
  const send = (e: FormEvent) => {
    e.preventDefault();
    if (busy || disabledReason) return;
    const open = new Set([...fields.current].filter((f) => f.problem()).map((f) => f.id));
    if (!open.size) return void onSubmit();
    setTried(true);
    for (const el of box.current!.querySelectorAll<HTMLElement>('[id]')) if (open.has(el.id)) return el.focus();
  };
  return (
    <FormContext value={ctx}>
      <form ref={box} onSubmit={send} noValidate className="flex flex-col gap-4"
        onKeyDown={(e) => e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !danger && box.current?.requestSubmit()}>
        {children}
        {fault && <FaultNotice fault={fault} />}
        <div className="flex flex-wrap justify-end gap-2 pt-2">
          {onCancel && <Button variant="quiet" onClick={onCancel}>{cancel ?? c('cancel')}</Button>}
          <Button submit variant={danger ? 'danger' : 'primary'} busy={busy} disabledReason={disabledReason}>{submit}</Button>
        </div>
      </form>
    </FormContext>
  );
}

let pressed = false;
if (typeof window !== 'undefined') {
  window.addEventListener('mousedown', () => { pressed = true; }, true);
  for (const e of ['mouseup', 'dragend']) window.addEventListener(e, () => { pressed = false; }, true);
}

/** Runs fn once no mouse button is held. A field is left while the button goes
 *  down; a text that appears then moves the page, and the click is lost. */
function afterPress(fn: () => void) {
  if (!pressed) return fn();
  const go = () => {
    window.removeEventListener('mouseup', go, true);
    window.removeEventListener('dragend', go, true);
    setTimeout(fn); // after the click
  };
  window.addEventListener('mouseup', go, true);
  window.addEventListener('dragend', go, true);
}

/** Label above, example below, problem when the field is left. */
export function Field({ label, hint, error, check, required, children }: {
  label: string;
  /** An example or an explanation. */
  hint?: ReactNode;
  /** Problem found by the server. */
  error?: string | null;
  /** Problem found here; return null if all is well. */
  check?: () => string | null | undefined;
  required?: boolean;
  children: ReactNode;
}) {
  const c = useCore();
  const id = useId();
  const form = useContext(FormContext);
  const [left, setLeft] = useState(false);
  const [empty, setEmpty] = useState(false);
  const own = check?.() || (required && empty ? c('field.needed') : null);
  const latest = useRef(own);
  latest.current = own;
  const add = form?.add;
  useEffect(() => add?.({ id, problem: () => latest.current }), [add, id]);
  const problem = error || (left || form?.tried ? own : null);
  const info: FieldInfo = { id, describedBy: cx(problem && `${id}-p`, !!hint && `${id}-h`) || undefined, invalid: !!problem, required: !!required, empty: setEmpty };
  return (
    <div className="flex flex-col gap-1" onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && afterPress(() => setLeft(true))}>
      <label htmlFor={id} className="font-semibold">{label}{!required && <span className="font-normal text-soft"> {c('field.optional')}</span>}</label>
      <FieldContext value={info}>{children}</FieldContext>
      {problem && <p id={`${id}-p`} role="alert" className="text-small text-danger">{problem}</p>}
      {hint && <div id={`${id}-h`} className="text-small text-soft">{hint}</div>}
    </div>
  );
}

/** Connects a control with the Field around it. */
function useField(empty: boolean, label?: string) {
  const f = useContext(FieldContext);
  const tell = f?.empty;
  useEffect(() => tell?.(empty), [tell, empty]);
  return { id: f?.id, 'aria-describedby': f?.describedBy, 'aria-invalid': f?.invalid || undefined, 'aria-required': f?.required || undefined, 'aria-label': f ? undefined : label };
}

const box = 'h-control w-full min-w-0 rounded-md border border-edge bg-raised px-2 text-ink aria-invalid:border-danger aria-invalid:border-2 touch:text-read';

interface TextBase {
  value: string;
  onChange: (v: string) => void;
  /** Needed outside of a Field. */
  label?: string;
  autoFocus?: boolean;
  autoComplete?: string;
  maxLength?: number;
  readOnly?: boolean;
  onEnter?: () => void;
  ref?: Ref<HTMLInputElement>;
}
export interface TextInputProps extends TextBase {
  type?: 'text' | 'email' | 'url' | 'tel' | 'date';
  /** Equal widths, for paths, names and commands. Also switches off corrections. */
  mono?: boolean;
  inputMode?: 'text' | 'numeric' | 'decimal' | 'url' | 'email';
}

const enter = (fn?: () => void) => (e: KeyboardEvent) => {
  if (fn && e.key === 'Enter' && !e.nativeEvent.isComposing) {
    e.preventDefault();
    fn();
  }
};

export function TextInput({ value, onChange, label, mono, onEnter, type = 'text', ...rest }: TextInputProps) {
  const f = useField(value.trim() === '', label);
  return <input {...rest} {...f} type={type} value={value} onChange={(e) => onChange(e.target.value)} onKeyDown={enter(onEnter)} spellCheck={mono ? false : undefined} autoCapitalize={mono ? 'none' : undefined} autoCorrect={mono ? 'off' : undefined} className={cx(box, mono && 'font-mono')} />;
}

/** Can be pasted and shown. */
export function PasswordInput({ value, onChange, label, onEnter, autoComplete = 'current-password', ...rest }: TextBase) {
  const c = useCore();
  const [shown, setShown] = useState(false);
  const f = useField(value === '', label);
  return (
    <div className="relative">
      <input {...rest} {...f} type={shown ? 'text' : 'password'} autoComplete={autoComplete} value={value} onChange={(e) => onChange(e.target.value)} onKeyDown={enter(onEnter)} spellCheck={false} autoCapitalize="none" className={cx(box, 'pr-10', shown && 'font-mono')} />
      <IconButton icon={shown ? EyeOff : Eye} label={shown ? c('field.hide') : c('field.show')} onClick={() => setShown(!shown)} className="absolute inset-y-0 right-0" />
    </div>
  );
}

/** Text while typing, a number when it is one; null while it is empty or not a number. */
export function NumberInput({ value, onChange, label, min, max, step = 1, unit, autoFocus }: { value: number | null; onChange: (v: number | null) => void; label?: string; min?: number; max?: number; step?: number; unit?: string; autoFocus?: boolean }) {
  // The sign before the broken part follows the person; both signs can be typed.
  const write = (v: number | null) => (v === null ? '' : String(v).replace('.', format.point()));
  const [text, setText] = useState(write(value));
  const parsed = (t: string) => (t.trim() === '' || Number.isNaN(Number(t.replace(',', '.'))) ? null : Number(t.replace(',', '.')));
  const f = useField(value === null, label);
  const shown = parsed(text) === value ? text : value === null ? text : write(value);
  const put = (t: string) => {
    setText(t);
    onChange(parsed(t));
  };
  const move = (by: number) => put(String(Math.min(max ?? Infinity, Math.max(min ?? -Infinity, Number(((value ?? min ?? 0) + by).toFixed(6))))));
  return (
    <div className="flex items-center gap-2">
      <input {...f} autoFocus={autoFocus} role="spinbutton" aria-valuenow={value ?? undefined} aria-valuemin={min} aria-valuemax={max} inputMode="decimal" value={shown} onChange={(e) => put(e.target.value)}
        onKeyDown={(e) => {
          if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
          e.preventDefault();
          move(e.key === 'ArrowUp' ? step : -step);
        }}
        className={cx(box, 'max-w-32 tabular-nums')} />
      {unit && <span className="text-soft">{unit}</span>}
    </div>
  );
}

export function TextArea({ value, onChange, label, rows = 4, mono, autoFocus }: { value: string; onChange: (v: string) => void; label?: string; rows?: number; mono?: boolean; autoFocus?: boolean }) {
  const f = useField(value.trim() === '', label);
  return <textarea {...f} autoFocus={autoFocus} rows={rows} value={value} onChange={(e) => onChange(e.target.value)} spellCheck={mono ? false : undefined} className={cx(box, 'h-auto resize-y py-1.5', mono && 'font-mono')} />;
}

export interface Option<V extends string = string> {
  value: V;
  label: string;
  hint?: string;
  icon?: LucideIcon;
  /** Select only: shown greyed out, with this reason in the place of the hint. */
  disabledReason?: string;
}

// The menu keeps the empty value for itself, so a choice with it needs a stand-in.
const NONE = '*none*';

/** One of a few known values. With more than about twelve use Combobox. */
export function Select<V extends string>({ value, onChange, options, label, small }: { value: V; onChange: (v: V) => void; options: Option<V>[]; label?: string; small?: boolean }) {
  const chosen = options.some((o) => o.value === value);
  const f = useField(!chosen, label);
  return (
    <S.Root value={chosen && value === '' ? NONE : value} onValueChange={(v) => onChange((v === NONE ? '' : v) as V)}>
      <S.Trigger {...f} className={cx(box, 'inline-flex items-center justify-between gap-2 text-start', small && 'w-auto!')}>
        <span className="truncate"><S.Value /></span><S.Icon><ChevronDown size={16} aria-hidden className="text-soft" /></S.Icon>
      </S.Trigger>
      <S.Portal>
        <S.Content position="popper" sideOffset={4} collisionPadding={8} className="drop z-(--z-menu) max-h-(--radix-select-content-available-height) min-w-(--radix-select-trigger-width) rounded-md bg-raised p-1 shadow-layer">
          <S.Viewport>
            {options.map((o) => (
              <S.Item key={o.value} value={o.value || NONE} disabled={!!o.disabledReason} className="flex min-h-8 items-center gap-2 rounded-sm px-2 py-1 outline-none select-none data-highlighted:bg-hover touch:min-h-11">
                <span className="w-4"><S.ItemIndicator><Check size={16} aria-hidden /></S.ItemIndicator></span>
                <span className={cx(o.disabledReason && 'text-soft')}><S.ItemText>{o.label}</S.ItemText>{(o.disabledReason || o.hint) && <span className="block text-small text-soft">{o.disabledReason || o.hint}</span>}</span>
              </S.Item>
            ))}
          </S.Viewport>
        </S.Content>
      </S.Portal>
    </S.Root>
  );
}

/** Free text with suggestions from the server: existing names, free ports, folders. */
export function Combobox({ value, onChange, options, label, mono, autoFocus, strict }: {
  value: string; onChange: (v: string) => void; options: Option[]; label?: string; mono?: boolean; autoFocus?: boolean;
  /** Only values of the list count; anything else is reported by the field. */
  strict?: boolean;
}) {
  const c = useCore();
  const list = useId();
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState(false);
  const [active, setActive] = useState(-1);
  const f = useField(strict ? !options.some((o) => o.value === value) : value.trim() === '', label);
  const words = value.toLowerCase();
  // A value of the list is shown by its name, but an emptied field stays empty while somebody types.
  const named = strict && !(typed && value === '') ? options.find((o) => o.value === value)?.label : undefined;
  const shown = (typed ? options.filter((o) => `${o.value} ${o.label}`.toLowerCase().includes(words)) : options).slice(0, 200);
  const pick = (o: Option) => {
    onChange(o.value);
    setOpen(false);
    setTyped(false);
    setActive(-1);
  };
  useEffect(() => {
    if (open && active >= 0) document.getElementById(`${list}-${active}`)?.scrollIntoView({ block: 'nearest' });
  }, [open, active, list]);
  return (
    <P.Root open={open && shown.length > 0} onOpenChange={setOpen}>
      <P.Anchor asChild>
        <div className="relative">
          <input {...f} autoFocus={autoFocus} role="combobox" aria-expanded={open && shown.length > 0} aria-controls={list} aria-autocomplete="list" aria-activedescendant={open && active >= 0 ? `${list}-${active}` : undefined}
            autoComplete="off" spellCheck={false} value={named ?? value} className={cx(box, 'pr-8', mono && 'font-mono')}
            onChange={(e) => { const x = e.target.value; onChange((strict ? options.find((o) => o.label.toLowerCase() === x.toLowerCase())?.value : undefined) ?? x); setTyped(true); setOpen(true); setActive(-1); }}
            onClick={() => setOpen(true)}
            onBlur={() => { setOpen(false); setTyped(false); }}
            onKeyDown={(e) => {
              if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
                e.preventDefault();
                setOpen(true);
                setActive((a) => (a + (e.key === 'ArrowDown' ? 1 : a < 0 ? 0 : -1) + shown.length) % Math.max(1, shown.length));
              } else if (e.key === 'Enter' && open && shown[active]) {
                e.preventDefault();
                pick(shown[active]);
              } else if (e.key === 'Escape' && open) {
                e.preventDefault();
                e.stopPropagation();
                setOpen(false);
              }
            }} />
          <ChevronDown size={16} aria-hidden className="pointer-events-none absolute top-1/2 right-2 -translate-y-1/2 text-soft" />
        </div>
      </P.Anchor>
      <P.Portal>
        <P.Content onOpenAutoFocus={(e) => e.preventDefault()} onCloseAutoFocus={(e) => e.preventDefault()} role="presentation" sideOffset={4} collisionPadding={8}
          className="z-(--z-menu) max-h-64 w-(--radix-popover-trigger-width) overflow-y-auto rounded-md bg-raised p-1 shadow-layer">
          <ul role="listbox" id={list} aria-label={label ?? c('field.suggestions')}>
            {shown.map((o, i) => (
              <li key={o.value} id={`${list}-${i}`} role="option" aria-selected={o.value === value} onPointerDown={(e) => e.preventDefault()} onClick={() => pick(o)} onPointerMove={() => setActive(i)}
                className={cx('flex min-h-8 flex-col justify-center rounded-sm px-2 py-1 touch:min-h-11', i === active && 'bg-hover', mono && 'font-mono')}>
                <span className="truncate">{o.label}</span>{o.hint && <span className="font-sans text-small text-soft">{o.hint}</span>}
              </li>
            ))}
          </ul>
        </P.Content>
      </P.Portal>
    </P.Root>
  );
}

export function Checkbox({ checked, onChange, label, hint, bare }: {
  checked: boolean | 'mixed'; onChange: (v: boolean) => void; label: string; hint?: string;
  /** Without a visible word, for tables. */
  bare?: boolean;
}) {
  const id = useId();
  const mark = (
    <RC.Root id={id} checked={checked === 'mixed' ? 'indeterminate' : checked} onCheckedChange={(v) => onChange(v === true)} aria-label={bare ? label : undefined} aria-describedby={hint ? `${id}-h` : undefined}
      className="mt-px flex size-[1.125rem] shrink-0 items-center justify-center rounded-sm border border-edge bg-raised data-[state=checked]:border-accent data-[state=checked]:bg-accent data-[state=indeterminate]:border-accent">
      <RC.Indicator>{checked === 'mixed' ? <span className="block h-0.5 w-2.5 bg-accent" /> : <Check size={14} strokeWidth={3} aria-hidden className="text-on-accent" />}</RC.Indicator>
    </RC.Root>
  );
  if (bare) return mark;
  return (
    <div className="flex min-h-6 gap-2 touch:min-h-11 touch:items-center">
      {mark}
      <div><label htmlFor={id}>{label}</label>{hint && <p id={`${id}-h`} className="text-small text-soft">{hint}</p>}</div>
    </div>
  );
}

/** Takes effect at once, unlike a Checkbox in a form. */
export function Switch({ checked, onChange, label, hint }: { checked: boolean; onChange: (v: boolean) => void; label: string; hint?: string }) {
  const id = useId();
  return (
    <div className="flex min-h-8 items-center justify-between gap-4 touch:min-h-11">
      <div><label htmlFor={id}>{label}</label>{hint && <p id={`${id}-h`} className="text-small text-soft">{hint}</p>}</div>
      <SW.Root id={id} checked={checked} onCheckedChange={onChange} aria-describedby={hint ? `${id}-h` : undefined} className="relative h-6 w-10 shrink-0 rounded-full border border-edge bg-hover data-[state=checked]:border-accent data-[state=checked]:bg-accent">
        <SW.Thumb className="block size-4 translate-x-[3px] rounded-full bg-edge transition-transform data-[state=checked]:translate-x-[19px] data-[state=checked]:bg-on-accent" />
      </SW.Root>
    </div>
  );
}

/** One of a few choices that need an explanation. */
export function Choice<V extends string>({ value, onChange, options, label }: { value: V; onChange: (v: V) => void; options: Option<V>[]; label: string }) {
  const id = useId();
  const f = useField(!value, label);
  return (
    <RG.Root id={f.id} aria-label={label} value={value} onValueChange={(v) => onChange(v as V)} className="flex flex-col gap-2">
      {options.map(({ icon: Icon, ...o }) => (
        <div key={o.value} className={cx('relative flex items-start gap-3 rounded-md border p-3', o.value === value ? 'border-accent bg-tint' : 'border-line hover:border-edge')}>
          <RG.Item id={`${id}-${o.value}`} value={o.value} aria-describedby={o.hint ? `${id}-${o.value}-h` : undefined} className="mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-full border border-edge bg-raised after:absolute after:inset-0 data-[state=checked]:border-accent">
            <RG.Indicator className="size-2 rounded-full bg-accent" />
          </RG.Item>
          {Icon && <Icon size={18} aria-hidden className="text-soft" />}
          <div className="min-w-0"><label htmlFor={`${id}-${o.value}`} className="font-semibold">{o.label}</label>{o.hint && <p id={`${id}-${o.value}-h`} className="text-soft">{o.hint}</p>}</div>
        </div>
      ))}
    </RG.Root>
  );
}

/** Two to five short choices side by side. */
export function Segmented<V extends string>({ value, onChange, options, label }: { value: V; onChange: (v: V) => void; options: Option<V>[]; label: string }) {
  const f = useField(false, label);
  return (
    <RG.Root id={f.id} aria-label={label} orientation="horizontal" value={value} onValueChange={(v) => onChange(v as V)} className="inline-flex max-w-full gap-0.5 self-start overflow-x-auto rounded-md border border-line bg-sunken p-0.5">
      {options.map(({ icon: Icon, ...o }) => (
        <RG.Item key={o.value} value={o.value} data-inset-focus="" className="flex min-h-6 items-center gap-1.5 rounded-sm px-2.5 text-soft whitespace-nowrap hover:text-ink data-[state=checked]:bg-raised data-[state=checked]:font-semibold data-[state=checked]:text-ink data-[state=checked]:shadow-[0_0_0_1px_var(--edge)] touch:min-h-10">
          {Icon && <Icon size={15} aria-hidden />}{o.label}
        </RG.Item>
      ))}
    </RG.Root>
  );
}

/** Reports the text after a short pause in typing. Only the first search of a window is a landmark. */
export function SearchInput({ value, onChange, label, autoFocus, delayMs = 150, landmark = true, ref }: { value: string; onChange: (v: string) => void; label: string; autoFocus?: boolean; delayMs?: number; landmark?: boolean; ref?: Ref<HTMLInputElement> }) {
  const c = useCore();
  const [text, setText] = useState(value);
  const sent = useRef(value);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => {
    // Changed from outside, for example by "Show everything".
    if (value !== sent.current) setText((sent.current = value));
  }, [value]);
  useEffect(() => () => clearTimeout(timer.current), []);
  const put = (v: string, now = false) => {
    setText(v);
    clearTimeout(timer.current);
    const go = () => onChange((sent.current = v));
    if (now) go();
    else timer.current = setTimeout(go, delayMs);
  };
  return (
    <div role={landmark ? 'search' : undefined} className="relative w-56 max-w-full min-w-24 shrink">
      <Search size={15} aria-hidden className="pointer-events-none absolute top-1/2 left-2 -translate-y-1/2 text-soft" />
      <input ref={ref} type="text" inputMode="search" enterKeyHint="search" aria-label={label} placeholder={label} autoFocus={autoFocus} autoComplete="off" spellCheck={false} value={text}
        onChange={(e) => put(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Escape' && text) {
            e.stopPropagation();
            e.preventDefault();
            put('', true);
          }
        }}
        className={cx(box, 'pr-8 pl-7 placeholder:text-soft')} />
      {text && <IconButton small icon={X} label={c('field.clear')} onClick={() => put('', true)} className="absolute top-1/2 right-1 -translate-y-1/2" />}
    </div>
  );
}

/** Any colour, chosen with the means of the device. */
export const ColourInput = ({ value, onChange, label }: { value: string; onChange: (v: string) => void; label: string }) => (
  <input type="color" aria-label={label} value={value} onChange={(e) => onChange(e.target.value.toLowerCase())} className="h-8 w-11 shrink-0 rounded-md border border-edge bg-raised p-0.5 touch:h-11" />
);

/** Lets the person choose files from their device. */
export function FileButton({ onFiles, multiple, folder, accept, children, variant }: { onFiles: (f: File[]) => void; multiple?: boolean; folder?: boolean; accept?: string; children: ReactNode; variant?: 'primary' | 'normal' | 'quiet' }) {
  const input = useRef<HTMLInputElement>(null);
  return (
    <>
      <input ref={input} type="file" hidden multiple={multiple || folder} accept={accept} {...(folder ? { webkitdirectory: '' } : {})}
        onChange={(e) => {
          const f = [...(e.target.files ?? [])];
          e.target.value = '';
          if (f.length) onFiles(f);
        }} />
      <Button icon={Upload} variant={variant} onClick={() => input.current?.click()}>{children}</Button>
    </>
  );
}
