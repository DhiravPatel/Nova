import { HardDrive } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'disks',
  module: 'STO',
  title: 'app.title',
  icon: HardDrive,
  permission: 'storage.read',
  group: 'watch',
  phone: 'reduced',
  width: 980,
  height: 660,
  component: lazy(() => import('./App')),
  // { path } shows what takes the space in a folder, { tab: 'rescue' } the help for a full disk.
  opens: { disk: () => ({ tab: 'disks' }) },
  commands: [
    { id: 'map', title: 'app.command.map', keywords: 'app.command.mapWords', params: { tab: 'map' } },
    { id: 'rescue', title: 'app.command.rescue', keywords: 'app.command.rescueWords', params: { tab: 'rescue' }, permission: 'storage.clean' },
    { id: 'clean', title: 'app.command.clean', keywords: 'app.command.cleanWords', params: { tab: 'clean' }, permission: 'storage.clean' },
    { id: 'swap', title: 'app.command.swap', keywords: 'app.command.swapWords', params: { tab: 'swap' } },
  ],
});
