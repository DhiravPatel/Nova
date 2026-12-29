import { ScrollText } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'logs', module: 'LOG', title: 'app.title', icon: ScrollText, permission: 'logs.read', group: 'watch', phone: 'full', width: 1000, height: 660, minWidth: 320,
  component: lazy(() => import('./App')),
  opens: {
    log: (o) => ({ source: o.id }),
    'log-file': (o) => ({ source: `path:${o.id}` }),
  },
  commands: [{ id: 'hiding', title: 'app.command.hiding', keywords: 'app.command.hidingWords', params: { view: 'hiding' }, permission: 'logs.manage' }],
});
