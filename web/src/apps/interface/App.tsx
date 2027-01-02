import { Braces, Download, History, ListTree } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, saveText, useRecent, useWindow, useWish, wish, notifyFault } from '@/sdk';
import { Badge, Button, CodeBlock, Empty, List, Page, SearchInput, Section, Select, Split, State, Table, Tabs, Time, Toolbar, View, type Column } from '@/ui';
import { FunctionPage } from './Function.tsx';
import type { Ending, Func, Functions, Use } from './types.ts';

export default function App() {
  const t = useT('interface');
  const { params, setParams } = useWindow();
  const tab = ['recent', 'uses'].includes(String(params.tab)) ? String(params.tab) : 'functions';
  const all = useWish<Functions>('api.functions.list', {}, { on: ['access.*', 'grant.*', 'role.*'] });
  return (
    <Tabs label={t('app.title')} value={tab} onChange={(v) => setParams({ tab: v })} tabs={[
      { id: 'functions', label: t('tab.functions'), icon: ListTree },
      { id: 'recent', label: t('tab.recent'), icon: History },
      { id: 'uses', label: t('tab.uses'), icon: Braces },
    ]}>
      <View state={all}>{(f) => (tab === 'recent' ? <Recents all={f} /> : tab === 'uses' ? <Uses all={f} /> : <Reference all={f} />)}</View>
    </Tabs>
  );
}

export function Mark({ f }: { f: Pick<Func, 'state'> }) {
  const t = useT('interface');
  if (f.state === 'stable') return null;
  return <Badge tone={f.state === 'trial' ? 'warning' : 'danger'}>{t(`state.${f.state}`)}</Badge>;
}

/** When something ends, and what replaces it. */
export function until(t: T, e: Ending): string {
  return [t(e.after ? 'ends.after' : 'ends.version', { version: e.version, day: e.after ? format.date(e.after) : '' }), e.use ? t('ends.use', { name: e.use }) : ''].filter(Boolean).join(' ');
}

/** Every word has to be found somewhere: in the name, the purpose or the right. */
function fits(f: Func, search: string): boolean {
  const all = `${f.name} ${f.words} ${f.title} ${f.allows} ${f.feature}`.toLowerCase();
  return search.toLowerCase().split(/\s+/).every((w) => all.includes(w));
}

function Reference({ all }: { all: Functions }) {
  const t = useT('interface');
  const { params, setParams } = useWindow();
  const [search, setSearch] = useState('');
  const [module, setModule] = useState('');
  const open = all.functions.find((f) => f.name === params.function);
  const modules = useMemo(() => [...new Set(all.functions.map((f) => f.module))].sort(), [all]);
  const shown = useMemo(() => all.functions.filter((f) => (!module || f.module === module) && fits(f, search.trim())).sort((a, b) => a.name.localeCompare(b.name)), [all, module, search]);
  const gone = all.gone.find((g) => g.name === params.function || (search.trim() && g.name.includes(search.trim())));
  const [saving, setSaving] = useState(false);
  const save = async () => {
    setSaving(true);
    try {
      saveText('nova-interface.json', JSON.stringify(await wish('api.describe', {}, { reading: true }), null, 2), 'application/json');
    } catch (e) {
      notifyFault(e);
    } finally {
      setSaving(false);
    }
  };
  const list = (
    <Page toolbar={
      <Toolbar label={t('tab.functions')}>
        <SearchInput label={t('search')} value={search} onChange={setSearch} />
        <Select label={t('module')} value={module} onChange={setModule} small options={[{ value: '', label: t('everything') }, ...modules.map((m) => ({ value: m, label: t.has(`modules.${m}`) ? t(`modules.${m}`) : m }))]} />
      </Toolbar>}>
      {gone && <p className="p-(--pad)">{t('gone', { name: gone.name })} {until(t, gone.ends)}</p>}
      {shown.length === 0 ? <Empty title={t('nothing.title')} body={t('nothing.body')} action={{ label: t('nothing.all'), run: () => { setSearch(''); setModule(''); } }} /> : (
        <List label={t('tab.functions')} items={shown} itemKey={(f) => f.name} onOpen={(f) => setParams({ function: f.name, recent: undefined })} render={(f) => (
          <span className="flex flex-col">
            <span className="flex min-w-0 flex-wrap items-center gap-2"><span className="min-w-0 font-mono text-small [overflow-wrap:anywhere]">{f.name}</span><Mark f={f} />{!f.may && <Badge>{t('mayNot')}</Badge>}</span>
            <span className="text-small text-soft">{f.title}</span>
          </span>
        )} />
      )}
    </Page>
  );
  return (
    <Split label={t('border')} size={340} min={240} detail={!!params.function} start={list} end={
      open ? <FunctionPage key={`${open.name} ${String(params.recent ?? '')}`} f={open} onBack={() => setParams({ function: undefined })} /> : (
        <Page padded>
          <Section title={t('start.title')} description={t('start.body')}>
            <div className="flex flex-col gap-4">
              <CodeBlock label={t('start.address')} text={`${location.origin}/api/v${all.interface}/wish/…`} wrap />
              <p className="max-w-prose">{t('start.limit', { count: all.limit })}</p>
              <p className="max-w-prose">{t('start.promise', { version: all.interface })}</p>
              <div><Button icon={Download} busy={saving} onClick={() => void save()}>{t('start.save')}</Button><p className="mt-1 max-w-prose text-small text-soft">{t('start.saveBody')}</p></div>
            </div>
          </Section>
        </Page>
      )} />
  );
}

/** "Do this by interface": what was just done on the screen, already filled in (API-01). */
function Recents({ all }: { all: Functions }) {
  const t = useT('interface');
  const { setParams } = useWindow();
  const known = new Map(all.functions.map((f) => [f.name, f]));
  const l = useRecent().filter((r) => known.has(r.action) && known.get(r.action)!.risk !== 'View');
  if (!l.length) return <Empty icon={History} title={t('recent.emptyTitle')} body={t('recent.emptyBody')} />;
  return (
    <Page padded>
      <Section title={t('tab.recent')} description={t('recent.about')}>
        <List label={t('tab.recent')} items={l} itemKey={(r) => String(r.id)} onOpen={(r) => setParams({ tab: 'functions', function: r.action, recent: r.id })} render={(r) => (
          <span className="flex flex-wrap items-center justify-between gap-2">
            <span className="min-w-0"><span className="block">{known.get(r.action)!.title}</span><span className="block font-mono text-small text-soft [overflow-wrap:anywhere]">{r.action}</span></span>
            <Time at={new Date(r.at).toISOString()} />
          </span>
        )} />
      </Section>
    </Page>
  );
}

/** Which token still uses something that ends, or that may change (API-07). */
function Uses({ all }: { all: Functions }) {
  const t = useT('interface');
  const { setParams } = useWindow();
  const uses = useWish<Use[]>('api.uses.list', {}, { on: ['token.*'] });
  const open = (u: Use) => setParams({ tab: 'functions', function: u.action });
  const columns: Column<Use>[] = [
    { id: 'name', header: t('uses.token'), value: (u) => u.name },
    { id: 'action', header: t('uses.function'), value: (u) => u.action, cell: (u) => <span className="font-mono text-small">{u.action}</span> },
    { id: 'person', header: t('uses.person'), width: 140, hideBelow: 700, value: (u) => u.person },
    { id: 'ends', header: t('uses.ends'), width: 220, hideBelow: 520, value: (u) => u.ends?.after ?? '', cell: (u) => (u.ends ? until(t, u.ends) : t('uses.open')) },
    { id: 'count', header: t('uses.count'), width: 90, hideBelow: 620, value: (u) => u.count },
    { id: 'lastAt', header: t('uses.last'), width: 130, hideBelow: 420, value: (u) => u.lastAt, cell: (u) => <Time at={u.lastAt} /> },
  ];
  const ending = all.functions.filter((f) => f.ends);
  return (
    <View state={uses}>
      {(l) => (
        <Page padded>
          {(['ending', 'trial'] as const).map((state) => {
            const rows = l.filter((u) => u.state === state);
            return (
              <Section key={state} title={t(`uses.${state}`)} description={t(`uses.${state}Body`)}>
                {rows.length ? <Table label={t(`uses.${state}`)} rows={rows} rowKey={(u) => `${u.token} ${u.action}`} columns={columns} onOpen={open} /> : <State tone="success">{t(`uses.${state}None`)}</State>}
              </Section>
            );
          })}
          {ending.length > 0 && (
            <Section title={t('uses.announced')}>
              <List label={t('uses.announced')} items={ending} itemKey={(f) => f.name} onOpen={(f) => setParams({ tab: 'functions', function: f.name })} render={(f) => <><span className="block font-mono text-small">{f.name}</span><span className="text-small text-soft">{until(t, f.ends!)}</span></>} />
            </Section>
          )}
          {all.gone.length > 0 && (
            <Section title={t('uses.gone')}>
              <List label={t('uses.gone')} items={all.gone} itemKey={(g) => g.name} render={(g) => <><span className="block font-mono text-small">{g.name}</span><span className="text-small text-soft">{until(t, g.ends)}</span></>} />
            </Section>
          )}
        </Page>
      )}
    </View>
  );
}
