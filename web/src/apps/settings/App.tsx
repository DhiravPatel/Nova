import { ArrowLeft, Braces, ScanSearch } from 'lucide-react';
import { useMemo } from 'react';
import { useT } from '@/i18n';
import { can, openApp, useCan, useWindow, useWish } from '@/sdk';
import { Button, List, Page, SearchInput, Section, Split, Toolbar, Tree, View, type TreeNode } from '@/ui';
import { StandardPage } from './Back.tsx';
import { LookPage } from './Look.tsx';
import { ModulesPage } from './Modules.tsx';
import { MarkPage, MemoryPage, PrivacyPage, RecordsPage } from './Pages.tsx';
import { PastPage } from './Past.tsx';
import { RegionPage } from './Region.tsx';
import { Row } from './Row.tsx';
import { find, helpful, items } from './search.ts';
import type { Setting } from './types.ts';
import { groupName, groupOf } from './words.ts';

const modules = ['IAM', 'FIL', 'TRM', 'EDT', 'MON', 'ALR', 'STO', 'UPD', 'AUD'];
const place = (m: string) => (modules.includes(m) ? modules.indexOf(m) : 99);
const open = new Set(['you', 'server']);

export default function App() {
  const list = useWish<{ settings: Setting[] }>('settings.list', {}, { on: 'setting.changed' });
  return <View state={list} skeleton="cards">{(d) => <Settings settings={d.settings} />}</View>;
}

function Settings({ settings }: { settings: Setting[] }) {
  const t = useT('settings');
  const { params, setParams } = useWindow();
  const manage = useCan('server.settings');
  const modules = useCan('server.modules');
  const text = typeof params.search === 'string' ? params.search : '';
  const key = typeof params.key === 'string' ? params.key : undefined;
  const wanted = settings.find((s) => s.key === key);
  const group = typeof params.group === 'string' ? params.group : wanted ? groupOf(wanted) : undefined;

  const nodes = useMemo((): TreeNode[] => {
    const of = (personal: boolean) => [...new Set(settings.filter((s) => s.personal === personal).map(groupOf))].filter((g) => g.includes('.')).sort((a, b) => place(a.split('.')[1]!) - place(b.split('.')[1]!));
    const node = (id: string): TreeNode => ({ id, label: groupName(t, id) });
    return [
      { id: 'you', label: t('you'), children: ['look', 'region', 'messages', ...of(true)].map(node) },
      { id: 'server', label: t('server'), children: [...(manage ? ['mark'] : []), ...(modules ? ['modules'] : []), ...of(false), ...(manage ? ['memory', 'records', 'privacy'] : [])].map(node) },
      node('history'), node('back'),
    ];
  }, [settings, manage, modules, t]);
  const go = (g: string, k?: string) => setParams({ group: g, key: k, search: undefined, scope: undefined });

  return (
    <Page toolbar={
      <Toolbar label={t('app.title')}>
        {(group || text) && <span className="@min-[560px]:hidden"><Button icon={ArrowLeft} variant="quiet" onClick={() => setParams({ group: undefined, key: undefined, search: undefined })}>{t('allGroups')}</Button></span>}
        <SearchInput label={t('search')} value={text} delayMs={0} onChange={(v) => setParams({ search: v || undefined }, { replace: true })} />
      </Toolbar>
    }>
      <Split label={t('border')} size={230} min={180} detail={!!group || !!text}
        start={<Tree label={t('nav')} nodes={nodes} expanded={open} onExpand={() => {}} selected={text ? null : (group ?? 'look')} onSelect={(id) => !open.has(id) && go(id)} />}
        end={<div className="@container p-(--pad)">{text ? <Found settings={settings} text={text} manage={manage} go={go} /> : <Group group={group ?? 'look'} settings={settings} marked={key} manage={manage} />}</div>} />
    </Page>
  );
}

function Group({ group, settings, marked, manage }: { group: string; settings: Setting[]; marked?: string; manage: boolean }) {
  const t = useT('settings');
  if (group === 'look' || group === 'messages') return <Section title={t(`groups.${group}`)} description={t(`about.${group}`)}><LookPage page={group} marked={marked} /></Section>;
  if (group === 'history') return <PastPage settings={settings} only={marked} />;
  if (group === 'region') return <RegionPage settings={settings} marked={marked} />;
  if (group === 'back') return <StandardPage settings={settings} />;
  if (group === 'modules' && can('server.modules')) return <ModulesPage />;
  if (manage) {
    if (group === 'mark') return <MarkPage />;
    if (group === 'memory') return <MemoryPage />;
    if (group === 'privacy') return <PrivacyPage />;
    if (group === 'records') return <RecordsPage keep={settings.find((s) => groupOf(s) === 'records')} marked={!!marked} />;
  }
  const own = settings.filter((s) => groupOf(s) === group);
  return (
    <Section title={groupName(t, group)} description={t(group.startsWith('you') ? 'about.you' : 'about.server')}>
      {group === 'server.INS' && can('server.adopt') && <div className="mb-3"><Button icon={ScanSearch} onClick={() => openApp('welcome', { tab: 'found' })}>{t('adopt')}</Button></div>}
      {group === 'server.API' && <div className="mb-3"><Button icon={Braces} onClick={() => openApp('interface')}>{t('interface')}</Button></div>}
      {own.map((s) => <Row key={s.key} s={s} marked={s.key === marked} />)}
    </Section>
  );
}

function Found({ settings, text, manage, go }: { settings: Setting[]; text: string; manage: boolean; go: (group: string, key?: string) => void }) {
  const t = useT('settings');
  const all = useMemo(() => items(t, settings, manage, can('server.modules')), [t, settings, manage]);
  const hits = useMemo(() => find(all, text), [all, text]);
  if (!hits.length) {
    const more = helpful(text);
    return (
      <Section title={t('noMatch.title')} description={t('noMatch.body')}>
        {more.length > 0 && <><p className="mb-1 font-semibold">{t('noMatch.apps')}</p><List label={t('noMatch.apps')} items={more} itemKey={(m) => m.app.id + m.title} onOpen={(m) => openApp(m.app.id, m.params)} render={(m) => m.title} /></>}
      </Section>
    );
  }
  return (
    <Section title={t('found', { count: hits.length })}>
      <List label={t('found', { count: hits.length })} items={hits} itemKey={(i) => i.id} onOpen={(i) => go(i.group, i.key)} render={(i) => (
        <span className="block">
          <span className="flex flex-wrap items-baseline justify-between gap-x-3"><span className="font-semibold">{i.name}</span><span className="text-small text-soft">{groupName(t, i.group)}</span></span>
          <span className="block text-soft">{i.about}</span>
        </span>
      )} />
    </Section>
  );
}
