import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openObject, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Dialog, Disclosure, Field, Form, JobProgress, Notice, Section, Select, TextInput, Time, View } from '@/ui';
import type { Kept, Project, Report, Severity, Weakness } from './types.ts';

const tone = { now: 'danger', soon: 'warning', later: 'neutral' } as const;
const levels: Severity[] = ['low', 'moderate', 'high', 'critical'];
const inDays = (n: number) => new Date(Date.now() + n * 86_400_000).toISOString().slice(0, 10);

/** Known weaknesses of the packages, the urgent ones first (RUN-08). */
export function Weaknesses({ p }: { p: Project }) {
  const t = useT('prj');
  const state = useWish<Report>('projects.weaknesses', { project: p.id }, { on: 'project.*', keep: true });
  const check = useRun<{ project: string }>('projects.weaknesses.check', state.retry);
  const level = useAction<{ project: string; level: string; dev: string }>('projects.weaknesses.level', { invalidate: 'projects.weaknesses', done: () => t('weak.levelSet') });
  const back = useAction<{ project: string; weakness: string; package: string }>('projects.weaknesses.return', { invalidate: 'projects.weaknesses', done: () => t('weak.returned') });
  const [keep, setKeep] = useState<Weakness>();
  const may = can('projects.edit');
  const entries = (l: Weakness[]) => <ul className="flex flex-col gap-3">{l.map((w) => <Entry key={`${w.id} ${w.name} ${w.version} ${w.file}`} p={p} w={w} onKeep={() => setKeep(w)} onBack={() => back.run({ project: p.id, weakness: w.id, package: w.name })} />)}</ul>;
  return (
    <Section title={t('weak.title')} description={t('weak.sent')} actions={<Button busy={check.busy} onClick={() => check.go({ project: p.id })}>{t('weak.check')}</Button>}>
      {check.job && <div className="mb-3"><JobProgress job={check.job} /></div>}
      {check.fault && <div className="mb-3"><Notice tone="danger" title={check.fault.message} onClose={check.clear}>{check.fault.next}</Notice></div>}
      <View state={state} skeleton="text">
        {(r) => !r.checked ? <p className="text-soft">{t('weak.never')}</p> : (
          <div className="flex flex-col gap-3">
            {r.warning && <Notice tone="warning" title={r.warning.message}>{r.warning.next}</Notice>}
            {r.problem && !r.warning && <Notice tone="warning" title={t('weak.offline')}>{r.problem}</Notice>}
            <p className="text-small text-soft">{t('weak.source', { total: r.total })} {r.at && <Time at={r.at} />}{r.private > 0 && ` ${t('weak.private', { count: r.private })}`}{r.unknown > 0 && ` ${t('weak.unknown', { count: r.unknown })}`}</p>
            {r.locks.filter((l) => l.problem || l.loose).map((l) => <Notice key={l.file} tone="warning" title={t(l.problem ? 'weak.unread' : 'weak.loose', { file: display(l.file), count: l.loose ?? 0 })}>{l.problem}</Notice>)}
            <p>{r.reachable.length ? t('weak.reachable', { name: r.reachable[0]! }) : t('weak.hidden')}</p>
            {r.list.length ? entries(r.list) : <p>{t('weak.none')}</p>}
            {r.devList.length > 0 && <Disclosure title={t('weak.dev', { count: r.devList.length })}>{entries(r.devList)}</Disclosure>}
            {r.below > 0 && <p className="text-small text-soft">{t('weak.below', { count: r.below })}</p>}
            {r.aside.length > 0 && <Disclosure title={t('weak.aside', { count: r.aside.length })}><ul className="flex flex-col gap-2">{r.aside.map((k) => <Aside key={`${k.weakness} ${k.package}`} k={k} {...(may && { onBack: () => back.run({ project: p.id, weakness: k.weakness, package: k.package }) })} />)}</ul></Disclosure>}
            {may && (
              <div className="grid max-w-xl gap-3 @min-[560px]:grid-cols-2">
                <Select label={t('weak.level')} value={r.level} onChange={(v) => level.run({ project: p.id, level: v, dev: r.dev })} options={levels.map((v) => ({ value: v, label: t('weak.from', { level: t(`severity.${v}`) }) }))} />
                <Select label={t('weak.devShow')} value={r.dev} onChange={(v) => level.run({ project: p.id, level: r.level, dev: v })} options={(['apart', 'yes', 'no'] as const).map((v) => ({ value: v, label: t(`weak.devs.${v}`) }))} />
              </div>
            )}
          </div>
        )}
      </View>
      {keep && <Keep p={p} w={keep} onClose={() => setKeep(undefined)} />}
    </Section>
  );
}

function Entry({ p, w, onKeep, onBack }: { p: Project; w: Weakness; onKeep: () => void; onBack: () => void }) {
  const t = useT('prj');
  const branch = useRun<Record<string, unknown>, { branch: string }>('projects.weaknesses.branch', (o) => setMade(o.branch));
  const [made, setMade] = useState<string>();
  const may = can('projects.edit');
  const through = w.through ?? [];
  return (
    <li className="flex flex-col gap-2 rounded-md border border-line p-3">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={tone[w.urgency]}>{t(`weak.urgency.${w.urgency}`)}</Badge>
        <strong className="[overflow-wrap:anywhere]">{display(w.name)} {display(w.version)}</strong>
        <Badge>{t(`severity.${w.severity}`)}</Badge>
        {w.attacked && <Badge tone="danger">{t('weak.attacked')}</Badge>}
        {w.watched && <Badge>{t('weak.watched')}</Badge>}
      </div>
      <p className="[overflow-wrap:anywhere]">{display(w.title)}</p>
      {w.malicious && <Notice tone="danger" title={t('weak.malicious')}>{t('weak.maliciousBody')}</Notice>}
      {!w.direct && through.length > 0 && <p>{t('weak.through', { names: format.list(through.map(display)) })}</p>}
      {w.to ? <p>{t(w.direct ? 'weak.to' : 'weak.toParent', { version: w.to, name: display(w.name) })}</p> : (
        <div><p>{t('weak.noFix')}</p><ul className="ms-5 list-disc text-soft">{(['function', 'reach', 'other'] as const).map((k) => <li key={k}>{t(`weak.reduce.${k}`)}</li>)}</ul></div>
      )}
      <p className="text-small text-soft"><a className="text-accent underline" href={w.link} target="_blank" rel="noreferrer">{[w.id, ...(w.names ?? [])].slice(0, 2).join(', ')}</a> · {display(w.file)}</p>
      {branch.fault && <Notice tone="danger" title={branch.fault.message} onClose={branch.clear}>{branch.fault.next}</Notice>}
      {branch.job && <JobProgress job={branch.job} />}
      {made && <Notice tone="success" title={t('weak.made', { branch: display(made) })} action={{ label: t('weak.look'), run: () => openObject({ kind: 'project', id: p.id, name: p.name }) }}>{t('weak.madeBody')}</Notice>}
      {may && (
        <div className="flex flex-wrap gap-2">
          {w.branch && p.trusted && can('git.use') && !made && <Button small variant="primary" busy={branch.busy} onClick={() => branch.go({ project: p.id, weakness: w.id, package: w.name, version: w.version, file: w.file })}>{t('weak.branch')}</Button>}
          {w.watched ? <Button small onClick={onBack}>{t('weak.unwatch')}</Button> : <Button small onClick={onKeep}>{t('weak.keep')}</Button>}
        </div>
      )}
    </li>
  );
}

function Aside({ k, onBack }: { k: Kept; onBack?: () => void }) {
  const t = useT('prj');
  return (
    <li className="flex flex-wrap items-center gap-3">
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]"><strong>{display(k.package)}</strong> {k.weakness}. {t('weak.why', { reason: display(k.reason), name: display(k.by) })} {k.until && <>{t('weak.until')} <Time at={k.until} as="date" /></>}</span>
      {onBack && <Button small onClick={onBack}>{t('weak.return')}</Button>}
    </li>
  );
}

function Keep({ p, w, onClose }: { p: Project; w: Weakness; onClose: () => void }) {
  const t = useT('prj');
  const [kind, setKind] = useState<'aside' | 'watch'>(w.to ? 'aside' : 'watch');
  const [reason, setReason] = useState('');
  const [until, setUntil] = useState(() => inDays(90));
  const keep = useAction<Record<string, string>>('projects.weaknesses.keep', { faults: 'inline', invalidate: 'projects.weaknesses', onDone: onClose, done: () => t(kind === 'aside' ? 'weak.asideDone' : 'weak.watchDone') });
  return (
    <Dialog open onClose={onClose} title={t('weak.keepTitle', { name: display(w.name) })}>
      <Form submit={t('weak.save')} busy={keep.busy} fault={keep.fault} onCancel={onClose} onSubmit={() => keep.run({ project: p.id, weakness: w.id, package: w.name, kind, reason, until: kind === 'aside' ? until : '' })}>
        <Field label={t('weak.what')}><Select value={kind} onChange={setKind} options={[{ value: 'aside', label: t('weak.asideGo'), hint: t('weak.asideHint') }, { value: 'watch', label: t('weak.watchGo'), hint: t('weak.watchHint') }]} /></Field>
        <Field label={t('weak.reason')} required={kind === 'aside'} hint={t('weak.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={500} /></Field>
        {kind === 'aside' && <Field label={t('weak.untilDay')} required hint={t('weak.untilHint')}><TextInput type="date" value={until} onChange={setUntil} /></Field>}
      </Form>
    </Dialog>
  );
}
