import { store } from './store.ts';

/** What a screen reader says next. The shell draws it into a place that nobody sees. */
export const announced = store<{ text: string; n: number }>({ text: '', n: 0 });
/** Tells people who do not see the screen what has changed on it (DSK-14). Not for messages that everybody needs: those are notices. */
export const announce = (text: string): void => announced.set((a) => ({ text, n: a.n + 1 }));
