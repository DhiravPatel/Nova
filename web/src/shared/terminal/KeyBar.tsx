import { useT } from '@/i18n';
import { KeyRow } from '@/ui';

const signs: Record<string, string> = { left: '←', up: '↑', down: '↓', right: '→' };
const keys: [string, string?][] = [
  ['\x1b', 'Esc'], ['\t', 'Tab'], ['ctrl', 'Ctrl'], ['alt', 'Alt'], ['left'], ['up'], ['down'], ['right'],
  ['|'], ['/'], ['-'], ['~'], ['*'], ['$'], ['&'], ['"'], ['\\'], ['home', 'Home'], ['end', 'End'], ['pageup', 'PgUp'], ['pagedown', 'PgDn'],
];
export type Held = { ctrl: boolean; alt: boolean };

/** Ctrl and Alt hold for the next key. */
export function KeyBar({ held, onHeld, onKey, onPaste }: { held: Held; onHeld: (h: Held) => void; onKey: (k: string) => void; onPaste: () => void }) {
  const t = useT('trm');
  return (
    <KeyRow label={t('keys.title')} keys={[
      ...keys.map(([k, label]) => {
        const hold = k === 'ctrl' || k === 'alt' ? k : null;
        return { id: k, label: label ?? signs[k] ?? k, name: signs[k] && t(`keys.${k}`), mono: true, pressed: hold ? held[hold] : undefined, run: () => (hold ? onHeld({ ...held, [hold]: !held[hold] }) : onKey(k)) };
      }),
      { id: 'paste', label: t('menu.paste'), run: onPaste },
    ]} />
  );
}
