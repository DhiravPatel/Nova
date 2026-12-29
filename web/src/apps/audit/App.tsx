import { ShieldCheck } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, notifyFault, useWindow, useWish, wish } from '@/sdk';
import { Button, Combobox, Notice, Page, SearchInput, Select, State, Table, Time, Toolbar, View, type Column } from '@/ui';
import { CheckDialog } from './Check.tsx';
import { EntryDialog } from './Entry.tsx';
import type { Choices, Entry, LogState, Page as Answer, Result } from './types.ts';
import { matching, sentence } from './words.ts';

export const tones = { done: 'success', failed: 'danger', refused: 'blocked', unknown: 'warning', running: 'busy' } as const;
const results: Result[] = ['done', 'failed', 'refused', 'unknown', 'running'];
const periods = { day: 0, week: 6, month: 29 } as const;
const FILTERS = ['text', 'person', 'result', 'module', 'time', 'object', 'objectName'];

const since = (p: string): string => {
  if (!Object.hasOwn(periods, p)) return '';
  const d = new Date();
  d.setHours(0, 0, 0, 0);
  d.setDate(d.getDate() - periods[p as keyof typeof periods]);
  return d.toISOString();
};

/** The first page renews itself; older pages are added while scrolling. */
function useLog(input: Record<string, unknown>) {
  const key = JSON.stringify(input);
  const first = useWish<Answer>('audit.list', input, { everyMs: 10_000, keep: true });
  const [more, setMore] = useState<{ key: string; pages: Answer[] }>({ key, pages: [] });
  const [busy, setBusy] = useState(false);
  const pages = useMemo(() => (more.key === key ? more.pages : []), [more, key]);
  const entries = useMemo(() => {
    const seen = new Set<string>();
    return [first.data, ...pages].flatMap((p) => p?.entries ?? []).filter((e) => !seen.has(e.id) && seen.add(e.id));
  }, [first.data, pages]);
  // Older pages only fit while the first one still reaches to them.
  const last = pages.at(-1) ?? first.data;
  const load = async () => {
    if (busy || !last?.next) return;
    setBusy(true);
    try {
      const p = await wish<Answer>('audit.list', { ...input, before: last.next }, { reading: true });
      setMore((m) => ({ key, pages: [...(m.key === key ? m.pages : []), p] }));
    } catch (e) {
      notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  // A rare word: the server answers in parts, so that nobody waits without a sign.
  const thin = !busy && !!last?.next && !!last.searchedTo && entries.length < 40;
  useEffect(() => {
    if (thin && !first.fault) void load();
  });
  return { state: { ...first, data: first.data && entries }, more: !!last?.next, load: () => void load(), searchedTo: thin || busy ? last?.searchedTo : undefined };
}

export default function App() {
  const t = useT('audit');
  const { params, setParams } = useWindow();
  const p = (k: string) => (typeof params[k] === 'string' ? params[k] : '');
  const text = p('text'), time = p('time');
  const input = useMemo(
    () => ({ text, actions: matching(t, text), person: p('person'), result: p('result'), module: p('module'), object: p('object'), from: since(time), limit: 100 }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- p only reads params
    [t, text, time, params.person, params.result, params.module, params.object],
  );
  const log = useLog(input);
  const choices = useWish<Choices>('audit.choices');
  const state = useWish<LogState>('audit.state', {}, { on: ['audit.*', 'job.*'] });
  const put = (k: string) => (v: string) => setParams({ [k]: v === 'all' ? undefined : v || undefined }, { replace: true });
  const clear = () => setParams(Object.fromEntries(FILTERS.map((k) => [k, undefined])));
  const people = [{ value: 'all', label: t('all.people') }, { value: 'nova', label: t('nova') }, { value: 'console', label: t('console') }, ...(choices.data?.people ?? []).map((x) => ({ value: x.id, label: x.name || t('somebody') }))];
  if (p('person') && !people.some((x) => x.value === p('person'))) people.push({ value: p('person'), label: p('person') });
  const who = (e: Entry) => (e.way === 'nova' ? t('nova') : e.way === 'console' ? t('console') : e.personName || t(e.way === 'door' && !e.person ? 'stranger' : 'somebody'));
  const columns: Column<Entry>[] = [
    { id: 'what', header: t('what'), value: (e) => sentence(t, e), sortable: false },
    { id: 'result', header: t('result'), value: (e) => t(`results.${e.result}`), cell: (e) => <State tone={tones[e.result]}>{t(`results.${e.result}`)}</State>, width: 240, sortable: false },
    { id: 'who', header: t('who'), value: who, width: 160, sortable: false },
    { id: 'when', header: t('when'), value: (e) => e.at, cell: (e) => <Time at={e.at} as="dateTime" />, width: 150, sortable: false },
  ];
  const filtered = FILTERS.some((k) => p(k));
  const bad = state.data?.check && !state.data.check.ok;
  return (
    <Page toolbar={
      <Toolbar label={t('filters')}>
        <SearchInput label={t('search')} value={text} onChange={put('text')} />
        {people.length > 12
          ? <Combobox label={t('person')} strict value={p('person') || 'all'} onChange={put('person')} options={people} />
          : <Select small label={t('person')} value={p('person') || 'all'} onChange={put('person')} options={people} />}
        <Select small label={t('result')} value={p('result') || 'all'} onChange={put('result')} options={[{ value: 'all', label: t('all.results') }, ...results.map((r) => ({ value: r, label: t(`results.${r}`) }))]} />
        <Select small label={t('module')} value={p('module') || 'all'} onChange={put('module')} options={[{ value: 'all', label: t('all.modules') }, ...(choices.data?.modules ?? (p('module') ? [p('module')] : [])).map((m) => ({ value: m, label: t.has(`modules.${m}`) ? t(`modules.${m}`) : m }))]} />
        <Select small label={t('time')} value={time || 'all'} onChange={put('time')} options={[{ value: 'all', label: t('all.time') }, ...Object.keys(periods).map((k) => ({ value: k, label: t(`period.${k}`) }))]} />
        <Toolbar.Space />
        <Button icon={ShieldCheck} onClick={() => setParams({ check: true })}>{t('check.open')}</Button>
      </Toolbar>
    }>
      <div className="flex h-full min-h-0 flex-col">
        {(bad || p('object')) && (
          <div className="flex flex-col gap-2 p-(--pad)">
            {bad && <Notice tone="danger" title={t('check.badShort')} action={{ label: t('check.look'), run: () => setParams({ check: true }) }} />}
            {p('object') && <Notice action={{ label: t('objectClear'), run: () => setParams({ object: undefined, objectName: undefined }) }}>{t('object', { name: p('objectName') || p('object') })}</Notice>}
          </div>
        )}
        <div className="min-h-0 flex-1">
          <View state={log.state} isEmpty={(l) => l.length === 0 && !log.more} empty={{ title: t('empty.title'), body: t('empty.body') }}
            search={filtered ? { text: text || t('filtered'), clear } : undefined}>
            {(l) => (
              <Table label={t('app.title')} rows={l} rowKey={(e) => e.id} columns={columns} sortedByServer fileName="audit-log" scope={JSON.stringify(input)}
                onOpen={(e) => setParams({ entry: e.id })} onEnd={log.load}
                summary={log.searchedTo ? t('searching', { date: format.dateTime(log.searchedTo) }) : t('count', { count: l.length, more: log.more ? 'yes' : 'no' })} />
            )}
          </View>
        </div>
      </div>
      {p('entry') && <EntryDialog id={p('entry')} who={who} onClose={() => setParams({ entry: undefined })} onFilter={(f) => setParams({ ...Object.fromEntries(FILTERS.map((k) => [k, undefined])), entry: undefined, ...f })} />}
      {params.check === true && <CheckDialog state={state} onClose={() => setParams({ check: undefined }, { replace: true })} />}
    </Page>
  );
}
