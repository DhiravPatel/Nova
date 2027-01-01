import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, listApps, openApp, useAction, useMe, useWish } from '@/sdk';
import { Choice, Dialog, Field, Form, KeyValue, LinkButton, Notice, NumberInput, View } from '@/ui';
import type { Rules as Values, RulesState } from './types.ts';

const length = (t: T, days: number) => (days >= 365 && days % 365 === 0 ? t('rules.years', { years: days / 365 }) : t('rules.daysLong', { days }));

/** Keeping time and privacy (AUD-06). Only an Owner can change them. */
export function RulesDialog({ onClose }: { onClose: () => void }) {
  const t = useT('audit');
  const state = useWish<RulesState>('audit.rules');
  return (
    <Dialog open sticky onClose={onClose} title={t('rules.title')} description={t('rules.about')}>
      <View state={state} skeleton="text">{(r) => <Body r={r} onClose={onClose} />}</View>
    </Dialog>
  );
}

function Body({ r, onClose }: { r: RulesState; onClose: () => void }) {
  const t = useT('audit');
  const me = useMe();
  const [days, setDays] = useState<number | null>(r.keepDays);
  const [addresses, setAddresses] = useState<Values['addresses']>(r.addresses);
  const save = useAction<Values & { server: string }, RulesState>('audit.rules.set', {
    faults: 'inline', done: () => t('rules.saved'), invalidate: ['audit.rules', 'audit.state', 'audit.about'], onDone: onClose, ask: () => ({ title: t('rules.what'), verb: t('rules.save') }),
  });
  const check = () => {
    if (days === null || days < 30 || days > r.maxDays) return t('rules.range');
    return days < r.minDays ? t('rules.minimum', { days: r.minDays, why: r.minWhy ?? '' }) : null;
  };
  const bad = check();
  return (
    <Form submit={t('rules.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => void save.run({ keepDays: days!, addresses, server: me.server.name })}>
      <Field label={t('rules.keep')} hint={r.minWhy ? t('rules.minimum', { days: r.minDays, why: r.minWhy }) : t('rules.keepHint')} required check={check}>
        <NumberInput value={days} onChange={setDays} min={30} max={r.maxDays} unit={t('rules.days')} />
      </Field>
      {!bad && <KeyValue items={[{ label: t('rules.effect'), value: <>{t('rules.effectValue', { size: format.bytes(r.bytes * r.perDay * days!), years: length(t, days!), perDay: Math.round(r.perDay) })} {r.free > 0 && t('rules.free', { size: format.bytes(r.free) })}</> }]} />}
      {!bad && days! < r.keepDays && <Notice tone="warning">{t('rules.shorter')}</Notice>}
      <Choice label={t('rules.addresses')} value={addresses} onChange={setAddresses} options={(['full', 'shortened', 'none'] as const).map((v) => ({ value: v, label: t(`rules.${v}`), hint: t(`rules.${v}Hint`) }))} />
      <div>
        <p className="font-semibold">{t('rules.readers')}</p>
        <p className="text-small text-soft">{t('rules.readersBody')}</p>
        {listApps().some((a) => a.id === 'people') && <LinkButton onClick={() => openApp('people')}>{t('rules.people')}</LinkButton>}
      </div>
    </Form>
  );
}
