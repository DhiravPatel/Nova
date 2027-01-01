import { useT } from '@/i18n';
import { useWindow, useWish } from '@/sdk';
import { Dialog, DialogView, Page, State, Table, Time, View, type Column } from '@/ui';
import { Parts, Result } from './Result.tsx';
import type { Run } from './types.ts';

const tone = { '': 'info', worked: 'success', partly: 'warning', failed: 'danger', interrupted: 'danger', nothing: 'off' } as const;

/** Every change of packages that was made with NOVA. */
export function History() {
  const t = useT('packages');
  const { params, setParams } = useWindow();
  const state = useWish<Run[]>('packages.history', {}, { on: ['update.*', 'package.*', 'job.*'] });
  const columns: Column<Run>[] = [
    { id: 'what', header: t('history.what'), value: (r) => t('history.did', { do: r.do, count: r.parts.length, names: r.parts.slice(0, 3).map((p) => p.name).join(', ') }) },
    { id: 'result', header: t('history.result'), value: (r) => t(`history.end.${r.result || 'going'}`), cell: (r) => <State tone={tone[r.result]}>{t(`history.end.${r.result || 'going'}`)}</State>, width: 190 },
    { id: 'person', header: t('history.person'), value: (r) => r.person, width: 130, hideBelow: 560 },
    { id: 'at', header: t('history.at'), value: (r) => r.at, cell: (r) => <Time at={r.at} />, width: 140, hideBelow: 420 },
  ];
  const open = typeof params.run === 'string' ? params.run : '';
  return (
    <Page>
      <View state={state} isEmpty={(l) => l.length === 0} empty={{ title: t('history.empty'), body: t('history.emptyBody') }}>
        {(l) => <Table label={t('tab.history')} rows={l} rowKey={(r) => r.id} columns={columns} sortedByServer onOpen={(r) => setParams({ run: r.id })} summary={t('history.count', { count: l.length })} />}
      </View>
      {open && <One key={open} id={open} onClose={() => setParams({ run: undefined })} />}
    </Page>
  );
}

function One({ id, onClose }: { id: string; onClose: () => void }) {
  const t = useT('packages');
  const state = useWish<Run>('packages.run', { id });
  return (
    <Dialog open onClose={onClose} size="large" title={t('history.one')}>
      <DialogView state={state} skeleton="text">{(r) => <div className="flex flex-col gap-4">{r.result && <Result run={r} />}<Parts run={r} /></div>}</DialogView>
    </Dialog>
  );
}
