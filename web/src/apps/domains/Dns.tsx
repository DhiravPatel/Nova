import { RefreshCw } from 'lucide-react';
import { useT } from '@/i18n';
import { format, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, CopyButton, Disclosure, FaultNotice, Notice, PlainTable, State, Time, View } from '@/ui';
import type { Answer, Dns, DnsRecord } from './types.ts';

const tone = { right: 'success', wrong: 'danger', spreading: 'busy', missing: 'warning', shield: 'info', unknown: 'neutral' } as const;
const recordTone = { right: 'success', wrong: 'danger', missing: 'warning', extra: 'danger' } as const;

/** Asks the name servers again every 15 seconds while it is visible. */
export function DnsLive({ id, first }: { id: string; first?: Dns }) {
  const t = useT('dom');
  const state = useWish<Dns>('domains.dns', { id }, { everyMs: 15_000, on: 'domain.*' });
  return (
    <View state={state.data || !first ? state : { ...state, data: first, loading: false }} skeleton="text">
      {(d) => (
        <div className="flex flex-col gap-4">
          <DnsView d={d} />
          <p className="flex flex-wrap items-center gap-2 text-small text-soft">{t('dns.goesOn')} <span>{t('dns.asked')} <Time at={d.at} /></span><Button small icon={RefreshCw} busy={state.refreshing} onClick={state.retry}>{t('dns.again')}</Button></p>
        </div>
      )}
    </View>
  );
}

/** The part before the domain, as most providers want it. */
function hostPart(name: string, zone: string) {
  if (!zone || name === zone) return '@';
  return name.endsWith(`.${zone}`) ? name.slice(0, -zone.length - 1) : name;
}

/** Which record is needed, what is there, and who already knows it. */
export function DnsView({ d }: { d: Dns }) {
  const t = useT('dom');
  const wrong = d.records.filter((r) => r.state !== 'right');
  const right = d.records.filter((r) => r.state === 'right');
  return (
    <div className="flex flex-col gap-4">
      <div role="status"><State tone={tone[d.state]}>{t(`dns.state.${d.state}`)}</State>
        <p className="mt-1 text-soft">{d.state === 'shield' ? t('dns.shield', { name: display(d.look.shield) }) : t(`dns.body.${d.state}`)}</p>
      </div>
      {d.state === 'spreading' && d.readyAt && <Notice title={t('dns.patience', { time: format.time(d.readyAt), left: format.duration(Math.max(60_000, Date.parse(d.readyAt) - Date.now())) })}>{t('dns.patienceBody')}</Notice>}
      {d.problem && <FaultNotice fault={d.problem} />}
      {wrong.map((r) => <RecordCard key={`${r.type} ${r.name}`} r={r} zone={d.look.zone} />)}
      {wrong.length > 0 && d.provider && <Notice title={t('dns.provider', { name: display(d.provider.name) })}>{display(d.provider.help)}</Notice>}
      {wrong.length > 0 && !d.provider && d.look.zone && <p className="text-soft">{t('dns.noProvider', { zone: display(d.look.zone) })}</p>}
      {right.length > 0 && (
        <PlainTable label={t('dns.rightTitle')} head={[t('dns.right'), t('dns.type'), t('dns.value')]} rows={right.map((r) => ({ key: `${r.type} ${r.name}`, cells: [<span key="n" className="font-mono [overflow-wrap:anywhere]">{r.name}</span>, r.type, <span key="v" className="font-mono">{r.value}</span>] }))} />
      )}
      {d.self.behind && <p className="text-small text-soft">{t('dns.behind')}</p>}
      <Disclosure title={t('dns.who')} open={d.state === 'spreading'}>
        <div className="flex flex-col gap-4">
          <Answers title={t('dns.real')} body={t('dns.realBody')} list={d.look.real} />
          <Answers title={t('dns.world')} body={t('dns.worldBody')} list={d.look.world} />
        </div>
      </Disclosure>
    </div>
  );
}

function RecordCard({ r, zone }: { r: DnsRecord; zone: string }) {
  const t = useT('dom');
  const host = hostPart(r.name, zone);
  const line = (label: string, value: string, copy?: boolean) => (
    <div className="flex min-w-0 items-center gap-2"><dt className="w-14 shrink-0 text-soft">{label}</dt><dd className="flex min-w-0 items-center gap-1 font-mono"><span className="min-w-0 [overflow-wrap:anywhere]">{value}</span>{copy && <CopyButton text={value} label={t('dns.copy', { what: label })} />}</dd></div>
  );
  const remove = r.state === 'extra';
  return (
    <section aria-label={t('dns.recordOf', { type: r.type, name: r.name })} className="rounded-md border border-line bg-raised">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-2"><h3 className="font-semibold [overflow-wrap:anywhere]">{t('dns.recordOf', { type: r.type, name: r.name })}</h3><State tone={recordTone[r.state]}>{t(`dns.record.${r.state}`)}</State></div>
      <div className="grid gap-4 p-4 @xl:grid-cols-2">
        {remove ? <p>{t('dns.remove', { type: r.type })}</p> : (
          <div><h4 className="mb-1 font-semibold">{t('dns.enter')}</h4>
            <dl className="flex flex-col gap-1">{line(t('dns.type'), r.type)}{line(t('dns.name'), host, true)}{line(t('dns.value'), r.value, true)}</dl>
            {host !== r.name && <p className="mt-2 text-small text-soft">{t(host === '@' ? 'dns.at' : 'dns.full', { name: r.name })}</p>}
          </div>
        )}
        <div><h4 className="mb-1 font-semibold">{t('dns.now')}</h4>
          {r.is.length ? <ul className="font-mono">{r.is.map((v) => <li key={v} className="text-danger [overflow-wrap:anywhere]">{display(v)}</li>)}</ul> : <p className="text-soft">{t('dns.nothing')}</p>}
        </div>
      </div>
    </section>
  );
}

function Answers({ title, body, list }: { title: string; body: string; list: Answer[] }) {
  const t = useT('dom');
  const says = (a: Answer) => (a.failed ? <State tone="neutral">{t('dns.silent')}</State> : a.missing || !(a.v4.length + a.v6.length) ? <span className="text-soft">{t('dns.nothing')}</span> : <span className="font-mono">{[...a.v4, ...a.v6].map(display).join(', ')}</span>);
  return (
    <div>
      <h3 className="font-semibold">{title}</h3><p className="mb-1 text-soft">{body}</p>
      {list.length > 0 ? <PlainTable label={title} head={[t('dns.server'), t('dns.says'), t('dns.keeps')]} rows={list.map((a, i) => ({ key: `${a.server} ${i}`, cells: [display(a.where || a.server), says(a), a.ttl > 0 && !a.failed ? format.duration(a.ttl * 1000) : '–'] }))} /> : <p className="text-soft">{t('dns.noneAsked')}</p>}
    </div>
  );
}
