import { AlarmClockOff, CircleCheck, Hand, Info, SlidersHorizontal } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { canOpenObject, format, openObject, useAction, useCan, useWindow, useWish, type WishState } from '@/sdk';
import { Badge, Button, Dialog, Empty, Field, Form, List, Menu, Page, Section, State, Table, TextArea, Time, View, type MenuItem } from '@/ui';
import { tones, type Alert, type AlertDetail, type Overview } from './types.ts';

export const stateText = (t: T, a: Alert) => t(`state.${a.state}`, { name: a.by ?? '', time: a.until ? format.dateTime(a.until) : '' });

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
              : <Section title={t('open')}><div className="flex flex-col gap-3">{o.open.map((a) => <OpenAlert key={a.id} a={a} onShow={() => show(a)} reload={state.retry} />)}</div></Section>}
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

function useAnswers(reload: () => unknown) {
  const t = useT('alr');
  const o = { invalidate: ['alerts.get', 'alerts.overview'], onDone: () => void reload() };
  const take = useAction<{ id: string }>('alerts.take', { ...o, done: () => t('took') });
  const postpone = useAction<{ id: string; minutes: number }, Alert>('alerts.postpone', { ...o, done: (a) => t('postponed', { time: format.dateTime(a.until ?? NaN) }) });
  return { take, postpone, later: (a: Alert): MenuItem[] => [60, 480, 1440, 10_080].map((m) => ({ label: t(`for.${m}`), run: () => postpone.run({ id: a.id, minutes: m }) })) };
}

function OpenAlert({ a, onShow, reload }: { a: Alert; onShow: () => void; reload: () => unknown }) {
  const t = useT('alr');
  const { setParams } = useWindow();
  const respond = useCan('alerts.respond');
  const manage = useCan('alerts.manage');
  const act = useAnswers(reload);
  return (
    <article aria-label={a.title} className="flex flex-col gap-2 rounded-md border border-line bg-raised p-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <State tone={tones[a.severity]}>{t(`severity.${a.severity}`)}</State>
        <span className="text-soft">{t('since', { time: format.dateTime(a.began) })}</span>
        {a.returned > 0 && <Badge>{t('returned', { count: a.returned })}</Badge>}
        {a.state !== 'open' && <Badge tone="info">{stateText(t, a)}</Badge>}
      </div>
      <h3 className="text-read font-semibold [overflow-wrap:anywhere]">{a.title}</h3>
      {a.detail && <p>{a.detail}</p>}
      <p className="text-soft">{t('first', { step: a.first })}</p>
      <div className="flex flex-wrap gap-2">
        {canOpenObject(a.object) && a.object.kind !== 'server' && <Button variant="primary" onClick={() => openObject(a.object)}>{t('show', { name: a.object.name })}</Button>}
        {respond && a.state === 'open' && <Button icon={Hand} busy={act.take.busy} onClick={() => act.take.run({ id: a.id })}>{t('take')}</Button>}
        {respond && a.state === 'open' && <Menu trigger={<Button icon={AlarmClockOff} busy={act.postpone.busy}>{t('postpone')}</Button>} items={act.later(a)} />}
        <Button variant="quiet" icon={Info} onClick={onShow}>{t('details')}</Button>
        {manage && <Button variant="quiet" icon={SlidersHorizontal} onClick={() => setParams({ tab: 'rules', rule: a.rule })}>{t('rule')}</Button>}
      </div>
    </article>
  );
}

function Detail({ id, onClose, reload }: { id: string; onClose: () => void; reload: () => unknown }) {
  const t = useT('alr');
  const respond = useCan('alerts.respond');
  const alert = useWish<AlertDetail>('alerts.get', { id });
  const [note, setNote] = useState('');
  const close = useAction<{ id: string; note: string }>('alerts.close', { faults: 'inline', invalidate: ['alerts.get', 'alerts.overview'], done: () => t('closed'), onDone: () => { void reload(); onClose(); } });
  const a = alert.data;
  const number = (v: number) => (a?.unit === 'percent' ? format.percent(v / 100) : format.number(v));
  return (
    <Dialog open onClose={onClose} title={a?.title ?? t('details')} description={a ? `${t(`severity.${a.severity}`)}. ${stateText(t, a)}. ${t('since', { time: format.dateTime(a.began) })}.` : undefined}
      footer={a?.state === 'resolved' && respond ? undefined : <Button onClick={onClose}>{t('detail.done')}</Button>}>
      <View state={alert} skeleton="text">
        {(d) => (
          <div className="flex flex-col gap-4">
            {d.detail && <p>{d.detail}</p>}
            {d.threshold > 0 && <p>{t('detail.value', { value: number(d.value), worst: number(d.worst), limit: number(d.threshold) })}</p>}
            <p>{t('first', { step: d.first })}</p>
            {d.note && <p className="rounded-md bg-sunken p-3 whitespace-pre-wrap">{d.note}</p>}
            <section>
              <h3 className="mb-1 font-semibold">{t('detail.history')}</h3>
              <List label={t('detail.history')} items={d.history} itemKey={(s) => s.at + s.after}
                render={(s) => <span className="flex flex-wrap justify-between gap-x-4"><span>{s.person ? t('step.by', { text: t(`step.${s.after}`), name: s.person }) : t(`step.${s.after}`)}{s.note && s.after !== 'closed' && <span className="text-soft"> {s.note}</span>}</span><span className="text-soft">{format.dateTime(s.at)}</span></span>} />
            </section>
            {d.earlier.length > 0 && (
              <section>
                <h3 className="mb-1 font-semibold">{t('detail.earlier')}</h3>
                <List label={t('detail.earlier')} items={d.earlier} itemKey={(e) => e.id} render={(e) => <><span className="text-soft">{format.dateTime(e.opened)}</span> {e.note || stateText(t, e)}</>} />
              </section>
            )}
            {d.state === 'resolved' && respond && (
              <Form submit={t('close')} onCancel={onClose} busy={close.busy} fault={close.fault} onSubmit={() => close.run({ id, note })}>
                <Field label={t('noteLabel')} hint={t('noteHint')}><TextArea value={note} onChange={setNote} /></Field>
              </Form>
            )}
          </div>
        )}
      </View>
    </Dialog>
  );
}
