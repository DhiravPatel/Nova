import { useState } from 'react';
import { useT } from '@/i18n';
import { listApps, openApp, refreshMe, signedOutToo, useAction, useWish } from '@/sdk';
import { Button, Choice, Field, Form, KeyValue, Notice, Page, Section, State, Table, TextInput, Time, View, type Column } from '@/ui';
import type { EmergencyState, Paused } from './types.ts';

const reads = ['iam.emergency.get', 'iam.tokens.list', 'iam.sessions.list'];
interface Start { reason: string; keep: 'session' | 'nothing'; tokens: 'pause' | 'revoke' }
interface Started { numbers: { sessions: number; tokens: number; others: number }; signedOut: boolean; left: string[] }

/** Signs everybody out at once and releases step by step what was paused (IAM-17). */
export default function Emergency() {
  const t = useT('iam');
  const state = useWish<EmergencyState>('iam.emergency.get', {}, { on: ['access.emergency-started', 'token.*', 'session.*'] });
  return <Page><View state={state} skeleton="text">{(s) => <div className="flex flex-col gap-6 p-4">{s.now ? <Running s={s} /> : <p className="max-w-prose text-soft">{t('emergency.about')}</p>}{s.paused.length > 0 && <List s={s} />}<StartForm s={s} /><Limits /></div>}</View></Page>;
}

function Running({ s }: { s: EmergencyState }) {
  const t = useT('iam');
  const now = s.now!;
  const end = useAction('iam.emergency.end', { invalidate: reads, done: () => t('emergency.over'), onDone: () => void refreshMe() });
  const all = useAction<Record<string, never>, { ended: number }>('iam.emergency.release-all', { invalidate: reads, done: (o) => t('emergency.releasedAll', { count: o.ended }) });
  const undo = s.paused.length > 0 && new Date(now.undoUntil).getTime() > Date.now();
  return (
    <section className="flex flex-col gap-3">
      <Notice tone="danger" title={t('emergency.running', { name: now.by })}>{t('emergency.runningBody')}</Notice>
      <KeyValue items={[
        { label: t('emergency.reason'), value: now.reason },
        { label: t('emergency.since'), value: <Time at={now.at} /> },
        { label: t('emergency.effect'), value: t('emergency.numbers', { ...now.numbers }) },
      ]} />
      <div className="flex flex-wrap gap-2">
        {undo && <Button busy={all.busy} onClick={() => void all.run({})}>{t('emergency.releaseAll')}</Button>}
        <Button busy={end.busy} disabledReason={s.mayEnd ? undefined : t('emergency.ownerEnds')} onClick={() => void end.run({})}>{t('emergency.end')}</Button>
      </div>
      {undo && <p className="text-small text-soft">{t('emergency.releaseAllHint')}</p>}
    </section>
  );
}

function List({ s }: { s: EmergencyState }) {
  const t = useT('iam');
  const release = useAction<{ kind: string; id: string; name: string }>('iam.emergency.release', { invalidate: reads, done: (_, i) => t('tokens.released', { name: i.name }) });
  const columns: Column<Paused>[] = [
    { id: 'name', header: t('tokens.name'), value: (p) => p.name },
    { id: 'kind', header: t('emergency.kind'), width: 140, value: (p) => (t.has(`emergency.kinds.${p.kind}`) ? t(`emergency.kinds.${p.kind}`) : p.kind) },
    { id: 'of', header: t('emergency.of'), width: 140, hideBelow: 560, value: (p) => p.of ?? '' },
    { id: 'tried', header: t('emergency.tried'), width: 170, hideBelow: 420, value: (p) => p.triedAt ?? '', cell: (p) => (p.triedAt ? <State tone="warning"><Time at={p.triedAt} /></State> : p.usedAt ? <span className="text-soft">{t('emergency.before')} <Time at={p.usedAt} /></span> : '') },
  ];
  return (
    <Section title={t('emergency.paused')}>
      {s.stopped && <div className="mb-3"><Notice tone="warning" title={s.stopped.message}>{t('emergency.stopped')}</Notice></div>}
      <p className="mb-2 text-soft">{t('emergency.pausedAbout')}</p>
      <Table label={t('emergency.paused')} rows={s.paused} rowKey={(p) => `${p.kind} ${p.id}`} columns={columns}
        menu={([p]) => (p ? [{ label: t('tokens.release'), run: () => release.run({ kind: p.kind, id: p.id, name: p.name }) }] : [])} />
    </Section>
  );
}

function StartForm({ s }: { s: EmergencyState }) {
  const t = useT('iam');
  const [x, setX] = useState<Start>({ reason: '', keep: 'session', tokens: 'pause' });
  const start = useAction<Start, Started>('iam.emergency.start', {
    faults: 'inline', invalidate: reads,
    ask: () => ({ title: t('emergency.ask'), body: t('emergency.askBody', { ...s.would }), verb: t('emergency.start'), keep: t('emergency.keepAll') }),
    done: (o) => (o.signedOut ? null : t('emergency.started', { sessions: o.numbers.sessions, tokens: o.numbers.tokens })),
    onDone: (o) => (o.signedOut ? signedOutToo() : void refreshMe()),
  });
  const field = start.fault?.data?.['field'];
  return (
    <Section title={t(s.now ? 'emergency.again' : 'emergency.title')}>
      <Form submit={t('emergency.start')} danger busy={start.busy} fault={field ? null : start.fault} onSubmit={() => start.run({ ...x, reason: x.reason.trim() })}>
        <Field label={t('emergency.reason')} hint={t('emergency.reasonHint')} required error={field === 'reason' ? start.fault!.message : undefined}><TextInput value={x.reason} onChange={(reason) => { start.clear(); setX({ ...x, reason }); }} maxLength={200} /></Field>
        <Choice label={t('emergency.keep')} value={x.keep} onChange={(keep) => setX({ ...x, keep })} options={(['session', 'nothing'] as const).map((v) => ({ value: v, label: t(`emergency.keeps.${v}`), hint: t(`emergency.keeps.${v}Hint`) }))} />
        <Choice label={t('emergency.tokens')} value={x.tokens} onChange={(tokens) => setX({ ...x, tokens })} options={(['pause', 'revoke'] as const).map((v) => ({ value: v, label: t(`emergency.token.${v}`), hint: t(`emergency.token.${v}Hint`) }))} />
      </Form>
    </Section>
  );
}

/** What NOVA cannot do belongs on the same page. */
function Limits() {
  const t = useT('iam');
  const there = new Set(listApps().map((a) => a.id));
  return (
    <Notice tone="warning" title={t('emergency.cannot')}>
      <p>{t('emergency.cannotBody')}</p>
      <ul className="mt-2 flex list-disc flex-col gap-1 pl-5">
        <li>{t('emergency.programs')} {there.has('monitor') && <Button small variant="quiet" onClick={() => openApp('monitor', { tab: 'programs' })}>{t('emergency.programsOpen')}</Button>}</li>
        <li>{t('emergency.keys')} {there.has('security') && <Button small variant="quiet" onClick={() => openApp('security', { tab: 'keys' })}>{t('emergency.keysOpen')}</Button>}</li>
        <li>{t('emergency.cloud')}</li>
      </ul>
    </Notice>
  );
}
