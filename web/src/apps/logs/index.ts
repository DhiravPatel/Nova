import { ScrollText } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'logs', module: 'LOG', title: 'app.title', icon: ScrollText, permission: 'logs.read', group: 'watch', phone: 'full', width: 1000, height: 660, minWidth: 320,
  component: lazy(() => import('./App')),
  opens: {
    log: (o) => ({ source: o.id }),
    'log-view': (o) => ({ view: 'views', open: o.id }),
    'error-group': (o) => ({ view: 'errors', state: 'all', hours: 0, group: o.id }),
    'log-file': (o) => ({ source: `path:${o.id}` }),
  },
  // { sources, last, text, level, find } opens the logs as chosen, { source } one of them, { project } those of a project, { view: 'files', add: path } adds a file.
  commands: [
    { id: 'errors', title: 'app.command.errors', keywords: 'app.command.errorsWords', params: { view: 'errors' } },
    { id: 'find', title: 'app.command.find', keywords: 'app.command.findWords', params: { find: true } },
    { id: 'views', title: 'app.command.views', keywords: 'app.command.viewsWords', params: { view: 'views' } },
    { id: 'files', title: 'app.command.files', keywords: 'app.command.filesWords', params: { view: 'files' }, permission: 'logs.manage' },
    { id: 'storage', title: 'app.command.storage', keywords: 'app.command.storageWords', params: { view: 'storage' }, permission: 'logs.manage' },
    { id: 'hiding', title: 'app.command.hiding', keywords: 'app.command.hidingWords', params: { view: 'hiding' }, permission: 'logs.manage' },
  ],
});
