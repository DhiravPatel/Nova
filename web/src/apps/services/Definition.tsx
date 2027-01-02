import { RefreshCw } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useWish } from '@/sdk';
import { Badge, Code, CodeBlock, List, Notice, PlainTable, Section, Segmented, View } from '@/ui';
import { useAct } from './Act.tsx';
import type { Service, Told } from './types.ts';

/** What the files say, in the order in which they take effect, each line with its origin (SVC-04). */
export function Definition({ service: s }: { service: Service }) {
  const t = useT('svc');
  const act = useAct();
  const edit = useCan('services.edit');
  const [view, setView] = useState<'words' | 'files'>('words');
  const told = useWish<Told>('services.explain', { unit: s.unit }, { on: ['service.*'], keep: true });
  const load = useAction('services.load', { done: () => t('tell.loaded'), invalidate: ['services.explain', 'services.get', 'services.settings'] });
  return (
    <View state={told} skeleton="text">
      {(d) => (
        <div className="flex flex-col gap-6">
          {d.stale && <Notice tone="warning" title={d.stale.message} action={edit ? { label: t('tell.load'), icon: RefreshCw, run: () => load.run({}) } : undefined}>{t('tell.stale')}</Notice>}
          {d.updated && <Notice tone="warning" title={t('tell.updated')} action={s.can.includes('restart') ? { label: t('verb.restart'), run: () => act({ verb: 'restart', service: s }) } : undefined}>{t('tell.updatedBody', { file: d.updated })}</Notice>}
          <Section title={t('tell.title')} description={t('tell.body')} actions={<Segmented label={t('tell.view')} value={view} onChange={setView} options={[{ value: 'words', label: t('tell.words') }, { value: 'files', label: t('tell.files') }]} />}>
            {d.hidden.length > 0 && <Notice tone="info" title={t('tell.hidden')}>{d.hidden.join(', ')}</Notice>}
            {view === 'files'
              ? <div className="flex flex-col gap-4">{d.files.map((f) => <div key={f.path} className="flex flex-col gap-1"><span className="flex flex-wrap items-center gap-2"><Code>{f.path}</Code><Badge tone={f.kind === 'nova' ? 'info' : 'neutral'}>{t(`tell.kind.${f.kind}`)}</Badge></span><CodeBlock label={f.path} text={f.text} wrap /></div>)}</div>
              : <Lines told={d} />}
          </Section>
          <Section title={t('tell.starters')}>
            <p>{t(`mode.${d.mode}Hint`)}</p>
            {d.starters.length > 0 && <p className="text-soft">{t('tell.startersList', { names: d.starters.join(', ') })}</p>}
          </Section>
          <Section title={t('tell.past')} description={t('tell.pastBody')}>
            {d.past.length === 0 ? <p className="text-soft">{t('tell.pastNone')}</p> : (
              <List label={t('tell.past')} items={d.past} itemKey={(x) => `${x.at}${x.kind}`} render={(x) => (
                <span className="flex flex-wrap justify-between gap-x-4"><span>{t(`tell.did.${x.kind}`)}{x.reason && x.reason !== 'asked' && <span className="text-soft"> · {t.has(`cause.${x.reason}`) ? t(`cause.${x.reason}`) : x.reason}</span>}{x.by && <span className="text-soft"> · {t('tell.by', { name: x.by })}</span>}</span><span className="text-soft">{format.dateTime(x.at)}</span></span>
              )} />
            )}
          </Section>
        </div>
      )}
    </View>
  );
}

function Lines({ told: d }: { told: Told }) {
  const t = useT('svc');
  const of = (p: string) => d.files.find((f) => f.path === p)?.kind;
  return (
    <PlainTable label={t('tell.title')} head={[t('tell.setting'), t('tell.value'), t('tell.from')]} rows={d.settings.map((l) => ({ key: `${l.path}:${l.n}`, cells: [
      <span key="k" className="flex flex-col"><Code>{l.key}</Code>{t.has(`means.${l.key}`) && <span className="text-soft">{t(`means.${l.key}`)}</span>}</span>,
      <span key="v" className={`font-mono [overflow-wrap:anywhere] ${l.over ? 'line-through' : ''}`}>{l.value || t('tell.cleared')}</span>,
      <span key="f" className="[overflow-wrap:anywhere]">{l.over ? t('tell.over', { file: l.over }) : `${t(`tell.kind.${of(l.path) ?? 'package'}`)} · ${l.path.split('/').pop() ?? ''}:${l.n}`}</span>,
    ] }))} />
  );
}
