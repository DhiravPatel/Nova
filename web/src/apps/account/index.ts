import { KeyRound, MonitorSmartphone, ShieldBan, ShieldCheck, Users } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'account',
  module: 'IAM',
  title: 'app.title',
  icon: ShieldCheck,
  group: 'manage',
  phone: 'full',
  width: 860,
  height: 680,
  minWidth: 320,
  component: lazy(() => import('./App.tsx')),
  opens: { session: () => ({ tab: 'sessions' }), person: () => ({ tab: 'people' }) },
  commands: [
    { id: 'methods', title: 'app.command.methods', keywords: 'app.command.methodsWords', icon: KeyRound, params: { tab: 'methods' } },
    { id: 'password', title: 'app.command.password', keywords: 'app.command.passwordWords', icon: KeyRound, params: { tab: 'methods', open: 'password' } },
    { id: 'recovery', title: 'app.command.recovery', keywords: 'app.command.recoveryWords', icon: KeyRound, params: { tab: 'methods', open: 'recovery' } },
    { id: 'sessions', title: 'app.command.sessions', keywords: 'app.command.sessionsWords', icon: MonitorSmartphone, params: { tab: 'sessions' }, dock: true },
    { id: 'people', title: 'app.command.people', keywords: 'app.command.peopleWords', icon: Users, permission: 'people.manage', params: { tab: 'people' } },
    { id: 'blocks', title: 'app.command.blocks', keywords: 'app.command.blocksWords', icon: ShieldBan, permission: 'access.policy', params: { tab: 'blocks' } },
  ],
});
