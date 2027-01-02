import { Archive, PackageCheck, RotateCcw, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, notify, useAction, useRun, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Card, FaultNotice, JobProgress, List, Page, SearchInput, Section, State, Toolbar, View } from '@/ui';
import { Detail } from './Detail.tsx';
import type { Done, Installed, InstalledList } from './types.ts';
import { changes, iconOf, type T } from './work.tsx';

const tones = { installing: 'neutral', ready: 'success', unready: 'danger', updating: 'neutral', removing: 'neutral', kept: 'neutral' } as const;

/** How an application is, from its own state and that of its parts. */
export function AppStateView({ a, t }: { a: Installed; t: T }) {
  const down = a.state === 'ready' && a.parts.some((p) => p.state !== 'running' || p.health === 'unhealthy');
  return <State tone={down ? 'danger' : tones[a.state]}>{t(down ? 'state.down' : `state.${a.state}`)}</State>;
}

/** What is installed (APP-03), and data that wait (APP-04). */
export function InstalledPage() {
  const t = useT('app');
  const { params, setParams } = useWindow();
  const list = useWish<InstalledList>('store.installed', {}, { on: changes, everyMs: 30_000, keep: true });
  const text = String(params.find ?? '');
  if (params.app) return <Detail id={String(params.app)} />;
  const fits = (a: Installed) => `${a.name} ${a.title} ${a.projectName}`.toLowerCase().includes(text.toLowerCase());
  return (
    <Page padded toolbar={<Toolbar label={t('tab.installed')}><SearchInput label={t('find')} value={text} onChange={(v) => setParams({ find: v || undefined }, { replace: true })} /></Toolbar>}>
      <View
        state={list} skeleton="cards" isEmpty={(d) => !d.apps.some(fits) && !d.kept.some(fits)} search={text ? { text, clear: () => setParams({ find: undefined }) } : undefined}
        empty={{ icon: PackageCheck, title: t('installed.empty'), body: t('store.first'), action: { label: t('installed.look'), run: () => setParams({ tab: undefined }) } }}
      >
        {(d) => (
          <div className="flex flex-col gap-4">
            {d.apps.some(fits) && <ul aria-label={t('tab.installed')} className="grid grid-cols-1 gap-4 @2xl:grid-cols-2 @5xl:grid-cols-3">{d.apps.filter(fits).map((a) => <li key={a.id}><One a={a} /></li>)}</ul>}
            {d.kept.some(fits) && <Kept list={d.kept.filter(fits)} again={list.retry} />}
          </div>
        )}
      </View>
    </Page>
  );
}

function One({ a }: { a: Installed }) {
  const t = useT('app');
  const { setParams } = useWindow();
  return (
    <Card title={display(a.name)} icon={iconOf(a.icon)} onOpen={() => setParams({ app: a.id })}>
      <p className="text-soft">{t('card.of', { title: a.title, version: a.version })}</p>
      <div className="flex flex-wrap items-center gap-2">
        <AppStateView a={a} t={t} />
        {a.newer && <Badge tone="info">{t('mark.newer', { version: a.newer })}</Badge>}
        {a.ended && <Badge tone="warning">{t('mark.ended')}</Badge>}
        {a.state === 'ready' && !a.opened && <Badge tone="warning">{t('mark.first')}</Badge>}
      </div>
      <p className="text-small text-soft">{a.host ? display(a.host) : t('private')}{a.projectName && ` · ${t('card.project', { name: display(a.projectName) })}`}</p>
    </Card>
  );
}

/** Data of removed applications, until their time is over. */
function Kept({ list, again }: { list: Installed[]; again: () => void }) {
  const t = useT('app');
  const { setParams } = useWindow();
  const [which, setWhich] = useState('');
  const back = useRun<{ app: string; name: string }, Done>('store.kept.back', (r) => { notify({ tone: 'success', text: t('kept_.isBack', { name: display(r.name) }) }); setParams({ app: r.app }); });
  const drop = useAction<{ app: string; name: string }>('store.kept.remove', {
    faults: 'inline', onDone: again, done: (_, i) => t('kept_.gone', { name: display(i.name) }),
    ask: (i) => ({ title: t('kept_.ask', { name: display(i.name) }), body: t('kept_.askBody'), verb: t('kept_.drop'), keep: t('kept_.leave'), danger: true }),
  });
  const fault = back.fault ?? drop.fault;
  return (
    <Section title={t('kept_.title')} description={t('kept_.body')}>
      {fault && <div className="mb-3"><FaultNotice fault={fault} /></div>}
      <List label={t('kept_.title')} items={list} itemKey={(a) => a.id} render={(a) => (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <Archive size={18} aria-hidden />
          <span className="min-w-0 flex-1 basis-48"><strong>{display(a.name)}</strong> <span className="text-soft">{t('card.of', { title: a.title, version: a.version })}</span><br /><span className="text-small text-soft">{t('kept_.until', { date: format.date(a.until ?? '') })}</span></span>
          {back.job && which === a.id ? <JobProgress job={back.job} compact /> : can('store.install') && (
            <span className="flex flex-wrap gap-2">
              <Button small icon={RotateCcw} busy={back.busy && which === a.id} onClick={() => { setWhich(a.id); void back.go({ app: a.id, name: a.name }); }}>{t('kept_.back')}</Button>
              <Button small variant="quiet" icon={Trash2} busy={drop.busy} onClick={() => void drop.run({ app: a.id, name: a.name })}>{t('kept_.drop')}</Button>
            </span>
          )}
        </div>
      )} />
    </Section>
  );
}
