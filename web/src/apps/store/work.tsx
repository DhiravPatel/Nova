import { Bell, Book, Bookmark, ChartLine, CodeXml, DatabaseBackup, FileText, Gauge, Globe, Headphones, KeyRound, ListChecks, Newspaper, NotebookPen, Package, Wallet, Wrench, type LucideIcon } from 'lucide-react';
import { useT } from '@/i18n';
import { can, format, listApps, openApp } from '@/sdk';
import type { Act } from '@/ui';
import type { Installed, Short } from './types.ts';

/** The pictures that a description can name. It brings none of its own. */
const icons: Record<string, LucideIcon> = {
  bell: Bell, book: Book, bookmark: Bookmark, chart: ChartLine, checklist: ListChecks, code: CodeXml, document: FileText, gauge: Gauge, headphones: Headphones, key: KeyRound, money: Wallet, news: Newspaper, note: NotebookPen, tool: Wrench, web: Globe,
};
export const iconOf = (name: string): LucideIcon => icons[name] ?? Package;

export type T = ReturnType<typeof useT>;
export const MB = 1 << 20;
/** Everything that changes what is installed. */
export const changes = ['app.*', 'stack.*', 'container.*', 'engine.*'];
export const has = (id: string): boolean => listApps().some((a) => a.id === id);
export const size = (n: number): string => (n < 0 ? '–' : format.bytes(n));

/** Why an application does not fit this server. */
export function why(t: T, s: Short): string {
  return t(`why.${s.what}`, { need: size(s.need ?? 0), have: size(s.have ?? 0) });
}

/** Opens the page of an application: at its address, or through NOVA if it is private. */
export function openPage(a: Installed): void {
  const path = a.account.path ?? '';
  if (a.host) window.open(`https://${a.host}${path}`, '_blank', 'noopener,noreferrer');
  else openApp('previews', { port: a.port });
}

export const canOpen = (a: Installed): boolean => a.state === 'ready' && (!!a.host || has('previews'));

export function planBackup(t: T, project: string): Act | undefined {
  return has('backups') && can('backups.manage') ? { label: t('backup.plan'), icon: DatabaseBackup, run: () => openApp('backups', { start: true, project, tab: undefined, plan: undefined, copy: undefined }) } : undefined;
}

export const nameRule = /^[a-z][a-z0-9-]{0,38}[a-z0-9]$/;
