import { AppWindow, DoorOpen, ShieldCheck } from 'lucide-react';
import { useT } from '@/i18n';
import { useCan, useWindow, useWish } from '@/sdk';
import { Empty, Tabs } from '@/ui';
import { Holder } from './Holder.tsx';
import { Ports } from './Ports.tsx';
import { Preview } from './Preview.tsx';
import { Separation } from './Separation.tsx';
import type { Separation as S } from './types.ts';

export default function App() {
  const t = useT('prv');
  const { params, setParams } = useWindow();
  const list = useCan('ports.read');
  const port = Number(params.port);
  const shown = Number.isInteger(port) && port > 0 && port < 65536;
  const separation = useWish<S>('previews.separation', {}, { keep: true });
  const gate = separation.data?.ports[0] ?? 8444;
  const tabs = [
    ...(list ? [{ id: 'ports', label: t('tab.ports'), icon: DoorOpen }] : []),
    ...(shown || !list ? [{ id: 'preview', label: shown ? t('titleOf', { port: String(port) }) : t('tab.preview'), icon: AppWindow, closable: shown }] : []),
    { id: 'separation', label: t('tab.separation'), icon: ShieldCheck },
  ];
  const wanted = String(params.tab ?? (shown ? 'preview' : 'ports'));
  const tab = tabs.some((x) => x.id === wanted) ? wanted : tabs[0]!.id;
  const conflict = Number(params.conflict);
  return (
    <>
      <Tabs label={t('app.title')} tabs={tabs} value={tab} onChange={(v) => setParams({ tab: v })} onClose={() => setParams({ port: undefined, path: undefined, name: undefined, tab: undefined })}>
        {tab === 'ports' ? <Ports /> : tab === 'separation' ? <Separation /> : shown ? <Preview key={port} port={port} gate={gate} /> : <Empty title={t('choose')} />}
      </Tabs>
      {list && conflict > 0 && conflict < 65536 && <Holder port={conflict} project={params.project ? String(params.project) : undefined} onClose={() => setParams({ conflict: undefined }, { replace: true })} />}
    </>
  );
}
