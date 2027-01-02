import { GitBranch } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'git', module: 'GIT', title: 'app.title', icon: GitBranch, permission: 'git.use', group: 'work', phone: 'reduced', width: 1040, height: 720, minWidth: 320,
  component: lazy(() => import('./App')),
  // { project } or { dir } shows a repository, with { tab } a part of it, with { origin: path, line } who wrote each line of a file. { hosts: true } shows the connections. { clone: true } fetches one.
  opens: { repository: (o) => ({ dir: o.id }) },
  commands: [
    { id: 'clone', title: 'app.command.clone', keywords: 'app.command.cloneWords', params: { clone: true } },
    { id: 'hosts', title: 'app.command.hosts', keywords: 'app.command.hostsWords', params: { hosts: true } },
  ],
});
