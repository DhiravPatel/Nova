import { AppWindow } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'previews', module: 'PRV', title: 'app.title', icon: AppWindow, permission: 'previews.open', group: 'work', phone: 'reduced', width: 1040, height: 720, minWidth: 320,
  component: lazy(() => import('./App')),
  // { port, path } shows a preview, { project } the ports of a project, { conflict: 3000, project } helps when a port is taken, { search } narrows the list.
  opens: { port: (o) => ({ port: Number(o.id) }) },
  commands: [
    { id: 'ports', title: 'app.command.ports', keywords: 'app.command.portsWords', params: { tab: 'ports', all: true }, permission: 'ports.read' },
    { id: 'border', title: 'app.command.border', keywords: 'app.command.borderWords', params: { tab: 'separation' } },
  ],
});
