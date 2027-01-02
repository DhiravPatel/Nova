import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Button, CodeBlock, Dialog, Field, Form, List, Notice, Page, State, TextInput, Time, View } from '@/ui';
import { useWords } from './parts.tsx';
import type { Exposed, World as W } from './types.ts';

const source = 'ports.exposed';
const useWorld = () => useWish<W>(source, {}, { keep: true, on: 'port.exposed', everyMs: 15_000 });

/** One line above the ports if something is open by accident (PRV-08). */
export function WorldHint() {
  const t = useT('prv');
  const { setParams } = useWindow();
  const { data } = useWorld();
  const n = data?.ports.filter((p) => !p.expected).length ?? 0;
  if (!n) return null;
  return <div className="px-(--pad) pt-2"><Notice tone="warning" title={t('world.hint', { count: n })} action={{ label: t('world.look'), run: () => setParams({ tab: 'world' }) }} /></div>;
}

/** Programs that the internet reaches, perhaps by accident, and both ways to close them (PRV-08). */
export function World() {
  const t = useT('prv');
  const state = useWorld();
  const cloud = useCan('cloud.link');
  const settings = useCan('server.settings');
  const [mark, setMark] = useState<Exposed>();
  const [how, setHow] = useState<Exposed>();
  return (
    <Page>
      <View state={state}>
        {(w) => {
          const open = w.ports.filter((p) => !p.expected);
          const meant = w.ports.filter((p) => p.expected);
          return (
            <div className="flex max-w-4xl flex-col gap-4 p-(--pad)">
              <div>
                <p className="text-read">{t('world.what')}</p>
                <p className="text-small text-soft">{t(w.warn === 'everything' ? 'world.modeAll' : 'world.modeDelicate')} {w.at && <>{t('world.checked')}: <Time at={w.at} /></>}</p>
              </div>
              {!w.judged && <Notice tone="warning" title={t('world.unjudged')}>{t('world.unjudgedWhat')}</Notice>}
              {w.notice && (
                <Notice tone="warning" title={w.notice.message}>
                  <p>{w.notice.next}</p>
                  <div className="mt-2 flex flex-wrap gap-2">
                    {cloud && <Button small onClick={() => openApp('cloud', { tab: 'machine' })}>{t('world.toCloud')}</Button>}
                    <Button small onClick={() => openApp('security', { section: 'outside' })}>{t('world.toOutside')}</Button>
                  </div>
                </Notice>
              )}
              {w.judged && open.length === 0 && <Notice tone="success" title={t('world.none')}>{t('world.noneWhat')}</Notice>}
              {open.length > 0 && <List label={t('tab.world')} items={open} itemKey={key} render={(p) => <Line p={p} onMark={() => setMark(p)} onHow={() => setHow(p)} />} />}
              {meant.length > 0 && <section><h2 className="mb-2 text-title font-semibold">{t('world.expected')}</h2><List label={t('world.expected')} items={meant} itemKey={key} render={(p) => <Meant p={p} />} /></section>}
              {w.closes && <ByItself on={w.closes} />}
              {settings && <div><Button variant="quiet" onClick={() => openApp('settings', { group: 'server.PRV' })}>{t('world.mode')}</Button></div>}
            </div>
          );
        }}
      </View>
      {mark && <Mark p={mark} onClose={() => setMark(undefined)} />}
      {how && <How p={how} onClose={() => setHow(undefined)} />}
    </Page>
  );
}

/** Somebody agrees beforehand that new ports are closed at once; the Security Center keeps it and does it. */
function ByItself({ on }: { on: NonNullable<W['closes']> }) {
  const t = useT('prv');
  const may = useCan('security.firewall');
  const give = useAction('security.consent.give', { invalidate: source, done: () => t('world.itself.given'), ask: () => ({ title: t('world.itself.ask'), body: t('world.itself.askBody'), verb: t('world.itself.go'), keep: t('world.itself.keep') }) });
  const end = useAction('security.consent.withdraw', { invalidate: source, done: () => t('world.itself.ended') });
  return (
    <section>
      <h2 className="mb-2 text-title font-semibold">{t('world.itself.title')}</h2>
      <p>{on.on ? <>{t('world.itself.on', { name: on.by ?? '' })} {on.at && <Time at={on.at} />}</> : t('world.itself.off')}</p>
      <p className="text-small text-soft">{t('world.itself.what')}</p>
      {may && <div className="mt-2">{on.on ? <Button small busy={end.busy} onClick={() => end.run({})}>{t('world.itself.withdraw')}</Button> : <Button small busy={give.busy} onClick={() => give.run({})}>{t('world.itself.go')}</Button>}</div>}
    </section>
  );
}

const key = (p: Exposed) => `${p.port} ${p.account ?? ''} ${p.program ?? ''}`;

function Line({ p, onMark, onHow }: { p: Exposed; onMark: () => void; onHow: () => void }) {
  const t = useT('prv');
  const words = useWords();
  const may = useCan('security.firewall');
  const look = useCan('security.read');
  const port = String(p.port);
  return (
    <div className="flex flex-col gap-2 py-1">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="font-mono font-semibold">{port}</span><span className="min-w-0 [overflow-wrap:anywhere]">{words(p)}</span>
        <State tone={p.state === 'open' ? 'danger' : 'warning'}>{t(`world.state.${p.state}`)}</State>
        <span className="text-small text-soft">{t('world.since')} <Time at={p.since} /></span>
      </div>
      <p>{t(`world.why.${p.kind.class === 'database' ? 'database' : p.delicate ? 'tool' : 'other'}`)} {p.state === 'unsure' && t('world.unsure')}</p>
      <div className="flex flex-wrap gap-2">
        {look && <Button small variant="primary" aria-label={t('world.closeOf', { port })} onClick={() => openApp('security', { section: 'firewall', port: p.port, proto: 'tcp' })}>{t('world.close')}</Button>}
        <Button small aria-label={t('world.privateOf', { port })} onClick={onHow}>{t('world.private')}</Button>
        {may && <Button small aria-label={t('world.expectOf', { port })} onClick={onMark}>{t('world.expect')}</Button>}
      </div>
      {!may && <p className="text-small text-soft">{t('world.right')}</p>}
    </div>
  );
}

function Meant({ p }: { p: Exposed }) {
  const t = useT('prv');
  const words = useWords();
  const may = useCan('security.firewall');
  const port = String(p.port);
  const set = useAction<{ port: number; on: boolean }>('ports.expected.set', { invalidate: source, done: () => t('world.unmarked', { port }) });
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="min-w-0 flex-1 basis-56"><span className="font-mono font-semibold">{port}</span> {words(p)}<p className="text-small text-soft [overflow-wrap:anywhere]">{t('world.expectedBy', { reason: p.expected!.reason, name: p.expected!.by })} <Time at={p.expected!.at} /></p></div>
      {may && <Button small busy={set.busy} aria-label={t('world.warnAgainOf', { port })} onClick={() => set.run({ port: p.port, on: false })}>{t('world.warnAgain')}</Button>}
    </div>
  );
}

function Mark({ p, onClose }: { p: Exposed; onClose: () => void }) {
  const t = useT('prv');
  const port = String(p.port);
  const [reason, setReason] = useState('');
  const set = useAction<{ port: number; on: boolean; reason: string }>('ports.expected.set', {
    faults: 'inline', invalidate: source, onDone: onClose, done: () => t('world.marked', { port }), undo: () => ({ action: 'ports.expected.set', input: { port: p.port, on: false } }),
  });
  return (
    <Dialog open onClose={onClose} title={t('world.ask.title', { port })} description={t('world.ask.body')} size="small">
      <Form submit={t('world.ask.go')} busy={set.busy} fault={set.fault} onCancel={onClose} onSubmit={() => set.run({ port: p.port, on: true, reason: reason.trim() })}>
        <Field label={t('world.ask.reason')} hint={t('world.ask.reasonHint')} required check={() => (reason.trim() ? null : t('world.ask.reasonMissing'))}><TextInput value={reason} onChange={setReason} maxLength={300} autoFocus /></Field>
      </Form>
    </Dialog>
  );
}

/** The right remedy is the setting of the program; the firewall is only the quick one. */
function How({ p, onClose }: { p: Exposed; onClose: () => void }) {
  const t = useT('prv');
  const { setParams } = useWindow();
  const port = String(p.port);
  const own = p.around ? 'world.how.container' : ['postgres', 'mysql', 'redis', 'mongodb'].includes(p.kind.id) ? `world.how.${p.kind.id}` : 'world.how.general';
  return (
    <Dialog open onClose={onClose} title={t('world.how.title', { port })}>
      <div className="flex flex-col gap-3">
        <h3 className="font-semibold">{t('world.how.first')}</h3>
        <p>{t(own)} {t('world.how.ignores')}</p>
        <h3 className="font-semibold">{t('world.how.second')}</h3>
        <p>{t('world.how.tunnel')}</p>
        <CodeBlock label={t('tunnel.command')} wrap text={`ssh -L ${port}:127.0.0.1:${port} ${t('tunnel.server')}`} />
        {p.kind.class === 'web' && !p.closed && <p className="flex flex-wrap items-center gap-2">{t('world.how.web')} <Button small onClick={() => { onClose(); setParams({ tab: undefined, port: p.port }); }}>{t('world.how.openPreview')}</Button></p>}
      </div>
    </Dialog>
  );
}
