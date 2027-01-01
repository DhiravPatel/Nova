import { Rocket } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

const clear = { app: undefined, env: undefined, run: undefined, tab: undefined, project: undefined, ask: undefined, part: undefined };

export default defineApp({
  id: 'releases', module: 'DEP', title: 'app.title', icon: Rocket, permission: 'apps.read', group: 'run', phone: 'full', width: 1080, height: 740, minWidth: 320,
  component: lazy(() => import('./App')),
  // { app, env?, tab?: 'history' | 'settings' | 'output' } shows an application, { run } one attempt, { project } prepares the first release of a project or shows its applications, { ask: 'release' | 'back', app?, env? } begins at once.
  opens: { app: (o) => ({ ...clear, app: o.id }), run: (o) => ({ ...clear, run: o.id }), release: (o) => ({ ...clear, run: o.id }) },
  commands: [
    { id: 'release', title: 'app.command.release', keywords: 'app.command.releaseWords', params: { ...clear, ask: 'release' }, permission: 'apps.deploy', dock: true },
    { id: 'back', title: 'app.command.back', keywords: 'app.command.backWords', params: { ...clear, ask: 'back' }, permission: 'apps.deploy', dock: true },
    { id: 'history', title: 'app.command.history', keywords: 'app.command.historyWords', params: { ...clear, tab: 'history' } },
    { id: 'prepare', title: 'app.command.prepare', keywords: 'app.command.prepareWords', params: { ...clear, ask: 'prepare' }, permission: 'apps.manage' },
  ],
});
