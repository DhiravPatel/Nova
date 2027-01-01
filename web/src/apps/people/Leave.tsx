import { useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { format, listApps, openApp, useAction, useWish } from '@/sdk';
import { Breadcrumbs, Button, Choice, Code, Field, Form, Notice, Page, Section, Select, TextInput, Toolbar, View } from '@/ui';
import type { Leaving, Person, Removed, Suspended } from './types.ts';
import { reads, reasons, useParams } from './work.tsx';

type How = 'suspend' | 'remove';

/** What depends on a person, before they are suspended or removed, and what happened afterwards (PRM-09). */
export function LeavePage({ person, how }: { person: Person; how: How }) {
  const t = useT('prm');
  const { set, go } = useParams();
  const [done, setDone] = useState<{ how: How; r: Suspended | Removed }>();
  const look = useWish<Leaving>('prm.leave.look', { person: person.id }, { enabled: !done });
  const title = t(done ? `leave.done.${done.how}` : 'leave.pageTitle', { name: person.name });
  return (
    <Page padded toolbar={<Toolbar label={t('person.place')}><Breadcrumbs label={t('person.place')} parts={[{ label: t('tabs.people'), go: () => go({}) }, { label: person.name, go: () => set({ leave: undefined }) }, { label: t('leave.short') }]} /></Toolbar>}>
      <div className="mx-auto max-w-3xl">
        {done ? <Section title={title}><Result {...done} onClose={() => (done.how === 'remove' ? go({}) : set({ leave: undefined }))} /></Section>
          : <Section title={title} description={t('leave.pageBody')}><View state={look} skeleton="text">{(l) => <LeaveForm person={person} l={l} first={how} onDone={(h, r) => setDone({ how: h, r })} onCancel={() => set({ leave: undefined })} />}</View></Section>}
      </div>
    </Page>
  );
}

function Dependents({ l }: { l: Leaving }) {
  const t = useT('prm');
  const rows: [string, { key: string; text: ReactNode }[]][] = [
    ['projects', l.projects.map((x) => ({ key: x.id, text: t('leave.project', { name: x.name, account: x.account }) }))],
    ['apps', l.apps.map((x) => ({ key: x.id, text: x.name }))],
    ['plans', l.plans.map((x) => ({ key: x.id, text: x.name }))],
    ['schedules', l.schedules.map((x) => ({ key: x.id, text: x.name }))],
    ['secrets', l.secrets.map((x) => ({ key: x.id, text: t('leave.secret', { name: x.name, project: x.project }) }))],
    ['programs', l.programs.map((x) => ({ key: `${x.id} ${x.start}`, text: x.project ? t('leave.program', { name: x.name, project: x.project }) : x.name }))],
  ];
  const some = rows.filter(([, list]) => list.length);
  return (
    <div className="flex flex-col gap-3">
      <p>{t('leave.ends', { sessions: l.sessions, access: l.access })}</p>
      {l.account && <p>{l.others.length ? t.rich('leave.shared', { account: l.account, names: format.list(l.others.map((x) => x.name)) }, { c: (x) => <Code>{x}</Code> }) : t.rich('leave.account', { account: l.account }, { c: (x) => <Code>{x}</Code> })}</p>}
      <p>{t('leave.files')}</p>
      {!some.length ? <p className="text-soft">{t('leave.nothing')}</p> : some.map(([k, list]) => (
        <div key={k}><h3 className="font-semibold">{t(`leave.has.${k}`, { count: list.length })}</h3><ul className="max-h-48 list-disc overflow-y-auto pl-5 [overflow-wrap:anywhere]" tabIndex={0} aria-label={t(`leave.has.${k}`, { count: list.length })}>{list.map((x) => <li key={x.key}>{x.text}</li>)}</ul></div>
      ))}
    </div>
  );
}

function LeaveForm({ person, l, first, onDone, onCancel }: { person: Person; l: Leaving; first: How; onDone: (h: How, r: Suspended | Removed) => void; onCancel: () => void }) {
  const t = useT('prm');
  const people = useWish<Person[]>('prm.people.list', {});
  const [how, setHow] = useState<How>(first);
  const [programs, setPrograms] = useState<'leave' | 'stop'>('leave');
  const [to, setTo] = useState('');
  const [reason, setReason] = useState('');
  const work = l.projects.length + l.apps.length + l.plans.length + l.schedules.length + l.secrets.length;
  const others = (people.data ?? []).filter((x) => x.id !== person.id && x.state === 'active');
  const base = { person: person.id, name: person.name, programs };
  const suspend = useAction<Record<string, unknown>, Suspended>('prm.person.suspend', {
    faults: 'inline', invalidate: reads, onDone: (r) => onDone('suspend', r),
    ask: () => ({ title: t('leave.suspendAsk', { name: person.name }), body: t('leave.suspendBody'), verb: t('leave.suspend'), keep: t('leave.keep') }),
  });
  const remove = useAction<Record<string, unknown>, Removed>('prm.person.remove', {
    faults: 'inline', invalidate: reads, onDone: (r) => onDone('remove', r),
    ask: () => ({ title: t('leave.removeAsk', { name: person.name }), body: t('leave.removeBody'), verb: t('leave.remove'), keep: t('leave.keep') }),
  });
  const act = how === 'suspend' ? suspend : remove;
  const missing = remove.fault?.code === 'PRM-09-E1';
  return (
    <div className="flex flex-col gap-6">
      <Dependents l={l} />
      {l.fullControl.length > 0 && <Notice tone="warning" title={t('leave.root')}>{t('leave.rootBody', { why: reasons(t, l.fullControl) })}</Notice>}
      <Form danger={how === 'remove'} submit={t(how === 'suspend' ? 'leave.suspendName' : 'leave.removeName', { name: person.name })} busy={act.busy} fault={how === 'remove' && missing ? null : act.fault} onCancel={onCancel}
        onSubmit={() => (how === 'suspend' ? suspend.run({ ...base, reason: reason.trim() || undefined }) : remove.run({ ...base, to: to || undefined }))}>
        <Field label={t('leave.how')} required><Choice label={t('leave.how')} value={how} onChange={setHow} options={(['suspend', 'remove'] as const).map((h) => ({ value: h, label: t(`leave.${h}`), hint: t(`leave.hint.${h}`) }))} /></Field>
        {how === 'remove' && work > 0 && (
          <Field label={t('leave.to')} hint={t('leave.toHint')} required error={missing ? remove.fault!.message : people.fault?.message}><Select value={to} onChange={setTo} options={others.map((x) => ({ value: x.id, label: x.name, hint: x.account || undefined }))} /></Field>
        )}
        {l.programs.length > 0 && <Field label={t('leave.running')} required><Select value={programs} onChange={setPrograms} options={(['leave', 'stop'] as const).map((x) => ({ value: x, label: t(`leave.programs.${x}`) }))} /></Field>}
        {how === 'suspend' && <Field label={t('leave.reason')} hint={t('leave.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={500} /></Field>}
      </Form>
    </div>
  );
}

function Result({ how, r, onClose }: { how: How; r: Suspended | Removed; onClose: () => void }) {
  const t = useT('prm');
  const removed = how === 'remove' ? (r as Removed) : null;
  const lines = [
    t('leave.result.ended', { count: r.ended }), t(r.locked ? 'leave.result.locked' : 'leave.result.open'), ...(r.stopped ? [t('leave.result.stopped', { count: r.stopped })] : []),
    ...(removed?.handedOver.length ? [t('leave.result.handed', { list: format.list(removed.handedOver.map((x) => x.name)) })] : []),
  ];
  const secrets = removed?.secrets ?? 0;
  const has = listApps().some((a) => a.id === 'secrets');
  return (
    <div className="flex flex-col gap-4">
      <ul role="status" className="list-disc pl-5 [overflow-wrap:anywhere]">{lines.map((x) => <li key={x}>{x}</li>)}</ul>
      {r.left.length > 0 && <Notice tone="warning" title={t('leave.result.left', { count: r.left.length })}>{format.list(r.left.map((x) => x.name))}</Notice>}
      {secrets > 0 && <Notice tone="warning" title={t('leave.result.secrets', { count: secrets })} action={has ? { label: t('leave.result.toSecrets'), run: () => openApp('secrets') } : undefined}>{t('leave.result.secretsBody')}</Notice>}
      <Button variant="primary" className="self-start" onClick={onClose}>{t('leave.result.close')}</Button>
    </div>
  );
}
