import { ArrowLeft, Download, FileUp, RefreshCw, Scale } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Card, Checkbox, Code, CodeBlock, Disclosure, FaultNotice, FileButton, KeyValue, Notice, Page, PlainTable, SearchInput, Section, Switch, Toolbar, View } from '@/ui';
import { Install } from './Install.tsx';
import type { Entry, EntryDetail, ListHead, StoreList } from './types.ts';
import { changes, iconOf, MB, size, why, type T } from './work.tsx';

const most = 3;

/** What can be installed, found by what it is for (APP-01). */
export function StorePage() {
  const t = useT('app');
  const { params, setParams } = useWindow();
  const text = String(params.text ?? '');
  const all = params.all === true;
  const chosen = (Array.isArray(params.compare) ? params.compare : []).map(String).slice(0, most);
  const list = useWish<StoreList>('store.list', { ...(text && { text }), ...(all && { all }) }, { on: changes, keep: true });
  // What is compared may be hidden by the search meanwhile.
  const whole = useWish<StoreList>('store.list', { all: true }, { enabled: chosen.length > 0, keep: true });
  const [comparing, setComparing] = useState(false);
  if (params.entry) return <Detail id={String(params.entry)} />;
  const pick = (id: string, on: boolean) => setParams({ compare: on ? [...chosen, id] : chosen.length > 1 ? chosen.filter((x) => x !== id) : undefined }, { replace: true });
  const both = chosen.map((id) => whole.data?.cards.find((c) => c.id === id)).filter((c): c is Entry => !!c);
  if (comparing && both.length > 1) return <Compare cards={both} onClose={() => setComparing(false)} />;
  return (
    <Page padded toolbar={(
      <Toolbar label={t('tab.store')}>
        <SearchInput label={t('search')} value={text} onChange={(v) => setParams({ text: v || undefined }, { replace: true })} />
        <Switch label={t('fits')} checked={!all} onChange={(on) => setParams({ all: on ? undefined : true }, { replace: true })} />
        <Toolbar.Space />
        {chosen.length > 0 && <Button icon={Scale} disabledReason={both.length < 2 ? t('compare.more') : undefined} onClick={() => setComparing(true)}>{t('compare.do', { count: chosen.length })}</Button>}
      </Toolbar>
    )}>
      <View
        state={list} skeleton="cards" isEmpty={(d) => !d.cards.length && !d.hidden} empty={{ title: t('store.empty'), body: t('store.emptyBody') }}
        search={text ? { text, clear: () => setParams({ text: undefined }) } : undefined}
      >
        {(d) => (
          <div className="flex flex-col gap-4">
            {d.warning && <Notice tone="warning" title={d.warning.message}>{d.warning.next}</Notice>}
            {!text && <p className="text-soft">{t('store.first')}</p>}
            {d.cards.length > 0 && (
              <ul aria-label={t('tab.store')} className="grid grid-cols-1 gap-4 @2xl:grid-cols-2 @5xl:grid-cols-3">
                {d.cards.map((c) => <li key={c.id}><One c={c} chosen={chosen.includes(c.id)} full={chosen.length >= most} onPick={(on) => pick(c.id, on)} /></li>)}
              </ul>
            )}
            {!d.cards.length && <p>{t('store.noneFits')}</p>}
            {d.hidden > 0 && <p className="text-soft">{t('store.hidden', { count: d.hidden })} <Button small variant="quiet" onClick={() => setParams({ all: true }, { replace: true })}>{t('store.show')}</Button></p>}
            <p className="text-soft">{t('store.other')} {can('containers.read') && <Button small variant="quiet" onClick={() => openApp('containers', { section: 'stacks' })}>{t('store.compose')}</Button>}</p>
            <About head={d} again={list.retry} />
          </div>
        )}
      </View>
    </Page>
  );
}

function Marks({ c, t }: { c: Entry; t: T }) {
  return (
    <>
      {c.ended && <Badge tone="warning">{t('mark.ended')}</Badge>}
      {c.here.length > 0 && <Badge tone="success">{t('mark.here')}</Badge>}
      {!c.fits && <Badge tone="warning">{t('mark.unfit')}</Badge>}
    </>
  );
}

function One({ c, chosen, full, onPick }: { c: Entry; chosen: boolean; full: boolean; onPick: (on: boolean) => void }) {
  const t = useT('app');
  const { setParams } = useWindow();
  return (
    <Card title={c.name} icon={iconOf(c.icon)} onOpen={() => setParams({ entry: c.id })}>
      <p>{c.purpose[0]!.toUpperCase() + c.purpose.slice(1)}.</p>
      <p className="text-small text-soft">{[t('card.version', { version: c.version, date: format.date(c.date) }), c.checked ? t('card.memory', { size: size(c.checked.most * MB) }) : t('card.limit', { size: size(c.limit) })].join(' · ')}</p>
      <div className="flex flex-wrap gap-2"><Marks c={c} t={t} /></div>
      {!c.fits && <ul className="text-small text-soft">{c.why.map((w) => <li key={w.what}>{why(t, w)}</li>)}</ul>}
      {(chosen || !full) && <Checkbox label={t('compare.pick')} checked={chosen} onChange={onPick} />}
    </Card>
  );
}

const licence = (t: T, c: Entry): string => `${c.licence}. ${c.commercial ?? t('licence.free')}`;
const maintained = (t: T, c: Entry): string => (c.ended ? t('kept.ended') : t('kept.people', { date: format.date(c.date), count: c.people }));
const memory = (t: T, c: Entry): string => (c.checked ? t('memory.tried', { rest: size(c.checked.rest * MB), most: size(c.checked.most * MB) }) : t('memory.limit', { size: size(c.limit) }));

/** Two or three beside each other. */
function Compare({ cards, onClose }: { cards: Entry[]; onClose: () => void }) {
  const t = useT('app');
  const { setParams } = useWindow();
  const row = (key: string, of: (c: Entry) => React.ReactNode) => ({ key, cells: [<strong key="h">{t(`col.${key}`)}</strong>, ...cards.map((c) => <span key={c.id}>{of(c)}</span>)] });
  return (
    <Page padded toolbar={<Toolbar label={t('compare.title')}><Button variant="quiet" icon={ArrowLeft} onClick={onClose}>{t('back')}</Button></Toolbar>}>
      <div className="overflow-x-auto">
        <PlainTable label={t('compare.title')} head={[t('compare.what'), ...cards.map((c) => c.name)]} rows={[
          row('purpose', (c) => c.purpose), row('memory', (c) => memory(t, c)), row('space', (c) => (c.checked ? size(c.checked.space * MB) : t('unknown'))), row('parts', (c) => format.list(c.parts.map(display))), row('account', (c) => t(`account.${c.account.kind}`)),
          row('upkeep', (c) => maintained(t, c)), row('licence', (c) => licence(t, c)), row('fits', (c) => (c.fits ? t('yes') : c.why.map((w) => why(t, w)).join(' '))),
          row('look', (c) => <Button small onClick={() => setParams({ entry: c.id })}>{t('look', { name: c.name })}</Button>),
        ]} />
      </div>
    </Page>
  );
}

/** Where the list comes from, and how it is brought up to date. */
function About({ head, again }: { head: ListHead; again: () => void }) {
  const t = useT('app');
  const done = (h: ListHead) => t('list.done', { date: format.date(h.day), count: h.count });
  const load = useAction<Record<string, never>, ListHead>('store.list.update', { faults: 'inline', done, onDone: again });
  const bring = useAction<{ text: string }, ListHead>('store.list.import', { faults: 'inline', done, onDone: again });
  const may = can('server.settings');
  const fault = load.fault ?? bring.fault;
  return (
    <Section title={t('list.title')} description={`${t('list.about', { date: format.date(head.day), count: head.count })} ${t(`list.${head.origin}`)}`}>
      {fault && <div className="mb-3"><FaultNotice fault={fault} /></div>}
      {may && (
        <div className="flex flex-wrap gap-2">
          <Button icon={RefreshCw} busy={load.busy} onClick={() => { bring.clear(); void load.run({}); }}>{t('list.update')}</Button>
          <FileButton accept=".json,application/json" onFiles={async ([f]) => { load.clear(); if (f) await bring.run({ text: await f.text() }); }}><FileUp size={16} aria-hidden /> {t('list.import')}</FileButton>
        </div>
      )}
      <p className="mt-2 text-small text-soft">{t('list.signed')}</p>
    </Section>
  );
}

/** Everything about one application, before it is installed. */
function Detail({ id }: { id: string }) {
  const t = useT('app');
  const { params, setParams } = useWindow();
  const state = useWish<EntryDetail>('store.entry', { entry: id }, { on: changes, keep: true });
  const back = () => setParams({ entry: undefined, install: undefined });
  const d = state.data;
  const rights = !!d?.wants?.length;
  const strange = d?.why.find((w) => w.what === 'processor');
  return (
    <Page padded toolbar={(
      <Toolbar label={d?.name ?? t('app.title')}>
        <Button variant="quiet" icon={ArrowLeft} onClick={back}>{t('back')}</Button>
        <Toolbar.Space />
        {d && can('store.install') && <Button variant="primary" icon={Download} disabledReason={rights ? t('wants.no') : strange ? why(t, strange) : undefined} onClick={() => setParams({ install: true })}>{t('install.do', { name: d.name })}</Button>}
      </Toolbar>
    )}>
      <View state={state} skeleton="text">
        {(e) => (
          <div className="mx-auto flex max-w-3xl flex-col gap-2">
            <h2 className="flex flex-wrap items-center gap-2 text-large font-semibold">{e.name} <Marks c={e} t={t} /></h2>
            <p>{e.purpose[0]!.toUpperCase() + e.purpose.slice(1)}.</p>
            {rights && <Notice tone="warning" title={t('wants.title', { list: format.list(e.wants!.map((w) => t(`wants.${w}`))) })}>{t('wants.body')}</Notice>}
            {e.ended && <Notice tone="warning" title={t('kept.ended')}>{t('kept.endedBody')}</Notice>}
            {!rights && !e.fits && <Notice tone="warning" title={t('mark.unfit')}>{e.why.map((w) => why(t, w)).join(' ')}</Notice>}
            {e.here.length > 0 && <p>{t('here')} {e.here.map((h) => <Button key={h.id} small variant="quiet" onClick={() => setParams({ tab: 'installed', app: h.id, entry: undefined })}>{display(h.name)}</Button>)}</p>}
            <Section title={t('needs')}>
              <KeyValue items={[
                { label: t('col.memory'), value: memory(t, e) },
                { label: t('col.space'), value: e.checked ? t('space.images', { size: size(e.checked.space * MB) }) : t('unknown') },
                { label: t('col.parts'), value: format.list(e.parts.map(display)) },
                { label: t('col.data'), value: e.volumes.length ? t('data.volumes', { list: format.list(e.volumes.map(display)) }) : t('data.none') },
                { label: t('col.account'), value: `${t(`account.${e.account.kind}`)} ${e.account.text}` },
                ...(e.https ? [{ label: t('col.https'), value: t('https') }] : []),
                { label: t('col.arch'), value: format.list(e.arch) },
              ]} />
            </Section>
            <Section title={t('who')}>
              <KeyValue items={[
                { label: t('col.version'), value: `${e.version}, ${format.date(e.date)}` },
                { label: t('col.upkeep'), value: maintained(t, e) },
                { label: t('col.licence'), value: licence(t, e) },
                { label: t('col.checked'), value: e.checked ? t('checked', { date: format.date(e.checked.at), version: e.checked.version, arch: e.checked.arch, count: e.checked.seconds }) : t('unchecked') },
                { label: t('col.pages'), value: <span className="flex flex-wrap gap-3"><Link to={e.home}>{t('home')}</Link><Link to={e.source}>{t('source')}</Link></span> },
              ]} />
              <p className="mt-2 text-small text-soft">{t('foreign')}</p>
            </Section>
            {e.history.some((h) => h.changes.length > 0) && <Section title={t('history')}><Changes list={e.history} /></Section>}
            <Disclosure title={t('file.title')}>
              <p className="mb-2 text-soft">{t('file.images')}</p>
              <ul className="mb-3">{e.images.map((i) => <li key={i}><Code>{i}</Code></li>)}</ul>
              <CodeBlock label={t('file.title')} text={e.file} />
            </Disclosure>
            {params.install === true && can('store.install') && !rights && !strange && <Install e={e} onClose={() => setParams({ install: undefined })} />}
          </div>
        )}
      </View>
    </Page>
  );
}

const Link = ({ to, children }: { to: string; children: React.ReactNode }) => <a className="text-accent underline" href={to} target="_blank" rel="noreferrer">{children}</a>;

export function Changes({ list }: { list: { version: string; date: string; changes: { text: string; attention?: boolean }[] }[] }) {
  const t = useT('app');
  return (
    <div className="flex flex-col gap-3">
      {list.filter((v) => v.changes.length > 0).map((v) => (
        <div key={v.version}>
          <p className="font-semibold">{v.version} <span className="font-normal text-soft">{format.date(v.date)}</span></p>
          <ul className="ms-5 list-disc">{v.changes.map((c) => <li key={c.text}>{c.attention && <><Badge tone="warning">{t('attention')}</Badge> </>}{c.text}</li>)}</ul>
        </div>
      ))}
    </div>
  );
}
