import { RefreshCw, ShieldCheck } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openObject, useAction, useWindow, useWish } from '@/sdk';
import { Badge, Button, Dialog, DialogView, KeyValue, Notice, Page, SearchInput, Select, Table, Time, Toolbar, Tooltip, View, type Column } from '@/ui';
import { real, SilentOnes, Trouble, useShop } from './shop.tsx';
import type { Change, Overview, Update, Updates as All } from './types.ts';

const exact = (l: Update[]) => l.map((u) => ({ name: u.name }));

/** PKG-03: what is newer, why it matters and what it interrupts. */
export function Updates() {
  const t = useT('packages');
  const { o, stop, plan } = useShop();
  const { params, setParams } = useWindow();
  const show = String(params.show ?? 'all');
  const project = show.startsWith('project:') ? show.slice(8) : '';
  const find = String(params.find ?? '');
  const [chosen, setChosen] = useState<string[]>([]);
  const [one, setOne] = useState<Update | null>(null);
  const state = useWish<All>('packages.updates', project ? { show: 'project', project } : { show: show === 'security' ? 'security' : 'all' }, { on: ['update.*', 'package.*'], keep: true });
  const refresh = useAction<Record<string, never>>('packages.refresh', { invalidate: 'packages.*' });
  const may = can('packages.install');
  const key = (u: Update) => `${u.name} ${u.arch}`;
  const all = state.data?.list ?? [];
  const ready = all.filter((u) => !u.waits);
  // The kernel is offered separately: it only works after a restart of the server.
  const usual = ready.filter((u) => !u.kernel), kernel = ready.filter((u) => u.kernel);
  const security = usual.filter((u) => u.kind === 'security');
  const list = all.filter((u) => `${u.name} ${u.summary}`.toLowerCase().includes(find.toLowerCase()));
  const picked = ready.filter((u) => chosen.includes(key(u)));
  const go = (l: Update[]) => plan({ do: 'update', packages: exact(l) });
  const columns: Column<Update>[] = [
    { id: 'name', header: t('updates.name'), value: (u) => u.name, cell: (u) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{u.name}</span>{u.summary && <span className="truncate text-small text-soft">{u.summary}</span>}</span> },
    { id: 'kind', header: t('updates.kind'), value: (u) => t(`kind.${u.kind}`), width: 190, cell: (u) => (
      <span className="flex items-center gap-1.5">
        {u.attacked ? <Badge tone="danger">{t('kind.attacked')}</Badge> : <Badge tone={u.kind === 'security' ? 'warning' : 'neutral'}>{u.severity ? t('kind.rated', { kind: t(`kind.${u.kind}`), level: u.severity }) : t(`kind.${u.kind}`)}</Badge>}
        {u.waits && <Tooltip text={t(`waits.${u.waits}`)}><span><Badge>{t('waits.short')}</Badge></span></Tooltip>}
      </span>
    ) },
    { id: 'interrupts', header: t('updates.interrupts'), value: (u) => interrupts(u, t), hideBelow: 640, width: 220 },
    { id: 'version', header: t('updates.version'), value: (u) => u.to, mono: true, hideBelow: 820, width: 180 },
    { id: 'size', header: t('updates.size'), value: (u) => u.size, cell: (u) => format.bytes(u.size), align: 'end', width: 90, hideBelow: 520 },
  ];
  return (
    <Page toolbar={
      <Toolbar label={t('tab.updates')}>
        <SearchInput label={t('updates.search')} value={find} onChange={(v) => setParams({ find: v }, { replace: true })} />
        <Select small label={t('updates.show')} value={show} onChange={(v) => { setChosen([]); setParams({ show: v === 'all' ? undefined : v }); }} options={[
          { value: 'all', label: t('updates.all') }, { value: 'security', label: t('updates.security') }, ...(state.data?.projects ?? []).map((p) => ({ value: `project:${p.id}`, label: t('updates.project', { name: p.name }) })),
        ]} />
        <Button icon={RefreshCw} busy={refresh.busy} disabledReason={stop} onClick={() => void refresh.run({})}>{t('updates.check')}</Button>
        <Toolbar.Space />
        {may && picked.length > 0 && <Button variant="primary" disabledReason={stop} onClick={() => go(picked)}>{t('updates.chosen', { count: picked.length })}</Button>}
        {may && !picked.length && usual.length > 0 && show !== 'security' && <Button disabledReason={stop} onClick={() => go(usual)}>{t('updates.everything', { count: usual.length })}</Button>}
        {may && !picked.length && security.length > 0 && <Button variant="primary" icon={ShieldCheck} disabledReason={stop} onClick={() => go(security)}>{t('updates.close', { count: security.length })}</Button>}
      </Toolbar>
    }>
      <div className="flex h-full min-h-0 flex-col">
        {(o?.lists || o?.quiet || o?.due || kernel.length > 0) && (
          <div className="flex max-h-1/2 shrink-0 flex-col gap-2 overflow-auto p-(--pad)">
            {o?.lists ? <Trouble fault={o.lists} action={{ label: t('updates.check'), run: () => refresh.run({}) }}><SilentOnes o={o} /></Trouble> : o?.quiet && <Trouble fault={o.quiet}><SilentOnes o={o} /></Trouble>}
            {kernel.length > 0 && <Notice title={t('kernel.title', { urgent: String(kernel.some((u) => u.kind === 'security')) })} action={may && !stop ? { label: t('kernel.go'), run: () => go(kernel) } : undefined}>{t('kernel.body')}</Notice>}
            {o?.due && <Notice tone="warning" title={t('due.title', { time: format.date(o.due) })} action={{ label: t('result.server'), run: () => setParams({ tab: 'restarts' }) }}>{t('due.body')}</Notice>}
          </div>
        )}
        <div className="min-h-0 flex-1">
          <View state={state} isEmpty={() => list.length === 0} search={find ? { text: find, clear: () => setParams({ find: undefined }) } : undefined}
            empty={{ title: show === 'all' ? t('updates.none') : t('updates.noneHere'), body: <Checked o={o} />, icon: ShieldCheck, ...(show !== 'all' && { action: { label: t('updates.showAll'), run: () => setParams({ show: undefined }) } }) }}>
            {(d) => <Table label={t('tab.updates')} rows={list} rowKey={key} columns={columns} sortedByServer scope={show} selectable={may} selection={chosen} onSelection={setChosen} onOpen={setOne}
              summary={<>{t('updates.sum', { count: d.list.length, security: d.security, size: format.bytes(d.size) })} · <Checked o={o} /></>} />}
          </View>
        </div>
      </div>
      {one && <One u={one} onClose={() => setOne(null)} go={may && !one.waits && !stop ? () => { go([one]); setOne(null); } : undefined} />}
    </Page>
  );
}

type T = ReturnType<typeof useT>;
function interrupts(u: Update, t: T) {
  if (u.server || u.kernel) return t('updates.server');
  const l = [...new Set(u.uses.map((x) => x.projectName || x.title || x.name))];
  return l.length ? `${l.slice(0, 2).join(', ')}${l.length > 2 ? ` ${t('updates.more', { count: l.length - 2 })}` : ''}` : t('updates.nothing');
}

const Checked = ({ o }: { o?: Overview }) => {
  const t = useT('packages');
  const at = real(o?.listsAt);
  return at ? <span>{t('updates.checked')} <Time at={at} /></span> : <span>{t('updates.never')}</span>;
};

function One({ u, go, onClose }: { u: Update; go?: () => void; onClose: () => void }) {
  const t = useT('packages');
  const state = useWish<Change[]>('packages.changes', { name: u.name });
  const projects = [...new Map(u.uses.filter((x) => x.project).map((x) => [x.project!, x.projectName ?? x.title])).entries()];
  return (
    <Dialog open size="large" onClose={onClose} title={u.name} description={u.summary} footer={<><Button onClick={onClose}>{t('close')}</Button>{go && <Button variant="primary" onClick={go}>{t('updates.chosen', { count: 1 })}</Button>}</>}>
      <div className="flex flex-col gap-4">
        {u.waits && <Notice title={t('waits.short')}>{t(`waits.${u.waits}`)}</Notice>}
        {u.attacked && <Notice tone="danger" title={t('kind.attacked')}>{t('kind.attackedBody')}</Notice>}
        <KeyValue items={[
          { label: t('updates.version'), value: `${u.from} → ${u.to}` }, { label: t('updates.kind'), value: t(`kind.${u.kind}`) }, { label: t('updates.size'), value: format.bytes(u.size) },
          { label: t('updates.interrupts'), value: u.server || u.kernel ? t('updates.server') : u.uses.length ? format.list([...new Set(u.uses.map((x) => x.title || x.name))]) : t('updates.nothing') },
        ]} />
        {projects.length > 0 && <div className="flex flex-wrap gap-2">{projects.map(([id, name]) => <Button key={id} small onClick={() => openObject({ kind: 'project', id, name })}>{t('plan.project', { name })}</Button>)}</div>}
        <h3 className="font-semibold">{t('changes.title')}</h3>
        <DialogView state={state} skeleton="text" isEmpty={(l) => l.length === 0} empty={{ title: t('changes.none') }}>
          {(l) => <div className="flex flex-col gap-3">{l.map((c) => (
            <div key={c.version}>
              <p className="flex flex-wrap items-center gap-2"><span className="font-mono">{c.version}</span>{(c.holes ?? []).map((h) => <Badge key={h} tone="warning">{h}</Badge>)}</p>
              <ul className="list-disc pl-5">{(c.text ?? []).map((x, i) => <li key={i}>{x}</li>)}</ul>
            </div>
          ))}</div>}
        </DialogView>
      </div>
    </Dialog>
  );
}
