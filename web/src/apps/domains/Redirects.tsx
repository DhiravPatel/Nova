import { FileUp, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, toFault, upload, useAction, useWish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Dialog, Disclosure, FaultNotice, Field, FileButton, Form, List, Notice, PlainTable, SearchInput, Section, Table, TextArea, TextInput, type MenuItem, View } from '@/ui';
import { PermanentSwitch } from './Target.tsx';
import type { Address, Redirect, TableRead, Traffic } from './types.ts';
import { back, live, pathProblem, reads, tidyPath, useParams } from './work.tsx';

interface SetIn { id: string; name: string; add?: Redirect[]; remove?: string[]; token?: string }

function useSet(a: Address, words: (i: SetIn) => string, undo?: (i: SetIn) => SetIn | null, onDone?: () => void) {
  const t = useT('dom');
  return useAction<SetIn, { count: number; chains: number }>('domains.redirects.set', {
    faults: 'inline', invalidate: reads, onDone, done: (r, i) => [words(i), r.chains > 0 && t('redirect.chains', { count: r.chains })].filter(Boolean).join(' '),
    undo: (_, i) => { const b = undo?.(i); return b ? back('domains.redirects.set', b, a.name) : null; },
    ask: () => ({ title: t('redirect.ask', { name: a.shown }), body: t('redirect.askBody'), verb: t('redirect.save'), keep: t('redirect.keep') }),
  });
}
const toOk = (s: string) => /^https?:\/\/[^\s/]+\S*$/i.test(s) || pathProblem(s.replace('{rest}', 'x').replace(/[?#].*$/, '')) === null;
/** Where a visitor ends, as the server computes it: {rest} is what * stood for. */
export function follow(r: Redirect, path: string): string | null {
  if (!r.from.endsWith('*')) return r.from === path ? r.to : null;
  const start = r.from.slice(0, -1);
  return path.startsWith(start) ? r.to.replace('{rest}', path.slice(start.length)) : null;
}

/** DOM-06: old paths that lead to new ones. `from` begins a new entry, for example out of the missing pages. */
export function RedirectsPage({ a, from }: { a: Address; from?: string }) {
  const t = useT('dom');
  const { set } = useParams();
  const may = can('domains.manage');
  const [text, setText] = useState('');
  const [limit, setLimit] = useState(500);
  const state = useWish<{ redirects: Redirect[]; total: number }>('domains.redirects.find', { id: a.id, ...(text.trim() && { text: text.trim() }), limit }, { on: live, keep: true });
  const [open, setOpen] = useState<Partial<Redirect> | 'import' | undefined>(from !== undefined ? { from } : undefined);
  const close = () => { setOpen(undefined); if (from !== undefined) set({ from: undefined }, { replace: true }); };
  const known = state.data?.redirects ?? [];
  const was = (paths: string[]) => known.filter((r) => paths.includes(r.from));
  const remove = useSet(a, (i) => t('redirect.removed', { count: i.remove!.length }), (i) => ({ id: a.id, name: a.name, add: was(i.remove!), remove: [] }));
  const kind = useSet(a, (i) => t(i.add![0]!.permanent ? 'redirect.nowPermanent' : 'redirect.nowTemporary', { from: i.add![0]!.from }), (i) => ({ id: a.id, name: a.name, add: i.add!.map((r) => ({ ...r, permanent: !r.permanent })), remove: [] }));
  const menu = (l: Redirect[]): MenuItem[] => {
    const one = l.length === 1 ? l[0] : undefined;
    return [
      ...(one ? [{ label: t('redirect.edit'), run: () => setOpen(one) }, { label: t(one.permanent ? 'redirect.makeTemporary' : 'redirect.makePermanent'), run: () => kind.run({ id: a.id, name: a.name, add: [{ ...one, permanent: !one.permanent }], remove: [] }) }] : []),
      { label: t('redirect.remove', { count: l.length }), icon: Trash2, run: () => remove.run({ id: a.id, name: a.name, add: [], remove: l.map((r) => r.from) }) },
    ];
  };
  const total = state.data?.total ?? a.redirects;
  return (
    <>
      <Section title={t('part.redirects')} description={t('redirect.body')} actions={may && <><Button icon={FileUp} onClick={() => setOpen('import')}>{t('redirect.import')}</Button><Button icon={Plus} onClick={() => setOpen({})}>{t('redirect.add')}</Button></>}>
        <div className="flex flex-col gap-3">
          {[remove.fault, kind.fault].map((f, i) => f && <RedirectFault key={i} fault={f} />)}
          {(total > 0 || text) && <SearchInput label={t('redirect.search')} value={text} onChange={(v) => { setText(v); setLimit(500); }} />}
          <div className={known.length ? 'h-96' : undefined}>
            <View state={state} isEmpty={(d) => !d.redirects.length} search={text ? { text, clear: () => setText('') } : undefined} empty={{ title: t('redirect.none'), body: t('redirect.noneBody') }}>
              {(d) => (
                <Table<Redirect> label={t('part.redirects')} rows={d.redirects} rowKey={(r) => r.from} fileName="redirects" scope={text} selectable={may} menu={may ? menu : undefined} onOpen={may ? setOpen : undefined} summary={t('redirect.count', { count: d.total })}
                  onEnd={() => d.redirects.length < d.total && d.redirects.length === limit && setLimit(limit + 1000)} columns={[
                    { id: 'from', header: t('redirect.from'), value: (r) => r.from, cell: (r) => display(r.from), mono: true },
                    { id: 'kind', header: t('redirect.kind'), value: (r) => t(r.permanent ? 'redirect.isPermanent' : 'redirect.isTemporary'), width: 130, cell: (r) => <Badge tone={r.permanent ? 'warning' : 'neutral'}>{t(r.permanent ? 'redirect.isPermanent' : 'redirect.isTemporary')}</Badge> },
                    { id: 'to', header: t('redirect.to'), value: (r) => r.to, cell: (r) => display(r.to), mono: true },
                  ]} />
              )}
            </View>
          </div>
        </div>
      </Section>
      {may && a.record && <Suggestions a={a} known={known} onPick={(x) => setOpen({ from: x })} />}
      {open === 'import' && <Import a={a} onClose={close} />}
      {open && open !== 'import' && <RedirectDialog a={a} first={open} old={'to' in open ? open as Redirect : undefined} known={known} onClose={close} />}
    </>
  );
}

/** A loop names every rule in it; the other faults speak for themselves. */
function RedirectFault({ fault: f }: { fault: Fault }) {
  const t = useT('dom');
  const from = Array.isArray(f.data?.['from']) ? (f.data['from'] as unknown[]).filter((x): x is string => typeof x === 'string') : [];
  return <div className="flex flex-col gap-2"><FaultNotice fault={f} />{f.code === 'DOM-06-E1' && from.length > 0 && <Circle list={from} title={t('redirect.circle')} />}</div>;
}
function Circle({ list, title }: { list: string[]; title: string }) {
  return <div><p>{title}</p><ol className="list-decimal pl-6 font-mono text-danger">{list.slice(0, 20).map((x) => <li key={x} className="[overflow-wrap:anywhere]">{display(x)}</li>)}</ol></div>;
}

function RedirectDialog({ a, first, old, known, onClose }: { a: Address; first: Partial<Redirect>; old?: Redirect; known: Redirect[]; onClose: () => void }) {
  const t = useT('dom');
  const [from, setFrom] = useState(first.from ?? '');
  const [to, setTo] = useState(first.to ?? '');
  const [permanent, setPermanent] = useState(first.permanent ?? false);
  const [test, setTest] = useState('');
  const path = tidyPath(from);
  const goal = to.trim();
  const save = useSet(a, () => t('redirect.saved', { from: path }), () => { const former = [...new Set([old, known.find((r) => r.from === path)])].filter((r) => !!r); return { id: a.id, name: a.name, add: former, remove: former.some((r) => r.from === path) ? [] : [path] }; }, onClose);
  const star = path.indexOf('*');
  const problem = !path ? null : pathProblem(path) ? t(pathProblem(path)!) : star >= 0 && star !== path.length - 1 ? t('redirect.star') : null;
  const rule = { from: path, to: goal, permanent };
  const example = path.replace('*', 'summer/shoes');
  const probe = tidyPath(test) || example;
  const lands = path && goal && !problem ? follow(rule, probe) : undefined;
  return (
    <Dialog open sticky onClose={onClose} title={t(old ? 'redirect.edit' : 'redirect.add')} description={t('redirect.query')}>
      <Form submit={t('redirect.save')} busy={save.busy} onCancel={onClose} onSubmit={() => save.run({ id: a.id, name: a.name, add: [rule], remove: old && old.from !== path ? [old.from] : [] })}>
        <Field label={t('redirect.from')} required hint={t('redirect.fromHint')} check={() => problem}><TextInput mono autoFocus={!from} value={from} onChange={setFrom} maxLength={2000} /></Field>
        <Field label={t('redirect.to')} required hint={t('redirect.toHint')} check={() => (goal && !toOk(goal) ? t('target.toWrong') : null)}><TextInput mono autoFocus={!!from} value={to} onChange={setTo} maxLength={2000} /></Field>
        <PermanentSwitch value={permanent} onChange={setPermanent} />
        {lands !== undefined && (
          <div className="flex flex-col gap-2 rounded-md bg-sunken p-3">
            <TextInput mono label={t('redirect.try')} value={test || example} onChange={setTest} />
            <p role="status" className="[overflow-wrap:anywhere]">{lands === null ? t('redirect.noMatch') : t.rich('redirect.leads', { to: lands }, { b: (c) => <span className="font-mono">{c}</span> })}</p>
          </div>
        )}
        {save.fault && <RedirectFault fault={save.fault} />}
      </Form>
    </Dialog>
  );
}

/** A table from an old website: read by the server, looked at, and only then stored. It replaces the present list. */
function Import({ a, onClose }: { a: Address; onClose: () => void }) {
  const t = useT('dom');
  const [text, setText] = useState('');
  const [read, setRead] = useState<TableRead>();
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const save = useSet(a, () => t('redirect.imported', { count: read?.redirects ?? 0 }), undefined, onClose);
  const send = async (body: Blob) => {
    setBusy(true);
    setFault(null);
    try {
      setRead(await upload<TableRead>('domains.redirects.read', { id: a.id }, body));
    } catch (e) {
      setFault(toFault(e));
    }
    setBusy(false);
  };
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('redirect.import')} description={t('redirect.importBody')}>
      {!read ? (
        <Form submit={t('redirect.look')} busy={busy} fault={fault} onCancel={onClose} onSubmit={() => send(new Blob([text], { type: 'text/plain' }))}>
          <div><FileButton accept=".csv,.txt,.tsv,text/csv,text/plain" onFiles={([f]) => f && void send(f)}>{t('redirect.file')}</FileButton></div>
          <Field label={t('redirect.paste')} required hint={<span className="whitespace-pre-line">{t('redirect.pasteHint')}</span>}><TextArea mono rows={8} value={text} onChange={setText} /></Field>
        </Form>
      ) : (
        <Form submit={t('redirect.store', { count: read.redirects })} busy={save.busy} onCancel={() => setRead(undefined)} cancel={t('redirect.otherTable')} disabledReason={read.loops.length ? t('redirect.loopsFirst') : !read.redirects ? t('redirect.nothingRead') : undefined}
          onSubmit={() => save.run({ id: a.id, name: a.name, add: [], remove: [], token: read.token })}>
          <Notice tone={read.redirects ? 'success' : 'warning'} title={t('redirect.read', { count: read.redirects })}>{a.redirects > 0 && t('redirect.replaces', { count: a.redirects })}</Notice>
          {read.loops.length > 0 && <Notice tone="danger" title={t('redirect.loops', { count: read.loops.length })}><Circle title={t('redirect.loopsBody')} list={read.loops} /></Notice>}
          {read.problems.length > 0 && <Disclosure open title={t('redirect.problems', { count: read.problems.length })}><List label={t('redirect.problems', { count: read.problems.length })} items={read.problems.slice(0, 50)} itemKey={(p) => String(p.line)} render={(p) => t('redirect.line', { line: String(p.line), text: display(p.text) })} /></Disclosure>}
          {read.sample.length > 0 && <PlainTable label={t('redirect.sample')} head={[t('redirect.from'), t('redirect.to'), t('redirect.kind')]} rows={read.sample.slice(0, 10).map((r) => ({ key: r.from, cells: [<span key="f" className="font-mono">{display(r.from)}</span>, <span key="t" className="font-mono">{display(r.to)}</span>, t(r.permanent ? 'redirect.isPermanent' : 'redirect.isTemporary')] }))} />}
          {save.fault && <RedirectFault fault={save.fault} />}
        </Form>
      )}
    </Dialog>
  );
}

/** Pages that visitors asked for and did not find are the best hints. */
function Suggestions({ a, known, onPick }: { a: Address; known: Redirect[]; onPick: (path: string) => void }) {
  const t = useT('dom');
  const state = useWish<Traffic>('domains.traffic', { id: a.id, period: 'month' });
  const list = (state.data?.missing ?? []).filter((m) => m.path && !known.some((r) => follow(r, m.path) !== null)).slice(0, 8);
  if (!list.length) return null;
  return (
    <Section title={t('missing.title')} description={t('missing.body')}>
      <List label={t('missing.title')} items={list} itemKey={(m) => m.path} render={(m) => (
        <div className="flex flex-wrap items-center justify-between gap-2"><span className="min-w-0 font-mono [overflow-wrap:anywhere]">{display(m.path)}</span><span className="flex items-center gap-3"><span className="text-soft">{t('missing.times', { count: m.missing })}</span><Button small aria-label={t('missing.redirectName', { path: m.path })} onClick={() => onPick(m.path)}>{t('missing.redirect')}</Button></span></div>
      )} />
    </Section>
  );
}
