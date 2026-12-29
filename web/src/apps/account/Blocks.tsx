import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Page, Table, Time, Toolbar, View, type Column } from '@/ui';
import type { Block } from './types.ts';

export default function Blocks() {
  const t = useT('iam');
  const list = useWish<Block[]>('iam.blocks.list', {}, { on: 'signin.*' });
  const remove = useAction<{ network: string }>('iam.blocks.remove', {
    invalidate: 'iam.blocks.list', done: (_, i) => t('blocks.done', { network: i.network }),
    ask: (i) => ({ title: t('blocks.ask', { network: i.network }), body: t('blocks.askBody'), verb: t('blocks.remove'), keep: t('blocks.keep') }),
  });
  const columns: Column<Block>[] = [
    { id: 'network', header: t('blocks.network'), value: (b) => b.network, mono: true },
    { id: 'until', header: t('blocks.until'), value: (b) => b.until, cell: (b) => <Time at={b.until} />, width: 150 },
    { id: 'failures', header: t('blocks.failures'), value: (b) => b.failures, align: 'end', width: 130, hideBelow: 420 },
    { id: 'accounts', header: t('blocks.accounts'), value: (b) => b.accounts, align: 'end', width: 130, hideBelow: 560 },
  ];
  return (
    <Page toolbar={<Toolbar label={t('tabs.blocks')}><p className="text-small text-soft">{t('blocks.about')}</p></Toolbar>}>
      <View state={list} isEmpty={(l) => l.length === 0} empty={{ title: t('blocks.emptyTitle'), body: t('blocks.emptyBody') }}>
        {(rows) => <Table label={t('tabs.blocks')} rows={rows} rowKey={(b) => b.network} columns={columns} summary={t('blocks.count', { count: rows.length })} menu={([b]) => (b ? [{ label: t('blocks.remove'), run: () => remove.run({ network: b.network }) }] : [])} />}
      </View>
    </Page>
  );
}
