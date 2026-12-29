import { useState } from 'react';
import { useT } from '@/i18n';
import { useCan, useStream } from '@/sdk';
import { CodeBlock, State, type LogMessage } from '@/ui';
import type { Service, StateId } from './types.ts';

const tones = { off: 'off', starting: 'busy', running: 'success', failed: 'danger', stopping: 'busy', waits: 'info', done: 'neutral', masked: 'off' } as const;

export function StateOf({ state }: { state: StateId }) {
  const t = useT('svc');
  return <State tone={tones[state]}>{t(`state.${state}`)}</State>;
}

/** The words for a service: what it is for people, and what it does. */
export function useWords() {
  const t = useT('svc');
  return {
    title: (s: Service) => (s.known ? t(`known.${s.known as 'nginx'}.name`) : s.title || s.name),
    what: (s: Service) => (s.known ? t(`known.${s.known as 'nginx'}.what`) : s.title),
  };
}

/** The last lines of a service, for a failure. Without the right for logs there is nothing. */
export function LastLines({ unit }: { unit: string }) {
  const t = useT('svc');
  const may = useCan('logs.read');
  const [lines, setLines] = useState<string[]>([]);
  useStream<LogMessage>('logs.follow', { kind: 'service', name: unit, lines: 12 }, (m) => setLines((l) => [...l, ...m.entries.filter((e) => e.text).map((e) => e.text)].slice(-12)), { enabled: may });
  return lines.length > 0 ? <CodeBlock text={lines.join('\n')} label={t('lines')} wrap maxHeight="12rem" /> : null;
}
