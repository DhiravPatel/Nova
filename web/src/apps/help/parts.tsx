import { useT } from '@/i18n';
import { keysFor, listApps, openApp, useWindow, type Params } from '@/sdk';
import { Keys, LinkButton } from '@/ui';
import type { Span } from './types.ts';

/** The application of a module, if this person has it. */
export const appOf = (app?: string, module?: string) => listApps().find((a) => (app ? a.id === app : !!module && a.module === module));

/** Follows a link of the manual: "app:files?path=/srv", "do:files/new", "article:roles", "setting:…" or "error:…". */
export function useFollow(): { can(to: string): boolean; go(to: string): void } {
  const { setParams } = useWindow();
  const split = (to: string) => [to.slice(0, to.indexOf(':')), to.slice(to.indexOf(':') + 1)] as const;
  const target = (to: string): { app: string; params?: Params } | null => {
    const [kind, rest] = split(to);
    if (kind === 'setting') return { app: 'settings', params: { key: rest } };
    const [id = '', more] = rest.split(kind === 'do' ? '/' : '?');
    const a = listApps().find((x) => x.id === id);
    if (!a) return null;
    return { app: id, params: kind === 'do' ? a.commands?.find((x) => x.id === more)?.params : more ? Object.fromEntries(new URLSearchParams(more)) : undefined };
  };
  return {
    can: (to) => /^(article|error):/.test(to) || !!target(to),
    go: (to) => {
      const [kind, rest] = split(to);
      if (kind === 'article') return setParams({ article: rest, at: undefined, tab: undefined, error: undefined });
      if (kind === 'error') return setParams({ tab: 'error', error: rest, article: undefined });
      const x = target(to);
      if (x) openApp(x.app, x.params);
    },
  };
}

/** A sentence of the manual. */
export function Spans({ parts }: { parts: Span[] }) {
  const t = useT('hlp');
  const { can, go } = useFollow();
  return parts.map((s, i) => {
    switch (s.kind) {
      case 'label': return <b key={i}>{s.text}</b>;
      case 'code': return <code key={i} className="rounded-sm bg-sunken px-1 font-mono text-small [overflow-wrap:anywhere]">{s.text}</code>;
      case 'keys': return keysFor(s.text) ? <span key={i} className="inline-block align-middle"><Keys keys={keysFor(s.text)} /></span> : <span key={i}>{t('noKeys')}</span>;
      case 'value': return <LinkButton key={i} onClick={() => go(`setting:${s.to}`)}>{s.text}</LinkButton>;
      // Whoever may not open a place still reads the sentence.
      case 'link': return can(s.to!) ? <LinkButton key={i} onClick={() => go(s.to!)}>{s.text}</LinkButton> : <span key={i}>{s.text}</span>;
      default: return <span key={i}>{s.text}</span>;
    }
  });
}
