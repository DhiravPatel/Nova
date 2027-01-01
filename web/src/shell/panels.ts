import { onLock } from '@/sdk/lock.ts';
import { store } from '@/sdk/store.ts';

/** What is open besides windows. */
export type Panel = 'notifications' | 'jobs' | null;
export const panel = store<Panel>(null);
export const launcherOpen = store(false);
export const searchOpen = store<false | 'all' | 'windows'>(false);
export const keysOpen = store(false);
export const lookOpen = store(false);
export const togglePanel = (p: Exclude<Panel, null>): void => panel.set((x) => (x === p ? null : p));
export const raiseOpen = store(false);
onLock(() => {
  panel.set(null);
  for (const s of [launcherOpen, keysOpen, lookOpen, raiseOpen]) s.set(false);
  searchOpen.set(false);
});
