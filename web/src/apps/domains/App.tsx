import { useT } from '@/i18n';
import { Tabs, View } from '@/ui';
import { AddressPage } from './Address.tsx';
import { AuthorityPage } from './Authority.tsx';
import { ConnectPage } from './Connect.tsx';
import { FoundPage } from './Found.tsx';
import { Home } from './Home.tsx';
import { useOverview, useParams } from './work.tsx';

const tabs = ['addresses', 'found', 'certificates'] as const;

export default function App() {
  const t = useT('dom');
  const { p, go } = useParams();
  const state = useOverview();
  if (p.address) return <AddressPage key={p.address} id={p.address} />;
  if (p.connect) return <View state={state} skeleton="text">{(o) => <ConnectPage o={o} />}</View>;
  const tab = tabs.find((x) => x === p.tab) ?? 'addresses';
  const others = state.data?.servers.reduce((n, s) => n + (s.installed ? 0 : s.sites.length), 0) ?? 0;
  return (
    <Tabs label={t('app.title')} value={tab} onChange={(v) => go({ tab: v === 'addresses' ? undefined : v })} tabs={tabs.map((id) => ({ id, label: t(`tab.${id}`), mark: id === 'found' && others > 0 ? <span className="text-small text-soft">{others}</span> : undefined }))}>
      {tab === 'certificates' ? <AuthorityPage /> : <View state={state} skeleton="rows">{(o) => (tab === 'found' ? <FoundPage o={o} /> : <Home o={o} state={state} />)}</View>}
    </Tabs>
  );
}
