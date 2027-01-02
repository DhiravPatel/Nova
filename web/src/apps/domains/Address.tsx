import { ArrowLeft, Undo2, Unplug, Wrench } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, invalidate, openApp, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { TestConnection } from '@/shared/network';
import { Button, Dialog, FaultNotice, Field, Form, JobProgress, KeyValue, LinkButton, Notice, Page, Section, State, Tabs, TextArea, Time, Toolbar, View } from '@/ui';
import { CertificatePage } from './Certificate.tsx';
import { DnsLive } from './Dns.tsx';
import { useDisconnect } from './Home.tsx';
import { ProtectionPage } from './Protection.tsx';
import { RedirectsPage } from './Redirects.tsx';
import { RoutesPage } from './Routes.tsx';
import { TrafficPage } from './Traffic.tsx';
import type { Address, Details } from './types.ts';
import { VersionsPage } from './Versions.tsx';
import { RouteTarget } from './Ways.tsx';
import { CertificateMark, gateName, has, live, OpenAddress, parts, ProblemNotice, reads, serverName, StateMark, urlOf, useParams, type Part } from './work.tsx';

export function AddressPage({ id }: { id: string }) {
  const t = useT('dom');
  const { go, p, set } = useParams();
  const state = useWish<Details>('domains.get', { id }, { on: live, keep: true });
  const part: Part = parts.find((x) => x === p.part) ?? 'overview';
  return (
    <View state={state} skeleton="text">
      {(d) => (
        <Page toolbar={<Toolbar label={t('address.title')}><Button icon={ArrowLeft} onClick={() => go({})}>{t('home.all')}</Button><h1 className="min-w-0 font-semibold [overflow-wrap:anywhere]">{display(d.address.shown)}</h1><StateMark a={d.address} /><Toolbar.Space /><OpenAddress a={d.address} /></Toolbar>}>
          <Tabs label={t('address.parts')} value={part} onChange={(v) => set({ part: v === 'overview' ? undefined : v, from: undefined })} tabs={parts.map((x) => ({ id: x, label: t(`part.${x}`) }))}>
            <div className="@container min-h-full p-(--pad)">
              {part === 'overview' && <Summary d={d} />}
              {part === 'dns' && <Section title={t('part.dns')} description={t('dns.about')}><div className="max-w-3xl"><DnsLive id={id} first={d.dns} /></div></Section>}
              {part === 'routes' && <RoutesPage a={d.address} />}
              {part === 'redirects' && <RedirectsPage a={d.address} from={p.from} />}
              {part === 'certificate' && <CertificatePage a={d.address} />}
              {part === 'protection' && <ProtectionPage key={JSON.stringify(d.address.protection)} a={d.address} />}
              {part === 'traffic' && <TrafficPage a={d.address} />}
              {part === 'versions' && <VersionsPage a={d.address} />}
            </div>
          </Tabs>
        </Page>
      )}
    </View>
  );
}

function Summary({ d }: { d: Details }) {
  const t = useT('dom');
  const { go, set } = useParams();
  const a = d.address;
  const may = can('domains.manage');
  const off = useDisconnect(a.shown, () => go({}));
  const main = a.routes.find((r) => r.path === '/');
  const setting = a.state === 'waiting' || a.state === 'preparing';
  // The step that fits to the kind of problem.
  const code = a.problem?.code ?? '';
  const step = code.startsWith('DOM-01') ? 'dns' as const : code.startsWith('DOM-02') ? 'routes' as const : code.startsWith('DOM-03') ? 'certificate' as const : undefined;
  return (
    <div className="max-w-4xl">
      {setting && <Steps d={d} />}
      {a.problem && !setting && <div className="mb-6"><ProblemNotice fault={a.problem} act={step && { label: t(`next.${step}`), run: () => set({ part: step }) }}><div><TestConnection target={urlOf(a)} /></div></ProblemNotice></div>}
      {a.state === 'works' && a.notice === 'none' && !a.problem && !main?.seen.notice && <div className="mb-6"><Notice tone="success" title={t('address.works', { name: a.shown })}>{t(a.certificate ? 'address.padlock' : 'address.noPadlock')}</Notice></div>}
      {main?.seen.notice === 'maintenance' && a.state === 'works' && a.notice === 'none' && (
        <div className="mb-6"><Notice tone="warning" title={t('notice.app')} action={main.seen.pass ? { label: t('notice.pass'), run: () => { window.open(`${urlOf(a)}/.nova-gate/start?to=/`, '_blank', 'noopener,noreferrer'); } } : undefined}>{t(main.seen.pass ? 'notice.appPass' : 'notice.appBody')}</Notice></div>
      )}
      <Section title={t('part.overview')}>
        <KeyValue items={[
          { label: t('col.target'), value: main ? <RouteTarget r={main} /> : display(a.target) },
          ...(a.names.length > 1 ? [{ label: t('address.names'), value: a.toMain ? t('address.toMain', { others: a.names.filter((n) => n !== a.name).join(', '), name: a.name }) : a.names.join(', ') }] : []),
          ...(a.name !== a.shown ? [{ label: t('address.ascii'), value: a.name, copy: a.name }] : []),
          { label: t('col.certificate'), value: <CertificateMark c={a.certificate} /> },
          { label: t('col.protection'), value: gateName(t, a.protection.kind) },
          { label: t('part.routes'), value: <LinkButton onClick={() => set({ part: 'routes' })}>{t('routes.count', { count: a.routes.length })}</LinkButton> },
          { label: t('part.redirects'), value: <LinkButton onClick={() => set({ part: 'redirects' })}>{t('redirect.count', { count: a.redirects })}</LinkButton> },
          ...(a.project ? [{ label: t('connect.project'), value: has('projects') ? <LinkButton onClick={() => openApp('projects', { project: a.project })}>{display(a.projectName)}</LinkButton> : display(a.projectName) }] : []),
          { label: t('address.by'), value: <>{display(a.by) || '–'} · <Time at={a.at} /></> },
        ]} />
      </Section>
      {may && <NoticePage a={a} />}
      {a.file && can('domains.adopt') && <GiveBack a={a} />}
      {may && !a.file && <Section title={t('disconnect.title')} description={t('disconnect.body')}><Button icon={Unplug} busy={off.busy} onClick={() => off.run({ id: a.id })}>{t('disconnect.verb')}</Button></Section>}
    </div>
  );
}

/** An address that came from another web server returns there with its file, unchanged (DOM-10). */
function GiveBack({ a }: { a: Address }) {
  const t = useT('dom');
  const { go } = useParams();
  const words = { name: a.shown, server: serverName(t, a.kind), file: display(a.file!) };
  const run = useRun<{ address: string; name: string }>('domains.entrance.return', () => { invalidate(reads); go({}); }, () => ({ title: t('return.ask', words), body: t('return.askBody', words), verb: t('return.verb'), keep: t('return.keep') }));
  return (
    <Section title={t('return.title')} description={t('return.body', words)}>
      <div className="flex flex-col gap-3">{run.job && <JobProgress job={run.job} />}{run.fault && <FaultNotice fault={run.fault} />}<div><Button icon={Undo2} busy={run.busy} onClick={() => run.go({ address: a.id, name: a.name })}>{t('return.verb')}</Button></div></div>
    </Section>
  );
}

/** From the record to the padlock. Goes on by itself, also when nobody looks. */
function Steps({ d }: { d: Details }) {
  const t = useT('dom');
  const a = d.address;
  const record = a.state !== 'waiting';
  const steps = [
    { id: 'record', tone: record ? 'success' as const : 'busy' as const, body: record ? null : <DnsLive id={a.id} first={d.dns} /> },
    { id: 'certificate', tone: !record ? 'off' as const : a.problem ? 'danger' as const : 'busy' as const, body: record ? (a.problem ? <ProblemNotice fault={a.problem} /> : <p>{t('steps.certificateBody')}</p>) : null },
    { id: 'open', tone: 'off' as const, body: null },
  ];
  return (
    <Section title={t('steps.title')} description={t('steps.body')}>
      <ol className="flex flex-col gap-3">
        {steps.map((s, i) => (
          <li key={s.id} aria-current={s.tone === 'busy' || s.tone === 'danger' ? 'step' : undefined} className="rounded-md border border-line p-4">
            <div className="flex flex-wrap items-center justify-between gap-2"><h3 className="font-semibold">{t(`steps.${s.id}`, { number: i + 1, name: a.shown })}</h3><State tone={s.tone}>{t(`steps.state.${s.tone}`)}</State></div>
            {s.body && <div className="mt-3">{s.body}</div>}
          </li>
        ))}
      </ol>
    </Section>
  );
}

/** A page that every visitor sees instead of the application, for example during a big change. */
function NoticePage({ a }: { a: Address }) {
  const t = useT('dom');
  const [open, setOpen] = useState(false);
  const [text, setText] = useState('');
  const on = a.notice === 'maintenance';
  const change = useAction<{ id: string; name: string; notice: 'none' | 'maintenance'; text?: string }>('domains.notice.set', {
    faults: on ? 'notice' : 'inline', invalidate: reads, onDone: () => setOpen(false), done: (_, i) => t(i.notice === 'none' ? 'notice.ended' : 'notice.begun'),
    ask: (i) => (i.notice === 'none' ? { title: t('notice.askEnd', { name: a.shown }), body: t('notice.askEndBody'), verb: t('notice.end'), keep: t('notice.keepOn'), danger: false } : { title: t('notice.ask', { name: a.shown }), body: t('notice.askBody'), verb: t('notice.begin'), keep: t('notice.keepOff') }),
  });
  return (
    <Section title={t('notice.title')} description={t('notice.body')}>
      {a.notice === 'resting' && <Notice title={t('notice.state.resting')}>{t('notice.resting')}</Notice>}
      {on && <Notice tone="warning" title={t('notice.on')} action={{ label: t('notice.end'), run: () => change.run({ id: a.id, name: a.name, notice: 'none' }) }}>{t('notice.onBody')}</Notice>}
      {a.notice === 'none' && <Button icon={Wrench} onClick={() => setOpen(true)}>{t('notice.begin')}</Button>}
      {open && (
        <Dialog open onClose={() => setOpen(false)} title={t('notice.begin')} description={t('notice.askBody')}>
          <Form submit={t('notice.begin')} busy={change.busy} fault={change.fault} onCancel={() => setOpen(false)} onSubmit={() => change.run({ id: a.id, name: a.name, notice: 'maintenance', ...(text.trim() && { text: text.trim() }) })}>
            <Field label={t('notice.text')} hint={t('notice.textHint')} check={() => (text.length > 500 ? t('notice.long') : null)}><TextArea rows={3} value={text} onChange={setText} /></Field>
          </Form>
        </Dialog>
      )}
    </Section>
  );
}
