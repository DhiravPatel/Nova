import { AlarmClockOff, CircleCheck, Hand, Info, SlidersHorizontal, Undo2, UserPlus } from 'lucide-react';
import { useT, type T } from '@/i18n';
import { canOpenObject, format, openObject, useAction, useCan, useMe, useWindow, type WishState } from '@/sdk';
import { Badge, Button, Disclosure, Empty, FaultNotice, Menu, Notice, Page, Section, State, Table, Time, View, type MenuItem } from '@/ui';
import { Detail } from './Detail.tsx';
import { tones, type Alert, type Overview } from './types.ts';

export const stateText = (t: T, a: Alert) => t(`state.${a.state}`, { name: a.by ?? '', time: a.until ? format.dateTime(a.until) : '' });

/** A cause with everything that follows from it, so that one trouble is one entry (ALR-08). */
export function causes(list: Alert[]): { a: Alert; below: Alert[] }[] {
  const by = new Map(list.map((a) => [a.id, a]));
  const root = (a: Alert) => {
    const seen = new Set<string>();
    let x = a;
    while (x.cause && by.has(x.cause) && !seen.has(x.id)) {
      seen.add(x.id);
      x = by.get(x.cause)!;
    }
    return x;
  };
  return list.filter((a) => root(a).id === a.id).map((a) => ({ a, below: list.filter((b) => b.id !== a.id && root(b).id === a.id) }));
}

export function Alerts({ state }: { state: WishState<Overview> }) {
  const t = useT('alr');
  const { params, setParams } = useWindow();
  const show = (a: Alert) => setParams({ alert: a.id });
  return (
    <Page padded>
      <View state={state} skeleton="cards">
        {(o) => (
          <>
            {o.open.length === 0
              ? <Empty icon={CircleCheck} title={t('none.title')} body={o.lastTest ? t('none.tested', { time: format.dateTime(o.lastTest) }) : t('none.untested')} />
              : <Section title={t('open')}>
                  <div className="flex flex-col gap-3">
                    {causes(o.open).map(({ a, below }) => <OpenAlert key={a.id} a={a} below={below} onShow={show} reload={state.retry} />)}
                  </div>
                </Section>}
            <Section title={t('recent')}>
              {o.recent.length === 0 ? <p className="text-soft">{t('noRecent')}</p> : (
                <div style={{ height: `calc(${Math.min(o.recent.length, 12) + 2} * var(--row))` }}>
                  <Table label={t('recent')} rows={o.recent} rowKey={(a) => a.id} fileName={t('app.title')} onOpen={show}
                    columns={[
                      { id: 'title', header: t('col.title'), value: (a) => a.title }, { id: 'state', header: t('col.state'), value: (a) => stateText(t, a), cell: (a) => <State tone="success">{stateText(t, a)}</State>, width: 110 },
                      { id: 'severity', header: t('col.severity'), value: (a) => t(`severity.${a.severity}`), width: 100, hideBelow: 640 },
                      { id: 'resolved', header: t('col.resolved'), value: (a) => a.resolved, cell: (a) => <Time at={a.resolved} />, width: 130 },
                    ]} />
                </div>
              )}
            </Section>
          </>
        )}
      </View>
      {typeof params.alert === 'string' && <Detail id={params.alert} onClose={() => setParams({ alert: undefined })} reload={state.retry} />}
    </Page>
  );
}

const waits = [15, 60, 480, 1440, 10_080];

/** Everything a person can answer to an alert (ALR-05). */
export function useAnswers(reload: () => unknown) {
  const t = useT('alr');
  const o = { invalidate: ['alerts.get', 'alerts.overview'], onDone: () => void reload() };
  const back = (_: unknown, i: { id: string }) => ({ action: 'alerts.give-back', input: { id: i.id } });
  const take = useAction<{ id: string }, Alert>('alerts.take', { ...o, faults: 'inline', done: () => t('took'), undo: back });
  const join = useAction<{ id: string }, Alert>('alerts.join', { ...o, done: () => t('joined') });
  const give = useAction<{ id: string }, Alert>('alerts.give-back', { ...o, done: () => t('gaveBack') });
  const postpone = useAction<{ id: string; minutes: number }, Alert>('alerts.postpone', { ...o, done: (a) => t('postponed', { time: format.dateTime(a.until ?? NaN) }), undo: back });
  return { take, join, give, postpone, later: (a: Alert): MenuItem[] => waits.map((m) => ({ label: t(`for.${m}`), run: () => postpone.run({ id: a.id, minutes: m }) })) };
}

/** Take, join, postpone or give back, whatever fits the present state. */
export function Answers({ a, act }: { a: Alert; act: ReturnType<typeof useAnswers> }) {
  const t = useT('alr');
  const me = useMe().person;
  const respond = useCan('alerts.respond');
  if (!respond || a.state === 'resolved' || a.state === 'closed') return null;
  const mine = a.state === 'taken' && a.byId === me.id;
  const helps = a.with?.includes(me.name);
  return (
    <>
      {(a.state === 'open' || a.state === 'postponed') && <Button icon={Hand} busy={act.take.busy} onClick={() => act.take.run({ id: a.id })}>{t('take')}</Button>}
      {a.state === 'taken' && !mine && !helps && <Button icon={UserPlus} busy={act.join.busy} onClick={() => act.join.run({ id: a.id })}>{t('join')}</Button>}
      {a.state !== 'postponed' && <Menu trigger={<Button icon={AlarmClockOff} busy={act.postpone.busy}>{t('postpone')}</Button>} items={act.later(a)} />}
      {(mine || a.state === 'postponed') && <Button variant="quiet" icon={Undo2} busy={act.give.busy} onClick={() => act.give.run({ id: a.id })}>{t(mine ? 'giveBack' : 'endPostpone')}</Button>}
    </>
  );
}

/** Somebody was faster: joining is offered instead. */
export function Faster({ a, act }: { a: Alert; act: ReturnType<typeof useAnswers> }) {
  const t = useT('alr');
  const f = act.take.fault;
  if (!f) return null;
  if (f.code !== 'ALR-05-E1') return <FaultNotice fault={f} />;
  return <Notice title={f.message} onClose={act.take.clear} action={{ label: t('join'), run: () => { act.take.clear(); void act.join.run({ id: a.id }); } }}>{f.next}</Notice>;
}

function OpenAlert({ a, below, onShow, reload }: { a: Alert; below: Alert[]; onShow: (a: Alert) => void; reload: () => unknown }) {
  const t = useT('alr');
  const { setParams } = useWindow();
  const manage = useCan('alerts.manage');
  const act = useAnswers(reload);
  return (
    <article aria-label={a.title} className="flex flex-col gap-2 rounded-md border border-line bg-raised p-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <State tone={tones[a.severity]}>{t(`severity.${a.severity}`)}</State>
        <span className="text-soft">{t('since', { time: format.dateTime(a.began) })}</span>
        {(a.count ?? 0) > 1 && <Badge>{t('times', { count: a.count! })}</Badge>}
        {(a.many ?? 0) > 1 && <Badge>{t('many', { count: a.many! })}</Badge>}
        {a.returned > 0 && <Badge>{t('returned', { count: a.returned })}</Badge>}
        {a.held && <Badge>{t('held')}</Badge>}
        {a.state !== 'open' && <Badge tone="info">{stateText(t, a)}</Badge>}
      </div>
      <h3 className="text-read font-semibold [overflow-wrap:anywhere]">{a.title}</h3>
      {a.detail && <p>{a.detail}</p>}
      <p className="text-soft">{t('first', { step: a.first })}</p>
      <Faster a={a} act={act} />
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" icon={Info} onClick={() => onShow(a)}>{t('solve')}</Button>
        {canOpenObject(a.object) && a.object.kind !== 'server' && a.object.name && <Button onClick={() => openObject(a.object)}>{t('show', { name: a.object.name })}</Button>}
        <Answers a={a} act={act} />
        {manage && <Button variant="quiet" icon={SlidersHorizontal} onClick={() => setParams({ tab: 'rules', rule: a.rule })}>{t('rule')}</Button>}
      </div>
      {below.length > 0 && (
        <Disclosure title={t('follows', { count: below.length })} open={below.length <= 3}>
          <ul className="flex flex-col gap-1">
            {below.map((b) => (
              <li key={b.id} className="flex flex-wrap items-center gap-x-3"><State tone={tones[b.severity]}>{t(`severity.${b.severity}`)}</State><span className="min-w-0 flex-1 basis-48 [overflow-wrap:anywhere]">{b.title}</span><Button small variant="quiet" onClick={() => onShow(b)}>{t('detailsOf', { name: b.object.name || b.title })}</Button></li>
            ))}
          </ul>
        </Disclosure>
      )}
    </article>
  );
}
