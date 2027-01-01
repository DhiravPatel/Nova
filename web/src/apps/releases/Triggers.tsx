import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, wish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Choice, CopyButton, Dialog, Field, Form, KeyValue, List, Notice, Section, State, Switch, TextInput, Time } from '@/ui';
import { below, ListField } from './Plan.tsx';
import { HostAccess } from './Settings.tsx';
import type { App, Env, HostOut, Trigger } from './types.ts';
import { EnvMark, EnvPicker, frozenWhy, reads, ReleaseFault, useParams } from './work.tsx';

type Sent = Pick<Trigger, 'when' | 'branch' | 'tags' | 'paths' | 'how' | 'paused'>;
interface SetOut { app: App; address?: string; secret?: string }

/** When a release begins by itself (DEP-03). */
export function Triggers({ app, env }: { app: App; env: Env }) {
  const t = useT('dep');
  const { set } = useParams();
  const may = can('apps.manage');
  const now = env.trigger;
  const [open, setOpen] = useState(false);
  const [access, setAccess] = useState(false);
  const [v, setV] = useState<Sent>({ when: now?.when ?? 'checks', branch: now?.branch ?? 'main', tags: now?.tags ?? '', paths: now?.paths ?? [], how: now?.how ?? 'message', paused: now?.paused ?? false });
  const [once, setOnce] = useState<{ address?: string; secret?: string }>();
  const save = useAction<{ app: string; env: string; trigger: Sent }, SetOut>('apps.triggers.set', {
    faults: 'inline', invalidate: reads, done: () => t('trigger.saved'),
    onDone: (o) => { setOpen(false); if (o.secret || o.address) setOnce({ address: o.address, secret: o.secret }); },
  });
  const pause = useAction<{ app: string; env: string; paused: boolean }>('apps.triggers.pause', { invalidate: reads, done: (_, i) => t(i.paused ? 'trigger.pausedNow' : 'trigger.onAgain'), undo: (_, i) => () => wish('apps.triggers.pause', { ...i, paused: !i.paused }) });
  const thaw = useAction<{ app: string; env: string; frozen: false }>('apps.triggers.pause', { invalidate: reads, done: () => t('freeze.ended') });
  const [tried, setTried] = useState<{ host: HostOut; asks: boolean; reached?: string }>();
  const test = useAction<{ app: string; env: string }, { host: HostOut; asks: boolean; reached?: string }>('apps.triggers.test', { faults: 'inline', onDone: setTried });
  const host = (code: string) => (may && ['DEP-HOST-ACCESS', 'DEP-HOST-CHANGED'].includes(code) ? { label: t('host.set'), run: () => setAccess(true) } : undefined);
  const send = () => save.run({ app: app.id, env: env.name, trigger: { when: v.when, paths: v.paths, how: v.how, paused: v.paused, ...(v.when === 'tag' ? { tags: v.tags?.trim() ?? '' } : { branch: v.branch?.trim() ?? '' }) } });
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-2">{app.envs.length > 1 && <EnvPicker app={app} value={env.name} onChange={(x) => set({ env: x }, { replace: true })} />}<EnvMark env={env} /></div>
      {now?.problem && <div className="mb-4"><ReleaseFault fault={now.problem} app={app} env={env.name} act={host(now.problem.code)} /></div>}
      {env.frozen && <div className="mb-4"><Notice tone="warning" title={t('freeze.title')} action={may ? { label: t('freeze.end'), run: () => thaw.run({ app: app.id, env: env.name, frozen: false }) } : undefined}>{frozenWhy(t, env.frozen.why)}</Notice></div>}
      <Section title={t('trigger.title')} description={t('trigger.body')}>
        {!now && !open ? <><p className="mb-3">{t('trigger.none')}</p>{may && <Button onClick={() => setOpen(true)}>{t('trigger.add')}</Button>}</> : now && !open ? (
          <div className="flex flex-col gap-3">
            <p>{t(`trigger.words.${now.when}`, { branch: display(now.branch ?? ''), tags: display(now.tags || '*') })} {now.paths.length > 0 && t('trigger.words.paths', { list: format.list(now.paths.map(display)) })}</p>
            {may && <Switch label={t('trigger.on')} hint={t('trigger.onHint')} checked={!now.paused} onChange={(on) => void pause.run({ app: app.id, env: env.name, paused: !on })} />}
            {now.paused && !may && <State tone="off">{t('trigger.paused')}</State>}
            <KeyValue items={[
              { label: t('trigger.how'), value: t(`trigger.${now.how}`) },
              { label: t('trigger.seen'), value: now.seenAt ? <Time at={now.seenAt} /> : t('trigger.never') },
              ...(now.last ? [{ label: t('trigger.last'), value: <span className="font-mono">{display(now.last.slice(0, 12))}</span> }] : []),
              { label: t('host.title'), value: app.host ? t(app.host.user ? 'host.as' : 'host.is', { host: display(app.host.name || app.host.kind), user: display(app.host.user ?? '') }) : t('host.none') },
            ]} />
            {may && <div className="flex flex-wrap gap-2"><Button onClick={() => setOpen(true)}>{t('trigger.change')}</Button><Button busy={test.busy} onClick={() => test.run({ app: app.id, env: env.name })}>{t('trigger.test')}</Button><Button onClick={() => setAccess(true)}>{t('host.set')}</Button></div>}
            {test.fault && <ReleaseFault fault={test.fault} app={app} env={env.name} act={host(test.fault.code)} />}
            {tried && <Notice tone={tried.host.can || !app.host ? 'success' : 'warning'} title={t(!app.host ? 'trigger.reads' : tried.host.can ? 'trigger.works' : 'trigger.noAccess', { host: display(tried.host.name || tried.host.kind || '') })}>{t(tried.asks ? 'trigger.testAsks' : 'trigger.testReached')}</Notice>}
          </div>
        ) : (
          <Form submit={t('trigger.save')} busy={save.busy} onCancel={() => setOpen(false)} onSubmit={send}>
            <Field label={t('trigger.when')} required><Choice<Trigger['when']> label={t('trigger.when')} value={v.when} onChange={(when) => setV({ ...v, when })} options={(['checks', 'push', 'tag'] as const).map((value) => ({ value, label: t(`trigger.${value}`), hint: t(`trigger.${value}Hint`) }))} /></Field>
            {v.when === 'tag' ? <Field label={t('trigger.tags')} hint={t('trigger.tagsHint')}><TextInput mono value={v.tags ?? ''} onChange={(tags) => setV({ ...v, tags })} /></Field>
              : <Field label={t('trigger.branch')} required check={() => (/[\s~^:?*[\\]|\.\.|^-/.test(v.branch ?? '') ? t('trigger.branchWrong') : null)}><TextInput mono value={v.branch ?? ''} onChange={(branch) => setV({ ...v, branch })} /></Field>}
            <ListField label={t('trigger.paths')} hint={t('trigger.pathsHint')} value={v.paths} onChange={(paths) => setV({ ...v, paths })} check={(l) => (l.every(below) ? null : t('plan.folderWrong'))} />
            <Field label={t('trigger.how')} required><Choice<Trigger['how']> label={t('trigger.how')} value={v.how} onChange={(how) => setV({ ...v, how })} options={(['message', 'ask'] as const).map((value) => ({ value, label: t(`trigger.${value}`), hint: t(`trigger.${value}Hint`) }))} /></Field>
            {env.values === 'production' && v.when === 'push' && <Notice tone="warning">{t('trigger.straight')}</Notice>}
            {save.fault && <ReleaseFault fault={save.fault} app={app} env={env.name} act={host(save.fault.code)} />}
          </Form>
        )}
      </Section>
      {!!now?.refused && (
        <Section title={t('trigger.refused', { count: now.refused })} description={t('trigger.refusedBody')}>
          {now.refusals?.length ? <List label={t('trigger.refused', { count: now.refused })} items={now.refusals} itemKey={(r) => r.at} render={(r) => <span className="flex flex-wrap gap-2"><State tone="warning">{t(`refusal.${r.why}`)}</State><Time at={r.at} as="dateTime" /></span>} /> : null}
        </Section>
      )}
      {access && <HostAccess app={app} onClose={() => setAccess(false)} />}
      {once && <Once {...once} onClose={() => setOnce(undefined)} />}
    </>
  );
}

/** The secret of the message address is shown this one time. */
function Once({ address, secret, onClose }: { address?: string; secret?: string; onClose: () => void }) {
  const t = useT('dep');
  const [kept, setKept] = useState(!secret);
  return (
    <Dialog open sticky onClose={onClose} title={t('once.title')} description={t('once.body')} footer={<Button variant="primary" disabledReason={kept ? undefined : t('once.first')} onClick={onClose}>{t('once.done')}</Button>}>
      <div className="flex flex-col gap-3">
        {[['address', address], ['secret', secret]].map(([k, text]) => text && (
          <div key={k}><p className="font-semibold">{t(`once.${k!}`)}</p><p className="flex items-center gap-1 rounded-sm bg-sunken p-2"><span className="min-w-0 flex-1 font-mono text-small [overflow-wrap:anywhere]">{text}</span><CopyButton text={text} label={t(`once.copy.${k!}`)} /></p></div>
        ))}
        {secret && <Checkbox label={t('once.kept')} checked={kept} onChange={setKept} />}
      </div>
    </Dialog>
  );
}
