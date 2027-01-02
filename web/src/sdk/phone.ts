import { store } from './store.ts';

/** Choices for a phone or tablet. They belong to the device and not to the person (DSK-13). */
export interface Phone {
  start: 'overview' | 'alerts' | 'last';
  /** Escape, Tab, Control and arrows above the keyboard. */
  keyRow: boolean;
}
const KEY = 'nova.phone';
const standard: Phone = { start: 'overview', keyRow: true };
function read(): Phone {
  try {
    const p = JSON.parse(localStorage.getItem(KEY) ?? '{}') as Partial<Phone> | null;
    return { start: p?.start === 'alerts' || p?.start === 'last' ? p.start : 'overview', keyRow: p?.keyRow !== false };
  } catch {
    return standard;
  }
}
export const phone = store<Phone>(read());
export function setPhone(p: Partial<Phone>): void {
  phone.set((x) => ({ ...x, ...p }));
  try {
    localStorage.setItem(KEY, JSON.stringify(phone.get()));
  } catch {
    // Without storage the choice lasts until the page is closed.
  }
}
