import { ArrowLeft, RefreshCw } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useRun, useWish } from '@/sdk';
import { Badge, Button, IconButton, JobProgress, Notice, Page, Section, Table, Time, Toolbar, View } from '@/ui';
import { SupportSection } from './Support.tsx';
import type { Installed, Offer, Runtimes } from './types.ts';
import { Unused } from './Unused.tsx';

/** The languages in the person's own folder, side by side. */
export function RuntimesPage({ back }: { back: () => void }) {
  const t = useT('prj');
  const list = useWish<Runtimes>('runtimes.list', {}, { on: 'project.*', keep: true });
  const install = useRun<{ lang: string; version: string }>('runtimes.install', list.retry);
  const refresh = useAction('runtimes.refresh', { done: () => t('runtimes.fresh'), onDone: list.retry });
  const remove = useAction<{ lang: string; version: string }, { freed: number }>('runtimes.remove', {
    invalidate: ['runtimes.list', 'runtimes.unused'], done: (o, i) => t('runtimes.removed', { version: i.version, size: format.bytes(o.freed) }),
    ask: (i) => ({ title: t('runtimes.ask', { version: i.version }), body: t('runtimes.askBody'), verb: t('runtimes.remove'), keep: t('runtimes.keep') }),
  });
  const clear = useAction<Record<string, never>, { freed: number }>('runtimes.store.clear', { invalidate: 'runtimes.list', done: (o) => t('runtimes.cleared', { size: format.bytes(o.freed) }) });
  const may = can('runtimes.install');
  return (
    <Page padded toolbar={
      <Toolbar label={t('runtimes.title')}>
        <IconButton icon={ArrowLeft} label={t('home.all')} onClick={back} /><strong>{t('runtimes.title')}</strong><Toolbar.Space />
        {may && <Button icon={RefreshCw} busy={refresh.busy} onClick={() => refresh.run({})}>{t('runtimes.refresh')}</Button>}
      </Toolbar>}>
      {install.job && <div className="mb-4"><JobProgress job={install.job} /></div>}
      {install.fault && <div className="mb-4"><Notice tone="danger" title={install.fault.message} onClose={install.clear}>{install.fault.next}</Notice></div>}
      <View state={list}>
        {(l) => (
          <>
            <Section title={t('runtimes.here')} description={t('runtimes.hereBody')}>
              {l.installed.length === 0 ? <p className="text-soft">{t('runtimes.none')}</p> : (
                <Table<Installed> label={t('runtimes.here')} rows={l.installed} rowKey={(v) => `${v.lang} ${v.version} ${v.path}`} fileName={false}
                  menu={([v]) => (v && !v.system && may ? [{ label: t('runtimes.remove'), danger: true, run: () => remove.run({ lang: v.lang, version: v.version }) }] : [])}
                  columns={[
                    { id: 'name', header: t('runtimes.version'), value: (v) => `${l.languages.find((x) => x.id === v.lang)?.name ?? v.lang} ${v.version}` },
                    { id: 'state', header: t('list.state'), value: (v) => (v.supported ? 1 : 0), cell: (v) => (v.system ? <Badge>{t('runtimes.system')}</Badge> : !v.supported ? <Badge tone="danger">{t('runtimes.over')}</Badge> : v.endsSoon ? <Badge tone="warning">{t('runtimes.soon')}</Badge> : <Badge tone="success">{t('runtimes.supported')}</Badge>), width: 140 },
                    { id: 'users', header: t('runtimes.users'), value: (v) => v.users.map((u) => u.name).join(', '), hideBelow: 560 },
                    { id: 'size', header: t('runtimes.size'), value: (v) => v.size, cell: (v) => (v.size ? format.bytes(v.size) : ''), align: 'end', width: 100, hideBelow: 640 },
                  ]} />
              )}
            </Section>
            <SupportSection />
            <Unused />
            {may && l.languages.map((x) => (
              <Section key={x.id} title={x.name} description={t('runtimes.from', { source: x.source })}>
                <Offers offers={x.offers} busy={install.busy} onInstall={(o) => install.go({ lang: o.lang, version: o.version })} />
              </Section>
            ))}
            <Section title={t('runtimes.space')}>
              <div className="flex flex-wrap items-center gap-3"><span>{t('runtimes.store', { size: format.bytes(l.storeSize), free: format.bytes(l.free) })}</span>{may && l.storeSize > 0 && <Button small busy={clear.busy} onClick={() => clear.run({})}>{t('runtimes.clear')}</Button>}</div>
              {l.checked && <p className="mt-2 text-small text-soft">{t('runtimes.checked')} <Time at={l.checked} /></p>}
            </Section>
          </>
        )}
      </View>
    </Page>
  );
}

function Offers({ offers, busy, onInstall }: { offers: Offer[]; busy: boolean; onInstall: (o: Offer) => void }) {
  const t = useT('prj');
  const [all, setAll] = useState(false);
  const good = offers.filter((o) => o.supported);
  const seen = all ? offers : good.slice(0, 4);
  return (
    <>
      <ul className="flex flex-col divide-y divide-line">
        {seen.map((o) => (
          <li key={o.version} className="flex flex-wrap items-center gap-3 py-1.5">
            <span className="font-mono">{o.version}</span>
            {o.recommended && <Badge tone="success">{t('runtimes.recommended')}</Badge>}{o.lts && <Badge>{t('runtimes.long')}</Badge>}{!o.supported && <Badge tone="danger">{t('runtimes.over')}</Badge>}
            <span className="min-w-0 flex-1 text-small text-soft">{o.end && <>{t('runtimes.end')} <Time at={o.end} as="date" /></>}</span>
            {o.installed ? <span className="text-small text-soft">{t('runtimes.installed')}</span>
              : <Button small busy={busy} disabledReason={o.noBuild ? t('runtimes.noBuild') : o.missing ? t('runtimes.lacks', { name: o.missing }) : undefined} onClick={() => onInstall(o)}>{t('runtimes.install', { version: o.version })}</Button>}
          </li>
        ))}
      </ul>
      {offers.length > seen.length && <Button small variant="quiet" onClick={() => setAll(true)}>{t('runtimes.all', { count: offers.length })}</Button>}
    </>
  );
}
