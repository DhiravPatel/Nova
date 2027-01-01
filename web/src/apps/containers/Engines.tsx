import { ArrowLeft, Download, Plug, Unplug } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { canOpenObject, openObject, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Button, Card, Choice, Dialog, Form, IconButton, KeyValue, List, Notice, Page, Section, State, Toolbar, View } from '@/ui';
import type { Engine, Engines as All } from './types.ts';

const tones = { works: 'success', old: 'warning', absent: 'off', stopped: 'danger', denied: 'danger', silent: 'danger', 'too-new': 'warning', 'too-old': 'warning', 'second-name': 'off' } as const;

export function Engines({ back }: { back: () => void }) {
  const t = useT('ctr');
  const manage = useCan('engine.manage');
  const state = useWish<All>('containers.engines', {}, { on: ['engine.*', 'service.*'], keep: true });
  const { setParams } = useWindow();
  const [open, setOpen] = useState<Engine | null>(null);
  const again = { invalidate: 'containers.engines', onDone: () => state.retry() };
  const disconnect = useAction<{ engine: string; use: string }>('containers.disconnect', { ...again, done: () => t('engine.disconnected'), ask: (i) => ({ title: t('engine.disconnectTitle', { name: i.engine }), body: t('engine.disconnectBody'), verb: t('engine.disconnect'), keep: t('guard.leave') }) });
  return (
    <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('back')} onClick={back} /><h2 className="font-semibold">{t('engine.title')}</h2></Toolbar>}>
      <View state={state} skeleton="cards">
        {(d) => {
          const there = d.engines.filter((e) => e.state !== 'absent');
          return (
            <div className="p-(--pad)">
              {there.length === 0 && <Notice title={t('engine.none')} action={manage ? { label: t('install.title'), run: () => setParams({ view: 'install' }) } : undefined}>{t('engine.noneBody')}</Notice>}
              <div className="flex flex-col gap-4">
                {there.map((e) => {
                  const service = { kind: 'service', id: `${e.kind}.service`, name: `${e.kind}.service` };
                  const works = e.state === 'works' || e.state === 'old';
                  return (
                    <Card key={e.kind} title={e.name}>
                      <State tone={tones[e.state as 'works']}>{t(`engine.state.${e.state as 'works'}`)}</State>
                      {e.state === 'stopped' && <Notice tone="danger" title={t('engine.stopped', { name: e.name })} action={canOpenObject(service) ? { label: t('engine.service'), run: () => openObject(service) } : undefined}>{e.lastError ? t('engine.lastError', { text: e.lastError }) : t('engine.stoppedBody')}</Notice>}
                      {e.state === 'old' && <Notice tone="warning" title={t('engine.old', { name: e.name })}>{t('engine.oldBody')}</Notice>}
                      {e.state === 'denied' && <Notice tone="danger" title={t('engine.denied')}>{t('engine.deniedBody')}</Notice>}
                      {works && <KeyValue items={[{ label: t('engine.version'), value: e.version }, { label: t('engine.api'), value: e.api }, { label: t('engine.mode'), value: t(e.rootless ? 'engine.rootless' : 'engine.root') }, { label: t('engine.storage'), value: e.storage || '–' }, { label: t('engine.use'), value: t(e.use === 'full' ? 'engine.full' : e.use === 'view' ? 'engine.view' : 'engine.unused') }]} />}
                      {works && e.weak.length > 0 && (
                        <div><h3 className="mt-2 font-semibold">{t('engine.weak')}</h3><List label={t('engine.weak')} items={e.weak} itemKey={(w) => w} render={(w) => <div><p>{t(`weak.${w as 'open-network'}.title`)}</p><p className="text-small text-soft">{t(`weak.${w as 'open-network'}.better`)}</p></div>} /></div>
                      )}
                      {e.missing.length > 0 && works && <p className="text-small text-soft">{t('engine.missing', { list: e.missing.map((x) => t(`missing.${x as 'live-restore'}`)).join(', ') })}</p>}
                      {manage && works && (
                        <div className="flex flex-wrap gap-2">
                          <Button variant={e.use ? 'normal' : 'primary'} icon={Plug} onClick={() => setOpen(e)}>{t(e.use ? 'engine.change' : 'engine.connect')}</Button>
                          {e.use && <Button icon={Unplug} busy={disconnect.busy} onClick={() => void disconnect.run({ engine: e.kind, use: e.use! })}>{t('engine.disconnect')}</Button>}
                        </div>
                      )}
                    </Card>
                  );
                })}
              </div>
              {manage && there.length > 0 && <div className="mt-4"><Button small variant="quiet" icon={Download} onClick={() => setParams({ view: 'install' })}>{t('install.open')}</Button></div>}
              {manage && (
                <div className="mt-6">
                  <Section title={t('accounts.title')} description={t('accounts.body')}>
                    {d.accounts.length ? <Notice tone="warning" title={t('accounts.some', { count: d.accounts.length })}>{d.accounts.join(', ')}</Notice> : <p className="text-soft">{t('accounts.none')}</p>}
                  </Section>
                </div>
              )}
            </div>
          );
        }}
      </View>
      {open && <Connect engine={open} onClose={() => setOpen(null)} />}
    </Page>
  );
}

function Connect({ engine, onClose }: { engine: Engine; onClose: () => void }) {
  const t = useT('ctr');
  const [use, setUse] = useState<'full' | 'view'>(engine.use === 'view' ? 'view' : 'full');
  const connect = useAction<{ engine: string; use: string }>('containers.connect', {
    faults: 'inline', invalidate: 'containers.engines', done: () => t('engine.connected', { name: engine.name }), onDone: onClose,
    ask: () => ({ title: t('engine.askTitle', { name: engine.name }), body: t('engine.askBody'), verb: t('engine.connect'), keep: t('guard.leave') }),
  });
  return (
    <Dialog open onClose={onClose} title={t('engine.askTitle', { name: engine.name })} description={t('engine.askBody')}>
      <Form submit={t('engine.connect')} busy={connect.busy} fault={connect.fault} onCancel={onClose} onSubmit={() => void connect.run({ engine: engine.kind, use })}>
        <Choice label={t('engine.use')} value={use} onChange={setUse} options={[{ value: 'full', label: t('engine.full'), hint: t('engine.fullHint') }, { value: 'view', label: t('engine.view'), hint: t('engine.viewHint') }]} />
      </Form>
    </Dialog>
  );
}
