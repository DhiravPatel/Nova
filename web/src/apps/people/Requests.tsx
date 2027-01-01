import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Badge, Button, Card, Code, Dialog, Field, Form, Notice, Page, scopeInside, scopeLabel, Segmented, Select, State, TextInput, Time, Toolbar, View } from '@/ui';
import type { Requests, Scope, Wanted } from './types.ts';
import { live, reads, useParams } from './work.tsx';

const tones = { open: 'info', granted: 'success', declined: 'danger', expired: 'off', withdrawn: 'off' } as const satisfies Record<Wanted['state'], string>;
export const span = (t: T, hours: number) => (hours === 0 ? t('request.forever') : hours % 24 === 0 ? t('end.span', { days: hours / 24 }) : t('request.hours', { hours }));

/** What was asked for: one's own requests, and those that one can answer (PRM-07). */
export function RequestsPage() {
  const t = useT('prm');
  const { p, set } = useParams();
  const all = p.view === 'all';
  const state = useWish<Requests>('prm.requests.list', {}, { on: live });
  const [open, setOpen] = useState<{ kind: 'grant' | 'decline'; r: Wanted }>();
  const show = (d: Requests) => d.requests.filter((r) => all || r.state === 'open').toSorted((a, b) => Number(b.state === 'open') - Number(a.state === 'open') || (a.at < b.at ? 1 : -1));
  const people = (d: Requests) => [...new Map(show(d).filter((r) => !r.mine).map((r) => [r.person.id, r.person])).values()];
  const card = (r: Wanted) => <RequestCard key={r.id} r={r} onOpen={(kind) => setOpen({ kind, r })} />;
  return (
    <Page padded toolbar={<Toolbar label={t('tabs.requests')}><Segmented label={t('request.show')} value={all ? 'all' : 'open'} onChange={(v) => set({ view: v === 'all' ? v : undefined })} options={[{ value: 'open', label: t('request.open') }, { value: 'all', label: t('request.all') }]} /></Toolbar>}>
      <View state={state} skeleton="cards" isEmpty={(d) => !show(d).length} empty={state.data?.requests.length
        ? { title: t('request.noMatch'), action: { label: t('request.showAll'), run: () => set({ view: 'all' }) } }
        : { title: t('request.empty'), body: t('request.emptyBody') }}>
        {(d) => {
          const mine = show(d).filter((r) => r.mine);
          return (
            <div className="mx-auto flex max-w-3xl flex-col gap-6">
              {d.approvers === 0 && mine.some((r) => r.state === 'open') && <Notice tone="warning" title={t('request.nobody')}>{t('request.nobodyBody')}</Notice>}
              {/* Several small refusals of one person are one conversation. */}
              {people(d).map((x) => <section key={x.id} aria-label={x.name}><h2 className="mb-2 text-title font-semibold [overflow-wrap:anywhere]">{t('request.of', { name: x.name })}</h2><div className="grid gap-3">{show(d).filter((r) => !r.mine && r.person.id === x.id).map(card)}</div></section>)}
              {mine.length > 0 && <section aria-label={t('request.mine')}><h2 className="mb-2 text-title font-semibold">{t('request.mine')}</h2><div className="grid gap-3">{mine.map(card)}</div></section>}
            </div>
          );
        }}
      </View>
      {open?.kind === 'grant' && <GrantDialog r={open.r} onClose={() => setOpen(undefined)} />}
      {open?.kind === 'decline' && <DeclineDialog r={open.r} onClose={() => setOpen(undefined)} />}
    </Page>
  );
}

function RequestCard({ r, onOpen }: { r: Wanted; onOpen: (k: 'grant' | 'decline') => void }) {
  const t = useT('prm');
  const remind = useAction<{ id: string }>('prm.request.remind', { invalidate: 'prm.requests.list', done: () => t('request.reminded') });
  const withdraw = useAction<{ id: string }>('prm.request.withdraw', { invalidate: 'prm.requests.list', done: () => t('request.withdrawn') });
  return (
    <Card title={r.allows}>
      <p className="[overflow-wrap:anywhere]">{r.object.kind ? scopeLabel(r.object) : t('scope.kinds.everything')} <Code>{r.permission}</Code></p>
      <p className="[overflow-wrap:anywhere]">{t('access.reason', { reason: r.reason })}</p>
      <div className="flex flex-wrap items-center gap-2 text-small text-soft">
        <State tone={tones[r.state]}>{t(`request.state.${r.state}`)}</State>
        <Badge>{span(t, r.hours)}</Badge>
        <Time at={r.at} />
        {r.answeredBy && <span>{t('request.answered', { by: r.answeredBy, time: format.dateTime(r.answeredAt ?? r.at) })}</span>}
        {r.state === 'granted' && r.until && <span>{t('access.until', { time: format.dateTime(r.until) })}</span>}
      </div>
      {r.note && <p className="[overflow-wrap:anywhere]">{t('request.noteOf', { note: r.note })}</p>}
      {r.state === 'open' && r.mayAnswer && !r.mine && (
        <div className="flex flex-wrap gap-2"><Button variant="primary" onClick={() => onOpen('grant')}>{t('request.grant')}</Button><Button onClick={() => onOpen('decline')}>{t('request.decline')}</Button></div>
      )}
      {r.state === 'open' && r.mine && (
        <div className="flex flex-wrap gap-2"><Button busy={remind.busy} onClick={() => void remind.run({ id: r.id })}>{t('request.remind')}</Button><Button variant="quiet" busy={withdraw.busy} onClick={() => void withdraw.run({ id: r.id })}>{t('request.withdraw')}</Button></div>
      )}
      {r.mine && r.state === 'granted' && r.back?.startsWith('#/') && <Button small className="self-start" onClick={() => { location.hash = r.back!; }}>{t('request.back')}</Button>}
    </Card>
  );
}

const HOURS = [1, 4, 24, 72, 168, 720];
/** Never longer than asked for, the shortest first. */
export const spans = (asked: number) => [...HOURS.filter((h) => asked === 0 || h < asked), asked];

/** Where the right can apply: what a yes gives by itself, and the project around it. */
export function places(r: Pick<Wanted, 'object' | 'covers'>): { value: string; scope: Scope; more?: boolean }[] {
  const o = r.object;
  const covers = r.covers ?? { kind: 'everything' };
  const out: ReturnType<typeof places> = [{ value: 'asked', scope: covers }];
  if (o.project && covers.kind !== 'project' && covers.kind !== 'everything') out.push({ value: 'project', scope: { kind: 'project', id: o.project, name: o.projectName }, more: true });
  return out;
}

function GrantDialog({ r, onClose }: { r: Wanted; onClose: () => void }) {
  const t = useT('prm');
  const where = places(r);
  const [hours, setHours] = useState(String(r.hours || 24));
  const [at, setAt] = useState(where[0]!.value);
  const [note, setNote] = useState('');
  // Without a scope the server gives what `covers` says.
  const scope = at === 'asked' ? undefined : where.find((x) => x.value === at)?.scope;
  // Rights of administrators, rights without an end and more than was asked for need a confirmation and a fresh identity check.
  const strong = r.strong || hours === '0' || at !== 'asked';
  const opts = { faults: 'inline' as const, invalidate: reads, onDone: onClose, done: () => t('request.granted', { name: r.person.name }) };
  const answer = useAction<Record<string, unknown>>('prm.request.answer', opts);
  const grant = useAction<Record<string, unknown>>('prm.request.grant', { ...opts, ask: () => ({ title: t('request.ask', { name: r.person.name }), body: `${r.allows} ${span(t, Number(hours))}.`, verb: t('request.grant'), keep: t('request.keep') }) });
  const act = strong ? grant : answer;
  const rest = { hours: Number(hours), scope, note: note.trim() || undefined };
  return (
    <Dialog open onClose={onClose} title={t('request.grantTitle', { name: r.person.name })} description={r.allows}>
      <Form submit={t('request.grant')} busy={act.busy} fault={act.fault} onCancel={onClose} onSubmit={() => (strong ? grant.run({ id: r.id, name: r.person.name, ...rest }) : answer.run({ id: r.id, decision: 'grant', ...rest }))}>
        <p className="[overflow-wrap:anywhere]">{t('access.reason', { reason: r.reason })}</p>
        <Field label={t('request.howLong')} hint={t('request.asked', { time: span(t, r.hours) })} required><Select value={hours} onChange={setHours} options={spans(r.hours).map((h) => ({ value: String(h), label: span(t, h) }))} /></Field>
        {where.length === 1 && <p className="[overflow-wrap:anywhere]">{t('request.covers', { scope: scopeInside(where[0]!.scope) })}</p>}
        {where.length > 1 && <Field label={t('request.where')} required><Select value={at} onChange={setAt} options={where.map((x) => ({ value: x.value, label: scopeLabel(x.scope), hint: x.more ? t('request.more') : undefined }))} /></Field>}
        {strong && <Notice tone="warning">{t('request.strong')}</Notice>}
        {r.wider.length > 0 && <p className="text-small text-soft">{t('request.wider', { roles: format.list(r.wider) })}</p>}
        <Field label={t('request.note')}><TextInput value={note} onChange={setNote} maxLength={500} /></Field>
      </Form>
    </Dialog>
  );
}

function DeclineDialog({ r, onClose }: { r: Wanted; onClose: () => void }) {
  const t = useT('prm');
  const [note, setNote] = useState('');
  const answer = useAction<Record<string, unknown>>('prm.request.answer', { faults: 'inline', invalidate: reads, onDone: onClose, done: () => t('request.declined', { name: r.person.name }) });
  return (
    <Dialog open onClose={onClose} title={t('request.declineTitle', { name: r.person.name })} description={r.allows}>
      <Form submit={t('request.decline')} busy={answer.busy} fault={answer.fault} onCancel={onClose} onSubmit={() => answer.run({ id: r.id, decision: 'decline', note: note.trim() || undefined })}>
        <Field label={t('request.note')} hint={t('request.noteHint')}><TextInput value={note} onChange={setNote} maxLength={500} autoFocus /></Field>
      </Form>
    </Dialog>
  );
}
