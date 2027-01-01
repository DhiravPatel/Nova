import { useState } from 'react';
import { accessDialog, askForAccess, type AccessNeed } from '@/sdk/access.ts';
import { useAction } from '@/sdk/action.ts';
import { openApp } from '@/sdk/apps.ts';
import { useWish } from '@/sdk/cache.ts';
import { can, useMe } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';
import { Button, Code, DecisionView, Dialog, Field, Form, Notice, scopeLabel, Select, TextArea, View, type AccessDecision } from '@/ui';
import { raiseOpen } from './panels.ts';

const close = () => accessDialog.set(null);
const HOURS = [1, 4, 24, 72, 168, 720, 0];

/** The dialogs behind "Ask for access" and "Why?". They belong to no window, because a refusal can appear everywhere. */
export default function AccessDialogs() {
  const d = useStore(accessDialog);
  if (!d) return null;
  return d.kind === 'ask' ? <AskForm key={JSON.stringify(d.need)} need={d.need} /> : <Why need={d.need} />;
}

const place = (n: AccessNeed) => n.object && { kind: n.object.kind, id: n.object.id, env: n.object.env };
const useDecision = (n: AccessNeed) => useWish<AccessDecision>('prm.why', { permission: n.permission, object: place(n) }, { on: ['person.role-changed', 'grant.*'] });

function Why({ need }: { need: AccessNeed }) {
  const c = useCore();
  const state = useDecision(need);
  const me = useMe();
  return (
    <Dialog open onClose={close} title={c('access.whyTitle')} footer={
      <>
        {state.data && !state.data.allowed && state.data.person.id === me.person.id && <Button variant="primary" onClick={() => askForAccess(need)}>{c('access.ask')}</Button>}
        <Button onClick={close}>{c('close')}</Button>
      </>
    }>
      <View state={state} skeleton="text">{(d) => <DecisionView decision={d} />}</View>
    </Dialog>
  );
}

function AskForm({ need }: { need: AccessNeed }) {
  const c = useCore();
  // Only for the words: the request also works if this answer is missing.
  const why = useDecision(need).data;
  const raised = useMe().raised;
  const [hours, setHours] = useState('24');
  const [reason, setReason] = useState('');
  const show = () => { close(); openApp('people', { tab: 'requests' }); };
  const send = useAction<Record<string, unknown>>('prm.request.make', {
    faults: 'inline', invalidate: 'prm.requests.list',
    onDone: () => {
      close();
      notify({ tone: 'success', text: c('access.request.done'), action: { label: c('access.request.show'), run: show } });
    },
  });
  const length = [...reason.trim()].length;
  const open = send.fault?.code === 'PRM-07-E2';
  return (
    <Dialog open sticky onClose={close} title={c('access.request.title')} description={c('access.request.about')}>
      <Form submit={c('access.request.submit')} busy={send.busy} fault={open ? null : send.fault} onCancel={close}
        onSubmit={() => send.run({ permission: need.permission, object: place(need), hours: Number(hours), reason: reason.trim(), action: need.action, back: location.hash || undefined })}>
        <div>
          <p className="[overflow-wrap:anywhere]">{why?.allows} <Code>{need.permission}</Code></p>
          {why?.place && <p className="text-soft [overflow-wrap:anywhere]">{scopeLabel(why.place)}</p>}
        </div>
        {can('access.elevate') && !raised && <Notice action={{ label: c('access.request.raiseDo'), run: () => { close(); raiseOpen.set(true); } }}>{c('access.request.raise')}</Notice>}
        {why && !why.allowed && !why.givers.length && <Notice tone="warning">{c('access.request.nobody')}</Notice>}
        <Field label={c('access.request.howLong')} hint={c('access.request.howLongHint')} required>
          <Select value={hours} onChange={setHours} options={HOURS.map((h) => ({ value: String(h), label: h >= 24 ? c('access.request.days', { days: h / 24 }) : c('access.request.hours', { hours: h }) }))} />
        </Field>
        <Field label={c('access.request.reason')} hint={c('access.request.reasonHint')} required check={() => (length > 500 ? c('access.request.reasonLong') : length > 0 && length < 10 ? c('access.request.reasonShort') : null)}>
          <TextArea value={reason} onChange={setReason} rows={3} autoFocus />
        </Field>
        {open && <Notice tone="warning" title={send.fault!.message} action={{ label: c('access.request.show'), run: show }}>{send.fault!.next}</Notice>}
      </Form>
    </Dialog>
  );
}
