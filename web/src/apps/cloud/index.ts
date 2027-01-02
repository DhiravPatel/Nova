import { Cloud } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'cloud', module: 'CLD', title: 'app.title', icon: Cloud, permission: 'cloud.read', group: 'manage', phone: 'full', width: 920, height: 720, minWidth: 320,
  component: lazy(() => import('./App')),
  // { tab: 'firewall', port, proto } opens the question for one door, { tab: 'rescue' } the way in for emergencies.
  opens: { cloud: () => ({ tab: 'machine' }), 'cloud-firewall': () => ({ tab: 'firewall' }) },
  commands: [
    { id: 'machine', title: 'app.command.machine', keywords: 'app.command.machineWords', params: { tab: 'machine' } },
    { id: 'firewall', title: 'app.command.firewall', keywords: 'app.command.firewallWords', params: { tab: 'firewall' }, permission: 'cloud.firewall' },
    { id: 'rescue', title: 'app.command.rescue', keywords: 'app.command.rescueWords', params: { tab: 'rescue' } },
  ],
});
