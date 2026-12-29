import { Cog } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'services', module: 'SVC', title: 'app.title', icon: Cog, permission: 'services.read', group: 'run', phone: 'full', width: 980, height: 660, minWidth: 320,
  component: lazy(() => import('./App')),
  // { service: 'nginx.service' } opens one service, { service, tab: 'log' } its log, { group: 'system' } a part of the list.
  opens: { service: (o) => ({ service: o.id }) },
  commands: [
    { id: 'failed', title: 'app.command.failed', keywords: 'app.command.failedWords', params: { group: 'failed', service: undefined } },
    { id: 'system', title: 'app.command.system', keywords: 'app.command.systemWords', params: { group: 'system', service: undefined } },
  ],
});
