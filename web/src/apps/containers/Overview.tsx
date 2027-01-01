import { Archive, Boxes, Ellipsis, Plug, Plus, ShieldAlert } from 'lucide-react';
import { useMemo } from 'react';
import { useT } from '@/i18n';
import { format, useCan, useWindow } from '@/sdk';
import { Badge, Button, Disclosure, IconButton, Menu, Notice, Page, SearchInput, Select, Switch, Table, Time, Toolbar, View, type Column, type ViewState } from '@/ui';
import type { Picture } from './App.tsx';
import { memory, portsOf, running, StateOf, useMenu } from './parts.tsx';
import type { Row } from './types.ts';

type By = 'project' | 'stack' | 'state' | 'nothing';
const bad = (r: Row) => ['unhealthy', 'crashed', 'looping'].includes(r.state);
const FOLD = 60;

export function Overview({ state, label }: { state: ViewState<Picture>; label: string }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const manage = useCan('engine.manage');
  const create = useCan('containers.create');
  const by = (['project', 'stack', 'state', 'nothing'].includes(String(params.by)) ? params.by : 'project') as By;
  const stopped = params.stopped === true || params.stopped === 'true';
  const search = String(params.search ?? '');
  const engines = state.data?.engines ?? [];
  const menu = useMenu((r, tab) => setParams({ container: r.id, tab }), (k) => engines.find((e) => e.kind === k)?.use === 'view');

  const { groups, hidden, shown } = useMemo(() => {
    const all = state.data?.rows ?? [];
    const words = search.toLowerCase().split(/\s+/).filter(Boolean);
    const fits = all.filter((r) => words.every((w) => `${r.name} ${r.image} ${r.project ?? ''} ${r.application ?? ''} ${portsOf(r)}`.toLowerCase().includes(w)));
    const visible = fits.filter((r) => stopped || !r.kept && ( running(r) || r.state === 'paused' || bad(r)));
    const map = new Map<string, Row[]>();
    for (const r of visible) {
      const k = by === 'nothing' ? '' : by === 'state' ? r.state : `${engines.length > 1 ? `${r.engine}/` : ''}${r.project ?? r.application ?? ''}`;
      map.set(k, [...(map.get(k) ?? []), r]);
    }
    return { groups: [...map].sort(([a], [b]) => (a === '' ? 1 : b === '' ? -1 : a.localeCompare(b))), hidden: fits.length - visible.length, shown: visible.length };
  }, [state.data?.rows, search, stopped, by, engines.length]);

  const use = state.data?.use ?? {};
  const columns: Column<Row>[] = [
    { id: 'name', header: t('col.name'), value: (r) => r.name, sortable: true, cell: (r) => <span className="flex min-w-0 items-center gap-2"><span className="truncate font-semibold">{r.name}</span>{r.tool && <Badge>{r.tool}</Badge>}{r.release && <Badge>{t('release.badge')}</Badge>}{r.kept && <Badge>{t('kept.badge')}</Badge>}{r.adopted && <Badge>{t('adopted', { project: r.adopted.name ?? 'none' })}</Badge>}{r.findings.some((f) => f.critical) && <Badge tone="warning">{t('rights.full')}</Badge>}</span> },
    { id: 'state', header: t('col.state'), value: (r) => t(`state.${r.state}`), sortable: true, width: 270, cell: (r) => <StateOf state={r.state} reason={r.reason} code={r.exitCode} crashes={r.crashes} /> },
    { id: 'cpu', header: t('col.cpu'), value: (r) => use[r.id]?.cpu, align: 'end', sortable: true, width: 90, hideBelow: 700, cell: (r) => (use[r.id] ? format.percent(use[r.id]!.cpu / 100, 1) : '–') },
    { id: 'memory', header: t('col.memory'), value: (r) => use[r.id]?.memory, align: 'end', sortable: true, width: 140, hideBelow: 760, cell: (r) => memory(r, use[r.id]?.memory) || '–' },
    { id: 'ports', header: t('col.ports'), value: portsOf, width: 150, hideBelow: 600, mono: true },
    { id: 'age', header: t('col.since'), value: (r) => r.startedAt ?? r.createdAt, sortable: true, width: 130, hideBelow: 860, cell: (r) => <Time at={running(r) ? r.startedAt : (r.finishedAt ?? r.createdAt)} /> },
    { id: 'image', header: t('col.image'), value: (r) => r.image, hideBelow: 1100, mono: true },
  ];
  const title = (k: string) => {
    if (by === 'state') return t(`state.${k as 'running'}`);
    const [engine, name] = k.includes('/') ? [k.slice(0, k.indexOf('/')), k.slice(k.indexOf('/') + 1)] : ['', k];
    const text = name || t('alone');
    return engine ? `${engines.find((e) => e.kind === engine)?.name ?? engine}: ${text}` : text;
  };
  const connected = engines.length > 0;
  const loaded = !connected || engines.some((e) => e.loaded || e.fault);
  const faults = engines.filter((e) => e.fault);
  return (
    <Page toolbar={(
      <Toolbar label={t('bar')}>
        <div className="w-56"><SearchInput value={search} onChange={(v) => setParams({ search: v })} label={t('search')} /></div>
        <Select small label={t('by.label')} value={by} onChange={(v) => setParams({ by: v })} options={(['project', 'stack', 'state', 'nothing'] as const).map((v) => ({ value: v, label: t(`by.${v}`) }))} />
        <Switch checked={stopped} onChange={(v) => setParams({ stopped: v || undefined })} label={hidden && !stopped ? t('stoppedCount', { count: hidden }) : t('stopped')} />
        <Toolbar.Space />
        {create && engines.some((e) => e.use === 'full') && <Button small variant="primary" icon={Plus} onClick={() => setParams({ view: 'create' })}>{t('create.title')}</Button>}
        <Button small variant="quiet" icon={Archive} onClick={() => setParams({ view: 'removed' })}>{t('removed.title')}</Button>
        <Button small variant="quiet" icon={ShieldAlert} onClick={() => setParams({ view: 'guard' })}>{t('guard.title')}</Button>
        <Button small variant="quiet" icon={Plug} onClick={() => setParams({ view: 'engines' })}>{t('engine.title')}</Button>
      </Toolbar>
    )}>
      <View state={loaded ? state : { ...state, data: undefined, loading: true }} isEmpty={() => !connected || shown === 0} search={search ? { text: search, clear: () => setParams({ search: undefined }) } : undefined}
        empty={!connected ? { icon: Plug, title: t('none.engine'), body: t(manage ? 'none.engineBody' : 'none.engineAsk'), action: manage ? { label: t('engine.connect'), run: () => setParams({ view: 'engines' }) } : undefined, more: manage ? { label: t('install.title'), run: () => setParams({ view: 'install' }) } : undefined }
          : hidden ? { icon: Boxes, title: t('none.running'), body: t('none.runningBody', { count: hidden }), action: { label: t('none.show'), run: () => setParams({ stopped: true }) } }
            : { icon: Boxes, title: t('none.title'), body: t('none.body'), action: create ? { label: t('create.title'), run: () => setParams({ view: 'create' }) } : undefined }}>
        {() => (
          <div className="flex min-h-full flex-col gap-1 p-2" data-old={faults.length > 0}>
            {faults.map((e) => <Notice key={e.kind} tone="danger" title={e.fault!.message}>{e.answeredAt ? <>{t('old')} <Time at={e.answeredAt} />. </> : null}{e.fault!.next}</Notice>)}
            {groups.map(([k, rows]) => {
              const items = by === 'project' || by === 'stack' ? (k.split('/').at(-1) ? menu.verbs(rows, rows[0]!.project) : []) : [];
              const table = (
                <div style={{ height: `calc(${Math.min(rows.length, 14)} * max(var(--row), 2.25rem) + 5.5rem)` }}>
                  <Table label={title(k) || label} rows={rows} rowKey={(r) => r.id} columns={columns} onOpen={(r) => setParams({ container: r.id, tab: undefined })} menu={(l) => (l.length > 1 ? [...menu.verbs(l), 'divider', menu.removal(l)] : l[0] ? [...menu.one(l[0]), ...menu.more(l[0])] : [])} fileName="containers" scope={`${by}${k}${stopped}`}
                    summary={t('count', { count: rows.length })} />
                </div>
              );
              if (by === 'nothing') return <div key={k}>{table}</div>;
              const wrong = rows.filter(bad).length;
              return (
                <section key={k} aria-label={title(k)} className="relative">
                  <Disclosure title={wrong ? t('groupBad', { name: title(k), count: rows.length, bad: wrong }) : t('group', { name: title(k), count: rows.length })} open={shown <= FOLD || wrong > 0}>{table}</Disclosure>
                  {items.length > 0 && <div className="absolute top-0 right-0"><Menu label={t('actionsFor', { name: title(k) })} trigger={<IconButton small plain icon={Ellipsis} label={t('actionsFor', { name: title(k) })} />} items={items} align="end" /></div>}
                </section>
              );
            })}
          </div>
        )}
      </View>
    </Page>
  );
}
