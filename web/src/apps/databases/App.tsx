import { ArrowLeft } from 'lucide-react';
import { useMemo } from 'react';
import { useT } from '@/i18n';
import { useWindow } from '@/sdk';
import { Backups } from './Backups.tsx';
import { ConnectPage } from './Connect.tsx';
import { DatabasePage } from './Database.tsx';
import { FilePage } from './File.tsx';
import { InstallPage } from './Install.tsx';
import { OpenBars } from './OpenBar.tsx';
import { Home } from './Overview.tsx';
import { SavedPage } from './Saved.tsx';
import { display } from '@/shared/names';
import { useOverview, useParams } from './work.tsx';
import { Button, Empty, Notice, Page, Toolbar, View } from '@/ui';

export default function App() {
  const t = useT('dbs');
  const { phone } = useWindow();
  const { p, go, set } = useParams();
  const state = useOverview();
  const connections = useMemo(() => state.data?.connections ?? [], [state.data]);
  const page = () => {
    if (p.file) return <FilePage key={p.file} path={p.file} />;
    if (p.query) return <SavedPage id={p.query} overview={state} />;
    return (
      <View state={state} skeleton={p.db ? 'rows' : 'cards'}>
        {(o) => {
          if (p.connect) return <ConnectPage key={p.edit ?? p.from ?? ''} o={o} />;
          if (p.restore) {
            return (
              <Page padded toolbar={<Toolbar label={t('restore.title')}><Button icon={ArrowLeft} onClick={() => go({})}>{t('home.all')}</Button></Toolbar>}>
                <div className="max-w-4xl"><Backups key={`${p.restore} ${p.copy ?? ''}`} id={p.restore} copy={p.copy} c={o.connections.find((x) => x.place === p.restore && !x.restored)} /></div>
              </Page>
            );
          }
          if (p.install) return <InstallPage o={o} />;
          const c = p.db ? o.connections.find((x) => x.id === p.db) : undefined;
          if (c) return <DatabasePage key={c.id} c={c} o={o} phone={phone} />;
          if (p.db) return <Empty title={t('gone.title')} body={t('gone.body')} action={{ label: t('gone.back'), run: () => go({}) }} />;
          return <Home o={o} />;
        }}
      </View>
    );
  };
  return (
    <div className="@container flex h-full min-h-0 flex-col">
      <OpenBars connections={connections} />
      {p.bring && !p.db && <div className="px-(--pad) pt-2"><Notice title={t('import.waits', { file: display(p.bring.split('/').at(-1) ?? '') })} onClose={() => set({ bring: undefined }, { replace: true })}>{t('import.waitsBody')}</Notice></div>}
      <div className="min-h-0 flex-1">{page()}</div>
    </div>
  );
}
