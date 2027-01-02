import { RefreshCw } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, invalidate, openApp, useCan, useWish } from '@/sdk';
import { Badge, Button, Bytes, CopyButton, Disclosure, FaultNotice, KeyValue, List, Notice, Page, Section, State, Switch, Time, View } from '@/ui';
import type { Address, Card, Hint, Overview, Path, Way } from './types.ts';

/** Which address is right for what, and whether the way out works (NET-01). */
export function Addresses() {
  const t = useT('net');
  const [all, setAll] = useState(false);
  const path = useWish<Path>('network.path', {}, { keep: true, on: 'setting.changed' });
  const state = useWish<Overview>('network.get', { show: all ? 'all' : 'important' }, { keep: true, on: 'setting.changed' });
  // What the test has found changes the page, so it is read again after it.
  const at = path.data?.at;
  useEffect(() => { if (at) invalidate('network.get'); }, [at]);
  return (
    <Page>
      <View state={state}>
        {(o) => (
          <div className="max-w-4xl p-(--pad)">
            <Section title={t('address.title')} description={t('address.what')}>
              <div className="flex flex-col gap-3">
                {path.data?.problem && <Notice tone="warning" title={path.data.problem.message}>{path.data.problem.next}</Notice>}
                {o.hints.filter((h) => h.id !== 'no-internet' || !path.data?.problem).map((h) => <Found key={h.id} hint={h} />)}
                {o.addresses.length === 0 ? <p className="text-soft">{t('address.none')}</p> : <List label={t('address.title')} items={o.addresses} itemKey={(a) => `${a.address} ${a.card ?? ''}`} render={(a) => <Line a={a} provider={o.provider} />} />}
                {!path.data && path.loading && <p role="status"><State tone="busy">{t('address.looking')}</State></p>}
              </div>
            </Section>
            <Section title={t('way.title')} description={path.data && <>{t('way.tested')} <Time at={path.data.at} /></>} actions={<Button icon={RefreshCw} busy={path.loading} onClick={path.retry}>{t('way.again')}</Button>}>
              {path.data ? <WayOut p={path.data} /> : path.fault ? <FaultNotice fault={path.fault} retry={path.retry} /> : <State tone="busy">{t('way.testing')}</State>}
            </Section>
            <Section title={t('card.title')} actions={(o.folded > 0 || all) && <Switch checked={all} onChange={setAll} label={o.folded > 0 ? t('card.folded', { count: o.folded }) : t('card.all')} />}>
              <List label={t('card.title')} items={o.cards} itemKey={(c) => c.name} render={(c) => <CardLine c={c} />} />
            </Section>
            <Section title={t('names.title')} description={t('names.what')}>
              <KeyValue items={[
                { label: t('names.host'), value: o.host, copy: o.host },
                { label: t('names.servers'), value: o.servers.join(', ') || t('names.none') },
                ...(o.search.length ? [{ label: t('names.search'), value: o.search.join(', ') }] : []),
              ]} />
            </Section>
          </div>
        )}
      </View>
    </Page>
  );
}

function Found({ hint }: { hint: Hint }) {
  const t = useT('net');
  const cloud = useCan('cloud.read');
  const act = ['address-changes', 'provider-differs'].includes(hint.id) && cloud ? { label: t('hint.toCloud'), run: () => openApp('cloud', { tab: 'machine' }) } : undefined;
  return <Notice tone={hint.tone} title={t(`hint.${hint.id}`, hint.data)} action={act}>{t(`hint.${hint.id}-what`, hint.data)}</Notice>;
}

function Line({ a, provider }: { a: Address; provider?: string }) {
  const t = useT('net');
  return (
    <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-1">
      <div className="min-w-0 flex-1 basis-64">
        <span className="flex flex-wrap items-center gap-1.5">
          <span className="font-mono font-semibold [overflow-wrap:anywhere]">{a.address}</span><CopyButton text={a.address} />
          {a.nova && <Badge tone="info">{t('address.nova')}</Badge>}
          {a.changes && <Badge tone="warning">{t(`address.changes.${a.changes}`)}</Badge>}
        </span>
        <p>{t(`use.${a.use}`, { provider: provider || t('address.somebody'), inner: a.inner ?? '' })}</p>
      </div>
      <span className="text-small text-soft">{[t(a.family === 6 ? 'address.newer' : 'address.usual'), a.card].filter(Boolean).join(', ')}</span>
    </div>
  );
}

function WayOut({ p }: { p: Path }) {
  const t = useT('net');
  const say = (w: Way) => <State tone={w.state === 'works' ? 'success' : w.state === 'silent' ? 'warning' : 'off'}>{w.state === 'works' ? t('way.works', { time: format.duration(Math.max(1, Math.round(w.ms))) }) : t(`way.${w.state}`)}</State>;
  return (
    <KeyValue items={[
        { label: t('address.usual'), value: say(p.v4) },
        { label: t('address.newer'), value: say(p.v6) },
        ...(p.v6.state === 'works' ? [{ label: t('way.inward'), value: t(p.inward6 === 'yes' ? 'way.inwardYes' : 'way.inwardUnknown') }] : []),
        { label: t('way.seen'), value: p.asked ? [...p.v4Seen, ...p.v6Seen].join(', ') || t('way.seenNot') : t('way.notAsked') },
      ]} />
  );
}

function CardLine({ c }: { c: Card }) {
  const t = useT('net');
  const ways = [c.gateway4, c.gateway6].filter(Boolean).join(', ');
  return (
    <div>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
        <span className="flex min-w-0 flex-wrap items-center gap-2"><span className="font-mono font-semibold">{c.name}</span><span>{t(`card.kind.${c.kind}`)}</span>{c.internet && <Badge tone="info">{t('card.internet')}</Badge>}</span>
        <State tone={c.up ? 'success' : 'off'}>{t(c.up ? 'card.up' : 'card.down')}</State>
      </div>
      <p className="text-small text-soft">{t('card.use')} <Bytes value={c.received} /> {t('card.in')}, <Bytes value={c.sent} /> {t('card.out')}</p>
      <Disclosure title={t('card.more')}>
        <KeyValue items={[
          { label: t('card.addresses'), value: c.addresses.map((a) => `${a.address}/${a.bits}`).join(', ') || t('names.none') },
          ...(ways ? [{ label: t('card.gateway'), value: ways }] : []),
          { label: t('card.speed'), value: c.speedMb ? t('card.mbit', { speed: format.number(c.speedMb) }) : t('card.untold') },
          { label: t('card.mtu'), value: t('card.bytes', { count: c.mtu }) },
          ...(c.hardware ? [{ label: t('card.hardware'), value: c.hardware }] : []),
          { label: t('card.errors'), value: format.number(c.errors) },
          ...(c.devices.length ? [{ label: t('card.devices'), value: c.devices.join(', ') }] : []),
        ]} />
      </Disclosure>
    </div>
  );
}
