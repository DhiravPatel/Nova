import { RefreshCw } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, openApp, useAction, useWish } from '@/sdk';
import { Button, Bytes, Checkbox, CodeBlock, KeyValue, Meter, Notice, Page, PlainTable, Section, State, Time, Toolbar, View } from '@/ui';
import { moduleCode, moduleName } from './names.ts';
import { Support } from './Support.tsx';
import type { Part, Report, Safe, Self } from './types.ts';

const tone = { ok: 'success', asleep: 'off', silent: 'danger', unknown: 'off' } as const;

/** UPD-05: whether NOVA itself is the problem. */
export function Health() {
  const t = useT('updates');
  const [details, setDetails] = useState(false);
  const self = useWish<Self>('upd.self', { details }, { on: ['nova.*'], everyMs: 60_000, keep: true });
  return (
    <Page padded toolbar={
      <Toolbar label={t('tab.health')}>
        <Button icon={RefreshCw} busy={self.loading || self.refreshing} onClick={self.retry}>{t('health.again')}</Button>
        <Checkbox checked={details} onChange={setDetails} label={t('health.details')} />
      </Toolbar>
    }>
      <SafeMode />
      <View state={self} skeleton="table">{(s) => <Parts s={s} details={details} />}</View>
      <Files />
      <Support />
    </Page>
  );
}

function Parts({ s, details }: { s: Self; details: boolean }) {
  const t = useT('updates');
  const silent = s.parts.filter((p) => p.state === 'silent').length;
  const m = s.memory;
  return (
    <>
      <div className="mb-6 flex flex-col gap-3">
        {silent === 0 ? <Notice tone="success" title={t('health.ok')}>{t('health.at', { time: format.time(s.at) })}</Notice> : <Notice tone="danger" title={t('health.bad', { count: silent })}>{t('health.at', { time: format.time(s.at) })}</Notice>}
        {s.parts.filter((p) => p.message).map((p) => (
          <Notice key={p.id} tone={p.state === 'silent' ? 'danger' : 'info'} title={p.message}>{[p.restarted && t('health.restarted', { time: format.time(p.restarted) }), p.detail].filter(Boolean).join(' ')}</Notice>
        ))}
        {m.over && <Notice tone="warning" title={t('health.memoryOver')}>{cause(t, m.cause)}</Notice>}
        {s.records.tooOld && <Notice tone="warning" title={t('health.recordsOld')}>{t('health.recordsOldBody')}</Notice>}
      </div>
      <Section title={t('health.parts')}>
        <PlainTable label={t('health.parts')} head={['part', 'state', ...(details ? ['time', 'memory'] : []), 'act'].map((h) => t(`health.column.${h}`))} rows={s.parts.map((p) => ({
          key: p.id,
          cells: [
            t(`health.part.${p.id}`), <State key="s" tone={tone[p.state]}>{t(`health.state.${p.state}`)}</State>,
            ...(details ? [p.state === 'ok' ? `${format.number(p.ms)} ms` : '–', p.memory > 0 ? <Bytes key="m" value={p.memory} /> : '–'] : []),
            p.canStart && p.state !== 'asleep' ? <Again key="a" part={p} /> : null,
          ],
        }))} />
      </Section>
      <Section title={t('health.use')}>
        {m.known ? <Meter label={t('health.memory')} value={m.used} max={m.promised} text={t('health.memoryText', { used: format.bytes(m.used), promised: format.bytes(m.promised) })} warnAt={1} dangerAt={1} /> : <p className="text-soft">{t('health.memoryUnknown')}</p>}
        <div className="mt-3"><KeyValue items={[
          { label: t('health.jobs'), value: t('health.jobsText', { running: s.running, waiting: s.waiting }) },
          { label: t('health.records'), value: s.records.copy ? t('health.recordsText', { size: format.bytes(s.records.size), time: format.dateTime(s.records.copy) }) : t('health.recordsNone', { size: format.bytes(s.records.size) }) },
        ]} /></div>
      </Section>
      {details && (
        <Section title={t('health.errors')}>
          {s.errors.length === 0 ? <State tone="success">{t('health.noErrors')}</State> : (
            <ul className="flex flex-col gap-1">{s.errors.map((e, i) => <li key={`${e.at}${i}`} className="[overflow-wrap:anywhere]"><span className="text-soft"><Time at={e.at} /></span> {e.text}</li>)}</ul>
          )}
        </Section>
      )}
    </>
  );
}

const known = ['records', 'web', 'preview', 'helper', 'broker', 'sender', 'data', 'names'];
function cause(t: T, c = '') {
  if (c === 'history' || c === 'shells') return t(`health.cause.${c}`);
  return t('health.cause.part', { part: known.includes(c) ? t(`health.part.${c}`) : c });
}

function Again({ part }: { part: Part }) {
  const t = useT('updates');
  const name = t(`health.part.${part.id}`);
  const again = useAction<{ part: string }>('upd.restart-part', {
    ask: () => ({ title: t('health.restartAsk', { part: name }), body: t('health.restartBody'), verb: t('health.restart') }),
    done: () => t('health.restartDone'), invalidate: 'upd.self',
  });
  return <Button small busy={again.busy} onClick={() => void again.run({ part: part.id })}>{t('health.restart')}</Button>;
}

/** UPD-06: what is left out. Only root on the server switches it. */
function SafeMode() {
  const t = useT('updates');
  const safe = useWish<Safe>('upd.safe-mode', {}, { on: ['nova.*'] });
  return (
    <Section title={t('safe.title')}>
      <View state={safe} skeleton="text">{(s) => (
        <div className="flex flex-col gap-3">
          {s.active && s.now ? (
            <>
              <Notice tone="warning" title={t('safe.active', { time: format.dateTime(s.now.since) })}>{s.now.reason}</Notice>
              {s.left.length > 0 && <p>{t('safe.left', { list: s.left.map((c) => moduleCode(t, c)).join(', ') })}</p>}
              {s.left[0] && <div><p>{t('safe.on')}</p><CodeBlock label={t('command')} text={`sudo nova safe-mode --on ${s.left[0]}`} /></div>}
              <div><p>{t('safe.end')}</p><CodeBlock label={t('command')} text="sudo nova safe-mode --end" /></div>
            </>
          ) : <div><p>{t('safe.start')}</p><CodeBlock label={t('command')} text="sudo nova safe-mode" /></div>}
          {s.broken.map((b) => <Notice key={b.module} tone="danger" title={t('safe.broken', { part: moduleName(t, b.module), reason: b.reason })} />)}
          {s.off[0] && (
            <div>
              <h3 className="font-semibold">{t('safe.offTitle')}</h3>
              <ul className="list-disc pl-5">{s.off.map((o) => <li key={o.module}>{t('safe.off', { part: moduleCode(t, o.module), note: o.note })}</li>)}</ul>
              <p>{t('safe.allow')}</p><CodeBlock label={t('command')} text={`sudo nova safe-mode --allow ${s.off[0].module}`} />
            </div>
          )}
          {s.last?.until && !s.active && <p className="text-soft">{t('safe.last', { since: format.dateTime(s.last.since), until: format.dateTime(s.last.until) })}</p>}
          {s.missed.length > 0 && <div><p>{t('safe.missed')}</p><ul className="list-disc pl-5">{s.missed.map((x) => <li key={x}>{x}</li>)}</ul></div>}
        </div>
      )}</View>
    </Section>
  );
}

/** INS-15: the reading half of the repair. */
function Files() {
  const t = useT('updates');
  const check = useAction<Record<string, never>, Report>('upd.repair-check');
  const [r, setReport] = useState<Report | null>(null);
  const wrong = r?.findings.filter((f) => f.kind !== 'override').length ?? 0;
  return (
    <Section title={t('repair.title')} description={t('repair.body')}>
      <div className="flex flex-col gap-3">
        <div><Button busy={check.busy} onClick={() => void check.run({}).then((x) => x && setReport(x))}>{t('repair.check')}</Button></div>
        {r && (
          <>
            {r.disk && <Notice tone="danger" title={t('repair.disk')} action={{ label: t('repair.openDisks'), run: () => { openApp('disks'); } }}>{r.disk}</Notice>}
            {wrong === 0 ? <State tone="success">{t('repair.fine', { count: r.files })}</State> : <State tone="warning">{t('repair.wrong', { count: wrong })}</State>}
            {r.findings.length > 0 && (
              <PlainTable label={t('repair.title')} head={[t('repair.name'), t('repair.problem')]} rows={r.findings.map((f) => ({
                key: `${f.kind}:${f.name}`, cells: [<span key="n" className="[overflow-wrap:anywhere]">{f.name}</span>, t(`repair.say.${f.problem}`)],
              }))} />
            )}
            {wrong > 0 && !r.disk && <div><p>{t('repair.how')}</p><CodeBlock label={t('command')} text="sudo nova repair --files" /></div>}
            {r.kept.length > 0 && <p className="text-soft">{t('repair.kept', { list: r.kept.join(', ') })}</p>}
          </>
        )}
      </div>
    </Section>
  );
}
