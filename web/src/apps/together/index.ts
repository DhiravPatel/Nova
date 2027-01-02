import { UsersRound } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'together', module: 'COL', title: 'app.title', icon: UsersRound, permission: 'signed-in', group: 'work', phone: 'reduced', width: 880, height: 680, minWidth: 320,
  component: lazy(() => import('./App')),
  // { tab, project? } shows a page, { kind, id, name } the comments on one thing, { share } a shell of somebody else, { shell } begins to share this one, { invite: true, project } a guest.
  opens: { share: (o) => ({ tab: 'shells', share: o.id }) },
  commands: [
    { id: 'activity', title: 'app.command.activity', keywords: 'app.command.activityWords', params: { tab: undefined, share: undefined }, permission: 'projects.read' },
    { id: 'share', title: 'app.command.share', keywords: 'app.command.shareWords', params: { tab: 'shells', shell: 'choose', share: undefined }, permission: 'collab.terminal' },
    { id: 'guest', title: 'app.command.guest', keywords: 'app.command.guestWords', params: { tab: 'guests', invite: true, share: undefined }, permission: 'collab.guest' },
  ],
});
