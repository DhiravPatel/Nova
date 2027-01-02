import { ArrowLeft, DatabaseBackup, MoreHorizontal } from 'lucide-react';
import { useEffect, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { can, format, useWindow } from '@/sdk';
import { display } from '@/shared/names';
import { TestConnection } from '@/shared/network';
import { Badge, FaultNotice, IconButton, Menu, Notice, Tabs, Time } from '@/ui';
import { Accounts } from './Accounts.tsx';
import { Activities } from './Activity.tsx';
import { Copies } from './Copies.tsx';
import { HealthPage } from './Health.tsx';
import { HomeWay } from './HomeWay.tsx';
import { Queries } from './Queries.tsx';
import { Settings } from './Settings.tsx';
import { Tables } from './Tables.tsx';
import type { Connection, Overview } from './types.ts';
import { kindName, LabelMark, readable, StateMark, useParams } from './work.tsx';

/** One database. Where one is stays visible on every tab: name, label, state. */
export function DatabasePage({ c, o, phone, file, back }: { c: Connection; o: Overview; phone: boolean; file?: ReactNode; back?: () => void }) {
  const t = useT('dbs');
  const { setTitle } = useWindow();
  const { p, set, go } = useParams();
  useEffect(() => setTitle(c.name), [setTitle, c.name]);
  const server = !file;
  const restores = server && c.copied && !c.restored && can('backups.restore');
  const tabs = [
    ...(readable(c.kind) ? ['tables', 'queries'] : []),
    ...(server ? ['health', 'activity'] : []),
    ...(server && can('databases.accounts') ? ['accounts'] : []),
    // Behind another server its own way counts, not one through this one.
    ...(server && !c.tunnel && can('databases.connect') ? ['home'] : []),
    ...(can('databases.write') || (server && can('backups.read')) ? ['copies'] : []),
    ...(server ? ['settings'] : []),
  ];
  const tab = tabs.find((x) => x === p.tab) ?? tabs[0]!;
  const place = file ? { file: p.file } : { db: c.id };
  return (
    <div className="@container flex h-full min-h-0 flex-col">
      <header className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 px-(--pad) pt-2">
        <IconButton icon={ArrowLeft} label={t('home.all')} onClick={back ?? (() => go({}))} />
        <h1 className="min-w-0 truncate text-title font-semibold">{display(c.name)}</h1>
        <LabelMark label={c.label} />
        <StateMark c={c} />
        {c.restored && <Badge tone="info">{t('restore.marked')}</Badge>}
        <span className="text-small text-soft">{kindName(t, c.kind)} {c.version}{c.bytes >= 0 && ` · ${format.bytes(c.bytes)}`}{c.level === 'read' && ` · ${t('level.read')}`}</span>
        {server && (can('databases.connect') || restores) && <span className="ml-auto"><Menu align="end" trigger={<IconButton plain icon={MoreHorizontal} label={t('home.more')} />} items={[...(restores ? [{ label: t('restore.from'), icon: DatabaseBackup, run: () => go({ db: c.id, tab: 'copies' }) }] : []), ...(can('databases.connect') ? [{ label: t('connect.edit'), run: () => go({ connect: true, edit: c.id }) }] : [])]} /></span>}
      </header>
      <div className="flex flex-col gap-2 px-(--pad) py-2 empty:hidden">
        {c.state === 'failing' && c.failure && <div className="flex flex-col items-start gap-2"><FaultNotice fault={c.failure} />{c.via === 'network' && <TestConnection target={c.tunnel?.host ?? c.host} port={c.tunnel?.port ?? c.port} />}</div>}
        {c.stage && <Notice tone="warning" title={t('stage.title', { kind: kindName(t, c.kind), version: c.version })}>{t('stage.body')}</Notice>}
        {!c.stage && c.support === 'ended' && <Notice tone="warning">{t('support.endedBody')}</Notice>}
        {c.restored && <Notice>{t('restore.markedBody')}</Notice>}
        {file}
      </div>
      <div className="min-h-0 flex-1">
        <Tabs label={t('tab.label')} value={tab} onChange={(id) => go({ ...place, tab: id })} tabs={tabs.map((id) => ({ id, label: t(`tab.${id}`) }))}
          extra={c.checkedAt && !phone ? <span className="px-2 text-small text-soft">{t('home.checked')} <Time at={c.checkedAt} /></span> : undefined}>
          {tab === 'tables' ? <Tables c={c} o={o} phone={phone} onPlace={(to, r) => set({ schema: undefined, table: undefined, view: undefined, filters: undefined, sort: undefined, ...to }, r)} />
            : tab === 'queries' ? <Queries c={c} o={o} phone={phone} />
              : tab === 'health' ? <HealthPage c={c} />
                : tab === 'activity' ? <Activities c={c} />
                  : tab === 'accounts' ? <Accounts c={c} o={o} />
                    : tab === 'home' ? <HomeWay c={c} />
                      : tab === 'copies' ? <Copies c={c} server={server} copy={p.copy} />
                        : <Settings c={c} />}
        </Tabs>
      </div>
    </div>
  );
}
