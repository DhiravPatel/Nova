import { registerTexts, useT } from '@/i18n';
import texts from './en.json';

registerTexts('gate', 'GTE', texts, () => Promise.resolve(texts));
export const useGate = () => useT('gate');
