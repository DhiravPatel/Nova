import { KeySquare, Plus, SquareTerminal, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { ask, format, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, CodeBlock, Combobox, Dialog, DialogView, Disclosure, Field, Form, IconButton, KeyValue, Notice, NumberInput, Page, scopeInside, scopeLabel, Select, State, Table, TextArea, TextInput, Time, Toolbar, View, type Column } from '@/ui';
import Companion from './Companion.tsx';
import type { Token, TokenChoices, TokenMade, TokenRight } from './types.ts';

const reads = ['iam.tokens.list', 'iam.tokens.check'];
const same = (a: TokenRight, b: TokenRight) => a.permission === b.permission && a.scope.kind === b.scope.kind && a.scope.id === b.scope.id && a.scope.env === b.scope.env;

/** Ready-made purposes. Only those are offered whose rights the person has. */
export const purposes = {
  deploy: ['apps.read', 'apps.deploy'],
  watch: ['metrics.read', 'alerts.read'],
  backup: ['backups.read', 'backups.run'],
};
type Purpose = keyof typeof purposes | 'one';

export default function Tokens() {
  const t = useT('iam');
  const { params, setParams } = useWindow();
  const may = useCan('tokens.manage');
  const list = useWish<Token[]>('iam.tokens.list', {}, { on: ['token.*', 'grant.*', 'access.*'] });
  const [made, setMade] = useState<TokenMade>();
  const [shown, setShown] = useState<Token>();
  const named = (x: Token) => ({ id: x.id, name: x.name });
  const revoke = useAction<{ id: string; name: string }>('iam.tokens.revoke', {
    invalidate: reads, done: (_, i) => t('tokens.revoked', { name: i.name }),
    ask: (i) => ({ title: t('tokens.askRevoke', { name: i.name }), body: t('tokens.askRevokeBody'), verb: t('tokens.revoke'), keep: t('tokens.keep') }),
  });
  const replace = useAction<{ id: string; name: string }, TokenMade>('iam.tokens.replace', {
    invalidate: reads, onDone: setMade,
    ask: (i) => ({ title: t('tokens.askReplace', { name: i.name }), body: t('tokens.askReplaceBody'), verb: t('tokens.replace'), keep: t('tokens.keep') }),
  });
  const release = useAction<{ id: string; name: string }>('iam.tokens.release', { invalidate: reads, done: (_, i) => t('tokens.released', { name: i.name }) });
  const columns: Column<Token>[] = [
    { id: 'name', header: t('tokens.name'), value: (x) => x.name },
    { id: 'state', header: t('tokens.state'), width: 190, value: (x) => x.state, cell: (x) => <Mark x={x} /> },
    { id: 'used', header: t('tokens.used'), width: 150, hideBelow: 560, value: (x) => x.usedAt ?? '', cell: (x) => (x.usedAt ? <Time at={x.usedAt} /> : t('tokens.never')) },
    { id: 'until', header: t('tokens.until'), width: 150, hideBelow: 420, value: (x) => x.until, cell: (x) => <Time at={x.until} /> },
  ];
  const add = () => setParams({ open: 'token' });
  return (
    <Page toolbar={
      <Toolbar label={t('tabs.tokens')}>
        <p className="min-w-0 flex-1 basis-64 text-small text-soft">{t('tokens.about')}</p>
        <Button icon={SquareTerminal} onClick={() => setParams({ open: 'companion' })}>{t('companion.open')}</Button>
        {may && <Button icon={Plus} variant="primary" onClick={add}>{t('tokens.add')}</Button>}
      </Toolbar>}>
      <View state={list} isEmpty={(l) => !l.length} empty={{ title: t('tokens.emptyTitle'), body: t(may ? 'tokens.emptyBody' : 'tokens.emptyNot'), icon: KeySquare, action: may ? { label: t('tokens.add'), run: add, icon: Plus } : undefined }}>
        {(rows) => (
          <Table label={t('tabs.tokens')} rows={rows} rowKey={(x) => x.id} columns={columns} summary={t('tokens.count', { count: rows.length })} onOpen={setShown}
            menu={([x]) => (x ? [
              { label: t('tokens.show'), run: () => setShown(x) },
              ...(x.state === 'paused' ? [{ label: t('tokens.release'), run: () => release.run(named(x)) }] : []),
              ...(may ? [{ label: t('tokens.replace'), run: () => replace.run(named(x)) }] : []),
              { label: t('tokens.revoke'), danger: true, run: () => revoke.run(named(x)) },
            ] : [])} />
        )}
      </View>
      {may && params.open === 'token' && !made && <MakeDialog rights={params.rights} onClose={() => setParams({ open: undefined, rights: undefined })} onMade={(m) => { setMade(m); setParams({ open: undefined, rights: undefined }); }} />}
      {params.open === 'companion' && <Companion onClose={() => setParams({ open: undefined })} />}
      {made && <SecretDialog made={made} onClose={() => setMade(undefined)} />}
      {shown && <TokenDialog token={list.data?.find((x) => x.id === shown.id) ?? shown} onClose={() => setShown(undefined)} />}
    </Page>
  );
}

function Mark({ x }: { x: Token }) {
  const t = useT('iam');
  return (
    <span className="flex min-w-0 items-center gap-2">
      <State tone={x.state === 'paused' ? 'blocked' : 'success'}>{t(x.state === 'paused' ? 'tokens.paused' : 'tokens.active')}</State>
      {x.unused && <Badge tone="warning">{t('tokens.unused')}</Badge>}
      {x.rights.some((r) => !r.held) && <Badge tone="warning">{t('tokens.less')}</Badge>}
    </span>
  );
}

function TokenDialog({ token: x, onClose }: { token: Token; onClose: () => void }) {
  const t = useT('iam');
  return (
    <Dialog open onClose={onClose} title={x.name}>
      <div className="flex flex-col gap-4">
        {x.state === 'paused' && <Notice tone="warning" title={t('tokens.pausedTitle')}>{t(t.has(`tokens.why.${x.pausedFor}`) ? `tokens.why.${x.pausedFor}` : 'tokens.why.other')}</Notice>}
        {x.unused && <Notice tone="warning">{t('tokens.unusedBody')}</Notice>}
        <section><h3 className="mb-1 font-semibold">{t('tokens.rights')}</h3>
          <ul className="flex flex-col gap-1">{x.rights.map((r, i) => <li key={i} className="[overflow-wrap:anywhere]">{r.allows}, {scopeInside(r.scope)} {!r.held && <Badge tone="warning">{t('tokens.lost')}</Badge>}</li>)}</ul>
        </section>
        <KeyValue items={[
          { label: t('tokens.networks'), value: x.networks.length ? format.list(x.networks) : t('tokens.anywhere') },
          { label: t('tokens.created'), value: <Time at={x.createdAt} /> },
          { label: t('tokens.until'), value: <Time at={x.until} /> },
          { label: t('tokens.used'), value: x.usedAt ? <><Time at={x.usedAt} /> · {x.usedFrom}</> : t('tokens.never') },
          ...(x.usedBy ? [{ label: t('tokens.usedBy'), value: x.usedBy }] : []),
          ...(x.madeBy ? [{ label: t('tokens.madeBy'), value: x.madeBy }] : []),
        ]} />
      </div>
    </Dialog>
  );
}

/** The only moment in which the secret can be read (IAM-12-E3). */
export function SecretDialog({ made, onClose }: { made: TokenMade; onClose: () => void }) {
  const t = useT('iam');
  const leave = async () => {
    if ((await ask({ title: t('secret.ask'), body: t('secret.askBody'), verb: t('secret.close'), keep: t('secret.back') })) === 'yes') onClose();
  };
  return (
    <Dialog open sticky onClose={leave} title={t('secret.title', { name: made.token.name })} description={t('secret.about')} footer={<Button variant="primary" onClick={onClose}>{t('secret.done')}</Button>}>
      <div className="flex flex-col gap-3">
        <CodeBlock label={t('secret.label')} text={made.secret} wrap />
        <p className="text-small text-soft">{t('secret.how')}</p>
      </div>
    </Dialog>
  );
}

/** Rights that another application suggests (API-01). Only what the person can choose here as well counts; they still look, confirm and prove who they are. */
function wished(l: unknown, c: TokenChoices): TokenRight[] {
  return (Array.isArray(l) ? (l as Partial<TokenRight>[]) : []).flatMap(({ permission, scope }) => {
    if (!scope || !c.rights.some((r) => r.permission === permission && r.scopes.includes(scope.kind))) return [];
    const known = scope.kind === 'everything' ? { kind: 'everything' } : c.places.find((p) => p.scope.kind === scope.kind && p.scope.id === scope.id && (p.scope.env ?? '') === (scope.env ?? ''))?.scope;
    return known ? [{ permission: permission!, scope: known }] : [];
  });
}

function MakeDialog({ rights, onClose, onMade }: { rights: unknown; onClose: () => void; onMade: (m: TokenMade) => void }) {
  const t = useT('iam');
  const choices = useWish<TokenChoices>('iam.tokens.choices');
  return <Dialog open sticky size="large" onClose={onClose} title={t('tokens.add')} description={t('make.about')}><DialogView state={choices} skeleton="text">{(c) => <MakeForm c={c} first={wished(rights, c)} onClose={onClose} onMade={onMade} />}</DialogView></Dialog>;
}

function MakeForm({ c, first, onClose, onMade }: { c: TokenChoices; first: TokenRight[]; onClose: () => void; onMade: (m: TokenMade) => void }) {
  const t = useT('iam');
  const [name, setName] = useState('');
  const [rights, setRights] = useState<TokenRight[]>(first);
  const [days, setDays] = useState<number | null>(Math.min(90, c.longestDays));
  const [nets, setNets] = useState('');
  const check = useWish<{ tooWide: number[]; danger: string; risk: string }>('iam.tokens.check', { name: '', rights, days: 0, networks: [] }, { keep: true });
  const make = useAction<Record<string, unknown>, TokenMade>('iam.tokens.create', {
    faults: 'inline', invalidate: reads, onDone: onMade,
    ask: () => ({ title: t('make.ask', { name: name.trim() }), body: check.data?.danger ?? '', verb: t('make.submit'), keep: t('make.keep') }),
  });
  const field = make.fault?.data?.['field'];
  const at = (f: string) => (field === f ? make.fault!.message : undefined);
  const suggested = make.fault?.data?.['suggested'];
  const wide = (make.fault?.data?.['tooWide'] as number[] | undefined) ?? check.data?.tooWide ?? [];
  const networks = nets.split(/[\s,]+/).filter(Boolean);
  const allows = (p: string) => c.rights.find((r) => r.permission === p)?.allows ?? p;
  const change = (l: TokenRight[]) => { make.clear(); setRights(l); };
  return (
    <Form submit={t('make.submit')} busy={make.busy} fault={field ? null : make.fault} onCancel={onClose} disabledReason={rights.length ? undefined : t('make.empty')}
      onSubmit={() => make.run({ name: name.trim(), rights, days: days ?? 0, networks })}>
      <Field label={t('tokens.name')} hint={t('make.nameHint')} required error={at('name')}><TextInput value={name} onChange={setName} autoFocus maxLength={60} /></Field>
      {typeof suggested === 'string' && suggested !== name && <div><Button small onClick={() => { setName(suggested); make.clear(); }}>{t('make.suggested', { name: suggested })}</Button></div>}
      <AddRight c={c} onAdd={(l) => change([...rights, ...l.filter((x) => !rights.some((y) => same(x, y)))])} />
      <section aria-label={t('tokens.rights')}>
        <h3 className="mb-1 font-semibold">{t('tokens.rights')}</h3>
        {rights.length === 0 ? <p className="text-soft">{t('make.none')}</p> : (
          <ul className="flex flex-col gap-1">
            {rights.map((r, i) => (
              <li key={`${r.permission} ${r.scope.kind} ${r.scope.id} ${r.scope.env}`} className="flex items-start justify-between gap-2">
                <span className="min-w-0 [overflow-wrap:anywhere]">{allows(r.permission)}, {scopeInside(r.scope)} {wide.includes(i) && <Badge tone="danger">{t('make.wide')}</Badge>}</span>
                <IconButton icon={Trash2} label={t('make.remove', { right: allows(r.permission) })} onClick={() => change(rights.filter((_, j) => j !== i))} />
              </li>
            ))}
          </ul>
        )}
        {at('rights') && <p role="alert" className="mt-1 text-danger">{at('rights')}</p>}
      </section>
      <Field label={t('make.days')} hint={t('make.daysHint', { most: c.longestDays })} required error={at('days')}><NumberInput value={days} onChange={setDays} min={1} max={c.longestDays} unit={t('make.daysUnit')} /></Field>
      <Field label={t('tokens.networks')} hint={t('make.networksHint')} error={at('networks')}><TextArea value={nets} onChange={setNets} rows={2} mono /></Field>
      {c.here && !networks.includes(c.here) && <div><Button small onClick={() => setNets([...networks, c.here].join('\n'))}>{t('make.here', { network: c.here })}</Button></div>}
      {rights.length > 0 && check.data && <Notice tone={['Destroy', 'Critical'].includes(check.data.risk) ? 'danger' : 'warning'} title={t('make.leak')}>{check.data.danger}</Notice>}
    </Form>
  );
}

function AddRight({ c, onAdd }: { c: TokenChoices; onAdd: (l: TokenRight[]) => void }) {
  const t = useT('iam');
  const held = (p: string) => c.rights.find((r) => r.permission === p);
  const ready = (Object.keys(purposes) as (keyof typeof purposes)[]).filter((p) => purposes[p].every(held));
  const [purpose, setPurpose] = useState<Purpose>(ready[0] ?? 'one');
  const [right, setRight] = useState('');
  const [place, setPlace] = useState('');
  const permissions = purpose === 'one' ? c.rights.filter((r) => r.allows === right).map((r) => r.permission) : purposes[purpose];
  const fits = (kind: string) => permissions.every((p) => held(p)!.scopes.includes(kind));
  // Two things with the same name are told apart by their project, or by their number.
  const places = new Map<string, TokenRight['scope']>();
  if (permissions.length) {
    if (fits('everything')) places.set(scopeLabel({ kind: 'everything' }), { kind: 'everything' });
    for (const p of c.places) {
      if (!fits(p.scope.kind)) continue;
      const base = [scopeLabel(p.scope), p.scope.kind === 'environment' ? p.scope.env : ''].filter(Boolean).join(' · ');
      const full = places.has(base) ? `${base} · ${p.project ?? p.scope.id}` : base;
      places.set(places.has(full) ? `${full} · ${p.scope.id}` : full, p.scope);
    }
  }
  const folder = place.startsWith('/') && permissions.length > 0 && fits('folder');
  const scope = places.get(place) ?? (folder ? { kind: 'folder', id: place, name: place } : undefined);
  return (
    <Disclosure title={t('make.add')} open>
      <div className="flex flex-col gap-3">
        <Field label={t('make.purpose')}><Select value={purpose} onChange={(v) => { setPurpose(v); setPlace(''); }} options={[...ready, 'one' as const].map((p) => ({ value: p, label: t(`make.purposes.${p}`) }))} /></Field>
        {purpose === 'one' && <Field label={t('make.right')} check={() => (right && !permissions.length ? t('make.choose') : null)}><Combobox value={right} onChange={(v) => { setRight(v); setPlace(''); }} options={c.rights.map((r) => ({ value: r.allows, label: r.allows, hint: r.permission }))} /></Field>}
        <Field label={t('make.place')} hint={permissions.length && fits('folder') ? t('make.folderHint') : t('make.placeHint')} check={() => (place && !scope ? t('make.choose') : null)}>
          <Combobox value={place} onChange={setPlace} options={[...places.keys()].map((k) => ({ value: k, label: k }))} />
        </Field>
        <Button className="self-start" disabledReason={scope ? undefined : t('make.choose')} onClick={() => { if (scope) onAdd(permissions.map((permission) => ({ permission, scope }))); setPlace(''); }}>{t('make.addOne')}</Button>
      </div>
    </Disclosure>
  );
}
