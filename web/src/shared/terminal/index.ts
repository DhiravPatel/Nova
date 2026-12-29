/**
 * Shells for other applications (EDT-10). An application may import only this
 * file. Shells are opened with the wish 'terminal.open'; the server keeps them.
 */
import { lazy } from 'react';
export type { ScreenHandle, ScreenProps } from './Screen.tsx';
export type { ShellInfo } from './link.ts';
export { clipboardPrograms, readerMode, standardPrefs, useChoices, type TerminalChoices, type TerminalPrefs } from './prefs.ts';
export { shellName } from './name.ts';
/** The screen of one shell. It is loaded when the first one is shown. */
export const TerminalScreen = lazy(() => import('./Screen.tsx'));
