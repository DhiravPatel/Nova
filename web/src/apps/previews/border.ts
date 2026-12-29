import { toFault, wish } from '@/sdk';
import type { Border, Open, Result } from './types.ts';

/**
 * What a page inside NOVA may do. It never gets allow-top-navigation, so it cannot lead the desktop elsewhere, and its new windows keep these limits.
 * allow-same-origin gives it its own origin, which is not the one of NOVA; without it no application with a sign-in would work.
 */
export const LIMITS = 'allow-scripts allow-same-origin allow-forms allow-popups allow-modals allow-downloads allow-pointer-lock';

const KEY = 'nova-border';
export class NoAnswer extends Error {}

let running: Promise<Border> | null = null;

/** Lets a harmless page on the origin of the previews try to reach NOVA (PRV-04). One test at a time; the server judges the result. */
export function testBorder(waitMs = 15_000): Promise<Border> {
  running ??= run(waitMs).finally(() => { running = null; });
  return running;
}

async function run(waitMs: number): Promise<Border> {
  const test = await wish<{ id: string; canary: string; origin: string; address: string }>('previews.border.start', {});
  const channel = new BroadcastChannel(KEY);
  const call = setInterval(() => channel.postMessage(test.canary), 50);
  const frame = document.createElement('iframe');
  let hear: (e: MessageEvent) => void = () => {};
  try {
    localStorage.setItem(KEY, test.canary);
    sessionStorage.setItem(KEY, test.canary);
    const results = await new Promise<Result[]>((resolve, reject) => {
      const late = setTimeout(() => reject(new NoAnswer()), waitMs);
      hear = (e) => {
        const d = e.data as { novaBorder?: string; results?: Result[] } | null;
        if (e.origin !== test.origin || e.source !== frame.contentWindow || d?.novaBorder !== test.id || !Array.isArray(d.results)) return;
        clearTimeout(late);
        resolve(d.results.map((r) => ({ way: String(r.way), crossed: r.crossed !== false, detail: String(r.detail ?? '') })));
      };
      window.addEventListener('message', hear);
      frame.setAttribute('sandbox', LIMITS);
      frame.setAttribute('aria-hidden', 'true');
      frame.tabIndex = -1;
      frame.style.cssText = 'position:absolute;width:1px;height:1px;left:-10px;top:-10px;border:0;visibility:hidden';
      frame.src = test.address;
      document.body.append(frame);
    });
    // The page cannot know whether it has moved NOVA to another address. NOVA can.
    if (location.hash.includes(test.canary)) results.forEach((r) => { if (r.way === 'leave') r.crossed = true; });
    return await wish<Border>('previews.border.report', { id: test.id, results });
  } finally {
    window.removeEventListener('message', hear);
    clearInterval(call);
    channel.close();
    frame.remove();
    localStorage.removeItem(KEY);
    sessionStorage.removeItem(KEY);
  }
}

export interface OpenInput { port: number; path?: string; where?: 'window' | 'tab'; name?: 'local' | 'outside'; replace?: boolean }

/** Opens a preview. The first time in a session the border is tested before. */
export async function openPreview(input: OpenInput): Promise<Open> {
  try {
    return await wish<Open>('previews.open', input);
  } catch (e) {
    if (toFault(e).code !== 'PRV-BORDER-UNTESTED') throw e;
    await testBorder();
    return wish<Open>('previews.open', input);
  }
}
