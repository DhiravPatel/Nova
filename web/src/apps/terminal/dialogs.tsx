import { Eye, OctagonX, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { clipboardPrograms, readerMode, shellName, type ShellInfo, type TerminalChoices, type TerminalPrefs } from '@/shared/terminal';
import { Button, Checkbox, Dialog, Field, Form, List, NumberInput, SearchInput, Select, State, Switch, Table, TextInput, Time, View, type Column } from '@/ui';
import type { Saved } from './layout.ts';

export interface Arrangement { name: string; tabs: Saved[] }

/** All shells of the person, attached or not. */
export function Shells({ home, here, onShow, onClose }: { home?: string; here: string[]; onShow: (id: string) => void; onClose: () => void }) {
  const t = useT('trm');
  const [search, setSearch] = useState('');
  const list = useWish<{ shells: ShellInfo[]; limit: number }>('terminal.list', {}, { on: 'terminal.*', everyMs: 5000, keep: true });
  const end = useAction<{ id: string; name: string }, ShellInfo>('terminal.end', {
    invalidate: 'terminal.list',
    done: (_, i) => t('list.endedNow', { name: i.name }),
    ask: (i) => ({ title: t('list.endTitle', { name: i.name }), body: t('list.endBody'), verb: t('list.end'), keep: t('list.keep') }),
  });
  const name = (i: ShellInfo) => shellName(i, home);
  const state = (i: ShellInfo) => (i.state === 'ended' ? t('list.ended') : i.busy ? t('list.busy') : i.endsAt ? t('list.closing') : t('list.idle'));
  const columns: Column<ShellInfo>[] = [
    { id: 'name', header: t('list.name'), value: name },
    { id: 'state', header: t('list.state'), value: state, cell: (i) => <State tone={i.state === 'ended' ? 'neutral' : i.overdue ? 'warning' : 'success'}>{i.overdue ? t('list.overdue') : state(i)}</State>, width: 170 },
    { id: 'views', header: t('list.views'), value: (i) => i.viewers, align: 'end', width: 80, hideBelow: 620 },
    { id: 'started', header: t('list.started'), value: (i) => i.startedAt, cell: (i) => <Time at={i.startedAt} />, width: 130 },
    { id: 'size', header: t('list.size'), value: (i) => `${i.cols} × ${i.rows}`, width: 90, hideBelow: 700 },
  ];
  const words = search.trim().toLowerCase();
  return (
    <Dialog open onClose={onClose} size="large" title={t('list.title')} description={t('list.about')}>
      <div className="flex h-[50dvh] flex-col gap-3">
        <SearchInput label={t('list.search')} value={search} onChange={setSearch} />
        <div className="min-h-0 flex-1">
          <View state={list} isEmpty={(l) => !l.shells.some((i) => fits(i, words, name))} search={words ? { text: search, clear: () => setSearch('') } : undefined} empty={{ title: t('list.none'), body: t('list.noneBody') }}>
            {(l) => {
              // Shells that ended stay readable for a day; the oldest comes first, because the limit is about them.
              const rows = l.shells.filter((i) => fits(i, words, name)).sort((a, b) => a.state.localeCompare(b.state) * -1 || a.startedAt.localeCompare(b.startedAt));
              return (
                <Table label={t('list.title')} rows={rows} rowKey={(i) => i.id} columns={columns} fileName={false} onOpen={(i) => onShow(i.id)}
                  summary={t('list.count', { count: l.shells.filter((i) => i.state === 'running').length, limit: l.limit })}
                  menu={([i]) => [
                    { label: here.includes(i!.id) ? t('list.go') : t('list.show'), icon: Eye, run: () => onShow(i!.id) },
                    ...(i!.state === 'running' ? [{ label: t('list.end'), icon: OctagonX, danger: true, run: () => end.run({ id: i!.id, name: name(i!) }) }] : []),
                  ]} />
              );
            }}
          </View>
        </div>
      </div>
    </Dialog>
  );
}
const fits = (i: ShellInfo, words: string, name: (i: ShellInfo) => string) => !words || `${name(i)} ${i.folder} ${i.program}`.toLowerCase().includes(words);

export function OpenDialog({ choices, folder, onOpen, onClose }: { choices?: TerminalChoices; folder?: string; onOpen: (o: { folder?: string; shell?: string; plain?: boolean }) => Promise<void>; onClose: () => void }) {
  const t = useT('trm');
  const [f, setF] = useState(folder ?? choices?.home ?? '');
  const [shell, setShell] = useState(choices?.shell ?? '');
  const [plain, setPlain] = useState(false);
  const [busy, setBusy] = useState(false);
  return (
    <Dialog open onClose={onClose} title={t('open.title')}>
      <Form submit={t('open.verb')} busy={busy} onCancel={onClose} onSubmit={async () => {
        setBusy(true);
        await onOpen({ folder: f.trim() || undefined, shell: shell || undefined, plain });
        setBusy(false);
      }}>
        <Field label={t('open.folder')} hint={t('open.folderHint')}><TextInput mono value={f} onChange={setF} autoFocus /></Field>
        {choices && choices.shells.length > 1 && (
          <Field label={t('open.shell')} required><Select value={shell} onChange={setShell} options={choices.shells.map((s) => ({ value: s, label: s, hint: s === choices.shell ? t('open.own') : undefined }))} /></Field>
        )}
        <Checkbox checked={plain} onChange={setPlain} label={t('open.plain')} hint={t('open.plainHint')} />
      </Form>
    </Dialog>
  );
}

export function Rename({ info, onDone, onClose }: { info: ShellInfo; onDone: (i: ShellInfo) => void; onClose: () => void }) {
  const t = useT('trm');
  const [name, setName] = useState(info.name ?? '');
  const save = useAction<{ id: string; name: string }, ShellInfo>('terminal.rename', { faults: 'inline', onDone: (i) => { onDone(i); onClose(); } });
  return (
    <Dialog open onClose={onClose} size="small" title={t('rename.title')}>
      <Form submit={t('rename.verb')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ id: info.id, name: name.trim() })}>
        <Field label={t('rename.name')} hint={t('rename.hint')}><TextInput value={name} onChange={setName} maxLength={60} autoFocus /></Field>
      </Form>
    </Dialog>
  );
}

export function Settings({ prefs, onPrefs, onClose }: { prefs: TerminalPrefs; onPrefs: (p: TerminalPrefs) => void; onClose: () => void }) {
  const t = useT('trm');
  const set = useAction<Partial<TerminalPrefs>, TerminalPrefs>('terminal.setPrefs', { onDone: onPrefs });
  const [reader, setReader] = useState(readerMode.get);
  const [programs, setPrograms] = useState(clipboardPrograms.list);
  return (
    <Dialog open onClose={onClose} title={t('settings.title')} description={t('settings.about')}>
      <div className="flex flex-col gap-4">
        <Field label={t('settings.ask')} hint={t('settings.askHint')} required>
          <Select value={prefs.askBeforePasting} onChange={(v) => void set.run({ askBeforePasting: v })}
            options={[{ value: 'several-lines', label: t('settings.askLines') }, { value: 'always', label: t('settings.askAlways') }, { value: 'never', label: t('settings.askNever') }]} />
        </Field>
        <Field label={t('settings.size')} required><NumberInput value={prefs.fontSize} min={8} max={32} unit={t('settings.pixels')} onChange={(v) => v !== null && v >= 8 && v <= 32 && void set.run({ fontSize: v })} /></Field>
        <Switch checked={prefs.copyOnSelect} onChange={(v) => void set.run({ copyOnSelect: v })} label={t('settings.copy')} />
        <Switch checked={reader} onChange={(v) => { readerMode.set(v); setReader(v); }} label={t('settings.reader')} hint={t('settings.readerHint')} />
        {programs.length > 0 && (
          <div>
            <h3 className="font-semibold">{t('settings.clip')}</h3>
            <List label={t('settings.clip')} items={programs} itemKey={(p) => p} render={(p) => (
              <span className="flex items-center gap-2"><span className="flex-1">{p}</span>
                <Button small onClick={() => { const l = programs.filter((x) => x !== p); clipboardPrograms.set(l); setPrograms(l); }}>{t('settings.clipStop')}</Button></span>
            )} />
          </div>
        )}
      </div>
    </Dialog>
  );
}

export function SaveArrangement({ tabs, onClose }: { tabs: Saved[]; onClose: () => void }) {
  const t = useT('trm');
  const [name, setName] = useState('');
  const save = useAction<Arrangement>('terminal.arrangement.save', { faults: 'inline', done: (_, a) => t('arrange.saved', { name: a.name }), invalidate: 'terminal.arrangements', onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('arrange.save')} description={t('arrange.about')}>
      <Form submit={t('arrange.verb')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ name: name.trim(), tabs })}>
        <Field label={t('arrange.name')} required><TextInput value={name} onChange={setName} maxLength={60} autoFocus /></Field>
      </Form>
    </Dialog>
  );
}

export function Arrangements({ onOpen, onClose }: { onOpen: (a: Arrangement) => void; onClose: () => void }) {
  const t = useT('trm');
  const list = useWish<Arrangement[]>('terminal.arrangements', {});
  const remove = useAction<{ name: string }, Arrangement>('terminal.arrangement.remove', {
    invalidate: 'terminal.arrangements', done: (a) => t('arrange.removed', { name: a.name }), undo: (a) => ({ action: 'terminal.arrangement.save', input: a }),
  });
  return (
    <Dialog open onClose={onClose} title={t('arrange.title')}>
      <View state={list} isEmpty={(l) => !l.length} empty={{ title: t('arrange.none'), body: t('arrange.noneBody') }}>
        {(l) => (
          <List label={t('arrange.title')} items={l} itemKey={(a) => a.name} render={(a) => (
            <span className="flex flex-wrap items-center gap-2">
              <span className="min-w-0 flex-1 truncate">{a.name}</span>
              <Button small onClick={() => onOpen(a)}>{t('arrange.open')}</Button>
              <Button small icon={Trash2} onClick={() => void remove.run({ name: a.name })}>{t('arrange.remove')}</Button>
            </span>
          )} />
        )}
      </View>
    </Dialog>
  );
}
