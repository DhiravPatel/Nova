import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useMe, useWindow } from '@/sdk';
import { Badge, Button, Combobox, Dialog, Field, Form, KeyValue, LinkButton, Notice, NumberInput, Select, State, Switch, TextArea, TextInput } from '@/ui';
import type { SetIn, SetOut, Setting, Value } from './types.ts';
import { about, listOf, say, who } from './words.ts';

/** One choice with its explanation. A marked one was looked for. */
export function Line({ name, text, badge, marked, control, children }: { name: string; text: ReactNode; badge?: ReactNode; marked?: boolean; control: ReactNode; children?: ReactNode }) {
  const at = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!marked) return;
    at.current?.scrollIntoView?.({ block: 'center' });
    at.current?.focus({ preventScroll: true });
  }, [marked]);
  return (
    <div ref={at} role="group" aria-label={name} tabIndex={marked ? -1 : undefined} className={`flex flex-col gap-2 border-b border-line px-3 py-4 last:border-0 ${marked ? 'rounded-md bg-tint' : ''}`}>
      <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-2">
        <div className="min-w-0 flex-1 basis-64">
          <h3 className="flex flex-wrap items-center gap-2 font-semibold">{name}{badge}</h3>
          <p className="max-w-prose text-soft">{text}</p>
        </div>
        <div className="max-w-full min-w-40">{control}</div>
      </div>
      {children}
    </div>
  );
}

/** Changes a personal setting or a light one at once, with a way back. */
export function useSet(s: Setting) {
  const t = useT('settings');
  const action = s.personal ? 'settings.personal.set' : 'settings.server.adjust';
  return useAction<SetIn, SetOut>(action, {
    invalidate: ['settings.*'],
    done: (out, i) => (i.value === null ? t('putDone', { name: s.name, value: say(t, s, out.value) }) : t('saved', { name: s.name, value: say(t, s, out.value) })),
    undo: (out) => ({ action, input: { key: s.key, value: out.before } }),
  });
}

export function Row({ s, marked }: { s: Setting; marked?: boolean }) {
  const t = useT('settings');
  const me = useMe();
  const { setParams } = useWindow();
  const set = useSet(s);
  const [open, setOpen] = useState<{ value: Value } | null>(null);
  const direct = s.mayChange && s.light;
  const put = (v: Value) => void set.run({ key: s.key, value: v, expect: s.value ?? null });
  const mine = !!s.by && s.by === me.person.name;
  return (
    <Line name={s.name} text={about(t, s)} marked={marked} badge={s.changed && !s.hidden && <Badge tone="info">{t('changed')}</Badge>}
      control={!s.mayChange ? <State tone="blocked">{s.hidden ? t('hidden') : say(t, s, s.value)}</State>
        : direct ? <Direct s={s} busy={set.busy} onSet={put} />
          : <div className="flex flex-wrap items-center gap-3 @min-[560px]:justify-end"><span className="font-semibold [overflow-wrap:anywhere]">{say(t, s, s.value)}</span><Button small aria-label={t('change', { name: s.name })} onClick={() => setOpen({ value: s.value ?? null })}>{t('changeShort')}</Button></div>}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-small text-soft">
        {!s.hidden && <span className="[overflow-wrap:anywhere]">{t('start', { value: say(t, s, s.default) })}</span>}
        {s.at && !mine && <span>{s.by === undefined ? t('byNova', { ago: format.ago(s.at) }) : t('by', { name: who(t, s.by), ago: format.ago(s.at) })}</span>}
        {!s.mayChange && !s.hidden && <span>{t('locked')}</span>}
        {s.mayChange && s.changed && <LinkButton onClick={() => (direct ? put(null) : setOpen({ value: s.default }))}>{t('put')}</LinkButton>}
        {s.mayChange && s.at && <LinkButton onClick={() => setParams({ group: 'history', key: s.key, scope: s.personal ? 'own' : 'server', search: undefined })}>{t('history')}</LinkButton>}
      </div>
      {open && <ChangeDialog s={s} first={open.value} onClose={() => setOpen(null)} />}
    </Line>
  );
}

/** The control for the kind of a setting. */
function Control({ s, value, onChange, label }: { s: Setting; value: Value; onChange: (v: Value) => void; label?: string }) {
  const t = useT('settings');
  if (s.kind === 'int') return <NumberInput label={label} value={typeof value === 'number' ? value : null} min={s.min} max={s.max} unit={t.has(`units.${s.unit}`) ? t(`units.${s.unit}`) : undefined} onChange={onChange} />;
  const list = listOf(t, s.key);
  if (list) return <div className="w-64 max-w-full"><Combobox strict label={label} value={String(value ?? '')} options={list} onChange={onChange} /></div>;
  if (s.kind === 'text') return <TextInput label={label} value={String(value ?? '')} onChange={onChange} />;
  const options = s.kind === 'bool' ? ['true', 'false'].map((v) => ({ value: v, label: t(v === 'true' ? 'on' : 'off') })) : (s.options ?? []).map((v) => ({ value: v, label: say(t, s, v) }));
  return <Select label={label} value={String(value)} options={options} onChange={(v) => onChange(s.kind === 'bool' ? v === 'true' : v)} />;
}

/** What is wrong with a value, or null. The server checks the same again. */
export function problem(t: ReturnType<typeof useT>, s: Setting, v: Value): string | null {
  if (s.kind === 'int' && (typeof v !== 'number' || !Number.isInteger(v) || v < (s.min ?? 0) || v > (s.max ?? Infinity))) return t('dialog.whole', { min: s.min ?? 0, max: s.max ?? 0 });
  if (s.kind === 'text' && listOf(t, s.key)?.every((o) => o.value !== (v ?? ''))) return t('region.choose');
  return null;
}

/** Switches and lists act at once; numbers and texts wait for "Save", because every key would be a change. */
function Direct({ s, busy, onSet }: { s: Setting; busy: boolean; onSet: (v: Value) => void }) {
  const t = useT('settings');
  const [draft, setDraft] = useState<Value>(s.value ?? null);
  const [seen, setSeen] = useState(s.value);
  if (seen !== s.value) {
    setSeen(s.value);
    setDraft(s.value ?? null);
  }
  if (s.kind === 'bool') return <Switch label={t(s.value ? 'on' : 'off')} checked={s.value === true} onChange={onSet} />;
  if (s.kind === 'choice') return <Control s={s} label={s.name} value={s.value ?? null} onChange={onSet} />;
  const wrong = problem(t, s, draft);
  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap items-center gap-2">
        <Control s={s} label={s.name} value={draft} onChange={setDraft} />
        {draft !== s.value && <Button busy={busy} disabledReason={wrong ?? undefined} onClick={() => onSet(draft)}>{t('save')}</Button>}
      </div>
      {draft !== s.value && wrong && <p role="alert" className="text-small text-danger">{wrong}</p>}
    </div>
  );
}

/** An important setting: what it was, what it becomes, whom it concerns, and why. */
export function ChangeDialog({ s, first, onClose }: { s: Setting; first: Value; onClose: () => void }) {
  const t = useT('settings');
  const [value, setValue] = useState<Value>(first);
  const [reason, setReason] = useState('');
  // The value on the screen when the dialog was opened: a change by somebody else is shown, not overwritten.
  const [expect, setExpect] = useState<Value>(s.value ?? null);
  const undo = useAction<SetIn, SetOut>('settings.server.set', { invalidate: ['settings.*'], ask: (i) => words(i.value) });
  const words = (v: Value) => {
    const to = say(t, s, v ?? s.default), from = say(t, s, s.value);
    return { title: t('dialog.ask', { name: s.name }), body: t('dialog.body', { old: from, new: to }), verb: t('dialog.save'), keep: t('dialog.keep', { old: from }) };
  };
  const set = useAction<SetIn, SetOut>('settings.server.set', {
    invalidate: ['settings.*'], faults: 'inline', onDone: onClose,
    ask: (i) => words(i.value),
    done: (out) => t('saved', { name: s.name, value: say(t, s, out.value) }),
    undo: (out) => () => undo.run({ key: s.key, value: out.before }),
  });
  const f = set.fault;
  const crossed = f?.code === 'SET-CHANGED' ? (f.data?.value as Value) : undefined;
  const limits = f?.code === 'SET-02-E1' ? { idle: say(t, { key: '', kind: 'int', unit: 'min' }, Number(f.data?.idleMin)), absolute: say(t, { key: '', kind: 'int', unit: 'h' }, Number(f.data?.absoluteHours)) } : null;
  return (
    <Dialog open onClose={onClose} title={s.name} description={about(t, s)}>
      <Form submit={t('dialog.save')} onCancel={onClose} busy={set.busy} fault={crossed === undefined ? f : null}
        onSubmit={() => void set.run({ key: s.key, value: value === s.default ? null : value, expect, reason: reason.trim() || undefined })}>
        {crossed !== undefined && (
          <Notice tone="warning" title={f?.data?.by ? t('dialog.crossed', { name: String(f.data.by), value: say(t, s, crossed) }) : t('dialog.crossedNova', { value: say(t, s, crossed) })}
            action={{ label: t('dialog.take', { value: say(t, s, crossed) }), run: () => { setExpect(crossed); setValue(crossed); set.clear(); } }} />
        )}
        {limits && <p>{t('dialog.idle', limits)}</p>}
        <Field label={t('dialog.value')} required check={() => problem(t, s, value) ?? (value === expect ? t('dialog.same') : null)} hint={s.kind === 'int' ? t('dialog.range', { min: s.min ?? 0, max: s.max ?? 0 }) : undefined}>
          <Control s={s} value={value} onChange={setValue} />
        </Field>
        <Field label={t('dialog.reason')} hint={t('dialog.reasonHint')} check={() => (reason.trim().length > 500 ? t('dialog.reasonLong') : null)}>
          <TextArea value={reason} onChange={setReason} rows={2} />
        </Field>
        <KeyValue items={[{ label: t('dialog.now'), value: say(t, s, expect) }, { label: t('dialog.new'), value: problem(t, s, value) ? '–' : say(t, s, value) }]} />
        <p className="text-soft">{t('dialog.effect')}</p>
      </Form>
    </Dialog>
  );
}
