import { BellPlus, Bookmark, Columns3, FileText, ListFilter, Radio, Search, Settings2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useCan, useWindow, useWish, type Params } from '@/sdk';
import { Button, Checkbox, Combobox, Empty, Field, IconButton, LineButton, LogView, Notice, Page, Popover, SearchInput, Segmented, Select, Split, TextInput, Toolbar, View, type LogMessage } from '@/ui';
import { levelsOf, nameOf, periods, read } from './choose.ts';
import { Entry } from './Entry.tsx';
import { FormatDialog } from './Format.tsx';
import { Results } from './Results.tsx';
import type { All, Chosen, FormatTrial, LevelChoice, Listed, Unread } from './types.ts';
import { SaveView } from './Views.tsx';

const levels: LevelChoice[] = ['all', 'info', 'warnings', 'errors'];

/** All logs on one time line: live, or as a search over any period (LOG-01, LOG-03, LOG-04). */
export function AllLogs() {
  const t = useT('log');
  const { params, setParams } = useWindow();
  const now = read(params);
  const list = useWish<All>('logs.list', {}, { keep: true, on: 'log.*' });
  const [size, setSize] = useState(240);
  const [wide, setWide] = useState(420);
  const [choosing, setChoosing] = useState(false);
  const [dialog, setDialog] = useState<'save' | 'format' | null>(null);
  const put = (c: Partial<Chosen> & Params, replace = false) => setParams({ source: undefined, project: undefined, sources: now.sources, entry: undefined, ...c }, { replace });
  const entry = params.entry as { source: string; pos: string } | undefined;
  const open = (source: string | undefined, pos: string | undefined) => source && pos && setParams({ entry: { source, pos } });
  const label = (key: string) => {
    const s = list.data?.sources.find((x) => x.key === key);
    const p = list.data?.projects.find((x) => `project:${x.id}` === key);
    return p ? p.name : s ? nameOf(s, t) : key.slice(key.indexOf(':') + 1) || t(key);
  };
  const logs = (
    <Page toolbar={<Bar now={now} put={put} choose={() => setChoosing(true)} save={() => setDialog('save')} format={() => setDialog('format')} />}>
      {now.find ? <Results now={now} put={put} open={open} /> : <Live key={now.sources.join()} now={now} title={now.sources.map(label).join(', ')} label={label} open={open} format={() => setDialog('format')} />}
    </Page>
  );
  return (
    <>
      <Split label={t('width')} size={size} onSize={setSize} min={180} detail={now.sources.length > 0 && !choosing}
        start={<Sources list={list} now={now} put={put} done={choosing ? () => setChoosing(false) : undefined} />}
        end={!now.sources.length
          ? <Empty icon={FileText} title={t('pick')} body={t('pickBody')} action={{ label: t('errorsHour'), run: () => setParams({ view: 'errors', hours: 1 }) }} />
          : entry ? <Split label={t('entry.width')} size={wide} onSize={setWide} min={260} detail start={logs} end={<Entry key={`${entry.source} ${entry.pos}`} at={entry} name={label(entry.source)} now={now} put={put} close={() => setParams({ entry: undefined })} />} /> : logs} />
      {dialog === 'save' && <SaveView now={now} projects={list.data?.projects ?? []} onClose={() => setDialog(null)} />}
      {dialog === 'format' && <FormatDialog sources={(list.data?.sources ?? []).filter((s) => now.sources.includes(s.key) || now.sources.includes(`project:${s.project}`))} formats={list.data?.formats ?? []} onClose={() => setDialog(null)} />}
    </>
  );
}

type Put = (c: Partial<Chosen> & Params, replace?: boolean) => void;

function Sources({ list, now, put, done }: { list: ReturnType<typeof useWish<All>>; now: Chosen; put: Put; done?: () => void }) {
  const t = useT('log');
  const [search, setSearch] = useState('');
  const has = (s: Listed) => `${nameOf(s, t)} ${s.path ?? ''}`.toLowerCase().includes(search.toLowerCase());
  const toggle = (key: string, on: boolean) => put({ sources: on ? [...now.sources, key] : now.sources.filter((k) => k !== key) });
  const row = (key: string, name: string, title: string) => (
    <li key={key} className="flex min-h-(--row) items-center gap-2 px-(--pad) hover:bg-hover">
      <Checkbox bare checked={now.sources.includes(key)} onChange={(v) => toggle(key, v)} label={t('with', { name })} />
      <LineButton title={title} current={now.sources.includes(key)} onClick={() => { put({ sources: [key] }); done?.(); }}><span className={`min-w-0 flex-1 truncate ${now.sources.includes(key) ? 'font-semibold' : ''}`}>{name}</span></LineButton>
    </li>
  );
  return (
    <Page toolbar={<Toolbar label={t('choose')}><div className="min-w-0 flex-1"><SearchInput value={search} onChange={setSearch} label={t('search')} /></div>{done && <Button small onClick={done}>{t('show')}</Button>}</Toolbar>}>
      <View state={list} isEmpty={(d) => !d.sources.some(has)} search={{ text: search, clear: () => setSearch('') }} empty={{ title: list.data?.missing?.message ?? t('none'), body: list.data?.missing?.next }}>
        {(d) => {
          const groups = [
            ...d.projects.map((p) => ({ id: p.id, name: p.name, whole: `project:${p.id}`, l: d.sources.filter((s) => s.project === p.id && has(s)) })),
            ...['system', 'service', 'container', 'file'].map((k) => ({ id: k, name: t(`group.${k}`), whole: '', l: d.sources.filter((s) => !s.project && has(s) && k === (s.kind === 'kernel' || s.kind === 'journal' ? 'system' : ['service', 'container'].includes(s.kind) ? s.kind : 'file')) })),
          ].filter((g) => g.l.length);
          return (
            <>
              {d.missing && <div className="p-2"><Notice tone="warning" title={d.missing.message}>{d.missing.next}</Notice></div>}
              {groups.map((g) => (
                <section key={g.id} aria-label={g.name}>
                  <h2 className="px-(--pad) pt-3 pb-1 text-small font-semibold text-soft">{g.name}</h2>
                  <ul>
                    {g.whole && !search && row(g.whole, t('whole', { name: g.name }), g.name)}
                    {g.l.map((s) => row(s.key, nameOf(s, t), s.path ?? s.name))}
                  </ul>
                </section>
              ))}
            </>
          );
        }}
      </View>
    </Page>
  );
}

function Bar({ now, put, choose, save, format }: { now: Chosen; put: Put; choose: () => void; save: () => void; format: () => void }) {
  const t = useT('log');
  const [text, setText] = useState(now.text);
  const [was, setWas] = useState(now.text);
  if (was !== now.text) { setWas(now.text); setText(now.text); }
  const one = now.sources.find((k) => !k.startsWith('project:'));
  const sample = useWish<FormatTrial>('logs.format', { source: one }, { enabled: !!one, keep: true });
  const names = [...new Set([...(sample.data?.example?.fields ?? []).map((f) => f.name), ...now.columns])];
  const go = () => put({ text: text.trim(), find: true });
  const alerts = useCan('alerts.manage');
  const strict = now.level === 'info' ? [] : levelsOf(now.level);
  const own = !!(now.from || now.to);
  const period = own ? 'own' : String(now.last);
  const day = (s?: string) => (s ? new Date(s).toLocaleDateString('sv') : '');
  // A day begins and ends by the clock of the person.
  const moment = (d: string, end: boolean) => (d ? new Date(`${d}T${end ? '23:59:59' : '00:00:00'}`).toISOString() : undefined);
  return (
    <Toolbar label={t('bar')}>
      <IconButton icon={ListFilter} label={t('choose')} onClick={choose} />
      <Segmented label={t('way')} value={now.find ? 'find' : 'live'} onChange={(v) => put({ find: v === 'find', ...(v === 'live' && { from: undefined, to: undefined }) })} options={[{ value: 'live', label: t('live'), icon: Radio }, { value: 'find', label: t('find'), icon: Search }]} />
      <Select small label={t('period')} value={period} onChange={(v) => put(v === 'own' ? { find: true, from: moment(day(new Date().toISOString()), false) } : { last: Number(v), from: undefined, to: undefined })}
        options={[...periods.map((p) => ({ value: String(p), label: t(p ? `last.${p}` : now.find ? 'last.all' : 'last.lines') })), { value: 'own', label: t('last.own') }]} />
      <Select small label={t('level')} value={now.level} onChange={(v) => put({ level: v })} options={levels.map((v) => ({ value: v, label: t(`levels.${v}`) }))} />
      {now.find && (
        <form role="search" aria-label={t('find')} className="flex min-w-48 flex-1 items-center gap-1" onSubmit={(e) => { e.preventDefault(); go(); }}>
          <div className="min-w-0 flex-1"><Combobox label={t('query')} value={text} onChange={setText} options={names.map((n) => ({ value: `${n}:`, label: `${n}:` }))} mono /></div>
          <Button small variant="primary" onClick={go}>{t('go')}</Button>
        </form>
      )}
      <Toolbar.Space />
      {own && (
        <Popover label={t('last.own')} trigger={<Button small>{t('dates')}</Button>}>
          <div className="flex flex-col gap-3">
            <Field label={t('fromDay')}><TextInput type="date" value={day(now.from)} onChange={(v) => put({ from: moment(v, false) })} /></Field>
            <Field label={t('toDay')}><TextInput type="date" value={day(now.to)} onChange={(v) => put({ to: moment(v, true) })} /></Field>
          </div>
        </Popover>
      )}
      <Popover label={t('columns')} trigger={<IconButton icon={Columns3} label={t('columns')} />}>
        {names.length ? <fieldset className="flex flex-col gap-1"><legend className="mb-2">{t('columnsBody')}</legend>{names.map((n) => <Checkbox key={n} label={n} checked={now.columns.includes(n)} onChange={(v) => put({ columns: v ? [...now.columns, n].slice(0, 8) : now.columns.filter((x) => x !== n) })} />)}</fieldset> : <p className="text-soft">{t('noColumns')}</p>}
      </Popover>
      <IconButton icon={Settings2} label={t('format.title')} onClick={format} />
      {alerts && now.find && (now.text || strict.length > 0) && !now.sources.some((k) => k.startsWith('path:')) && <IconButton icon={BellPlus} label={t('makeAlert')} onClick={() => openApp('alerts', { tab: 'rules', rule: 'new', search: { sources: now.sources, text: now.text, levels: strict } })} />}
      <IconButton icon={Bookmark} label={t('views.save')} onClick={save} />
    </Toolbar>
  );
}

function Live({ now, title, label, open, format }: { now: Chosen; title: string; label: (key: string) => string; open: (source?: string, pos?: string) => void; format: () => void }) {
  const t = useT('log');
  const manage = useCan('logs.manage');
  const [unread, setUnread] = useState<Unread[]>([]);
  const [local, setLocal] = useState<string[]>([]);
  const [keys, setKeys] = useState<string[]>(now.sources);
  const seen = (m: LogMessage & { unread?: Unread[]; local?: number[] }) => {
    if (m.keys) setKeys(m.keys);
    if (m.unread?.length) setUnread((l) => [...l.filter((x) => !m.unread!.some((y) => y.key === x.key)), ...m.unread!]);
    if (m.local?.length) setLocal(m.local.map((i) => (m.keys ?? keys)[i] ?? ''));
  };
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Missing unread={unread} label={label} close={() => setUnread([])} />
      {local.length > 0 && (
        <div className="p-2"><Notice tone="warning" title={t('noZone')} onClose={() => setLocal([])} action={manage ? { label: t('setZone'), run: format } : undefined}>{local.map(label).join(', ')}</Notice></div>
      )}
      <div className="min-h-0 flex-1">
        <LogView label={t('of', { name: title })} stream="logs.view" fileName={title.replace(/[^\w.-]+/g, '-').slice(0, 60) || 'logs'} ownLevels onMessage={seen} onEntry={(e) => open(keys[e.source ?? 0], e.pos)}
          input={{ sources: now.sources, last: now.last, ...(now.columns.length && { columns: now.columns }), ...(now.level !== 'all' && { levels: levelsOf(now.level) }) }}
          empty={{ title: t('empty'), body: t(now.last ? 'emptyPeriod' : 'emptyLines') }} />
      </div>
    </div>
  );
}

/** Some sources could not be read; the others are shown (LOG-01-E1). */
export function Missing({ unread, label, close }: { unread: Unread[]; label: (key: string) => string; close?: () => void }) {
  if (!unread.length) return null;
  const f = unread[0]!.fault;
  return <div className="p-2"><Notice tone="warning" title={f.message} onClose={close}>{f.next} {unread.map((u) => label(u.key)).join(', ')}</Notice></div>;
}

