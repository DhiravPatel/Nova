import { phone } from '@/sdk/phone.ts';
import { useStore } from '@/sdk/store.ts';
import { cx } from './base.ts';

export interface RowKey {
  id: string;
  /** What stands on the key. */
  label: string;
  /** Name for screen readers if the label is only a sign. */
  name?: string;
  /** Holds until the next key, like Ctrl. */
  pressed?: boolean;
  mono?: boolean;
  run: () => void;
}

/** Keys that the keyboard of a phone does not have. Touching them leaves the keyboard open. */
export function KeyRow({ label, keys }: { label: string; keys: RowKey[] }) {
  // Whoever has a keyboard with these keys can switch the row off (DSK-13).
  const shown = useStore(phone, (p) => p.keyRow);
  if (!shown) return null;
  const stay = (e: { preventDefault(): void }) => e.preventDefault();
  return (
    <div role="toolbar" aria-label={label} className="flex shrink-0 gap-1 overflow-x-auto border-t border-line bg-sunken p-1 [scrollbar-width:none]">
      {keys.map((k) => (
        <button key={k.id} type="button" aria-label={k.name} aria-pressed={k.pressed} onPointerDown={stay} onMouseDown={stay} onClick={k.run}
          className={cx('flex h-11 min-w-11 shrink-0 items-center justify-center rounded-md border border-line bg-raised px-2 active:bg-hover aria-pressed:bg-tint aria-pressed:text-accent', k.mono && 'font-mono')}>{k.label}</button>
      ))}
    </div>
  );
}
