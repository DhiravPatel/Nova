import { useT } from '@/i18n';

/** Joins class names and leaves out what is not set. */
export const cx = (...c: (string | false | null | undefined)[]): string => c.filter(Boolean).join(' ');
export const useCore = () => useT('core');

export type Tone = 'neutral' | 'info' | 'success' | 'warning' | 'danger';
export const toneText: Record<Tone, string> = { neutral: 'text-soft', info: 'text-info', success: 'text-success', warning: 'text-warning', danger: 'text-danger' };
