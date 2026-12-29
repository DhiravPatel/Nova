import { CircleArrowUp } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'updates', module: 'UPD', title: 'app.title', icon: CircleArrowUp, permission: 'server.update', group: 'manage', phone: 'full', width: 720, height: 640, minWidth: 320,
  component: lazy(() => import('./App.tsx')),
  opens: { version: () => ({}), notice: (o) => ({ notice: o.id }) },
  commands: [
    { id: 'check', title: 'app.command.check', keywords: 'app.command.checkWords', params: { check: true } },
  ],
});
