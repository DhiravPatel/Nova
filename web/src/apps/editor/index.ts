import { FilePen } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'editor', module: 'EDT', title: 'app.title', icon: FilePen, permission: 'files.read', group: 'work', phone: 'reduced', many: true, width: 980, height: 660, minWidth: 320, minHeight: 240,
  component: lazy(() => import('./App')),
  // { path, line, col } opens a file, { root } a folder as a project.
  opens: { text: (o) => ({ path: o.id }) },
  commands: [
    { id: 'open', title: 'app.command.open', keywords: 'app.command.openWords', params: { ask: 'open' }, dock: true },
    { id: 'new', title: 'app.command.new', keywords: 'app.command.newWords', params: { ask: 'new' }, permission: 'files.write' },
    { id: 'drafts', title: 'app.command.drafts', keywords: 'app.command.draftsWords', params: { ask: 'drafts' }, dock: true },
  ],
});
