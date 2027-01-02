import { Ban, HeartPulse, Info, ListTree, Pause, Play, Snail, Square, TrendingUp, Zap } from 'lucide-react';
import { useCallback, useMemo, useRef, useState } from 'react';
import { useT, type T } from '@/i18n';
import { canOpenObject, format, openApp, openObject, useAction, useCan, useMe, useStream, useWindow } from '@/sdk';
import { Breadcrumbs, Button, Code, Dialog, IconButton, KeyValue, Notice, Page, SearchInput, Segmented, State, streamState, Table, Time, Toolbar, useSize, View, type Column, type MenuItem, type Sort } from '@/ui';
import { plainId, unitKey, unitName, type Program, type ProgramsMsg, type Unit } from './types.ts';
import { unitColumns } from './Overview.tsx';
import type { Fault } from '@/sdk';

interface Data { programs: Map<number, Program>; units: Map<string, Unit>; total: number; cores: number }

/** Keeps the whole picture from a first full message and the changes after it. */
export function join(old: Data | undefined, m: ProgramsMsg): Data {
  const programs = m.kind === 'all' ? new Map<number, Program>() : new Map(old?.programs);
  m.gone?.forEach((id) => programs.delete(id));
  m.programs.forEach((p) => programs.set(p.id, p));
  m.values?.forEach(([id, cpu, memory, read, write, threads]) => {
    const p = programs.get(id);
    if (p) programs.set(id, { ...p, cpu, memory, read, write, threads });
  });
  return { programs, units: new Map(m.units.map((u) => [u.id, u])), total: m.total, cores: m.cores };
}

const groupOf = (u: Unit | undefined, p: Program) => u ? unitKey(u) : p.group;

interface Shown extends Program { depth: number }
/** Parents first, each followed by what it started. A parent that is not in the list does not hide its children. */
export function tree(list: Program[]): Shown[] {
  const ids = new Set(list.map((p) => p.id));
  const kids = new Map<number, Program[]>();
  for (const p of list) {
    const k = ids.has(p.parent) && p.parent !== p.id ? p.parent : 0;
    kids.set(k, [...(kids.get(k) ?? []), p]);
  }
  const out: Shown[] = [];
  const seen = new Set<number>();
  const stack: [Program, number][] = (kids.get(0) ?? []).toSorted((a, b) => b.id - a.id).map((p) => [p, 0]);
  while (stack.length) {
    const [p, depth] = stack.pop()!;
    if (seen.has(p.id)) continue;
    seen.add(p.id);
    out.push({ ...p, depth });
    stack.push(...(kids.get(p.id) ?? []).toSorted((a, b) => b.id - a.id).map((c) => [c, depth + 1] as [Program, number]));
  }
  // Two numbers that name each other as parent: possible for a moment while numbers are given out again.
  for (const p of list) if (!seen.has(p.id)) out.push({ ...p, depth: 0 });
  return out;
}

const tones = { running: 'success', sleeping: 'neutral', disk: 'warning', stopped: 'warning', ended: 'neutral', idle: 'neutral' } as const;
const memory = (v: number) => format.bytes(v, { binary: true });

export function Programs() {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const show = params.show === 'all' ? 'all' : 'own';
  const view = params.view === 'list' || params.view === 'tree' ? params.view : 'project';
  const search = String(params.search ?? '');
  const group = view === 'project' && typeof params.group === 'string' ? params.group : '';
  const [data, setData] = useState<Data>();
  const last = useRef(show);
  const stream = useStream<ProgramsMsg>('mon.programs', { show }, (m) => {
    setData((d) => join(last.current === show ? d : undefined, m));
    last.current = show;
  }, { onGap: () => stream.retry() });
  const act = useActions(t);

  const units = data?.units;
  const all = useMemo(() => [...(data?.programs.values() ?? [])], [data]);
  const words = search.trim().toLowerCase();
  const found = useMemo(() => {
    const fits = (p: Program) => {
      const u = units?.get(p.group);
      return `${p.name} ${p.line} ${p.account} ${p.id} ${u?.name ?? ''} ${u?.projectName ?? ''}`.toLowerCase().includes(words);
    };
    return all.filter((p) => (!group || groupOf(units?.get(p.group), p) === group || p.group === group) && (!words || fits(p)));
  }, [all, units, words, group]);
  const groups = useMemo(() => {
    const m = new Map<string, Unit & { count: number }>();
    for (const p of found) {
      const u = units?.get(p.group);
      const id = groupOf(u, p);
      const g = m.get(id);
      if (g) g.count++;
      else m.set(id, { ...(u ?? { kind: 'system', name: '', cpu: 0, memory: 0, read: null, write: null }), id, count: 1, cpu: 0, memory: 0 });
    }
    // The sums belong to whole units; a search does not change them.
    for (const u of units?.values() ?? []) {
      const g = m.get(unitKey(u));
      if (g) Object.assign(g, { cpu: g.cpu + u.cpu, memory: g.memory + u.memory });
    }
    return [...m.values()].sort((a, b) => b.memory - a.memory);
  }, [found, units]);
  const shown = useMemo(() => (view === 'tree' ? tree(found) : found.map((p) => ({ ...p, depth: 0 }))), [found, view]);

  const chosen = typeof params.program === 'string' ? params.program : '';
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  const narrow = width > 0 && width < 480; // a list with few words instead of columns
  const columns = useMemo(() => {
    const l = programColumns(t, view === 'tree', units);
    return narrow ? l.filter((c) => ['name', 'state', 'cpu', 'memory', 'unit'].includes(c.id)) : l;
  }, [t, view, units, narrow]);
  const groupName = group && (units && groups[0] ? (groups[0].projectName ?? unitName(t, groups[0])) : group.replace(/^project:/, ''));
  const asGroups = view === 'project' && !group;
  const sort: Sort | null = typeof params.sort === 'string' ? { by: params.sort, desc: params.up !== true } : null;
  const onSort = (x: Sort | null) => setParams({ sort: x?.by, up: x && !x.desc ? true : undefined });
  const text = { text: search, clear: () => setParams({ search: undefined }) };
  return (
    <Page
      toolbar={
        <Toolbar label={t('tab.programs')}>
          <SearchInput label={t('programs.search')} value={search} onChange={(v) => setParams({ search: v })} />
          <Segmented label={t('programs.view')} value={view} onChange={(v) => setParams({ view: v, group: undefined, sort: undefined, up: undefined })}
            options={[{ value: 'project', label: t('programs.project') }, { value: 'list', label: t('programs.list') }, { value: 'tree', label: t('programs.tree'), icon: ListTree }]} />
          <Segmented label={t('programs.show')} value={show} onChange={(v) => setParams({ show: v, group: undefined })} options={[{ value: 'own', label: t('programs.own') }, { value: 'all', label: t('programs.all') }]} />
          <Toolbar.Space />
          <IconButton icon={stream.paused ? Play : Pause} label={stream.paused ? t('programs.go') : t('programs.pause')} onClick={() => stream.setPaused(!stream.paused)} />
        </Toolbar>}>
      <div className="flex h-full min-h-0 flex-col">
        {group && <div className="px-(--pad) pt-2"><Breadcrumbs label={t('programs.group')} parts={[{ label: t('programs.back'), go: () => setParams({ group: undefined }) }, { label: String(groupName) }]} /></div>}
        {act.result && !chosen && <div className="p-2"><After act={act} /></div>}
        <div ref={box} className="min-h-0 flex-1">
          <View state={streamState(stream, data)} isEmpty={() => found.length === 0} search={text}
            empty={show === 'own' ? { title: t('programs.emptyOwn.title'), body: t('programs.emptyOwn.body'), action: { label: t('programs.showAll'), run: () => setParams({ show: 'all' }) } } : { title: t('programs.count', { shown: 0, total: data?.total ?? 0 }) }}>
            {(d) => asGroups ? (
              <Table<Unit & { count: number }> key="groups" label={t('programs.group')} rows={groups} rowKey={(g) => g.id} fileName={t('tab.programs')} scope={show + search} sort={sort} onSort={onSort} onOpen={(g) => setParams({ group: g.id })}
                columns={[...unitColumns(t) as Column<Unit & { count: number }>[], { id: 'count', header: t('programs.col.programs'), value: (g) => g.count, align: 'end', width: 100, hideBelow: 520 }]}
                summary={`${t('programs.groups', { count: groups.length })}, ${t('programs.count', { shown: found.length, total: d.total })}`} />
            ) : (
              <Table key={view} label={t('tab.programs')} rows={shown} rowKey={(p) => `${p.id}-${p.start}`} columns={columns} fileName={t('tab.programs')} scope={show + view + group + search} sort={view === 'tree' ? null : sort} onSort={onSort}
                summary={t('programs.count', { shown: shown.length, total: d.total })} onOpen={(p) => setParams({ program: `${p.id}-${p.start}` })}
                menu={([p]) => (p ? act.menu(p, units?.get(p.group), () => setParams({ program: `${p.id}-${p.start}` })) : [])} />
            )}
          </View>
        </div>
      </div>
      {chosen && data && <Details key={chosen} id={chosen} data={data} act={act} onClose={() => setParams({ program: undefined })} />}
    </Page>
  );
}

function programColumns(t: T, asTree: boolean, units?: Map<string, Unit>): Column<Shown>[] {
  const name = (p: Program) => {
    const u = units?.get(p.group);
    return u ? (u.projectName ?? unitName(t, u)) : '';
  };
  const s = !asTree;
  const speed = (v: number) => (v < 0 ? t('programs.unknown') : format.rate(v));
  return [
    { id: 'name', header: t('programs.col.name'), value: (p) => p.name, sortable: s, cell: (p) => <span className="truncate" style={{ paddingInlineStart: `${Math.min(p.depth, 12) * 1.25}em` }}>{p.name}</span> },
    { id: 'state', header: t('programs.col.state'), value: (p) => t(`programs.state.${p.state}`), sortable: s, cell: (p) => <State tone={tones[p.state as keyof typeof tones] ?? 'neutral'}>{t(`programs.state.${p.state}`)}</State>, width: 130, hideBelow: 620 },
    { id: 'cpu', header: t('programs.col.cpu'), value: (p) => p.cpu, sortable: s, cell: (p) => format.percent(p.cpu / 100, 1), align: 'end', width: 95 },
    { id: 'memory', header: t('programs.col.memory'), value: (p) => p.memory, sortable: s, cell: (p) => memory(p.memory), align: 'end', width: 95 },
    { id: 'unit', header: t('programs.col.unit'), value: name, sortable: s, width: 150, hideBelow: 760 },
    { id: 'account', header: t('programs.col.account'), value: (p) => p.account, sortable: s, width: 110, hideBelow: 860 },
    { id: 'read', header: t('programs.col.read'), value: (p) => p.read, sortable: s, cell: (p) => speed(p.read), align: 'end', width: 95, hideBelow: 1040 },
    { id: 'write', header: t('programs.col.write'), value: (p) => p.write, sortable: s, cell: (p) => speed(p.write), align: 'end', width: 95, hideBelow: 1040 },
    { id: 'age', header: t('programs.col.age'), value: (p) => -Date.parse(p.started), sortable: s, cell: (p) => format.duration(Date.now() - Date.parse(p.started)), align: 'end', width: 110, hideBelow: 960 },
    { id: 'id', header: t('programs.col.id'), value: (p) => p.id, sortable: s, align: 'end', width: 80, hideBelow: 700 },
  ];
}

interface Wish { id: number; start: number; name: string; how: string; children: boolean }
interface Done { state: string; count: number; left: number; unit?: Unit; notice?: Fault }

function useActions(t: T) {
  const mine = useMe().person.account;
  const mayEnd = useCan('processes.control');
  const others = useCan('server.power');
  const [result, setResult] = useState<{ fault: Fault; unit?: Unit } | null>(null);
  const about = useRef('');
  const done = (o: Done, i: Wish) => {
    setResult(o.notice ? { fault: o.notice, unit: o.unit } : null);
    return t(`end.done.${o.state}`, { name: i.name });
  };
  const end = useAction<Wish, Done>('mon.program.end', {
    done,
    ask: (i) => {
      const k = i.how === 'force' ? 'force' : i.how === 'pause' ? 'pause' : '';
      const v = { name: i.name };
      const body = t(k ? `end.${k}Body` : i.children ? 'end.allBody' : 'end.body');
      return { title: t(k ? `end.${k}Title` : 'end.title', v), body: about.current ? `${body} ${about.current}` : body, verb: t(k ? `end.${k}Verb` : 'end.verb', v), keep: t('end.keep') };
    },
    undo: (o, i) => (o.state === 'paused' ? { action: 'mon.program.priority', input: { ...i, how: 'continue' } } : null),
  });
  const set = useAction<Wish, Done>('mon.program.priority', {
    done,
    undo: (o, i) => (o.state === 'lowered' && others ? { action: 'mon.program.priority', input: { ...i, how: 'normal' } } : null),
  });
  const run = useCallback((p: Program, u: Unit | undefined, how: string, children = false) => {
    // Who it belongs to and how long it has run already (MON-R4).
    const project = u?.projectName && u.projectName !== unitName(t, u) ? t('end.project', { name: u.projectName }) : '';
    about.current = [
      u && t('end.belongs', { unit: unitName(t, u) }), project, t('end.age', { account: p.account, age: format.duration(Date.now() - Date.parse(p.started)) }),
      p.connections && ['ask', 'force'].includes(how) && t('end.connections', { count: p.connections }),
      u && ['service', 'personal', 'container'].includes(u.kind) && how !== 'pause' && t('end.again'),
    ].filter(Boolean).join(' ');
    return (how === 'ask' || how === 'force' || how === 'pause' ? end : set).run({ id: p.id, start: p.start, name: p.name, how, children });
  }, [end, set, t]);
  const may = (p: Program) => mayEnd && (others || (!!mine && p.account === mine));
  const menu = (p: Program, u: Unit | undefined, details: () => void): MenuItem[] => {
    const why = p.vital ? { disabledReason: t('programs.menu.vital') } : {};
    return [
      { label: t('programs.menu.details'), icon: Info, run: details },
      ...(u?.kind === 'nova' ? [{ label: t('again.nova'), icon: HeartPulse, run: () => openApp('updates', { tab: 'health' }) }] : []),
      ...(may(p) ? [
        'divider' as const,
        { label: t('programs.menu.end'), icon: Square, run: () => run(p, u, 'ask'), ...why },
        { label: t('programs.menu.endAll'), icon: Square, run: () => run(p, u, 'ask', true), ...why },
        { label: t('programs.menu.force'), icon: Zap, danger: true, run: () => run(p, u, 'force'), ...why },
        'divider' as const,
        p.state === 'stopped' ? { label: t('programs.menu.continue'), icon: Play, run: () => run(p, u, 'continue') } : { label: t('programs.menu.pause'), icon: Ban, run: () => run(p, u, 'pause'), ...why },
        ...(p.nice <= 0 ? [{ label: t('programs.menu.lower'), icon: Snail, run: () => run(p, u, 'lower'), ...why }] : []),
        ...(p.nice > 0 && others ? [{ label: t('programs.menu.normal'), icon: TrendingUp, run: () => run(p, u, 'normal') }] : []),
      ] : []),
    ];
  };
  return { run, may, menu, result, clear: () => setResult(null), busy: end.busy || set.busy };
}

/** An effect that a person would not expect, with the way that leads further. */
function After({ act }: { act: ReturnType<typeof useActions> }) {
  const t = useT('mon');
  const { setParams } = useWindow();
  const { fault, unit: u } = act.result!;
  const name = u ? unitName(t, u) : '';
  const service = useAction<{ unit: string }>('services.stop', { onDone: act.clear, done: () => t('again.stopped', { name }) });
  const mayService = useCan('services.control');
  const at = u && plainId({ kind: u.kind, id: u.id, name: u.name });
  const action = fault.code === 'MON-04-E2' ? { label: t('again.disk'), run: () => setParams({ tab: 'disk' }) }
    : u?.kind === 'service' && mayService ? { label: t('again.stop', { name }), run: () => service.run({ unit: at!.id }) }
      : at && canOpenObject(at) ? { label: t('health.object', { name }), run: () => openObject(at) } : undefined;
  return <Notice tone="warning" title={fault.message} action={action} onClose={act.clear}>{fault.next}</Notice>;
}

function Details({ id, data, act, onClose }: { id: string; data: Data; act: ReturnType<typeof useActions>; onClose: () => void }) {
  const t = useT('mon');
  const { setParams } = useWindow();
  const now = [...data.programs.values()].find((p) => `${p.id}-${p.start}` === id);
  const kept = useRef(now);
  if (now) kept.current = now;
  const p = kept.current;
  if (!p) return null;
  const u = data.units.get(p.group);
  const parent = data.programs.get(p.parent);
  const base = p.file?.split('/').pop() ?? '';
  const odd = p.file && !p.fileGone && base.slice(0, 15) !== p.name.slice(0, 15) && !p.line.includes(p.name);
  const about = t.has(`known.${p.name.replace(/:.*$/, '')}`) ? t(`known.${p.name.replace(/:.*$/, '')}`) : '';
  return (
    <Dialog open onClose={onClose} title={p.name} description={about || undefined}
      footer={<>
        <Button onClick={onClose}>{t('details.close')}</Button>
        {now && act.may(p) && <Button variant="danger" busy={act.busy} disabledReason={p.vital ? t('programs.menu.vital') : undefined} onClick={() => act.run(p, u, 'ask')}>{t('programs.menu.end')}</Button>}
      </>}>
      <div className="flex flex-col gap-3">
        {!now && <Notice tone="info">{t('ended')}</Notice>}
        {act.result && <After act={act} />}
        {p.fileGone && <Notice tone="warning">{t('details.fileGone', { file: p.file ?? p.name })}</Notice>}
        {odd && <Notice tone="warning">{t('details.fileOther', { name: p.name, file: p.file! })}</Notice>}
        <KeyValue items={[
          { label: t('programs.col.state'), value: t(`programs.state.${p.state}`) },
          { label: t('programs.col.cpu'), value: format.percent(p.cpu / 100, 1) },
          { label: t('programs.col.memory'), value: memory(p.memory) },
          { label: t('programs.col.unit'), value: u ? (u.projectName ?? unitName(t, u)) : '' },
          { label: t('programs.col.account'), value: p.account },
          { label: t('programs.col.id'), value: String(p.id) },
          { label: t('details.parent'), value: parent ? <Button small variant="quiet" onClick={() => setParams({ program: `${parent.id}-${parent.start}` })}>{parent.name}</Button> : String(p.parent) },
          { label: t('details.started'), value: <Time at={p.started} as="dateTime" /> },
          { label: t('details.threads'), value: format.number(p.threads) },
          ...(p.file ? [{ label: t('details.connections'), value: format.number(p.connections ?? 0) }] : []),
          { label: t('details.priority'), value: p.nice === 0 ? t('details.usual') : t(p.nice > 0 ? 'details.lower' : 'details.higher', { nice: p.nice }) },
          { label: t('details.file'), value: p.file ? <Code>{p.file}</Code> : t('details.noFile') },
          { label: t('details.line'), value: <Code>{p.line}</Code>, copy: p.line },
        ]} />
      </div>
    </Dialog>
  );
}
