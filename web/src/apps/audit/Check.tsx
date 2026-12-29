import { ShieldCheck } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, isOver, openApp, useAction, useJob, type Job, type WishState } from '@/sdk';
import { Button, Code, Dialog, JobProgress, KeyValue, LinkButton, Notice, State, Time, View } from '@/ui';
import type { Break, Check, LogState } from './types.ts';

export function CheckDialog({ state, onClose }: { state: WishState<LogState>; onClose: () => void }) {
  const t = useT('audit');
  const [id, setId] = useState<string>();
  const job = useJob(id);
  const run = useAction<Record<string, never>, Job>('audit.check', { onDone: (j) => setId(j.id) });
  const running = !!job && !isOver(job);
  return (
    <Dialog open onClose={onClose} title={t('check.title')} description={t('check.about')}
      footer={<Button variant="primary" icon={ShieldCheck} busy={run.busy || running} onClick={() => void run.run({})}>{t('check.run')}</Button>}>
      <View state={state} skeleton="text">
        {(s) => (
          <div className="flex flex-col gap-4">
            {running && <JobProgress job={job} />}
            {s.check ? <Outcome c={s.check} /> : <State tone="off">{t('check.never')}</State>}
            <KeyValue items={[
              ...(s.check ? [{ label: t('check.last'), value: <Time at={s.check.at} /> }] : []),
              { label: t('check.entries'), value: format.number(s.entries) },
              { label: t('check.since'), value: s.firstAt ? <Time at={s.firstAt} as="dateTime" /> : '–' },
              { label: t('check.kept'), value: <span className="flex flex-wrap gap-x-3">{t('check.keptDays', { count: s.keepDays })}{can('server.settings') && <LinkButton onClick={() => openApp('settings', { key: 'aud.keep-entries' })}>{t('check.settings')}</LinkButton>}</span> },
              { label: t('check.looks'), value: t(`looks.${s.looks}`) },
              ...(s.removed ? [{ label: t('check.removed'), value: t('check.removedBody', { count: s.removed.count, date: format.date(s.removed.to) }) }] : []),
            ]} />
            {s.check?.ok && s.check.hash && (
              <div>
                <KeyValue items={[{ label: t('check.hash'), value: <Code>{s.check.hash}</Code>, copy: s.check.hash }]} />
                <p className="mt-1 text-small text-soft">{t('check.hashHint')}</p>
              </div>
            )}
          </div>
        )}
      </View>
    </Dialog>
  );
}

function Outcome({ c }: { c: Check }) {
  const t = useT('audit');
  if (c.ok) return <Notice tone="success">{t('check.good', { count: c.checked })}</Notice>;
  const first = c.breaks[0], last = c.breaks.at(-1);
  const at = (s?: string) => (s ? format.dateTime(s) : '–');
  const say = (b: Break) => t(`check.kinds.${b.kind}`, { at: at(b.at), count: b.missing });
  return (
    <Notice tone="danger" title={t('check.bad')}>
      <p>{t('check.badBody', { missing: c.missing, from: at(first?.after), to: at(last?.at || c.at) })}</p>
      <ul className="mt-1 list-disc pl-5">{c.breaks.slice(0, 10).map((b, i) => <li key={i}>{say(b)}</li>)}</ul>
    </Notice>
  );
}
