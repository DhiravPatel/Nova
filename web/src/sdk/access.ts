import { store } from './store.ts';
import type { Fault } from './fault.ts';

/** A thing that a right is about. `env` belongs to a project. */
export interface AccessObject { kind: string; id?: string; env?: string; name?: string }
/** What a refusal carries in `data` and what the server needs for a request or an explanation. */
export interface AccessNeed { permission: string; action?: string; object?: AccessObject }

/** The dialog that is open: asking for a right, or the reason for a decision. */
export const accessDialog = store<{ kind: 'ask' | 'why'; need: AccessNeed } | null>(null);

/** Opens the form with which a person asks for a right (PRM-07). */
export const askForAccess = (need: AccessNeed): void => accessDialog.set({ kind: 'ask', need });
/** Shows which rule decided (PRM-10). */
export const explainAccess = (need: AccessNeed): void => accessDialog.set({ kind: 'why', need });

/** Reads the missing right out of a refusal; null if it was refused for another reason. */
export function needOf(f: Pick<Fault, 'code' | 'data'>): AccessNeed | null {
  const d = f.data;
  if (f.code !== 'NO-PERMISSION' || typeof d?.['permission'] !== 'string' || !d['permission']) return null;
  const o = d['object'] as Partial<AccessObject> | undefined;
  return {
    permission: d['permission'],
    ...(typeof d['action'] === 'string' && { action: d['action'] }),
    ...(o && typeof o === 'object' && typeof o.kind === 'string' && o.kind && { object: { kind: o.kind, id: o.id, env: o.env } }),
  };
}
