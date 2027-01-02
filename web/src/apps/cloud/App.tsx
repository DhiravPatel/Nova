import { Cloud, DoorOpen, LifeBuoy } from 'lucide-react';
import { useT } from '@/i18n';
import { useCan, useWindow } from '@/sdk';
import { Tabs } from '@/ui';
import { Firewall } from './Firewall.tsx';
import { MachinePage } from './Machine.tsx';
import { RescuePage } from './Rescue.tsx';

/** What the provider of this machine knows and does (CLD). */
export default function App() {
  const t = useT('cld');
  const { params, setParams } = useWindow();
  const wall = useCan('cloud.firewall');
  const tabs = [{ id: 'machine', icon: Cloud, view: MachinePage }, ...(wall ? [{ id: 'firewall', icon: DoorOpen, view: Firewall }] : []), { id: 'rescue', icon: LifeBuoy, view: RescuePage }];
  const tab = tabs.find((x) => x.id === params.tab) ?? tabs[0]!;
  return (
    <Tabs label={t('app.title')} tabs={tabs.map((x) => ({ id: x.id, icon: x.icon, label: t(`tab.${x.id}`) }))} value={tab.id} onChange={(id) => setParams({ tab: id, port: undefined, proto: undefined })}>
      <tab.view />
    </Tabs>
  );
}
