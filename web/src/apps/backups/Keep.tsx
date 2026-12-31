import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Dialog, FaultNotice, Field, Form, Notice, NumberInput, Time } from '@/ui';
import type { Fate, Keep, Plan, PlanOut, PlanView } from './types.ts';
import { keepWords } from './work.tsx';

/** Numbers for each period, with the sentence that they mean. */
export function KeepFields({ keep, onChange }: { keep: Keep; onChange: (k: Keep) => void }) {
  const t = useT('bkp');
  return (
    <div className="flex flex-col gap-3">
      <div className="grid grid-cols-2 gap-3 @min-[480px]:grid-cols-3">
        {(['hourly', 'daily', 'weekly', 'monthly', 'yearly', 'atLeast'] as const).map((x) => (
          <Field key={x} label={t(`keep.${x}`)} required={x === 'atLeast'}><NumberInput min={x === 'atLeast' ? 1 : 0} max={x === 'atLeast' ? 100 : 1000} value={keep[x] ?? 0} onChange={(n) => onChange({ ...keep, [x]: n ?? 0 })} /></Field>
        ))}
      </div>
      <p>{keepWords(t, keep)}</p>
    </div>
  );
}

/** Shows what a rule would do to the copies that exist, before it counts. */
export function KeepDialog({ p, onClose }: { p: PlanView; onClose: () => void }) {
  const t = useT('bkp');
  const [keep, setKeep] = useState<Keep>(p.keep);
  const look = useWish<{ fates: Fate[]; less: string[] }>('backups.keep.look', { plan: p.id, keep }, { keep: true });
  const done = () => t('keep.done');
  const set = useAction<{ plan: string; keep: Keep }, PlanOut>('backups.plan.set', { faults: 'inline', invalidate: ['backups.overview', 'backups.copies'], onDone: onClose, done, undo: (out) => (out.before ? { action: 'backups.plan.back', input: { plan: out.before } } : null) });
  const less = look.data?.less ?? [];
  const lose = useAction<{ plan: string; name: string; keep: Keep }, Plan>('backups.keep', {
    faults: 'inline', invalidate: ['backups.overview', 'backups.copies'], onDone: onClose, done,
    ask: () => ({ title: t('keep.ask', { name: p.name }), body: t('keep.askBody'), verb: t('keep.loseVerb'), keep: t('keep.keepAll'), danger: true }),
  });
  // Between looking and saving, a new copy can change the answer; then the server says so.
  const losing = (!look.refreshing && less.length > 0) || set.fault?.code === 'BKP-KEEP-LESS';
  const stay = look.data?.fates.filter((f) => f.stays).length ?? 0;
  return (
    <Dialog open sticky onClose={onClose} title={t('keep.dialog', { name: p.name })} description={t('keep.body')}>
      <Form submit={t(losing ? 'keep.loseVerb' : 'keep.save')} danger={losing} busy={set.busy || lose.busy} fault={lose.fault ?? (set.fault?.code === 'BKP-KEEP-LESS' ? null : set.fault)} onCancel={onClose}
        onSubmit={() => (losing ? lose.run({ plan: p.id, name: p.name, keep }) : set.run({ plan: p.id, keep }))}>
        <KeepFields keep={keep} onChange={(k) => { setKeep(k); set.clear(); }} />
        {look.fault ? <FaultNotice fault={look.fault} /> : look.data && (
          <Notice tone={less.length ? 'warning' : 'success'} title={t('keep.stays', { stay, all: look.data.fates.length })}>
            {less.length > 0 && <><p>{t('keep.goes', { count: less.length })}</p><ul>{look.data.fates.filter((f) => less.includes(f.id)).slice(0, 10).map((f) => <li key={f.id}><Time at={f.at} as="dateTime" /></li>)}</ul></>}
          </Notice>
        )}
      </Form>
    </Dialog>
  );
}
