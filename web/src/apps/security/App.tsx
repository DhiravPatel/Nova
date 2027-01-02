import { useT } from '@/i18n';
import { useMe, useWindow, useWish } from '@/sdk';
import { Tabs } from '@/ui';
import { sections } from './sections.ts';
import type { Changes } from './types.ts';
import { ChangeStrip } from './Waiting.tsx';

export default function App() {
  const t = useT('sec');
  const { params, setParams } = useWindow();
  const { permissions } = useMe();
  const mine = sections.filter((s) => !s.permission || permissions.includes(s.permission));
  const section = mine.find((s) => s.id === (params.section ?? (params.port ? 'firewall' : ''))) ?? mine[0]!;
  const changes = useWish<Changes>('security.changes', {}, { on: ['firewall.changed', 'ssh.settings-changed', 'protection.reverted'], keep: true, everyMs: 15_000 });
  const View = section.view;
  return (
    <div className="flex h-full min-h-0 flex-col">
      {changes.data && <ChangeStrip changes={changes.data.changes} retry={changes.retry} />}
      <div className="min-h-0 flex-1">
        <Tabs label={t('app.title')} tabs={mine.map((s) => ({ id: s.id, icon: s.icon, label: t(`section.${s.id}`) }))} value={section.id} onChange={(id) => setParams({ section: id, port: undefined, proto: undefined, find: undefined, account: undefined, show: undefined, person: undefined })}>
          <View />
        </Tabs>
      </div>
    </div>
  );
}
