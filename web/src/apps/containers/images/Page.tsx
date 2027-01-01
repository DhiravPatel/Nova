import { Box, Download, Hammer, KeyRound, Layers2, Package, RefreshCw, Send, Tag, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Menu, Page, SearchInput, State, Table, Time, Toolbar, View, type MenuItem } from '@/ui';
import { EngineChoice, NoEngine, useEngine } from '../frame.tsx';
import { Build } from './Build.tsx';
import { Inside, Names, Pull, Push } from './dialogs.tsx';
import { Registries } from './Registries.tsx';
import type { Image, Images } from './types.ts';
import { Updates } from './Updates.tsx';

export const nameOf = (i: Image) => i.names[0] ?? i.digests[0]?.split('@')[0] ?? i.id.replace('sha256:', '').slice(0, 12);

/** Images: what is here, who uses it, and the ways in and out. */
export default function ImagesPage() {
  const { params, setParams } = useWindow();
  const e = useEngine();
  const back = () => setParams({ page: undefined, project: undefined });
  if (e.look.data && !e.engine) return <NoEngine />;
  switch (params.page) {
    case 'updates': return <Updates back={back} />;
    case 'registries': return <Registries back={back} engine={e.engine?.kind} />;
    case 'build': return <Build back={back} engine={e.engine?.kind} full={e.full} />;
    default: return <All e={e} />;
  }
}

function All({ e }: { e: ReturnType<typeof useEngine> }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const [search, setSearch] = useState('');
  const [at, setAt] = useState<{ image: Image; what: 'inside' | 'names' | 'push' } | null>(null);
  const may = useCan('images.manage');
  const build = useCan('images.build');
  const create = useCan('containers.create');
  const engine = e.engine?.kind ?? '';
  const state = useWish<Images>('images.list', { engine }, { on: ['image.*', 'container.*', 'engine.*'], enabled: !!engine });
  const drop = useAction<{ engine: string; id: string; name: string; names: string[] }, { freed: number }>('images.remove', {
    ask: (i) => ({ title: t('images.removeTitle', { name: i.name }), body: t('images.removeBody', { names: i.names.join(', ') || i.name, count: Math.max(1, i.names.length) }), verb: t('images.removeVerb', { name: i.name }), keep: t('images.keep') }),
    done: (o, i) => t('images.removed', { name: i.name, size: format.bytes(o.freed) }), invalidate: 'images.list',
  });
  const why = !may ? t('no.right') : !e.full ? t('no.view') : undefined;
  const menu = ([i]: Image[]): MenuItem[] => {
    if (!i) return [];
    const inUse = i.release ? t('images.forRelease') : i.users.length ? t('images.usedBy', { names: i.users.map((u) => u.name).join(', '), count: i.users.length }) : undefined;
    return [
      { label: t('images.inside'), icon: Layers2, run: () => setAt({ image: i, what: 'inside' }), disabledReason: may ? undefined : t('no.right') },
      { label: t('images.run'), icon: Box, run: () => setParams({ view: 'create', engine, image: nameOf(i) }), disabledReason: !create ? t('no.right') : !e.full ? t('no.view') : undefined },
      { label: t('images.names'), icon: Tag, run: () => setAt({ image: i, what: 'names' }), disabledReason: why }, { label: t('images.push'), icon: Send, run: () => setAt({ image: i, what: 'push' }), disabledReason: why },
      'divider', { label: t('images.remove'), icon: Trash2, danger: true, run: () => void drop.run({ engine, id: i.id, name: nameOf(i), names: i.names }), disabledReason: why ?? inUse },
    ];
  };
  const pull = () => setParams({ fetch: '1' });
  return (
    <Page toolbar={(
      <Toolbar label={t('bar')}>
        <EngineChoice of={e} /><SearchInput value={search} onChange={setSearch} label={t('images.search')} /><Toolbar.Space />
        <Menu align="end" trigger={<Button>{t('actions')}</Button>} items={[
          { label: t('images.build'), icon: Hammer, run: () => setParams({ page: 'build' }), disabledReason: !build ? t('no.right') : undefined }, { label: t('images.updates'), icon: RefreshCw, run: () => setParams({ page: 'updates' }) },
          { label: t('images.registries'), icon: KeyRound, run: () => setParams({ page: 'registries' }), disabledReason: may ? undefined : t('no.right') },
        ]} />
        <Button variant="primary" icon={Download} disabledReason={why} onClick={pull}>{t('images.pull')}</Button>
      </Toolbar>
    )}>
      <View state={state} isEmpty={(d) => !d.images.length} empty={{ icon: Package, title: t('images.none'), body: t('images.noneBody'), action: why ? undefined : { label: t('images.pull'), run: pull } }}
        search={search && state.data && !found(state.data.images, search).length ? { text: search, clear: () => setSearch('') } : undefined}>
        {(d) => (
          <Table label={t('section.images')} rows={found(d.images, search)} rowKey={(i) => i.id} onOpen={may ? (image) => setAt({ image, what: 'inside' }) : undefined} menu={menu} fileName="images" scope={engine}
            summary={d.whole ? t('images.sum', { count: d.images.length, size: format.bytes(d.total), store: format.bytes(d.store) }) : t('images.count', { count: d.images.length })}
            columns={[
              { id: 'name', header: t('col.name'), value: nameOf, sortable: true, cell: (i) => <span className="flex min-w-0 items-center gap-2"><span className="truncate" title={i.names.join(', ') || i.id}>{nameOf(i)}</span>{i.names.length > 1 && <Badge>{t('images.more', { count: i.names.length - 1 })}</Badge>}{!i.names.length && <Badge>{t('images.nameless')}</Badge>}</span> },
              { id: 'use', header: t('images.use'), value: (i) => i.users.map((u) => u.name).join(', '), width: 190, cell: (i) => <State tone={i.release ? 'info' : i.users.some((u) => u.running) ? 'success' : i.users.length ? 'neutral' : 'off'}>{i.release ? t('images.release') : i.users.length ? i.users.map((u) => u.name).join(', ') : t('images.unused')}</State> },
              { id: 'size', header: t('images.size'), value: (i) => i.size, width: 100, align: 'end', sortable: true, hideBelow: 460, cell: (i) => format.bytes(i.size) },
              { id: 'alone', header: t('images.alone'), value: (i) => (i.shared < 0 ? null : i.size - i.shared), width: 120, align: 'end', sortable: true, hideBelow: 820, cell: (i) => (i.shared < 0 ? '–' : format.bytes(i.size - i.shared)) },
              { id: 'at', header: t('images.made'), value: (i) => i.createdAt, width: 120, sortable: true, hideBelow: 640, cell: (i) => <Time at={i.createdAt} /> },
            ]} />
        )}
      </View>
      {!!params.fetch && engine && <Pull engine={engine} first={String(params.fetch) === '1' ? '' : String(params.fetch)} onClose={() => setParams({ fetch: undefined })} />}
      {at?.what === 'inside' && <Inside engine={engine} image={at.image} onClose={() => setAt(null)} />}
      {at?.what === 'names' && <Names engine={engine} image={state.data?.images.find((i) => i.id === at.image.id) ?? at.image} onClose={() => setAt(null)} />}
      {at?.what === 'push' && <Push engine={engine} image={at.image} onClose={() => setAt(null)} />}
    </Page>
  );
}
const found = (l: Image[], text: string) => l.filter((i) => [...i.names, ...i.digests, i.id, ...i.users.map((u) => u.name)].some((x) => x.toLowerCase().includes(text.trim().toLowerCase())));
