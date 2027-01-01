import { CircleHelp, KeyRound, ShieldQuestion, UserPlus, Users } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

/** Parameters that lead somewhere else; an opened object forgets them. */
const clear = { person: undefined, invite: undefined, view: undefined, leave: undefined, search: undefined };

export default defineApp({
  id: 'people',
  module: 'PRM',
  title: 'app.title',
  icon: Users,
  group: 'manage',
  phone: 'full',
  width: 920,
  height: 680,
  minWidth: 320,
  component: lazy(() => import('./App.tsx')),
  opens: {
    person: (o) => ({ ...clear, tab: undefined, person: o.id }),
    request: () => ({ ...clear, tab: 'requests' }),
    invitation: () => ({ ...clear, tab: 'people', view: 'invitations' }),
    ownership: () => ({ ...clear, tab: 'ownership' }),
  },
  commands: [
    { id: 'people', title: 'app.command.people', keywords: 'app.command.peopleWords', icon: Users, permission: 'people.manage', params: { ...clear, tab: 'people' } },
    { id: 'invite', title: 'app.command.invite', keywords: 'app.command.inviteWords', icon: UserPlus, permission: 'people.manage', params: { ...clear, tab: 'people', invite: true } },
    { id: 'access', title: 'app.command.access', keywords: 'app.command.accessWords', icon: KeyRound, params: { ...clear, tab: 'access' } },
    { id: 'requests', title: 'app.command.requests', keywords: 'app.command.requestsWords', icon: ShieldQuestion, params: { ...clear, tab: 'requests' }, dock: true },
    { id: 'roles', title: 'app.command.roles', keywords: 'app.command.rolesWords', icon: CircleHelp, params: { ...clear, tab: 'roles' } },
  ],
});
