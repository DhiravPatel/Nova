import { CircleCheck, OctagonX } from 'lucide-react';
import type { AccessObject } from '@/sdk/access.ts';
import { format } from '@/sdk/format.ts';
import { tr } from '@/i18n';
import { display } from '@/shared/names.ts';
import { useCore } from './base.ts';
import { Notice } from './states.tsx';
import { Code, KeyValue } from './values.tsx';

/** The reach of a right. See docs/api-people.md. */
export interface AccessScope { kind: string; id?: string; env?: string; name?: string }
export interface AccessDecision {
  allowed: boolean;
  rule: string;
  permission: string;
  /** The sentence of the permission. */
  allows: string;
  access?: { role?: string; permission?: string; scope: AccessScope; until?: string; endedAt?: string };
  place?: AccessObject & { project?: string; projectName?: string };
  person: { id: string; name: string };
  fullControl: boolean;
  terminal: boolean;
  givers: string[];
  linux?: { path: string; owner: string; group: string; mode: string; needs: 'read' | 'write' | 'enter'; ok: boolean };
}

const kinds = ['everything', 'project', 'environment', 'folder', 'container', 'database', 'service'];
const rules = ['signed-in', 'grant', 'raised', 'own', 'no-grant', 'outside', 'except', 'ended', 'whole', 'state', 'unknown', 'console', 'unreadable'];

const words = (form: 'label' | 'inside', s: AccessScope): string => {
  const kind = s.kind === 'server' ? 'everything' : kinds.includes(s.kind) ? s.kind : 'other';
  // As an exception: every project, also those that come later.
  if (kind === 'project' && s.id === '*') return tr('core', `access.${form}.projects`);
  // Names that the person may not see are left out by the server.
  if (kind !== 'everything' && !(s.name || s.id)) return tr('core', `access.${form}.hidden`);
  return tr('core', `access.${form}.${kind}`, { name: display(s.name || s.id || ''), env: s.env ?? '' });
};
/** "Project shop", for lists. */
export const scopeLabel = (s: AccessScope): string => words('label', s);
/** "the project shop", inside a sentence. */
export const scopeInside = (s: AccessScope): string => words('inside', s);

/** Which rule decided, what would change it, and who can help (PRM-10). */
export function DecisionView({ decision: d }: { decision: AccessDecision }) {
  const c = useCore();
  const a = d.access;
  const v = {
    name: d.person.name,
    what: a?.role ? c('access.byRole', { role: a.role }) : c('access.byRight'),
    scope: a ? scopeInside(a.scope) : '',
    place: d.place ? scopeInside(d.place) : c('access.inside.hidden'),
    time: a?.endedAt || a?.until ? format.dateTime((a.endedAt || a.until)!) : '',
  };
  const rule = rules.includes(d.rule) ? d.rule : d.allowed ? 'grant' : 'no-grant';
  return (
    <div className="flex flex-col gap-3">
      <div role="status" className="flex items-start gap-2">
        {d.allowed ? <CircleCheck size={20} aria-hidden className="mt-0.5 shrink-0 text-success" /> : <OctagonX size={20} aria-hidden className="mt-0.5 shrink-0 text-danger" />}
        <div className="min-w-0 [overflow-wrap:anywhere]">
          <p className="font-semibold">{c(d.allowed ? 'access.allowed' : 'access.refused')}</p>
          <p>{c(`access.rule.${rule}`, v)}</p>
        </div>
      </div>
      <KeyValue items={[
        { label: c('access.right'), value: <>{d.allows} <Code>{d.permission}</Code></> },
        ...(d.place ? [{ label: c('access.object'), value: scopeLabel(d.place) }] : []),
      ]} />
      {d.linux && (
        <Notice tone={d.linux.ok ? 'neutral' : 'warning'} title={c(d.linux.ok ? 'access.linuxOk' : d.allowed ? 'access.linuxRefuses' : 'access.linuxAlso')}>
          {c('access.linux', { path: display(d.linux.path), owner: d.linux.owner, group: d.linux.group, mode: d.linux.mode })} {!d.linux.ok && c(`access.needs.${d.linux.needs}`)}
        </Notice>
      )}
      {d.terminal && d.fullControl && <Notice tone="warning">{c('access.terminal', { name: d.person.name })}</Notice>}
      {!d.allowed && <p className="text-soft">{d.givers.length ? c('access.givers', { names: format.list(d.givers) }) : c('access.noGivers')}</p>}
    </div>
  );
}
