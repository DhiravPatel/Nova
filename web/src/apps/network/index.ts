import { Network } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

const clear = { tab: undefined, target: undefined, port: undefined, from: undefined, container: undefined, project: undefined, group: undefined, search: undefined };

export default defineApp({
  id: 'network', module: 'NET', title: 'app.title', icon: Network, permission: 'network.read', group: 'manage', phone: 'reduced', width: 980, height: 720, minWidth: 320,
  component: lazy(() => import('./App')),
  // { tab: 'test', target, port?, from?: 'container' | 'project', container?, project? } fills in a test and does not begin it, { tab: 'talks', search } looks for connections.
  commands: [
    { id: 'addresses', title: 'app.command.addresses', keywords: 'app.command.addressesWords', params: { ...clear, tab: 'addresses' } },
    { id: 'test', title: 'app.command.test', keywords: 'app.command.testWords', params: { ...clear, tab: 'test' }, permission: 'network.diagnose' },
    { id: 'talks', title: 'app.command.talks', keywords: 'app.command.talksWords', params: { ...clear, tab: 'talks' } },
  ],
});
