import { ShieldAlert } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { askForAccess } from '@/sdk/access.ts';
import { useAction } from '@/sdk/action.ts';
import { openApp } from '@/sdk/apps.ts';
import { useWish } from '@/sdk/cache.ts';
import { format } from '@/sdk/format.ts';
import { useMe, type Me } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { refreshMe } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';
import { Button, Dialog, DialogView, Field, Form, Notice, NumberInput, TextInput } from '@/ui';
import { raiseOpen } from './panels.ts';

interface Raise { entitled: boolean; strong: boolean; longest: number; reasonNeeded: boolean }
const SHORTEST = 5;

/** The coloured edge above everything, as long as somebody works with raised rights (PRM-08). */
export function RaisedEdge() {
  const c = useCore();
  const raised = useMe().raised;
  const id = raised?.id;
  const before = useRef(id);
  useEffect(() => {
    if (before.current && !id) notify({ key: 'raised', text: c('raise.ended') });
    before.current = id;
  }, [id, c]);
  return raised ? <Strip key={raised.id} raised={raised} /> : null;
}

function Strip({ raised }: { raised: NonNullable<Me['raised']> }) {
  const c = useCore();
  const [now, setNow] = useState(Date.now());
  const until = new Date(raised.until).getTime();
  const over = now >= until;
  useEffect(() => {
    // Close to the full second, so that the end is seen within one.
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, []);
  useEffect(() => {
    if (!over) return;
    void refreshMe();
    // The clock of this computer may be ahead; the server decides about the end.
    const t = setInterval(() => void refreshMe(), 5000);
    return () => clearInterval(t);
  }, [over]);
  const end = useAction('prm.raise.end', { onDone: () => void refreshMe() });
  return (
    <section aria-label={c('raise.strip', { time: format.time(until) })} data-raised="" className="relative z-(--z-bar) flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-t-4 border-warning bg-raised px-3 py-1">
      <ShieldAlert size={17} aria-hidden className="text-warning" />
      <p role="status" className="font-semibold">{c('raise.strip', { time: format.time(until) })}</p>
      <p role="timer" className="flex-1 text-soft tabular-nums">{c('raise.left', { time: format.duration(Math.max(0, Math.ceil((until - now) / 1000)) * 1000) })}</p>
      <Button small busy={end.busy} onClick={() => void end.run({})}>{c('raise.end')}</Button>
    </section>
  );
}

export function RaiseDialog() {
  const c = useCore();
  const open = useStore(raiseOpen);
  if (!open) return null;
  return <Dialog open sticky onClose={() => raiseOpen.set(false)} title={c('raise.title')} description={c('raise.about')}><RaiseBody /></Dialog>;
}

function RaiseBody() {
  const c = useCore();
  const state = useWish<Raise>('prm.raise.get', {}, { on: ['identity.*', 'person.role-changed'] });
  const close = () => raiseOpen.set(false);
  return (
    <DialogView state={state} skeleton="text">
      {(r) => {
        if (!r.entitled) return <Notice tone="warning" action={{ label: c('raise.askFor'), run: () => { close(); askForAccess({ permission: 'access.elevate' }); } }}>{c('raise.not')}</Notice>;
        if (!r.strong) return <Notice tone="warning" action={{ label: c('raise.setUp'), run: () => { close(); openApp('account', { tab: 'methods' }); } }}>{c('raise.weak')}</Notice>;
        return <RaiseForm r={r} onClose={close} />;
      }}
    </DialogView>
  );
}

function RaiseForm({ r, onClose }: { r: Raise; onClose: () => void }) {
  const c = useCore();
  const { server } = useMe();
  const [minutes, setMinutes] = useState<number | null>(Math.min(15, r.longest));
  const [reason, setReason] = useState('');
  const start = useAction<{ minutes: number; reason: string }, { until: string }>('prm.raise.start', {
    faults: 'inline', invalidate: 'prm.raise.get',
    ask: (i) => ({ title: c('raise.ask', { server: server.name }), body: c('raise.askBody', { minutes: i.minutes }), verb: c('raise.submit'), keep: c('raise.keep') }),
    done: (o) => c('raise.done', { time: format.time(o.until) }),
    onDone: () => { void refreshMe(); onClose(); },
  });
  const wrong = minutes !== null && (!Number.isInteger(minutes) || minutes < SHORTEST || minutes > r.longest);
  return (
    <Form submit={c('raise.submit')} busy={start.busy} fault={start.fault} onCancel={onClose} onSubmit={() => start.run({ minutes: minutes!, reason: reason.trim() })}>
      <Field label={c('raise.minutes')} hint={c('raise.minutesHint', { longest: r.longest })} required check={() => (wrong ? c('raise.minutesCheck', { longest: r.longest }) : null)}>
        <NumberInput value={minutes} onChange={setMinutes} min={SHORTEST} max={r.longest} step={5} autoFocus />
      </Field>
      <Field label={c('raise.reason')} hint={c('raise.reasonHint')} required={r.reasonNeeded}><TextInput value={reason} onChange={setReason} maxLength={500} /></Field>
    </Form>
  );
}
