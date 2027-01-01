import { useCallback, useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { toFault, isCancelled, useWindow, wish, type Fault, type Job } from '@/sdk';
import { Button, Checkbox, CodeBlock, Dialog, DialogView, Field, Form, List, Notice, State, TextInput } from '@/ui';
import { workOf } from './parts.tsx';
import type { Look, Schedule } from './types.ts';

/** Run it now, or say what it would do (AUT-08). One dialog names the target, the identity and what is real. */
export function RunDialog({ schedule: s, as, onClose }: { schedule: Schedule; as: 'real' | 'trial'; onClose: () => void }) {
  return as === 'trial' ? <Trial schedule={s} onClose={onClose} /> : <Real schedule={s} onClose={onClose} />;
}

function Real({ schedule: s, onClose }: { schedule: Schedule; onClose: () => void }) {
  const t = useT('aut');
  const { setParams } = useWindow();
  const asked = s.what.vars.filter((v) => v.ask);
  const [values, setValues] = useState<Record<string, string>>(() => Object.fromEntries(asked.map((v) => [v.name, v.value])));
  const missed = !!s.last && ['missed', 'interrupted', 'failed'].includes(s.last.state);
  const [counts, setCounts] = useState(missed);
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const watch = (run: string) => { setParams({ schedule: s.id, run, edit: undefined }); onClose(); };
  const go = async () => {
    setBusy(true);
    setFault(null);
    const inputs = Object.fromEntries(asked.filter((v) => values[v.name] !== v.value).map((v) => [v.name, values[v.name]!]));
    try {
      const out = await wish<{ run: string; job: Job }>('automation.run', { id: s.id, name: s.name, as: 'real', counts, ...(Object.keys(inputs).length > 0 && { inputs }) }, { confirm: { object: s.name } });
      watch(out.run);
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) setFault(f);
      setBusy(false);
    }
  };
  const running = s.running?.id ?? (fault?.code === 'AUT-RUNNING' ? String(fault.data?.['run'] ?? '') : '');
  return (
    <Dialog open alert onClose={onClose} title={t('start.title', { name: s.name })} description={t('start.body', { owner: s.ownerName, account: s.account ?? '' })}>
      {running ? (
        <Notice tone="info" title={t('start.running')} action={{ label: t('start.watch'), run: () => watch(running) }} />
      ) : (
        <Form submit={t('start.verb', { name: s.name })} cancel={t('start.keep')} onCancel={onClose} busy={busy} fault={fault} onSubmit={go}>
          {!s.mine && <Notice tone="info">{t('start.other', { owner: s.ownerName })}</Notice>}
          <CodeBlock label={t('start.what')} text={workOf(s.what)} wrap maxHeight="8rem" />
          {asked.length > 0 && <p className="font-semibold">{t('start.inputs')}</p>}
          {asked.map((v) => <Field key={v.name} label={v.name}><TextInput mono value={values[v.name] ?? ''} onChange={(x) => setValues((l) => ({ ...l, [v.name]: x }))} /></Field>)}
          {missed && <Checkbox checked={counts} onChange={setCounts} label={t('start.counts')} />}
        </Form>
      )}
    </Dialog>
  );
}

/** A look and not a change, but the class of the action wants the name confirmed: opening this dialog names it. */
function useLook(s: Schedule) {
  const [data, setData] = useState<Look>();
  const [fault, setFault] = useState<Fault | null>(null);
  const { id, name } = s;
  const load = useCallback(() => {
    setFault(null);
    wish<{ look: Look }>('automation.run', { id, name, as: 'trial' }, { confirm: { object: name } }).then((o) => setData(o.look), (e: unknown) => setFault(toFault(e)));
  }, [id, name]);
  useEffect(load, [load]);
  return { data, fault, loading: !data && !fault, retry: load };
}

function Trial({ schedule: s, onClose }: { schedule: Schedule; onClose: () => void }) {
  const t = useT('aut');
  const look = useLook(s);
  return (
    <Dialog open onClose={onClose} title={t('look.title', { name: s.name })} footer={<Button onClick={onClose}>{t('look.close')}</Button>}>
      <DialogView state={look} skeleton="text">
        {(l) => (
          <div className="flex flex-col gap-4">
            <p className="text-soft">{t('look.as', { account: l.as })}</p>
            <List label={t('look.title', { name: s.name })} items={l.steps} itemKey={(x) => x.name} render={(x) => (
              <div className="flex flex-col gap-1">
                <span className="flex flex-wrap items-center justify-between gap-2">
                  <span className="min-w-0 font-semibold [overflow-wrap:anywhere]">{x.name === 'Surroundings' ? t('look.surroundings') : x.name}</span>
                  <State tone={!x.tried ? 'off' : x.ok ? 'success' : 'danger'}>{t(!x.tried ? 'look.skipped' : x.ok ? 'look.tried' : 'look.wrong')}</State>
                </span>
                <ul className="text-soft">{x.says.map((y) => <li key={y} className="[overflow-wrap:anywhere]">{y}</li>)}</ul>
              </div>
            )} />
            {l.note && <Notice tone="warning" title={l.note.message}>{l.note.next}</Notice>}
          </div>
        )}
      </DialogView>
    </Dialog>
  );
}
