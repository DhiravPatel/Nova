import { addTexts, useT, type T } from '@/i18n';
import texts from './en.json';

/** The texts of the newer parts of the desktop: workspaces, arrangements, links, quick settings. */
addTexts('shell', texts);
export const useShell = (): T => useT('shell');
