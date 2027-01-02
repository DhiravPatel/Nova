import { tr } from '@/i18n';
import { notifyFault } from './action.ts';
import { openApp } from './apps.ts';
import { toFault } from './fault.ts';
import { me } from './me.ts';
import { notify } from './notices.ts';
import { store, useStore } from './store.ts';
import { useWindow } from './window.ts';
import { wish } from './wish.ts';

/** How much is shown (HLP-07). It changes only the screen, never a right. */
export type HowMuch = 'calm' | 'normal' | 'complete';
export interface HelpState {
  view: HowMuch;
  /** Applications with a choice of their own. */
  windows: Record<string, HowMuch>;
  /** The command behind a click is always shown (HLP-01). */
  learning: boolean;
  /** The actions with a counterpart in the terminal. */
  commands: string[];
}

/** Null while help is switched off on this server, or not known yet. Everything works without it. */
export const help = store<HelpState | null>(null);
/** The window whose explanation is open (HLP-02). */
export const explained = store<string | null>(null);

let round = 0;
export async function loadHelp(): Promise<void> {
  const mine = ++round;
  try {
    const h = await wish<HelpState>('hlp.state', {}, { reading: true, interactive: false });
    if (mine === round) help.set(h);
  } catch (e) {
    // Switched off, or refused. Without an answer of the server the former state stays.
    if (mine === round && (toFault(e).status ?? 0) >= 400) help.set(null);
  }
}
let whose = '';
me.on(() => {
  const now = me.get()?.person.id ?? '';
  if (now !== whose) {
    round++;
    help.set(null);
    once.set([]);
    explained.set(null);
    waitingCommand.set('');
  }
  whose = now;
});

/** Applications that show everything for this once, because an article describes something that is hidden (HLP-07-E1). */
const once = store<readonly string[]>([]);
export const showOnce = (app: string): void => once.set((l) => [...new Set([...l, app])]);
const chosen = (h: HelpState | null, app: string): HowMuch => h?.windows[app] ?? h?.view ?? 'normal';
export const howMuch = (h: HelpState | null, app: string): HowMuch => (once.get().includes(app) ? 'complete' : chosen(h, app));
/** What an application shows now, or the one of this window. */
export function useHowMuchOf(app: string): HowMuch {
  useStore(once);
  return useStore(help, (h) => howMuch(h, app));
}
/** How much the window around this component shows. */
export function useHowMuch(): HowMuch {
  return useHowMuchOf(useWindow().app);
}

/** Changes it for one application, or with '' lets it follow the general choice again. Can be undone. */
export async function setHowMuch(app: string, view: HowMuch | '', quiet = false): Promise<void> {
  try {
    const out = await wish<{ before: HowMuch | ''; state: HelpState }>('hlp.view.set', { window: app, view });
    round++;
    once.set((l) => l.filter((x) => x !== app));
    help.set(out.state);
    if (!quiet) notify({ tone: 'success', key: 'how-much', text: tr('core', `help.view.now.${howMuch(out.state, app)}`), undo: () => setHowMuch(app, out.before, true) });
  } catch (e) {
    notifyFault(e);
  }
}

const KEY = 'nova.help.more';
const often = 3;
const read = (): Record<string, number> => {
  try {
    return JSON.parse(localStorage.getItem(KEY) ?? '{}') as Record<string, number>;
  } catch {
    return {};
  }
};
/** Only a number is kept: the words of a place can contain a name. */
const numberOf = (s: string) => [...s].reduce((n, c) => (n * 31 + c.charCodeAt(0)) | 0, 7);

/** Somebody has opened "more". At the third time in the same place, the complete view is offered for this window, once. */
export function openedMore(app: string, place: string): void {
  const h = help.get();
  if (!h || app === 'none' || howMuch(h, app) === 'complete') return;
  const all = read();
  if (all[app] === -1) return;
  const at = `${app}/${numberOf(place)}`;
  const n = (all[at] ?? 0) + 1;
  const next = n < often ? { ...all, [at]: n } : { ...Object.fromEntries(Object.entries(all).filter(([k]) => !k.startsWith(`${app}/`))), [app]: -1 };
  try {
    localStorage.setItem(KEY, JSON.stringify(next));
  } catch {
    return; // without a memory it would be offered again and again
  }
  if (n >= often) notify({ key: 'more', text: tr('core', 'help.view.often'), body: tr('core', 'help.view.oftenBody'), action: { label: tr('core', 'help.view.offer'), run: () => setHowMuch(app, 'complete') } });
}

/** A command that waits for the terminal in front. It never stands in an address, so no link can put one there. */
export const waitingCommand = store('');
/** Opens the terminal with this command at the prompt. It does not run before the person presses Enter. */
export function putAtPrompt(command: string): boolean {
  waitingCommand.set(command);
  const open = openApp('terminal');
  if (!open) waitingCommand.set('');
  return open;
}

/** Opens help at one place: { article }, { error }, { search }, { tab }. False if it is switched off. */
export const openHelp = (params: { article?: string; at?: number; error?: string; search?: string; tab?: string; from?: string }): boolean =>
  openApp('help', { tab: undefined, article: undefined, at: undefined, error: undefined, search: undefined, from: undefined, ...params });
