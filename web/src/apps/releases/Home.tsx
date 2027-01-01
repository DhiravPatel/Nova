import { Plus, Rocket, SearchX, Undo2 } from 'lucide-react';
import { useMemo, useRef } from 'react';
import { useT } from '@/i18n';
import { can } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Card, Dialog, Empty, List, Page, SearchInput, Table, Time, Toolbar, useSize, View, type MenuItem, type ViewState } from '@/ui';
import { History } from './History.tsx';
import type { App, Env } from './types.ts';
import { EnvMark, EnvState, isOn, nameOf, titleOf, useMay, useParams } from './work.tsx';

interface Place { app: App; env: Env }
/** Broken and moving things first, then by name. */
const rank = ({ env: e }: Place) => (e.now && !['ready', 'starting', ''].includes(e.now.phase) && e.live && !e.stopped ? 0 : isOn(e.run) ? 1 : e.frozen ? 2 : e.live ? 3 : 4);
const lastOf = (e: Env) => e.run?.startedAt ?? e.last?.endedAt ?? e.last?.startedAt ?? e.live?.createdAt;
const placesOf = (apps: App[]): Place[] => apps.flatMap((app) => app.envs.map((env) => ({ app, env })));
export const canGoBack = (e: Env) => !!e.live && !(e.run && ['waiting', 'running'].includes(e.run.state));

export function Home({ state }: { state: ViewState<App[]> }) {
  const t = useT('dep');
  const { p, set, go } = useParams();
  const may = useMay();
  const words = (p.search ?? '').trim().toLowerCase();
  const apps = useMemo(() => (state.data ?? []).filter((a) => !p.project || a.project === p.project), [state.data, p.project]);
  const list = useMemo(() => placesOf(apps).filter(({ app, env }) => [app.name, app.projectName, env.label, ...env.addresses.map((a) => a.name)].join(' ').toLowerCase().includes(words)).sort((a, b) => rank(a) - rank(b) || a.app.name.localeCompare(b.app.name)), [apps, words]);
  const prepare = () => go({ ask: 'prepare', project: p.project });
  if (p.tab === 'history') {
    return (
      <Page toolbar={<Toolbar label={t('history.title')}><Button onClick={() => go({})}>{t('home.all')}</Button><h1 className="font-semibold">{t('history.title')}</h1></Toolbar>}>
        <View state={state} isEmpty={(l) => !l.length} empty={{ title: t('history.empty') }}>{(l) => <HistoryOf apps={l} />}</View>
      </Page>
    );
  }
  return (
    <Page toolbar={
      <Toolbar label={t('app.title')}>
        {may.manage && <Button icon={Plus} variant={apps.length ? 'normal' : 'primary'} onClick={prepare}>{t('prepare.open')}</Button>}
        {p.project && <Button onClick={() => go({})}>{t('home.all')}</Button>}
        <Toolbar.Space />
        {apps.length > 0 && <SearchInput label={t('home.search')} value={p.search ?? ''} onChange={(v) => set({ search: v || undefined }, { replace: true })} />}
      </Toolbar>
    }>
      <View state={state} isEmpty={() => !list.length} empty={apps.length
        ? { icon: SearchX, title: t('home.noMatch'), body: t('home.noMatchBody', { text: p.search ?? '' }), action: { label: t('home.clear'), run: () => set({ search: undefined }, { replace: true }) } }
        : { icon: Rocket, title: t('home.empty'), body: t('home.emptyBody'), action: may.manage ? { label: t('prepare.open'), icon: Plus, run: prepare } : undefined }}>
        {() => <Places list={list} />}
      </View>
    </Page>
  );
}

function HistoryOf({ apps }: { apps: App[] }) {
  const t = useT('dep');
  const { go } = useParams();
  if (apps.length === 1) return <History app={apps[0]!} />;
  return <div className="p-(--pad)"><p className="mb-2 text-soft">{t('history.choose')}</p><List label={t('history.choose')} items={apps} itemKey={(a) => a.id} onOpen={(a) => go({ app: a.id, tab: 'history' })} render={(a) => display(a.name)} /></div>;
}

function Places({ list }: { list: Place[] }) {
  const t = useT('dep');
  const { go } = useParams();
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  const deploy = can('apps.deploy');
  const open = ({ app, env }: Place) => go({ app: app.id, env: env.name });
  const menu = ([x]: Place[]): MenuItem[] => (!x ? [] : [
    { label: t('home.open'), run: () => open(x) },
    ...(deploy ? [{ label: t('release.open'), icon: Rocket, run: () => go({ app: x.app.id, env: x.env.name, ask: 'release' }) }] : []),
    ...(deploy && canGoBack(x.env) ? [{ label: t('back.open'), icon: Undo2, run: () => go({ app: x.app.id, env: x.env.name, ask: 'back' }) }] : []),
    { label: t('history.open'), run: () => go({ app: x.app.id, env: x.env.name, tab: 'history' }) },
  ]);
  const address = (e: Env) => (e.addresses[0] ? display(e.addresses[0].name) : t('address.none'));
  return (
    <div ref={box} className="h-full">
      {width > 0 && width < 640 ? (
        <div className="h-full overflow-auto p-(--pad)">
          <h2 className="sr-only">{t('home.title')}</h2>
          <p className="mb-2 text-small text-soft">{t('home.count', { count: list.length })}</p>
          <ul aria-label={t('home.title')} className="flex flex-col gap-3">
            {list.map((x) => (
              <li key={`${x.app.id} ${x.env.name}`}>
                <Card title={display(x.app.name)} onOpen={() => open(x)} actions={<EnvMark env={x.env} />}>
                  <EnvState env={x.env} />
                  {x.env.live && <p className="[overflow-wrap:anywhere]">{titleOf(x.env.live)}</p>}
                  <p className="text-small text-soft [overflow-wrap:anywhere]">{address(x.env)}{lastOf(x.env) && <> · <Time at={lastOf(x.env)} /></>}</p>
                  {deploy && canGoBack(x.env) && <div className="relative z-1"><Button icon={Undo2} aria-label={t('back.openName', { app: display(x.app.name), env: display(x.env.label) })} onClick={() => go({ app: x.app.id, env: x.env.name, ask: 'back' })}>{t('back.open')}</Button></div>}
                </Card>
              </li>
            ))}
          </ul>
        </div>
      ) : (
        <Table<Place> label={t('home.title')} rows={list} rowKey={(x) => `${x.app.id} ${x.env.name}`} onOpen={open} menu={menu} fileName="applications" summary={t('home.count', { count: list.length })} columns={[
          { id: 'name', header: t('col.app'), value: (x) => `${x.app.name} ${x.env.label}`, cell: ({ app, env }) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{display(app.name)}</span><EnvMark env={env} /></span> },
          { id: 'state', header: t('col.state'), value: rank, width: 240, cell: (x) => <EnvState env={x.env} /> },
          { id: 'live', header: t('col.live'), value: (x) => nameOf(x.env.live), cell: (x) => (x.env.live ? <span title={titleOf(x.env.live)}>{titleOf(x.env.live)}</span> : <span className="text-soft">{t('env.nothing')}</span>) },
          { id: 'address', header: t('col.address'), value: (x) => x.env.addresses[0]?.name, hideBelow: 760, width: 190, cell: (x) => <span className={x.env.addresses.length ? '' : 'text-soft'}>{address(x.env)}</span> },
          { id: 'last', header: t('col.last'), value: (x) => lastOf(x.env), width: 130, cell: (x) => <Time at={lastOf(x.env)} /> },
        ]} />
      )}
    </div>
  );
}

/** Release and Go back from the search or the dock do not know yet where. */
export function ChooseDialog({ apps, what, onClose }: { apps: App[]; what: 'release' | 'back'; onClose: () => void }) {
  const t = useT('dep');
  const { go } = useParams();
  const list = placesOf(apps).filter((x) => what === 'release' || canGoBack(x.env));
  return (
    <Dialog open onClose={onClose} title={t(`choose.${what}`)}>
      {list.length ? (
        <List label={t(`choose.${what}`)} items={list} itemKey={(x) => `${x.app.id} ${x.env.name}`} onOpen={(x) => go({ app: x.app.id, env: x.env.name, ask: what }, { replace: true })}
          render={({ app, env }) => <span className="flex flex-wrap items-center gap-2"><span className="font-semibold">{display(app.name)}</span><EnvMark env={env} /><span className="text-soft">{env.live ? nameOf(env.live) : t('env.nothing')}</span></span>} />
      ) : <Empty title={t(what === 'back' ? 'choose.noBack' : 'home.empty')} />}
    </Dialog>
  );
}
