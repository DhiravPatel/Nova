import { Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Button, Field, Form, IconButton, Notice, NumberInput, Page, Section, Select, TextInput, View } from '@/ui';
import type { Limit, Limits, LimitsState } from './types.ts';

const ROLES = ['Owner', 'Administrator', 'Developer', 'Operator', 'Viewer', 'Guest'];
type Unit = 'min' | 'h' | 'd';
const SIZE: Record<Unit, number> = { min: 1, h: 60, d: 1440 };
const unitOf = (minutes: number): Unit => (minutes % 1440 === 0 ? 'd' : minutes % 60 === 0 ? 'h' : 'min');
/** 720 is "12 hours". */
export const inWords = (t: T, minutes: number) => { const u = unitOf(minutes); return t(`rules.length.${u}`, { n: minutes / SIZE[u] }); };

/** A time that is typed in the unit which fits it. The value is in minutes. */
function Length({ label, value, units, now, recommended, error, onChange }: { label: string; value: number; units: Unit[]; now: number; recommended: number; error?: string; onChange: (minutes: number) => void }) {
  const t = useT('iam');
  const [unit, setUnit] = useState<Unit>(() => (units.includes(unitOf(value)) ? unitOf(value) : units[0]!));
  const fits = value % SIZE[unit] === 0;
  const shown = fits ? unit : unitOf(value);
  return (
    <div className="flex flex-wrap items-end gap-2">
      <div className="min-w-40 flex-1"><Field label={label} required error={error} hint={`${t('rules.now', { value: inWords(t, now) })} ${now === recommended ? t('rules.isRecommended') : t('rules.recommended', { value: inWords(t, recommended) })}`}>
        <NumberInput value={value / SIZE[shown]} onChange={(n) => n !== null && onChange(n * SIZE[shown])} min={1} max={99_999} />
      </Field></div>
      <div className="w-32"><Field label={t('rules.unit', { label })} ><Select value={shown} onChange={(u) => { onChange(Math.max(1, Math.round(value / SIZE[u])) * SIZE[u]); setUnit(u); }} options={units.map((u) => ({ value: u, label: t(`rules.units.${u}`) }))} /></Field></div>
    </div>
  );
}

export default function Rules() {
  const state = useWish<LimitsState>('iam.limits.get', {}, { on: ['access.policy-changed', 'setting.changed'] });
  return <Page><View state={state} skeleton="text">{(s) => <Edit key={JSON.stringify(s.now)} s={s} />}</View></Page>;
}

function Edit({ s }: { s: LimitsState }) {
  const t = useT('iam');
  const [l, setL] = useState<Limits>(s.now);
  const [reason, setReason] = useState('');
  const look = useWish<{ signsOut: boolean; minutes: number; ends: number }>('iam.limits.look', l, { keep: true });
  const set = useAction<Limits & { anyway?: boolean; reason?: string }, LimitsState>('iam.limits.set', {
    faults: 'inline', invalidate: ['iam.limits.get', 'iam.sessions.list', 'settings.*'], done: () => t('rules.saved'),
    undo: () => ({ action: 'iam.limits.set', input: { ...s.now, anyway: true } }),
  });
  const change = (p: Partial<Limits>) => { set.clear(); setL({ ...l, ...p }); };
  const same = JSON.stringify(l) === JSON.stringify(s.now);
  const field = String(set.fault?.data?.['field'] ?? '');
  const own = set.fault?.code === 'IAM-08-E1';
  const pair = (key: 'tunnel' | 'public') => (
    <Section title={t(`rules.${key}`)}>
      <div role="group" aria-label={t(`rules.${key}`)} className="flex flex-col gap-3">
        <Length label={t('rules.idle')} value={l[key].idle} now={s.now[key].idle} recommended={s.recommended[key].idle} units={['min', 'h', 'd']} error={field === key ? set.fault!.message : undefined} onChange={(idle) => change({ [key]: { ...l[key], idle } })} />
        <Length label={t('rules.absolute')} value={l[key].absolute * 60} now={s.now[key].absolute * 60} recommended={s.recommended[key].absolute * 60} units={['h', 'd']} onChange={(m) => change({ [key]: { ...l[key], absolute: Math.max(1, Math.round(m / 60)) } })} />
        <p>{day(t, l[key])}</p>
      </div>
    </Section>
  );
  const free = ROLES.filter((r) => !l.roles.some((x) => x.role === r));
  return (
    <div className="p-4">
      <p className="mb-4 max-w-prose text-soft">{t('rules.about')}</p>
      <Form submit={t('rules.save')} busy={set.busy} fault={own || ['tunnel', 'public', 'roles'].includes(field) ? null : set.fault} disabledReason={same ? t('rules.same') : undefined} onSubmit={() => set.run({ ...l, reason })}>
        {pair('tunnel')}
        {pair('public')}
        <Section title={t('rules.roles')}>
          <p className="mb-2 text-soft">{t('rules.rolesAbout')}</p>
          <ul className="flex flex-col gap-4">
            {l.roles.map((r, i) => {
              const put = (x: Partial<Limit>) => change({ roles: l.roles.map((y, j) => (j === i ? { ...y, ...x } : y)) });
              return (
                <li key={r.role} className="rounded-md border border-line p-3">
                  <div className="mb-2 flex items-center justify-between gap-2"><h4 className="font-semibold">{r.role}</h4><IconButton icon={Trash2} label={t('rules.removeRole', { role: r.role })} onClick={() => change({ roles: l.roles.filter((_, j) => j !== i) })} /></div>
                  <div className="flex flex-col gap-3">
                    <Length label={t('rules.idle')} value={r.idle} now={r.idle} recommended={r.idle} units={['min', 'h', 'd']} onChange={(idle) => put({ idle })} />
                    <Length label={t('rules.absolute')} value={r.absolute * 60} now={r.absolute * 60} recommended={r.absolute * 60} units={['h', 'd']} onChange={(m) => put({ absolute: Math.max(1, Math.round(m / 60)) })} />
                  </div>
                </li>
              );
            })}
          </ul>
          {field === 'roles' && <p role="alert" className="mt-1 text-danger">{set.fault!.message}</p>}
          {free.length > 0 && <AddRole free={free} onAdd={(role) => change({ roles: [...l.roles, { role, ...l.public }] })} />}
        </Section>
        <Section title={t('rules.more')}>
          <div className="flex flex-col gap-3">
            <Field label={t('rules.display')} hint={t('rules.displayHint')} required><NumberInput value={l.display} onChange={(n) => n !== null && change({ display: n })} min={1} max={90} unit={t('rules.units.d')} /></Field>
            <Field label={t('rules.lock')} hint={t('rules.lockHint')} required><NumberInput value={l.lock} onChange={(n) => n !== null && change({ lock: n })} min={0} max={480} unit={t('rules.units.min')} /></Field>
          </div>
        </Section>
        {!same && <Field label={t('rules.reason')} hint={t('rules.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={500} /></Field>}
        {!same && !!look.data?.ends && <Notice tone="warning">{t('rules.ends', { ends: look.data.ends })}</Notice>}
        {own && <Notice tone="danger" title={set.fault!.message} action={{ label: t('rules.anyway'), run: () => void set.run({ ...l, reason, anyway: true }) }}>{t('rules.ownBody')}</Notice>}
      </Form>
      {JSON.stringify(s.now) !== JSON.stringify(s.recommended) && <Button className="mt-4" variant="quiet" onClick={() => change(s.recommended)}>{t('rules.useRecommended')}</Button>}
    </div>
  );
}

function AddRole({ free, onAdd }: { free: string[]; onAdd: (role: string) => void }) {
  const t = useT('iam');
  const [role, setRole] = useState('');
  const chosen = free.includes(role) ? role : free.includes('Viewer') ? 'Viewer' : free[0]!;
  return (
    <div className="mt-3 flex flex-wrap items-end gap-2">
      <div className="w-48"><Field label={t('rules.role')}><Select value={chosen} onChange={setRole} options={free.map((r) => ({ value: r, label: r }))} /></Field></div>
      <Button icon={Plus} onClick={() => onAdd(chosen)}>{t('rules.addRole')}</Button>
    </div>
  );
}

/** What two limits mean for somebody who works from nine to five. */
function day(t: T, l: Limit): string {
  const often = l.idle < 60 ? 'breaks' : l.idle < 16 * 60 ? 'mornings' : l.idle < 3 * 1440 ? 'weekends' : 'rarely';
  return `${t(`rules.day.${often}`)} ${t('rules.dayEnd', { length: inWords(t, l.absolute * 60) })}`;
}
