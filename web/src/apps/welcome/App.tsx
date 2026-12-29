import { useT } from '@/i18n';
import { useWindow } from '@/sdk';
import { Tabs } from '@/ui';
import Connection from './Connection.tsx';
import Doctor from './Doctor.tsx';
import Start from './Start.tsx';

export default function App() {
  const t = useT('ins');
  const { params, setParams } = useWindow();
  const tab = ['start', 'connection', 'doctor'].includes(String(params.tab)) ? String(params.tab) : 'start';
  return (
    <Tabs label={t('tabs.label')} value={tab} onChange={(id) => setParams({ tab: id })} tabs={['start', 'connection', 'doctor'].map((id) => ({ id, label: t(`tabs.${id}`) }))}>
      {tab === 'start' && <Start />}
      {tab === 'connection' && <Connection />}
      {tab === 'doctor' && <Doctor />}
    </Tabs>
  );
}
