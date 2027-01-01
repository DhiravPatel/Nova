import { useT } from '@/i18n';
import { useCan, useWindow, useWish } from '@/sdk';
import { Notice, Tabs } from '@/ui';
import { Changes } from './Changes.tsx';
import { Checks } from './Checks.tsx';
import { Cloud } from './Cloud.tsx';
import { History } from './History.tsx';
import { Memory } from './Memory.tsx';
import { Overview } from './Overview.tsx';
import { Programs } from './Programs.tsx';
import { Disk, Network } from './Speed.tsx';
import type { CloudOut, Health } from './types.ts';
import { Use } from './Use.tsx';

export default function Monitor() {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const programs = useCan('processes.read');
  const health = useWish<Health>('mon.health', {}, { on: 'health.changed', everyMs: 10_000, keep: true });
  // A machine without an allowance or a brake has nothing to show there.
  const cloud = useWish<CloudOut>('mon.cloud', {}, { everyMs: 60_000, keep: true });
  const ids = ['overview', 'programs', 'history', 'changes', 'memory', 'disk', 'network', 'use', 'checks', 'cloud'].filter((id) => (id !== 'programs' || programs) && (id !== 'cloud' || cloud.data?.shown || params.tab === 'cloud'));
  const tabs = ids.map((id) => ({ id, label: t(`tab.${id}`) }));
  const tab = tabs.some((x) => x.id === params.tab) ? String(params.tab) : 'overview';
  return (
    <Tabs label={t('app.title')} tabs={tabs} value={tab} onChange={(id) => setParams({ tab: id, check: undefined, edit: undefined, around: undefined, project: undefined })}>
      <div className="flex h-full min-h-0 flex-col">
        {health.data?.machine.simulated && (
          <div className="p-2"><Notice tone="warning" title={t('simulated.title')}>{t('simulated.body')}</Notice></div>
        )}
        <div className="min-h-0 flex-1">
          {tab === 'overview' && <Overview health={health} />}
          {tab === 'history' && <History health={health.data} />}
          {tab === 'programs' && <Programs />}
          {tab === 'changes' && <Changes health={health.data} />}
          {tab === 'memory' && <Memory />}
          {tab === 'disk' && <Disk />}
          {tab === 'network' && <Network />}
          {tab === 'use' && <Use />}
          {tab === 'checks' && <Checks />}
          {tab === 'cloud' && <Cloud />}
        </div>
      </div>
    </Tabs>
  );
}
