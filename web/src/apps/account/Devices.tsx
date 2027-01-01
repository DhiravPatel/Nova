import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useCan, useWish } from '@/sdk';
import { Badge, Button, Dialog, Field, Notice, Page, Section, Select, State, Table, Time, View, type Column } from '@/ui';
import type { Device, Devices, News } from './types.ts';

const reads = ['iam.devices.list', 'iam.account.get'];
interface Other { ended: number; blocked: string[]; must?: string }

/** Where an account was used for the first time, and the two answers to it (IAM-15). */
export default function DevicesPage() {
  const t = useT('iam');
  const state = useWish<Devices>('iam.devices.list', {}, { on: ['session.*', 'identity.*', 'alert-channel.*'] });
  const [next, setNext] = useState<Other>();
  const mine = useAction<{ id: string }>('iam.devices.mine', { invalidate: reads, done: () => t('devices.mineDone') });
  const other = useAction<{ id: string }, Other>('iam.devices.other', { invalidate: reads, onDone: setNext });
  const forget = useAction<{ id: string }, { name: string }>('iam.devices.forget', { invalidate: reads, done: (o) => t('devices.forgotten', { name: o.name }) });
  const choose = useAction<{ key: string; value: string }>('settings.personal.set', { invalidate: [...reads, 'settings.*'], done: () => t('devices.saved') });
  const place = (n: News) => (n.mode === 'tunnel' ? t('sessions.tunnel') : n.ip);
  const columns: Column<Device>[] = [
    { id: 'name', header: t('devices.name'), value: (d) => d.name, cell: (d) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{d.name}</span>{d.here && <Badge tone="info">{t('sessions.current')}</Badge>}</span> },
    { id: 'used', header: t('devices.used'), width: 160, value: (d) => d.usedAt, cell: (d) => <Time at={d.usedAt} /> },
  ];
  return (
    <Page>
      <View state={state} skeleton="text">
        {(d) => (
          <div className="flex flex-col gap-6 p-4">
            {d.missing && <Notice tone="warning" title={d.missing.message} action={{ label: t('devices.channel'), run: () => openApp('alerts', { tab: 'channels' }) }}>{t('devices.channelBody')}</Notice>}
            {d.suggest && <Notice title={t('devices.suggest')} action={{ label: t('passkeys.add'), run: () => openApp('account', { tab: 'methods', open: 'passkey' }) }}>{t('devices.suggestBody')}</Notice>}
            <Section title={t('devices.news')}>
              <p className="mb-2 text-soft">{t('devices.about')}</p>
              {d.news.length === 0 ? <p>{t('devices.noNews')}</p> : (
                <ul className="flex flex-col gap-2">
                  {d.news.map((n) => (
                    <li key={n.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-md border border-line p-3">
                      <div className="min-w-0 flex-1 basis-56">
                        <p className="font-semibold [overflow-wrap:anywhere]">{n.device}</p>
                        <p className="text-small text-soft [overflow-wrap:anywhere]">{place(n)} · <Time at={n.at} /> · {t.has(`sessions.methods.${n.method}`) ? t(`sessions.methods.${n.method}`) : n.method}</p>
                        {n.sent === 'failed' && <p className="text-small text-danger">{t('devices.notSent')}</p>}
                      </div>
                      {n.state === 'open' ? (
                        <div className="flex flex-wrap gap-2">
                          <Button small busy={mine.busy} onClick={() => mine.run({ id: n.id })} aria-label={t('devices.mineOf', { device: n.device })}>{t('devices.mine')}</Button>
                          {!n.here && <Button small variant="danger" busy={other.busy} onClick={() => other.run({ id: n.id })} aria-label={t('devices.otherOf', { device: n.device })}>{t('devices.other')}</Button>}
                        </div>
                      ) : (
                        <div className="flex flex-wrap items-center gap-2">
                          <State tone={n.state === 'mine' ? 'success' : 'blocked'}>{t(n.state === 'mine' ? 'devices.wasMine' : 'devices.wasOther')}</State>
                          {n.state === 'mine' && !n.here && <Button small variant="quiet" onClick={() => other.run({ id: n.id })} aria-label={t('devices.otherOf', { device: n.device })}>{t('devices.stillOther')}</Button>}
                        </div>
                      )}
                    </li>
                  ))}
                </ul>
              )}
            </Section>
            <Field label={t('devices.when')} hint={t('devices.whenHint')}>
              <Select value={d.when} onChange={(value) => void choose.run({ key: 'iam.new-device-notices', value })} options={(['device', 'device-and-place'] as const).map((v) => ({ value: v, label: t(`devices.whens.${v}`) }))} />
            </Field>
            <Section title={t('devices.known')}>
              <p className="mb-2 text-soft">{t('devices.knownAbout')}</p>
              <Table label={t('devices.known')} rows={d.devices} rowKey={(x) => x.id} columns={columns}
                menu={([x]) => (x ? [{ label: t('devices.forget'), run: () => forget.run({ id: x.id }) }] : [])} />
            </Section>
          </div>
        )}
      </View>
      {next && <Steps next={next} onClose={() => setNext(undefined)} />}
    </Page>
  );
}

/** What to do after "This was not me", one step after the other. */
function Steps({ next, onClose }: { next: Other; onClose: () => void }) {
  const t = useT('iam');
  const may = useCan('access.emergency');
  const audit = useCan('audit.read');
  const go = (fn: () => unknown) => () => { onClose(); fn(); };
  const has = (x: string) => next.blocked.includes(x);
  return (
    <Dialog open onClose={onClose} title={t('steps.title')} footer={<Button variant="primary" onClick={onClose}>{t('steps.close')}</Button>}>
      <div className="flex flex-col gap-4">
        <Notice tone="success" title={t('steps.ended', { ended: next.ended })}>{next.blocked.length ? t('steps.blocked', { list: next.blocked.map((b) => t(`steps.what.${b}`)).join(', ') }) : t('steps.nothing')}</Notice>
        <ol className="flex list-decimal flex-col gap-3 pl-5">
          {(has('password') || next.must) && <li>{t('steps.password')} <Button small onClick={go(() => openApp('account', { tab: 'methods', open: 'password' }))}>{t('password.create')}</Button></li>}
          {(has('passkey') || has('app')) && <li>{t('steps.method')} <Button small onClick={go(() => openApp('account', { tab: 'methods' }))}>{t('tabs.methods')}</Button></li>}
          {has('recovery') && <li>{t('steps.recovery')} <Button small onClick={go(() => openApp('account', { tab: 'methods', open: 'recovery' }))}>{t('recovery.create')}</Button></li>}
          <li>{t('steps.sessions')} <Button small onClick={go(() => openApp('account', { tab: 'sessions' }))}>{t('tabs.sessions')}</Button></li>
          {audit && <li>{t('steps.audit')} <Button small onClick={go(() => openApp('audit', {}))}>{t('steps.auditOpen')}</Button></li>}
          <li>{may ? <>{t('steps.emergency')} <Button small onClick={go(() => openApp('account', { tab: 'emergency' }))}>{t('tabs.emergency')}</Button></> : t('steps.tell')}</li>
        </ol>
      </div>
    </Dialog>
  );
}
