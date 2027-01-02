import { Cable, MapPin, Stethoscope } from 'lucide-react';
import { useT } from '@/i18n';
import { useCan, useWindow } from '@/sdk';
import { Tabs } from '@/ui';
import { Addresses } from './Addresses.tsx';
import { Talks } from './Talks.tsx';
import { Test } from './Test.tsx';

/** How this server is connected, and why something is not (NET). */
export default function App() {
  const t = useT('net');
  const { params, setParams } = useWindow();
  const test = useCan('network.diagnose');
  const tabs = [{ id: 'addresses', icon: MapPin, view: Addresses }, ...(test ? [{ id: 'test', icon: Stethoscope, view: Test }] : []), { id: 'talks', icon: Cable, view: Talks }];
  const tab = tabs.find((x) => x.id === params.tab) ?? tabs[0]!;
  return (
    <Tabs label={t('app.title')} tabs={tabs.map((x) => ({ id: x.id, icon: x.icon, label: t(`tab.${x.id}`) }))} value={tab.id} onChange={(id) => setParams({ tab: id })}>
      <tab.view />
    </Tabs>
  );
}
