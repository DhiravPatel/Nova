import { Bot, CircleArrowUp, Globe, History as Clock, Package, RotateCw } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, useAction, useDraft, useJobs, useWindow, useWish, type Job } from '@/sdk';
import { JobProgress, Notice, Progress, Tabs } from '@/ui';
import { Automatic } from './Automatic.tsx';
import { History } from './History.tsx';
import { Plan } from './Plan.tsx';
import { Restarts } from './Restarts.tsx';
import { Result } from './Result.tsx';
import { ShopContext, Trouble, type Shop } from './shop.tsx';
import { Software } from './Software.tsx';
import { Sources } from './Sources.tsx';
import { Updates } from './Updates.tsx';
import type { Asked, Done, Overview, Run } from './types.ts';

const views = { updates: Updates, software: Software, restarts: Restarts, sources: Sources, automatic: Automatic, history: History };
type Tab = keyof typeof views;
const going = (r?: Run) => !!r && r.result === '';
const day = 86_400_000;

export default function App() {
  const t = useT('packages');
  const { params, setParams } = useWindow();
  const [live, setLive] = useState(false);
  const state = useWish<Overview>('packages.overview', {}, { on: ['update.*', 'package.*', 'restart.*', 'job.*'], everyMs: live ? 3000 : undefined });
  const job = [...useJobs().values()].find((j) => j.kind === 'packages.run' && !j.endedAt);
  const o = state.data;
  const busy = !!job || going(o?.run);
  useEffect(() => setLive(busy), [busy]);
  const [asked, setAsked] = useState<{ asked: Asked; automatic?: boolean } | null>(null);
  const stop = busy ? t('stop.busy') : o?.unfinished ? t('stop.unfinished') : undefined;
  const shop = useMemo<Shop>(() => ({ o, stop, plan: (a, automatic) => setAsked({ asked: a, automatic }) }), [o, stop]);
  const tab: Tab = Object.hasOwn(views, String(params.tab)) ? (params.tab as Tab) : 'updates';
  const View = views[tab];
  return (
    <ShopContext value={shop}>
      <div className="flex h-full min-h-0 flex-col">
        <Head o={o} job={job} busy={busy} />
        <div className="min-h-0 flex-1">
          <Tabs label={t('app.title')} value={tab} onChange={(v) => setParams({ tab: v, find: undefined, view: undefined })} tabs={[
            { id: 'updates', label: t('tab.updates'), icon: CircleArrowUp },
            { id: 'software', label: t('tab.software'), icon: Package },
            { id: 'restarts', label: t('tab.restarts'), icon: RotateCw },
            { id: 'sources', label: t('tab.sources'), icon: Globe },
            { id: 'automatic', label: t('tab.automatic'), icon: Bot },
            { id: 'history', label: t('tab.history'), icon: Clock },
          ]}>
            <View />
          </Tabs>
        </div>
      </div>
      {asked && <Plan key={JSON.stringify(asked)} first={asked.asked} automatic={asked.automatic} onClose={() => setAsked(null)} />}
    </ShopContext>
  );
}

/** What is happening, what was left unfinished, or how the last change ended. */
function Head({ o, job, busy }: { o?: Overview; job?: Job; busy: boolean }) {
  const t = useT('packages');
  const jobs = useJobs();
  const seen = useDraft('packages-seen', '');
  const [watched, setWatched] = useState('');
  const run = o?.run;
  const id = run?.id ?? '';
  useEffect(() => { if (busy && going(run)) setWatched(id); }, [busy, run, id]);
  const finish = useAction<Record<string, never>>('packages.finish', {
    ask: () => ({ title: t('finish.ask'), body: t('finish.body'), verb: t('finish.verb'), keep: t('finish.keep') }), invalidate: 'packages.*',
  });
  let show = null;
  if (job) show = <JobProgress job={job} />;
  else if (going(run)) show = (
    <Notice title={t('run.going', { do: run!.do })}>
      <p>{t(`run.phase.${run!.phase}`, { name: run!.now ?? '' })}</p>
      <Progress done={run!.percent} total={100} label={t('run.going', { do: run!.do })} />
      <p>{t('run.safe')}</p>
    </Notice>
  );
  else if (o?.unfinished) show = (
    <Trouble fault={o.unfinished} tone="danger" action={can('packages.install') ? { label: t('finish.verb'), run: () => finish.run({}) } : undefined}>
      {o.half.length > 0 && <p>{t('finish.half', { names: o.half.slice(0, 10).join(', '), more: Math.max(0, o.half.length - 10) })}</p>}
    </Trouble>
  );
  else if (run && seen.value !== run.id && (watched === run.id || (run.result !== 'worked' && Date.now() - Date.parse(run.ended ?? run.at) < day))) {
    const done = [...jobs.values()].map((j) => j.result as Done | undefined).find((r) => r?.id === run.id && Array.isArray(r.failed));
    show = <Result run={run} done={done} onClose={() => seen.set(run.id)} />;
  }
  return show && <div className="max-h-1/2 shrink-0 overflow-auto border-b border-line p-(--pad)">{show}</div>;
}
