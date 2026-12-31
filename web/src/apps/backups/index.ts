import { DatabaseBackup } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

const clear = { start: undefined, copy: undefined, file: undefined, plan: undefined, project: undefined };

export default defineApp({
  id: 'backups', module: 'BKP', title: 'app.title', icon: DatabaseBackup, permission: 'backups.read', group: 'manage', phone: 'reduced', width: 1000, height: 700, minWidth: 320,
  component: lazy(() => import('./App')),
  // { plan } opens a plan, { tab: 'copies', plan | project } its copies, { copy } one of them, { file } the earlier states of a path on the server.
  opens: { 'backup-plan': (o) => ({ ...clear, tab: undefined, plan: o.id }), 'backup-copy': (o) => ({ ...clear, copy: o.id }), 'backup-target': () => ({ ...clear, tab: 'places' }), 'backup-key': () => ({ ...clear, tab: 'places' }) },
  commands: [
    { id: 'now', title: 'app.command.now', keywords: 'app.command.nowWords', params: { ...clear, tab: undefined, now: true }, permission: 'backups.run' },
    { id: 'restore', title: 'app.command.restore', keywords: 'app.command.restoreWords', params: { ...clear, tab: 'copies' } },
    { id: 'plan', title: 'app.command.plan', keywords: 'app.command.planWords', params: { ...clear, tab: undefined, start: true }, permission: 'backups.manage' },
  ],
});
