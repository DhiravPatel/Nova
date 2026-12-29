import { tr } from '@/i18n';

/** An error in the form that people see. `code` decides, never the message. */
export interface Fault {
  code: string;
  message: string;
  status?: number;
  /** What happened to the person's work. */
  work?: string;
  /** What helps. */
  next?: string;
  /** Raw technical text, shown only when unfolded. */
  detail?: string;
  data?: Record<string, unknown>;
}

export class NovaFault extends Error implements Fault {
  readonly code: string;
  readonly status?: number;
  readonly work?: string;
  readonly next?: string;
  readonly detail?: string;
  readonly data?: Record<string, unknown>;
  constructor(f: Fault) {
    super(f.message);
    this.name = 'NovaFault';
    this.code = f.code;
    this.status = f.status;
    this.work = f.work;
    this.next = f.next;
    this.detail = f.detail;
    this.data = f.data;
  }
}

/** A fault that arises in the browser; its wording is in i18n/en.json under "fault". */
export function localFault(name: 'offline' | 'unknown' | 'cancelled' | 'slow' | 'strange' | 'signedOut', detail?: string): NovaFault {
  return new NovaFault({
    code: { offline: 'OFFLINE', unknown: 'OUTCOME-UNKNOWN', cancelled: 'CANCELLED', slow: 'TOO-SLOW', strange: 'INTERNAL', signedOut: 'SIGNED-OUT' }[name],
    message: tr('core', `fault.${name}.message`),
    work: tr('core', `fault.${name}.work`) || undefined,
    next: tr('core', `fault.${name}.next`) || undefined,
    detail,
  });
}

export function toFault(e: unknown): NovaFault {
  if (e instanceof NovaFault) return e;
  if (e && typeof e === 'object' && 'code' in e && 'message' in e && typeof e.code === 'string') return new NovaFault(e as Fault);
  return localFault('strange', e instanceof Error ? `${e.name}: ${e.message}` : String(e));
}

/** The person said no in a question. Nothing happened and nothing needs to be shown. */
export const isCancelled = (e: unknown): boolean => e instanceof NovaFault && e.code === 'CANCELLED';
export const isDenied = (f: Fault): boolean => f.code === 'NO-PERMISSION' || f.code === 'FORBIDDEN' || (f.status === 403 && f.code !== 'IDENTITY');
