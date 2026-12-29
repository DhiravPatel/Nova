import { ScrollText } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'audit', module: 'AUD', title: 'app.title', icon: ScrollText, permission: 'audit.read', group: 'watch', phone: 'full', width: 1000, height: 660,
  component: lazy(() => import('./App')),
  // { entry } opens one entry, { person }, { object }, { result } and { module } filter the list.
  commands: [
    { id: 'check', title: 'app.command.check', keywords: 'app.command.checkWords', params: { check: true } },
    { id: 'failed', title: 'app.command.failed', keywords: 'app.command.failedWords', params: { result: 'refused' } },
  ],
});
