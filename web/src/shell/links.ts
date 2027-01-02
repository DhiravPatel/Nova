import { tr } from '@/i18n';
import type { AppDef } from '@/sdk/apps.ts';
import { copyText } from '@/sdk/files.ts';
import { can, me } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { stable, store } from '@/sdk/store.ts';
import type { Params } from '@/sdk/window.ts';
import { wish } from '@/sdk/wish.ts';
import { toHash } from './address.ts';
import { getWin, type Win } from './desk.ts';
import { knownApp, whyNot } from './registry.ts';
import './texts.ts';

/** The mark of this server, from the stored layout. It tells two servers behind the same address apart. */
export const serverMark = store('');

const PROBE = '/\u0001';
/** The thing that parameters point at: the way from a thing to its window, read backwards. */
export function thingOf(app: AppDef | undefined, params: Params): { kind: string; id: string; params: Params } | null {
  let best: { kind: string; id: string; params: Params } | null = null;
  // A file is shown inside of its folder, which the general way cannot see.
  if (app?.id === 'files' && typeof params['path'] === 'string' && typeof params['show'] === 'string') {
    return { kind: 'file', id: `${params['path'].replace(/\/$/, '')}/${params['show']}`, params: { path: params['path'], show: params['show'] } };
  }
  for (const [kind, open] of Object.entries(app?.opens ?? {})) {
    let shape: Params;
    try {
      shape = open({ kind, id: PROBE, name: '' });
    } catch {
      continue;
    }
    const keys = Object.entries(shape).filter(([, v]) => v !== undefined && v !== '');
    const hole = keys.find(([, v]) => v === PROBE)?.[0];
    const id = hole && params[hole];
    if (typeof id !== 'string' || !id || !keys.every(([k, v]) => v === PROBE ? params[k] === id : stable(v) === stable(params[k]))) continue;
    if (!best || keys.length > Object.keys(best.params).length) best = { kind, id, params: Object.fromEntries(keys.map(([k, v]) => [k, v === PROBE ? id : v])) };
  }
  return best;
}

/** Takes the mark of the server out of an address. */
export function strip(hash: string): { clean: string; server: { id: string; name: string } | null } {
  const [path = '', query = ''] = hash.split(/\?(.*)/s);
  const q = new URLSearchParams(query);
  const mark = q.get('~');
  q.delete('~');
  const rest = q.toString();
  const at = mark?.indexOf(':') ?? -1;
  return { clean: rest ? `${path}?${rest}` : path, server: mark && at > 0 ? { id: mark.slice(0, at), name: mark.slice(at + 1, at + 41) } : null };
}

export function linkOf(w: Win, objectOnly = false): string {
  const params = objectOnly ? (thingOf(knownApp(w.app), w.params)?.params ?? {}) : w.params;
  const hash = toHash(w.app, params);
  const mark = serverMark.get() && new URLSearchParams({ '~': `${serverMark.get()}:${me.get()?.server.name ?? ''}` }).toString();
  return `${location.origin}${location.pathname}${hash}${mark ? `${hash.includes('?') ? '&' : '?'}${mark}` : ''}`;
}
export async function copyWindowLink(id: string, objectOnly = false): Promise<void> {
  const w = getWin(id);
  if (w && (await copyText(linkOf(w, objectOnly)))) notify({ key: 'copy', tone: 'success', text: tr('shell', 'link.copied'), body: tr('shell', 'link.copiedNext') });
}
/** Puts the address of a window among the person's own messages, for the computer (DSK-13-E1). */
export const sendToMe = (w: Win, title: string): Promise<unknown> => wish('desktop.link.send', { link: toHash(w.app, w.params), title: title.slice(0, 200) });

export interface Problem {
  why: 'server' | 'right' | 'off' | 'unknown';
  app?: AppDef;
  server?: string;
  params: Params;
  appId: string;
}
/** Why a link did not open. The shell shows it as a dialog. */
export const linkProblem = store<Problem | null>(null);
/** True if the link cannot be followed here; then the reason is on the screen. */
export function explain(at: { app: string; params: Params }, server: { id: string; name: string } | null): boolean {
  const why = server && serverMark.get() && server.id !== serverMark.get() ? 'server' : whyNot(at.app);
  if (!why) return false;
  linkProblem.set({ why, app: knownApp(at.app), appId: at.app, params: at.params, server: server?.name });
  return true;
}

export interface Gone { deleted: boolean; at?: string; by?: string; name?: string; history: boolean }
/** Things behind links that were deleted, by the window that shows them (DSK-16-E1). */
export const goneThings = store<Record<string, { params: string; kind: string; id: string } & Gone>>({});
export async function lookAfter(w: Win): Promise<void> {
  const thing = thingOf(knownApp(w.app), w.params);
  if (!thing || !can('signed-in')) return;
  try {
    const g = await wish<Gone>('desktop.link.look', { kind: thing.kind, id: thing.id }, { interactive: false, reading: true });
    if (g.deleted) goneThings.set((m) => ({ ...m, [w.id]: { ...g, kind: thing.kind, id: thing.id, params: stable(w.params) } }));
  } catch {
    // The window itself says what it could not find.
  }
}
export const forgetGone = (id: string): void => goneThings.set(({ [id]: _, ...rest }) => rest);
