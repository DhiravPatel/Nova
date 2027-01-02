import { ScrollText } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'audit', module: 'AUD', title: 'app.title', icon: ScrollText, group: 'watch', phone: 'full', width: 1000, height: 660,
  component: lazy(() => import('./App')),
  // { entry } opens one entry, { person }, { object }, { result } and { module } filter the list, { history: 'kind:id', name }
  // shows what happened to one thing. Without the right for the log, people see the entries about themselves.
  commands: [
    { id: 'check', title: 'app.command.check', keywords: 'app.command.checkWords', params: { check: true }, permission: 'audit.read' },
    { id: 'failed', title: 'app.command.failed', keywords: 'app.command.failedWords', params: { result: 'refused' }, permission: 'audit.read' },
    { id: 'mine', title: 'app.command.mine', keywords: 'app.command.mineWords', params: { mine: true } },
    { id: 'rules', title: 'app.command.rules', keywords: 'app.command.rulesWords', params: { rules: true }, permission: 'audit.manage' },
  ],
});
