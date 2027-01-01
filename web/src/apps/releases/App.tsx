import { useEffect } from 'react';
import { useT } from '@/i18n';
import { notify, useWindow } from '@/sdk';
import { Empty, View } from '@/ui';
import { AppPage } from './Application.tsx';
import { BackDialog } from './Back.tsx';
import { ChooseDialog, Home } from './Home.tsx';
import { PreparePage } from './Prepare.tsx';
import { ReleaseDialog } from './Release.tsx';
import { RunPage } from './Run.tsx';
import { leaving, useApps, useMay, useParams } from './work.tsx';

export default function App() {
  const t = useT('dep');
  const { p, go, set } = useParams();
  const may = useMay();
  const state = useApps();
  const apps = state.data;
  const app = apps?.find((a) => a.id === p.app);
  const { setTitle } = useWindow();
  const plain = !p.app && !p.run;
  useEffect(() => { if (plain) setTitle(''); }, [plain, setTitle]);
  const left = !!apps && !app && !!p.app && leaving.has(p.app);
  useEffect(() => {
    if (!left) return;
    leaving.delete(p.app!);
    notify({ tone: 'success', text: t('end.done') });
    go({});
  }, [left, p.app, go, t]);
  const close = () => set({ ask: undefined, from: undefined, anyway: undefined }, { replace: true });
  // A project without an application begins with its first one, others show what is there.
  const fresh = p.project && !p.app && apps && !apps.some((a) => a.project === p.project);
  const page = p.run ? <RunPage key={p.run} id={p.run} apps={apps ?? []} />
    : p.ask === 'prepare' || fresh ? (may.manage ? <PreparePage key={p.project ?? ''} apps={apps ?? []} /> : <Empty title={t('prepare.mayNot')} body={t('prepare.mayNotBody')} />)
      : p.app ? (
        <View state={state} isEmpty={() => !app} empty={{ title: t('app_.gone'), body: t('app_.goneBody'), action: { label: t('home.all'), run: () => go({}) } }}>
          {() => app && <AppPage key={app.id} app={app} />}
        </View>
      ) : <Home state={state} />;
  const asks = p.ask === 'release' || p.ask === 'back';
  return (
    <>
      {page}
      {asks && may.deploy && apps && !app && <ChooseDialog apps={apps} what={p.ask as 'release'} onClose={close} />}
      {p.ask === 'release' && may.deploy && app && <ReleaseDialog app={app} env={p.env} from={p.from} onClose={close} />}
      {p.ask === 'back' && may.deploy && app && <BackDialog app={app} env={p.env} release={p.from} onClose={close} />}
    </>
  );
}
