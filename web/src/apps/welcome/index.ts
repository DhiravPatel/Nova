import { Cable, ScanSearch, Sprout, Stethoscope } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'welcome',
  module: 'INS',
  title: 'app.title',
  icon: Sprout,
  group: 'manage',
  phone: 'full',
  width: 760,
  height: 680,
  minWidth: 320,
  component: lazy(() => import('./App.tsx')),
  commands: [
    { id: 'start', title: 'app.command.start', keywords: 'app.command.startWords', params: { tab: 'start' } },
    { id: 'found', title: 'app.command.found', keywords: 'app.command.foundWords', icon: ScanSearch, params: { tab: 'found' }, permission: 'server.adopt' },
    { id: 'connection', title: 'app.command.connection', keywords: 'app.command.connectionWords', icon: Cable, params: { tab: 'connection' } },
    { id: 'doctor', title: 'app.command.doctor', keywords: 'app.command.doctorWords', icon: Stethoscope, params: { tab: 'doctor' } },
  ],
});
