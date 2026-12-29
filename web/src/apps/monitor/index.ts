import { Activity } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'monitor', module: 'MON', title: 'app.title', icon: Activity, permission: 'metrics.read', group: 'watch', phone: 'full', width: 980, height: 680, minWidth: 320,
  component: lazy(() => import('./App')),
  opens: {
    program: (o) => ({ tab: 'programs', view: 'list', show: 'all', search: o.name }),
    server: () => ({ tab: 'overview' }),
  },
  commands: [
    { id: 'history', title: 'app.command.history', keywords: 'app.command.historyWords', params: { tab: 'history' }, dock: true },
    { id: 'programs', title: 'app.command.programs', keywords: 'app.command.programsWords', params: { tab: 'programs' }, permission: 'processes.read', dock: true },
  ],
});
