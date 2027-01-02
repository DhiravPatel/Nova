import { Broom, ChartPie, HardDrive, LifeBuoy, MemoryStick } from 'lucide-react';
import { useT } from '@/i18n';
import { can, useWindow, useWish } from '@/sdk';
import { Tabs } from '@/ui';
import { Cleanup } from './Cleanup.tsx';
import { Overview } from './Overview.tsx';
import { Rescue } from './Rescue.tsx';
import { SizeMap } from './SizeMap.tsx';
import { Swap } from './Swap.tsx';
import type { Devices, Disks } from './types.ts';

export default function App() {
  const t = useT('sto');
  const { params, setParams } = useWindow();
  const days = [7, 30, 90].includes(Number(params.days)) ? Number(params.days) : 30;
  const disks = useWish<Disks>('disks.list', { days }, { on: ['disk.*'], everyMs: 60_000, keep: true });
  // Looking asks every disk, so it happens when the window opens and after changes, not all the time.
  const devices = useWish<Devices>('disks.devices', { again: true }, { on: ['disk.added', 'disk.grown'], keep: true });
  const clean = can('storage.clean');
  const urgent = !!disks.data?.disks.some((d) => d.emergency);
  const wanted = params.tab === undefined && params.path ? 'map' : String(params.tab ?? 'disks');
  const tabs = [
    { id: 'disks', label: t('tab.disks'), icon: HardDrive },
    { id: 'map', label: t('tab.map'), icon: ChartPie },
    ...(clean ? [{ id: 'clean', label: t('tab.clean'), icon: Broom }] : []),
    { id: 'swap', label: t('tab.swap'), icon: MemoryStick },
    ...(clean && (urgent || wanted === 'rescue') ? [{ id: 'rescue', label: t('tab.rescue'), icon: LifeBuoy }] : []),
  ];
  const tab = tabs.some((x) => x.id === wanted) ? wanted : 'disks';
  return (
    <Tabs label={t('app.title')} tabs={tabs} value={tab} onChange={(v) => setParams({ tab: v })}>
      {tab === 'disks' ? <Overview state={disks} days={days} devices={devices} /> : tab === 'map' ? <SizeMap disks={disks.data?.disks} /> : tab === 'clean' ? <Cleanup disks={disks.data?.disks} /> : tab === 'swap' ? <Swap state={devices} /> : <Rescue />}
    </Tabs>
  );
}
