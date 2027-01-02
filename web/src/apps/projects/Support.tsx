import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openObject, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Dialog, Disclosure, Field, FileButton, Form, JobProgress, LinkButton, Notice, NumberInput, Section, TextInput, Time, View } from '@/ui';
import type { Affected, Check, Support, Trial, UsedLine } from './types.ts';

const tones = { fine: 'success', unknown: 'neutral', soon: 'warning', month: 'warning', over: 'danger' } as const;
const inDays = (n: number) => new Date(Date.now() + n * 86_400_000).toISOString().slice(0, 10);

/** Until when the used versions get corrections (RUN-05). */
export function SupportSection() {
  const t = useT('prj');
  const state = useWish<Support>('runtimes.support', {}, { on: ['project.*', 'runtime.*'], keep: true });
  const update = useAction<Record<string, never>>('runtimes.calendar.update', { invalidate: 'runtimes.support', done: () => t('support.updated') });
  const bring = useAction<{ text: string }>('runtimes.calendar.import', { invalidate: 'runtimes.support', done: () => t('support.updated') });
  const admin = can('server.settings');
  return (
    <Section title={t('support.title')} description={t('support.body')} actions={admin && <>
      <Button busy={update.busy} onClick={() => update.run({})}>{t('support.update')}</Button>
      <FileButton accept=".json,application/json" onFiles={([f]) => { if (f) void f.text().then((text) => bring.run({ text })); }}>{t('support.import')}</FileButton>
    </>}>
      <View state={state} skeleton="text">
        {(s) => (
          <div className="flex flex-col gap-3">
            {s.warning && <Notice tone="warning" title={s.warning.message}>{t(admin ? 'support.old' : 'support.oldAsk')}</Notice>}
            <p className="text-small text-soft">{t(`support.origin.${s.origin}`)} <Time at={s.checked} as="date" />. {t('support.internet')}</p>
            {s.lines.length ? s.lines.map((l) => <Line key={`${l.lang} ${l.line}`} l={l} admin={admin} />) : <p className="text-soft">{t('support.none')}</p>}
          </div>
        )}
      </View>
    </Section>
  );
}

/** The same for one project, shown only when there is something to do. */
export function ProjectSupport({ project }: { project: string }) {
  const s = useWish<Support>('projects.support', { project }, { on: 'project.*', keep: true });
  const lines = (s.data?.lines ?? []).filter((l) => l.stage !== 'fine' && l.stage !== 'unknown');
  return <>{lines.map((l) => <div key={`${l.lang} ${l.line}`} className="mt-3"><Line l={l} admin={false} /></div>)}</>;
}

function Line({ l, admin }: { l: UsedLine; admin: boolean }) {
  const t = useT('prj');
  const [dialog, setDialog] = useState<'date' | Affected>();
  const again = useAction<Record<string, string>>('projects.support.later', { invalidate: ['runtimes.support', 'projects.support'], done: () => t('support.warnsAgain') });
  const name = `${l.language} ${l.line}`;
  return (
    <div className="flex flex-col gap-2 rounded-md border border-line p-3">
      <div className="flex flex-wrap items-center gap-2">
        <strong>{name}</strong>
        <Badge tone={tones[l.stage]}>{t(`support.stage.${l.stage}`)}</Badge>
        <span className="min-w-0 flex-1 text-small text-soft">{l.end && <>{t(l.left < 0 ? 'support.since' : 'support.until')} <Time at={l.end} as="date" /></>}</span>
        {admin && l.official && <Button small onClick={() => setDialog('date')}>{t('support.date')}</Button>}
      </div>
      {l.changed && <p className="text-small">{t('support.changed', { reason: display(l.changed.reason), name: display(l.changed.by) })} <Time at={l.official} as="date" /></p>}
      {l.projects.length > 0 && (
        <ul className="flex flex-col gap-2" aria-label={t('support.projects')}>
          {l.projects.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center gap-2">
              <LinkButton onClick={() => openObject({ kind: 'project', id: p.id, name: p.name })}>{display(p.name)}</LinkButton>
              <span className="text-small text-soft">{p.version}{p.later && <> · {t('support.later', { reason: display(p.later.reason) })} <Time at={p.later.until} as="date" /></>}</span>
              <span className="flex-1" />
              {p.mine && l.next?.version && can('projects.run') && <TrialButton project={p} lang={l.lang} version={l.next.version} />}
              {can('projects.edit') && (p.later ? <Button small variant="quiet" onClick={() => again.run({ project: p.id, lang: l.lang, line: l.line, until: '', reason: '' })}>{t('support.warnAgain')}</Button> : <Button small variant="quiet" onClick={() => setDialog(p)}>{t('support.warning')}</Button>)}
            </li>
          ))}
        </ul>
      )}
      {l.services.length > 0 && <p>{t('support.services', { names: format.list(l.services.map((s) => display(s.name))) })}</p>}
      {l.next && (
        <Disclosure title={t('support.next', { name: `${l.language} ${l.next.line}` })}>
          <div className="flex flex-col gap-2">
            <p>{t('support.nextEnd')} <Time at={l.next.end} as="date" /></p>
            {l.next.changes.map((c) => (
              <div key={c.line}><strong>{l.language} {c.line}</strong><ul className="ms-5 list-disc">{c.changes.map((x) => <li key={x}>{x}</li>)}</ul>{c.link && <a className="text-accent underline" href={c.link} target="_blank" rel="noreferrer">{t('support.official')}</a>}</div>
            ))}
          </div>
        </Disclosure>
      )}
      {l.stage === 'over' && <p className="text-small text-soft">{t('support.container')}</p>}
      {dialog === 'date' && <DateDialog l={l} name={name} onClose={() => setDialog(undefined)} />}
      {dialog && dialog !== 'date' && <WarnDialog l={l} p={dialog} name={name} onClose={() => setDialog(undefined)} />}
    </div>
  );
}

function DateDialog({ l, name, onClose }: { l: UsedLine; name: string; onClose: () => void }) {
  const t = useT('prj');
  const [day, setDay] = useState(l.end);
  const [reason, setReason] = useState(l.changed?.reason ?? '');
  const set = useAction<Record<string, string>>('runtimes.calendar.date', { faults: 'inline', invalidate: 'runtimes.support', onDone: onClose, done: () => t('support.dateSet') });
  return (
    <Dialog open onClose={onClose} title={t('support.dateTitle', { name })} description={t('support.dateBody')}>
      <Form submit={t('support.save')} busy={set.busy} fault={set.fault} onCancel={onClose} onSubmit={() => set.run({ lang: l.lang, line: l.line, day, reason })}>
        <Field label={t('support.day')} required><TextInput type="date" value={day} onChange={setDay} /></Field>
        <Field label={t('support.reason')} required hint={t('support.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={500} /></Field>
        {l.changed && <div><Button small onClick={() => set.run({ lang: l.lang, line: l.line, day: '', reason: '' })}>{t('support.dateBack')}</Button></div>}
      </Form>
    </Dialog>
  );
}

function WarnDialog({ l, p, name, onClose }: { l: UsedLine; p: Affected; name: string; onClose: () => void }) {
  const t = useT('prj');
  const [until, setUntil] = useState(() => inDays(30));
  const [reason, setReason] = useState('');
  const [days, setDays] = useState<number | null>(p.days);
  const both = { faults: 'inline' as const, invalidate: ['runtimes.support', 'projects.support'], onDone: onClose };
  const later = useAction<Record<string, string>>('projects.support.later', { ...both, done: () => t('support.postponed') });
  const lead = useAction<{ project: string; days: number }>('projects.support.warn', { ...both, done: () => t('support.leadSet') });
  return (
    <Dialog open onClose={onClose} title={t('support.warnTitle', { name: display(p.name) })}>
      <div className="flex flex-col gap-6">
        <Form submit={t('support.postpone')} busy={later.busy} fault={later.fault} onSubmit={() => later.run({ project: p.id, lang: l.lang, line: l.line, until, reason })}>
          <p className="text-soft">{t('support.postponeBody', { name })}</p>
          <Field label={t('support.untilDay')} required><TextInput type="date" value={until} onChange={setUntil} /></Field>
          <Field label={t('support.reason')} required><TextInput value={reason} onChange={setReason} maxLength={500} /></Field>
        </Form>
        <Form submit={t('support.saveLead')} busy={lead.busy} fault={lead.fault} onSubmit={() => lead.run({ project: p.id, days: days ?? 0 })}>
          <Field label={t('support.lead')} hint={t('support.leadHint')}><NumberInput value={days} onChange={setDays} min={30} max={365} unit={t('support.days')} /></Field>
        </Form>
      </div>
    </Dialog>
  );
}

function TrialButton({ project, lang, version }: { project: Affected; lang: string; version: string }) {
  const t = useT('prj');
  const [out, setOut] = useState<Trial>();
  const go = useRun<{ project: string; lang: string; version: string }, Trial>('projects.runtimes.trial', setOut);
  return (
    <>
      <Button small busy={go.busy} onClick={() => go.go({ project: project.id, lang, version })}>{t('support.try', { version })}</Button>
      {go.job && <div className="w-full"><JobProgress job={go.job} /></div>}
      {go.fault && <div className="w-full"><Notice tone="danger" title={go.fault.message} onClose={go.clear}>{go.fault.next}</Notice></div>}
      {out && <div className="w-full"><TrialResult o={out} onClose={() => setOut(undefined)} /></div>}
    </>
  );
}

function TrialResult({ o, onClose }: { o: Trial; onClose: () => void }) {
  const t = useT('prj');
  const text = o.detail ? 'install' : o.check.none ? 'none' : o.check.ok ? 'good' : o.before && !o.before.ok ? 'both' : 'bad';
  return (
    <Notice tone={text === 'good' ? 'success' : 'warning'} title={t(`support.trial.${text}`, { version: o.version })} onClose={onClose}>
      <p>{t(`support.trialBody.${text}`)}</p>
      {o.detail ? <Output text={o.detail} /> : !o.check.none && <Output c={o.check} />}
    </Notice>
  );
}

function Output({ c, text }: { c?: Check; text?: string }) {
  return <pre tabIndex={0} className="mt-2 max-h-60 overflow-auto font-mono text-small whitespace-pre-wrap">{display(c ? `$ ${c.command}\n${c.output}` : text!)}</pre>;
}
