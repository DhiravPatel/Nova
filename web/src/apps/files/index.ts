import { FilePlus, FolderOpen, Search, Trash2 } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';
import { baseOf, parentOf } from './names.ts';

export default defineApp({
  id: 'files',
  module: 'FIL',
  title: 'app.title',
  icon: FolderOpen,
  permission: 'files.read',
  group: 'work',
  phone: 'full',
  many: true,
  width: 1080,
  height: 680,
  component: lazy(() => import('./App')),
  // { path } opens a folder, { path, show } a folder with the preview of one file.
  opens: {
    folder: (o) => ({ path: o.id }),
    file: (o) => ({ path: parentOf(o.id), show: baseOf(o.id) }),
    trash: () => ({ tab: 'trash' }),
  },
  commands: [
    { id: 'new', title: 'app.command.new', keywords: 'app.command.newWords', icon: FilePlus, params: { tab: 'files', dialog: 'new' }, permission: 'files.write' },
    { id: 'search', title: 'app.command.search', keywords: 'app.command.searchWords', icon: Search, params: { tab: undefined, find: true } },
    { id: 'trash', title: 'app.command.trash', keywords: 'app.command.trashWords', icon: Trash2, params: { tab: 'trash' } },
    { id: 'transfers', title: 'app.command.transfers', keywords: 'app.command.transfersWords', params: { tab: 'transfers' } },
  ],
});
