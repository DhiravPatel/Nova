import { CircleHelp } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

/** Takes everything away that an earlier opening has chosen. */
const clear = { tab: undefined, article: undefined, at: undefined, error: undefined, search: undefined, from: undefined, code: undefined };

export default defineApp({
  id: 'help', module: 'HLP', title: 'app.title', icon: CircleHelp, group: 'manage', phone: 'full', width: 860, height: 680, minWidth: 320,
  component: lazy(() => import('./App.tsx')),
  // { article, at? } shows an article, { error, from? } explains a message, { search, from? } searches, with what belongs to the application `from` first.
  opens: { article: (o) => ({ ...clear, article: o.id }) },
  commands: [
    { id: 'search', title: 'app.command.search', keywords: 'app.command.searchWords', params: { ...clear } },
    { id: 'error', title: 'app.command.error', keywords: 'app.command.errorWords', params: { ...clear, tab: 'error' } },
    { id: 'commands', title: 'app.command.commands', keywords: 'app.command.commandsWords', params: { ...clear, tab: 'commands' } },
    { id: 'report', title: 'app.command.report', keywords: 'app.command.reportWords', params: { ...clear, tab: 'report' } },
    { id: 'news', title: 'app.command.news', keywords: 'app.command.newsWords', params: { ...clear, tab: 'news' } },
  ],
});
