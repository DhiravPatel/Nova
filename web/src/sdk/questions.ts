import type { ReactNode } from 'react';
import type { Fault } from './fault.ts';
import { store, uuid } from './store.ts';

/** The words of a question. Everything is already translated. */
export interface Ask {
  title: string;
  /** What will stop or change, and who is affected. */
  body?: ReactNode;
  /** The verb and the object: "Restart shop". */
  verb: string;
  /** What happens otherwise: "Leave it running". */
  keep?: string;
  /** For losses: what will be gone. */
  losses?: { name: string; size?: string; copy?: string }[];
  danger?: boolean;
  /** A third way, for example "Discard changes". */
  other?: { verb: string; danger?: boolean };
  /** What will be done after a yes, so that the command behind it can be shown (HLP-01). */
  behind?: { action: string; input: unknown };
}

export type Question =
  | { id: string; kind: 'ask'; ask: Ask; typed?: string; object?: string; answer(a: 'yes' | 'other' | 'no'): void }
  | { id: string; kind: 'identity'; action: string; what?: string; answer(ok: boolean): void };

/** Open questions, oldest first. The shell shows one at a time. */
export const questions = store<Question[]>([]);

function put<A>(make: (id: string, answer: (a: A) => void) => Question): Promise<A> {
  return new Promise((resolve) => {
    const id = uuid();
    questions.set((q) => [...q, make(id, (a) => {
      questions.set((x) => x.filter((y) => y.id !== id));
      resolve(a);
    })]);
  });
}

/** Asks one question. Use it only for things that the server does not ask about by itself, such as unsaved text. */
export const ask = (a: Ask): Promise<'yes' | 'other' | 'no'> => put((id, answer) => ({ id, kind: 'ask', ask: a, answer }));

export const askConfirm = (f: Fault, words: Ask, typed?: string): Promise<'yes' | 'other' | 'no'> =>
  put((id, answer) => ({ id, kind: 'ask', ask: { danger: f.data?.['risk'] !== 'Change', ...words }, typed, object: String(f.data?.['object'] ?? '') || undefined, answer }));

export const askIdentity = (action: string, what?: string): Promise<boolean> => put((id, answer) => ({ id, kind: 'identity', action, what, answer }));
