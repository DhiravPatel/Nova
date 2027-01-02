import { useT } from '@/i18n';
import { format, useAction, useWindow, useWish } from '@/sdk';
import { Badge, Button, Disclosure, List, Notice, Page, PlainTable, Section, Segmented, Select, State, Time, Toolbar, View } from '@/ui';
import { word } from './shared.tsx';
import type { Visit, Visits } from './types.ts';

const list = 'security.signins.list';
const shows = ['successful', 'failed', 'all'], periods = ['day', 'week', 'month', 'quarter', 'year'];

/** Who came in, how and from where (SEC-07). */
export function Signins() {
  const t = useT('sec');
  const { params, setParams } = useWindow();
  const show = shows.find((s) => s === params.show) ?? 'successful';
  const period = periods.find((s) => s === params.period) ?? 'week';
  const person = typeof params.person === 'string' ? params.person : '';
  const state = useWish<Visits>(list, { show, period, person }, { on: 'login.unusual', keep: true });
  return (
    <Page toolbar={
      <Toolbar label={t('visit.filter')}>
        <Segmented label={t('visit.show')} value={show} onChange={(v) => setParams({ show: v })} options={shows.map((v) => ({ value: v, label: t(`visit.shows.${v}`) }))} />
        <Select small label={t('visit.period')} value={period} onChange={(v) => setParams({ period: v })} options={periods.map((v) => ({ value: v, label: t(`visit.periods.${v}`) }))} />
        {person && <Button small onClick={() => setParams({ person: undefined })}>{t('visit.everyone')}</Button>}
      </Toolbar>
    }>
      <View state={state} partial={state.data?.more ? { missing: t('visit.older') } : null}>
        {(v) => (
          <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
            <p className="text-read">{t('visit.what')}</p>
            {v.trouble && <Notice tone="warning" title={t('visit.trouble')}>{v.trouble}</Notice>}
            {v.problem && (
              <Notice tone="danger" title={t('visit.gap', { count: v.gaps.length })}>
                <p>{t('visit.gapWhat')}</p>
                <ul>{v.gaps.slice(0, 10).map((g) => <li key={g.from + g.to}>{g.start ? t('visit.gapStart', { to: format.dateTime(g.to) }) : t('visit.gapLine', { from: format.dateTime(g.from), to: format.dateTime(g.to) })}</li>)}</ul>
              </Notice>
            )}
            <Section title={t('visit.list')} description={v.since && <>{t('visit.since')} <Time at={v.since} as="date" /></>}>
              {v.visits.length === 0
                ? <p className="text-soft">{show === 'successful' && period === 'year' && !person ? t('visit.first') : t('visit.none')}</p>
                : <List label={t('visit.list')} items={v.visits} itemKey={(x) => x.id} render={(x) => <Line v={x} />} />}
            </Section>
            {v.failures.length > 0 && (
              <Section title={t('visit.failures')} description={t('visit.failuresWhat')}>
                <PlainTable label={t('visit.failures')} head={[t('visit.day'), t('visit.service'), t('visit.attempts'), t('visit.origins')]}
                  rows={v.failures.slice(0, 31).map((f) => ({ key: f.day + f.service, cells: [<Time key="d" at={f.day} as="date" />, word(t, 'service', f.service), format.number(f.count), format.number(f.origins)] }))} />
              </Section>
            )}
            <Disclosure title={t('visit.marksTitle')}><p>{t('visit.marksWhat')}</p></Disclosure>
          </div>
        )}
      </View>
    </Page>
  );
}

function Line({ v }: { v: Visit }) {
  const t = useT('sec');
  const ask = useAction<{ id: string }>('security.signins.ask', { invalidate: list, done: () => t('visit.asked', { name: v.name || v.account }) });
  const mine = useAction<{ id: string }>('security.signins.mine', { invalidate: list, done: () => t('visit.thanks') });
  const other = useAction<{ id: string }>('security.signins.other', { invalidate: list, done: () => t('visit.warned') });
  const who = v.name || v.account || t('visit.nobody');
  const how = v.kind === 'raise' ? t('visit.raise', { as: v.as, program: v.program || '–' }) : t(`visit.kind.${v.kind}`, { method: word(t, 'visit.method', v.method) });
  return (
    <div className="flex flex-wrap items-start justify-between gap-2">
      <div className="min-w-0 flex-1 basis-64">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-semibold [overflow-wrap:anywhere]">{who}</span>
          {v.name && v.account && <span className="text-soft">{v.account}</span>}
          {v.failed && <State tone="warning">{t('visit.failed')}</State>}
          {v.marks.map((m) => <Badge key={m} tone="warning">{word(t, 'visit.mark', m)}</Badge>)}
          {v.full && v.kind !== 'raise' && <Badge>{t('visit.full')}</Badge>}
        </div>
        <p className="[overflow-wrap:anywhere]">{how}{v.from && ` ${t('visit.from', { from: v.from })}`}{v.device && `, ${v.device}`}</p>
        <p className="text-small text-soft">
          {v.count > 1 ? <>{t('visit.times', { count: v.count })} <Time at={v.at} as="dateTime" /> – <Time at={v.last} as="time" /></> : <Time at={v.at} as="dateTime" />}
          {v.ended && ` · ${t('visit.lasted', { time: format.duration(Math.max(0, Date.parse(v.ended) - Date.parse(v.at))) })}`}
          {v.key && ` · ${t('visit.byKey')}`}
        </p>
        {v.answer === 'mine' && <State tone="success">{t('visit.wasMine')}</State>}
        {v.answer === 'other' && <State tone="danger">{t('visit.wasOther')}</State>}
        {v.answer === 'asked' && !v.mine && <State tone="busy">{t('visit.waiting')}</State>}
      </div>
      {v.mine && !v.failed && (v.answer === 'asked' || (v.marks.length > 0 && !v.answer)) ? (
        <div className="flex flex-wrap gap-2">
          <Button small busy={mine.busy} onClick={() => mine.run({ id: v.id })}>{t('visit.itWasMe')}</Button>
          <Button small variant="danger" busy={other.busy} onClick={() => other.run({ id: v.id })}>{t('visit.itWasNot')}</Button>
        </div>
      ) : !v.mine && v.person && !v.failed && !v.answer && <Button small busy={ask.busy} aria-label={t('visit.askOf', { name: who })} onClick={() => ask.run({ id: v.id })}>{t('visit.ask')}</Button>}
    </div>
  );
}
