import { ShieldHalf } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'security', module: 'SEC', title: 'app.title', icon: ShieldHalf, permission: 'security.read', group: 'manage', phone: 'reduced', width: 1040, height: 760, minWidth: 320,
  component: lazy(() => import('./App')),
  // { section } opens one part, { section: 'firewall', port, proto } the question for one door.
  opens: {
    firewall: () => ({ section: 'firewall' }), ssh: () => ({ section: 'ssh' }), 'ssh-key': () => ({ section: 'keys' }), network: () => ({ section: 'blocks' }),
  },
  commands: [
    { id: 'firewall', title: 'app.command.firewall', keywords: 'app.command.firewallWords', params: { section: 'firewall' } },
    { id: 'outside', title: 'app.command.outside', keywords: 'app.command.outsideWords', params: { section: 'outside' } },
    { id: 'ssh', title: 'app.command.ssh', keywords: 'app.command.sshWords', params: { section: 'ssh' } },
    { id: 'keys', title: 'app.command.keys', keywords: 'app.command.keysWords', params: { section: 'keys' } },
    { id: 'blocks', title: 'app.command.blocks', keywords: 'app.command.blocksWords', params: { section: 'blocks' } },
  ],
});
