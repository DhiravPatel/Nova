import { useT } from '@/i18n';
import { useCan, useWindow } from '@/sdk';
import { Tabs } from '@/ui';
import Connection from './Connection.tsx';
import Doctor from './Doctor.tsx';
import Found from './found/Found.tsx';
import Start from './Start.tsx';

export default function App() {
  const t = useT('ins');
  const { params, setParams } = useWindow();
  const adopt = useCan('server.adopt');
  const tabs = ['start', 'found', 'connection', 'doctor'].filter((id) => id !== 'found' || adopt);
  const tab = tabs.includes(String(params.tab)) ? String(params.tab) : 'start';
  return (
    <Tabs label={t('tabs.label')} value={tab} onChange={(id) => setParams({ tab: id })} tabs={tabs.map((id) => ({ id, label: t(`tabs.${id}`) }))}>
      {tab === 'start' && <Start />}
      {tab === 'found' && <Found />}
      {tab === 'connection' && <Connection />}
      {tab === 'doctor' && <Doctor />}
    </Tabs>
  );
}
