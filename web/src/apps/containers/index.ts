import { Container } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'containers', module: 'CTR', title: 'app.title', icon: Container, permission: 'containers.read', group: 'run', phone: 'reduced', width: 1040, height: 700, minWidth: 320,
  component: lazy(() => import('./App')),
  opens: {
    container: (o) => ({ container: o.id.replace(/^container:/, ''), tab: 'overview' }),
    engine: () => ({ view: 'engines' }),
    guard: () => ({ view: 'guard' }),
  },
  commands: [
    { id: 'engines', title: 'app.command.engines', keywords: 'app.command.enginesWords', params: { view: 'engines' } },
    { id: 'create', title: 'app.command.create', keywords: 'app.command.createWords', params: { view: 'create' } },
    { id: 'install', title: 'app.command.install', keywords: 'app.command.installWords', params: { view: 'install' } },
    { id: 'removed', title: 'app.command.removed', keywords: 'app.command.removedWords', params: { view: 'removed' } },
    { id: 'guard', title: 'app.command.guard', keywords: 'app.command.guardWords', params: { view: 'guard' } },
  ],
});
