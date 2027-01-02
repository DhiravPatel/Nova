import { Store } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

const clear = { entry: undefined, app: undefined, compare: undefined, install: undefined, remove: undefined, update: undefined };

export default defineApp({
  id: 'store',
  module: 'APP',
  title: 'app.title',
  icon: Store,
  permission: 'store.browse',
  group: 'run',
  phone: 'full',
  width: 1000,
  height: 700,
  component: lazy(() => import('./App')),
  // { entry } shows a description, { app } an installed application.
  opens: {
    'store-app': (o) => ({ ...clear, tab: 'installed', app: o.id }),
    'store-entry': (o) => ({ ...clear, tab: undefined, entry: o.id }),
  },
  commands: [
    { id: 'install', title: 'app.command.install', keywords: 'app.command.installWords', params: { ...clear, tab: undefined }, permission: 'store.install' },
    { id: 'installed', title: 'app.command.installed', keywords: 'app.command.installedWords', params: { ...clear, tab: 'installed' } },
  ],
});
