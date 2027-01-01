import { useEffect } from 'react';
import { lockScreen } from '@/sdk/lock.ts';
import { isMac, isTyping, matches, shortcuts } from '@/sdk/window.ts';
import { undoLast } from '@/sdk/notices.ts';
import { closeWin, desk, focusWin, frontOf, getWin, minimise, single, snap, toggleMax } from './desk.ts';
import { keysOpen, launcherOpen, searchOpen, togglePanel } from './panels.ts';

let round: { ids: string[]; at: number } | null = null;
/** In the order of last use, as long as Alt stays down. */
function cycle(by: number) {
  const d = desk.get();
  round ??= { ids: d.stack.toReversed(), at: 0 };
  if (!round.ids.length) return;
  round.at = (round.at + by + round.ids.length) % round.ids.length;
  const id = round.ids[round.at]!;
  if (getWin(id)) focusWin(id);
}

/** The combinations that work everywhere. */
export function useKeys(): void {
  useEffect(() => {
    const front = (fn: (id: string) => void) => () => {
      const w = frontOf(desk.get());
      if (w) fn(w.id);
    };
    const wide = (fn: () => void) => () => !single.get() && fn();
    const list: { keys: string; run: () => void; typing?: boolean }[] = [
      { keys: 'mod+k', run: () => searchOpen.set((s) => (s === 'all' ? false : 'all')) },
      { keys: 'ctrl+Space', run: () => launcherOpen.set((o) => !o) },
      { keys: 'alt+n', run: () => togglePanel('notifications') },
      { keys: 'alt+j', run: () => togglePanel('jobs') },
      { keys: 'alt+o', run: () => searchOpen.set('windows') },
      { keys: 'alt+w', run: front((id) => void closeWin(id)) },
      { keys: 'alt+ArrowUp', run: wide(front(toggleMax)), typing: !isMac },
      { keys: 'alt+ArrowDown', run: wide(front(minimise)), typing: !isMac },
      { keys: 'alt+ArrowLeft', run: wide(front((id) => snap(id, 'left'))), typing: !isMac },
      { keys: 'alt+ArrowRight', run: wide(front((id) => snap(id, 'right'))), typing: !isMac },
      { keys: '?', run: () => keysOpen.set(true), typing: false },
    ];
    const down = (e: KeyboardEvent) => {
      // Locking comes before everything, also in a terminal or a dialog (IAM-07).
      if ((isMac ? e.metaKey : e.ctrlKey) && e.shiftKey && !e.altKey && e.code === 'KeyL') {
        e.preventDefault();
        e.stopPropagation();
        return void lockScreen();
      }
      // The way out works even where everything else is taken by a terminal.
      if (e.ctrlKey && e.shiftKey && e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        document.querySelector<HTMLElement>('nav button, header button')?.focus();
        return;
      }
      // A shell gets every other key (DSK-14). Command belongs to the desktop of a Mac, never to a shell.
      if (!e.metaKey && e.target instanceof Element && e.target.closest('[data-keys="all"]')) return;
      if (e.altKey && !e.ctrlKey && !e.metaKey && (e.code === 'Backquote' || e.code === 'IntlBackslash')) {
        e.preventDefault();
        return cycle(e.shiftKey ? -1 : 1);
      }
      const dialog = document.querySelector('[role=dialog][data-state=open], [role=alertdialog][data-state=open]');
      const typing = isTyping(e.target);
      const hit = list.find((x) => matches(e, x.keys) && (!typing || x.typing !== false));
      if (hit && (!dialog || hit.keys === 'mod+k' || hit.keys.startsWith('alt+n') || hit.keys === 'alt+j')) {
        e.preventDefault();
        e.stopPropagation();
        return hit.run();
      }
      if (dialog?.contains(e.target as Node)) return;
      if (!typing && matches(e, 'mod+z') && undoLast()) return e.preventDefault();
    };
    const later = (e: KeyboardEvent) => {
      // Applications come after the element with the keyboard has had its chance.
      if (e.defaultPrevented) return;
      const w = frontOf(desk.get());
      if (!w || document.querySelector('[role=dialog][data-state=open][aria-modal], [role=alertdialog][data-state=open]')) return;
      const typing = isTyping(e.target);
      const s = shortcuts.get().findLast((x) => x.window === w.id && matches(e, x.keys) && (!typing || /mod\+|alt\+|ctrl\+|^F\d/i.test(x.keys)));
      if (!s) return;
      e.preventDefault();
      s.run();
    };
    const up = (e: KeyboardEvent) => {
      if (e.key === 'Alt') round = null;
    };
    const blur = () => (round = null);
    addEventListener('keydown', down, true);
    addEventListener('keydown', later);
    addEventListener('keyup', up, true);
    addEventListener('blur', blur);
    return () => {
      removeEventListener('keydown', down, true);
      removeEventListener('keydown', later);
      removeEventListener('keyup', up, true);
      removeEventListener('blur', blur);
    };
  }, []);
}
