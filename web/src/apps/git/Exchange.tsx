import { useCallback, useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { invalidate, isCancelled, isOver, toFault, useJob, useWindow, wish, type Fault, type Job } from '@/sdk';
import { AccessGate, needsAccess, type Access } from '@/shared/git';
import { display } from '@/shared/names';
import { JobProgress, Notice } from '@/ui';
import { CombineDialog } from './Combine.tsx';
import { AuthorDialog, ConnectDialog } from './dialogs.tsx';
import type { Finding, Where } from './types.ts';

export type Verb = 'send' | 'receive' | 'fetch';
interface Turn { verb: Verb; extra: Record<string, unknown>; job?: Job; fault?: Fault; busy?: boolean }

/** Sends, receives and looks for news, with every question that may come up on the way. */
export function useExchange(where: Where) {
  const [turn, setTurn] = useState<Turn | null>(null);
  const start = useCallback(async (verb: Verb, extra: Record<string, unknown> = {}, access?: Access) => {
    setTurn({ verb, extra, busy: true });
    try {
      const out = await wish(`git.${verb}`, { ...where, ...extra, ...(access && { access }) });
      if (verb === 'fetch') { invalidate('git.status'); invalidate('git.news'); setTurn(null); } else setTurn({ verb, extra, job: out as Job });
    } catch (e) {
      const f = toFault(e);
      setTurn(isCancelled(f) ? null : { verb, extra, fault: f });
    }
  }, [where]);
  return { turn, start, close: () => setTurn(null) };
}

export function ExchangePanel({ where, ex, upstream, onTop }: { where: Where; ex: ReturnType<typeof useExchange>; upstream?: string; onTop?: boolean }) {
  const t = useT('git');
  const { setParams } = useWindow();
  const [combining, setCombining] = useState(false);
  const { turn, start, close } = ex;
  const live = useJob(turn?.job?.id);
  const job = live ?? turn?.job;
  const told = useRef('');
  const over = !!job && isOver(job);
  useEffect(() => {
    if (!over || told.current === job.id) return;
    told.current = job.id;
    for (const a of ['git.status', 'git.news', 'git.history', 'git.points']) invalidate(a);
  }, [over, job]);
  if (combining && upstream) return <CombineDialog where={where} branch={upstream} first={onTop ? 'on-top' : 'merge'} onClose={() => { setCombining(false); close(); }} />;
  if (!turn) return null;
  const fault = turn.fault ?? job?.error;
  const again = (access?: Access) => start(turn.verb, turn.extra, access);
  if (fault && needsAccess(fault)) return <AccessGate key={String(fault.data?.['need'])} fault={fault} again={again} onClose={close} />;
  if (fault?.code === 'GIT-04-E2') return <AuthorDialog onDone={() => again()} onClose={close} />;
  if (fault?.code === 'GIT-NO-REMOTE') return <ConnectDialog where={where} onDone={() => again()} onClose={close} />;
  const r = job?.state === 'succeeded' ? (job.result as { count: number; target: string; stayed?: boolean; point?: string }) : undefined;
  if (turn.busy) return null;
  const files = (fault?.data?.['files'] ?? []) as string[];
  const finds = (fault?.code === 'GIT-12-E1' ? fault.data?.['findings'] ?? [] : []) as Finding[];
  const next = fault?.code === 'GIT-05-E1' ? { label: t('exchange.receiveFirst'), run: () => start('receive') }
    : fault?.code === 'GIT-CONFLICT' && upstream ? { label: t('exchange.solve'), run: () => setCombining(true) }
      : fault?.code === 'GIT-UNFINISHED' ? { label: t('exchange.show'), run: () => { close(); setParams({ tab: undefined, file: undefined }); } }
      : fault?.code === 'GIT-12-E1' ? { label: t('exchange.finds'), run: () => { close(); setParams({ tab: 'secrets' }); } }
      : fault?.code === 'GIT-05-E3' && fault.data?.['new'] !== true ? { label: t('exchange.aside'), run: () => start('receive', { ...turn.extra, aside: true }) }
        : fault ? { label: t('exchange.again'), run: () => again() } : undefined;
  return (
    <div className="max-h-1/2 shrink-0 overflow-auto border-b border-line p-(--pad)">
      {fault ? (
        <Notice tone="danger" title={fault.message} action={next} onClose={close}>
          <p>{fault.next}</p>
          {files.length > 0 && <ul className="mt-1 list-disc pl-5 font-mono">{files.slice(0, 20).map((f) => <li key={f}>{display(f)}</li>)}</ul>}
          {finds.length > 0 && <><ul className="mt-1 list-disc pl-5">{finds.slice(0, 20).map((f) => <li key={`${f.mark} ${f.path}`}><span className="font-mono">{display(f.path)}{f.line ? `:${f.line}` : ''}</span> {f.kind.replaceAll('-', ' ')}</li>)}</ul><p>{t('exchange.findsBody')}</p></>}
          {fault.detail && <pre className="mt-2 max-h-40 overflow-auto text-small whitespace-pre-wrap">{fault.detail}</pre>}
        </Notice>
      ) : r ? (
        <Notice tone={r.stayed ? 'warning' : 'success'} title={t(turn.verb === 'send' ? 'exchange.sent' : 'exchange.received', { count: r.count, branch: r.target })} onClose={close}>
          {r.stayed && t('exchange.stayed')}
        </Notice>
      ) : job && <JobProgress job={job} />}
    </div>
  );
}
