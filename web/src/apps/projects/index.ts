import { FolderKanban } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

export default defineApp({
  id: 'projects', module: 'PRJ', title: 'app.title', icon: FolderKanban, permission: 'projects.read', group: 'work', phone: 'reduced', width: 1040, height: 720, minWidth: 320,
  component: lazy(() => import('./App')),
  // { project, tab? } shows a project, { create: true, template? } and { import: true, folder? } begin a new one, { runtimes: true } shows the installed languages.
  opens: { project: (o) => ({ project: o.id }) },
  commands: [
    { id: 'create', title: 'app.command.create', keywords: 'app.command.createWords', params: { create: true }, permission: 'projects.create' },
    { id: 'import', title: 'app.command.import', keywords: 'app.command.importWords', params: { import: true }, permission: 'projects.create' },
    { id: 'runtimes', title: 'app.command.runtimes', keywords: 'app.command.runtimesWords', params: { runtimes: true } },
  ],
});
