import { createContext, useContext } from 'react';
import { useT } from '@/i18n';
import { listApps, openApp, type Fault } from '@/sdk';
import { Notice, type Tone } from '@/ui';
import type { Asked, Overview } from './types.ts';

export interface Shop {
  /** Undefined until it has arrived. */
  o?: Overview;
  /** Why nothing can be changed right now. */
  stop?: string;
  /** Shows what a change would do. Nothing happens before it is confirmed there. */
  plan(asked: Asked, automatic?: boolean): void;
}
export const ShopContext = createContext<Shop>({ plan() {} });
export const useShop = () => useContext(ShopContext);

/** A date that Go has never set. */
export const real = (at?: string): string | undefined => (at && !at.startsWith('0001-') ? at : undefined);
export const has = (app: string): boolean => listApps().some((a) => a.id === app);
export const short = (unit: string): string => unit.replace(/\.(service|scope)$/, '');
export const openService = (unit: string, tab?: string): boolean => openApp('services', { service: unit, tab });

/** A problem that the server has described, with the way on. */
export function Trouble({ fault, tone = 'warning', action, children }: { fault: Fault; tone?: Tone; action?: { label: string; run: () => unknown }; children?: React.ReactNode }) {
  return <Notice tone={tone} title={fault.message} action={action}>{fault.next && <p>{fault.next}</p>}{children}</Notice>;
}

/** The sources that do not answer, and why. */
export function SilentOnes({ o }: { o: Overview }) {
  const t = useT('packages');
  return <ul className="mt-1">{o.silent.map((s) => <li key={s.address}>{s.address ? <span className="font-mono">{s.address}</span> : t('silent.some')}: {t('silent.why', { why: s.why })}</li>)}</ul>;
}
