import { KeyRound, KeySquare, Laptop, Lock, MonitorSmartphone, ShieldBan, ShieldCheck, Siren, SquareTerminal, Timer } from 'lucide-react';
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
  opens: { session: () => ({ tab: 'sessions' }), token: () => ({ tab: 'tokens' }), emergency: () => ({ tab: 'emergency' }), policy: () => ({ tab: 'rules' }) },
  commands: [
    { id: 'methods', title: 'app.command.methods', keywords: 'app.command.methodsWords', icon: KeyRound, params: { tab: 'methods' } },
    { id: 'password', title: 'app.command.password', keywords: 'app.command.passwordWords', icon: KeyRound, params: { tab: 'methods', open: 'password' } },
    { id: 'recovery', title: 'app.command.recovery', keywords: 'app.command.recoveryWords', icon: KeyRound, params: { tab: 'methods', open: 'recovery' } },
    { id: 'sessions', title: 'app.command.sessions', keywords: 'app.command.sessionsWords', icon: MonitorSmartphone, params: { tab: 'sessions' }, dock: true },
    { id: 'tokens', title: 'app.command.tokens', keywords: 'app.command.tokensWords', icon: KeySquare, permission: 'tokens.manage', params: { tab: 'tokens', open: 'token' } },
    { id: 'companion', title: 'app.command.companion', keywords: 'app.command.companionWords', icon: SquareTerminal, params: { tab: 'tokens', open: 'companion' } },
    { id: 'devices', title: 'app.command.devices', keywords: 'app.command.devicesWords', icon: Laptop, params: { tab: 'devices' } },
    { id: 'lock', title: 'app.command.lock', keywords: 'app.command.lockWords', icon: Lock, params: { tab: 'lock' } },
    { id: 'rules', title: 'app.command.rules', keywords: 'app.command.rulesWords', icon: Timer, permission: 'access.policy', params: { tab: 'rules' } },
    { id: 'emergency', title: 'app.command.emergency', keywords: 'app.command.emergencyWords', icon: Siren, permission: 'access.emergency', params: { tab: 'emergency' } },
    { id: 'blocks', title: 'app.command.blocks', keywords: 'app.command.blocksWords', icon: ShieldBan, permission: 'access.policy', params: { tab: 'blocks' } },
  ],
});
