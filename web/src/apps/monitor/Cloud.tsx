import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useWish } from '@/sdk';
import { Empty, Field, Form, KeyValue, Meter, Notice, NumberInput, Page, Section, Select, View } from '@/ui';
import { percent, rate, type CloudOut } from './types.ts';

/** Brakes that the provider puts on, and when the next one takes hold (MON-09). */
export function Cloud() {
  const t = useT('mon');
  const out = useWish<CloudOut>('mon.cloud', {}, { everyMs: 60_000, on: 'cloud.throttled', keep: true });
  const manage = useCan('alerts.manage');
  return (
    <Page padded>
      <View state={out} skeleton="cards">
        {(c) => !c.shown ? <Empty title={t('cloud.none')} body={t('cloud.noneBody')} /> : (
          <div className="flex flex-col gap-4">
            {c.brakes.length === 0 && <Notice tone="success" title={t('cloud.free')} />}
            {c.brakes.map((b) => {
              const value = b.kind === 'disk' ? '' : b.kind === 'network' ? rate(b.value) : percent(b.value);
              return (
                <Notice key={b.kind} tone="warning" title={t(`cloud.brake.${b.kind}`, { value })}>
                  {t('since', { time: format.dateTime(b.since) })} {b.until && t('cloud.until', { time: format.dateTime(b.until) })} {!b.sure && t('cloud.unsure')}
                </Notice>
              );
            })}
            {c.allowance && (
              <Section title={t('cloud.allowance')} description={t('cloud.allowanceHint', { base: percent(c.base) })}>
                {c.credit !== undefined && <Meter label={t('cloud.left')} value={100 - c.credit} max={100} text={percent(100 - c.credit)} warnAt={0.7} dangerAt={0.9} />}
                <p className="mt-3">{c.unlimited ? t('cloud.unlimited') : c.brakeAt && c.leftMinutes !== undefined ? t('cloud.brakeAt', { time: format.dateTime(c.brakeAt), left: format.duration(c.leftMinutes * 60_000) }) : t('cloud.enough')}</p>
                {c.maybeUnlimited && <p className="mt-2 text-soft">{t('cloud.maybeUnlimited')}</p>}
                {c.notice && <p className="mt-2 text-soft">{c.notice.message} {t('cloud.estimated')}</p>}
              </Section>
            )}
            {(c.quietHour !== undefined || c.brakes.length > 0) && (
              <Section title={t('cloud.help')}>
                <ul className="list-disc pl-5">
                  {c.quietHour !== undefined && <li>{t('cloud.quiet', { from: format.time(Date.UTC(2026, 0, 1, c.quietHour)) })}</li>}
                  <li>{t('cloud.fitting')}</li>
                </ul>
              </Section>
            )}
            <KeyValue items={[{ label: t('cloud.provider'), value: c.provider || t('cloud.unknown') }, { label: t('cloud.machine'), value: c.machine || t('cloud.unknown') }, ...(c.stolen !== undefined ? [{ label: t('cloud.stolen'), value: percent(c.stolen) }] : [])]} />
            {c.allowance && !c.unlimited && manage && <Warn key={`${c.warn.unit}${c.warn.value}`} warn={c.warn} />}
          </div>
        )}
      </View>
    </Page>
  );
}

function Warn({ warn }: { warn: CloudOut['warn'] }) {
  const t = useT('mon');
  const [unit, setUnit] = useState(warn.unit);
  const [value, setValue] = useState<number | null>(warn.value);
  const save = useAction<CloudOut['warn']>('mon.cloud.warn', { faults: 'inline', invalidate: 'mon.cloud', done: () => t('cloud.warnSaved'), undo: () => ({ action: 'mon.cloud.warn', input: warn }) });
  return (
    <Section title={t('cloud.warn')}>
      <div className="max-w-sm">
        <Form submit={t('cloud.warnSave')} busy={save.busy} fault={save.fault} onSubmit={() => value !== null && save.run({ unit, value })}>
          <Field label={t('cloud.warnUnit')}><Select value={unit} onChange={setUnit} options={[{ value: 'minutes', label: t('cloud.minutes') }, { value: 'percent', label: t('cloud.percent') }]} /></Field>
          <Field label={t('cloud.warnValue')} required><NumberInput value={value} onChange={setValue} min={1} max={unit === 'minutes' ? 1440 : 90} unit={t(`cloud.unit.${unit}`)} /></Field>
        </Form>
      </div>
    </Section>
  );
}
