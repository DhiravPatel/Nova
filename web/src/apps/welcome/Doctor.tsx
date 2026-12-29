import { useState } from 'react';
import { useT, type Vars } from '@/i18n';
import { useWish } from '@/sdk';
import { Field, Form, KeyValue, Notice, Page, Section, State, TextInput, View } from '@/ui';

export interface Link { id: string; state: 'ok' | 'warn' | 'broken' | 'unknown'; finding: string; data: Record<string, unknown> }
export interface Result { links: Link[]; first: string; broken: number }
const tones = { ok: 'success', warn: 'warning', broken: 'danger', unknown: 'neutral' } as const;

export default function Doctor() {
  const t = useT('ins');
  const [address, setAddress] = useState('');
  const [asked, setAsked] = useState<string>();
  const result = useWish<Result>('ins.doctor.run', { address: asked ?? '' }, { enabled: asked !== undefined });
  const say = (l: Link, what: 'is' | 'fix') => {
    const key = `found.${l.id}/${l.finding}`;
    const vars = Object.fromEntries(Object.entries(l.data).map(([k, v]) => [k, Array.isArray(v) ? v.join(', ') : k === 'port' ? String(v) : v])) as Vars; // a port is a name, not an amount
    return t.has(`${key}.${what}`) ? t(`${key}.${what}`, vars) : what === 'is' ? t('found.other.is') : '';
  };
  return (
    <Page padded>
      <div className="mx-auto max-w-2xl">
        <Section title={t('doctor.title')} description={t('doctor.body')}>
          <Form submit={t(asked === undefined ? 'doctor.run' : 'doctor.again')} busy={result.loading && asked !== undefined || result.refreshing} onSubmit={() => (address.trim() === asked ? result.retry() : setAsked(address.trim()))}>
            <Field label={t('doctor.address')} hint={t('doctor.addressHint')}><TextInput value={address} onChange={setAddress} mono type="url" autoComplete="off" maxLength={300} /></Field>
          </Form>
        </Section>
        {asked !== undefined && (
          <View state={result} skeleton="text">
            {(r) => {
              const first = r.links.find((l) => l.id === r.first);
              return (
                <>
                  {first ? <Notice tone="danger" title={t('doctor.first', { count: r.broken })}><p className="text-ink">{say(first, 'is')}</p><p>{say(first, 'fix')}</p></Notice>
                    : <Notice tone="success" title={t('doctor.fine')}>{t('doctor.fineBody')}</Notice>}
                  <div className="mt-6">
                    <Section title={t('doctor.all')} description={t('doctor.outside')}>
                      <KeyValue items={r.links.map((l) => ({ label: t(t.has(`links.${l.id}`) ? `links.${l.id}` : 'found.other.is'), value: <div><State tone={tones[l.state]}>{t(`states.${l.state}`)}</State><p className="text-small text-soft">{say(l, 'is')} {l.state !== 'ok' && l.id !== r.first && say(l, 'fix')}</p></div> }))} />
                    </Section>
                  </div>
                </>
              );
            }}
          </View>
        )}
      </div>
    </Page>
  );
}
