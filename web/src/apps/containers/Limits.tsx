import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Button, Disclosure, Field, Form, Graph, KeyValue, List, Meter, Notice, NumberInput, Section, Time, View } from '@/ui';
import { MB } from './PlanForm.tsx';
import { ref, type Limits as Two, type Needs, type Ref, type Row } from './types.ts';

const size = (n: number) => format.bytes(n, { binary: true });

/** What it uses beside what it may use, and new limits without an interruption. */
export function Limits({ row, may }: { row: Row; may?: string }) {
  const which = ref(row);
  const state = useWish<Needs>('containers.needs', which, { everyMs: 5000, keep: true });
  return <View state={state} skeleton="text">{(d) => <div className="p-(--pad)"><Body key={`${d.memory} ${d.cpus}`} d={d} which={which} may={may} again={state.retry} /></div>}</View>;
}

function Body({ d, which, may, again }: { d: Needs; which: Ref; may?: string; again: () => void }) {
  const t = useT('ctr');
  const [memory, setMemory] = useState<number | null>(d.memory ? Math.round(d.memory / MB) : null);
  const [cpus, setCpus] = useState<number | null>(d.cpus || null);
  const ask = () => ({ title: t('limits.askTitle', { name: which.name }), body: t('limits.askBody'), verb: t('limits.askVerb', { name: which.name }), keep: t('guard.leave') });
  const set = useAction<Ref & Partial<Two>, { before: Two; after: Two }>('containers.limits', { faults: 'inline', ask, done: () => t('limits.done'), undo: () => ({ action: 'containers.limits.back', input: which }), invalidate: 'containers.needs', onDone: again });
  const back = useAction<Ref>('containers.limits.back', { ask, done: () => t('limits.backDone'), invalidate: 'containers.needs', onDone: again });
  const now = Math.round((memory ?? 0) * MB);
  const suggest = Number(set.fault?.data?.['suggest'] ?? 0);
  // A limit that is there can be changed while it runs, but not taken away.
  const gone = (d.memory > 0 && memory === null) || (d.cpus > 0 && cpus === null);
  const same = now === Math.round(d.memory / MB) * MB && (cpus ?? 0) === d.cpus;
  const graph = (key: 'memory' | 'cpu', limit: number, value: (v: number) => string) => (
    <Graph label={t(key === 'memory' ? 'col.memory' : 'col.cpu')} height={140} area series={[{ id: key, name: t(key === 'memory' ? 'col.memory' : 'col.cpu'), points: d.points.map((p) => [Date.parse(p.at), p[key]] as const) }]}
      value={value} min={0} threshold={limit ? { value: limit, label: t('limits.limit') } : undefined} marks={key === 'memory' ? d.kills.map((k) => ({ at: Date.parse(k), label: t('limits.kill') })) : undefined} />
  );
  return (
    <>
      {d.kills.length > 0 && <div className="mb-4"><Notice tone="danger" title={t('limits.kills', { count: d.kills.length })}>{t('limits.killsBody')}<List label={t('limits.killTimes')} items={d.kills.slice(0, 5)} itemKey={(k) => k} render={(k) => <Time at={k} as="dateTime" />} /></Notice></div>}
      <Section title={t('limits.now')}>
        {d.now ? (
          <div className="grid gap-4 sm:grid-cols-2">
            {d.memory ? <Meter label={t('col.memory')} value={d.now.memory} max={d.memory} text={`${size(d.now.memory)} / ${size(d.memory)}`} /> : <KeyValue items={[{ label: t('col.memory'), value: `${size(d.now.memory)}, ${t('limits.none')}` }]} />}
            {d.cpus ? <Meter label={t('col.cpu')} value={d.now.cpu / 100} max={d.cpus} text={`${format.number(d.now.cpu / 100, 2)} / ${format.number(d.cpus, 2)}`} /> : <KeyValue items={[{ label: t('col.cpu'), value: `${format.percent(d.now.cpu / 100, 1)}, ${t('limits.none')}` }]} />}
          </div>
        ) : <p className="text-soft">{t('limits.off')}</p>}
      </Section>
      <Section title={t('limits.time')} description={d.since ? <>{t('limits.since')} <Time at={d.since} /></> : undefined}>
        {d.points.length > 1 ? <div className="flex flex-col gap-6">{graph('memory', d.memory, size)}{graph('cpu', d.cpus, (v) => format.number(v, 2))}</div> : <p className="text-soft">{t('limits.noTime')}</p>}
      </Section>
      <Section title={t('limits.set')} description={t('limits.setBody')}>
        {may ? <p className="text-soft">{may}</p> : (
          <Form submit={t('limits.do')} busy={set.busy} fault={set.fault && !suggest ? set.fault : null} disabledReason={gone ? t('limits.gone') : same ? t('change.same') : undefined}
            onSubmit={() => void set.run({ ...which, ...(now !== Math.round(d.memory / MB) * MB && { memory: now }), ...((cpus ?? 0) !== d.cpus && { cpus: cpus ?? 0 }) })}>
            {(d.suggestMemory > 0 || d.suggestCpus > 0) && (
              <Notice title={t('limits.suggest', { memory: size(d.suggestMemory), cpus: d.suggestCpus })} action={{ label: t('limits.take'), run: () => { setMemory(Math.round(d.suggestMemory / MB)); setCpus(d.suggestCpus); } }}>{t('limits.suggestBody', { memory: size(d.peakMemory), cpus: format.number(d.peakCpu, 2) })}</Notice>
            )}
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={t('limit.memory')} check={() => (memory !== null && memory < 6 ? t('limit.memoryWrong') : null)}><NumberInput value={memory} onChange={setMemory} min={6} unit="MB" /></Field>
              <Field label={t('limit.cpus')}><NumberInput value={cpus} onChange={setCpus} min={0.05} step={0.25} /></Field>
            </div>
            {suggest > 0 && <Notice tone="warning" title={set.fault!.message} action={{ label: t('limits.takeSafe', { memory: size(suggest) }), run: () => { setMemory(Math.ceil(suggest / MB)); set.clear(); } }}>{set.fault!.next}</Notice>}
            {d.reads && <Notice title={t('limits.reads')}>{t('limits.readsBody')}</Notice>}
          </Form>
        )}
        {!may && d.before && <div className="mt-4"><Disclosure title={t('limits.before')}><div className="flex flex-wrap items-center gap-3 py-2"><span>{t('limits.beforeIs', { memory: d.before.memory ? size(d.before.memory) : t('noLimit'), cpus: d.before.cpus ? format.number(d.before.cpus, 2) : t('noLimit') })}</span><Button small busy={back.busy} onClick={() => void back.run(which)}>{t('limits.back')}</Button></div></Disclosure></div>}
      </Section>
    </>
  );
}
