import { Database } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';

const clear = { db: undefined, file: undefined, tab: undefined, schema: undefined, table: undefined, view: undefined, filters: undefined, sort: undefined, connect: undefined, install: undefined, admit: undefined, query: undefined, restore: undefined, copy: undefined };

export default defineApp({
  id: 'databases', module: 'DBS', title: 'app.title', icon: Database, permission: 'databases.read', group: 'work', phone: 'reduced', many: true, width: 1120, height: 740, minWidth: 320,
  component: lazy(() => import('./App')),
  // { db } opens a database, { db, tab, schema, table } a table in it, { db, tab: 'queries', query } a saved query, { file } a SQLite file on the server, { restore, copy } a database out of a backup, as plans name it.
  opens: { database: (o) => ({ ...clear, db: o.id }), 'database-query': (o) => ({ ...clear, query: o.id }) },
  // { bring } is a file on the server whose rows go into a table of the next database that is opened.
  accepts: [
    { id: 'open', label: 'app.accepts.open', fits: (f) => f.length === 1 && !f[0]!.folder && /\.(sqlite3?|db3?)$/i.test(f[0]!.path), open: (f) => ({ ...clear, file: f[0]!.path }) },
    { id: 'import', label: 'app.accepts.import', permission: 'databases.write', fits: (f) => f.length === 1 && !f[0]!.folder && /\.(csv|tsv|txt|xlsx|jsonl?|sql|dump)(\.gz)?$/i.test(f[0]!.path), open: (f) => ({ ...clear, bring: f[0]!.path }) },
  ],
  commands: [
    { id: 'connect', title: 'app.command.connect', keywords: 'app.command.connectWords', params: { ...clear, connect: true }, permission: 'databases.connect' },
    { id: 'install', title: 'app.command.install', keywords: 'app.command.installWords', params: { ...clear, install: true }, permission: 'databases.create' },
  ],
});
