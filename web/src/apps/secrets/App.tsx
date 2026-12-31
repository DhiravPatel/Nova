import { FileInput, Plus } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, useWindow, useWish } from '@/sdk';
import { Badge, Button, Page, SearchInput, Select, State, Table, Time, Toolbar, View } from '@/ui';
import { Bring } from './Bring.tsx';
import { DetailPage } from './Detail.tsx';
import { StoreDialog } from './Store.tsx';
import type { Listing, Secret } from './types.ts';

const server = '*server';
type Show = 'all' | 'attention' | 'unused';

/** What a person should look at. */
export const urgent = (s: Secret) => (s.left !== undefined && s.left <= 30) || !!s.change || s.copies > 0 || s.old;

export default function App() {
  const t = useT('scr');
  const win = useWindow();
  const p = win.params as { secret?: string; project?: string; add?: boolean; bring?: boolean };
  const state = useWish<Listing>('secrets.list', {}, { on: ['secret.*', 'project.*'], keep: true });
  const [text, setText] = useState('');
  const [show, setShow] = useState<Show>('all');
  const rows = useMemo(() => (state.data?.secrets ?? []).filter((s) =>
    (!p.project || (p.project === server ? s.project === '' : s.project === p.project)) && (show === 'all' || (show === 'unused' ? s.unused : urgent(s)))
    && `${s.name} ${s.projectName} ${s.origin ?? ''} ${s.note}`.toLowerCase().includes(text.trim().toLowerCase())), [state.data, p.project, show, text]);
  if (p.secret) return <DetailPage id={p.secret} scopes={state.data?.projects ?? []} onBack={() => win.setParams({ secret: undefined })} onOpen={(secret) => win.setParams({ secret })} />;
  const scopes = state.data?.projects ?? [];
  const may = can('secrets.write');
  const some = scopes.length > 0 || !!state.data?.server;
  return (
    <Page toolbar={
      <Toolbar label={t('app.title')}>
        {may && <Button variant="primary" icon={Plus} disabledReason={some ? undefined : t('list.noPlace')} onClick={() => win.setParams({ add: true })}>{t('store.open')}</Button>}
        {may && <Button icon={FileInput} disabledReason={scopes.some((x) => x.mine) ? undefined : t('list.noProject')} onClick={() => win.setParams({ bring: true })}>{t('bring.open')}</Button>}
        <span className="w-44"><Select label={t('list.place')} value={p.project ?? ''} onChange={(v) => win.setParams({ project: v || undefined })}
          options={[{ value: '', label: t('list.everywhere') }, ...scopes.map((x) => ({ value: x.id, label: x.name })), ...(state.data?.server ? [{ value: server, label: t('server') }] : [])]} /></span>
        <span className="w-44"><Select<Show> label={t('list.show')} value={show} onChange={setShow} options={(['all', 'attention', 'unused'] as const).map((value) => ({ value, label: t(`list.${value}`) }))} /></span>
        <span className="w-52"><SearchInput label={t('list.search')} value={text} onChange={setText} /></span>
      </Toolbar>
    }>
      <View state={state} isEmpty={(d) => d.secrets.length === 0}
        empty={{ title: t('list.empty'), body: t('list.emptyBody'), ...(may && some && { action: { label: t('store.open'), run: () => win.setParams({ add: true }) } }) }}>
        {() => rows.length === 0 ? <p className="p-(--pad) text-soft">{t('list.noMatch')}</p> : (
          <Table<Secret> label={t('app.title')} rows={rows} rowKey={(s) => s.id} onOpen={(s) => win.setParams({ secret: s.id })} fileName="secrets" scope={`${p.project ?? ''} ${show}`}
            summary={t('list.count', { count: rows.length })}
            columns={[
              { id: 'name', header: t('col.name'), value: (s) => s.name, mono: true },
              { id: 'state', header: t('col.state'), value: (s) => stateOf(s), width: 170, cell: (s) => <Mark s={s} /> },
              { id: 'place', header: t('col.place'), value: (s) => s.projectName || t('server'), width: 130, hideBelow: 520 },
              { id: 'env', header: t('col.env'), value: (s) => (s.env ? t(`env.${s.env}`) : ''), width: 120, cell: (s) => (s.env ? <Badge tone={s.env === 'production' ? 'danger' : 'neutral'}>{t(`env.${s.env}`)}</Badge> : null) },
              { id: 'uses', header: t('col.uses'), value: (s) => s.uses.length, width: 90, align: 'end', hideBelow: 640 },
              { id: 'changed', header: t('col.changed'), value: (s) => s.changedAt, width: 120, hideBelow: 720, cell: (s) => <Time at={s.changedAt} /> },
            ]} />
        )}
      </View>
      {p.add && state.data && <StoreDialog scopes={scopes} server={state.data.server} project={p.project === server ? '' : p.project} onClose={() => { win.setParams({ add: undefined }); state.retry(); }} />}
      {p.bring && state.data && <Bring scopes={scopes.filter((x) => x.mine)} project={p.project} onClose={() => { win.setParams({ bring: undefined }); state.retry(); }} />}
    </Page>
  );
}

export function stateOf(s: Secret) {
  if (s.change === 'running') return 'changing';
  if (s.change) return 'halfway';
  if (s.off) return 'off';
  if (s.left !== undefined && s.left < 0) return 'over';
  if (s.left !== undefined && s.left <= 30) return 'soon';
  if (s.copies > 0) return 'copied';
  if (s.old) return 'old';
  return s.unused ? 'unused' : 'fine';
}

const tones = { changing: 'busy', halfway: 'warning', off: 'off', over: 'danger', soon: 'warning', copied: 'warning', old: 'warning', unused: 'off', fine: 'success' } as const;

export function Mark({ s }: { s: Secret }) {
  const t = useT('scr');
  const x = stateOf(s);
  return <State tone={tones[x]}>{t(`state.${x}`, { days: s.left ?? 0 })}</State>;
}
