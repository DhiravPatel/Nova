import { Cog, Eye, OctagonX, ScanEye as Eyes, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { ask, can, invalidate, isCancelled, notify, notifyFault, openApp, toFault, useAction, useCan, useWish, wish, type Ask } from '@/sdk';
import { clipboardPrograms, filesIn, readerMode, shellName, type ShellInfo, type TerminalChoices, type TerminalPrefs } from '@/shared/terminal';
import { Badge, Button, Bytes, Checkbox, Dialog, Field, Form, List, NumberInput, SearchInput, Segmented, Select, State, Switch, Table, TextInput, Time, View, type Column } from '@/ui';
import type { Saved } from './layout.ts';

export interface Arrangement { name: string; tabs: Saved[] }

interface Fact { id: string; account: string; program: string; busy: boolean; raised: boolean; remote: boolean; startedAt: string; activeAt: string; viewers: number; memory: number }
interface Others { people: { id: string; name: string; state: string; shells: Fact[]; silent?: boolean }[] }

/** Editors can hold text that exists nowhere else. */
const EDITORS = new Set(['vim', 'vi', 'nvim', 'nano', 'emacs', 'micro', 'hx', 'joe', 'mcedit', 'ne']);

/** Ends shells politely first. Force is offered only for one that did not stop within ten seconds (TRM-16). */
function useEnd(action: 'terminal.end' | 'terminal.endOther') {
  const t = useT('trm');
  const [busy, setBusy] = useState(false);
  return {
    busy,
    async run(l: { id: string; name: string; program: string; busy: boolean; person?: string }[]) {
      const one = l[0]!;
      const unsaved = l.filter((i) => i.busy && EDITORS.has(i.program)).map((i) => i.program);
      const words: Ask = {
        title: l.length > 1 ? t('list.endMany', { count: l.length }) : t('list.endTitle', { name: one.name }),
        body: [l.length > 1 ? t('list.endNames', { names: l.map((i) => i.name).join(', ') }) : '', t('list.endBody'), unsaved.length ? t('list.unsaved', { program: [...new Set(unsaved)].join(', ') }) : ''].filter(Boolean).join(' '),
        verb: l.length > 1 ? t('list.endChosen') : t('list.end'), keep: t('list.keep'),
      };
      // The server asks about each one; the person has already seen all names in one question.
      if (l.length > 1 && (await ask(words)) !== 'yes') return;
      setBusy(true);
      let ended = 0;
      for (const i of l) {
        const input = { id: i.id, name: i.name, ...(i.person ? { person: i.person } : {}) };
        try {
          await wish(action, { ...input, how: 'politely' }, { ask: words, ...(l.length > 1 ? { confirm: { object: i.name } } : {}) });
          ended++;
        } catch (e) {
          const f = toFault(e);
          if (isCancelled(f)) break;
          if (f.code !== 'TRM-16-E1') {
            notifyFault(f);
            continue;
          }
          try {
            await wish(action, { ...input, how: 'now' }, { ask: { title: t('list.forceTitle', { name: i.name }), body: `${f.message} ${t('list.forceBody')}`, verb: t('list.force'), keep: t('list.keep'), danger: true } });
            ended++;
          } catch (x) {
            if (!isCancelled(x)) notifyFault(x);
          }
        }
      }
      setBusy(false);
      invalidate(['terminal.list', 'terminal.everyone']);
      if (ended) notify({ tone: 'success', text: l.length > 1 ? t('list.endedMany', { count: ended }) : t('list.endedNow', { name: one.name }) });
    },
  };
}

/** All shells of the person, attached or not, and for administrators facts about those of others. */
export function Shells({ home, here, onShow, onClose }: { home?: string; here: string[]; onShow: (id: string, how?: 'take' | 'watch') => void; onClose: () => void }) {
  const t = useT('trm');
  const [of, setOf] = useState<'mine' | 'all'>('mine');
  const manage = useCan('people.manage');
  return (
    <Dialog open onClose={onClose} size="large" title={t('list.title')} description={t('list.about')}>
      <div className="flex h-[60dvh] flex-col gap-3">
        {manage && <Segmented<'mine' | 'all'> label={t('list.of')} value={of} onChange={setOf} options={[{ value: 'mine', label: t('list.mine') }, { value: 'all', label: t('list.others') }]} />}
        {of === 'mine' ? <Mine home={home} here={here} onShow={onShow} /> : <Everyone />}
      </div>
    </Dialog>
  );
}

function Mine({ home, here, onShow }: { home?: string; here: string[]; onShow: (id: string, how?: 'take' | 'watch') => void }) {
  const t = useT('trm');
  const [search, setSearch] = useState('');
  const [chosen, setChosen] = useState<string[]>([]);
  const list = useWish<{ shells: ShellInfo[]; limit: number }>('terminal.list', {}, { on: 'terminal.*', everyMs: 5000, keep: true });
  const end = useEnd('terminal.end');
  const name = (i: ShellInfo) => shellName(i, home);
  const state = (i: ShellInfo) => (i.state === 'ended' ? t('list.ended') : i.busy ? t('list.busy') : i.endsAt ? t('list.closing') : t('list.idle'));
  const columns: Column<ShellInfo>[] = [
    { id: 'name', header: t('list.name'), value: name, cell: (i) => <span className="flex items-center gap-2"><span className="truncate">{name(i)}</span>{i.raised && <Badge tone="danger">{t('root.badge')}</Badge>}{i.remote && <Badge tone="info">{i.remote}</Badge>}</span> },
    { id: 'state', header: t('list.state'), value: state, cell: (i) => <State tone={i.state === 'ended' ? 'neutral' : i.overdue ? 'warning' : 'success'}>{i.overdue ? t('list.overdue') : state(i)}</State>, width: 170 },
    { id: 'memory', header: t('list.memory'), value: (i) => i.memory ?? 0, cell: (i) => (i.memory ? <Bytes value={i.memory} binary /> : '–'), align: 'end', width: 100, hideBelow: 620 },
    { id: 'views', header: t('list.views'), value: (i) => i.viewers, align: 'end', width: 80, hideBelow: 700 },
    { id: 'active', header: t('list.active'), value: (i) => i.activeAt, cell: (i) => <Time at={i.activeAt} />, width: 130 },
    { id: 'started', header: t('list.started'), value: (i) => i.startedAt, cell: (i) => <Time at={i.startedAt} />, width: 130, hideBelow: 760 },
  ];
  const words = search.trim().toLowerCase();
  const open = (i: ShellInfo) => onShow(i.id, here.includes(i.id) || !i.viewers ? undefined : 'take');
  const of = (i: ShellInfo) => ({ id: i.id, name: name(i), program: i.program, busy: i.busy });
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        <SearchInput label={t('list.search')} value={search} onChange={setSearch} />
        <span className="flex-1" />
        {chosen.length > 0 && <Button icon={OctagonX} busy={end.busy} onClick={() => { const l = (list.data?.shells ?? []).filter((i) => chosen.includes(i.id) && i.state === 'running'); if (l.length) void end.run(l.map(of)); }}>{t('list.endChosen')}</Button>}
      </div>
      <div className="min-h-0 flex-1">
        <View state={list} isEmpty={(l) => !l.shells.some((i) => fits(i, words, name))} search={words ? { text: search, clear: () => setSearch('') } : undefined} empty={{ title: t('list.none'), body: t('list.noneBody') }}>
          {(l) => {
            // The one that nobody has touched for longest comes first; what has ended stays readable for a day.
            const rows = l.shells.filter((i) => fits(i, words, name)).sort((a, b) => a.state.localeCompare(b.state) * -1 || a.activeAt.localeCompare(b.activeAt) || (b.memory ?? 0) - (a.memory ?? 0));
            return (
              <Table label={t('list.title')} rows={rows} rowKey={(i) => i.id} columns={columns} fileName={false} onOpen={open} selectable selection={chosen} onSelection={setChosen}
                summary={t('list.count', { count: l.shells.filter((i) => i.state === 'running').length, limit: l.limit })}
                menu={(some) => {
                  const i = some[0]!;
                  const run = some.filter((x) => x.state === 'running');
                  const away = !here.includes(i.id) && i.viewers > 0 && i.state === 'running';
                  return [
                    ...(some.length > 1 ? [] : away ? [
                      { label: t('list.take'), icon: Eye, run: () => onShow(i.id, 'take') },
                      { label: t('list.watch'), icon: Eyes, run: () => onShow(i.id, 'watch') },
                    ] : [{ label: here.includes(i.id) ? t('list.go') : t('list.show'), icon: Eye, run: () => onShow(i.id) }]),
                    ...(some.length === 1 && i.state === 'running' && i.busy && !i.raised && !i.remote && can('services.create') ? [{ label: t('list.service'), icon: Cog, run: () => void openApp('services', { create: true, command: i.program, dir: i.folder }) }] : []),
                    ...(run.length ? [{ label: run.length > 1 ? t('list.endChosen') : t('list.end'), icon: OctagonX, danger: true, run: () => end.run(run.map(of)) }] : []),
                  ];
                }} />
            );
          }}
        </View>
      </div>
      {chosen.length === 1 && <Preview id={chosen[0]!} name={list.data?.shells.filter((i) => i.id === chosen[0]).map(name)[0] ?? ''} />}
    </>
  );
}

/** The last lines are usually enough to decide. */
function Preview({ id, name }: { id: string; name: string }) {
  const t = useT('trm');
  const tail = useWish<{ lines: string[]; screen: boolean }>('terminal.preview', { id });
  return (
    <section aria-label={t('list.last', { name })} className="h-36 shrink-0 overflow-auto rounded-md border border-line bg-sunken p-2">
      <View state={tail} isEmpty={(x) => !x.lines.some((l) => l.trim())} empty={{ title: t('list.nothingYet') }} skeleton="text">
        {(x) => <pre className="font-mono text-small">{x.lines.join('\n')}</pre>}
      </View>
    </section>
  );
}

/** Numbers and names of programs, never a folder, a name or output. */
function Everyone() {
  const t = useT('trm');
  const list = useWish<Others>('terminal.everyone', {}, { on: 'terminal.*', keep: true });
  const end = useEnd('terminal.endOther');
  type Row = Fact & { person: string; who: string; left: boolean };
  const columns: Column<Row>[] = [
    { id: 'who', header: t('tape.person'), value: (r) => r.who, cell: (r) => <span className="flex items-center gap-2"><span className="truncate">{r.who}</span>{r.left && <Badge tone="warning">{t('list.left')}</Badge>}</span> },
    { id: 'program', header: t('list.program'), value: (r) => r.program, cell: (r) => <span className="flex items-center gap-2"><span className="truncate">{r.program}</span>{r.raised && <Badge tone="danger">{t('root.badge')}</Badge>}</span> },
    { id: 'memory', header: t('list.memory'), value: (r) => r.memory, cell: (r) => <Bytes value={r.memory} binary />, align: 'end', width: 100 },
    { id: 'active', header: t('list.active'), value: (r) => r.activeAt, cell: (r) => <Time at={r.activeAt} />, width: 130, hideBelow: 560 },
  ];
  const silent = (list.data?.people ?? []).filter((p) => p.silent).map((p) => p.name);
  return (
    <div className="min-h-0 flex-1">
      <View state={list} isEmpty={(o) => !o.people.some((p) => p.shells.length)} empty={{ title: t('list.nobody') }} partial={silent.length ? { missing: t('list.silent', { names: silent.join(', ') }), retry: list.retry } : null}>
        {(o) => (
          <Table label={t('list.others')} fileName={false} columns={columns} rowKey={(r) => r.id} rows={o.people.flatMap((p) => p.shells.map((s) => ({ ...s, person: p.id, who: p.name, left: p.state !== 'active' })))}
            menu={([r]) => [{ label: t('list.end'), icon: OctagonX, danger: true, run: () => end.run([{ ...r!, name: r!.program }]) }]} />
        )}
      </View>
    </div>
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

export function Settings({ prefs, history, onPrefs, onClose }: { prefs: TerminalPrefs; history: boolean; onPrefs: (p: TerminalPrefs) => void; onClose: () => void }) {
  const t = useT('trm');
  const set = useAction<Partial<TerminalPrefs>, TerminalPrefs>('terminal.setPrefs', { onDone: onPrefs });
  const remember = useAction<{ on: boolean }>('terminal.history.remember', { invalidate: ['terminal.choices', 'terminal.history'] });
  const [files, setFiles] = useState(filesIn.get);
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
        <Switch checked={history} onChange={(on) => void remember.run({ on })} label={t('settings.history')} hint={t('settings.historyHint')} />
        <Field label={t('settings.files')} hint={t('settings.filesHint')} required>
          <Select value={files} onChange={(v) => { filesIn.set(v); setFiles(v); }} options={[{ value: 'editor', label: t('settings.editor') }, { value: 'files', label: t('settings.manager') }]} />
        </Field>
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
