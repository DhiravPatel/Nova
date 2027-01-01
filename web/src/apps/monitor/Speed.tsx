import { useT } from '@/i18n';
import { format, useWindow, useWish } from '@/sdk';
import { KeyValue, List, Notice, Page, PlainTable, Section, Segmented, Time, Toolbar, View } from '@/ui';
import { Shares, Work } from './Shares.tsx';
import { markText, percent, rate, shareName, type DiskOut, type Drive, type NetOut } from './types.ts';

const fors = ['disk', 'project', 'program'] as const;

/** Why everything feels slow (MON-06). */
export function Disk() {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const of = fors.find((v) => v === params.for) ?? 'disk';
  const out = useWish<DiskOut>('mon.disk', { for: of }, { everyMs: 10_000, keep: true });
  return (
    <Page padded>
      <View state={out} skeleton="cards">
        {(d) => {
          const braked = d.disks.find((x) => x.brake);
          return (
            <>
              <Notice tone={d.slow || braked ? 'warning' : 'success'} title={braked ? t(braked.sure ? 'disk.braked' : 'disk.maybeBraked', { name: braked.name, at: limitText(braked) }) : d.slow ? t('disk.slow') : t('disk.fine')}>
                {d.waits !== undefined && <p>{t('disk.waits', { value: percent(d.waits) })}</p>}
                {(d.slow || braked) && d.causes.length > 0 && <p>{t('disk.causes', { list: d.causes.slice(0, 3).map((c) => `${shareName(t, c)} (${rate(c.value)})`).join(', ') })}</p>}
                <Work work={d.work} />
              </Notice>
              <div className="my-4"><Segmented label={t('disk.for')} value={of} onChange={(v) => setParams({ for: v })} options={fors.map((v) => ({ value: v, label: t(`disk.by.${v}`) }))} /></div>
              {d.notice && <div className="mb-4"><Notice title={d.notice.message}>{d.notice.next}</Notice></div>}
              {of !== 'disk' ? <Shares label={t(`disk.by.${of}`)} items={d.shares} text={(s) => rate(s.value)} /> : (
                <>
                  {d.disks.length === 0 && <p className="text-soft">{t('value.noDisk')}</p>}
                  <div className="grid grid-cols-1 gap-x-8 gap-y-6 @3xl:grid-cols-2">{d.disks.map((x) => <One key={x.name} d={x} />)}</div>
                  <Section title={t('disk.most')}><Shares label={t('disk.most')} items={d.causes} text={(s) => rate(s.value)} /></Section>
                </>
              )}
            </>
          );
        }}
      </View>
    </Page>
  );
}

const limitText = (d: Drive) => (d.brake === 'bytes' ? rate(d.brakeAt) : `${format.number(d.brakeAt ?? NaN)}/s`);

function One({ d }: { d: Drive }) {
  const t = useT('mon');
  const l = d.limit;
  const limits = l && [l.ops > 0 && t('disk.limitOps', { value: format.number(l.ops) }), l.bytes > 0 && t('disk.limitBytes', { value: rate(l.bytes) }), l.left !== undefined && t('disk.left', { value: percent(l.left) })].filter(Boolean).join(', ');
  return (
    <section aria-label={d.name}>
      <h2 className="text-title font-semibold">{d.name}</h2>
      <p className="mb-2 text-soft">{[t.has(`disk.kind.${d.kind}`) ? t(`disk.kind.${d.kind}`) : d.kind, d.model, format.bytes(d.size)].filter(Boolean).join(', ')}</p>
      <KeyValue items={[
        { label: t('graph.read'), value: rate(d.read) }, { label: t('graph.write'), value: rate(d.write) }, { label: t('disk.ops'), value: d.ops === undefined ? rate(undefined) : t('disk.perSecond', { value: format.number(d.ops) }) },
        { label: t('disk.wait'), value: d.wait === undefined ? rate(undefined) : `${format.number(d.wait, 1)} ms` }, { label: t('disk.queue'), value: format.number(d.queue ?? NaN, 1) }, { label: t('disk.busy'), value: percent(d.busy) },
        { label: t('disk.limit'), value: limits || t('disk.noLimit') },
      ]} />
    </section>
  );
}

const periods = ['live', 'day', 'week', 'month'] as const;
const kinds = ['internet', 'private', 'inside'];

/** Traffic by direction and project, with what the month will bring (MON-07). */
export function Network() {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const period = periods.find((v) => v === params.span) ?? 'live';
  const out = useWish<NetOut>('mon.network', { period }, { everyMs: period === 'live' ? 5000 : 60_000, keep: true });
  return (
    <Page padded toolbar={<Toolbar label={t('tab.network')}><Segmented label={t('history.period')} value={period} onChange={(v) => setParams({ span: v })} options={periods.map((v) => ({ value: v, label: t(`net.period.${v}`) }))} /></Toolbar>}>
      <View state={out} skeleton="cards">
        {(n) => {
          const text = (v: number | undefined) => (n.period === 'live' ? rate(v) : format.bytes(v ?? NaN));
          const compared = kinds.some((k) => n.before[k]);
          return (
            <>
              {n.unusual && <div className="mb-4"><Notice tone="warning" title={t('net.unusual', { sent: format.bytes(n.unusual.sent), usual: format.bytes(n.unusual.usual) })}>{t('net.unusualHint')}</Notice></div>}
              <PlainTable label={t('net.ways')} head={[t('net.way'), t('graph.in'), t('graph.out'), ...(compared ? [t('net.before')] : [])]}
                rows={kinds.filter((k) => n.kinds[k]).map((k) => ({ key: k, cells: [t(`net.kind.${k}`), text(n.kinds[k]!.in), text(n.kinds[k]!.out), ...(compared ? [t('net.both', { in: text(n.before[k]?.in), out: text(n.before[k]?.out) })] : [])] }))} />
              <p className="mt-2 text-small text-soft">{t('net.bill')}</p>
              {n.estimate !== undefined && <p className="mt-4">{t('net.estimate', { value: format.bytes(n.estimate) })} {n.cost ? t('net.cost', { value: `${format.number(n.cost.amount, 2)} ${n.cost.currency}` }) : t('net.noCost')}</p>}
              <div className="mt-2"><Work work={n.work} /></div>
              <Section title={t('net.who')}>
                {n.notice && <p className="mb-3 text-soft">{n.notice.message}</p>}
                <Shares label={t('net.who')} items={n.shares} text={(s) => ('in' in s ? t('net.both', { in: text(Number(s.in)), out: text(Number((s as unknown as { out: number }).out)) }) : text(s.value))} />
              </Section>
              {n.backups.length > 0 && (
                <Section title={t('net.backups')} description={t('net.backupsHint')}>
                  <List label={t('net.backups')} items={n.backups} itemKey={(m) => m.at + m.object.id} render={(m) => <span className="flex flex-wrap justify-between gap-x-4"><span>{markText(t, m)}</span><span className="text-soft"><Time at={m.at} as="dateTime" /></span></span>} />
                </Section>
              )}
            </>
          );
        }}
      </View>
    </Page>
  );
}
