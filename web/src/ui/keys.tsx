import { isMac } from '@/sdk/window.ts';
import { cx, useCore } from './base.ts';

const mac: Record<string, string> = { mod: '⌘', alt: '⌥', shift: '⇧', ctrl: '⌃', meta: '⌘' };

/** Shows a key combination such as 'mod+k' in the way of the device. */
export function Keys({ keys, plain }: { keys: string; plain?: boolean }) {
  const c = useCore();
  const parts = keys.split('+').map((k) => {
    const low = k.toLowerCase();
    if (isMac && mac[low]) return mac[low];
    const name = `key.${low}`;
    return c.has(name) ? c(name) : k.length === 1 ? k.toUpperCase() : k;
  });
  return (
    <kbd className={cx('shrink-0 text-small whitespace-nowrap', plain ? 'opacity-75' : 'rounded-sm border border-line bg-sunken px-1 text-soft')}>
      {parts.join(isMac ? '' : '+')}
    </kbd>
  );
}
