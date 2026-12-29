import type { ShellInfo } from './link.ts';

const last = (p: string) => p.split('/').filter(Boolean).at(-1) ?? '/';
/** The name given by the person, or the running program and its folder. */
export const shellName = (i: ShellInfo, home?: string): string => i.name || `${i.program || last(i.shell)} · ${i.folder === home ? '~' : last(i.folder)}`;
