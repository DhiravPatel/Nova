import { ShieldHalf } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'security', module: 'SEC', title: 'app.title', icon: ShieldHalf, permission: 'security.read', group: 'manage', phone: 'reduced', width: 1040, height: 760, minWidth: 320,
  component: lazy(() => import('./App')),
  // { section } opens one part, { section: 'firewall', port, proto } the question for one door.
  opens: {
    firewall: () => ({ section: 'firewall' }), ssh: () => ({ section: 'ssh' }), 'ssh-key': () => ({ section: 'keys' }), network: () => ({ section: 'blocks' }),
    'security-score': () => ({ section: 'score' }), 'sign-in': () => ({ section: 'signins' }), account: (o) => ({ section: 'accounts', account: o.id }),
    weaknesses: () => ({ section: 'weaknesses', find: undefined }), weakness: (o) => ({ section: 'weaknesses', find: o.id }), 'secrets-search': () => ({ section: 'secrets' }), 'secret-find': () => ({ section: 'secrets' }),
    'cloud-identity': () => ({ section: 'identity' }),
  },
  commands: [
    { id: 'score', title: 'app.command.score', keywords: 'app.command.scoreWords', params: { section: 'score' } },
    { id: 'signins', title: 'app.command.signins', keywords: 'app.command.signinsWords', params: { section: 'signins' } },
    { id: 'accounts', title: 'app.command.accounts', keywords: 'app.command.accountsWords', params: { section: 'accounts' }, permission: 'security.accounts' },
    { id: 'weaknesses', title: 'app.command.weaknesses', keywords: 'app.command.weaknessesWords', params: { section: 'weaknesses' }, permission: 'security.scan' },
    { id: 'secrets', title: 'app.command.secrets', keywords: 'app.command.secretsWords', params: { section: 'secrets' }, permission: 'security.scan' },
    { id: 'identity', title: 'app.command.identity', keywords: 'app.command.identityWords', params: { section: 'identity' } },
    { id: 'firewall', title: 'app.command.firewall', keywords: 'app.command.firewallWords', params: { section: 'firewall' } },
    { id: 'outside', title: 'app.command.outside', keywords: 'app.command.outsideWords', params: { section: 'outside' } },
    { id: 'ssh', title: 'app.command.ssh', keywords: 'app.command.sshWords', params: { section: 'ssh' } },
    { id: 'keys', title: 'app.command.keys', keywords: 'app.command.keysWords', params: { section: 'keys' } },
    { id: 'blocks', title: 'app.command.blocks', keywords: 'app.command.blocksWords', params: { section: 'blocks' } },
  ],
});
