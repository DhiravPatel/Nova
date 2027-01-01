import { ArrowLeft, RotateCw, Square } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useWindow, useWish, wish, toFault, notifyFault } from '@/sdk';
import { Button, CodeBlock, Empty, IconButton, KeyValue, LogView, Notice, Page, Segmented, Select, Table, Tabs, Time, Toolbar, View, type Column } from '@/ui';
import { began, over, StateOf } from './parts.tsx';
import type { Listing, Run, Runs as RunList, Schedule } from './types.ts';

const shows = ['all', 'failed', 'slow'] as const;

/** Did it run last night? All runs of all schedules, or of one. */
export function Runs() {
  const t = useT('aut');
  const { params, setParams } = useWindow();
  const show = shows.find((s) => s === params.show) ?? 'all';
  const of = String(params.of ?? '');
  const list = useWish<RunList>('automation.runs', { show, ...(of && { id: of }) }, { on: ['run.finished', 'schedule.*'], keep: true });
  const names = useWish<Listing>('automation.list', {}, { keep: true });
  const key = `${show} ${of}`;
  const [older, setOlder] = useState<{ key: string; runs: Run[]; more: boolean }>({ key, runs: [], more: false });
  const [busy, setBusy] = useState(false);
  const rest = older.key === key ? older : undefined;
  const first = list.data?.runs ?? [];
  const rows = [...first, ...(rest?.runs ?? []).filter((r) => !first.some((x) => x.id === r.id))];
  const more = rest?.runs.length ? rest.more : list.data?.more;
  const next = async () => {
    setBusy(true);
    try {
      const got = await wish<RunList>('automation.runs', { show, ...(of && { id: of }), before: rows.at(-1)!.planned });
      setOlder({ key, runs: [...(rest?.runs ?? []), ...got.runs], more: got.more });
    } catch (e) {
      notifyFault(toFault(e));
    } finally {
      setBusy(false);
    }
  };
  const columns: Column<Run>[] = [
    { id: 'name', header: t('column.schedule'), value: (r) => r.name },
    { id: 'state', header: t('column.state'), value: (r) => t(`state.${r.state}`), cell: (r) => <StateOf run={r} />, width: 190 },
    { id: 'began', header: t('column.began'), value: began, cell: (r) => <Time at={began(r)} as="dateTime" />, width: 170, hideBelow: 420 },
    { id: 'duration', header: t('column.duration'), value: (r) => r.ms, cell: (r) => (r.ms ? format.duration(r.ms) : ''), width: 110, align: 'end', hideBelow: 560 },
  ];
  return (
    <Page toolbar={
      <Toolbar label={t('tab.runs')}>
        <Segmented label={t('run.show')} value={show} onChange={(v) => setParams({ show: v === 'all' ? undefined : v }, { replace: true })} options={shows.map((v) => ({ value: v, label: t(`run.${v}`) }))} />
        <Toolbar.Space />
        <Select small label={t('column.schedule')} value={of} onChange={(v) => setParams({ of: v || undefined }, { replace: true })} options={[{ value: '', label: t('run.all') }, ...(names.data?.schedules ?? []).map((s) => ({ value: s.id, label: s.name }))]} />
      </Toolbar>}>
      <View state={list} isEmpty={() => rows.length === 0} empty={{ title: t(show === 'failed' ? 'empty.runsFailed' : show === 'slow' ? 'empty.runsSlow' : 'empty.runs') }}>
        {() => (
          <div className="flex h-full min-h-0 flex-col gap-2">
            <div className="min-h-0 flex-1"><Table label={t('tab.runs')} rows={rows} rowKey={(r) => r.id} columns={columns} sortedByServer scope={key} onOpen={(r) => setParams({ schedule: r.schedule, run: r.id })} /></div>
            {more && <div className="shrink-0"><Button busy={busy} onClick={() => void next()}>{t('run.more')}</Button></div>}
          </div>
        )}
      </View>
    </Page>
  );
}

/** One run: its result and the reason, its numbers, and what it said. */
export function OneRun({ schedule, run, again, list }: { schedule: string; run: string; again: (s: Schedule) => void; list?: Listing }) {
  const t = useT('aut');
  const { params, setParams, setTitle } = useWindow();
  const may = useCan('automation.run');
  const one = useWish<Run>('automation.runs.get', { id: schedule, run }, { on: ['run.finished'], keep: true });
  const s = list?.schedules.find((x) => x.id === schedule);
  const stop = useAction<{ id: string; run: string; name: string }>('automation.stop', {
    done: () => t('stopping'), invalidate: ['automation.runs', 'automation.runs.get', 'automation.get'],
    ask: (x) => ({ title: t('stopAsk.title', { name: x.name }), body: t('stopAsk.body'), verb: t('stop'), keep: t('stopAsk.keep'), danger: true }),
  });
  const r = one.data;
  const title = r ? t('run.title', { name: r.name, time: format.dateTime(began(r)) }) : t('run.about');
  useEffect(() => {
    setTitle(title);
    return () => setTitle('');
  }, [title, setTitle]);
  const back = () => setParams({ run: undefined, part: undefined, attempt: undefined });
  const part = params.part === 'about' ? 'about' : 'log';
  const attempt = Math.min(Number(params.attempt) || (r?.attempts.length ?? 0), r?.attempts.length ?? 0);
  return (
    <Page padded={false} toolbar={
      <Toolbar label={title}>
        <IconButton icon={ArrowLeft} label={t('back')} onClick={back} />
        <span className="min-w-0 truncate font-semibold">{title}</span>
        {r && <StateOf run={r} />}
        <Toolbar.Space />
        {r && may && !over(r.state) && <Button icon={Square} busy={stop.busy} onClick={() => void stop.run({ id: r.schedule, run: r.id, name: r.name })}>{t('stop')}</Button>}
        {r && s?.run && over(r.state) && <Button icon={RotateCw} onClick={() => again(s)}>{t('run.again')}</Button>}
      </Toolbar>}>
      {one.fault?.code === 'NOT-FOUND' ? <Empty title={t('run.unknown')} action={{ label: t('back'), run: back }} /> : (
        <View state={one} skeleton="text">
          {(x) => (
            <div className="flex h-full min-h-0 flex-col">
              <div className="flex max-h-1/2 shrink-0 flex-col gap-2 overflow-auto p-(--pad) empty:hidden">
                {x.error && <Notice tone={x.state === 'failed' ? 'danger' : 'warning'} title={x.error.message}>{x.error.next}</Notice>}
                {x.slow && <Notice tone="warning">{t('slowHint')}</Notice>}
                {x.cut && <Notice tone="info" title={t('run.cut')}>{t('run.cutBody')}</Notice>}
                {!!x.left && <Notice tone="info">{t('run.left', { count: x.left })}</Notice>}
              </div>
              <div className="min-h-0 flex-1">
                <Tabs label={title} value={part} onChange={(v) => setParams({ part: v === 'log' ? undefined : v }, { replace: true })} tabs={[{ id: 'log', label: t('run.log') }, { id: 'about', label: t('run.about') }]}>
                  {part === 'about' ? <About run={x} usual={s?.usualMs} /> : <Output run={x} attempt={attempt} />}
                </Tabs>
              </div>
            </div>
          )}
        </View>
      )}
    </Page>
  );
}

function Output({ run: r, attempt }: { run: Run; attempt: number }) {
  const t = useT('aut');
  const { setParams } = useWindow();
  if (r.gone || (over(r.state) && r.attempts.length === 0)) {
    return (
      <div className="flex flex-col gap-4 p-(--pad)">
        <Notice tone="info">{t(r.gone ? 'run.gone' : 'run.notStarted')}</Notice>
        {r.last.length > 0 && <CodeBlock label={t('run.last')} text={r.last.join('\n')} wrap />}
      </div>
    );
  }
  return (
    <LogView key={`${r.id} ${attempt}`} label={t('run.title', { name: r.name, time: format.dateTime(began(r)) })} fileName={r.name} stream="automation.log" input={{ id: r.schedule, run: r.id, ...(attempt > 0 && { attempt }) }} empty={{ title: t('run.empty') }} ended={t('run.over')} again={r.attempts.at(-1)?.began}>
      {r.attempts.length > 1 && <Select small label={t('run.attemptOf')} value={String(attempt)} onChange={(v) => setParams({ attempt: v === String(r.attempts.length) ? undefined : v }, { replace: true })} options={r.attempts.map((_, i) => ({ value: String(i + 1), label: t('run.attempt', { n: i + 1 }) }))} />}
    </LogView>
  );
}

function About({ run: r, usual }: { run: Run; usual?: number }) {
  const t = useT('aut');
  return (
    <div className="flex h-full flex-col gap-4 overflow-auto p-(--pad)">
      {r.late && <Notice tone="info">{t('run.late', { count: r.times ?? 1 })}</Notice>}
      <KeyValue items={[
        { label: t('run.planned'), value: <Time at={r.planned} as="dateTime" /> },
        ...(r.began ? [{ label: t('run.began'), value: <Time at={r.began} as="dateTime" /> }] : []),
        ...(r.ended ? [{ label: t('run.ended'), value: <Time at={r.ended} as="dateTime" /> }] : []),
        ...(r.ms ? [{ label: t('run.duration'), value: `${format.duration(r.ms)}${usual ? ` (${t('run.usual', { time: format.duration(usual) })})` : ''}` }] : []),
        { label: t('run.as'), value: r.account ? t('detail.asValue', { owner: r.ownerName, account: r.account }) : r.ownerName },
        { label: t('run.by'), value: r.byName ?? t('run.byPlan') },
        ...(!r.late && (r.times ?? 0) > 1 ? [{ label: t(`state.${r.state}`), value: t('run.times', { count: r.times! }) }] : []),
        ...(r.cpuMs ? [{ label: t('run.cpu'), value: format.duration(r.cpuMs) }] : []),
        ...(r.peak ? [{ label: t('run.peak'), value: format.bytes(r.peak, { binary: true }) }] : []),
        ...(r.inputs && Object.keys(r.inputs).length ? [{ label: t('run.inputs'), value: Object.entries(r.inputs).map(([n, v]) => `${n}=${v}`).join(', ') }] : []),
        ...(r.attempts.length > 1 ? [{ label: t('run.attempts'), value: <ol>{r.attempts.map((a, i) => <li key={a.began}>{t('run.attempt', { n: i + 1 })}, {format.time(a.began, true)}: {a.error ?? t('run.code', { code: a.code })}</li>)}</ol> }] : []),
      ]} />
    </div>
  );
}
