import { tr } from '@/i18n';
import type { AppDef } from '@/sdk/apps.ts';
import { can, me } from '@/sdk/me.ts';

const found = import.meta.glob<{ default: AppDef }>('../apps/*/index.ts', { eager: true });
const all = new Map<string, AppDef>();

/** Adds an application. The mock uses it for the demo; everything else is found by its folder. */
export function registerApp(a: AppDef): void {
  all.set(a.id, a);
}
for (const [path, m] of Object.entries(found)) {
  const folder = path.split('/')[2]!;
  if (m.default?.id !== folder) console.error(`Application in src/apps/${folder} must export defineApp({ id: '${folder}' })`);
  else registerApp(m.default);
}

const byTitle = (a: AppDef, b: AppDef) => appTitle(a).localeCompare(appTitle(b));
export const appTitle = (a: AppDef): string => tr(a.id, a.title);
/** Whether it exists for the person, or only in the code. */
export const knownApp = (id: string): AppDef | undefined => all.get(id);
/** Whether a module only shows things, or is switched off on this server (SET-06). */
export const isOff = (module: string): boolean => !!me.get()?.server.off?.includes(module);
export const isViewOnly = (module: string): boolean => !!me.get()?.server.viewOnly?.includes(module);
/** Why an application does not open. Null if it does. */
export function whyNot(id: string): 'unknown' | 'off' | 'right' | null {
  const a = all.get(id);
  return !a ? 'unknown' : isOff(a.module) ? 'off' : can(a.permission) ? null : 'right';
}
export const allowedApp = (id: string): AppDef | undefined => (whyNot(id) ? undefined : all.get(id));
export const allowedApps = (): AppDef[] => [...all.values()].filter((a) => !whyNot(a.id)).sort(byTitle);
