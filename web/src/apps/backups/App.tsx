import { useT } from '@/i18n';
import { useWindow } from '@/sdk';
import { Tabs, View } from '@/ui';
import { BrowsePage, HistoryPage } from './Browse.tsx';
import { CopyPage, Timeline } from './Copies.tsx';
import { Home, RunDialog } from './Overview.tsx';
import { Places } from './Places.tsx';
import { PlanPage } from './Plan.tsx';
import { Start } from './Start.tsx';
import type { Kind } from './types.ts';
import { useGo, useOverview } from './work.tsx';

const tabs = ['overview', 'copies', 'places'] as const;

export default function App() {
  const t = useT('bkp');
  const { params, setParams } = useWindow();
  const go = useGo();
  const state = useOverview();
  const p = params as { tab?: string; plan?: string; project?: string; copy?: string; kind?: Kind; part?: string; path?: string; file?: string; start?: boolean; now?: boolean };
  const tab = p.copy || p.file ? 'copies' : (tabs.find((x) => x === p.tab) ?? 'overview');
  return (
    <Tabs label={t('app.title')} value={tab} onChange={(v) => go({ tab: v === 'overview' ? undefined : v })} tabs={tabs.map((id) => ({ id, label: t(`tab.${id}`) }))}>
      <View state={state}>
        {(o) => {
          if (p.file) return <HistoryPage key={p.file} file={p.file} onBack={() => go({ tab: 'copies' })} />;
          if (p.copy && p.kind) return <BrowsePage key={`${p.copy} ${p.kind} ${p.part}`} copy={p.copy} kind={p.kind} part={p.part ?? ''} path={p.path ?? ''} />;
          if (p.copy) return <CopyPage key={p.copy} id={p.copy} o={o} />;
          if (tab === 'copies') return <Timeline key={`${p.plan} ${p.project}`} o={o} plan={p.plan} project={p.project} />;
          if (tab === 'places') return <Places o={o} />;
          if (p.start) return <Start o={o} onDone={() => go({})} />;
          if (p.plan) return <PlanPage key={p.plan} o={o} id={p.plan} />;
          return <><Home o={o} />{p.now && <RunDialog o={o} onClose={() => setParams({ now: undefined }, { replace: true })} />}</>;
        }}
      </View>
    </Tabs>
  );
}
