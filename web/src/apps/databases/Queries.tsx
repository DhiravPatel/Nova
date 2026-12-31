import { BookOpen, History as HistoryIcon, Play, Plus, Save, Square } from 'lucide-react';
import { lazy, Suspense, useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { ask, can, format, notifyFault, useAction, useShortcut, useWindow, useWish, wish, type Fault } from '@/sdk';
import type { SqlEditorHandle, Words } from '@/shared/code';
import { display } from '@/shared/names';
import { Button, Dialog, Empty, Field, FaultNotice, Form, Notice, SearchInput, Segmented, Select, Skeleton, Split, State, Table, Tabs, TextInput, Time, Toolbar, View } from '@/ui';
import { InputFields, ready, valuesOf, type Typed } from './Inputs.tsx';
import { Results } from './Results.tsx';
import { SavedList, SaveDialog } from './Saved.tsx';
import type { Connection, HistoryEntry, Input, Judged, Overview } from './types.ts';
import { add, change, close, find, rename, restore, run, setText, stop, useWindows, type QueryWindow } from './windows.ts';
import { full, useParams } from './work.tsx';

const SqlEditor = lazy(() => import('@/shared/code').then((m) => ({ default: m.SqlEditor })));

export function Queries({ c, o, phone }: { c: Connection; o: Overview; phone: boolean }) {
  const t = useT('dbs');
  const may = can('databases.query');
  // On a phone, and for people who may not write queries, there are the saved ones.
  if (phone || !may) return <div className="h-full overflow-y-auto">{phone && may && <div className="p-3"><Notice>{t('query.phone')}</Notice></div>}<SavedList c={c} /></div>;
  return <Desk c={c} o={o} />;
}

function Desk({ c, o }: { c: Connection; o: Overview }) {
  const t = useT('dbs');
  const { p, set } = useParams();
  const [view, setView] = useState<'write' | 'saved' | 'history'>('write');
  const windows = useWindows().filter((w) => w.connection === c.id);
  const { rows, timeoutMs } = o.limits;
  const [loaded, setLoaded] = useState(false);
  useEffect(() => {
    let gone = false;
    const d = { rows, timeoutMs };
    void restore(c.id, d).then(() => {
      if (gone) return;
      setLoaded(true);
    });
    return () => { gone = true; };
  }, [c.id, rows, timeoutMs]);
  useEffect(() => { if (loaded && !windows.length) add(c.id, { rows, timeoutMs }); }, [loaded, windows.length, c.id, rows, timeoutMs]);
  const words = useWish<Words>('databases.words', { connection: c.id }, { on: 'database.structure-changed' });
  const now = windows.find((w) => w.id === p.window) ?? windows[0];
  const show = (id: string | undefined) => set({ window: id }, { replace: true });
  const fresh = (text = '', more: Partial<QueryWindow> = {}) => { show(add(c.id, { rows, timeoutMs }, { text, ...more })); setView('write'); };
  const shut = async (id: string) => {
    const w = find(id);
    if (!w) return;
    if (w.open) return void (await ask({ title: t('open.title'), body: t('query.closeOpen'), verb: t('query.closeOpenVerb') }));
    if (w.text.trim() && !w.saved && (await ask({ title: t('query.closeTitle', { name: w.name }), body: t(w.running ? 'query.closeRunning' : 'query.closeBody'), verb: t('query.closeVerb'), keep: t('query.closeKeep') })) !== 'yes') return;
    close(id);
  };
  const head = <Segmented label={t('query.views')} value={view} onChange={setView} options={[{ value: 'write', label: t('query.write') }, { value: 'saved', icon: BookOpen, label: t('query.saved') }, { value: 'history', icon: HistoryIcon, label: t('query.history') }]} />;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 px-3 py-2">{head}</div>
      <div className="min-h-0 flex-1">
        {view === 'saved' ? <div className="h-full overflow-y-auto"><SavedList c={c} onEdit={(q) => fresh(q.text ?? '', { name: q.name, saved: q.id })} /></div>
          : view === 'history' ? <HistoryView c={c} onTake={(text) => fresh(text)} />
            : !now ? <Skeleton shape="text" /> : (
              <Tabs label={t('query.windows')} value={now.id} onChange={show} onClose={shut} extra={<Button small variant="quiet" icon={Plus} onClick={() => fresh()}>{t('query.new')}</Button>}
                tabs={windows.map((w) => ({ id: w.id, label: t('query.window', { name: w.name }), closable: true, mark: w.open ? <State tone="warning">{t('query.isOpen')}</State> : w.running ? <State tone="busy">{t('query.running')}</State> : undefined }))}>
                <OneWindow key={now.id} w={now} c={c} words={words.data} />
              </Tabs>
            )}
      </div>
    </div>
  );
}

const limits = [100, 1000, 10_000, 100_000];
const times = [1000, 10_000, 30_000, 60_000, 300_000, 900_000, 3_600_000];

function OneWindow({ w, c, words }: { w: QueryWindow; c: Connection; words?: Words }) {
  const t = useT('dbs');
  const { active } = useWindow();
  const editor = useRef<SqlEditorHandle>(null);
  const [form, setForm] = useState<{ inputs: Input[]; text: string; from: number }>();
  const [typed, setTyped] = useState<Typed>({});
  const [looking, setLooking] = useState(false);
  const [saving, setSaving] = useState(false);
  const [mean, setMean] = useState<Fault>();
  const start = async (pass?: { pass: string }) => {
    if (w.running || w.open || looking) return;
    const marked = editor.current?.selection();
    const part = pass && w.ran ? w.ran : marked?.text.trim() ? marked : { from: 0, text: w.text };
    if (!part.text.trim()) return editor.current?.focus();
    if (pass) return run(w.id, part.text, part.from, { ...pass, values: w.values });
    setLooking(true);
    try {
      // Taken apart first: which values are missing, and what cannot be taken back.
      const r = await wish<{ inputs: (Input | string)[]; statements: Judged[] }>('databases.inputs', { connection: c.id, text: part.text }, { reading: true });
      const final = r.statements.filter((s) => !s.reads && !s.reversible);
      if (final.length && c.level !== 'read') {
        const names = [...new Set(final.flatMap((s) => s.targets.map(full)))].join(', ');
        if ((await ask({ title: t('query.finalTitle'), body: t('query.finalBody', { names: names || t('open.table'), verb: final[0]!.verb.toUpperCase() }), verb: t('query.finalVerb'), keep: t('query.finalKeep'), danger: true })) !== 'yes') return;
      }
      const inputs = r.inputs.map((x) => (typeof x === 'string' ? { name: x } : x));
      if (inputs.length) return setForm({ inputs, text: part.text, from: part.from });
      run(w.id, part.text, part.from);
    } catch (e) {
      // What cannot be taken apart is still shown to the database, which names the place of the error.
      const f = e as Fault;
      if (f.code === 'OFFLINE' || f.code === 'SIGNED-OUT') notifyFault(e);
      else run(w.id, part.text, part.from);
    } finally { setLooking(false); }
  };
  useShortcut('mod+Enter', t('query.run'), () => void start(), active);
  const f = w.failure?.fault;
  const refused = f && (f.code === 'DBS-08-E1' || f.code === 'DBS-REFUSED');
  const readOnly = c.level === 'read' || c.stage;
  return (
    <>
      <Split vertical label={t('query.split')} size={220} min={110}
        start={
          <div className="flex h-full min-h-0 flex-col">
            <Toolbar label={t('query.bar')}>
              {w.running ? <Button small icon={Square} onClick={() => stop(w.id)}>{t('query.stop')}</Button> : <Button small variant="primary" icon={Play} busy={looking} disabledReason={w.open ? t('query.openFirst') : undefined} onClick={() => start()}>{t('query.run')}</Button>}
              <Select small label={t('query.limit')} value={String(w.rows)} onChange={(v) => change(w.id, { rows: Number(v) })} options={[...new Set([...limits, w.rows])].sort((a, b) => a - b).map((n) => ({ value: String(n), label: t('query.rows', { count: n }) }))} />
              <Select small label={t('query.time')} value={String(w.timeoutMs)} onChange={(v) => change(w.id, { timeoutMs: Number(v) })} options={[...new Set([...times, w.timeoutMs])].sort((a, b) => a - b).map((n) => ({ value: String(n), label: t('query.within', { time: format.duration(n) }) }))} />
              <Toolbar.Space />
              <span className="text-small text-soft">{t(readOnly ? 'query.readsOnly' : c.level === 'check' ? 'query.checks' : 'query.free')}</span>
              <Button small variant="quiet" icon={Save} disabledReason={w.text.trim() ? undefined : t('query.nothing')} onClick={() => setSaving(true)}>{t('saved.save')}</Button>
            </Toolbar>
            <div className="min-h-0 flex-1"><Suspense fallback={<Skeleton shape="text" count={3} />}><SqlEditor ref={editor} label={t('query.editor')} kind={c.kind} words={words} value={w.text} onChange={(text) => setText(w.id, text)} onRun={() => void start()} wrong={w.failure?.from !== undefined ? { from: w.failure.from, to: w.failure.to! } : null} /></Suspense></div>
          </div>
        }
        end={
          <div className="flex h-full min-h-0 flex-col">
            {f && (
              <div className="shrink-0 p-3">
                {refused ? (
                  <Notice tone="danger" title={f.message}>
                    <p>{f.next ?? t('refused.body')}</p>
                    <div className="mt-2 flex flex-wrap gap-2"><Button small variant="primary" onClick={() => { change(w.id, { failure: undefined }); editor.current?.focus(); }}>{t(f.code === 'DBS-08-E1' ? 'refused.condition' : 'refused.change')}</Button>
                      {f.data?.['allow'] === true && <Button small variant="quiet" onClick={() => setMean(f)}>{t('refused.mean')}</Button>}</div>
                  </Notice>
                ) : <FaultNotice fault={{ ...f, message: String(f.message), next: [f.next, f.data?.['near'] && t('query.near', { word: String(f.data['near']) })].filter(Boolean).join(' ') }} />}
              </div>
            )}
            {w.ended && <div className="shrink-0 px-3 pt-3"><Notice tone={w.ended === 'keep' ? 'success' : w.ended === 'back' ? 'neutral' : 'warning'} title={t(`open.ended.${w.ended}`)} onClose={() => change(w.id, { ended: undefined })} /></div>}
            {w.stopped && <p role="status" className="shrink-0 px-3 pt-3 text-soft">{t('query.stopped')}</p>}
            <div className="min-h-0 flex-1">
              {w.results.length || w.running ? <Results w={w} c={c} /> : !f && !w.ended && !w.stopped && (
                <Empty title={t('query.empty')} body={t('query.emptyBody')} />
              )}
              {!w.results.length && !w.running && !w.text.trim() && <Examples c={c} words={words} onTake={(x) => setText(w.id, x)} />}
            </div>
          </div>
        } />
      {form && (
        <Dialog open onClose={() => setForm(undefined)} title={t('inputs.title')} description={t('inputs.body')}>
          <Form submit={t('query.run')} onCancel={() => setForm(undefined)} onSubmit={() => { if (!ready(form.inputs, typed)) return; run(w.id, form.text, form.from, { values: valuesOf(form.inputs, typed) }); setForm(undefined); }}>
            <InputFields c={c.id} inputs={form.inputs} typed={typed} onChange={setTyped} />
          </Form>
        </Dialog>
      )}
      {saving && <SaveDialog c={c} text={w.text} old={w.saved} onClose={() => setSaving(false)} onSaved={(q) => { rename(w.id, { name: q.name, saved: q.id }); setSaving(false); }} />}
      {mean && w.ran && <Mean c={c} fault={mean} text={w.ran.text} onClose={() => setMean(undefined)} onPass={(pass) => { setMean(undefined); void start({ pass }); }} />}
    </>
  );
}

/** The typed way past a refusal: once, for exactly this text. */
function Mean({ c, fault, text, onPass, onClose }: { c: Connection; fault: Fault; text: string; onPass: (pass: string) => void; onClose: () => void }) {
  const t = useT('dbs');
  const [reason, setReason] = useState('');
  const name = String(fault.data?.['name'] ?? fault.data?.['table'] ?? '');
  const allow = useAction<{ connection: string; text: string; name: string; reason: string }, { pass: string }>('databases.allow', {
    faults: 'inline', onDone: (r) => onPass(r.pass),
    ask: () => ({ title: fault.message, body: t('refused.askBody', { name }), verb: t('refused.verb'), keep: t('refused.keep'), danger: true }),
  });
  return (
    <Dialog open sticky onClose={onClose} title={t('refused.title')} description={fault.message}>
      <Form danger submit={t('refused.go')} busy={allow.busy} fault={allow.fault} onCancel={onClose} onSubmit={() => allow.run({ connection: c.id, text, name, reason: reason.trim() })}>
        <Field label={t('refused.reason')} hint={t('refused.reasonHint')} required><TextInput autoFocus value={reason} onChange={setReason} /></Field>
      </Form>
    </Dialog>
  );
}

function Examples({ c, words, onTake }: { c: Connection; words?: Words; onTake: (text: string) => void }) {
  const t = useT('dbs');
  const x = words?.tables[0];
  const name = x ? (x.schema && c.kind === 'postgresql' && x.schema !== 'public' ? `${x.schema}.${x.name}` : x.name) : undefined;
  if (!name) return null;
  const list = [{ id: 'first', text: `select *\nfrom ${name}\nlimit 100;` }, { id: 'count', text: `select count(*)\nfrom ${name};` }];
  return <div className="flex flex-wrap justify-center gap-2 pb-6">{list.map((e) => <Button key={e.id} small onClick={() => onTake(e.text)}>{t(`example.${e.id}`, { table: name })}</Button>)}</div>;
}

const tones = { done: 'success', failed: 'danger', back: 'neutral', unsure: 'warning' } as const;
function HistoryView({ c, onTake }: { c: Connection; onTake: (text: string) => void }) {
  const t = useT('dbs');
  const [search, setSearch] = useState('');
  const [before, setBefore] = useState<number>();
  const [old, setOld] = useState<HistoryEntry[]>([]);
  const state = useWish<{ entries: HistoryEntry[]; more: boolean }>('databases.history', { connection: c.id, ...(search && { search }), ...(before && { before }) }, { on: 'query.finished' });
  const clear = useAction('databases.history.clear', { invalidate: 'databases.history', done: () => t('history.cleared'), onDone: () => { setOld([]); setBefore(undefined); } });
  const list = [...old, ...(state.data?.entries ?? [])];
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Toolbar label={t('query.history')}><SearchInput label={t('history.search')} value={search} onChange={(v) => { setSearch(v); setOld([]); setBefore(undefined); }} /><Toolbar.Space />
        <Button small busy={clear.busy} onClick={async () => { if ((await ask({ title: t('history.clearTitle'), body: t('history.clearBody'), verb: t('history.clear'), keep: t('history.keep') })) === 'yes') void clear.run({}); }}>{t('history.clear')}</Button></Toolbar>
      <div className="min-h-0 flex-1">
        <View state={old.length && !state.data ? { ...state, data: { entries: [], more: false } } : state} isEmpty={() => !list.length} search={search ? { text: search, clear: () => setSearch('') } : undefined} empty={{ title: t('history.empty'), body: t('history.emptyBody') }}>
          {(d) => (
            <Table<HistoryEntry> label={t('query.history')} rows={list} rowKey={(x) => String(x.id)} onOpen={(x) => onTake(x.text)} fileName={false} menu={([x]) => (x ? [{ label: t('history.take'), run: () => onTake(x.text) }] : [])}
              onEnd={() => { if (d.more && list.length) { setOld(list); setBefore(list.at(-1)!.id); } }}
              columns={[
                { id: 'text', header: t('history.text'), value: (x) => x.text, sortable: false, mono: true, cell: (x) => <span title={x.text}>{display(x.text.replace(/\s+/g, ' '))}</span> },
                { id: 'state', header: t('col.state'), value: (x) => x.state, sortable: false, width: 150, cell: (x) => <State tone={tones[x.state] ?? 'neutral'}>{t(t.has(`history.state.${x.state}`) ? `history.state.${x.state}` : 'history.state.done')}</State> },
                { id: 'rows', header: t('history.rows'), value: (x) => x.rows, sortable: false, width: 90, align: 'end', hideBelow: 620, cell: (x) => format.number(x.rows) },
                { id: 'took', header: t('history.took'), value: (x) => x.tookMs, sortable: false, width: 100, align: 'end', hideBelow: 620, cell: (x) => format.duration(x.tookMs) },
                { id: 'at', header: t('history.at'), value: (x) => x.at, sortable: false, width: 130, cell: (x) => <Time at={x.at} /> },
              ]} />
          )}
        </View>
      </div>
    </div>
  );
}
