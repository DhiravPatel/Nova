import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, useWish, type WishState } from '@/sdk';
import { Code, CodeBlock, Disclosure, Notice, PlainTable } from '@/ui';
import { Findings } from './parts.tsx';
import { quiet, volumeFor } from './PlanForm.tsx';
import type { Diff, Judged, Plan } from './types.ts';

/** Asks the guard while the form is filled in, a moment after the last key. */
export function useJudgement(input: { engine: string; plan: Plan; project?: string; id?: string }, ready: boolean): WishState<Judged> {
  const now = JSON.stringify({ ...input, plan: quiet(input.plan) });
  const [asked, setAsked] = useState(now);
  useEffect(() => {
    const x = setTimeout(() => setAsked(now), 500);
    return () => clearTimeout(x);
  }, [now]);
  return useWish<Judged>('containers.judge', JSON.parse(asked), { enabled: ready && !!(JSON.parse(asked) as { plan: Plan }).plan.image, keep: true });
}

/** What the guard says, which data would be lost, and the same as a file. */
export function Judgement({ state, plan, set }: { state: WishState<Judged>; plan: Plan; set: (more: Partial<Plan>) => void }) {
  const t = useT('ctr');
  const j = state.data;
  return (
    <div className="flex flex-col gap-3" aria-live="polite">
      {state.fault && <Notice tone="warning" title={state.fault.message}>{state.fault.next}</Notice>}
      {j && j.lost.length > 0 && (
        <Notice tone="warning" title={t('form.lost')} action={{ label: t('form.lostVolume', { count: j.lost.length }), run: () => set({ mounts: [...plan.mounts, ...j.lost.map((f) => volumeFor(plan.name, f))] }) }}>{t('form.lostBody', { folders: j.lost.join(', ') })}</Notice>
      )}
      {j && j.verdict !== '' && <Notice tone={j.verdict === 'refused' ? 'danger' : 'warning'} title={t(j.verdict === 'refused' ? 'judge.refused' : j.critical ? 'judge.critical' : 'judge.asks')}>{t(j.verdict === 'refused' ? 'judge.refusedBody' : 'judge.asksBody')}</Notice>}
      {j && j.verdict === '' && !state.fault && <Notice tone="success" title={t('judge.good')} />}
      {j && j.findings.length > 0 && <Disclosure title={t('judge.all', { count: j.findings.length })} open={j.verdict !== ''}><Findings list={j.findings} /></Disclosure>}
      {j && <Disclosure title={t('judge.compose')}><CodeBlock text={j.compose} label={t('judge.compose')} maxHeight="24rem" /></Disclosure>}
    </div>
  );
}

/** What is different, field by field. */
export function Diffs({ list }: { list: Diff[] }) {
  const t = useT('ctr');
  const words = (field: string, v: string) => (v === '' ? '–' : field === 'memory' && Number(v) ? format.bytes(Number(v), { binary: true }) : v === 'true' ? t('change.yes') : v === 'false' ? t('change.no') : v);
  return (
    <PlainTable label={t('change.diffs')} head={[t('guard.setting'), t('change.before'), t('change.after')]}
      rows={list.map((d, n) => ({ key: `${d.field} ${n}`, cells: [t.has(`field.${d.field}`) ? t(`field.${d.field as 'image'}`) : d.field, <Code key="b">{words(d.field, d.before)}</Code>, <Code key="a">{words(d.field, d.after)}</Code>] }))} />
  );
}
