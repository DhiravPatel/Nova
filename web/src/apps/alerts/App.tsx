import { useT } from '@/i18n';
import { useCan, useStream, useWindow, useWish } from '@/sdk';
import { Count, Notice, Tabs } from '@/ui';
import { Alerts } from './Alerts.tsx';
import { Channels } from './Channels.tsx';
import { Life } from './Life.tsx';
import { Quiet } from './Quiet.tsx';
import { Rules } from './Rules.tsx';
import type { Overview } from './types.ts';

export default function App() {
  const t = useT('alr');
  const { params, setParams } = useWindow();
  const channels = useCan('alerts.channels');
  const manage = useCan('alerts.manage');
  const state = useWish<Overview>('alerts.overview', {}, { keep: true });
  useStream('alerts', {}, () => state.retry(), { shared: true });
  const open = state.data?.open.filter((a) => a.state === 'open').length ?? 0;
  const tabs = [
    { id: 'alerts', label: t('tab.alerts'), mark: open ? <Count value={open} label={t('open')} /> : undefined }, { id: 'rules', label: t('tab.rules') },
    ...(channels ? [{ id: 'channels', label: t('tab.channels') }] : []), { id: 'quiet', label: t('tab.quiet') }, ...(manage ? [{ id: 'life', label: t('tab.life') }] : []),
  ];
  const tab = tabs.some((x) => x.id === params.tab) ? String(params.tab) : 'alerts';
  return (
    <Tabs label={t('app.title')} tabs={tabs} value={tab} onChange={(id) => setParams({ tab: id, alert: undefined, channel: undefined, rule: undefined, window: undefined, add: undefined })}>
      <div className="flex h-full min-h-0 flex-col">
        {state.data?.reminder && (
          <div className="p-2">
            <Notice tone="warning" title={t('reminder.title')} action={channels ? { label: t('reminder.action'), run: () => setParams({ tab: 'channels', add: true }) } : undefined}>{t('reminder.body')}</Notice>
          </div>
        )}
        <div className="min-h-0 flex-1">
          {tab === 'alerts' && <Alerts state={state} />}
          {tab === 'rules' && <Rules />}
          {tab === 'channels' && <Channels />}
          {tab === 'quiet' && <Quiet />}
          {tab === 'life' && <Life />}
        </div>
      </div>
    </Tabs>
  );
}
