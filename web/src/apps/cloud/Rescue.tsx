import { Printer } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useWish } from '@/sdk';
import { Button, Field, KeyValue, Notice, Page, Section, Select, State, Time, View } from '@/ui';
import type { Rescue, Way } from './types.ts';

const providers = ['aws', 'google', 'azure', 'hetzner', 'digitalocean', 'other'];
const tone = { yes: 'success', no: 'warning', unknown: 'neutral' } as const;

/** How to reach the machine when its network is gone (CLD-10). */
export function RescuePage() {
  const t = useT('cld');
  const may = useCan('server.settings');
  const [way, setWay] = useState('');
  const state = useWish<Rescue>('cloud.rescue.get', way ? { way } : {}, { keep: true, on: 'account.changed' });
  const tried = useAction<{ worked: boolean }>('cloud.rescue.tried', { invalidate: 'cloud.rescue.get', done: () => t('rescue.noted') });
  return (
    <Page>
      <View state={state}>
        {(r) => (
          <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
            <div className="flex flex-col gap-3">
              <p className="text-read">{t('rescue.what')}</p>
              {r.problem && <Notice tone="warning" title={r.problem.message}><p>{t('rescue.account')}</p><ol className="list-decimal pl-5">{[1, 2, 3].map((n) => <li key={n}>{t(`rescue.accountStep.${n}`)}</li>)}</ol></Notice>}
              {r.unread && <Notice tone="warning" title={t('rescue.unread')}>{r.unread.message}</Notice>}
              <div className="flex flex-wrap items-end gap-4">
                <div className="w-64 max-w-full"><Field label={t('rescue.provider')} required><Select value={way || r.provider || 'other'} onChange={setWay} options={providers.map((p) => ({ value: p, label: t(`provider.${p}`) }))} /></Field></div>
                <Button icon={Printer} onClick={() => print()}>{t('rescue.print')}</Button>
              </div>
            </div>
            <div data-print="" className="flex flex-col gap-4 rounded-md border border-line p-4">
              <h2 className="text-title">{t('rescue.sheet', { server: r.server })}</h2>
              <KeyValue items={[
                { label: t('rescue.provider'), value: r.name || t('provider.other') },
                ...(r.id ? [{ label: t('machine.id'), value: r.id }] : []),
                ...(r.region ? [{ label: t('machine.region'), value: r.place ? `${r.region} (${r.place})` : r.region }] : []),
                ...(r.public.length ? [{ label: t('machine.public'), value: r.public.join(', ') }] : []),
                ...(r.accounts.length ? [{ label: t('rescue.accounts'), value: r.accounts.join(', ') }] : []),
                { label: t('rescue.password'), value: t('rescue.passwordWhere') },
                { label: t('rescue.printed'), value: format.date(Date.now()) },
              ]} />
              {r.ways.map((w, n) => <WayText key={w.id} w={w} n={n + 1} />)}
              <p className="text-small">{t('rescue.noSecrets')}</p>
            </div>
            <Section title={t('rescue.tried')} description={t('rescue.triedWhat')} actions={may && <><Button busy={tried.busy} onClick={() => tried.run({ worked: true })}>{t('rescue.worked')}</Button><Button busy={tried.busy} onClick={() => tried.run({ worked: false })}>{t('rescue.failed')}</Button></>}>
              {r.tried ? <p><State tone={r.tried.worked ? 'success' : 'danger'}>{t(r.tried.worked ? 'rescue.didWork' : 'rescue.didNot', { name: r.tried.name })}</State> <Time at={r.tried.at} as="date" />{r.due && ` ${t('rescue.again')}`}</p> : <p>{t('rescue.never')}</p>}
            </Section>
          </div>
        )}
      </View>
    </Page>
  );
}

function WayText({ w, n }: { w: Way; n: number }) {
  const t = useT('cld');
  return (
    <section>
      <h3 className="font-semibold">{n}. {t(`way.${w.id}.title`)}</h3>
      {w.network && <p>{t('rescue.network')}</p>}
      <ol className="list-decimal pl-5">{[1, 2, 3, 4].filter((i) => t.has(`way.${w.id}.${i}`)).map((i) => <li key={i}>{t(`way.${w.id}.${i}`)}</li>)}</ol>
      {!!w.needs?.length && <ul className="pt-1">{w.needs.map((x) => <li key={x.id}><State tone={tone[x.met]}>{t(`need.${x.id}.${x.met}`)}</State></li>)}</ul>}
    </section>
  );
}
