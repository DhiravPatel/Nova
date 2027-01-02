import { useEffect } from 'react';
import { help, openHelp } from '@/sdk/help.ts';
import { lockScreen } from '@/sdk/lock.ts';
import { isMac, isTyping, matches, shortcuts } from '@/sdk/window.ts';
import { undoLast } from '@/sdk/notices.ts';
import { closeWin, desk, focusWin, frontOf, getWin, isHere, minimise, single, snap, toggleMax } from './desk.ts';
import { explain } from './Explain.tsx';
import { fixed, hitOf, type CommandId } from './keymap.ts';
import { copyWindowLink } from './links.ts';
import { keysOpen, launcherOpen, recording, searchOpen, spacesOpen, togglePanel } from './panels.ts';
import { goSpace, stepSpace } from './spaces.ts';

let round: { ids: string[]; at: number } | null = null;
/** In the order of last use, as long as Alt stays down. */
function cycle(by: number) {
  const d = desk.get();
  round ??= { ids: d.stack.toReversed().filter((id) => d.windows.some((w) => w.id === id && isHere(d, w))), at: 0 };
  if (!round.ids.length) return;
  round.at = (round.at + by + round.ids.length) % round.ids.length;
  const id = round.ids[round.at]!;
  if (getWin(id)) focusWin(id);
}

/** Marked text is looked up as an error (HLP-06); otherwise the window in front is explained (HLP-02). */
function helpKey() {
  if (!help.get()) return;
  const marked = getSelection()?.toString().trim() ?? '';
  const w = frontOf(desk.get());
  if (marked.length > 1) openHelp({ error: marked.slice(0, 4000), from: w?.app });
  else if (w) explain(w);
  else openHelp({});
}

/** The combinations that work everywhere. */
export function useKeys(): void {
  useEffect(() => {
    const front = (fn: (id: string) => void) => () => {
      const w = frontOf(desk.get());
      if (w) fn(w.id);
    };
    const wide = (fn: () => void) => () => !single.get() && fn();
    // `typing: false` rests while text is typed; `dialog: true` also works above a dialog.
    const list: Record<CommandId, { run: () => void; typing?: boolean; dialog?: boolean }> = {
      search: { run: () => searchOpen.set((s) => (s === 'all' ? false : 'all')), dialog: true },
      launcher: { run: () => launcherOpen.set((o) => !o) },
      notifications: { run: () => togglePanel('notifications'), dialog: true },
      jobs: { run: () => togglePanel('jobs'), dialog: true },
      quick: { run: () => togglePanel('quick'), dialog: true },
      overview: { run: () => searchOpen.set('windows') },
      close: { run: front((id) => void closeWin(id)) },
      copyLink: { run: front((id) => void copyWindowLink(id)) },
      max: { run: wide(front(toggleMax)), typing: !isMac },
      min: { run: wide(front(minimise)), typing: !isMac },
      left: { run: wide(front((id) => snap(id, 'left'))), typing: !isMac },
      right: { run: wide(front((id) => snap(id, 'right'))), typing: !isMac },
      spaces: { run: () => spacesOpen.set((o) => !o) },
      spaceNext: { run: () => stepSpace(1) },
      spacePrevious: { run: () => stepSpace(-1) },
      next: { run: () => cycle(1) },
      previous: { run: () => cycle(-1) },
      help: { run: helpKey },
      keys: { run: () => keysOpen.set(true), typing: false },
    };
    const down = (e: KeyboardEvent) => {
      if (recording.get()) return; // the keys are being chosen right now
      // Locking comes before everything, also in a terminal or a dialog (IAM-07).
      if (matches(e, fixed.lock)) {
        e.preventDefault();
        e.stopPropagation();
        return void lockScreen();
      }
      // The way out works even where everything else is taken by a terminal.
      if (matches(e, fixed.out) || matches(e, fixed.outToo)) {
        e.preventDefault();
        e.stopPropagation();
        document.querySelector<HTMLElement>('nav button, header button')?.focus();
        return;
      }
      // A shell gets every other key (DSK-14). Command belongs to the desktop of a Mac, never to a shell.
      if (!e.metaKey && e.target instanceof Element && e.target.closest('[data-keys="all"]')) return;
      // The key beside 1 is called differently on keyboards outside of America.
      const beside = e.altKey && !e.ctrlKey && !e.metaKey && e.code === 'IntlBackslash';
      const id = beside ? (e.shiftKey ? 'previous' : 'next') : hitOf(e);
      const dialog = document.querySelector('[role=dialog][data-state=open], [role=alertdialog][data-state=open]');
      const typing = isTyping(e.target);
      const hit = id && list[id];
      if (hit && (!typing || hit.typing !== false) && (!dialog || hit.dialog)) {
        e.preventDefault();
        e.stopPropagation();
        return hit.run();
      }
      // Alt and a digit lead to a workspace, unless the digit belongs to a window.
      const digit = !dialog && e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey ? /^Digit([1-9])$/.exec(e.code)?.[1] : undefined;
      const space = digit && desk.get().spaces.length > 1 ? desk.get().spaces[Number(digit) - 1] : undefined;
      if (space && !(isMac && typing)) {
        e.preventDefault();
        return goSpace(space.id);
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
