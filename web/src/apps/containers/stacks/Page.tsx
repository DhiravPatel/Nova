import { ArrowLeft, Boxes, History, Pencil, Plus, RefreshCw, SquareArrowOutUpRight, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { listApps, openApp, useCan, useRun, useWindow, useWish } from '@/sdk';
import { Badge, Button, Code, IconButton, JobProgress, List, Menu, Notice, Page, SearchInput, State, Table, Tabs, Time, Toolbar, View, type MenuItem } from '@/ui';
import type { Live } from '../types.ts';
import { Edit, type Wrote } from './Edit.tsx';
import { Body, Scroll } from '../frame.tsx';
import { DoneView, FilesDiff, PartState, PlanView } from './parts.tsx';
import { again, type Checked, type PartDone, type Stack, type StackDetail, type Version, type Wish } from './types.ts';

const on = ['stack.*', 'container.*'];
const key = (s: { engine: string; name: string }) => `${s.engine}/${s.name}`;

/** Stacks: several containers that one file describes. */
export default function Stacks() {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const may = useCan('stacks.manage');
  const list = useWish<{ stacks: Stack[] }>('stacks.list', {}, { on });
  const look = useWish<Live>('containers.list', {}, { on: ['engine.*'] });
  const engines = (look.data?.engines ?? []).filter((e) => e.use === 'full');
  const removal = useRemoval(() => setParams({ stack: undefined, page: undefined }));
  const chosen = String(params.stack ?? '');
  const back = () => setParams({ stack: undefined, page: undefined, version: undefined });
  const open = (engine: string, name: string) => setParams({ stack: `${engine}/${name}`, page: undefined, version: undefined });
  const at = list.data?.stacks.find((s) => key(s) === chosen);
  const [wrote, setWrote] = useState<Wrote>();

  if (params.page === 'new' && may) {
    return (
      <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('stacks.back')} onClick={back} /><h2 className="font-semibold">{at ? t('stacks.takeName', { name: at.name }) : t('stacks.new')}</h2></Toolbar>}>
        {look.data && !engines.length ? <div className="p-(--pad)"><Notice tone="warning" title={t('create.noEngine')}>{t('create.noEngineBody')}</Notice></div> : look.data && (!chosen || at) && (
          <Scroll>
            {at && <div className="mx-auto max-w-4xl px-(--pad) pt-(--pad)"><Notice title={t('stacks.takeTitle')}>{t('stacks.takeBody', { files: at.files.join(', ') || at.folder || '–' })}</Notice></div>}
            <Edit engines={engines} take={at && { name: at.name, engine: at.engine }} done={(name, engine, w) => { setWrote(w); open(engine, name); }} back={back} />
          </Scroll>
        )}
      </Page>
    );
  }
  if (chosen) return <One key={chosen} which={chosen} seen={at} engines={engines} back={back} removal={removal} wrote={wrote} setWrote={setWrote} />;
  return <All list={list} may={may} open={open} removal={removal} canCreate={engines.length > 0} />;
}

type Removal = ReturnType<typeof useRemoval>;

function useRemoval(done: () => void) {
  const t = useT('ctr');
  const [kept, setKept] = useState<{ name: string; volumes: string[] } | null>(null);
  const [name, setName] = useState('');
  const run = useRun<{ engine: string; name: string }, { kept: string[] }>('stacks.remove', (o) => { setKept({ name, volumes: o.kept }); done(); }, (i) => ({ title: t('stacks.removeTitle', { name: i.name }), body: t('stacks.removeBody'), verb: t('stacks.removeVerb', { name: i.name }), keep: t('stacks.removeKeep') }));
  return {
    busy: run.busy,
    go: (s: Stack) => { setName(s.name); setKept(null); void run.go({ engine: s.engine, name: s.name }); },
    view: (
      <>
        {run.job && <div className="p-(--pad)"><JobProgress job={run.job} /></div>}
        {run.fault && <div className="p-(--pad)"><Notice tone="danger" title={run.fault.message} onClose={run.clear}>{run.fault.next}{Object.entries((run.fault.data?.['failed'] ?? {}) as Record<string, string>).map(([n, why]) => <p key={n}>{n}: {why}</p>)}</Notice></div>}
        {kept && <div className="p-(--pad)"><Notice tone="success" title={t('stacks.removed', { name: kept.name })} onClose={() => setKept(null)}>{kept.volumes.length > 0 && t('stacks.removedKept', { names: kept.volumes.join(', '), count: kept.volumes.length })}</Notice></div>}
      </>
    ),
  };
}

function StackState({ s }: { s: Stack }) {
  const t = useT('ctr');
  return <State tone={s.all === 0 ? 'off' : s.running === s.all ? 'success' : s.running === 0 ? 'off' : 'warning'}>{s.all === 0 ? t('stacks.noContainers') : t('stacks.running', { running: s.running, all: s.all })}</State>;
}

function All({ list, may, open, removal, canCreate }: { list: ReturnType<typeof useWish<{ stacks: Stack[] }>>; may: boolean; open: (e: string, n: string) => void; removal: Removal; canCreate: boolean }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const [search, setSearch] = useState('');
  const create = () => setParams({ page: 'new' });
  const why = may ? undefined : t('no.right');
  const menu = ([s]: Stack[]): MenuItem[] => (!s ? [] : [
    { label: t('open'), icon: SquareArrowOutUpRight, run: () => open(s.engine, s.name) },
    ...(s.version ? [{ label: t('stacks.edit'), icon: Pencil, run: () => setParams({ stack: key(s), page: 'file' }), disabledReason: why ?? (s.owner ? t('stacks.owner') : undefined) }] : [{ label: t('stacks.take'), icon: Pencil, run: () => setParams({ stack: key(s), page: 'new' }), disabledReason: why }]),
    'divider', { label: t('stacks.remove'), icon: Trash2, danger: true, run: () => removal.go(s), disabledReason: why ?? (s.owner ? t('stacks.owner') : undefined) },
  ]);
  return (
    <Page toolbar={<Toolbar label={t('bar')}><SearchInput value={search} onChange={setSearch} label={t('stacks.search')} /><Toolbar.Space />{may && canCreate && <Button variant="primary" icon={Plus} onClick={create}>{t('stacks.new')}</Button>}</Toolbar>}>
      <Body head={removal.view}>
      <View state={list} isEmpty={(d) => !d.stacks.length} empty={{ icon: Boxes, title: t('stacks.none'), body: t('stacks.noneBody'), action: may && canCreate ? { label: t('stacks.new'), run: create } : undefined }}
        search={search && list.data && !found(list.data.stacks, search).length ? { text: search, clear: () => setSearch('') } : undefined}>
        {(d) => (
          <Table label={t('section.stacks')} rows={found(d.stacks, search)} rowKey={key} onOpen={(s) => open(s.engine, s.name)} menu={menu} fileName="stacks" summary={t('stacks.count', { count: d.stacks.length })} columns={[
            { id: 'name', header: t('col.name'), value: (s) => s.name, sortable: true, cell: (s) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{s.title || s.name}</span>{!s.version && <Badge>{t('stacks.onlySeen')}</Badge>}{s.owner && <Badge>{t('stacks.fromStore')}</Badge>}</span> },
            { id: 'state', header: t('col.state'), value: (s) => `${s.running}/${s.all}`, width: 190, cell: (s) => <StackState s={s} /> },
            { id: 'services', header: t('stacks.parts'), value: (s) => s.services.join(', '), hideBelow: 760 },
            { id: 'version', header: t('stacks.version'), value: (s) => s.version || null, width: 90, align: 'end', sortable: true, hideBelow: 620 },
            { id: 'at', header: t('stacks.at'), value: (s) => s.at ?? null, width: 130, sortable: true, hideBelow: 520, cell: (s) => <Time at={s.at} /> },
          ]} />
        )}
      </View>
      </Body>
    </Page>
  );
}
const found = (l: Stack[], text: string) => l.filter((s) => [s.name, s.title, ...s.services].some((x) => x?.toLowerCase().includes(text.trim().toLowerCase())));

function One({ which, seen, engines, back, removal, wrote, setWrote }: { wrote?: Wrote; setWrote: (w?: Wrote) => void; which: string; seen?: Stack; engines: Live['engines'] & object; back: () => void; removal: Removal }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const may = useCan('stacks.manage');
  const cut = which.indexOf('/');
  const ref = { engine: which.slice(0, cut), name: which.slice(cut + 1) };
  const known = !seen || seen.version > 0;
  const state = useWish<StackDetail>('stacks.get', ref, { on: ['stack.*'], enabled: may && known });
  const d = state.data;
  const tab = ['file', 'versions'].includes(String(params.page)) ? String(params.page) : 'parts';
  const own = !!seen?.owner || !!d?.owner;
  const update = useUpdate();
  const bar = (
    <Toolbar label={t('bar')}>
      <IconButton icon={ArrowLeft} label={t('stacks.back')} onClick={back} /><h2 className="min-w-0 truncate font-semibold">{d?.title || ref.name}</h2>{seen && <StackState s={seen} />}<Toolbar.Space />
      {seen && may && (
        <Menu trigger={<Button>{t('actions')}</Button>} align="end" label={t('actionsFor', { name: ref.name })} items={[
          { label: t('stacks.newer'), icon: RefreshCw, disabledReason: own ? t('stacks.owner') : !d ? t('stacks.takeFirst') : undefined, run: () => d && update.go({ ...again(d), pull: true }) },
          'divider', { label: t('stacks.remove'), icon: Trash2, danger: true, disabledReason: own ? t('stacks.owner') : undefined, run: () => removal.go(seen) },
        ]} />
      )}
    </Toolbar>
  );
  if (!may || !known) {
    return (
      <Page toolbar={bar}><Scroll>{removal.view}
        <div className="flex flex-col gap-4 p-(--pad)">
          {known ? <Notice title={t('stacks.noRight')}>{t('stacks.noRightBody')}</Notice> : <Notice title={t('stacks.seenTitle')} action={may ? { label: t('stacks.take'), run: () => setParams({ page: 'new' }) } : undefined}>{t('stacks.seenBody', { files: seen?.files.join(', ') || '–' })}</Notice>}
          <List label={t('stacks.parts')} items={seen?.services ?? []} itemKey={(s) => s} render={(s) => s} />
        </div>
      </Scroll></Page>
    );
  }
  return (
    <Page toolbar={bar}>
      <Body head={<>{removal.view}{update.view}{wrote && <div className="p-(--pad)"><Notice tone="success" title={t('stacks.wrote', { names: wrote.files.join(', ') })} onClose={() => setWrote()} action={listApps().some((a) => a.id === 'git') ? { label: t('stacks.wroteGo'), run: () => openApp('git', { project: wrote.project }) } : undefined}>{t('stacks.wroteBody')}</Notice></div>}</>}>
      <View state={state} skeleton="text">
        {(x) => (
          <Tabs label={ref.name} value={tab} onChange={(v) => setParams({ page: v === 'parts' ? undefined : v, version: undefined })} tabs={[{ id: 'parts', label: t('stacks.parts'), icon: Boxes }, { id: 'file', label: t('stacks.file'), icon: Pencil }, { id: 'versions', label: t('stacks.versions'), icon: History }]}>
            {tab === 'parts' ? <Parts d={x} /> : tab === 'versions' ? <Versions d={x} own={own} update={update} />
              : own ? <div className="p-(--pad)"><Notice title={t('stacks.owner')} /><FileText d={x} /></div>
                : engines.length ? <Edit old={x} engines={engines} done={(_n, _e, w) => { setWrote(w); setParams({ page: undefined }); }} back={() => setParams({ page: undefined })} /> : <div className="p-(--pad)"><Notice tone="warning" title={t('no.view')} /><FileText d={x} /></div>}
          </Tabs>
        )}
      </View>
      </Body>
    </Page>
  );
}

const FileText = ({ d }: { d: StackDetail }) => <>{d.current.files?.map((f) => <pre key={f.name} tabIndex={0} aria-label={f.name} className="mt-3 overflow-auto rounded-md border border-line bg-sunken p-3 font-mono text-small">{f.text}</pre>)}</>;

type Update = ReturnType<typeof useUpdate>;
/** Carries out a stack without opening its file: newer images, or an earlier version. */
function useUpdate() {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const run = useRun<Wish>('stacks.apply', () => setParams({ page: undefined, version: undefined }), (i) => ({
    title: t(i.from ? 'stacks.backTitle' : 'stacks.newerTitle', { name: i.name, version: i.from ?? 0 }), body: t(i.from ? 'stacks.backBody' : 'stacks.newerBody'), verb: i.from ? t('stacks.backVerb', { version: i.from }) : t('stacks.updateName', { name: i.name }), keep: t('stacks.leave'),
  }));
  const f = run.fault;
  const parts = (f?.data?.['parts'] ?? []) as PartDone[];
  return {
    busy: run.busy, go: (w: Wish) => void run.go(w),
    view: (
      <>
        {run.job && <div className="p-(--pad)"><JobProgress job={run.job} /></div>}
        {f && <div className="p-(--pad)"><Notice tone="danger" title={f.message} onClose={run.clear} action={['CTR-22-E2', 'CTR-GUARD-ASKS'].includes(f.code) ? { label: t('stacks.decide'), run: () => { run.clear(); setParams({ page: 'file' }); } } : undefined}><p>{f.next}</p>{parts.length > 0 && <div className="mt-2 text-ink"><DoneView parts={parts} /></div>}</Notice></div>}
      </>
    ),
  };
}

/** What runs, compared with the file. */
function Parts({ d }: { d: StackDetail }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const wishes = again(d);
  const state = useWish<Checked>('stacks.check', wishes, { on: ['container.*', 'stack.*'], keep: true });
  return (
    <View state={state} skeleton="rows">
      {(c) => {
        const open = c.plan?.parts.filter((p) => !['keep', 'orphan'].includes(p.action)) ?? [];
        return (
          <div className="flex flex-col gap-4 p-(--pad)">
            <p className="text-soft">{t('stacks.lastBy', { version: d.version, by: d.by ?? 'NOVA' })} <Time at={d.at} /></p>
            {c.issues.some((i) => !i.hint) && <Notice tone="warning" title={t('stacks.cannotRead')} action={{ label: t('stacks.edit'), run: () => setParams({ page: 'file' }) }}>{c.issues.find((i) => !i.hint)!.message}</Notice>}
            {open.length > 0 && <Notice tone="warning" title={t('stacks.differs')} action={{ label: t('stacks.look'), run: () => setParams({ page: 'file' }) }}>{t('stacks.differsBody')}</Notice>}
            {c.plan && (
              <List label={t('stacks.parts')} items={c.plan.parts} itemKey={(p) => p.service} render={(p) => (
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <div className="min-w-0 flex-1 basis-60"><p className="font-semibold [overflow-wrap:anywhere]">{p.service}</p><p className="text-small text-soft"><Code>{p.image}</Code></p></div>
                  {p.container ? <State tone={p.running ? 'success' : 'off'}>{t(p.running ? 'stacks.isRunning' : 'stacks.isStopped')}</State> : <State tone="off">{t('stacks.noContainer')}</State>}
                  {p.action === 'orphan' && <Badge tone="warning">{t('stacks.action.orphan')}</Badge>}{p.byHand && <Badge tone="warning">{t('stacks.byHand')}</Badge>}
                  {p.container && <Button small aria-label={t('successor', { name: p.container.name })} onClick={() => setParams({ container: p.container!.id, tab: 'overview' })}>{t('open')}</Button>}
                </div>
              )} />
            )}
          </div>
        );
      }}
    </View>
  );
}

/** Every version that was carried out, and the way back to one. */
function Versions({ d, own, update }: { d: StackDetail; own: boolean; update: Update }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const n = Number(params.version ?? 0);
  return (
    <div className="p-(--pad)">
      {n > 0 && n !== d.version && <Earlier d={d} n={n} own={own} update={update} />}
      <List label={t('stacks.versions')} items={d.versions} itemKey={(v) => String(v.n)} render={(v: Version) => (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <div className="min-w-0 flex-1 basis-60">
            <p className="flex items-center gap-2 font-semibold">{t('stacks.versionNo', { version: v.n })}{v.n === d.version && <Badge tone="success">{t('stacks.current')}</Badge>}</p>
            <p className="text-small text-soft"><Time at={v.at} />, {v.by}</p>
            <p className="flex flex-wrap gap-x-3 text-small">{Object.entries(v.result).map(([s, x]) => <span key={s} className="flex items-center gap-1">{s} <PartState state={x} /></span>)}</p>
          </div>
          {v.n !== d.version && <Button small aria-label={t('stacks.compareNo', { version: v.n })} onClick={() => setParams({ version: String(v.n) })}>{t('stacks.compare')}</Button>}
        </div>
      )} />
    </div>
  );
}

function Earlier({ d, n, own, update }: { d: StackDetail; n: number; own: boolean; update: Update }) {
  const t = useT('ctr');
  const old = useWish<StackDetail>('stacks.get', { engine: d.engine, name: d.name, version: n });
  const wish: Wish = { ...again(d), from: n };
  const plan = useWish<Checked>('stacks.check', wish, { enabled: !own });
  return (
    <section className="mb-6 flex flex-col gap-3 rounded-md border border-line p-4">
      <h3 className="font-semibold">{t('stacks.toVersion', { version: n })}</h3>
      <View state={old} skeleton="text">{(o) => <FilesDiff before={d.current.files ?? []} after={o.current.files ?? []} />}</View>
      {!own && <View state={plan} skeleton="text">{(c) => (c.plan ? <PlanView plan={c.plan} /> : <Notice tone="warning" title={t('stacks.cannotRead')}>{c.issues[0]?.message}</Notice>)}</View>}
      <p className="text-small text-soft">{t('stacks.backData')}</p>
      <div><Button disabledReason={own ? t('stacks.owner') : plan.data?.plan ? undefined : t('stacks.checking')} busy={update.busy} onClick={() => update.go(wish)}>{t('stacks.goBack', { version: n })}</Button></div>
    </section>
  );
}
