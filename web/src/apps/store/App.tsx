import { LayoutGrid, PackageCheck } from 'lucide-react';
import { useT } from '@/i18n';
import { useWindow } from '@/sdk';
import { Tabs } from '@/ui';
import { InstalledPage } from './Installed.tsx';
import { StorePage } from './Store.tsx';

export default function App() {
  const t = useT('app');
  const { params, setParams } = useWindow();
  const tab = params.tab === 'installed' ? 'installed' : 'store';
  return (
    <Tabs label={t('app.title')} value={tab} onChange={(v) => setParams({ tab: v === 'store' ? undefined : v })} tabs={[{ id: 'store', label: t('tab.store'), icon: LayoutGrid }, { id: 'installed', label: t('tab.installed'), icon: PackageCheck }]}>
      {tab === 'store' ? <StorePage /> : <InstalledPage />}
    </Tabs>
  );
}
