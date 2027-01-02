import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction } from '@/sdk';
import { Button, Choice, Dialog, Field, Form, KeyValue, Notice, NumberInput, TextInput } from '@/ui';
import type { CompanionAsk, Token } from './types.ts';

/**
 * Answers a command-line companion that waits for a sign-in (API-02). The
 * person types the code by hand: a link that brings one along could lead
 * somebody to say yes to the computer of a stranger.
 */
export default function Companion({ onClose }: { onClose: () => void }) {
  const t = useT('iam');
  const [code, setCode] = useState('');
  const [who, setWho] = useState<CompanionAsk>();
  const look = useAction<{ code: string }, CompanionAsk>('iam.companion.look', { faults: 'inline', onDone: setWho });
  return (
    <Dialog open sticky onClose={onClose} title={t('companion.title')} description={who ? undefined : t('companion.about')}>
      {who ? <Answer who={who} onClose={onClose} onBack={() => { setWho(undefined); setCode(''); }} /> : (
        <Form submit={t('companion.next')} busy={look.busy} fault={look.fault} onCancel={onClose} onSubmit={() => look.run({ code: code.trim() })} disabledReason={code.trim() ? undefined : t('companion.empty')}>
          <Field label={t('companion.code')} hint={t('companion.codeHint')} required>
            <TextInput value={code} onChange={(v) => { look.clear(); setCode(v); }} autoFocus maxLength={20} mono autoComplete="off" />
          </Field>
        </Form>
      )}
    </Dialog>
  );
}

function Answer({ who, onClose, onBack }: { who: CompanionAsk; onClose: () => void; onBack: () => void }) {
  const t = useT('iam');
  const [may, setMay] = useState<'all' | 'look'>('all');
  const [days, setDays] = useState<number | null>(Math.min(30, who.days));
  const allow = useAction<{ code: string; may: string; days: number }, Token>('iam.companion.allow', {
    faults: 'inline', invalidate: ['iam.tokens.list'], done: () => t('companion.done', { device: who.device }), onDone: onClose,
  });
  const refuse = useAction<{ code: string }>('iam.companion.refuse', { faults: 'inline', done: () => t('companion.refused', { device: who.device }), onDone: onClose });
  const field = allow.fault?.data?.['field'];
  const gone = allow.fault?.code === 'IAM-COMPANION-GONE' || refuse.fault?.code === 'IAM-COMPANION-GONE';
  return (
    <Form submit={t('companion.allow')} busy={allow.busy} fault={field === 'days' ? null : (allow.fault ?? refuse.fault)} onCancel={onClose}
      onSubmit={() => allow.run({ code: who.code, may, days: days ?? 0 })} disabledReason={gone ? t('companion.gone') : undefined}>
      <p>{t('companion.question', { device: who.device })}</p>
      <KeyValue items={[
        { label: t('companion.code'), value: <span className="font-mono">{who.code}</span> },
        { label: t('companion.device'), value: who.device },
        { label: t('companion.ip'), value: who.ip },
        { label: t('companion.agent'), value: who.agent || t('companion.unknown') },
      ]} />
      {who.here
        ? <Notice>{t('companion.here')}</Notice>
        : <Notice tone="warning" title={t('companion.elsewhere')}>{t('companion.elsewhereBody')}</Notice>}
      <div>{gone ? <Button onClick={onBack}>{t('companion.again')}</Button> : <Button variant="danger" busy={refuse.busy} onClick={() => void refuse.run({ code: who.code })}>{t('companion.refuse')}</Button>}</div>
      <Choice label={t('companion.may')} value={may} onChange={setMay} options={[
        { value: 'all', label: t('companion.all'), hint: t('companion.allBody') },
        { value: 'look', label: t('companion.look'), hint: t('companion.lookBody') },
      ]} />
      <Field label={t('make.days')} hint={t('make.daysHint', { most: who.days })} required error={field === 'days' ? allow.fault!.message : undefined}>
        <NumberInput value={days} onChange={setDays} min={1} max={who.days} unit={t('make.daysUnit')} />
      </Field>
    </Form>
  );
}
