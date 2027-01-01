import { SquareTerminal } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'terminal', module: 'TRM', title: 'app.title', icon: SquareTerminal, permission: 'terminal.use', group: 'work', phone: 'reduced', many: true, width: 860, height: 540, minWidth: 320, minHeight: 220,
  component: lazy(() => import('./App')),
  // { insert } puts the paths of files into the shown shell, as words that cannot run (FIL-23).
  accepts: [{ id: 'insert', label: 'app.accepts.insert', open: (f) => ({ insert: f.map((x) => x.path) }) }],
  // { folder } or { project } opens a shell there, { shell } shows a running one.
  opens: { shell: (o) => ({ shell: o.id }) },
  commands: [
    { id: 'new', title: 'app.command.new', keywords: 'app.command.newWords', params: { folder: '~' }, dock: true },
    { id: 'list', title: 'app.command.list', keywords: 'app.command.listWords', params: { list: true }, dock: true },
  ],
});
