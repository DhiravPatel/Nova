import { useState } from 'react';
import { useT } from '@/i18n';
import { can, openApp, useAction, useWish } from '@/sdk';
import { Button, Dialog, Disclosure, Field, Form, Notice, Section, Segmented, Select, State as Mark, TextInput, Time } from '@/ui';
import type { Project, Ready, ReadyPoint } from './types.ts';

const levels = ['personal', 'public', 'important'] as const;
const away: Record<string, string> = { backup: 'backups', 'backup-test': 'backups', logs: 'logs', address: 'domains', certificate: 'domains', alerts: 'alerts', server: 'security' };
const within: Record<string, string> = { secrets: 'settings', updates: 'dependencies', weaknesses: 'dependencies', health: 'settings', limits: 'settings', factors: 'people' };

/** What is still missing before a project can go live, checked and not ticked by hand (PRJ-13). */
export function Readiness({ p, show }: { p: Project; show: (tab: string) => void }) {
  const t = useT('prj');
  const state = useWish<Ready>('projects.readiness', { project: p.id }, { on: ['project.*', 'backup.*', 'domain.*', 'certificate.*', 'secret.*', 'alert.*', 'person.*'], keep: true });
  const level = useAction<{ project: string; level: string }>('projects.readiness.level', { invalidate: 'projects.readiness', done: () => t('ready.levelSet') });
  const back = useAction<{ project: string; point: string; as: string }>('projects.readiness.decide', { invalidate: 'projects.readiness', done: () => t('ready.back') });
  const [decide, setDecide] = useState<ReadyPoint>();
  const d = state.data;
  if (state.fault && !d) return <Section title={t('ready.title')}><Notice tone="warning" title={t('home.unknown', { name: t('ready.title') })} action={{ label: t('again'), run: state.retry }}>{state.fault.message}</Notice></Section>;
  if (!d) return null;
  const mark = <Mark tone={d.ready ? 'success' : 'warning'}>{t(d.ready ? 'ready.yes' : 'ready.no')}</Mark>;
  if (d.brief) return <Section title={t('ready.title')}>{mark}</Section>;
  const may = can('projects.edit');
  const open = d.points.filter((x) => x.state !== 'ok' && !x.decided);
  const met = d.points.filter((x) => x.state === 'ok' || x.decided);
  const go = (x: ReadyPoint) => { const tab = within[x.id]; if (tab) show(tab); else if (away[x.id]) openApp(away[x.id]!, {}); };
  const names = (x: ReadyPoint) => (Array.isArray(x.data?.['names']) ? (x.data['names'] as unknown[]).map(String).join(', ') : '');
  return (
    <Section title={t('ready.title')} description={mark} actions={may && <Select small label={t('ready.level')} value={d.own ? d.level : ''} onChange={(v) => level.run({ project: p.id, level: v })} options={[{ value: '', label: d.own ? t('ready.byServer') : t('ready.byServerNow', { level: t(`ready.levels.${d.level}`) }) }, ...levels.map((l) => ({ value: l, label: t(`ready.levels.${l}`) }))]} />}>
      {open.length > 0 && (
        <ul aria-label={t('ready.open')} className="flex flex-col divide-y divide-line">
          {open.map((x) => (
            <li key={x.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
              <span className="min-w-0 flex-1 basis-48 [overflow-wrap:anywhere]"><Mark tone={x.state === 'unknown' ? 'off' : 'warning'}>{t(`ready.point.${x.id}.open`)}</Mark>{(x.reason || names(x)) && <span className="block pl-6 text-small text-soft">{x.reason?.message ?? names(x)}</span>}</span>
              {(within[x.id] ? p.mine || within[x.id] === 'people' : true) && <Button small onClick={() => go(x)}>{t('ready.go')}</Button>}
              {may && <Button small variant="quiet" aria-label={t('ready.decideOn', { name: t(`ready.point.${x.id}.open`) })} onClick={() => setDecide(x)}>{t('ready.decide')}</Button>}
            </li>
          ))}
        </ul>
      )}
      {met.length > 0 && (
        <Disclosure title={t('ready.met', { count: met.length })}>
          <ul className="flex flex-col gap-1">
            {met.map((x) => <li key={x.id} className="flex flex-wrap items-center gap-x-3 gap-y-1"><Mark tone={x.decided ? 'off' : 'success'}>{t(`ready.point.${x.id}.ok`)}</Mark>{x.decided && <><span className="text-small text-soft [overflow-wrap:anywhere]">{t(`ready.as.${x.decided.as}`)}: {x.decided.note} · {x.decided.by} · <Time at={x.decided.at} as="date" /></span>{may && <Button small variant="quiet" onClick={() => back.run({ project: p.id, point: x.id, as: '' })}>{t('ready.takeBack')}</Button>}</>}</li>)}
          </ul>
        </Disclosure>
      )}
      {decide && <Decide p={p} x={decide} onClose={() => setDecide(undefined)} />}
    </Section>
  );
}

function Decide({ p, x, onClose }: { p: Project; x: ReadyPoint; onClose: () => void }) {
  const t = useT('prj');
  const [as, setAs] = useState<'elsewhere' | 'not-needed'>('elsewhere');
  const [note, setNote] = useState('');
  const save = useAction<{ project: string; point: string; as: string; note: string }>('projects.readiness.decide', { faults: 'inline', invalidate: 'projects.readiness', onDone: onClose, done: () => t('ready.decided') });
  return (
    <Dialog open onClose={onClose} title={t(`ready.point.${x.id}.open`)} description={t('ready.decideAbout')}>
      <Form submit={t('ready.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ project: p.id, point: x.id, as, note: note.trim() })}>
        <Segmented label={t('ready.decide')} value={as} onChange={setAs} options={(['elsewhere', 'not-needed'] as const).map((v) => ({ value: v, label: t(`ready.as.${v}`) }))} />
        <Field label={t('ready.note')} hint={t('ready.noteHint')} required check={() => ([...note.trim()].length < 3 || [...note].length > 300 ? t('ready.noteWrong') : null)}><TextInput value={note} onChange={setNote} /></Field>
      </Form>
    </Dialog>
  );
}
