import { Bookmark } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'snippets', module: 'RBK', title: 'app.title', icon: Bookmark, permission: 'runbooks.run', group: 'work', phone: 'full', width: 860, height: 620, minWidth: 320,
  component: lazy(() => import('./App')),
  // { snippet } opens the form to fill in and run, { edit: 'new' } a new one, { command } a new one from this command, { shell } runs in this shell if wanted.
  opens: { snippet: (o) => ({ snippet: o.id, edit: undefined }) },
  commands: [
    { id: 'new', title: 'app.command.new', keywords: 'app.command.newWords', params: { edit: 'new', snippet: undefined }, permission: 'runbooks.write' },
    { id: 'runs', title: 'app.command.runs', keywords: 'app.command.runsWords', params: { tab: 'runs', snippet: undefined, edit: undefined } },
  ],
});
