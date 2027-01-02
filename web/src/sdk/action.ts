import { useCallback, useRef, useState } from 'react';
import { tr } from '@/i18n';
import { invalidate } from './cache.ts';
import { askForAccess, needOf } from './access.ts';
import { isCancelled, isDenied, toFault, type NovaFault } from './fault.ts';
import { notify } from './notices.ts';
import type { Ask } from './questions.ts';
import { wish } from './wish.ts';

export interface ActionOptions<In, Out> {
  /** Short confirmation, for example t('trash.done', { count }). */
  done?: (out: Out, input: In) => string | null;
  /** The way back: a wish or a function. Shows "Undo" for ten seconds. Needs `done`. */
  undo?: (out: Out, input: In) => { action: string; input: unknown } | (() => Promise<unknown>) | null;
  /** Words for the question that the server asks from the class Disrupt upwards. */
  ask?: (input: In) => Ask;
  /** Cached reads that are outdated afterwards; events normally do this already. */
  invalidate?: string | string[];
  onDone?: (out: Out, input: In) => void;
  /** 'notice' (default) shows a fault as a notice, 'inline' only returns it in `fault`. */
  faults?: 'notice' | 'inline';
}

export interface ActionState<In, Out> {
  /** Never throws. Undefined after a fault or a "no" of the person. */
  run(input: In, opts?: { signal?: AbortSignal }): Promise<Out | undefined>;
  busy: boolean;
  fault: NovaFault | null;
  clear(): void;
}

/** Shows a fault as a notice, with work, next step and number. */
export function notifyFault(e: unknown): void {
  const f = toFault(e);
  if (isCancelled(f) || f.code === 'SIGNED-OUT') return;
  const need = isDenied(f) ? needOf(f) : null;
  notify({
    tone: 'danger', text: f.message, body: [f.work, f.next].filter(Boolean).join(' '), detail: [f.code, f.detail].filter(Boolean).join('\n'), key: `fault-${f.code}`,
    action: need ? { label: tr('core', 'access.ask'), run: () => askForAccess(need) } : undefined,
  });
}

/** A change. Handles questions, identity checks, notices and undo. */
export function useAction<In = Record<string, never>, Out = unknown>(action: string, opts: ActionOptions<In, Out> = {}): ActionState<In, Out> {
  const [busy, setBusy] = useState(0);
  const [fault, setFault] = useState<NovaFault | null>(null);
  const latest = useRef(opts);
  latest.current = opts;
  const run = useCallback(async (input: In, o?: { signal?: AbortSignal }): Promise<Out | undefined> => {
    const at = latest.current;
    setBusy((n) => n + 1);
    setFault(null);
    let out: Out;
    try {
      out = await wish<Out>(action, input, { ask: at.ask?.(input), signal: o?.signal });
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) {
        setFault(f);
        if (latest.current.faults !== 'inline') notifyFault(f);
      }
      return undefined;
    } finally {
      setBusy((n) => n - 1);
    }
    const now = latest.current;
    if (now.invalidate) invalidate(now.invalidate);
    const text = now.done?.(out, input);
    const back = now.undo?.(out, input);
    if (text) {
      notify({
        tone: 'success',
        text,
        behind: { action, input },
        undo: back
          ? async () => {
              try {
                await (typeof back === 'function' ? back() : wish(back.action, back.input));
                if (now.invalidate) invalidate(now.invalidate);
                notify({ text: tr('core', 'notice.undone') });
              } catch (e) {
                notifyFault(e);
              }
            }
          : undefined,
      });
    }
    now.onDone?.(out, input);
    return out;
  }, [action]);
  return { run, busy: busy > 0, fault, clear: useCallback(() => setFault(null), []) };
}
