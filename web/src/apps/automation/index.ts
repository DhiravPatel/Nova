import { CalendarClock } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'automation', module: 'AUT', title: 'app.title', icon: CalendarClock, permission: 'automation.read', group: 'run', phone: 'full', width: 980, height: 680, minWidth: 320,
  component: lazy(() => import('./App')),
  // { schedule } opens one schedule, { schedule, run } one of its runs, { tab: 'runs', show: 'failed' } the failed ones, { edit: 'new', snippet } a new schedule for this snippet.
  opens: { schedule: (o) => ({ schedule: o.id, run: undefined, edit: undefined, tab: undefined }) },
  commands: [
    { id: 'new', title: 'app.command.new', keywords: 'app.command.newWords', params: { edit: 'new', schedule: undefined }, permission: 'automation.manage' },
    { id: 'failed', title: 'app.command.failed', keywords: 'app.command.failedWords', params: { tab: 'runs', show: 'failed', schedule: undefined, edit: undefined } },
    { id: 'tables', title: 'app.command.tables', keywords: 'app.command.tablesWords', params: { tab: 'tables', schedule: undefined, edit: undefined }, permission: 'automation.manage' },
  ],
});
