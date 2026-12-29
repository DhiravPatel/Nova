import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan } from '@/sdk';
import { Button, Code, Dialog, Field, Form, Notice, NumberInput, Time } from '@/ui';
import type { Change, Service } from './types.ts';

/** A restart of a service on which the way into the server depends. */
export function VitalRestart({ service, minutes: usual, onClose }: { service: Service; minutes: number; onClose: () => void }) {
  const t = useT('svc');
  const [minutes, setMinutes] = useState<number | null>(usual);
  const go = useAction<{ unit: string; minutes: number }, Change>('services.restart-vital', {
    faults: 'inline', onDone: onClose, ask: () => ({ title: t('vital.sure', { name: service.name }), body: t('vital.sureBody'), verb: t('ask.restart.verb', { name: service.name }), keep: t('ask.keep') }),
  });
  return (
    <Dialog open onClose={onClose} title={t('vital.title', { name: service.name })} description={t(`vital.${service.vital as 'ssh'}`)}>
      <Form submit={t('vital.go')} fault={go.fault} busy={go.busy} onCancel={onClose} onSubmit={() => minutes && go.run({ unit: service.unit, minutes })}>
        <ol className="list-decimal space-y-1 pl-6">
          <li>{t('vital.step1')}</li><li>{t('vital.step2')}</li><li>{t('vital.step3')}</li>
        </ol>
        <Field label={t('vital.time')} hint={t('vital.timeHint')} check={() => (minutes === null || minutes < 1 || minutes > 10 ? t('vital.timeWrong') : null)}>
          <NumberInput value={minutes} onChange={setMinutes} min={1} max={10} unit={t('vital.minutes')} />
        </Field>
      </Form>
    </Dialog>
  );
}

/** Counts down by the time that the server has said, so a wrong clock in the browser does not matter. */
function useLeft(c: Change): number {
  const [left, setLeft] = useState(c.left);
  useEffect(() => {
    const end = performance.now() + c.left * 1000;
    const tick = () => setLeft(Math.max(0, Math.round((end - performance.now()) / 1000)));
    tick();
    const x = setInterval(tick, 1000);
    return () => clearInterval(x);
  }, [c.left]);
  return left;
}

/** The change that waits, above everything else. */
export function Waiting({ change }: { change: Change }) {
  const t = useT('svc');
  const left = useLeft(change);
  const may = useCan('services.edit');
  const keep = useAction<{ id: string }, Change>('services.confirm', { faults: 'inline', done: (c) => t('timer.kept', { name: name(c) }) });
  const back = useAction<{ id: string }, Change>('services.take-back', { done: (c) => t('timer.taken', { name: name(c) }) });
  return (
    <Notice tone="warning" title={t('timer.title', { name: name(change) })}>
      <p role="timer" aria-live="off" className="text-title tabular-nums">{left > 0 ? t('timer.left', { time: format.duration(left * 1000) }) : t('timer.now')}</p>
      <p>{t('timer.how')} {t('timer.console')}</p>
      <p>{t('timer.shell')} <Code>{'sudo nova confirm'}</Code></p>
      {may ? (
        <>
          {keep.fault && <p role="alert" className="font-semibold">{keep.fault.message} {keep.fault.next}</p>}
          <div className="mt-2 flex flex-wrap gap-2">
            <Button variant="primary" busy={keep.busy} onClick={() => keep.run({ id: change.id })}>{t('timer.confirm')}</Button>
            <Button busy={back.busy} onClick={() => back.run({ id: change.id })}>{t('timer.back')}</Button>
          </div>
        </>
      ) : <p>{t('timer.others')}</p>}
    </Notice>
  );
}

const name = (c: Change) => c.unit.replace(/\.service$/, '');

/** What the timer took back, with what was put back. */
export function Reverted({ change, onClose, onOpen }: { change: Change; onClose: () => void; onOpen: () => void }) {
  const t = useT('svc');
  return (
    <Notice tone={change.state === 'broken' ? 'danger' : 'warning'} onClose={onClose} action={{ label: t('timer.look'), run: onOpen }}
      title={change.state === 'broken' ? t('timer.broken', { name: name(change) }) : t(`timer.why.${change.reason as 'timer'}`)}>
      <p>{t('timer.what', { action: change.action, name: name(change) })} <Time at={change.settled} /></p>
      <p>{t('timer.restored', { names: change.restored.join(', ') })}</p>
      {change.trouble?.map((x) => <p key={x} className="[overflow-wrap:anywhere]">{x}</p>)}
    </Notice>
  );
}
