import { useT } from '@/i18n';
import { can, useWindow, useWish } from '@/sdk';
import { Tabs } from '@/ui';
import { ActivityPage } from './Activity.tsx';
import { CommentsPage } from './Comments.tsx';
import { Guests } from './Guests.tsx';
import { Joined, Shells } from './Shells.tsx';
import type { Project } from './types.ts';

const word = (v: unknown) => (typeof v === 'string' ? v : '');

export default function App() {
  const t = useT('col');
  const { params, setParams } = useWindow();
  const projects = useWish<{ projects: Project[] }>('projects.list', {}, { enabled: can('projects.read'), on: 'project.*', keep: true }).data?.projects ?? [];
  const share = word(params.share);
  const tabs = [
    { id: 'activity', on: can('projects.read') }, { id: 'comments', on: can('collab.comment') }, { id: 'shells', on: true }, { id: 'guests', on: can('collab.guest') },
  ].filter((x) => x.on);
  const tab = tabs.find((x) => x.id === params.tab)?.id ?? tabs[0]!.id;
  const project = word(params.project);
  const choose = (p: string) => setParams({ project: p || undefined, kind: undefined, id: undefined, name: undefined }, { replace: true });
  if (share) return <Joined key={share} id={share} back={() => setParams({ share: undefined, tab: 'shells' })} />;
  return (
    <Tabs label={t('app.title')} value={tab} onChange={(v) => setParams({ tab: v, shell: undefined, invite: undefined })} tabs={tabs.map((x) => ({ id: x.id, label: t(`tab.${x.id}`) }))}>
      {tab === 'activity' ? <ActivityPage projects={projects} project={project} choose={choose} />
        : tab === 'comments' ? <CommentsPage projects={projects} project={project} choose={choose} about={word(params.kind) && word(params.id) ? { kind: word(params.kind), id: word(params.id), name: word(params.name) } : undefined} />
          : tab === 'shells' ? <Shells /> : <Guests projects={projects} project={project} />}
    </Tabs>
  );
}
