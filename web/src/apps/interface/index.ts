import { Braces } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'interface', module: 'API', title: 'app.title', icon: Braces, group: 'manage', phone: 'reduced', width: 1080, height: 740, minWidth: 320,
  component: lazy(() => import('./App.tsx')),
  // { function: 'services.restart' } opens one function, { tab: 'uses' } shows who uses what ends.
  opens: { function: (o) => ({ tab: 'functions', function: o.id }) },
  commands: [
    { id: 'functions', title: 'app.command.functions', keywords: 'app.command.functionsWords', params: { tab: 'functions', function: undefined } },
    { id: 'recent', title: 'app.command.recent', keywords: 'app.command.recentWords', params: { tab: 'recent' } },
    { id: 'uses', title: 'app.command.uses', keywords: 'app.command.usesWords', params: { tab: 'uses' } },
  ],
});
