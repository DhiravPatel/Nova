import { useT, type T } from '@/i18n';
import { can, useWindow } from '@/sdk';
import { Notice, Tabs } from '@/ui';
import Blocks from './Blocks.tsx';
import Methods from './Methods.tsx';
import People from './People.tsx';
import Sessions from './Sessions.tsx';

/** Says in words why an account counts as root. */
export function reasons(t: T, list: string[]): string {
  return list.map((r) => {
    const [kind, name] = [r.split(':', 1)[0]!, r.slice(r.indexOf(':') + 1)];
    return kind === 'group' || kind === 'owns' ? t(`full.${kind}`, { name }) : t(t.has(`full.${r}`) ? `full.${r}` : 'full.unknown');
  }).join(', ');
}

export function FullControl({ account, why, children }: { account: string; why: string[]; children?: string }) {
  const t = useT('iam');
  if (!why.length) return null;
  return <Notice tone="warning" title={t('full.title', { account })}>{t('full.why', { reasons: why.length, list: reasons(t, why) })} {children}</Notice>;
}

export default function App() {
  const t = useT('iam');
  const { params, setParams } = useWindow();
  const tabs = ['methods', 'sessions', ...(can('people.manage') ? ['people'] : []), ...(can('access.policy') ? ['blocks'] : [])];
  const tab = tabs.includes(String(params.tab)) ? String(params.tab) : 'methods';
  return (
    <Tabs label={t('tabs.label')} value={tab} onChange={(id) => setParams({ tab: id, open: undefined })} tabs={tabs.map((id) => ({ id, label: t(`tabs.${id}`) }))}>
      {tab === 'methods' && <Methods />}
      {tab === 'sessions' && <Sessions />}
      {tab === 'people' && <People />}
      {tab === 'blocks' && <Blocks />}
    </Tabs>
  );
}
