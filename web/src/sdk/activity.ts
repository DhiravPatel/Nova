/**
 * When somebody was last at the keyboard. Only keys, clicks and the wheel
 * count; what the page does by itself keeps no session alive (IAM-08).
 * All tabs of this browser tell each other, because they share one session.
 */
let last = Date.now();
const listeners = new Set<() => void>();
const channel = typeof BroadcastChannel === 'undefined' ? null : new BroadcastChannel('nova.screen');

export type ScreenMessage = 'active' | 'lock' | 'unlock';
const others = new Set<(m: ScreenMessage) => void>();
if (channel) channel.onmessage = (e: MessageEvent<ScreenMessage>) => {
  if (e.data === 'active') last = Date.now();
  for (const fn of [...others]) fn(e.data);
};
/** Messages from the other tabs. */
export const onScreen = (fn: (m: ScreenMessage) => void): (() => void) => {
  others.add(fn);
  return () => others.delete(fn);
};
export const tellTabs = (m: ScreenMessage): void => channel?.postMessage(m);

let told = 0;
export function wasActive(): void {
  last = Date.now();
  for (const fn of [...listeners]) fn();
  if (last - told < 5000) return;
  told = last;
  tellTabs('active');
}
/** Runs at every key and click in this tab. */
export const onActivity = (fn: () => void): (() => void) => {
  listeners.add(fn);
  return () => listeners.delete(fn);
};
export const quietMs = (): number => Date.now() - last;
/** True for a wish that follows no key and no click. */
export const isIdle = (): boolean => quietMs() > 10_000;

for (const name of ['keydown', 'pointerdown', 'wheel', 'touchmove'] as const) addEventListener(name, (e) => e.isTrusted !== false && wasActive(), { capture: true, passive: true });
