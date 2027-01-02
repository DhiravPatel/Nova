import { onLock } from '@/sdk/lock.ts';
import { store } from '@/sdk/store.ts';

/** What is open besides windows. */
export type Panel = 'notifications' | 'jobs' | 'quick' | null;
export const panel = store<Panel>(null);
export const launcherOpen = store(false);
export const searchOpen = store<false | 'all' | 'windows'>(false);
export const keysOpen = store(false);
export const lookOpen = store(false);
export const spacesOpen = store(false);
/** After a window was put into a part of the screen, the others are offered for the rest (DSK-02). */
export const assist = store(false);
/** On a phone: the start page lies in front of the windows (DSK-13). */
export const home = store(false);
/** While a combination is recorded, no shortcut fires. */
export const recording = store(false);
export const togglePanel = (p: Exclude<Panel, null>): void => panel.set((x) => (x === p ? null : p));
export const raiseOpen = store(false);
onLock(() => {
  panel.set(null);
  for (const s of [launcherOpen, keysOpen, lookOpen, raiseOpen, spacesOpen, recording]) s.set(false);
  searchOpen.set(false);
});
