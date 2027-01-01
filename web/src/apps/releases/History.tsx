import { GitCompareArrows, Rocket, Undo2 } from 'lucide-react';
import { useMemo, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, notifyFault, openApp, toFault, useWish, wish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Card, Disclosure, Empty, EnvLabel, Graph, List, Page, PlainTable, Section, Select, SearchInput, State, Table, Time, Toolbar, useSize, View, type MenuItem, type Point } from '@/ui';
import { CommitList } from './Release.tsx';
import type { App, Compared, Curves, Mark, Run, Runs, RunState, Versions } from './types.ts';
import { events, has, langName, nameOf, RunMark, servesIn, titleOf, useNow, useParams, whole } from './work.tsx';

const DAY = 86_400_000;
const periods = [1, 7, 30, 90] as const;
const results: RunState[] = ['done', 'failed', 'reversed', 'stopped', 'running'];
const PAGE = 100;
const lasted = (r: Run) => (r.endedAt ? Date.parse(r.endedAt) - Date.parse(r.startedAt) : undefined);

export function History({ app }: { app: App }) {
  const t = useT('dep');
  const { p, set } = useParams();
  const days = periods.find((d) => d === Number(p.days));
  const from = useMemo(() => (days ? new Date(Math.floor(Date.now() / 60_000) * 60_000 - days * DAY).toISOString() : undefined), [days]);
  const filter = { ...(p.env && { env: p.env }), ...(p.result && { result: p.result }), ...(p.person && { person: p.person }), ...(from && { from }), ...(p.search && { search: p.search }) };
  const filtered = Object.keys(filter).length > 0;
  const input = { app: app.id, ...filter, limit: PAGE };
  const state = useWish<Runs>('releases.list', input, { on: events, keep: true });
  // Older pages stay as they were loaded; the newest one follows the events.
  const key = JSON.stringify(input);
  const [old, setOld] = useState<{ key: string } & Runs>();
  const busy = useRef(false);
  const rest = old?.key === key ? old : undefined;
  const all = (first: Run[]) => (rest ? [...new Map([...rest.runs, ...first].map((r) => [r.id, r])).values()].sort((a, b) => b.startedAt.localeCompare(a.startedAt)) : first);
  const further = async (shown: Run[]) => {
    if (busy.current) return;
    busy.current = true;
    try {
      const x = await wish<Runs>('releases.list', { ...input, after: shown.at(-1)!.id });
      setOld({ key, runs: [...shown, ...x.runs], more: x.more && x.runs.length > 0 });
    } catch (e) {
      notifyFault(toFault(e));
    } finally {
      busy.current = false;
    }
  };
  // Names for the choice; they stay while a filter hides their runs.
  const people = useRef(new Set<string>());
  state.data?.runs.forEach((r) => r.person && people.current.add(r.person));
  const put = (x: Record<string, string | undefined>) => set(x, { replace: true });
  const clear = () => put({ env: undefined, result: undefined, person: undefined, days: undefined, search: undefined });
  if (p.a || p.b) return <Compare app={app} />;
  return (
    <Page toolbar={
      <Toolbar label={t('history.filter')}>
        <Select small label={t('env.title')} value={p.env ?? ''} onChange={(v) => put({ env: v || undefined })} options={[{ value: '', label: t('history.anyEnv') }, ...app.envs.map((e) => ({ value: e.name, label: display(e.label) }))]} />
        <Select small label={t('history.result')} value={p.result ?? ''} onChange={(v) => put({ result: v || undefined })} options={[{ value: '', label: t('history.anyResult') }, ...results.map((value) => ({ value, label: t(`run.state.${value}`) }))]} />
        <Select small label={t('history.person')} value={p.person ?? ''} onChange={(v) => put({ person: v || undefined })} options={[{ value: '', label: t('history.anyPerson') }, ...[...new Set([...people.current, ...(p.person ? [p.person] : [])])].map((x) => ({ value: x, label: display(x) }))]} />
        <Select small label={t('history.period')} value={days ? String(days) : ''} onChange={(v) => put({ days: v || undefined })} options={[{ value: '', label: t('history.always') }, ...periods.map((d) => ({ value: String(d), label: t('history.days', { count: d }) }))]} />
        <SearchInput landmark={false} label={t('history.search')} value={p.search ?? ''} onChange={(v) => put({ search: v || undefined })} />
        <Toolbar.Space />
        <Button icon={GitCompareArrows} onClick={() => set({ a: 'former', b: 'newest' })}>{t('compare.open')}</Button>
      </Toolbar>
    }>
      <View state={state} isEmpty={(d) => !d.runs.length} empty={filtered ? { title: t('history.noMatch'), action: { label: t('history.clear'), run: clear } } : { icon: Rocket, title: t('history.empty') }}>
        {(d) => (
          <div className="flex h-full min-h-0 flex-col">
            <div className="shrink-0 border-b border-line px-(--pad) py-1"><Disclosure title={t('line.title')}><TimeLine app={app} env={p.env} /></Disclosure></div>
            <div className="min-h-0 flex-1"><RunList app={app} runs={all(d.runs)} onEnd={(rest ? rest.more : d.more) ? () => void further(all(d.runs)) : undefined} /></div>
          </div>
        )}
      </View>
    </Page>
  );
}

/** Errors, load and slowness on one time line with the releases and alerts (DEP-15). */
function TimeLine({ app, env }: { app: App; env?: string }) {
  const t = useT('dep');
  const { go } = useParams();
  const at = app.envs.find((e) => e.name === env) ?? app.envs.find((e) => e.live && e.values === 'production') ?? app.envs.find((e) => e.live) ?? app.envs[0];
  const state = useWish<Curves>('releases.look', { app: app.id, env: at?.name }, { enabled: !!at });
  const markWord = (m: Mark) => t(`line.mark.${m.kind}`, { title: display(m.title) });
  return (
    <div className="max-h-96 overflow-y-auto">
      <View state={state} isEmpty={(d) => !d.points.length} empty={{ title: t('line.empty'), body: t('line.emptyBody') }}>
        {(d) => {
          const points = (f: (x: Curves['points'][number]) => number | null): Point[] => d.points.map((x) => [Date.parse(x.at), f(x)] as const);
          const marks = d.marks.map((m) => ({ at: Date.parse(m.at), label: markWord(m) }));
          return (
            <div className="flex flex-col gap-4 pb-2">
              {at && <p><EnvLabel label={display(at.label)} colour={at.colour} kind={at.values} /></p>}
              <Graph label={t('line.errors')} height={110} min={0} area series={[{ id: 'errors', name: t('line.errors'), points: points((x) => x.errors) }]} value={(v) => format.percent(v / 100, 1)} marks={marks} />
              <Graph label={t('line.load')} height={110} min={0} series={[{ id: 'load', name: t('line.load'), points: points((x) => x.requests) }]} value={(v) => format.number(v)} marks={marks} />
              <Graph label={t('line.speed')} height={110} min={0} series={[{ id: 'speed', name: t('line.speed'), points: points((x) => (x.requests ? x.ms : null)) }]} value={format.duration} marks={marks} />
              {d.marks.length > 0 && (
                <div>
                  <p className="text-small text-soft">{t('line.marks')}</p>
                  <List label={t('line.marks')} items={d.marks} itemKey={(m) => `${m.at} ${m.title}`} onOpen={(m) => (m.run ? go({ run: m.run }) : m.alert && has('alerts') ? openApp('alerts', { alert: m.alert }) : undefined)}
                    render={(m) => <span className="flex flex-wrap gap-2"><State tone={m.kind === 'alert' ? 'danger' : m.kind === 'back' ? 'warning' : 'info'}>{markWord(m)}</State><Time at={m.at} as="dateTime" /></span>} />
                </div>
              )}
            </div>
          );
        }}
      </View>
    </div>
  );
}

function RunList({ app, runs, onEnd }: { app: App; runs: Run[]; onEnd?: () => void }) {
  const t = useT('dep');
  const { go, set } = useParams();
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  useNow(true, 60_000);
  const deploy = can('apps.deploy');
  const open = (r: Run) => go({ run: r.id });
  const envOf = (r: Run) => app.envs.find((e) => e.name === r.env);
  const mark = (r: Run) => { const e = envOf(r); return e ? <span className="flex"><EnvLabel label={display(e.label)} colour={e.colour} kind={e.values} /></span> : <span className="text-soft">{display(r.envLabel)}</span>; };
  const by = (r: Run) => (r.person ? display(r.person) : t(`run.origin.${r.origin}`));
  /** Only what worked once and does not run there already. */
  const back = (r: Run) => { const x = whole(r.release); const e = envOf(r); return deploy && x && x.worked && x.state !== 'removed' && e?.live && e.live.id !== x.id && r.kind !== 'trial' ? () => set({ ask: 'back', env: r.env, from: x.id }) : undefined; };
  const now = (r: Run) => { const l = r.state === 'failed' ? [] : servesIn(app, r.release).filter((e) => e.name === r.env); return l.length > 0 && <Badge tone="success">{t('history.live')}</Badge>; };
  const name = (r: Run) => <span className="flex min-w-0 items-center gap-2"><span className="truncate" title={titleOf(r.release)}>{titleOf(r.release)}</span>{now(r)}</span>;
  const menu = ([r]: Run[]): MenuItem[] => {
    if (!r) return [];
    const x = whole(r.release);
    const former = whole(r.former);
    const undo = back(r);
    return [
      { label: t('history.steps'), run: () => open(r) },
      ...(undo ? [{ label: t('back.verb', { release: nameOf(r.release) }), icon: Undo2, run: undo }] : []),
      ...(x && former ? [{ label: t('compare.former'), icon: GitCompareArrows, run: () => set({ a: former.id, b: x.id }) }] : []),
    ];
  };
  return (
    <div ref={box} className="h-full">
      {!width ? null : width < 640 ? (
        <div className="h-full overflow-auto p-(--pad)">
          <h2 className="sr-only">{t('history.title')}</h2>
          <ul aria-label={t('history.title')} className="flex flex-col gap-3">
            {runs.map((r) => { const undo = back(r); return (
              <li key={r.id}><Card title={titleOf(r.release)} onOpen={() => open(r)}>
                <p className="flex flex-wrap items-center gap-2"><RunMark run={r} />{mark(r)}{now(r)}</p>
                <p className="text-small text-soft">{t(`run.word.${r.kind}`)}, {by(r)}, <Time at={r.startedAt} /></p>
                {undo && <div className="relative z-1"><Button small icon={Undo2} onClick={undo}>{t('back.verb', { release: nameOf(r.release) })}</Button></div>}
              </Card></li>
            ); })}
          </ul>
          {onEnd && <div className="mt-3"><Button onClick={onEnd}>{t('history.more')}</Button></div>}
        </div>
      ) : (
        <Table<Run> label={t('history.title')} rows={runs} rowKey={(r) => r.id} onOpen={open} menu={menu} onEnd={onEnd} fileName={`${app.name}-releases`} summary={t('history.count', { count: runs.length })} columns={[
          { id: 'release', header: t('col.release'), value: (r) => titleOf(r.release), cell: name },
          { id: 'state', header: t('col.result'), value: (r) => t(`run.state.${r.state}`), width: 150, cell: (r) => <RunMark run={r} /> },
          { id: 'kind', header: t('col.kind'), value: (r) => t(`run.word.${r.kind}`), width: 140, hideBelow: 900 },
          { id: 'env', header: t('col.env'), value: (r) => r.envLabel, width: 130, cell: mark },
          { id: 'by', header: t('col.by'), value: by, width: 130, hideBelow: 760 },
          { id: 'took', header: t('col.took'), value: lasted, width: 100, align: 'end', hideBelow: 820, cell: (r) => { const x = lasted(r); return x === undefined ? '–' : format.duration(x); } },
          { id: 'at', header: t('col.at'), value: (r) => r.startedAt, width: 130, cell: (r) => <Time at={r.startedAt} /> },
        ]} />
      )}
    </div>
  );
}

/** Two releases beside each other: code, names of settings, packages, languages, image. */
function Compare({ app }: { app: App }) {
  const t = useT('dep');
  const { p, set } = useParams();
  const versions = useWish<Versions>('releases.versions', { app: app.id });
  const list = versions.data?.releases ?? [];
  const pick = (v: string | undefined, usual: number) => (list.find((r) => r.id === v) ?? list[usual])?.id ?? '';
  const a = pick(p.a, 1);
  const b = pick(p.b, 0);
  const state = useWish<Compared>('releases.compare', { app: app.id, a, b }, { enabled: !!a && !!b && a !== b });
  const options = list.map((r) => ({ value: r.id, label: titleOf(r), hint: format.dateTime(r.createdAt) }));
  const fromTo = (l: { name: string; from?: string; to?: string }[]) => l.map((x) => ({ key: x.name, cells: [display(x.name), x.from ? display(x.from) : t('compare.absent'), x.to ? display(x.to) : t('compare.absent')] }));
  const head = [t('compare.name'), t('compare.before'), t('compare.after')];
  return (
    <Page padded toolbar={<Toolbar label={t('compare.title')}><Button onClick={() => set({ a: undefined, b: undefined })}>{t('history.back')}</Button><h2 className="font-semibold">{t('compare.title')}</h2></Toolbar>}>
      <View state={versions} skeleton="text" isEmpty={() => list.length < 2} empty={{ title: t('compare.few') }}>
        {() => (
          <>
            <div className="mb-4 grid gap-3 @min-[560px]:grid-cols-2">
              <label className="flex flex-col gap-1"><span className="font-semibold">{t('compare.before')}</span><Select label={t('compare.before')} value={a} onChange={(v) => set({ a: v, b }, { replace: true })} options={options} /></label>
              <label className="flex flex-col gap-1"><span className="font-semibold">{t('compare.after')}</span><Select label={t('compare.after')} value={b} onChange={(v) => set({ a, b: v }, { replace: true })} options={options} /></label>
            </div>
            {a === b ? <Empty title={t('compare.same')} /> : (
              <View state={state} skeleton="text">
                {(d) => (
                  <>
                    <Section title={t('compare.commits', { count: d.commits.total })}>
                      {d.commits.gone && <p className="mb-2 text-warning">{t('changes.gone')}</p>}
                      {d.commits.back && <p className="mb-2">{t('compare.back')}</p>}
                      {d.commits.commits.length > 0 ? <CommitList list={d.commits.commits} total={d.commits.total} label={t('changes.list')} /> : <p>{t('changes.none')}</p>}
                      {d.files.length > 0 && <Disclosure title={t('compare.files', { count: d.files.length })}><ul className="max-h-60 overflow-auto font-mono text-small" tabIndex={0}>{d.files.map((f) => <li key={f} className="[overflow-wrap:anywhere]">{display(f)}</li>)}</ul></Disclosure>}
                    </Section>
                    <Section title={t('variables.title')} description={t('compare.onlyNames')}>
                      {d.variables.length ? <ul>{d.variables.map((v) => <li key={v.name}><span className="font-mono text-small">{display(v.name)}</span>: {t(`setting.${v.change}`)}</li>)}</ul> : <p>{t('compare.noVariables')}</p>}
                    </Section>
                    <Section title={t('compare.packages')}>{d.packages.length ? <PlainTable label={t('compare.packages')} head={head} rows={fromTo(d.packages)} /> : <p>{t('compare.noPackages')}</p>}</Section>
                    <Section title={t('compare.runtimes')}>{d.runtimes.length ? <PlainTable label={t('compare.runtimes')} head={head} rows={fromTo(d.runtimes.map((r) => ({ ...r, name: langName(r.lang) })))} /> : <p>{t('compare.noRuntimes')}</p>}</Section>
                    {d.image && <Section title={t('compare.image')}><PlainTable label={t('compare.image')} head={head} rows={fromTo([{ name: t('compare.image'), ...d.image }])} /></Section>}
                  </>
                )}
              </View>
            )}
          </>
        )}
      </View>
    </Page>
  );
}
