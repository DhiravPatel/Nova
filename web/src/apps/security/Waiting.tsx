import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, invalidate, useAction, useCan } from '@/sdk';
import { Button, Code, FaultNotice, Notice, Time } from '@/ui';
import type { Change } from './types.ts';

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

const every = ['security.changes', 'security.firewall.get', 'security.ssh.get', 'security.keys.list', 'security.history'];

/** The change that waits for its confirmation, above everything else, or the last one that was taken back. */
export function ChangeStrip({ changes, retry }: { changes: Change[]; retry: () => void }) {
  const t = useT('sec');
  const [seen, setSeen] = useState<string[]>([]);
  const open = changes.find((c) => c.state === 'waiting');
  const day = Date.now() - 86_400_000;
  const back = open ? undefined : changes.find((c) => (c.state === 'returned' || c.state === 'broken') && c.reason !== 'person' && Date.parse(c.settled ?? '') > day && !seen.includes(c.id));
  if (open) return <div className="shrink-0 p-(--pad)"><Waiting key={open.id} change={open} retry={retry} /></div>;
  if (!back) return null;
  return (
    <div className="shrink-0 p-(--pad)">
      <Notice tone={back.state === 'broken' ? 'danger' : 'warning'} title={t(back.state === 'broken' ? 'wait.broken' : `wait.back.${back.kind}`)} onClose={() => setSeen((s) => [...s, back.id])}>
        <p>{t(`wait.why.${back.reason ?? 'timer'}`)} <Time at={back.settled} /></p>
        {back.trouble.map((x) => <p key={x} className="[overflow-wrap:anywhere]">{x}</p>)}
      </Notice>
    </div>
  );
}

function Waiting({ change, retry }: { change: Change; retry: () => void }) {
  const t = useT('sec');
  const left = useLeft(change);
  const wall = useCan('security.firewall');
  const ssh = useCan('security.ssh');
  const keys = useCan('security.keys');
  const may = change.kind === 'firewall' ? wall : ssh || keys;
  const over = left <= 0;
  useEffect(() => {
    if (!over) return;
    const x = setInterval(retry, 3000);
    return () => clearInterval(x);
  }, [over, retry]);
  const done = () => every.forEach((a) => invalidate(a));
  const keep = useAction<{ id: string }, Change>('security.confirm', { faults: 'inline', done: () => t('wait.kept'), onDone: done });
  const back = useAction<{ id: string }, Change>('security.take-back', { faults: 'inline', done: () => t('wait.taken'), onDone: done });
  const fault = keep.fault ?? back.fault;
  return (
    <Notice tone="warning" title={t(`wait.title.${change.kind}`)}>
      <p role="timer" aria-live="off" className="text-title tabular-nums">{over ? t('wait.now') : t('wait.left', { time: format.duration(left * 1000) })}</p>
      <p>{t(`wait.how.${change.kind}`)}</p>
      <p>{t('wait.shell')} <Code>{'sudo nova confirm'}</Code></p>
      {fault && <FaultNotice fault={fault} />}
      {may ? (
        <div className="mt-2 flex flex-wrap gap-2">
          <Button variant="primary" busy={keep.busy} onClick={() => { back.clear(); void keep.run({ id: change.id }); }}>{t('wait.keep')}</Button>
          <Button busy={back.busy} onClick={() => { keep.clear(); void back.run({ id: change.id }); }}>{t('wait.undo')}</Button>
        </div>
      ) : <p>{t('wait.others')}</p>}
    </Notice>
  );
}
