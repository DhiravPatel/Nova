import { tr } from '@/i18n';
import { openApp } from '@/sdk/apps.ts';
import { openHelp } from '@/sdk/help.ts';
import { knownApp } from './registry.ts';

/** The explanation of a window (HLP-02). It lies beside the application, in src/apps/<id>/help.json. */
export interface Explanation {
  /** What the window is for. */
  intro: string;
  /** At most seven parts. `at` is the key of the text in en.json that stands at this place. */
  parts: { at: string; text: string }[];
  /** Technical words on this window. */
  words?: { word: string; text: string }[];
  /** The three most frequent tasks; `to` is "do:<application>/<command>", "app:<application>" or "article:<id>". */
  tasks: { text: string; to: string }[];
  article: string;
}

const files = import.meta.glob<Explanation>('../apps/*/help.json', { import: 'default' });
const loaded = new Map<string, Explanation | null>();
/** Comes together with the application, so that there is nothing to wait for later. */
export async function loadExplanation(app: string): Promise<Explanation | null> {
  if (loaded.has(app)) return loaded.get(app)!;
  const load = files[`../apps/${app}/help.json`];
  const e = load ? await load() : null;
  loaded.set(app, e);
  return e;
}
export const explanationOf = (app: string): Explanation | null | undefined => loaded.get(app);

/** Goes where a link of help leads. False if the person may not go there. */
export function follow(to: string): boolean {
  const [kind, rest = ''] = [to.slice(0, to.indexOf(':')), to.slice(to.indexOf(':') + 1)];
  if (kind === 'article') return openHelp({ article: rest });
  const [app = '', command] = rest.split('/');
  const c = command === undefined ? undefined : knownApp(app)?.commands?.find((x) => x.id === command);
  return openApp(app, c?.params);
}

const marks = 'button, [role=tab], [role=columnheader], [role=treeitem], h2, h3, label, legend, summary, a, [aria-label]';
/** The element of a window that carries this text now. */
export function markOf(root: HTMLElement, app: string, key: string): HTMLElement | undefined {
  const want = tr(app, key).trim();
  return [...root.querySelectorAll<HTMLElement>(marks)].find((e) => !e.closest('[data-explanation]') && e.getClientRects().length > 0 && (e.getAttribute('aria-label')?.trim() === want || e.textContent?.trim() === want));
}
