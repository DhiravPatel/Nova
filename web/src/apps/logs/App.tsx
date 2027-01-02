import { useT } from '@/i18n';
import { useCan, useWindow } from '@/sdk';
import { Tabs } from '@/ui';
import { AllLogs } from './AllLogs.tsx';
import { Errors } from './Errors.tsx';
import { Files } from './Files.tsx';
import { Hiding } from './Hiding.tsx';
import { Storage } from './Storage.tsx';
import { Views } from './Views.tsx';

export default function App() {
  const t = useT('log');
  const { params, setParams } = useWindow();
  const manage = useCan('logs.manage');
  const all = ['all', 'errors', 'views', ...(manage ? ['files', 'storage', 'hiding'] : [])];
  const tab = all.includes(String(params.view)) ? String(params.view) : 'all';
  return (
    <Tabs label={t('pages')} value={tab} onChange={(v) => setParams({ view: v === 'all' ? undefined : v })} tabs={all.map((id) => ({ id, label: t(`tab.${id}`) }))}>
      {tab === 'errors' ? <Errors /> : tab === 'views' ? <Views /> : tab === 'files' ? <Files /> : tab === 'storage' ? <Storage /> : tab === 'hiding' ? <Hiding /> : <AllLogs />}
    </Tabs>
  );
}
