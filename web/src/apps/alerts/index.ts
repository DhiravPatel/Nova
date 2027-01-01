import { BellRing } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'alerts', module: 'ALR', title: 'app.title', icon: BellRing, permission: 'alerts.read', group: 'watch', phone: 'full', width: 900, height: 640, minWidth: 320,
  component: lazy(() => import('./App')),
  opens: {
    alert: (o) => ({ tab: 'alerts', alert: o.id }),
    'alert-rule': (o) => ({ tab: 'rules', rule: o.id }),
    'alert-group': () => ({ tab: 'alerts' }),
    'alert-window': (o) => ({ tab: 'quiet', window: o.id }),
    'sign-of-life': () => ({ tab: 'life' }),
    'alert-channels': () => ({ tab: 'channels' }),
    channel: (o) => ({ tab: 'channels', channel: o.id }),
  },
  commands: [
    { id: 'rules', title: 'app.command.rules', keywords: 'app.command.rulesWords', params: { tab: 'rules' } },
    { id: 'quiet', title: 'app.command.quiet', keywords: 'app.command.quietWords', params: { tab: 'quiet', add: true }, permission: 'alerts.manage' },
    { id: 'life', title: 'app.command.life', keywords: 'app.command.lifeWords', params: { tab: 'life' }, permission: 'alerts.manage' },
    { id: 'channel', title: 'app.command.channel', keywords: 'app.command.channelWords', params: { tab: 'channels', add: true }, permission: 'alerts.channels' },
  ],
});
