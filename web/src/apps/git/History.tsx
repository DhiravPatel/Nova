import { FileClock, GitBranch, History as Clock, RotateCcw, Undo2, UserRoundSearch } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { saveText, useAction, useRun, useWindow, useWish } from '@/sdk';
import { AccessGate, needsAccess, type Access } from '@/shared/git';
import { baseName, display } from '@/shared/names';
import { Badge, Button, Checkbox, Dialog, Empty, Field, JobProgress, KeyValue, Notice, Page, SearchInput, Section, Split, Table, TextInput, Time, Toolbar, View } from '@/ui';
import { SwitchDialog } from './Branches.tsx';
import { DiffView } from './DiffView.tsx';
import type { Commit, Diff, FileChange, History, Origins, Point, Then, What, Where } from './types.ts';
import { UndoDialog } from './Undo.tsx';

const page = 100;
interface Filter { author: string; since: string; until: string; path: string; every: boolean }
const noFilter: Filter = { author: '', since: '', until: '', path: '', every: false };

export function HistoryTab({ where, unsent, root }: { where: Where; unsent: number; root: string }) {
  const t = useT('git');
  const { params, setParams } = useWindow();
  const [most, setMost] = useState(page);
  const search = String(params.search ?? '');
  const path = typeof params.of === 'string' ? params.of : '';
  const [f, setF] = useState<Filter>(noFilter);
  const [wide, setWide] = useState(false);
  const filter = { ...(f.author && { author: f.author }), ...(f.since && { since: f.since }), ...(f.until && { until: f.until }), ...((f.path || path) && { path: f.path || path }), ...(f.every && { every: true }) };
  const narrowed = Object.keys(filter).filter((k) => k !== 'every').length > 0 || !!search;
  const list = useWish<History>('git.history', { ...where, search, ...filter, limit: most }, { on: 'git.*', keep: true });
  const open = list.data?.commits.find((c) => c.id === params.commit);
  const [undoing, setUndoing] = useState<{ what: What; commit: string }>();
  const undo = useAction<Where & { commit: string }, Commit>('git.commit.undo', { invalidate: ['git.status', 'git.history', 'git.news'], done: (c) => t('history.undone', { subject: display(c.subject) }) });
  const set = (p: Partial<Filter>) => { setMost(page); setF((x) => ({ ...x, ...p })); };
  const clear = () => { setF(noFilter); setParams({ search: undefined, of: undefined }); };
  const graph = useMemo(() => (narrowed ? null : lanes(list.data?.commits ?? [])), [list.data, narrowed]);
  return (
    <Page toolbar={
      <>
        <Toolbar label={t('tab.history')}><SearchInput label={t('history.search')} value={search} onChange={(v) => { setMost(page); setParams({ search: v, commit: undefined }, { replace: true }); }} /><Button aria-expanded={wide} onClick={() => setWide(!wide)}>{t('history.filter')}</Button></Toolbar>
        {wide && <div className="flex flex-wrap items-end gap-2 border-b border-line p-2">
          <Field label={t('history.author')}><TextInput value={f.author} onChange={(author) => set({ author })} /></Field>
          <Field label={t('history.since')}><TextInput type="date" value={f.since} onChange={(since) => set({ since })} /></Field>
          <Field label={t('history.until')}><TextInput type="date" value={f.until} onChange={(until) => set({ until })} /></Field>
          <Field label={t('history.file')}><TextInput mono value={f.path || path} onChange={(p) => { set({ path: p }); setParams({ of: undefined }, { replace: true }); }} /></Field>
          <Checkbox checked={f.every} onChange={(every) => set({ every })} label={t('history.every')} />
        </div>}
      </>}>
      {list.data?.short && <Deepen where={where} done={list.retry} />}
      <View state={list} isEmpty={(l) => l.commits.length === 0} search={narrowed ? { text: search || f.author || f.path || path || f.since || f.until, clear } : undefined} empty={{ icon: Clock, title: t('history.empty'), body: t('history.emptyBody') }}>
        {(l) => (
          <Split label={t('history.border')} size={440} min={260} detail={!!open} narrowBelow={680}
            start={<Table label={t('tab.history')} rows={l.commits} rowKey={(c) => c.id} fileName={false} sortedByServer onOpen={(c) => setParams({ commit: c.id, file: undefined })}
              onEnd={() => l.more && most < 1000 && setMost(most + page)}
              menu={([c]) => [
                ...(!narrowed && !f.every && c!.id === l.commits[0]!.id && unsent > 0 ? [{ label: t('history.undo'), icon: Undo2, run: () => undo.run({ ...where, commit: c!.id }) }] : []),
                { label: t('undo.title.commit'), icon: Undo2, run: () => setUndoing({ what: 'commit', commit: c!.id }) },
                { label: t('undo.title.since'), icon: RotateCcw, run: () => setUndoing({ what: 'since', commit: c!.id }) },
              ]}
              columns={[
                { id: 'subject', header: t('history.subject'), value: (c) => display(c.subject), sortable: false, cell: (c) => (
                  <span className="flex min-w-0 items-center gap-2">{graph && <Lane at={graph.get(c.id)} />}<span className="truncate">{display(c.subject)}</span>
                    {l.released?.[c.id] && <Badge tone={l.released[c.id] === 'live' ? 'success' : 'neutral'}>{t(l.released[c.id] === 'live' ? 'history.live' : 'history.released')}</Badge>}
                    {c.names.slice(0, 2).map((n) => <Badge key={n}>{display(n)}</Badge>)}</span>) },
                { id: 'at', header: t('history.at'), value: (c) => c.at, sortable: false, cell: (c) => <Time at={c.at} />, width: 120 },
                { id: 'author', header: t('history.author'), value: (c) => display(c.author), sortable: false, width: 120, hideBelow: 460 },
              ]} />}
            end={open ? <One key={open.id} where={where} commit={open} root={root} undo={(what) => setUndoing({ what, commit: open.id })} back={() => setParams({ commit: undefined })} /> : <Empty title={t('history.choose')} />} />
        )}
      </View>
      {undoing && <UndoDialog where={where} {...undoing} onClose={() => setUndoing(undefined)} />}
    </Page>
  );
}

interface At { lane: number; through: number[]; to: number[]; top: boolean }

/** Gives every commit a lane, so that branches and where they come together can be seen. */
export function lanes(commits: readonly Commit[]): Map<string, At> {
  const out = new Map<string, At>();
  const open: (string | undefined)[] = []; // the commit for which each lane waits
  for (const c of commits) {
    let lane = open.indexOf(c.id);
    const top = lane >= 0;
    if (!top) { lane = open.indexOf(undefined); if (lane < 0) lane = open.length; }
    const through = open.flatMap((id, i) => (id && id !== c.id ? [i] : []));
    open.forEach((id, i) => { if (id === c.id) open[i] = undefined; });
    const to = c.parents.map((p, k) => {
      let at = open.indexOf(p);
      if (at < 0) { at = k === 0 && !open[lane] ? lane : open.indexOf(undefined); if (at < 0) at = open.length; open[at] = p; }
      return at;
    });
    out.set(c.id, { lane, through, to, top });
  }
  return out;
}

const colours = ['text-accent', 'text-success', 'text-warning', 'text-danger', 'text-soft'];
function Lane({ at }: { at: At | undefined }) {
  if (!at) return null;
  const x = (n: number) => 6 + Math.min(n, 7) * 10;
  const width = x(Math.max(at.lane, ...at.through, ...at.to)) + 6;
  return (
    <svg aria-hidden width={width} height={28} className="-my-1 shrink-0" fill="none" strokeWidth={1.5}>
      {at.through.map((n) => <path key={`t${n}`} className={colours[n % 5]} stroke="currentColor" d={`M${x(n)} 0V28`} />)}
      {at.top && <path className={colours[at.lane % 5]} stroke="currentColor" d={`M${x(at.lane)} 0V14`} />}
      {at.to.map((n, i) => <path key={`p${i}`} className={colours[n % 5]} stroke="currentColor" d={`M${x(at.lane)} 14L${x(n)} 28`} />)}
      <circle className={colours[at.lane % 5]} cx={x(at.lane)} cy={14} r={3.5} fill="currentColor" />
    </svg>
  );
}

/** Only the newest part was copied to this server. */
function Deepen({ where, done }: { where: Where; done: () => void }) {
  const t = useT('git');
  const go = useRun<Where & { access?: Access }>('git.deepen', done);
  if (needsAccess(go.fault)) return <AccessGate fault={go.fault!} again={(access) => go.go({ ...where, access })} onClose={go.clear} />;
  return <div className="p-2"><Notice tone="info" title={t('history.short')} action={go.busy ? undefined : { label: t('history.deepen'), run: () => go.go(where) }}>{go.fault?.message}{go.job && <JobProgress job={go.job} />}</Notice></div>;
}

function One({ where, commit, root, undo, back }: { where: Where; commit: Commit; root: string; undo: (w: What) => void; back: () => void }) {
  const t = useT('git');
  const { params, setParams } = useWindow();
  const [then, setThen] = useState(false);
  const [branching, setBranching] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const files = useWish<FileChange[]>('git.commit.files', { ...where, commit: commit.id });
  const file = files.data?.find((f) => f.path === params.file);
  const diff = useWish<Diff>('git.diff', { ...where, commit: commit.id, path: file?.path ?? '', ...(file?.from && { from: file.from }) }, { enabled: !!file });
  return (
    <div className="p-(--pad)">
      <div className="flex flex-wrap items-center gap-2"><Button small variant="quiet" onClick={back}>{t('history.back')}</Button>
        <Button small icon={Undo2} onClick={() => undo('commit')}>{t('undo.title.commit')}</Button><Button small icon={RotateCcw} onClick={() => undo('since')}>{t('undo.title.since')}</Button><Button small icon={GitBranch} onClick={() => setBranching(true)}>{t('history.look')}</Button></div>
      <h2 className="mt-2 text-title font-semibold [overflow-wrap:anywhere]">{display(commit.subject)}</h2>
      {commit.body && <p className="mt-1 whitespace-pre-wrap [overflow-wrap:anywhere]">{commit.body.split('\n').map(display).join('\n')}</p>}
      <div className="my-3"><KeyValue items={[{ label: t('history.author'), value: `${display(commit.author)}${commit.email ? ` <${display(commit.email)}>` : ''}` }, { label: t('history.at'), value: <Time at={commit.at} as="dateTime" /> }, { label: t('history.id'), value: <span className="font-mono">{commit.short}</span>, copy: commit.id }]} /></div>
      <View state={files} skeleton="text" isEmpty={(l) => l.length === 0} empty={{ title: t('history.noFiles') }}>
        {(l) => <ul className="mb-3">{l.map((f) => <li key={f.path} className="flex items-center gap-2 py-0.5"><Badge>{t(`kind.${f.kind}`)}</Badge><Button small variant="quiet" aria-pressed={f === file} onClick={() => setParams({ file: f === file ? undefined : f.path }, { replace: true })}>{display(f.path)}</Button></li>)}</ul>}
      </View>
      {file && <>
        <div className="mb-2 flex flex-wrap gap-2">
          {file.kind !== 'deleted' && <Button small icon={FileClock} onClick={() => setThen(true)}>{t('then.show')}</Button>}
          {file.kind !== 'deleted' && <Button small icon={RotateCcw} onClick={() => setRestoring(true)}>{t('undo.title.file')}</Button>}
          <Button small icon={Clock} onClick={() => setParams({ of: file.path, commit: undefined, file: undefined })}>{t('history.ofFile')}</Button>
          {file.kind !== 'deleted' && <Button small icon={UserRoundSearch} onClick={() => setParams({ origin: file.path })}>{t('origin.title')}</Button>}
        </div>
        <View state={diff} skeleton="text">{(d) => <DiffView diff={d} />}</View>
      </>}
      {then && file && <ThenDialog where={where} path={file.path} commit={commit} onClose={() => setThen(false)} />}
      {restoring && file && <UndoDialog where={where} what="file" commit={commit.id} path={file.path} onClose={() => setRestoring(false)} />}
      {branching && root && <SwitchDialog where={where} branch={`look-${commit.short}`} from={commit.id} unsaved={0} onClose={() => setBranching(false)} />}
    </div>
  );
}

function ThenDialog({ where, path, commit, onClose }: { where: Where; path: string; commit: Commit; onClose: () => void }) {
  const t = useT('git');
  const then = useWish<Then>('git.file.then', { ...where, path, commit: commit.id });
  return (
    <Dialog open size="large" onClose={onClose} title={t('then.title', { name: display(baseName(path)), id: commit.short })}>
      <View state={then} skeleton="text">{(x) => (x.binary ? <p>{t('diff.binary')}</p> : <div className="flex flex-col gap-2">{x.cut && <Notice tone="info">{t('then.cut')}</Notice>}<pre tabIndex={0} aria-label={display(path)} className="max-h-[60vh] overflow-auto rounded-sm bg-sunken p-2 text-small">{x.text.split('\n').map(display).join('\n')}</pre><div><Button small onClick={() => saveText(baseName(path), x.text)}>{t('then.save')}</Button></div></div>)}</View>
    </Dialog>
  );
}

/** Who wrote each line of a file, and why. */
export function OriginView({ where, path, line, back }: { where: Where; path: string; line?: number; back: () => void }) {
  const t = useT('git');
  const { setParams } = useWindow();
  const [every, setEvery] = useState(false);
  const [at, setAt] = useState<{ commit: string; path: string }>();
  const from = line && line > 200 ? line - 100 : 1;
  const o = useWish<Origins>('git.origin', { ...where, path, ...at, ...(every && { all: true }), ...(from > 1 && !at && { from }) }, { on: 'git.*' });
  const skip = useAction<Where & { commit: string }>('git.origin.skip', { invalidate: 'git.origin', done: () => t('origin.skipped'), undo: (_, i) => ({ action: 'git.origin.skip', input: { ...i, off: true } }) });
  const first = from > 1 && !at ? from : 1;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Toolbar label={t('origin.title')}><Button small variant="quiet" onClick={at ? () => setAt(undefined) : back}>{t('file.back')}</Button><strong className="min-w-0 truncate font-mono text-small">{display(path)}</strong><Toolbar.Space />
        {!!o.data?.skipped && <Checkbox checked={every} onChange={setEvery} label={t('origin.all', { count: o.data.skipped })} />}</Toolbar>
      {o.data?.short && <div className="p-2"><Notice tone="info">{t('origin.short')}</Notice></div>}
      <div className="min-h-0 flex-1 overflow-auto p-(--pad)">
        <View state={o} skeleton="text" isEmpty={(x) => x.lines.length === 0} empty={{ title: t('origin.empty') }}>
          {(x) => <ol>{x.blocks.map((b) => {
            const c = x.commits[b.commit];
            const real = !!c;
            return (
              <li key={b.line} className={`border-t border-line py-1 ${line && line >= b.line && line < b.line + b.count ? 'bg-accent/10' : ''}`}>
                <div className="flex flex-wrap items-center gap-2 text-small text-soft">
                  {real ? <><Button small variant="quiet" onClick={() => setParams({ origin: undefined, tab: 'history', commit: c.id, search: undefined, of: path })}><span className="max-w-60 truncate">{display(c.subject)}</span></Button><span>{display(c.author)}</span><Time at={c.at} />
                    {c.parents.length > 0 && <Button small variant="quiet" onClick={() => setAt({ commit: c.parents[0]!, path: b.path })}>{t('origin.before')}</Button>}<Button small variant="quiet" onClick={() => skip.run({ ...where, commit: c.id })}>{t('origin.skip')}</Button></> : <span>{t('origin.own')}</span>}
                </div>
                <pre className="overflow-x-auto text-small">{x.lines.slice(b.line - first, b.line - first + b.count).map((l, i) => <div key={i}><span aria-hidden className="inline-block w-12 pe-3 text-end text-soft select-none">{b.line + i}</span>{display(l)}</div>)}</pre>
              </li>
            );
          })}</ol>}
        </View>
      </div>
    </div>
  );
}

/** Copies that NOVA made before something was thrown away or changed. */
export function PointsTab({ where }: { where: Where }) {
  const t = useT('git');
  const list = useWish<Point[]>('git.points', where, { on: 'git.*' });
  const back = useAction<Where & { point: string }, { files: number }>('git.restore', { invalidate: ['git.status', 'git.diff', 'git.points', 'git.history', 'git.branches', 'git.asides'], done: () => t('points.done') });
  return (
    <div className="h-full p-(--pad)">
      <Section title={t('tab.points')} description={t('points.body')}>
        <View state={list} isEmpty={(l) => l.length === 0} empty={{ icon: Clock, title: t('points.empty') }}>
          {(l) => (
            <ul className="flex flex-col divide-y divide-line">
              {l.map((p) => (
                <li key={p.id} className="flex flex-wrap items-center gap-3 py-2">
                  <span className="min-w-0 flex-1"><span className="block">{t(`points.why.${p.why}`)}</span><span className="block truncate text-small text-soft">{[p.name && display(p.name), p.paths.length ? p.paths.slice(0, 5).map(display).join(', ') : display(p.branch)].filter(Boolean).join(' · ')}</span></span>
                  <Time at={p.at} />
                  <Button small icon={RotateCcw} busy={back.busy} onClick={() => back.run({ ...where, point: p.id })}>{t('points.go')}</Button>
                </li>
              ))}
            </ul>
          )}
        </View>
      </Section>
    </div>
  );
}
