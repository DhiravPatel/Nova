import { FlaskConical, Play } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

/** Shows every building block with invented data. Exists only in mock mode. */
export default defineApp({
  id: 'demo',
  module: 'DEM',
  title: 'app.title',
  icon: FlaskConical,
  group: 'work',
  phone: 'full',
  many: true,
  width: 900,
  height: 600,
  minWidth: 360,
  component: lazy(() => import('./App.tsx')),
  opens: { service: (o) => ({ tab: 'services', service: o.id }) },
  commands: [
    { id: 'forms', title: 'app.command.forms', keywords: 'app.command.formsWords', params: { tab: 'forms' } },
    { id: 'job', title: 'app.command.job', icon: Play, params: { tab: 'live', start: true }, dock: true },
  ],
});
