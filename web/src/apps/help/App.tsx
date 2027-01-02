import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { useWindow } from '@/sdk';
import { Tabs } from '@/ui';
import { ArticleView } from './Article.tsx';
import { Commands } from './Commands.tsx';
import { Errors } from './Errors.tsx';
import { NewsPage } from './News.tsx';
import { ReportPage } from './Report.tsx';
import { SearchPage } from './Search.tsx';

const tabs = ['search', 'error', 'commands', 'report', 'news'] as const;

export default function App() {
  const t = useT('hlp');
  const { params, setParams } = useWindow();
  const text = (k: string) => (typeof params[k] === 'string' ? (params[k] as string) : '');
  // A message can hold a name or a path. It leaves the address at once, so that it is not stored with the layout.
  const given = text('error');
  const [error, setError] = useState('');
  useEffect(() => {
    if (!given) return;
    setError(given);
    setParams({ error: undefined, tab: 'error' }, { replace: true });
  }, [given, setParams]);
  const tab = given ? 'error' : (tabs.find((x) => x === params.tab) ?? 'search');
  const from = text('from');
  return (
    <div className="h-full min-h-0">
      <Tabs label={t('app.title')} value={tab} onChange={(v) => setParams({ tab: v === 'search' ? undefined : v, article: undefined, at: undefined })} tabs={tabs.map((id) => ({ id, label: t(`tab.${id}`) }))}>
        {tab === 'search' && (text('article') ? <ArticleView key={text('article')} id={text('article')} at={Number(params.at) || 0} /> : <SearchPage from={from} />)}
        {tab === 'error' && <Errors key={error} first={error} from={from} />}
        {tab === 'commands' && <Commands />}
        {tab === 'report' && <ReportPage from={from} code={text('code')} gap={text('gap')} />}
        {tab === 'news' && <NewsPage />}
      </Tabs>
    </div>
  );
}
