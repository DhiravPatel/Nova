import { Cog } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'services', module: 'SVC', title: 'app.title', icon: Cog, permission: 'services.read', group: 'run', phone: 'full', width: 980, height: 660, minWidth: 320,
  component: lazy(() => import('./App')),
  // { service: 'nginx.service' } opens one service, { service, tab: 'log' } its log, { group: 'system' } a part of the list,
  // { create: 'new', command, dir, project } the form for a new one, { power: 'look' } the restart of the server.
  opens: { service: (o) => ({ service: o.id }) },
  commands: [
    { id: 'new', title: 'app.command.new', keywords: 'app.command.newWords', params: { create: 'new', service: undefined, power: undefined }, permission: 'services.create' },
    { id: 'timers', title: 'app.command.timers', keywords: 'app.command.timersWords', params: { group: 'timers', service: undefined, create: undefined, power: undefined } },
    { id: 'power', title: 'app.command.power', keywords: 'app.command.powerWords', params: { power: 'look', service: undefined, create: undefined }, permission: 'server.power' },
    { id: 'failed', title: 'app.command.failed', keywords: 'app.command.failedWords', params: { group: 'failed', service: undefined } },
    { id: 'system', title: 'app.command.system', keywords: 'app.command.systemWords', params: { group: 'system', service: undefined } },
  ],
});
