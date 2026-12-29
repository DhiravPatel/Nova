import { Cog, Cpu, EyeOff, FileText } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useCan, useWindow, useWish } from '@/sdk';
import { Button, Empty, List, LogView, Notice, Page, SearchInput, Segmented, Split, Toolbar, View } from '@/ui';
import { Hiding } from './Hiding.tsx';
import type { Source, Sources } from './types.ts';

const idOf = (s: Source) => `${s.kind}:${s.name ?? ''}`;
const icons = { service: Cog, kernel: Cpu, file: FileText } as const;
type From = 'lines' | '3600' | '86400';

export default function App() {
  const t = useT('log');
  const { params, setParams } = useWindow();
  const manage = useCan('logs.manage');
  const state = useWish<Sources>('logs.sources', {}, { keep: true });
  const [search, setSearch] = useState('');
  const [size, setSize] = useState(240);
  const now = String(params.source ?? '');
  if (params.view === 'hiding' && manage) return <Hiding back={() => setParams({ view: undefined })} />;
  const title = (s: Source) => (s.kind === 'kernel' ? t('kernel') : (s.name ?? '').replace(/\.service$/, ''));
  const list = (
    <Page toolbar={<Toolbar label={t('choose')}><div className="min-w-0 flex-1"><SearchInput value={search} onChange={setSearch} label={t('search')} /></div></Toolbar>}
      footer={manage ? <Button small variant="quiet" icon={EyeOff} onClick={() => setParams({ view: 'hiding' })}>{t('hiding.title')}</Button> : undefined}>
      <View state={state} isEmpty={(d) => !d.sources.some((s) => title(s).toLowerCase().includes(search.toLowerCase()))} search={{ text: search, clear: () => setSearch('') }} empty={{ title: state.data?.missing?.message ?? t('none'), body: state.data?.missing?.next }}>
        {(d) => (
          <>
            {d.missing && <div className="p-2"><Notice tone="warning" title={d.missing.message}>{d.missing.next}</Notice></div>}
            {(['kernel', 'service', 'file'] as const).map((kind) => {
              const l = d.sources.filter((s) => s.kind === kind && title(s).toLowerCase().includes(search.toLowerCase()));
              const Icon = icons[kind];
              return l.length > 0 && (
                <section key={kind} aria-label={t(`kind.${kind}`)}>
                  <h2 className="px-(--pad) pt-3 pb-1 text-small font-semibold text-soft">{t(`kind.${kind}`)}</h2>
                  <List label={t(`kind.${kind}`)} items={l} itemKey={idOf} onOpen={(s) => setParams({ source: idOf(s) })} render={(s) => (
                    <span className="flex min-w-0 items-center gap-2" aria-current={idOf(s) === now || undefined}>
                      <Icon size={16} aria-hidden className={idOf(s) === now ? 'text-accent' : 'text-soft'} /><span className={`min-w-0 flex-1 truncate ${idOf(s) === now ? 'font-semibold' : ''}`} title={s.path ?? s.name}>{title(s)}</span>
                      {s.size !== undefined && <span className="shrink-0 text-small text-soft tabular-nums">{format.bytes(s.size)}</span>}
                    </span>
                  )} />
                </section>
              );
            })}
          </>
        )}
      </View>
    </Page>
  );
  return <Split label={t('width')} size={size} onSize={setSize} min={180} detail={!!now} start={list} end={now ? <Log key={now} id={now} /> : <Empty icon={FileText} title={t('pick')} body={t('pickBody')} />} />;
}

function Log({ id }: { id: string }) {
  const t = useT('log');
  const { setParams, params } = useWindow();
  const from = (['3600', '86400'].includes(String(params.from)) ? params.from : 'lines') as From;
  const [since, setSince] = useState(() => ({ from, at: new Date(Date.now() - (Number(from) || 0) * 1000).toISOString() }));
  if (since.from !== from) setSince({ from, at: new Date(Date.now() - (Number(from) || 0) * 1000).toISOString() });
  const kind = id.slice(0, id.indexOf(':'));
  const name = id.slice(id.indexOf(':') + 1);
  const file = kind === 'file' || kind === 'path';
  const input = kind === 'path' ? { kind, path: name } : { kind, ...(name && { name }) };
  return (
    <LogView label={t('of', { name: name || t('kernel') })} stream="logs.follow" input={{ ...input, ...(!file && Number(from) && { since: since.at }) }} fileName={(name || 'kernel').split('/').at(-1)!} empty={{ title: t('empty'), body: t(file ? 'emptyFile' : 'emptyService') }}>
      <div className="@xl:hidden"><Button small variant="quiet" onClick={() => setParams({ source: undefined })}>{t('back')}</Button></div>
      {!file && <Segmented label={t('from')} value={from} onChange={(v) => setParams({ from: v === 'lines' ? undefined : v })} options={[{ value: 'lines', label: t('lines') }, { value: '3600', label: t('hour') }, { value: '86400', label: t('day') }]} />}
    </LogView>
  );
}
