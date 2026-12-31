import { KeyRound } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'secrets', module: 'SCR', title: 'app.title', icon: KeyRound, permission: 'secrets.read', group: 'work', phone: 'reduced', width: 980, height: 660, minWidth: 320,
  component: lazy(() => import('./App')),
  // { secret } opens one, { project } shows those of a project, { add: true } and { bring: true } begin something new.
  opens: { secret: (o) => ({ secret: o.id }) },
  commands: [
    { id: 'add', title: 'app.command.add', keywords: 'app.command.addWords', params: { add: true, secret: undefined }, permission: 'secrets.write' },
    { id: 'bring', title: 'app.command.bring', keywords: 'app.command.bringWords', params: { bring: true, secret: undefined }, permission: 'secrets.write' },
  ],
});
