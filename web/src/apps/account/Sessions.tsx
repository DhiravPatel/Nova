import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Badge, Button, Page, State, Table, Time, Toolbar, View, type Column } from '@/ui';
import type { SessionRow } from './types.ts';

interface End { what: 'one' | 'others' | 'all'; id?: string; name?: string }

export default function Sessions() {
  const t = useT('iam');
  const list = useWish<SessionRow[]>('iam.sessions.list', {}, { on: 'session.*' });
  const end = useAction<End, { ended: number }>('iam.sessions.end', {
    invalidate: 'iam.sessions.list',
    done: (o) => t('sessions.ended', { ended: o.ended }),
    ask: (i) => ({
      title: i.what === 'one' ? t('sessions.askOne', { device: i.name ?? '' }) : t(i.what === 'others' ? 'sessions.askOthers' : 'sessions.askAll'),
      body: t(i.what === 'all' ? 'sessions.bodyAll' : 'sessions.body'),
      verb: t({ one: 'sessions.verbOne', others: 'sessions.verbOthers', all: 'sessions.verbAll' }[i.what]),
      keep: t('sessions.keep'),
    }),
  });
  const columns: Column<SessionRow>[] = [
    { id: 'device', header: t('sessions.device'), value: (s) => s.device, cell: (s) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{s.device}</span>{s.current && <Badge tone="info">{t('sessions.current')}</Badge>}{s.display && <Badge>{t('sessions.display')}</Badge>}</span> },
    { id: 'state', header: t('sessions.state'), value: (s) => s.seenAt, width: 170, cell: (s) => (s.locked ? <State tone="blocked">{t('sessions.locked')}</State> : <span className="flex items-center gap-2"><State tone="success">{t('sessions.active')}</State><Time at={s.seenAt} /></span>) },
    { id: 'method', header: t('sessions.method'), value: (s) => (t.has(`sessions.methods.${s.method}`) ? t(`sessions.methods.${s.method}`) : s.method), width: 150, hideBelow: 700 },
    { id: 'ip', header: t('sessions.ip'), value: (s) => (s.mode === 'tunnel' ? t('sessions.tunnel') : s.ip), width: 130 },
    { id: 'started', header: t('sessions.started'), value: (s) => s.startedAt, cell: (s) => <Time at={s.startedAt} />, width: 120, hideBelow: 560 },
  ];
  return (
    <Page toolbar={
      <Toolbar label={t('tabs.sessions')}>
        <p className="min-w-0 flex-1 basis-64 text-small text-soft">{t('sessions.about')}</p>
        <Button busy={end.busy} onClick={() => end.run({ what: 'others' })}>{t('sessions.others')}</Button>
        <Button variant="quiet" onClick={() => end.run({ what: 'all' })}>{t('sessions.all')}</Button>
      </Toolbar>}>
      <View state={list}>
        {(rows) => (
          <Table label={t('tabs.sessions')} rows={rows} rowKey={(s) => s.id} columns={columns} summary={t('sessions.count', { count: rows.length })}
            menu={([s]) => (s ? [{ label: t('sessions.end'), danger: true, run: () => end.run({ what: 'one', id: s.id, name: s.device }) }] : [])} />
        )}
      </View>
    </Page>
  );
}
