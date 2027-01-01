import { Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Dialog, Field, Notice, Section, TextInput, View } from '@/ui';
import { moduleName } from './names.ts';
import type { EarlierVersion, Look } from './types.ts';

/** UPD-07: the last three versions. */
export function Earlier({ list, busy }: { list: EarlierVersion[]; busy: boolean }) {
  const t = useT('updates');
  const [to, setTo] = useState<EarlierVersion | null>(null);
  return (
    <Section title={t('back.title')} description={t('back.body')}>
      <ul className="flex flex-col">{list.map((e) => (
        <li key={e.version} className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-line py-2 last:border-0">
          <div className="min-w-0">
            <p className="flex flex-wrap items-center gap-2"><span className="font-semibold">{t('new.version', { version: e.version })}</span>{e.holes.length > 0 && <Badge tone={e.attacked ? 'danger' : 'warning'}>{t('back.hole')}</Badge>}</p>
            <p className="text-soft">{t('back.until', { date: format.date(e.until) })}</p>
            {e.holes.map((h) => <p key={h.id}>{h.title}</p>)}
          </div>
          <Button small icon={Undo2} disabledReason={busy ? t('busy') : undefined} onClick={() => setTo(e)}>{t(e.newer ? 'back.again' : 'back.go', { version: e.version })}</Button>
        </li>
      ))}</ul>
      {to && <Way key={to.version} to={to} onClose={() => setTo(null)} />}
    </Section>
  );
}

function Way({ to, onClose }: { to: EarlierVersion; onClose: () => void }) {
  const t = useT('updates');
  const look = useWish<Look>('upd.look-back', { version: to.version });
  const [chosen, setRecords] = useState<'translated' | 'of-then' | null>(null);
  const [reason, setReason] = useState('');
  const [hole, setHole] = useState(false);
  const back = useAction<{ version: string; records: string; reason: string; hole?: boolean }>('upd.back', {
    ask: (i) => ({ title: t('back.ask', { version: i.version }), body: t('back.loss'), verb: t('back.verb', { version: i.version }), keep: t('back.keep'), danger: true }),
  });
  const l = look.data;
  const records = l && !l.translated ? 'of-then' : (chosen ?? 'translated');
  const go = async () => {
    if (await back.run({ version: to.version, records, reason, ...(to.attacked ? { hole } : {}) })) onClose();
  };
  const then = l?.lost && { value: 'of-then' as const, label: t('back.then'), hint: t('back.thenHint', { date: format.dateTime(l.lost.since), days: l.lost.days, people: l.lost.people, projects: l.lost.projects, entries: l.lost.entries }) };
  return (
    <Dialog open onClose={onClose} title={t('back.dialog', { version: to.version })} footer={
      <>
        <Button onClick={onClose}>{t('back.keep')}</Button>
        <Button variant="danger" busy={back.busy} disabledReason={!l ? t('back.trying') : to.attacked && !hole ? t('back.attacked') : undefined} onClick={() => void go()}>{t('back.verb', { version: to.version })}</Button>
      </>
    }>
      <div className="flex flex-col gap-4">
        {look.loading && <p role="status" className="text-soft">{t('back.trying')}</p>}
        <View state={look} skeleton="text">{(x) => (
          <div className="flex flex-col gap-4">
            {x.message && <Notice tone="warning" title={x.message} />}
            <Choice label={t('back.records')} value={records} onChange={setRecords} options={[
              ...(x.translated ? [{ value: 'translated' as const, label: t('back.translated'), hint: x.unknown.length > 0 ? t('back.unknown', { list: x.unknown.map((c) => moduleName(t, c)).join(', ') }) : t('back.translatedHint') }] : []),
              ...(then ? [then] : []),
            ]} />
          </div>
        )}</View>
        {to.attacked && (
          <Notice tone="danger" title={t('back.attacked')}>
            <p>{t('back.attackedBody')}</p>
            <div className="mt-2"><Checkbox checked={hole} onChange={setHole} label={t('back.accept')} /></div>
          </Notice>
        )}
        <Field label={t('back.reason')} hint={t('back.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={300} /></Field>
        <p className="text-soft">{t('back.manager')}</p>
      </div>
    </Dialog>
  );
}
