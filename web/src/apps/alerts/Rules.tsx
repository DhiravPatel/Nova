import { Power, SlidersHorizontal, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Dialog, Field, Form, NumberInput, Page, Select, State, Switch, Table, Time, Toolbar, View } from '@/ui';
import type { Rule, Rules as RulesOut } from './types.ts';

interface RuleIn { id: string; on: boolean; threshold: number }
const sets = ['by-label', 'calm', 'normal', 'strict'];

function limit(t: T, r: Rule) {
  const l = r.unit === 'percent' ? t('rules.limitPercent', { value: r.threshold }) : r.unit === 'crashes' ? t('rules.limitCrashes', { value: r.threshold }) : '';
  if (!l) return t('rules.limitNone');
  return r.afterMs ? t('rules.after', { limit: l, time: format.duration(r.afterMs) }) : l;
}

export function Rules() {
  const t = useT('alr');
  const { params, setParams } = useWindow();
  const manage = useCan('alerts.manage');
  const rules = useWish<RulesOut>('alerts.rules', {}, { on: ['alert.*', 'setting.changed'], keep: true });
  const choose = useAction<{ set: string }, { before: string }>('alerts.set.choose', {
    invalidate: 'alerts.rules', done: (_, i) => t('rules.changedSet', { set: t(`rules.${i.set}`) }), undo: (o) => ({ action: 'alerts.set.choose', input: { set: o.before } }),
  });
  const change = useAction<RuleIn & { name: string }, { before: RuleIn }>('alerts.rule.set', {
    invalidate: 'alerts.rules', undo: (o) => ({ action: 'alerts.rule.set', input: o.before }), onDone: () => setParams({ rule: undefined }),
    done: (o, i) => t(o.before.on === i.on ? 'rules.saved' : i.on ? 'rules.wasOn' : 'rules.wasOff', { name: i.name }),
  });
  const set = (r: Rule, more: Partial<RuleIn>) => change.run({ id: r.id, name: r.name, on: r.on, threshold: r.threshold === r.standard ? 0 : r.threshold, ...more });
  const edited = rules.data?.rules.find((r) => r.id === params.rule);
  return (
    <Page toolbar={rules.data && (
      <Toolbar label={t('rules.strictness')}>
        <div className="w-56 max-w-full"><Select small label={t('rules.strictness')} value={rules.data.set} onChange={(s) => manage && choose.run({ set: s })} options={sets.map((s) => ({ value: s, label: t(`rules.${s}`) }))} /></div>
        <span className="text-small text-soft">{t(`rules.hint.${rules.data.set}`, { set: t(`rules.${rules.data.effective}`) })}</span>
      </Toolbar>)}
      footer={rules.data?.missing ? t('rules.missing', { count: rules.data.missing }) : undefined}>
      <View state={rules}>
        {(d) => (
          <Table label={t('tab.rules')} rows={d.rules} rowKey={(r) => r.id} fileName={t('tab.rules')} summary={t('rules.count', { count: d.rules.length })} onOpen={manage ? (r) => setParams({ rule: r.id }) : undefined}
            menu={manage ? ([r]) => (r ? [
              { label: t('rules.edit'), icon: SlidersHorizontal, run: () => setParams({ rule: r.id }) },
              { label: r.on ? t('rules.switchOff') : t('rules.switchOn'), icon: Power, run: () => set(r, { on: !r.on }) },
              ...(r.changed && r.on ? [{ label: t('rules.reset'), icon: Undo2, run: () => set(r, { threshold: 0 }) }] : []),
            ] : []) : undefined}
            columns={[
              { id: 'name', header: t('rules.col.name'), value: (r) => r.name },
              { id: 'state', header: t('rules.col.state'), value: (r) => (r.on ? (r.learning ? 2 : 1) : 0), cell: (r) => (!r.on ? <State tone="neutral">{t('rules.off')}</State> : r.learning ? <State tone="info">{t('rules.learning')}</State> : <State tone="success">{t('rules.on')}</State>), width: 110 },
              { id: 'severity', header: t('rules.col.severity'), value: (r) => t(`severity.${r.severity}`), width: 100, hideBelow: 560 },
              { id: 'limit', header: t('rules.col.limit'), value: (r) => limit(t, r), width: 190, hideBelow: 640 },
              { id: 'last', header: t('rules.col.last'), value: (r) => r.lastAt, cell: (r) => (r.lastAt ? <Time at={r.lastAt} /> : t('rules.never')), width: 120, hideBelow: 760 },
            ]} />
        )}
      </View>
      {edited && manage && <Edit key={edited.id} r={edited} busy={change.busy} onClose={() => setParams({ rule: undefined })} onSave={(m) => set(edited, m)} />}
    </Page>
  );
}

function Edit({ r, busy, onClose, onSave }: { r: Rule; busy: boolean; onClose: () => void; onSave: (m: Partial<RuleIn>) => unknown }) {
  const t = useT('alr');
  const [on, setOn] = useState(r.on);
  const [v, setV] = useState<number | null>(r.threshold);
  const bad = r.max > 0 && (v === null || v < r.min || v > r.max);
  return (
    <Dialog open onClose={onClose} title={r.name} description={t('first', { step: r.first })} size="small">
      <Form submit={t('rules.save')} busy={busy} onCancel={onClose} onSubmit={() => !bad && onSave({ on, threshold: v === r.standard || !r.max ? 0 : (v ?? 0) })}>
        <Switch checked={on} onChange={setOn} label={t('rules.active')} hint={r.learning ? t('rules.learningHint') : undefined} />
        {r.max > 0 && <Field required label={t('rules.threshold')} hint={t('rules.standard', { value: r.standard })}><NumberInput value={v} onChange={setV} min={r.min} max={r.max} unit={t(`rules.${r.unit}`)} /></Field>}
      </Form>
    </Dialog>
  );
}
