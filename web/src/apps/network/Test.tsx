import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, useAction, useRun, useWindow, useWish } from '@/sdk';
import { Disclosure, Empty, FaultNotice, Field, Form, JobProgress, KeyValue, Notice, NumberInput, Page, PlainTable, Segmented, Select, State, TextInput, Time } from '@/ui';
import type { Link, Long, Places, Tested, TestIn, View } from './types.ts';

const tones = { good: 'success', note: 'info', bad: 'danger' } as const;
const steps = ['name', 'way', 'door', 'tls', 'service'];
const mail = [25, 465, 587];

/** What a person types as a target: a name, an address, both with a door, or a web address. */
export const fits = (s: string) => /^(https?:\/\/)?[^\s/\\;|&$`'"<>-][^\s\\;|&$`'"<>]*$/i.test(s.trim()) && s.trim().length <= 2000;

/** Takes a connection apart and says which link of it fails (NET-02). */
export function Test() {
  const t = useT('net');
  const { params, setParams } = useWindow();
  const [target, setTarget] = useState(String(params.target ?? ''));
  const [port, setPort] = useState<number | null>(Number(params.port) || null);
  const [from, setFrom] = useState(['container', 'project'].includes(String(params.from)) ? String(params.from) : 'server');
  const [container, setContainer] = useState(String(params.container ?? ''));
  const [project, setProject] = useState(String(params.project ?? ''));
  const [out, setOut] = useState<{ of: TestIn; tested: Tested }>();
  const [long, setLong] = useState<Long>();
  const places = useWish<Places>('network.places', {}, { keep: true });
  const list = places.data?.containers ?? [];
  const projects = [...new Set(list.map((c) => c.project).filter((x): x is string => !!x))];
  const run = useAction<TestIn, Tested>('network.test', { faults: 'inline', onDone: (tested, of) => setOut({ of, tested }) });
  const longer = useRun<TestIn, Long>('network.test.long', setLong);
  const input = (): TestIn => ({ target: target.trim(), ...(port ? { port } : {}), from, ...(from === 'container' ? { container } : {}), ...(from === 'project' ? { project } : {}) });
  const go = () => {
    const i = input();
    setParams({ target: i.target, port: i.port, from: from === 'server' ? undefined : from, container: i.container, project: i.project }, { replace: true });
    setOut(undefined);
    setLong(undefined);
    return run.run(i);
  };
  const r = out?.tested;
  return (
    <Page padded>
      <div className="flex max-w-4xl flex-col gap-6">
        <Form submit={t('test.go')} busy={run.busy} fault={run.fault} onSubmit={go}>
          <div className="grid gap-x-4 gap-y-3 @xl:grid-cols-[1fr_10rem]">
            <Field label={t('test.target')} hint={t('test.targetHint')} required check={() => (fits(target) ? null : t('test.targetWrong'))}><TextInput value={target} onChange={setTarget} mono autoFocus maxLength={2000} /></Field>
            <Field label={t('test.port')} hint={t('test.portHint')} check={() => (port === null || (Number.isInteger(port) && port > 0 && port < 65536) ? null : t('test.portWrong'))}><NumberInput value={port} onChange={setPort} min={1} max={65535} /></Field>
          </div>
          <Field label={t('test.from')}>
            <Segmented label={t('test.from')} value={from} onChange={setFrom} options={[{ value: 'server', label: t('test.server') }, { value: 'container', label: t('test.container') }, { value: 'project', label: t('test.project') }]} />
          </Field>
          {from === 'container' && <Field label={t('test.container')} hint={t(list.length ? 'test.fromHint' : 'test.noContainer')} required><Select value={container} onChange={setContainer} options={list.map((c) => ({ value: c.id, label: c.name, hint: c.project }))} /></Field>}
          {from === 'project' && <Field label={t('test.project')} hint={t(projects.length ? 'test.fromHint' : 'test.noProject')} required><Select value={project} onChange={setProject} options={projects.map((p) => ({ value: p, label: p }))} /></Field>}
        </Form>
        {run.busy && <p role="status"><State tone="busy">{t('test.running')}</State></p>}
        {!out && !run.busy && !run.fault && <Empty title={t('test.empty')} body={t('test.emptyWhat')} />}
        {r && (
          <section aria-label={t('test.result')} className="flex flex-col gap-4">
            <Sentence v={r.container ?? r.server} />
            {r.compare && <Notice tone={r.compare === 'shared' ? 'info' : 'warning'} title={t(`compare.${r.compare}`, { name: r.name ?? '' })}>
              {t(`compare.${r.compare}-what`, { networks: r.networks.join(', ') || t('names.none'), names: r.names.join(', ') || t('compare.engine') })}</Notice>}
            {r.container && <h3 className="font-semibold">{t('test.seenFrom', { name: r.name ?? '' })}</h3>}
            <Chain v={r.container ?? r.server} />
            {r.container && <><h3 className="font-semibold">{t('test.seenServer')}</h3><Chain v={r.server} /></>}
            {r.notice && <Notice tone="info" title={r.notice.message}>{r.notice.next}</Notice>}
            {r.again && out.of.from === 'server' && !longer.job && !long && (
              <Notice tone="info" title={t('long.offer')} action={{ label: t('long.go'), run: () => longer.go({ ...out.of }) }}>{t('long.offerWhat')}</Notice>
            )}
            {r.left <= 3 && <p className="text-small text-soft">{t('test.left', { count: r.left })}</p>}
          </section>
        )}
        {longer.fault && <FaultNotice fault={longer.fault} />}
        {longer.job && <JobProgress job={longer.job} />}
        {long && <LongResult l={long} />}
      </div>
    </Page>
  );
}

const values = (v: View, l?: Link) => ({ host: v.host, port: String(v.port), status: String(l?.status ?? ''), leads: l?.leads ?? '', speaks: l?.speaks ?? '', names: v.certificate?.names.slice(0, 5).join(', ') ?? '', issuer: v.certificate?.issuer ?? '', days: v.certificate?.days ?? 0 });
const why = (t: T, v: View, l: Link) => {
  const k = l.why ? `why.${l.step}.${l.why}` : `good.${l.step}`;
  return t.has(k) ? t(k, values(v, l)) : t(`state.${l.state}`);
};

/** Everything in one sentence, and what can be done about it. */
function Sentence({ v }: { v: View }) {
  const t = useT('net');
  if (v.works) return <Notice tone="success" title={t('test.works', { host: v.host, port: String(v.port) })}>{t('test.worksWhat', { time: format.duration(Math.max(1, v.tookMs)) })}</Notice>;
  const l = v.links.find((x) => x.step === v.step && x.why === v.why);
  const next = `next.${v.step}.${v.why}`;
  return (
    <Notice tone="warning" title={l ? why(t, v, l) : t('test.fails')}>
      {t.has(next) && <p>{t(next, values(v, l))}</p>}
      {v.why === 'silent' && mail.includes(v.port) && <p>{t('next.mail')}</p>}
    </Notice>
  );
}

function Chain({ v }: { v: View }) {
  const t = useT('net');
  return (
    <div>
      <ol aria-label={t('test.chain')} className="divide-y divide-line border-y border-line">
        {steps.map((s) => {
          const l = v.links.find((x) => x.step === s);
          return (
            <li key={s} className="grid gap-x-4 py-2 @lg:grid-cols-[9rem_9rem_1fr_auto]">
              <span className="font-semibold">{t(`step.${s}`)}</span>
              <State tone={l ? tones[l.state] : 'off'}>{t(l ? `state.${l.state}` : 'state.skipped')}</State>
              <span className="min-w-0 [overflow-wrap:anywhere]">{l ? why(t, v, l) : t(s === 'tls' && v.works ? 'state.notNeeded' : 'state.before')}</span>
              <span className="text-small text-soft tabular-nums">{l && l.tookMs > 0 && format.duration(l.tookMs)}</span>
            </li>
          );
        })}
      </ol>
      <Disclosure title={t('test.more')}>
        <div className="flex flex-col gap-3">
          {v.servers.length > 0 && <PlainTable label={t('test.servers')} head={[t('test.nameServer'), t('test.answer')]} rows={v.servers.map((s) => ({ key: s.server, cells: [s.server, s.addresses.join(', ') || (s.why && t.has(`why.name.${s.why}`) ? t(`why.name.${s.why}`, values(v)) : t('names.none'))] }))} />}
          {v.addresses.length > 0 && <PlainTable label={t('test.addresses')} head={[t('address.one'), t('test.leaves'), t('test.delay'), t('step.door')]} rows={v.addresses.map((a) => ({ key: a.address, cells: [
            a.address, [a.from, a.card].filter(Boolean).join(', ') || '–', a.echoMs > 0 ? `${format.number(a.echoMs, 1)} ms` : t('test.noDelay'), t.has(`doorState.${a.door}`) ? t(`doorState.${a.door}`) : t('state.skipped')] }))} />}
          {v.certificate && <KeyValue items={[{ label: t('test.certificateFor'), value: v.certificate.names.join(', ') || '–' }, { label: t('test.issuer'), value: v.certificate.issuer || '–' }, { label: t('test.end'), value: <Time at={v.certificate.end} as="date" /> }]} />}
        </div>
      </Disclosure>
    </div>
  );
}

function LongResult({ l }: { l: Long }) {
  const t = useT('net');
  return (
    <section aria-label={t('long.title')} className="flex flex-col gap-2">
      <Notice tone={l.failed ? 'warning' : 'success'} title={l.failed ? t('long.failed', { failed: l.failed, tries: l.tries }) : t('long.fine', { count: l.tries })}>
        {l.tries > l.failed && t('long.times', { fast: format.duration(Math.max(1, l.fastMs)), middle: format.duration(Math.max(1, l.middleMs)), slow: format.duration(Math.max(1, l.slowMs)) })}
      </Notice>
      {l.missed.length > 0 && <PlainTable label={t('long.moments')} head={[t('long.when'), t('long.what')]} rows={l.missed.map((m) => ({ key: m.at, cells: [<Time key="t" at={m.at} as="time" />, `${t(`step.${m.step}`)}: ${t.has(`short.${m.why}`) ? t(`short.${m.why}`) : t('state.bad')}`] }))} />}
    </section>
  );
}
