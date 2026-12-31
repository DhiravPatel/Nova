import { ArrowLeft, Pencil, Plus, Trash2, X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, useAction, useWish, wish, type Fault, type WishState } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Choice, Dialog, FaultNotice, Field, Form, IconButton, List, Notice, NumberInput, Page, Select, State, TextArea, TextInput, Time, Toolbar, View } from '@/ui';
import { InputFields, ready, valuesOf, type Typed } from './Inputs.tsx';
import { Shown } from './Results.tsx';
import type { Connection, Input, InputKind, Overview, Saved } from './types.ts';
import { add, change, run, stop, useWindows } from './windows.ts';
import { useParams } from './work.tsx';

const useSaved = () => useWish<{ queries: Saved[] }>('databases.saved', {}, { on: ['database.*', 'project.*'], keep: true });

/** Questions that somebody has prepared. A button is enough to ask them. */
export function SavedList({ c, onEdit }: { c: Connection; onEdit?: (q: Saved) => void }) {
  const t = useT('dbs');
  const state = useSaved();
  const { p, set } = useParams();
  const list = (state.data?.queries ?? []).filter((q) => q.connection === c.id);
  const one = list.find((q) => q.id === p.saved);
  if (one) return <OneSaved key={one.id} q={one} onBack={() => set({ saved: undefined })} onEdit={onEdit} />;
  return (
    <View state={state} isEmpty={() => !list.length} empty={{ title: t('saved.empty'), body: t(can('databases.query') ? 'saved.emptyBody' : 'saved.emptyAsk') }}>
      {() => (
        <List label={t('query.saved')} items={list} itemKey={(q) => q.id} onOpen={(q) => set({ saved: q.id })} render={(q) => (
          <span className="flex flex-col"><span className="flex flex-wrap items-center gap-2"><strong className="[overflow-wrap:anywhere]">{display(q.name)}</strong><Badge>{t(`visible.${q.visible}`)}</Badge>{q.broken && <State tone="warning">{t('saved.broken')}</State>}</span>{q.description && <span className="text-soft">{display(q.description)}</span>}</span>
        )} />
      )}
    </View>
  );
}

/** One saved query on a page of its own, reached from the search or a project. */
export function SavedPage({ id, overview }: { id: string; overview: WishState<Overview> }) {
  const t = useT('dbs');
  const { go } = useParams();
  const state = useSaved();
  const q = state.data?.queries.find((x) => x.id === id);
  const c = overview.data?.connections.find((x) => x.id === q?.connection);
  return (
    <Page toolbar={<Toolbar label={t('query.saved')}><Button icon={ArrowLeft} onClick={() => go(c ? { db: c.id, tab: 'queries' } : {})}>{t('back')}</Button></Toolbar>}>
      <div className="h-full overflow-y-auto"><View state={state} isEmpty={() => !q} empty={{ title: t('saved.gone'), body: t('saved.goneBody') }}>{() => q && <OneSaved key={q.id} q={q} />}</View></div>
    </Page>
  );
}

function OneSaved({ q, onBack, onEdit }: { q: Saved; onBack?: () => void; onEdit?: (q: Saved) => void }) {
  const t = useT('dbs');
  const [typed, setTyped] = useState<Typed>({});
  const [id] = useState(() => add(q.connection, { rows: 1000, timeoutMs: 30_000 }, { id: `saved-${q.id}-${Math.random().toString(36).slice(2)}`, connection: `saved ${q.connection}`, name: q.name }));
  const [edit, setEdit] = useState(false);
  const [versions, setVersions] = useState(false);
  const w = useWindows().find((x) => x.id === id);
  useEffect(() => () => stop(id), [id]);
  const remove = useAction<{ query: string }>('databases.saved.remove', { invalidate: 'databases.saved', done: () => t('saved.removed', { name: q.name }), undo: (_, i) => ({ action: 'databases.saved.remove.back', input: i }), onDone: onBack });
  const go = () => {
    if (!ready(q.inputs, typed)) return;
    change(id, { open: undefined });
    run(id, q.text ?? '', 0, { saved: q.id, values: valuesOf(q.inputs, typed) });
  };
  const r = w?.results[0];
  return (
    <div className="flex flex-col gap-4 p-(--pad)">
      <div className="flex flex-wrap items-center gap-2">
        {onBack && <IconButton icon={ArrowLeft} label={t('saved.back')} onClick={onBack} />}
        <h2 className="min-w-0 flex-1 text-title font-semibold [overflow-wrap:anywhere]">{display(q.name)}</h2>
        {q.mine && can('databases.query') && <>{onEdit && <Button small icon={Pencil} onClick={() => onEdit(q)}>{t('saved.editText')}</Button>}<Button small onClick={() => setEdit(true)}>{t('saved.settings')}</Button><Button small onClick={() => setVersions(true)}>{t('saved.versions')}</Button><Button small icon={Trash2} busy={remove.busy} onClick={() => remove.run({ query: q.id })}>{t('saved.remove')}</Button></>}
      </div>
      {q.description && <p className="max-w-prose">{display(q.description)}</p>}
      <p className="text-small text-soft">{t('saved.by', { name: q.by })} · {t(`runsAs.${q.runsAs}`)} · {t('saved.changed')} <Time at={q.changedAt} /></p>
      {q.broken && <Notice tone="warning" title={t('saved.brokenTitle')}>{q.broken}</Notice>}
      <div className="max-w-md"><Form submit={t('saved.run')} busy={w?.running} onSubmit={go}><InputFields c={q.connection} inputs={q.inputs} typed={typed} onChange={setTyped} /></Form></div>
      {w?.failure && <FaultNotice fault={w.failure.fault} />}
      {r && r.columns.length > 0 && <Shown q={q} r={r} label={q.name} />}
      {r?.done && !r.columns.length && <Notice tone="success" title={t('result.affected', { count: r.done.affected })} />}
      {edit && <SaveDialog text={q.text ?? ''} old={q.id} c={{ id: q.connection, project: q.project }} onClose={() => setEdit(false)} onSaved={() => setEdit(false)} />}
      {versions && <Versions q={q} onClose={() => setVersions(false)} />}
    </div>
  );
}

function Versions({ q, onClose }: { q: Saved; onClose: () => void }) {
  const t = useT('dbs');
  const state = useWish<{ versions: { version: number; at: string; by: string; text: string }[] }>('databases.saved.versions', { query: q.id });
  const back = useAction<{ query: string; version: number }>('databases.saved.versions.back', { invalidate: ['databases.saved', 'databases.saved.versions'], done: (_, i) => t('saved.versionBack', { version: i.version }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} size="large" title={t('saved.versionsOf', { name: q.name })}>
      <View state={state} skeleton="text" isEmpty={(d) => !d.versions.length} empty={{ title: t('saved.noVersions') }}>
        {(d) => <List label={t('saved.versions')} items={d.versions} itemKey={(v) => String(v.version)} render={(v) => (
          <div className="flex flex-col gap-1"><div className="flex flex-wrap items-center gap-2"><strong>{t('saved.version', { version: v.version })}</strong><Time at={v.at} /><span className="text-soft">{v.by}</span>{v.version !== q.version && <span className="ml-auto"><Button small busy={back.busy} onClick={() => back.run({ query: q.id, version: v.version })}>{t('saved.versionVerb')}</Button></span>}</div><pre className="max-h-32 overflow-auto rounded-sm bg-sunken p-2 text-small whitespace-pre-wrap">{v.text}</pre></div>
        )} />}
      </View>
    </Dialog>
  );
}

const kinds: InputKind[] = ['text', 'number', 'date', 'choice', 'row'];
/** Name, inputs with their kinds, who may see it, whose connection it uses and how the answer looks. */
export function SaveDialog({ c, text, old, onSaved, onClose }: { c: Pick<Connection, 'id' | 'project'>; text: string; old?: string; onSaved: (q: Saved) => void; onClose: () => void }) {
  const state = useSaved();
  const t = useT('dbs');
  const before = state.data?.queries.find((q) => q.id === old);
  return <Dialog open sticky onClose={onClose} title={t(before ? 'saved.change' : 'saved.title')} size="large"><View state={state} skeleton="text">{() => <SaveForm c={c} text={text} before={before} onSaved={onSaved} onClose={onClose} />}</View></Dialog>;
}

function SaveForm({ c, text, before, onSaved, onClose }: { c: Pick<Connection, 'id' | 'project'>; text: string; before?: Saved; onSaved: (q: Saved) => void; onClose: () => void }) {
  const t = useT('dbs');
  const [name, setName] = useState(before?.name ?? '');
  const [description, setDescription] = useState(before?.description ?? '');
  const [visible, setVisible] = useState<Saved['visible']>(before?.visible ?? 'me');
  const [runsAs, setRunsAs] = useState<Saved['runsAs']>(before?.runsAs ?? 'viewer');
  const [show, setShow] = useState<Saved['show']>(before?.show ?? 'table');
  const [chart, setChart] = useState({ x: before?.chart?.x ?? '', y: before?.chart?.y.join(', ') ?? '' });
  const [kind, setKind] = useState<'line' | 'bar'>(before?.chart?.kind ?? 'bar');
  const [keep, setKeep] = useState<number | null>(before?.keepMin ?? 0);
  const [inputs, setInputs] = useState<Input[]>(before?.inputs ?? []);
  const [reads, setReads] = useState(true);
  const [wrong, setWrong] = useState<Fault>();
  const known = useMemo(() => before?.inputs ?? [], [before]);
  useEffect(() => {
    let gone = false;
    wish<{ inputs: (Input | string)[]; statements: { reads: boolean }[] }>('databases.inputs', { connection: c.id, text }, { reading: true }).then((r) => {
      if (gone) return;
      setReads(r.statements.every((s) => s.reads));
      setInputs(r.inputs.map((x) => (typeof x === 'string' ? x : x.name)).map((n) => known.find((k) => k.name === n) ?? { name: n, title: n, kind: 'text' as const, options: [], example: '' }));
    }).catch((e: Fault) => !gone && setWrong(e));
    return () => { gone = true; };
  }, [c.id, text, known]);
  const save = useAction<Record<string, unknown>, { query: Saved }>('databases.saved.set', { faults: 'inline', invalidate: 'databases.saved', done: () => t('saved.done', { name: name.trim() }), onDone: (r) => onSaved(r.query) });
  const put = (i: number, p: Partial<Input>) => setInputs(inputs.map((x, n) => (n === i ? { ...x, ...p } : x)));
  return (
    <Form submit={t('saved.save')} busy={save.busy} fault={save.fault ?? wrong} onCancel={onClose}
      onSubmit={() => save.run({ ...(before && { query: before.id }), name: name.trim(), description: description.trim(), connection: c.id, project: before?.project ?? c.project, text, inputs, visible, runsAs: reads ? runsAs : 'viewer', show, ...(show === 'chart' && { chart: { kind, x: chart.x.trim(), y: chart.y.split(',').map((y) => y.trim()).filter(Boolean) } }), keepMin: keep ?? 0 })}>
      <Field label={t('saved.name')} hint={t('saved.nameHint')} required><TextInput autoFocus value={name} onChange={setName} /></Field>
      <Field label={t('saved.description')}><TextArea rows={2} value={description} onChange={setDescription} /></Field>
      {inputs.map((x, i) => (
        <fieldset key={x.name} className="flex flex-col gap-3 rounded-md border border-line p-3"><legend className="px-1 font-semibold">{t('saved.input', { name: x.name })}</legend>
          <div className="grid gap-3 @md:grid-cols-2">
            <Field label={t('saved.inputTitle')} required><TextInput value={x.title ?? ''} onChange={(title) => put(i, { title })} /></Field>
            <Field label={t('saved.inputKind')} required><Select<InputKind> label={t('saved.inputKind')} value={x.kind ?? 'text'} onChange={(kind) => put(i, { kind, ...(kind === 'row' && !x.from && { from: { schema: '', table: '', column: 'id', show: 'name' } }) })} options={kinds.map((value) => ({ value, label: t(`inputKind.${value}`) }))} /></Field>
          </div>
          <Field label={t('saved.inputExample')}><TextInput value={x.example ?? ''} onChange={(example) => put(i, { example })} /></Field>
          {x.kind === 'choice' && <div className="flex flex-col gap-2">{(x.options ?? []).map((o, n) => <span key={n} className="flex gap-1"><TextInput label={t('saved.option', { count: n + 1 })} value={o} onChange={(v) => put(i, { options: x.options!.map((y, m) => (m === n ? v : y)) })} /><IconButton icon={X} label={t('saved.optionRemove', { count: n + 1 })} onClick={() => put(i, { options: x.options!.filter((_, m) => m !== n) })} /></span>)}<div><Button small icon={Plus} onClick={() => put(i, { options: [...(x.options ?? []), ''] })}>{t('saved.optionAdd')}</Button></div></div>}
          {x.kind === 'row' && x.from && <div className="grid gap-3 @md:grid-cols-2">{(['schema', 'table', 'column', 'show'] as const).map((k) => <Field key={k} label={t(`saved.from.${k}`)} required={k !== 'schema'}><TextInput mono value={x.from![k]} onChange={(v) => put(i, { from: { ...x.from!, [k]: v } })} /></Field>)}</div>}
        </fieldset>
      ))}
      <Field label={t('saved.visible')} required><Choice label={t('saved.visible')} value={visible} onChange={setVisible} options={(['me', ...(c.project ? ['project' as const] : []), 'everyone'] as const).map((value) => ({ value, label: t(`visible.${value}`), hint: t(`visible.${value}Hint`) }))} /></Field>
      <Field label={t('saved.runsAs')} required><Choice label={t('saved.runsAs')} value={reads ? runsAs : 'viewer'} onChange={setRunsAs} options={(reads ? ['viewer', 'author'] as const : ['viewer'] as const).map((value) => ({ value, label: t(`runsAs.${value}`), hint: t(`runsAs.${value}Hint`) }))} /></Field>
      <Field label={t('saved.show')} required><Select<Saved['show']> label={t('saved.show')} value={show} onChange={setShow} options={(['table', 'number', 'chart'] as const).map((value) => ({ value, label: t(`show.${value}`) }))} /></Field>
      {show === 'chart' && <div className="grid gap-3 @md:grid-cols-2"><Field label={t('chart.kind')} required><Select<'line' | 'bar'> label={t('chart.kind')} value={kind} onChange={setKind} options={(['bar', 'line'] as const).map((value) => ({ value, label: t(`chart.${value}`) }))} /></Field><span className="hidden @md:block" /><Field label={t('chart.x')} hint={t('chart.xHint')} required><TextInput mono value={chart.x} onChange={(x) => setChart({ ...chart, x })} /></Field><Field label={t('chart.y')} hint={t('chart.yHint')} required><TextInput mono value={chart.y} onChange={(y) => setChart({ ...chart, y })} /></Field></div>}
      <Field label={t('saved.keep')} hint={t('saved.keepHint')}><NumberInput value={keep} onChange={setKeep} min={0} max={60} unit={t('saved.minutes')} /></Field>
      {!reads && <Notice tone="warning">{t('saved.changes')}</Notice>}
      <p className="text-small text-soft">{t('saved.private')}</p>
    </Form>
  );
}
