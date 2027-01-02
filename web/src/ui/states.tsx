import { ChevronRight, CircleCheck, Info, Lock, OctagonX, SearchX, Sparkle, Square, TriangleAlert, X, type LucideIcon } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { askForAccess, explainAccess, needOf } from '@/sdk/access.ts';
import { useAction } from '@/sdk/action.ts';
import { isDenied, type Fault } from '@/sdk/fault.ts';
import { format } from '@/sdk/format.ts';
import { help, openedMore, openHelp, useHowMuch } from '@/sdk/help.ts';
import { isOver, type Job } from '@/sdk/jobs.ts';
import { me, useMe } from '@/sdk/me.ts';
import { ask } from '@/sdk/questions.ts';
import { useStore } from '@/sdk/store.ts';
import type { StreamState } from '@/sdk/streams.ts';
import { useConnection, useWindow } from '@/sdk/window.ts';
import { cx, toneText, useCore, type Tone } from './base.ts';
import { Button, CopyButton, IconButton } from './button.tsx';
import { State, Time, useLate } from './values.tsx';

export interface Act {
  label: string;
  run: () => unknown;
  icon?: LucideIcon;
}

const noticeIcon: Record<Tone, LucideIcon> = { neutral: Info, info: Info, success: CircleCheck, warning: TriangleAlert, danger: OctagonX };

/** A message inside a view. */
export function Notice({ tone = 'info', title, children, action, onClose }: { tone?: Tone; title?: ReactNode; children?: ReactNode; action?: Act; onClose?: () => void }) {
  const c = useCore();
  const Icon = noticeIcon[tone];
  return (
    <div role={tone === 'danger' ? 'alert' : 'status'} className={cx('flex items-start gap-3 rounded-md border border-current/30 bg-current/5 px-3 py-2', toneText[tone])}>
      <Icon size={18} aria-hidden className="mt-0.5" />
      <div className="min-w-0 flex-1 text-ink">
        {title && <p className="font-semibold [overflow-wrap:anywhere]">{title}</p>}
        {children && <div className={cx('[overflow-wrap:anywhere]', !!title && 'text-soft')}>{children}</div>}
        {action && <div className="mt-2"><Button small icon={action.icon} onClick={() => void action.run()}>{action.label}</Button></div>}
      </div>
      {onClose && <IconButton small icon={X} label={c('close')} onClick={onClose} />}
    </div>
  );
}

/** A refusal is not the end: ask for the right, or see which rule decided. Nothing for other faults. */
function AccessButtons({ fault }: { fault: Fault }) {
  const c = useCore();
  const need = needOf(fault);
  // Before the sign-in there is nobody who could ask.
  const inside = useStore(me, (m) => !!m);
  if (!need || !inside) return null;
  return (
    <div className="mt-2 flex flex-wrap gap-2">
      <Button small onClick={() => askForAccess(need)}>{c('access.ask')}</Button>
      <Button small variant="quiet" onClick={() => explainAccess(need)}>{c('access.why')}</Button>
    </div>
  );
}

function FaultText({ fault }: { fault: Fault }) {
  const c = useCore();
  const { app } = useWindow();
  const helps = useStore(help, (h) => !!h);
  const text = [fault.code, fault.message, fault.detail].filter(Boolean).join('\n');
  return (
    <>
      {fault.work && <p>{fault.work}</p>}
      {fault.next && <p className="text-soft">{fault.next}</p>}
      <AccessButtons fault={fault} />
      <details className="mt-2 text-start text-small text-soft">
        <summary className="w-fit cursor-default rounded-sm">{c('fault.number', { code: fault.code })}</summary>
        <div className="mt-1 flex items-start gap-1 rounded-sm bg-sunken p-2">
          <pre className="max-h-40 min-w-0 flex-1 overflow-auto whitespace-pre-wrap [overflow-wrap:anywhere]">{fault.detail || c('fault.noDetail')}</pre>
          <CopyButton text={text} />
        </div>
        {helps && <Button small className="mt-1" onClick={() => openHelp({ error: fault.code, from: app })}>{c('help.lookUp')}</Button>}
      </details>
    </>
  );
}

/** A fault beside a form or inside a view: what happened, the work, the next step, the number. */
export const FaultNotice = ({ fault, retry }: { fault: Fault; retry?: () => unknown }) => {
  const c = useCore();
  return <Notice tone="danger" title={fault.message} action={retry && { label: c('retry'), run: retry }}><FaultText fault={fault} /></Notice>;
};

/** An empty place that says what it is for. */
export function Empty({ title, body, action, more, icon: Icon = Sparkle }: { title: string; body?: ReactNode; action?: Act; more?: Act; icon?: LucideIcon }) {
  return (
    <div className="flex min-h-full items-center justify-center p-6">
      <div className="max-w-md text-center">
        <Icon size={28} aria-hidden className="mx-auto mb-3 text-soft" strokeWidth={1.25} />
        <h2 className="text-title font-semibold text-balance [overflow-wrap:anywhere]">{title}</h2>
        {body && <div className="mt-1 text-pretty text-soft">{body}</div>}
        {(action || more) && (
          <div className="mt-4 flex flex-wrap justify-center gap-2">
            {action && <Button variant="primary" icon={action.icon} onClick={() => void action.run()}>{action.label}</Button>}
            {more && <Button icon={more.icon} onClick={() => void more.run()}>{more.label}</Button>}
          </div>
        )}
      </div>
    </div>
  );
}

const widths = ['62%', '48%', '71%', '55%', '40%', '66%', '51%', '58%'];
/** A shape like the result. */
export function Skeleton({ shape = 'rows', count = 8 }: { shape?: 'rows' | 'cards' | 'text'; count?: number }) {
  return (
    <div aria-hidden className={shape === 'cards' ? 'grid grid-cols-[repeat(auto-fill,minmax(14rem,1fr))] gap-4 p-(--pad)' : 'p-(--pad)'}>
      {Array.from({ length: count }, (_, i) =>
        shape === 'cards' ? <div key={i} className="skeleton h-28" />
          : shape === 'text' ? <div key={i} className="skeleton mb-3 h-3.5" style={{ width: widths[i % 8] }} />
            : <div key={i} className="flex h-(--row) items-center gap-4"><div className="skeleton size-4" /><div className="skeleton h-3" style={{ width: widths[i % 8] }} /><div className="skeleton ml-auto h-3 w-16" /></div>,
      )}
    </div>
  );
}

export interface ViewState<T> {
  data: T | undefined;
  fault: Fault | null;
  loading: boolean;
  old?: boolean;
  updatedAt?: number;
  retry?: () => void;
}

/** Turns a stream and what was collected from it into a state for <View>. */
export const streamState = <T,>(s: StreamState, data: T | undefined): ViewState<T> => ({
  data, fault: s.fault, loading: data === undefined && s.status !== 'ended', old: s.status === 'ended', retry: s.retry,
});

export interface ViewProps<T> {
  state: ViewState<T>;
  children: (data: T) => ReactNode;
  isEmpty?: (data: T) => boolean;
  /** Empty at the first use: what this is for, and one action. */
  empty?: { title: string; body?: ReactNode; action?: Act; more?: Act; icon?: LucideIcon };
  /** Nothing matches: what was searched for, and how to clear it. */
  search?: { text: string; clear: () => void };
  /** Something is missing: which part, and how to ask for it again. */
  partial?: { missing: string; retry?: () => unknown } | null;
  /** More than can be shown: how many, and how to narrow it down. */
  tooMuch?: { shown: number; total: number; hint: string } | null;
  skeleton?: ReactNode | 'rows' | 'cards' | 'text';
  /** Short confirmation with the likely next step. */
  success?: { text: string; action?: Act; onClose?: () => void } | null;
}

/** Draws the nine states of a view. Every view with data of the server uses it. */
export function View<T>({ state, children, isEmpty, empty, search, partial, tooMuch, skeleton = 'rows', success }: ViewProps<T>) {
  const c = useCore();
  const conn = useConnection();
  const { data, fault } = state;
  const late = useLate(300, state.loading);
  if (data === undefined) {
    if (fault) return isDenied(fault) ? <Denied fault={fault} /> : <Failed fault={fault} retry={state.retry} />;
    return (
      <div role="status" className="h-full overflow-hidden">
        {late && <><span className="sr-only">{c('loading')}</span>{typeof skeleton === 'string' ? <Skeleton shape={skeleton as 'rows'} /> : skeleton}</>}
      </div>
    );
  }
  const lost = conn.phase === 'lost';
  const old = !!state.old || lost;
  const at = lost ? Math.min(conn.lastAt || Infinity, Date.now()) : state.updatedAt;
  const strips = (
    <>
      {success && <Strip tone="success" action={success.action} onClose={success.onClose}>{success.text}</Strip>}
      {old && (
        <Strip tone="warning" action={!lost && state.retry ? { label: c('retry'), run: state.retry } : undefined}>
          {fault && !lost ? `${fault.message} ` : ''}{at ? c('view.old', { time: format.time(at, true) }) : c('view.oldUnknown')}
        </Strip>
      )}
      {partial && <Strip tone="warning" action={partial.retry && { label: c('retry'), run: partial.retry }}>{c('view.partial', { missing: partial.missing })}</Strip>}
      {tooMuch && <Strip tone="info">{c('view.tooMuch', { shown: tooMuch.shown, total: tooMuch.total })} {tooMuch.hint}</Strip>}
    </>
  );
  let body: ReactNode;
  if (isEmpty?.(data)) {
    body = search?.text
      ? <Empty icon={SearchX} title={c('view.nothing', { text: search.text })} action={{ label: c('view.clear'), run: search.clear }} />
      : empty ? <Empty {...empty} /> : children(data);
  } else body = children(data);
  return (
    <div className="flex h-full min-h-0 flex-col">
      {strips}
      <div data-old={old} className="min-h-0 flex-1 overflow-auto">{body}</div>
    </div>
  );
}

/** A view inside a dialog: its scroll area leaves room for the focus ring of the fields. */
export function DialogView<T>({ children, ...rest }: ViewProps<T>) {
  return <div className="-m-1"><View {...rest}>{(d) => <div className="p-1">{children(d)}</div>}</View></div>;
}

function Strip({ tone, children, action, onClose }: { tone: Tone; children: ReactNode; action?: Act; onClose?: () => void }) {
  const c = useCore();
  const Icon = noticeIcon[tone];
  return (
    <div role="status" className={cx('flex shrink-0 items-center gap-2 border-b border-line bg-current/5 px-(--pad) py-1 text-small', toneText[tone])}>
      <Icon size={15} aria-hidden /><span className="min-w-0 flex-1 text-ink">{children}</span>
      {action && <Button small onClick={() => void action.run()}>{action.label}</Button>}
      {onClose && <IconButton small icon={X} label={c('close')} onClick={onClose} />}
    </div>
  );
}

function Failed({ fault, retry }: { fault: Fault; retry?: () => void }) {
  const c = useCore();
  return (
    <div role="alert" className="flex min-h-full items-center justify-center p-6">
      <div className="max-w-md">
        <OctagonX size={28} aria-hidden className="mb-3 text-danger" strokeWidth={1.25} />
        <h2 className="text-title font-semibold text-balance [overflow-wrap:anywhere]">{fault.message}</h2>
        <div className="mt-1"><FaultText fault={fault} /></div>
        {retry && <Button variant="primary" className="mt-4" onClick={retry}>{fault.code === 'IDENTITY' ? c('view.identify') : c('retry')}</Button>}
      </div>
    </div>
  );
}

function Denied({ fault }: { fault: Fault }) {
  const c = useCore();
  const { person, server } = useMe();
  const need = needOf(fault);
  return (
    <div className="flex min-h-full items-center justify-center p-6">
      <div className="max-w-md">
        <Lock size={28} aria-hidden className="mb-3 text-soft" strokeWidth={1.25} />
        <h2 className="text-title font-semibold text-balance">{fault.message}</h2>
        <p className="mt-1 text-soft">{need ? c('view.deniedBy', { permission: need.permission }) : c('view.denied')}</p>
        {need ? (
          <div className="mt-4 flex flex-wrap items-center gap-2">
            <Button variant="primary" onClick={() => askForAccess(need)}>{c('access.ask')}</Button>
            <Button onClick={() => explainAccess(need)}>{c('access.why')}</Button>
          </div>
        ) : (
          <div className="mt-4 flex items-center gap-2">
            <CopyButton small={false} label={c('view.copyRequest')} text={c('view.request', { name: person.name, permission: '–', server: server.name })} />
            <span className="text-small text-soft">{c('view.copyRequest')}</span>
          </div>
        )}
      </div>
    </div>
  );
}

/** A bar if the amount is known, otherwise the present step in words. */
export function Progress({ label, done, total, step, tone = 'accent' }: { label: string; done?: number; total?: number; step?: string; tone?: 'accent' | 'danger' | 'success' }) {
  const known = !!total && total > 0;
  const share = known ? Math.min(1, Math.max(0, (done ?? 0) / total)) : 0;
  const color = { accent: 'bg-accent', danger: 'bg-danger', success: 'bg-success' }[tone];
  return (
    <div>
      <div role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={known ? Math.floor(share * 100) : undefined} aria-valuetext={known ? undefined : step} className="h-1.5 overflow-hidden rounded-full bg-hover">
        {known ? <div className={cx('h-full rounded-full transition-[width] duration-200', color)} style={{ width: `${share * 100}%` }} /> : <div className={cx('step-bar h-full w-1/3 rounded-full', color)} />}
      </div>
      {step && <p className="mt-1 truncate text-small text-soft">{step}</p>}
    </div>
  );
}

/** How much of something is used: disk, memory, a limit. */
export function Meter({ label, value, max, text, warnAt = 0.8, dangerAt = 0.92 }: { label: string; value: number; max: number; text: string; warnAt?: number; dangerAt?: number }) {
  const share = max > 0 ? Math.min(1, value / max) : 0;
  const tone = share >= dangerAt ? 'danger' : share >= warnAt ? 'warning' : 'neutral';
  return (
    <div>
      <div className="mb-1 flex items-baseline justify-between gap-2"><span>{label}</span><span className={cx('tabular-nums', toneText[tone])}>{text}</span></div>
      <div role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={max} aria-valuenow={Math.min(value, max)} aria-valuetext={text} className="h-2 overflow-hidden rounded-full bg-hover">
        <div className={cx('h-full rounded-full', { neutral: 'bg-accent', warning: 'bg-warning', danger: 'bg-danger' }[tone])} style={{ width: `${share * 100}%` }} />
      </div>
    </div>
  );
}

const jobTone = { waiting: 'neutral', running: 'busy', stopping: 'busy', succeeded: 'success', failed: 'danger', stopped: 'off', interrupted: 'warning' } as const;

/** One job with its progress and a way to stop it. */
export function JobProgress({ job, compact }: { job: Job; compact?: boolean }) {
  const c = useCore();
  const stop = useAction<{ id: string }>('jobs.stop');
  const over = isOver(job);
  // A silent job is marked, measured against the time it has needed so far.
  const amount = job.total > 0 ? (job.unit === 'bytes' ? c('job.of', { done: format.bytes(job.done), total: format.bytes(job.total) }) : c('job.of', { done: format.number(job.done), total: format.number(job.total) })) : '';
  return (
    <div className="flex flex-col gap-1">
      {!compact && <p className="font-semibold [overflow-wrap:anywhere]">{job.title}</p>}
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 text-small text-soft">
        <State tone={jobTone[job.state]}>{c(`job.state.${job.state}`)}</State>
        {amount && !over && <span className="tabular-nums">{amount}</span>}
        <Time at={job.endedAt || job.startedAt} />
        {!over && job.state !== 'stopping' && job.canStop && (
          <Button small variant="quiet" icon={Square} busy={stop.busy} className="ml-auto"
            onClick={async () => {
              if ((await ask({ title: c('job.stopTitle', { title: job.title }), body: job.stopEffect, verb: c('job.stop'), keep: c('job.keep') })) === 'yes') await stop.run({ id: job.id });
            }}>
            {c('job.stop')}
          </Button>
        )}
      </div>
      {!over && <Progress label={job.title} done={job.done} total={job.total} step={job.state === 'stopping' ? c('job.stopping') : job.step || undefined} />}
      {job.state === 'interrupted' && <p className="text-small">{c('job.interrupted')}</p>}
      {job.error && <p className="text-small text-danger">{job.error.message} {job.error.next}</p>}
    </div>
  );
}

/** Details that most people do not need. */
export function Disclosure({ title, children, open: first = false }: { title: string; children: ReactNode; open?: boolean }) {
  const { app } = useWindow();
  const complete = useHowMuch() === 'complete';
  const [asked, setAsked] = useState<boolean | null>(null);
  const open = asked ?? (first || complete);
  const toggle = () => {
    if (!open) openedMore(app, title);
    setAsked(!open);
  };
  return (
    <div>
      <button type="button" aria-expanded={open} onClick={toggle} className="flex min-h-8 items-center gap-1 rounded-sm pr-2 hover:bg-hover">
        <ChevronRight size={16} aria-hidden className={cx('text-soft transition-transform', open && 'rotate-90')} />{title}
      </button>
      {open && <div className="pt-1 pl-5">{children}</div>}
    </div>
  );
}
