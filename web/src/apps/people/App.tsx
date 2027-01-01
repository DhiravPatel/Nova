import { useT } from '@/i18n';
import { useCan, useWish } from '@/sdk';
import { Count, Tabs } from '@/ui';
import { OwnershipPage } from './Ownership.tsx';
import { PeoplePage } from './People.tsx';
import { PersonView } from './Person.tsx';
import { RequestsPage } from './Requests.tsx';
import { RolesPage } from './Roles.tsx';
import type { Requests } from './types.ts';
import { live, useParams } from './work.tsx';

export default function App() {
  const t = useT('prm');
  const { p, go } = useParams();
  const manage = useCan('people.manage');
  // One number on the tab; the page itself shows faults.
  const waiting = useWish<Requests>('prm.requests.list', {}, { on: live }).data?.requests.filter((r) => r.state === 'open' && r.mayAnswer).length ?? 0;
  if (p.person) return <PersonView key={p.person} id={p.person} />;
  const tabs = [...(manage ? ['people'] : []), 'access', 'requests', 'roles', 'ownership'];
  const tab = tabs.includes(p.tab ?? '') ? p.tab! : tabs[0]!;
  return (
    <Tabs label={t('tabs.label')} value={tab} onChange={(id) => go({ tab: id })} tabs={tabs.map((id) => ({ id, label: t(`tabs.${id}`), mark: id === 'requests' && waiting > 0 ? <Count value={waiting} label={t('tabs.waiting', { count: waiting })} /> : undefined }))}>
      {tab === 'people' && <PeoplePage />}
      {tab === 'access' && <PersonView />}
      {tab === 'requests' && <RequestsPage />}
      {tab === 'roles' && <RolesPage />}
      {tab === 'ownership' && <OwnershipPage />}
    </Tabs>
  );
}
