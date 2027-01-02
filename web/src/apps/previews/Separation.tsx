import { useState } from 'react';
import { useT } from '@/i18n';
import { isCancelled, toFault, useAction, useCan, useWish, type Fault } from '@/sdk';
import { Button, Code, FaultNotice, KeyValue, List, Notice, Page, Section, State, Time, View } from '@/ui';
import { NoAnswer, testBorder } from './border.ts';
import { Name } from './Name.tsx';
import { TunnelHint } from './parts.tsx';
import type { Border, Separation as S } from './types.ts';

/** Shows and proves that a preview cannot reach NOVA (PRV-04). */
export function Separation() {
  const t = useT('prv');
  const owner = useCan('server.connection');
  const share = useCan('previews.share');
  const state = useWish<S>('previews.separation', {}, { keep: true });
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<Fault>();
  const [silent, setSilent] = useState(false);
  const flip = useAction<{ kind: string; on: boolean }, S>('previews.separation.set', {
    onDone: () => state.retry(), ask: (x) => ({ title: t(x.on ? 'border.askOn' : 'border.askOff'), body: t(x.on ? 'border.askOnBody' : 'border.askOffBody'), verb: t(x.on ? 'border.on' : 'border.off'), keep: t('border.keep') }),
  });
  const test = async () => {
    setBusy(true); setFault(undefined); setSilent(false);
    try {
      await testBorder();
    } catch (e) {
      if (e instanceof NoAnswer) setSilent(true);
      else if (!isCancelled(e)) setFault(toFault(e));
    }
    setBusy(false);
    await state.retry();
  };
  return (
    <Page>
      <View state={state} skeleton="text">
        {(s) => (
          <div className="flex max-w-3xl flex-col gap-6 p-(--pad)">
            {s.off ? (
              <Notice tone="danger" title={t(s.off.reason === 'border' ? 'border.offBorder' : 'border.offPerson')}>
                <p>{t('border.offBy', { name: s.off.by })} <Time at={s.off.at} /></p>
              </Notice>
            ) : <Notice tone={s.proven ? 'success' : 'info'} title={t(s.proven ? 'border.proven' : 'border.untested')} />}
            <p className="text-read">{t('border.what')}</p>
            {silent && <TunnelHint gate={s.ports[0] ?? 8444} retry={test} />}
            {fault && <FaultNotice fault={fault} />}
            <div className="flex flex-wrap gap-2">
              <Button variant="primary" busy={busy} onClick={test}>{t('border.test')}</Button>
              {owner && s.off?.reason !== 'border' && <Button busy={flip.busy} onClick={() => flip.run({ kind: 'local-ports', on: !!s.off })}>{t(s.off ? 'border.on' : 'border.off')}</Button>}
            </div>
            {s.last && <Last b={s.last} />}
            <Section title={t('border.how')}>
              <KeyValue items={[{ label: t('border.kind'), value: t('border.localPorts') }, { label: t('border.ports'), value: <Code>{s.ports.join(', ')}</Code> }]} />
            </Section>
            {(owner || share) && <Name />}
          </div>
        )}
      </View>
    </Page>
  );
}

function Last({ b }: { b: Border }) {
  const t = useT('prv');
  return (
    <Section title={t('border.last')} description={<>{t('border.lastBy', { name: b.by })} <Time at={b.at} as="dateTime" /></>}>
      <List label={t('border.last')} items={b.results} itemKey={(r) => r.way} render={(r) => (
        <div className="flex flex-col gap-0.5">
          <div className="flex flex-wrap items-center gap-2"><State tone={r.crossed ? 'danger' : 'success'}>{t(r.crossed ? 'border.crossed' : 'border.held')}</State><span>{t(`way.${r.way as 'cookie'}`)}</span></div>
          {r.detail && <span className="text-small text-soft">{t('border.said')} <Code>{r.detail}</Code></span>}
        </div>
      )} />
      <p className="text-small text-soft [overflow-wrap:anywhere]">{t('border.where', { desktop: b.desktop, origin: b.origin })}</p>
    </Section>
  );
}
