import { ArrowRight, BookOpen, Check, Play } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Dialog, Disclosure, Field, Form, Graph, List, Notice, State, TextArea, View } from '@/ui';
import { Answers, Faster, stateText, useAnswers } from './Alerts.tsx';
import { amount, tones, type Alert, type AlertDetail, type Brief, type Step } from './types.ts';

/** One alert with what helps against it (ALR-04). */
export function Detail({ id, onClose, reload }: { id: string; onClose: () => void; reload: () => unknown }) {
  const t = useT('alr');
  const { phone, params, setParams } = useWindow();
  const short = phone && params.view !== 'complete';
  const alert = useWish<AlertDetail>('alerts.get', { id, view: short ? 'short' : 'complete' }, { on: 'alert.*', everyMs: 30_000, keep: true });
  const act = useAnswers(reload);
  const a = alert.data;
  const over = a?.state === 'closed';
  return (
    <Dialog open onClose={onClose} size="large" title={a?.title ?? t('details')} description={a ? `${t(`severity.${a.severity}`)}. ${stateText(t, a)}. ${t('since', { time: format.dateTime(a.began) })}.` : undefined}
      footer={<><Button onClick={onClose}>{t('detail.done')}</Button>{a && <Answers a={a} act={act} />}</>}>
      <View state={alert} skeleton="text">
        {(d) => (
          <div className="flex flex-col gap-5">
            <Faster a={d} act={act} />
            {d.notice && <Notice tone={d.next ? 'warning' : 'info'} title={d.notice.message}>{[d.notice.next, d.contact.length > 0 && t('detail.contact', { list: format.list(d.contact) })].filter(Boolean).join(' ')}</Notice>}
            <div className="flex flex-col gap-2">
              {d.detail && <p>{d.detail}</p>}
              {d.threshold > 0 && <p>{t('detail.value', { value: amount(d.unit, d.value), worst: amount(d.unit, d.worst), limit: amount(d.unit, d.threshold) })}</p>}
              {d.explanation && <p>{d.explanation}</p>}
              {(d.count ?? 0) > 1 && <p>{t('times', { count: d.count! })}</p>}
              {!!d.with?.length && <p className="text-soft">{t('detail.helpers', { list: format.list(d.with) })}</p>}
            </div>
            {d.above && <Related title={t('detail.above')} list={[d.above]} />}
            {!over && <Steps d={d} reload={reload} />}
            {d.below.length > 0 && <Related title={t('detail.below')} list={d.below} />}
            {d.curve.length > 1 && (
              <Graph label={t('detail.curve')} height={150} value={(v) => amount(d.unit, v)} threshold={d.threshold > 0 ? { value: d.threshold, label: t('detail.limit') } : undefined} marks={[{ at: Date.parse(d.began), label: t('detail.began') }]}
                series={[{ id: 'value', name: t('detail.measured'), points: d.curve }]} />
            )}
            {d.changes && (
              <section>
                <h3 className="mb-1 font-semibold">{t('detail.changes')}</h3>
                {d.changes.list.length === 0 ? <p className="text-soft">{d.changes.notice?.message ?? t('detail.noChanges')}</p> : (
                  <List label={t('detail.changes')} items={d.changes.list.slice(0, 5)} itemKey={(c) => c.at + c.title + c.object.id}
                    render={(c) => <span className="flex flex-wrap justify-between gap-x-4"><span className="min-w-0 [overflow-wrap:anywhere]">{[c.title, c.object.name].filter(Boolean).join(': ')}{c.by && ` (${c.by})`} {c.near && <Badge tone="warning">{t('detail.near')}</Badge>}</span><span className="text-soft">{format.dateTime(c.at)}</span></span>} />
                )}
                {can('metrics.read') && <Button small variant="quiet" icon={ArrowRight} onClick={() => openApp('monitor', { tab: 'changes', around: d.began, ...(d.object.project ? { project: d.object.project } : {}) })}>{t('detail.allChanges')}</Button>}
              </section>
            )}
            {short && <div><Button onClick={() => setParams({ view: 'complete' })}>{t('detail.complete')}</Button></div>}
            {d.earlier.length > 0 && (
              <section>
                <h3 className="mb-1 font-semibold">{t('detail.earlier')}</h3>
                <List label={t('detail.earlier')} items={d.earlier} itemKey={(e) => e.id} render={(e) => <><span className="text-soft">{format.dateTime(e.opened)}</span> {e.note || stateText(t, e)}</>} />
              </section>
            )}
            <section>
              <h3 className="mb-1 font-semibold">{t('detail.history')}</h3>
              <List label={t('detail.history')} items={d.history.map((h, i) => ({ ...h, i }))} itemKey={(s) => String(s.i)}
                render={(s) => {
                  // The same state before and after is a note or a step, not a change.
                  const text = s.before === s.after ? (s.note ?? '') : t(`step.${s.after}`) + (s.note ? `: ${s.note}` : '');
                  return <span className="flex flex-wrap justify-between gap-x-4"><span className="min-w-0 whitespace-pre-wrap [overflow-wrap:anywhere]">{s.person ? t('step.by', { text, name: s.person }) : text}</span><span className="text-soft">{format.dateTime(s.at)}</span></span>;
                }} />
            </section>
            {!over && <Close d={d} reload={reload} onClose={onClose} />}
          </div>
        )}
      </View>
    </Dialog>
  );
}

function Related({ title, list }: { title: string; list: Brief[] }) {
  const t = useT('alr');
  const { setParams } = useWindow();
  return (
    <section>
      <h3 className="mb-1 font-semibold">{title}</h3>
      <List label={title} items={list} itemKey={(b) => b.id} onOpen={(b) => setParams({ alert: b.id })} render={(b) => <span className="flex flex-wrap gap-x-3"><State tone={tones[b.severity]}>{t(`severity.${b.severity}`)}</State><span className="min-w-0 [overflow-wrap:anywhere]">{b.title}</span></span>} />
    </section>
  );
}

function Steps({ d, reload }: { d: AlertDetail; reload: () => unknown }) {
  const t = useT('alr');
  const left = d.steps.find((s) => s.id === d.next) ?? d.steps.find((s) => !s.tried && s.may);
  return (
    <section>
      <h3 className="mb-1 font-semibold">{t('detail.steps')}</h3>
      {d.steps.length === 0 && <p>{t('first', { step: d.first })}</p>}
      <ol className="flex flex-col gap-2">{d.steps.map((s) => <OneStep key={s.id} s={s} alert={d.id} main={s.id === left?.id} reload={reload} />)}</ol>
      {d.books.length > 0 && (
        <p className="mt-3 flex flex-wrap items-center gap-2"><BookOpen size={16} aria-hidden className="text-soft" />{t('detail.books')}{d.books.map((b) => <span key={b.id} className="font-semibold">{b.name}</span>)}</p>
      )}
    </section>
  );
}

function OneStep({ s, alert, main, reload }: { s: Step; alert: string; main: boolean; reload: () => unknown }) {
  const t = useT('alr');
  const respond = useCan('alerts.respond');
  const took = useAction<{ id: string; step: string }, Alert>('alerts.step', { invalidate: ['alerts.get', 'alerts.overview'], onDone: () => void reload() });
  // The kernel asks for everything that this action needs, as at any other place.
  const run = useAction<Record<string, unknown>>(s.action ?? 'alerts.step', { done: () => t('detail.did', { step: s.text }), onDone: () => { if (respond) void took.run({ id: alert, step: s.id }); } });
  const risky = s.action && !['view', 'change'].includes(s.risk);
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1">
      {!s.may ? <span>{s.text}</span> : s.action
        ? <Button variant={main ? 'primary' : 'normal'} icon={Play} busy={run.busy} onClick={() => run.run(s.input ?? {})}>{s.text}</Button>
        : <Button variant={main ? 'primary' : 'normal'} icon={ArrowRight} onClick={() => openApp(s.app!, s.params ?? {})}>{s.text}</Button>}
      {s.tried && <Badge><Check size={12} aria-hidden /> {t('detail.tried')}</Badge>}
      <span className="text-small text-soft">{[s.effect, risky && s.may && t('detail.asks'), !s.may && (s.who?.length ? t('detail.whoMay', { list: format.list(s.who) }) : t('detail.mayNot'))].filter(Boolean).join(' ')}</span>
    </li>
  );
}

function Close({ d, reload, onClose }: { d: AlertDetail; reload: () => unknown; onClose: () => void }) {
  const t = useT('alr');
  const respond = useCan('alerts.respond');
  const [note, setNote] = useState('');
  const reads = ['alerts.get', 'alerts.overview'];
  const add = useAction<{ id: string; note: string }>('alerts.note', { faults: 'inline', invalidate: reads, done: () => t('noted'), onDone: () => setNote('') });
  const close = useAction<{ id: string; note: string }>('alerts.close', { faults: 'inline', invalidate: reads, done: () => t('closed'), onDone: () => { void reload(); onClose(); } });
  if (!respond) return null;
  if (d.state === 'resolved') {
    return (
      <Form submit={t('close')} onCancel={onClose} busy={close.busy} fault={close.fault} onSubmit={() => close.run({ id: d.id, note })}>
        <Field label={t('noteLabel')} hint={t('noteHint')}><TextArea value={note} onChange={setNote} /></Field>
      </Form>
    );
  }
  return (
    <div className="flex flex-col gap-4">
      <Form submit={t('addNote')} busy={add.busy} fault={add.fault} onSubmit={() => add.run({ id: d.id, note })}>
        <Field label={t('noteNow')} hint={t('noteHint')} required><TextArea rows={2} value={note} onChange={setNote} /></Field>
      </Form>
      <Disclosure title={t('closeAnyway')}>
        <p className="mb-2 text-soft">{t('closeAnywayHint')}</p>
        <CloseNow busy={close.busy} fault={close.fault} onClose={(reason) => close.run({ id: d.id, note: reason })} />
      </Disclosure>
    </div>
  );
}

function CloseNow({ busy, fault, onClose }: { busy: boolean; fault: ReturnType<typeof useAction>['fault']; onClose: (reason: string) => unknown }) {
  const t = useT('alr');
  const [reason, setReason] = useState('');
  return (
    <Form submit={t('close')} busy={busy} fault={fault} onSubmit={() => onClose(reason)}>
      <Field label={t('reason')} required><TextArea rows={2} value={reason} onChange={setReason} /></Field>
    </Form>
  );
}
