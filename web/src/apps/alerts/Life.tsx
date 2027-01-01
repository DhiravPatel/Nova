import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Button, CodeBlock, Disclosure, Field, Form, KeyValue, Notice, NumberInput, Page, Section, TextInput, View } from '@/ui';
import type { Life as Out } from './types.ts';

const tone = { new: 'warning', trying: 'info', proven: 'success', failed: 'danger' } as const;

/** A sign of life to a place outside, which alone can notice that this server is silent (ALR-09). */
export function Life() {
  const t = useT('alr');
  const life = useWish<Out>('alerts.life', {}, { on: 'alert.*', everyMs: 15_000, keep: true });
  return (
    <Page padded>
      <View state={life} skeleton="text">
        {(l) => (
          <div className="flex max-w-2xl flex-col gap-4">
            <p>{t('life.why')}</p>
            {l.on ? <Running l={l} /> : <Setup key="new" l={l} />}
          </div>
        )}
      </View>
    </Page>
  );
}

function Running({ l }: { l: Out }) {
  const t = useT('alr');
  const o = { invalidate: 'alerts.life' };
  const off = useAction('alerts.life.off', { ...o, done: () => t('life.off') });
  const attempt = useAction('alerts.life.try', { ...o, done: () => t('life.trying') });
  const confirm = useAction<{ arrived: boolean }>('alerts.life.confirm', { ...o, done: (_, i) => t(i.arrived ? 'life.works' : 'life.goesOn') });
  return (
    <>
      <Notice tone={l.failed > 0 ? 'danger' : tone[l.proof]} title={l.failed > 0 ? t('life.fails', { count: l.failed }) : t(`life.proof.${l.proof}`, { time: l.proven ? format.dateTime(l.proven) : '' })}>
        {l.failed > 0 ? (l.reason || t('life.failsHint')) : l.proof === 'trying' ? t('life.wait', { time: l.alarm ? format.time(l.alarm) : '' }) : l.proof === 'failed' ? l.notice?.next : t(`life.proofHint.${l.proof}`)}
      </Notice>
      {l.away && <p>{t('life.away', { time: format.dateTime(l.away) })}</p>}
      <KeyValue items={[{ label: t('life.to'), value: l.hint ?? '' }, { label: t('life.every'), value: format.duration(l.minutes * 60_000) }, { label: t('life.last'), value: l.good ? format.dateTime(l.good) : t('rules.never') }]} />
      <div className="flex flex-wrap gap-2">
        {l.proof === 'trying' ? (
          <>
            <Button variant="primary" busy={confirm.busy} onClick={() => confirm.run({ arrived: true })}>{t('life.arrived')}</Button>
            <Button busy={confirm.busy} onClick={() => confirm.run({ arrived: false })}>{t('life.notArrived')}</Button>
          </>
        ) : (
          <>
            <Button variant={l.proof === 'proven' ? 'normal' : 'primary'} busy={attempt.busy} disabledReason={l.failed > 0 ? t('life.repairFirst') : undefined} onClick={() => attempt.run({})}>{t('life.try')}</Button>
            {l.proof === 'failed' && <Button busy={confirm.busy} onClick={() => confirm.run({ arrived: true })}>{t('life.late')}</Button>}
          </>
        )}
        <Button variant="quiet" busy={off.busy} onClick={() => off.run({})}>{t('life.switchOff')}</Button>
      </div>
      <Disclosure title={t('life.changeIt')}><Setup key={String(l.minutes)} l={l} /></Disclosure>
    </>
  );
}

function Setup({ l }: { l: Out }) {
  const t = useT('alr');
  const [url, setUrl] = useState('');
  const [minutes, setMinutes] = useState<number | null>(l.minutes || 5);
  const save = useAction<{ url: string; minutes: number }>('alerts.life.set', { faults: 'inline', invalidate: 'alerts.life', done: () => t('life.saved'), onDone: () => setUrl('') });
  return (
    <>
      <Section title={t('life.how')}>
        <ol className="list-decimal pl-5">{['1', '2', '3', '4'].map((n) => <li key={n}>{t(`life.step.${n}`, { minutes: minutes ?? 5 })}</li>)}</ol>
      </Section>
      <Form submit={t('life.save')} busy={save.busy} fault={save.fault} onSubmit={() => minutes !== null && save.run({ url: url.trim(), minutes })}>
        <Field label={t('life.url')} required={!l.on} hint={l.on ? t('form.kept') : t('life.urlHint')}><TextInput mono type="url" value={url} onChange={setUrl} /></Field>
        <Field label={t('life.every')} required hint={t('life.everyHint')}><NumberInput value={minutes} onChange={setMinutes} min={1} max={60} unit={t('floods.minutes')} /></Field>
      </Form>
      <Disclosure title={t('life.what')}><p className="mb-2">{t('life.whatHint')}</p><CodeBlock wrap label={t('life.what')} text={pretty(l.example)} /></Disclosure>
    </>
  );
}

function pretty(s: string) {
  try {
    return JSON.stringify(JSON.parse(s), null, 2);
  } catch {
    return s;
  }
}
