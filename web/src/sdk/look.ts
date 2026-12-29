import { store, useStore } from './store.ts';

/** How the desktop looks and behaves for this person. Stored with the layout on the server. */
export interface Look {
  theme: 'device' | 'light' | 'dark' | 'contrast';
  density: 'comfortable' | 'normal' | 'compact';
  /** Percent, 80 to 200. */
  textSize: number;
  motion: 'device' | 'full' | 'reduced' | 'none';
  windowStyle: 'windows' | 'single';
  dockPosition: 'bottom' | 'left' | 'right';
  dockHides: boolean;
  restore: 'everything' | 'nothing';
  interrupting: 'errors' | 'normal' | 'everything';
  /** Hours without interruptions, "22:00" to "07:00". */
  quiet: { from: string; to: string } | null;
  connectionDetail: 'symbol' | 'delay';
}
export const defaultLook: Look = {
  theme: 'device', density: 'normal', textSize: 100, motion: 'device', windowStyle: 'windows', dockPosition: 'bottom', dockHides: false,
  restore: 'everything', interrupting: 'normal', quiet: null, connectionDetail: 'delay',
};
export const look = store<Look>(defaultLook);
export const useLook = (): Look => useStore(look);
/** Applies at once in all windows and is stored by the shell. */
export const setLook = (patch: Partial<Look>): void => look.set((l) => ({ ...l, ...patch }));

/** Whether movement should be left out now. */
export function calm(): boolean {
  const m = look.get().motion;
  return m === 'none' || m === 'reduced' || (m === 'device' && !!globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches);
}
