import { Settings } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'settings', module: 'SET', title: 'app.title', icon: Settings, group: 'manage', phone: 'full', width: 940, height: 680, minWidth: 320,
  component: lazy(() => import('./App')),
  // { key } shows and marks one setting, { group } a group, { search } looks for words.
  opens: { setting: (o) => ({ key: o.id }) },
  commands: [
    { id: 'look', title: 'app.command.look', keywords: 'app.command.lookWords', params: { group: 'look' } },
    { id: 'region', title: 'app.command.region', keywords: 'app.command.regionWords', params: { group: 'region' } },
    { id: 'modules', title: 'app.command.modules', keywords: 'app.command.modulesWords', params: { group: 'modules' }, permission: 'server.modules' },
    { id: 'signin', title: 'app.command.signin', keywords: 'app.command.signinWords', params: { group: 'server.IAM' }, permission: 'server.settings' },
    { id: 'memory', title: 'app.command.memory', keywords: 'app.command.memoryWords', params: { group: 'memory' }, permission: 'server.settings' },
    { id: 'records', title: 'app.command.records', keywords: 'app.command.recordsWords', params: { group: 'records' }, permission: 'server.settings' },
    { id: 'privacy', title: 'app.command.privacy', keywords: 'app.command.privacyWords', params: { group: 'privacy' }, permission: 'server.settings' },
    { id: 'history', title: 'app.command.history', keywords: 'app.command.historyWords', params: { group: 'history' } },
    { id: 'back', title: 'app.command.back', keywords: 'app.command.backWords', params: { group: 'back' } },
  ],
});
