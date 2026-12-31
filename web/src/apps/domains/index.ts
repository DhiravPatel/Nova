import { Globe } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

const clear = { address: undefined, part: undefined, tab: undefined, connect: undefined, project: undefined, service: undefined, container: undefined, port: undefined };

export default defineApp({
  id: 'domains', module: 'DOM', title: 'app.title', icon: Globe, permission: 'domains.read', group: 'run', phone: 'reduced', width: 1080, height: 740, minWidth: 320,
  component: lazy(() => import('./App')),
  // { address, part? } opens an address, { connect: true, project?, service?, container?, port? } begins a new one with this target, { tab: 'found' | 'certificates' } the other pages.
  opens: { address: (o) => ({ ...clear, address: o.id }) },
  commands: [
    { id: 'connect', title: 'app.command.connect', keywords: 'app.command.connectWords', params: { ...clear, connect: true }, permission: 'domains.manage', dock: true },
    { id: 'found', title: 'app.command.found', keywords: 'app.command.foundWords', params: { ...clear, tab: 'found' } },
    { id: 'authority', title: 'app.command.authority', keywords: 'app.command.authorityWords', params: { ...clear, tab: 'certificates' } },
  ],
});
