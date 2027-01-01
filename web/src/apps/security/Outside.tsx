import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Button, Choice, CodeBlock, Disclosure, Field, Form, List, Notice, Page, Section, State, TextArea, TextInput, Time, View } from '@/ui';
import type { Begun, Found, Outside as O, Result } from './types.ts';

const tone = { fine: 'success', unexpected: 'danger', danger: 'danger', stranger: 'warning', shielded: 'info' } as const;

/** The view of an attacker, from another computer of the person (SEC-03). */
export function Outside() {
  const t = useT('sec');
  const may = useCan('security.scan');
  const state = useWish<O>('security.outside.get', {}, { on: 'exposure.found', keep: true });
  const [range, setRange] = useState<'usual' | 'all'>('usual');
  const [address, setAddress] = useState('');
  const [text, setText] = useState('');
  const begin = useAction<{ range: string; address?: string }, Begun>('security.outside.begin', { faults: 'inline', onDone: () => { finish.clear(); setText(''); } });
  const [begun, setBegun] = useState<Begun>();
  const finish = useAction<{ text: string }, Result>('security.outside.finish', { faults: 'inline', done: () => t('out.done'), invalidate: 'security.outside.get', onDone: () => setBegun(undefined) });
  return (
    <Page>
      <View state={state} skeleton="text">
        {(o) => (
          <div className="flex max-w-3xl flex-col gap-6 p-(--pad)">
            <p className="text-read">{t('out.what')}</p>
            {o.result ? <Seen r={o.result} /> : <p className="text-soft">{t('out.never')}</p>}
            {may && (
              <Section title={t('out.step1')} description={t('out.step1What')}>
                <Form submit={t('out.make')} busy={begin.busy} fault={begin.fault} onSubmit={async () => setBegun(await begin.run({ range, ...(address.trim() ? { address: address.trim() } : {}) }))}>
                  <Field label={t('out.range')} required>
                    <Choice label={t('out.range')} value={range} onChange={setRange} options={[{ value: 'usual', label: t('out.usual'), hint: t('out.usualHint') }, { value: 'all', label: t('out.all'), hint: t('out.allHint') }]} />
                  </Field>
                  <Field label={t('out.address')} hint={o.addresses.length ? t('out.addressKnown', { list: o.addresses.join(', ') }) : t('out.addressNone')} required={!o.addresses.length} check={() => (!o.addresses.length && !address.trim() ? t('out.addressNeeded') : null)}>
                    <TextInput value={address} onChange={setAddress} mono />
                  </Field>
                </Form>
              </Section>
            )}
            {may && begun && (
              <Section title={t('out.step2')} description={t('out.step2What', { count: begun.ports })}>
                <div className="flex flex-col gap-4">
                  <CodeBlock label={t('out.command')} text={begun.command} />
                  <p className="text-small text-soft">{t('out.pace')}</p>
                  <Form submit={t('out.compare')} busy={finish.busy} fault={finish.fault} onSubmit={() => finish.run({ text })}>
                    <Field label={t('out.paste')} hint={t('out.pasteHint')} required check={() => (text.trim() ? null : t('out.pasteNone'))}><TextArea value={text} onChange={setText} rows={5} mono /></Field>
                  </Form>
                </div>
              </Section>
            )}
            <Disclosure title={t('out.phone')} open={finish.fault?.code === 'SEC-03-E1'}>
              <ol className="list-decimal space-y-1 pl-6">
                <li>{t('out.phone1')}</li><li>{t('out.phone2', { address: o.addresses[0] ?? t('out.yourAddress') })}</li><li>{t('out.phone3')}</li>
              </ol>
            </Disclosure>
          </div>
        )}
      </View>
    </Page>
  );
}

function Seen({ r }: { r: Result }) {
  const t = useT('sec');
  const { setParams } = useWindow();
  const wall = useCan('security.firewall');
  const bad = r.doors.filter((d) => d.verdict === 'unexpected' || d.verdict === 'danger').length;
  const silent = r.addresses.filter((a) => !a.answered);
  const rank = ['danger', 'unexpected', 'stranger', 'shielded', 'fine'];
  const doors = [...r.doors].sort((a, b) => rank.indexOf(a.verdict) - rank.indexOf(b.verdict) || a.port - b.port);
  const step = (d: Found) => {
    if (d.verdict === 'danger' && wall) return <Button small onClick={() => setParams({ section: 'firewall', port: d.port, proto: 'tcp' })}>{t('out.close')}</Button>;
    if (d.verdict === 'unexpected') return <Button small onClick={() => openApp('previews', { tab: 'ports', all: true })}>{t('out.who')}</Button>;
    return null;
  };
  return (
    <Section title={t('out.result')} description={<Time at={r.at} as="dateTime" />}>
      <div className="flex flex-col gap-3">
        <Notice tone={bad ? 'danger' : 'success'} title={bad ? t('out.bad', { count: bad }) : t('out.good')} />
        {silent.length > 0 && <Notice tone="warning" title={t('out.silent', { list: silent.map((a) => a.address).join(', ') })}>{t('out.silentWhat')}</Notice>}
        <List label={t('out.result')} items={doors} itemKey={(d) => `${d.address} ${d.port}`} render={(d) => (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="min-w-0 flex-1 basis-64">
              <div className="flex flex-wrap items-center gap-2"><span className="font-mono font-semibold">{`${d.port}/tcp`}</span>{d.program && <span>{d.program}</span>}<State tone={tone[d.verdict]}>{t(`verdict.${d.verdict}`)}</State></div>
              <p className="text-small text-soft">{t(`verdict.${d.verdict}What`)}{d.http ? ` ${t('out.http')}` : ''}{r.addresses.length > 1 && ` ${d.address}`}</p>
            </div>
            {step(d)}
          </div>
        )} />
      </div>
    </Section>
  );
}
