import { Package } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'packages', module: 'PKG', title: 'app.title', icon: Package, permission: 'packages.read', group: 'manage', phone: 'reduced', width: 980, height: 680, minWidth: 320,
  component: lazy(() => import('./App.tsx')),
  // { tab: 'software', view: 'sources', find: 'picture converter' } searches, { run } shows one change.
  opens: {
    packages: () => ({ tab: 'updates' }),
    package: (o) => ({ tab: 'software', view: undefined, find: o.name || o.id }),
    'package-source': () => ({ tab: 'sources' }),
  },
  commands: [
    { id: 'updates', title: 'app.command.updates', keywords: 'app.command.updatesWords', params: { tab: 'updates' } },
    { id: 'install', title: 'app.command.install', keywords: 'app.command.installWords', params: { tab: 'software', view: 'sources', find: undefined }, permission: 'packages.install' },
    { id: 'restarts', title: 'app.command.restarts', keywords: 'app.command.restartsWords', params: { tab: 'restarts' } },
    { id: 'sources', title: 'app.command.sources', keywords: 'app.command.sourcesWords', params: { tab: 'sources' } },
  ],
});
