import { CalendarClock, Pause, Play, SquareArrowOutUpRight } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Choice, Code, Dialog, Field, Form, KeyValue, Notice, NumberInput, Page, SearchInput, State, Switch, Table, TextInput, Time, Toolbar, Tooltip, View, type Column, type MenuItem } from '@/ui';
import { useAct } from './Act.tsx';
import { short } from './Mode.tsx';
import type { Service, Timer, Words } from './types.ts';

const says = (t: ReturnType<typeof useT>, w: Words) => (w.minutes !== undefined ? t(`timers.words.${w.kind}`, { time: format.duration(w.minutes * 60_000) }) : w.kind === 'start' ? t('timers.words.start', { time: '' }) : (w.text ?? ''));

/** The timers of the system (SVC-09). Those of NOVA are in Automation. */
export function Timers() {
  const t = useT('svc');
  const { params, setParams } = useWindow();
  const list = useWish<Timer[]>('services.timers', {}, { on: ['service.*'], keep: true, everyMs: 60_000 });
  const search = String(params.search ?? '');
  const act = useAct();
  const [edited, edit] = useState<Timer | null>(null);
  const pause = useAction<{ unit: string; on: boolean }, Timer>('services.timers.pause', {
    done: (_, x) => t(x.on ? 'timers.resumed' : 'timers.paused', { name: name(x.unit) }), undo: (_, x) => ({ action: 'services.timers.pause', input: { ...x, on: !x.on } }), invalidate: 'services.timers',
  });
  const found = (list.data ?? []).filter((x) => !search || `${x.name} ${x.title} ${x.service}`.toLowerCase().includes(search.toLowerCase()));
  const menu = (x: Timer): MenuItem[] => [
    { label: t('timers.look'), icon: CalendarClock, run: () => edit(x) },
    { label: t('timers.service'), icon: SquareArrowOutUpRight, run: () => setParams({ service: x.service, tab: undefined, search: undefined }) },
    ...(x.may.includes('run') ? [{ label: t('timers.run'), icon: Play, run: () => act({ verb: 'start', service: { unit: x.service, name: short(x.service) } as Service }) }] : []),
    ...(x.may.includes('pause') ? [x.on ? { label: t('timers.pause'), icon: Pause, run: () => void pause.run({ unit: x.unit, on: false }) } : { label: t('timers.resume'), icon: Play, run: () => void pause.run({ unit: x.unit, on: true }) }] : []),
  ];
  const columns: Column<Timer>[] = [
    { id: 'name', header: t('timers.name'), value: (x) => x.title || x.name, cell: (x) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{x.title || x.name}</span>{x.changed && <Badge tone="info">{t('timers.changed')}</Badge>}{x.near.length > 0 && <Tooltip text={t('timers.near', { names: x.near.map(name).join(', ') })}><span><Badge tone="warning">{t('timers.together')}</Badge></span></Tooltip>}</span> },
    { id: 'state', header: t('column.state'), value: (x) => (x.on ? x.result : 'off'), cell: (x) => <Result of={x} />, width: 170 },
    { id: 'when', header: t('timers.when'), value: (x) => x.words.map((w) => says(t, w)).join(', '), width: 230, hideBelow: 560 },
    { id: 'next', header: t('timers.next'), value: (x) => x.next[0], cell: (x) => <Time at={x.next[0]} />, width: 130 },
    { id: 'last', header: t('timers.last'), value: (x) => x.last, cell: (x) => <Time at={x.last} />, width: 130, hideBelow: 720 },
  ];
  return (
    <Page toolbar={<Toolbar label={t('timers.title')}><SearchInput label={t('timers.search')} value={search} onChange={(v) => setParams({ search: v || undefined }, { replace: true })} /></Toolbar>}>
      <View state={list} isEmpty={() => found.length === 0} search={search ? { text: search, clear: () => setParams({ search: undefined }) } : undefined} empty={{ title: t('timers.empty') }}>
        {() => <Table label={t('timers.title')} rows={found} rowKey={(x) => x.unit} columns={columns} menu={([x]) => menu(x!)} onOpen={edit} summary={t('timers.count', { count: found.length })} />}
      </View>
      {edited && <TimerDialog key={edited.unit} timer={edited} onClose={() => edit(null)} />}
    </Page>
  );
}
const name = (unit: string) => unit.replace(/\.timer$/, '');

function Result({ of: x }: { of: Timer }) {
  const t = useT('svc');
  if (!x.on) return <State tone="off">{t('timers.off')}</State>;
  return <State tone={x.result === 'failed' ? 'danger' : x.result === 'running' ? 'busy' : x.result === 'success' ? 'success' : 'neutral'}>{t.has(`timers.result.${x.result}`) ? t(`timers.result.${x.result}`) : t('timers.result.none')}</State>;
}

function TimerDialog({ timer: x, onClose }: { timer: Timer; onClose: () => void }) {
  const t = useT('svc');
  const may = x.may.includes('change');
  const control = useCan('services.control');
  const everyWord = x.words.find((w) => w.kind === 'every');
  const bootWord = x.words.find((w) => w.kind === 'boot');
  const [how, setHow] = useState<'when' | 'every'>(x.written || !everyWord ? 'when' : 'every');
  const [when, setWhen] = useState(x.written);
  const [every, setEvery] = useState<number | null>(everyWord?.minutes ?? 60);
  const [boot, setBoot] = useState<number | null>(bootWord?.minutes ?? null);
  const [catchUp, setCatchUp] = useState(x.catchUp);
  const [asked, setAsked] = useState(when);
  useEffect(() => { const w = setTimeout(() => setAsked(when), 300); return () => clearTimeout(w); }, [when]);
  const look = useWish<{ words: Words[]; next: string[] }>('services.timers.preview', { when: asked }, { enabled: may && how === 'when' && !!asked.trim() });
  const set = useAction<Record<string, unknown>, Timer>('services.timers.set', {
    faults: 'inline', done: () => t('timers.set', { name: x.name }), ask: () => ({ title: t('timers.ask', { name: x.name }), body: t('timers.askBody'), verb: t('timers.verb'), keep: t('ask.keep') }), invalidate: 'services.timers', onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={x.title || x.name} description={x.title ? x.name : undefined} footer={may ? undefined : <Button onClick={onClose}>{t('timers.close')}</Button>}>
      <div className="flex flex-col gap-4">
        <KeyValue items={[
          { label: t('timers.when'), value: <ul>{x.words.map((w, i) => <li key={i}>{says(t, w)}</li>)}</ul> },
          { label: t('timers.starts'), value: <Code>{short(x.service)}</Code> },
          { label: t('timers.nextRuns'), value: x.next.length ? <ul>{x.next.map((n) => <li key={n}>{format.dateTime(n)}</li>)}</ul> : t('none') },
          ...(x.spread > 0 ? [{ label: t('timers.spread'), value: t('timers.spreadUpTo', { time: format.duration(x.spread * 1000) }) }] : []),
        ]} />
        {!may && <Notice tone="info">{t(x.vital ? 'timers.vital' : control ? 'timers.foreign' : 'timers.noRight')}</Notice>}
        {may && (
          <Form submit={t('timers.save')} busy={set.busy} fault={set.fault} onCancel={onClose} onSubmit={() => set.run(how === 'when' ? { unit: x.unit, when, catchUp } : { unit: x.unit, every, ...(boot ? { afterBoot: boot } : {}) })}>
            <Choice label={t('timers.how')} value={how} onChange={setHow} options={[{ value: 'when', label: t('timers.atTimes') }, { value: 'every', label: t('timers.atIntervals') }]} />
            {how === 'when' ? (
              <>
                <Field label={t('timers.times')} hint={t('timers.timesHint')} error={look.fault?.message ?? (set.fault?.data?.['field'] === 'when' ? set.fault.message : undefined)} required><TextInput value={when} onChange={setWhen} /></Field>
                {look.data && <div aria-live="polite"><p>{look.data.words.map((w) => says(t, w)).join(', ')}</p><ul className="text-soft">{look.data.next.map((n) => <li key={n}>{format.dateTime(n)}</li>)}</ul></div>}
                <Switch checked={catchUp} onChange={setCatchUp} label={t('timers.catchUp')} hint={t('timers.catchUpHint')} />
              </>
            ) : (
              <>
                <Field label={t('timers.every')} check={() => (!every || every < 1 ? t('timers.everyWrong') : null)}><NumberInput value={every} onChange={setEvery} min={1} unit={t('vital.minutes')} /></Field>
                <Field label={t('timers.boot')} hint={t('timers.bootHint')}><NumberInput value={boot} onChange={setBoot} min={1} unit={t('vital.minutes')} /></Field>
              </>
            )}
            {x.changed && <div><Button busy={set.busy} onClick={() => set.run({ unit: x.unit, reset: true })}>{t('timers.reset')}</Button></div>}
          </Form>
        )}
      </div>
    </Dialog>
  );
}
