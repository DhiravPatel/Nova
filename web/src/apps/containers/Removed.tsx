import { ArrowLeft, RotateCcw } from 'lucide-react';
import { useT } from '@/i18n';
import { useCan, useWindow, useWish } from '@/sdk';
import { Button, Code, IconButton, List, Page, Time, Toolbar, View } from '@/ui';
import type { RemovedOne } from './types.ts';

/** Settings of removed containers stay for 30 days, so that they can be created again. */
export function Removed({ back }: { back: () => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const create = useCan('containers.create');
  const state = useWish<RemovedOne[]>('containers.removed', {}, { on: ['container.*'] });
  return (
    <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('back')} onClick={back} /><h2 className="font-semibold">{t('removed.title')}</h2></Toolbar>}>
      <View state={state} isEmpty={(l) => !l.length} empty={{ title: t('removed.none'), body: t('removed.noneBody') }}>
        {(l) => (
          <div className="p-(--pad)">
            <p className="mb-3 max-w-prose text-soft">{t('removed.body')}</p>
            <List label={t('removed.title')} items={l} itemKey={(r) => r.id} render={(r) => (
              <div className="flex flex-wrap items-center gap-3">
                <div className="min-w-0 flex-1">
                  <p className="font-semibold [overflow-wrap:anywhere]">{r.name}</p>
                  <p className="text-small text-soft"><Code>{r.plan.image}</Code> <Time at={r.at} />, {r.by}</p>
                  {r.kept.length > 0 && <p className="text-small">{t('removed.kept', { names: r.kept.join(', ') })}</p>}
                  {r.removed.length > 0 && <p className="text-small">{t('removed.gone', { names: r.removed.join(', ') })}</p>}
                </div>
                {create && <Button small icon={RotateCcw} aria-label={t('removed.againName', { name: r.name })} onClick={() => setParams({ view: 'create', engine: r.engine, project: r.project, again: r.id })}>{t('removed.again')}</Button>}
              </div>
            )} />
          </div>
        )}
      </View>
    </Page>
  );
}
