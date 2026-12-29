import { useT } from '@/i18n';
import { useCan, useWindow, useWish } from '@/sdk';
import { Notice, Tabs } from '@/ui';
import { History } from './History.tsx';
import { Overview } from './Overview.tsx';
import { Programs } from './Programs.tsx';
import type { Health } from './types.ts';

export default function Monitor() {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const programs = useCan('processes.read');
  const health = useWish<Health>('mon.health', {}, { on: 'health.changed', everyMs: 10_000, keep: true });
  const tabs = [{ id: 'overview', label: t('tab.overview') }, { id: 'history', label: t('tab.history') }, ...(programs ? [{ id: 'programs', label: t('tab.programs') }] : [])];
  const tab = tabs.some((x) => x.id === params.tab) ? String(params.tab) : 'overview';
  return (
    <Tabs label={t('app.title')} tabs={tabs} value={tab} onChange={(id) => setParams({ tab: id })}>
      <div className="flex h-full min-h-0 flex-col">
        {health.data?.machine.simulated && (
          <div className="p-2"><Notice tone="warning" title={t('simulated.title')}>{t('simulated.body')}</Notice></div>
        )}
        <div className="min-h-0 flex-1">
          {tab === 'overview' && <Overview health={health} />}
          {tab === 'history' && <History health={health.data} />}
          {tab === 'programs' && <Programs />}
        </div>
      </div>
    </Tabs>
  );
}
