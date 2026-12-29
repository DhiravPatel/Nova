# NOVA interface
```sh
npm ci
npm run dev:mock   # without a server: http://127.0.0.1:5199, invented data, demo application
npm run dev        # against `nova dev` on http://127.0.0.1:8443 (NOVA_SERVER=… for another address)
npm run check      # types, lint and unit tests side by side
npm run test:e2e   # Playwright with the mock; NOVA_E2E_PORT=5301 for an own server
npm run build && npm run size
```
An application uses `@/sdk`, `@/ui`, `@/i18n`, `react` and icons from `lucide-react`. Nothing else: no inner files of these
folders, no other application, no own buttons, tables or dialogs. ESLint enforces this. Exact types: `src/sdk/index.ts`, `src/ui/index.ts`.

## An application in four files
`src/apps/notes/index.ts` is found by itself. Keep it small, it is part of the first load.
```ts
import { StickyNote } from 'lucide-react';
import { defineApp, lazy } from '@/sdk';
export default defineApp({
  id: 'notes',                 // name of the folder
  module: 'NTS',               // code in the specification; useT('nts') finds the texts
  title: 'app.title',
  icon: StickyNote,
  permission: 'notes.read',    // without it the application does not exist for the person
  group: 'work',               // work | run | watch | manage
  phone: 'full',               // full | reduced | none
  component: lazy(() => import('./App')),
  opens: { note: (o) => ({ note: o.id }) },   // links from search, jobs and messages
  commands: [{ id: 'new', title: 'app.command.new', keywords: 'app.command.newWords', params: { create: true }, permission: 'notes.edit' }],
});
```
`src/apps/notes/en.json`: only `app` belongs to the first load.
```json
{
  "app": { "title": "Notes", "command": { "new": "Create note", "newWords": "write, text, memo" } },
  "name": "Name", "size": "Size", "changed": "Changed", "create": "Create note", "search": "Search notes",
  "count": "{count, plural, one {# note} other {# notes}}",
  "delete": "Delete note", "deleted": "{name} is in the trash.",
  "empty": { "title": "Notes keep what you want to remember about this server.", "body": "Only you can read them." }
}
```
`src/apps/notes/App.tsx`
```tsx
import { Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useWindow, useWish } from '@/sdk';
import { Button, Dialog, Field, Form, Page, SearchInput, Table, TextInput, Time, Toolbar, View, type Column } from '@/ui';
interface Note { id: string; name: string; size: number; changedAt: string }

export default function Notes() {
  const t = useT('nts');
  const { params, setParams } = useWindow();          // part of the address and of the stored layout
  const search = String(params.search ?? '');
  const notes = useWish<Note[]>('notes.list', { search }, { on: 'note.*', keep: true });
  const trash = useAction<{ id: string; name: string }, { trashId: string }>('notes.trash', {
    done: (_, n) => t('deleted', { name: n.name }),
    undo: (out) => ({ action: 'notes.restore', input: out }),
  });
  const columns: Column<Note>[] = [
    { id: 'name', header: t('name'), value: (n) => n.name },
    { id: 'size', header: t('size'), value: (n) => n.size, cell: (n) => format.bytes(n.size), align: 'end', width: 110 },
    { id: 'changed', header: t('changed'), value: (n) => n.changedAt, cell: (n) => <Time at={n.changedAt} />, width: 160 },
  ];
  return (
    <Page toolbar={
        <Toolbar label={t('app.title')}>
          <SearchInput label={t('search')} value={search} onChange={(v) => setParams({ search: v }, { replace: true })} />
          <Toolbar.Space />
          {can('notes.edit') && <Button icon={Plus} variant="primary" onClick={() => setParams({ create: true })}>{t('create')}</Button>}
        </Toolbar>}>
      <View state={notes} isEmpty={(l) => l.length === 0} search={{ text: search, clear: () => setParams({ search: '' }) }}
        empty={{ title: t('empty.title'), body: t('empty.body'), action: { label: t('create'), run: () => setParams({ create: true }) } }}>
        {(list) => (
          <Table label={t('app.title')} rows={list} rowKey={(n) => n.id} columns={columns} summary={t('count', { count: list.length })}
            onOpen={(n) => setParams({ note: n.id })}
            menu={([n]) => [{ label: t('delete'), icon: Trash2, danger: true, run: () => trash.run(n!) }]} />
        )}
      </View>
      {params.create === true && <Create onClose={() => setParams({ create: undefined }, { replace: true })} />}
    </Page>
  );
}

function Create({ onClose }: { onClose: () => void }) {
  const t = useT('nts');
  const [name, setName] = useState('');
  const create = useAction<{ name: string }>('notes.create', { faults: 'inline', onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('create')}>
      <Form fault={create.fault} busy={create.busy} submit={t('create')} onCancel={onClose} onSubmit={() => create.run({ name })}>
        <Field label={t('name')} required error={create.fault?.data?.field === 'name' ? create.fault.message : undefined}>
          <TextInput value={name} onChange={setName} autoFocus />
        </Field>
      </Form>
    </Dialog>
  );
}
```
`src/apps/notes/mock.ts` (optional) answers in mock mode and in tests, and is never part of the product:
```ts
import { defineMock } from '@/mock';
export default defineMock(({ handle }) => handle('notes.list', () => [{ id: '1', name: 'Hello', size: 120, changedAt: new Date().toISOString() }]));
```
Tests: `import { renderApp, mock } from '@/testing'`; see `src/mock/apps/demo/demo.test.tsx`.

## `@/sdk`

| Function | Purpose |
|---|---|
| `useWish(action, input, { on, everyMs, enabled, keep })` | Cached read → `{ data, fault, loading, refreshing, old, updatedAt, retry, set }`. Hand it to `<View state>`. |
| `useAction(action, { done, undo, ask, invalidate, onDone, faults })` | Change → `{ run, busy, fault, clear }`. `run` never throws. `ask` supplies the words when the server demands a confirmation; do not ask beforehand yourself. |
| `wish(action, input, opts)` | One wish outside of components. Throws `NovaFault`; `isCancelled(e)` if the person said no. |
| `useStream(name, input, onMessage, { shared, whenHidden, onGap, enabled })` | Pauses in hidden windows, continues after the last number → `{ status, fault, send, paused, setPaused, retry }` |
| `openChannel(stream, input \| () => input, { onBytes, onMessage, onOpen, onEnd })` | Bytes for terminals → `{ write, send, close }`. The function is asked again after a break. |
| `useEvent('container.*', fn)` | Events of the server; can arrive twice. |
| `openApp(id, params, { newWindow })`, `openObject(ref)`, `canOpenObject(ref)`, `pinObject(ref)` | Links between applications. |
| `notify({ text, tone, action, undo })`, `notifyFault(e)`, `ask({ title, body, verb, keep, losses })` | Messages at the edge; one question (`'yes' \| 'other' \| 'no'`). |
| `useMe()`, `can(p)`, `useCan(p)` | Person, rights, server. Hide what is not allowed; the server decides anyway. |
| `useWindow()` | `{ params, setParams, setTitle, setUnsaved, visible, active, phone, close }` |
| `useUnsaved({ name, save } \| null)`, `useDraft(key, initial)`, `drafts` | Unsaved text blocks closing; drafts survive a reload. No secrets in drafts. |
| `useShortcut('mod+s', label, fn)` | Works in the active window and appears in the list behind `?`. |
| `useJob(id)`, `isOver(job)` | Progress of a job that an action returned. |
| `upload(action, input, blob, { onProgress, signal })`, `download(action, input)`, `downloadUrl` | Files. |
| `format.bytes/number/percent/duration/ago/date/time/dateTime/exact/rate/list` | Words for values. |

`CONFIRM`, `IDENTITY`, `SIGNED-OUT` and a lost connection are handled here. Applications never see them.

## `@/ui`
- **Frame:** `Page` (toolbar, footer, padding), `Toolbar` (`.Space`, `.Group`), `Split` (keyboard-resizable), `Section`, `Card`, `Tabs`, `Disclosure`, `Breadcrumbs`
- **States:** `View` draws all nine. It needs `state`, and knows loading, error, no permission and old by itself; you add `empty`, `search`, `partial`, `tooMuch`, `skeleton`. For streams pass `streamState(stream, data)`. `Notice`, `FaultNotice`, `Empty`, `Skeleton`, `Progress`, `JobProgress`, `Meter`
- **Lists:** `Table` (virtual, sorting, selection, keyboard, copy and save, list on narrow windows), `Tree`, `List`, `KeyValue`
- **Forms:** `Form`, `Field`, `TextInput`, `PasswordInput`, `NumberInput`, `TextArea`, `Select`, `Combobox`, `Checkbox`, `Switch`, `Choice` (cards), `Segmented`, `SearchInput`, `FileButton`
- **Actions:** `Button`, `IconButton`, `LinkButton`, `Menu`, `ContextMenu`, `CopyButton`
- **Layers:** `Dialog`, `Popover`, `Tooltip`
- **Values:** `State` (symbol, word, colour), `Badge`, `Count`, `Time`, `Bytes`, `Code`, `CodeBlock`, `Keys`, `Graph`, `Sparkline`

Layout inside an application uses Tailwind with NOVA's values: distances `1 2 3 4 6 8 12` (4–48 px), text `text-small` (13) `text-base` (14) `text-read` (16) `text-title` `text-large`,
colours `bg-ground bg-panel bg-raised bg-sunken border-line text-ink text-soft text-accent text-success text-warning text-danger text-info`, `font-mono`.
Use container queries (`@md:`), never the width of the screen: a window is narrower than the desktop. `useWindow().phone` tells about touch.

A building block is missing? Add it to `src/ui` with a test and name it in your report.

## Rules that reviews check
All visible text comes from `en.json`, as whole sentences. Buttons are verbs with an object. Undo instead of a question; questions name what stops.
First column identifies, second shows the state, last holds the actions. It works at 320 px, by keyboard, in all three themes. Names from the server are shown as text.

## Inside
`src/shell` desktop · `src/gate` sign-in slot: `GateProps` in `gate/index.tsx`; after the cookie is set call `completeSignIn()` · `src/gate/identity.tsx` identity check ·
`src/mock` invented server (only `--mode mock` and tests) · server side of the desktop: `docs/web-server-shapes.md`.
