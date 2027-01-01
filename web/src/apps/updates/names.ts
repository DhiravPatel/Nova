import type { T } from '@/i18n';
import texts from './en.json';

const modules: Record<string, string> = texts.module;

/** A module by its name for people; an unknown one keeps its code. */
export const moduleName = (t: T, code: string) => (code in modules ? t(`module.${code}`) : code);

/** With the code, where a command on the server needs it. */
export const moduleCode = (t: T, code: string) => (code in modules ? t('moduleCode', { name: moduleName(t, code), code }) : code);
