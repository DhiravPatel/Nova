import { useCallback, useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, useWindow, useWish } from '@/sdk';
import { Badge, Button, Combobox, Disclosure, Field, Notice, scopeInside, scopeLabel, Select, State, TextInput, View, type Option } from '@/ui';
import type { Access, Look, Permission, Person, Remind, Role, RoleInfo, Scope, ScopeChoice, ScopeKind } from './types.ts';

/** Everything that can change what these pages show. */
export const live = ['person.*', 'identity.*', 'grant.*', 'access.*', 'role.*', 'server.ownership-changed'];
export const reads = ['prm.people.list', 'prm.person.get', 'prm.roles.list', 'prm.requests.list', 'prm.ownership.get', 'prm.accounts.list'];

export interface Params { [key: string]: unknown; tab?: string; person?: string; view?: string; invite?: boolean; leave?: string; search?: string }
export function useParams() {
  const w = useWindow();
  const { setParams } = w;
  /** Goes to another place. Everything that is not named is forgotten. */
  const go = useCallback((to: Params) => setParams({ tab: undefined, person: undefined, view: undefined, invite: undefined, leave: undefined, search: undefined, ...to }), [setParams]);
  return { p: w.params as Params, set: setParams as (p: Params, o?: { replace?: boolean }) => void, go };
}

export const useRoles = () => useWish<RoleInfo[]>('prm.roles.list', {}, { on: live });

export const roleTone = { Owner: 'danger', Administrator: 'warning', Developer: 'info', Operator: 'info', Viewer: 'neutral', Guest: 'neutral' } as const satisfies Record<Role, string>;
/** The name of the role, or that it is one single right. */
export const accessName = (t: T, a: Pick<Access, 'role' | 'permission'>) => a.role ?? t('access.single', { permission: a.permission ?? '' });

export function StateMark({ p }: { p: Pick<Person, 'state'> }) {
  const t = useT('prm');
  return <State tone={p.state === 'active' ? 'success' : 'off'}>{t(`state.${p.state}`)}</State>;
}

/** Says in words why an account counts as root. */
export function reasons(t: T, list: string[]): string {
  return list.map((r) => {
    const [kind, name] = [r.split(':', 1)[0]!, r.slice(r.indexOf(':') + 1)];
    return kind === 'group' || kind === 'owns' ? t(`full.${kind}`, { name }) : t(t.has(`full.${r}`) ? `full.${r}` : 'full.unknown');
  }).join(', ');
}
export function FullControl({ account, why, children }: { account: string; why: string[]; children?: string }) {
  const t = useT('prm');
  if (!why.length) return null;
  return <Notice tone="warning" title={t('full.title', { account })}>{t('full.why', { reasons: why.length, list: reasons(t, why) })} {children}</Notice>;
}

/** The six roles. Those that may not be given are shown with the reason. */
export function roleOptions(t: T, roles: RoleInfo[]): Option<Role>[] {
  return roles.map((r) => ({ value: r.name, label: r.name, hint: t(`role.${r.name}`), disabledReason: r.mayGive ? undefined : t(`role.why.${r.why === 'owner' ? 'owner' : 'above'}`) }));
}

// ---- Where a right reaches ---------------------------------------------------

const same = (a: Scope, b: Scope) => a.kind === b.kind && a.id === b.id && a.env === b.env;

/** Chooses one thing of a kind by its name. */
export function Pick({ kind, value, onChange, label, hint, required, error }: { kind: ScopeKind; value: Scope | null; onChange: (s: Scope | null, all?: ScopeChoice) => void; label: string; hint?: string; required?: boolean; error?: string }) {
  const t = useT('prm');
  const [text, setText] = useState(value ? value.name ?? value.id ?? '' : '');
  const list = useWish<ScopeChoice[]>('prm.scopes.list', { kind, search: value ? '' : text.trim() }, { keep: true });
  const names = new Map<string, ScopeChoice>();
  for (const x of list.data ?? []) {
    const base = [x.scope.name ?? x.scope.id ?? '', x.scope.env].filter(Boolean).join(' · ');
    // Two things with the same name are told apart by the project, or by their identity.
    const name = !names.has(base) ? base : [base, x.projectName ?? x.scope.id].join(' · ');
    names.set(names.has(name) ? `${name} · ${x.scope.id}` : name, x);
  }
  return (
    <Field label={label} hint={hint} required={required} error={error} check={() => (text.trim() && !value ? t('scope.choose') : list.fault ? list.fault.message : null)}>
      <Combobox value={text} onChange={(v) => { setText(v); const x = names.get(v); onChange(x?.scope ?? null, x); }} options={[...names].map(([name, x]) => ({ value: name, label: name, hint: x.projectName && kind !== 'project' ? x.projectName : undefined }))} />
    </Field>
  );
}

const kinds: ScopeKind[] = ['project', 'environment', 'folder', 'container', 'database', 'service'];
const inner: ScopeKind[] = ['environment', 'folder', 'container', 'database', 'service'];

/** Everything, or one part of the server, with exceptions (PRM-05). `scope` is null until something is chosen. */
export function ScopeFields({ scope, except, onScope, onExcept, whole, one, everything = true }: {
  scope: Scope | null; except: Scope[]; onScope: (s: Scope | null) => void; onExcept: (l: Scope[]) => void;
  /** The role always covers the whole server. */
  whole?: boolean;
  /** The role always covers exactly one project. */
  one?: boolean;
  /** Whether the whole server can be chosen. */
  everything?: boolean;
}) {
  const t = useT('prm');
  const [kind, setKind] = useState<ScopeKind>(scope?.kind ?? 'project');
  const [comes, setComes] = useState<ScopeChoice>();
  if (whole) return <Notice tone="neutral">{t('scope.whole')}</Notice>;
  const options = one ? ['project' as const] : [...kinds, ...(everything ? ['everything' as const] : [])];
  return (
    <>
      <Field label={t('scope.kind')} hint={one ? t('scope.one') : undefined} required>
        <Select value={kind} onChange={(k) => { setKind(k); setComes(undefined); onExcept([]); onScope(k === 'everything' ? { kind: k } : null); }} options={options.map((k) => ({ value: k, label: t(`scope.kinds.${k}`), hint: t.has(`scope.hint.${k}`) ? t(`scope.hint.${k}`) : undefined }))} />
      </Field>
      {kind !== 'everything' && <Pick key={kind} kind={kind} value={scope} onChange={(s, c) => { onScope(s); setComes(c); onExcept([]); }} label={t(`scope.name.${kind}`)} required />}
      {scope && !!comes?.includes.length && <p className="text-small text-soft">{t('scope.includes', { list: format.list(comes.includes.filter((x) => x.count > 0).map((x) => t(t.has(`scope.part.${x.kind}`) ? `scope.part.${x.kind}` : 'scope.part.part', { count: x.count }))) })}</p>}
      {(scope?.kind === 'project' || scope?.kind === 'everything') && <Except list={except} onChange={onExcept} />}
    </>
  );
}

function Except({ list, onChange }: { list: Scope[]; onChange: (l: Scope[]) => void }) {
  const t = useT('prm');
  const [kind, setKind] = useState<ScopeKind>('container');
  const [one, setOne] = useState<Scope | null>(null);
  const [round, setRound] = useState(0);
  return (
    <Disclosure title={list.length ? t('except.some', { count: list.length }) : t('except.title')} open={list.length > 0}>
      <div className="flex flex-col gap-3">
        <p className="text-small text-soft">{t('except.about')}</p>
        {list.length > 0 && (
          <ul aria-label={t('except.list')} className="flex flex-col gap-1">
            {list.map((s) => <li key={`${s.kind} ${s.id} ${s.env}`} className="flex items-center justify-between gap-2"><span className="min-w-0 [overflow-wrap:anywhere]">{scopeLabel(s)}</span><Button small onClick={() => onChange(list.filter((x) => !same(x, s)))} aria-label={t('except.removeName', { name: scopeLabel(s) })}>{t('except.remove')}</Button></li>)}
          </ul>
        )}
        <Field label={t('except.kind')}><Select value={kind} onChange={(k) => { setKind(k); setOne(null); }} options={inner.map((k) => ({ value: k, label: t(`scope.kinds.${k}`) }))} /></Field>
        <Pick key={`${kind} ${round}`} kind={kind} value={one} onChange={setOne} label={t(`scope.name.${kind}`)} />
        <Button className="self-start" disabledReason={one ? undefined : t('scope.choose')} onClick={() => { if (one && !list.some((x) => same(x, one))) onChange([...list, one]); setOne(null); setRound(round + 1); }}>{t('except.add')}</Button>
      </div>
    </Disclosure>
  );
}

// ---- How long ----------------------------------------------------------------

const DAY = 86_400_000;
export interface End { choice: 'never' | '1' | '7' | '30' | '90' | 'keep' | 'date'; date: string; remind: Remind }
export const noEnd: End = { choice: 'never', date: '', remind: 'offer' };
const pad = (n: number) => String(n).padStart(2, '0');
const dayOf = (at: number) => { const d = new Date(at); return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`; };
/** The exact moment: a chosen day counts to its last second, in the time zone of this browser. */
export function endMoment(e: End, keep?: string): string | undefined {
  if (e.choice === 'never') return undefined;
  if (e.choice === 'keep') return keep;
  if (e.choice !== 'date') return new Date(Date.now() + Number(e.choice) * DAY).toISOString();
  const d = new Date(`${e.date}T23:59:59`);
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}
/** The former end of a right as a choice. */
export const endOf = (a?: Pick<Access, 'until' | 'remind'>): End => (a?.until ? { choice: 'keep', date: '', remind: a.remind } : { ...noEnd, remind: a?.remind ?? 'offer' });

export function EndFields({ value, onChange, needed, keep, label, reminds = true, error }: { value: End; onChange: (e: End) => void; needed?: boolean; keep?: string; label?: string; reminds?: boolean; error?: string }) {
  const t = useT('prm');
  const choices = [...(needed ? [] : ['never' as const]), ...(keep ? ['keep' as const] : []), '1' as const, '7' as const, '30' as const, '90' as const, 'date' as const];
  const past = value.choice === 'date' && !!value.date && (endMoment(value) ?? '') < new Date().toISOString();
  return (
    <>
      <Field label={label ?? t('end.label')} hint={needed ? t('end.needed') : undefined} required error={value.choice === 'date' ? undefined : error}>
        <Select value={value.choice} onChange={(choice) => onChange({ ...value, choice, date: value.date || dayOf(Date.now() + 7 * DAY) })}
          options={choices.map((c) => ({ value: c, label: c === 'never' ? t('end.never') : c === 'date' ? t('end.date') : c === 'keep' ? t('end.keep', { time: format.dateTime(keep!) }) : t('end.days', { days: Number(c) }) }))} />
      </Field>
      {value.choice === 'date' && <Field label={t('end.day')} hint={t('end.dayHint')} required error={error} check={() => (past ? t('end.past') : null)}><TextInput type="date" value={value.date} onChange={(date) => onChange({ ...value, date })} /></Field>}
      {reminds && value.choice !== 'never' && (
        <Field label={t('end.before')} required><Select value={value.remind} onChange={(remind) => onChange({ ...value, remind })} options={(['offer', 'remind'] as const).map((r) => ({ value: r, label: t(`end.remind.${r}`) }))} /></Field>
      )}
    </>
  );
}

// ---- What a change means -------------------------------------------------------

const FEW = 5;
export function Rights({ list, title, empty }: { list: Permission[]; title: string; empty?: string }) {
  const t = useT('prm');
  // The risky ones are never hidden behind the fold.
  const sorted = [...list].sort((a, b) => Number(b.risky) - Number(a.risky));
  const show = Math.max(FEW, sorted.filter((x) => x.risky).length);
  const items = (l: Permission[]) => <ul className="list-disc pl-5">{l.map((x) => <li key={x.name}>{x.allows} {x.risky && <Badge tone="warning">{t('look.risky')}</Badge>}</li>)}</ul>;
  return (
    <div className="min-w-0">
      <h3 className="font-semibold">{title}</h3>
      {!list.length ? <p className="text-soft">{empty ?? t('look.nothing')}</p> : (
        <>{items(sorted.slice(0, show))}{sorted.length > show && <Disclosure title={t('look.more', { count: sorted.length - show })}>{items(sorted.slice(show))}</Disclosure>}</>
      )}
    </div>
  );
}

/** Two short lists, gains and losses, and what a role cannot limit (PRM-03). */
export function Effect({ input, name }: { input: { person?: string; role: Role; scope: Scope | null; except: Scope[]; until?: string; replaces?: string }; name: string }) {
  const t = useT('prm');
  const look = useWish<Look>('prm.access.look', { ...input, until: undefined }, { enabled: !!input.scope, keep: true });
  if (!input.scope) return <p className="text-small text-soft">{t('look.waiting')}</p>;
  return (
    <section aria-label={t('look.title')} className="@container rounded-md border border-line p-3">
      <View state={look} skeleton="text">
        {(l) => (
          <div className="flex flex-col gap-3">
            <div className="grid gap-3 @sm:grid-cols-2"><Rights title={t('look.gains')} list={l.gains} /><Rights title={t('look.loses')} list={l.loses} /></div>
            {l.empty && <Notice>{t('look.empty')}</Notice>}
            {l.outside && <p className="text-small text-soft">{t('look.outside', { name: l.outside })}</p>}
            {l.terminal && l.fullControl && <Notice tone="warning" title={t('look.terminal')}>{t('look.terminalBody', { name })}</Notice>}
          </div>
        )}
      </View>
    </section>
  );
}

/** A Guest sees one project, and whatever is given in addition. */
export const oneProject = (role?: Role) => role === 'Guest';
/** The scope that stays when another role is chosen. */
export const stays = (role: Role, s: Scope | null): Scope | null => (s && oneProject(role) && s.kind !== 'project' ? null : s);

/** "Developer for the project shop", in one line. */
export const accessLine = (t: T, a: Pick<Access, 'role' | 'permission' | 'scope'>) => t('access.line', { what: accessName(t, a), scope: scopeInside(a.scope) });
