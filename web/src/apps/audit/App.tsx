import { ClipboardList, MoreHorizontal, ShieldCheck } from 'lucide-react';
import { useMemo } from 'react';
import { useT } from '@/i18n';
import { format, useCan, useWindow, useWish } from '@/sdk';
import { Button, Combobox, IconButton, Menu, Notice, Page, SearchInput, Segmented, Select, State, Table, Time, Toolbar, View, type Column } from '@/ui';
import { CheckDialog } from './Check.tsx';
import { EntryDialog } from './Entry.tsx';
import { MoreFilters, SavedFilters } from './Filters.tsx';
import { History } from './History.tsx';
import { tones, useLog, whoOf } from './log.ts';
import { Mine, ReportDialog } from './Mine.tsx';
import { RulesDialog } from './Rules.tsx';
import { Sentences } from './Sentences.tsx';
import type { Choices, Chosen, Entry, LogState, Result } from './types.ts';
import { matching, sentence } from './words.ts';

const results: Result[] = ['done', 'failed', 'refused', 'unknown', 'running'];
const periods = { day: 0, week: 6, month: 29 } as const;
const FILTERS = ['text', 'person', 'result', 'module', 'time', 'object', 'objectName', 'kind', 'address', 'risk', 'raised', 'from', 'to'] as const;

const since = (p: string): string => {
  if (!Object.hasOwn(periods, p)) return '';
  const d = new Date();
  d.setHours(0, 0, 0, 0);
  d.setDate(d.getDate() - periods[p as keyof typeof periods]);
  return d.toISOString();
};

/** The history of one thing and the own entries are for everybody, the log needs its right. */
export default function App() {
  const { params } = useWindow();
  const whole = useCan('audit.read');
  const of = typeof params.history === 'string' ? params.history : '';
  const cut = of.indexOf(':');
  if (cut > 0) return <History key={of} kind={of.slice(0, cut)} id={of.slice(cut + 1)} name={typeof params.name === 'string' ? params.name : ''} />;
  return whole && params.mine !== true ? <Log /> : <Mine />;
}

function Log() {
  const t = useT('audit');
  const { params, setParams } = useWindow();
  const p = (k: string) => (typeof params[k] === 'string' ? params[k] : '');
  const text = p('text'), time = p('time') || 'week', form = p('form') === 'table' ? 'table' : 'sentences';
  const manage = useCan('audit.manage');
  const chosen: Chosen = Object.fromEntries([...FILTERS, 'form'].flatMap((k) => (p(k) ? [[k, p(k)]] : [])));
  const input = useMemo(
    () => ({ text, actions: matching(t, text), person: p('person'), result: p('result'), module: p('module'), object: p('object'), kind: p('kind'), address: p('address'), risk: p('risk'), raised: p('raised'), from: p('from') || since(time), to: p('to'), limit: 100 }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- p only reads params
    [t, text, time, ...FILTERS.map((k) => params[k])],
  );
  const log = useLog('audit.list', input);
  const choices = useWish<Choices>('audit.choices');
  const state = useWish<LogState>('audit.state', {}, { on: ['audit.*', 'job.*'] });
  const put = (k: string) => (v: string) => setParams({ [k]: v === 'all' ? undefined : v || undefined }, { replace: true });
  const none = Object.fromEntries(FILTERS.map((k) => [k, undefined]));
  // Nothing was found within the last days: clearing looks at any time.
  const clear = () => setParams({ ...none, time: 'all' });
  const people = [{ value: 'all', label: t('all.people') }, { value: 'nova', label: t('nova') }, { value: 'console', label: t('console') }, ...(choices.data?.people ?? []).map((x) => ({ value: x.id, label: x.name || t('somebody') }))];
  if (p('person') && !people.some((x) => x.value === p('person'))) people.push({ value: p('person'), label: p('person') });
  const who = (e: Entry) => whoOf(t, e);
  const columns: Column<Entry>[] = [
    { id: 'what', header: t('what'), value: (e) => sentence(t, e), sortable: false },
    { id: 'result', header: t('result'), value: (e) => t(`results.${e.result}`), cell: (e) => <State tone={tones[e.result]}>{t(`results.${e.result}`)}</State>, width: 240, sortable: false },
    { id: 'who', header: t('who'), value: who, width: 160, sortable: false },
    { id: 'when', header: t('when'), value: (e) => e.at, cell: (e) => <Time at={e.at} as="dateTime" />, width: 150, sortable: false },
    { id: 'object', header: t('objectColumn'), value: (e) => e.object.name || e.object.id, width: 160, sortable: false, hideBelow: 1000 },
    { id: 'address', header: t('address'), value: (e) => e.ip, width: 130, mono: true, sortable: false, hideBelow: 1100 },
  ];
  const filtered = time !== 'all' || FILTERS.some((k) => k !== 'time' && p(k));
  const open = (e: Entry) => setParams({ entry: e.id });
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
        <Select small label={t('time')} value={time} onChange={(v) => setParams({ time: v === 'week' ? undefined : v, from: undefined, to: undefined }, { replace: true })} options={[...Object.keys(periods).map((k) => ({ value: k, label: t(`period.${k}`) })), { value: 'all', label: t('all.time') }, ...(time === 'own' ? [{ value: 'own', label: t('more.own') }] : [])]} />
        <MoreFilters now={chosen} put={(c) => setParams({ ...c }, { replace: true })} />
        <Toolbar.Space />
        <Segmented label={t('form.label')} value={form} onChange={(v) => setParams({ form: v === 'table' ? v : undefined }, { replace: true })} options={[{ value: 'sentences', label: t('form.sentences') }, { value: 'table', label: t('form.table') }]} />
        <SavedFilters now={chosen} apply={(c) => setParams({ ...none, form: undefined, ...c })} />
        <Menu label={t('app.title')} align="end" trigger={<IconButton icon={MoreHorizontal} label={t('menu')} />} items={[
          { label: t('check.open'), icon: ShieldCheck, run: () => setParams({ check: true }) },
          ...(p('person') && !['nova', 'console'].includes(p('person')) ? [{ label: t('mine.report'), icon: ClipboardList, run: () => setParams({ report: p('person') }) }] : []),
          { label: t('mine.open'), run: () => setParams({ mine: true }) },
          ...(manage ? [{ label: t('rules.open'), run: () => setParams({ rules: true }) }] : []),
        ]} />
      </Toolbar>
    }>
      <div className="flex h-full min-h-0 flex-col">
        {(bad || p('object') || p('raised') || log.notice || time === 'all' && log.removedTo) && (
          <div className="flex flex-col gap-2 p-(--pad)">
            {bad && <Notice tone="danger" title={t('check.badShort')} action={{ label: t('check.look'), run: () => setParams({ check: true }) }} />}
            {p('object') && <Notice action={{ label: t('objectClear'), run: () => setParams({ object: undefined, objectName: undefined, kind: undefined }) }}>{t('object', { name: p('objectName') || p('object') })}</Notice>}
            {p('raised') && <Notice action={{ label: t('clear'), run: () => setParams({ raised: undefined }) }}>{t('raisedOnly')}</Notice>}
            {(log.notice || time === 'all') && log.removedTo && <Notice title={t('gone', { date: format.date(log.removedTo) })}>{t('goneBody')}</Notice>}
          </div>
        )}
        <div className="min-h-0 flex-1">
          <View state={log.state} isEmpty={(l) => l.length === 0 && !log.more} empty={{ title: t('empty.title'), body: t('empty.body') }}
            search={filtered ? { text: text || t('filtered'), clear } : undefined}>
            {(l) => form === 'sentences' ? (
              <div className="h-full overflow-y-auto">
                <Sentences entries={l} onOpen={open} />
                <div className="flex flex-wrap items-center gap-3 p-(--pad) text-small text-soft">
                  {log.more && <Button busy={log.busy} onClick={log.load}>{t('older')}</Button>}
                  <span role="status">{log.searchedTo ? t('searching', { date: format.dateTime(log.searchedTo) }) : t('count', { count: l.length, more: log.more ? 'yes' : 'no' })}</span>
                </div>
              </div>
            ) : (
              <Table label={t('app.title')} rows={l} rowKey={(e) => e.id} columns={columns} sortedByServer fileName="audit-log" scope={JSON.stringify(input)}
                onOpen={open} onEnd={log.load}
                summary={log.searchedTo ? t('searching', { date: format.dateTime(log.searchedTo) }) : t('count', { count: l.length, more: log.more ? 'yes' : 'no' })} />
            )}
          </View>
        </div>
      </div>
      {p('entry') && (
        <EntryDialog id={p('entry')} onClose={() => setParams({ entry: undefined })}
          onFilter={(f) => setParams({ ...none, entry: undefined, time: 'all', ...f })}
          onHistory={(o) => setParams({ entry: undefined, history: `${o.kind}:${o.id}`, name: o.name || undefined })} />
      )}
      {params.check === true && <CheckDialog state={state} onClose={() => setParams({ check: undefined }, { replace: true })} onRules={() => setParams({ check: undefined, rules: true })} />}
      {params.rules === true && manage && <RulesDialog onClose={() => setParams({ rules: undefined }, { replace: true })} />}
      {p('report') && <ReportDialog person={p('report')} onClose={() => setParams({ report: undefined }, { replace: true })} />}
    </Page>
  );
}
