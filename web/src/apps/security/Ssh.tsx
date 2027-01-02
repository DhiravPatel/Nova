import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useCan, useWindow, useWish, type Fault } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Dialog, Disclosure, Empty, FaultNotice, Field, Form, KeyValue, List, Notice, Page, Section, State, TextArea, Time, View } from '@/ui';
import { networks, short } from './nets.ts';
import type { Change, Choice as C, Ssh as S, SshPlan } from './types.ts';

/** The main entrance of the server (SEC-04). */
export function Ssh() {
  const t = useT('sec');
  const { setParams } = useWindow();
  const may = useCan('security.ssh');
  const state = useWish<S>('security.ssh.get', {}, { on: ['ssh.*', 'protection.reverted'], keep: true });
  const [edit, setEdit] = useState(false);
  return (
    <Page>
      <View state={state}>
        {(s) => !s.present ? <Empty title={t('ssh.none')} body={t('ssh.noneWhat')} /> : (
          <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
            <p className="text-read">{t('ssh.what')}</p>
            {s.steps && <Notice tone="warning" title={t('ssh.steps')}>{t('ssh.stepsWhat')}</Notice>}
            {s.keysFrom && <Notice tone="info" title={t('ssh.keysFrom')}>{s.keysFrom}</Notice>}
            {s.agents.length > 0 && <Notice tone="info" title={t('ssh.agents', { list: s.agents.join(', ') })}>{t('ssh.agentsWhat')}</Notice>}
            <Section title={t('ssh.now')} actions={may && !s.steps && <Button variant="primary" onClick={() => setEdit(true)}>{t('ssh.change')}</Button>}>
              <KeyValue items={[
                { label: t('ssh.passwords'), value: <State tone={s.passwords === 'refuse' ? 'success' : 'warning'}>{t(`passwords.${s.passwords}`)}</State> },
                { label: t('ssh.root'), value: <State tone={s.root === 'refuse' ? 'success' : s.root === 'key' ? 'info' : 'warning'}>{t(`root.${s.root}`)}</State> },
                { label: t('ssh.methods'), value: <State tone={s.methods === 'modern' ? 'success' : 'info'}>{t(`methods.${s.methods}`)}</State> },
                { label: t('ssh.port'), value: <span>{s.ports.join(', ')} <span className="text-small text-soft">{t('ssh.portWhat')}</span></span> },
              ]} />
            </Section>
            <Section title={t('ssh.accounts')} description={<>{t('ssh.accountsWhat')} <Time at={s.since} as="date" /></>}>
              <List label={t('ssh.accounts')} items={s.accounts} itemKey={(a) => a.name} render={(a) => (
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="min-w-0 flex-1 basis-56">
                    <div className="flex flex-wrap items-center gap-2"><span className="font-semibold">{a.name}</span>{a.full && <Badge>{t('ssh.full')}</Badge>}{!a.mayEnter && <Badge>{t('ssh.shut')}</Badge>}</div>
                    <p className="text-small text-soft">
                      {t('ssh.keys', { count: a.keys })}{' · '}{a.byKey ? <>{t('ssh.byKey')} <Time at={a.byKey} /></> : t('ssh.noKeyUse')}{a.byWord && <>{' · '}{t('ssh.byWord')} <Time at={a.byWord} /></>}
                    </p>
                  </div>
                  {a.keys === 0 && a.secret && <State tone="warning">{t('ssh.onlyWord')}</State>}
                </div>
              )} />
              <div className="mt-2"><Button small onClick={() => setParams({ section: 'keys' })}>{t('ssh.toKeys')}</Button></div>
            </Section>
            {s.files.length > 0 && (
              <Disclosure title={t('ssh.files', { count: s.files.length })}>
                <List label={t('ssh.filesName')} items={s.files} itemKey={(f) => f.path} render={(f) => <div><span className="font-mono text-small [overflow-wrap:anywhere]">{f.path}</span>{f.by && ` – ${f.by}`}<p className="text-small text-soft">{f.sets.join(', ')}</p></div>} />
              </Disclosure>
            )}
            {edit && <SshDialog s={s} onClose={() => setEdit(false)} />}
          </div>
        )}
      </View>
    </Page>
  );
}

function SshDialog({ s, onClose }: { s: S; onClose: () => void }) {
  const t = useT('sec');
  const { setParams } = useWindow();
  const proven = s.accounts.some((a) => a.keys > 0);
  const [passwords, setPasswords] = useState<C['passwords']>(proven ? 'refuse' : 'allow');
  const [root, setRoot] = useState<C['root']>('refuse');
  const [methods, setMethods] = useState<C['methods']>('modern');
  const [except, setExcept] = useState<string[]>(s.own?.except ?? []);
  const [from, setFrom] = useState((s.own?.rootFrom ?? []).map(short).join('\n'));
  const nets = networks(from);
  const input: C = { passwords, root, methods, except: passwords === 'refuse' ? except : [], rootFrom: root === 'refuse' ? nets.list : [] };
  const plan = useWish<SshPlan>('security.ssh.plan', input, { enabled: !nets.wrong, keep: true });
  const go = useAction<C, Change>('security.ssh.set', {
    faults: 'inline', invalidate: ['security.ssh.get', 'security.changes'], onDone: onClose, ask: () => ({ title: t('ssh.ask'), body: t('ssh.askBody'), verb: t('ssh.go'), keep: t('ask.keep') }),
  });
  const p = plan.data;
  const open = (p?.noKey ?? []).filter((a) => !except.includes(a));
  const block = !p ? undefined : open.length > 0 && passwords === 'refuse' ? t('ssh.noKeyFirst') : p.ways.length === 0 ? t('ssh.noWay') : undefined;
  return (
    <Dialog open onClose={onClose} title={t('ssh.change')} description={t('ssh.changeWhat')}>
      <Form submit={t('ssh.go')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run(input)} disabledReason={block}>
        <Field label={t('ssh.passwords')} required><Choice label={t('ssh.passwords')} value={passwords} onChange={setPasswords} options={(['refuse', 'allow'] as const).map((v) => ({ value: v, label: t(`passwords.${v}`), hint: t(`passwords.${v}Hint`) }))} /></Field>
        {passwords === 'refuse' && [...new Set([...(p?.noKey ?? []), ...except])].map((a) => (
          <Notice key={a} tone={except.includes(a) ? 'info' : 'warning'} title={t('ssh.noKey', { name: a })}>
            <Checkbox checked={except.includes(a)} onChange={(v) => setExcept((l) => (v ? [...l, a] : l.filter((x) => x !== a)))} label={t('ssh.except', { name: a })} />
            <Button small onClick={() => setParams({ section: 'keys', account: a })}>{t('ssh.giveKey', { name: a })}</Button>
          </Notice>
        ))}
        {passwords === 'refuse' && !!p?.silent.length && <p className="text-small text-soft">{t('ssh.silent', { list: p.silent.join(', ') })}</p>}
        <Field label={t('ssh.root')} required><Choice label={t('ssh.root')} value={root} onChange={setRoot} options={(['refuse', 'key', 'allow'] as const).map((v) => ({ value: v, label: t(`root.${v}`), hint: t(`root.${v}Hint`) }))} /></Field>
        {root === 'refuse' && p?.rootUsed && <Notice tone="warning" title={t('ssh.rootUsed')}>{t('ssh.rootUsedWhat')}</Notice>}
        {root === 'refuse' && <Field label={t('ssh.rootFrom')} hint={t('ssh.rootFromHint')} check={() => (nets.wrong ? t('net.wrong', { text: nets.wrong }) : null)}><TextArea value={from} onChange={setFrom} rows={2} mono /></Field>}
        <Field label={t('ssh.methods')} required><Choice label={t('ssh.methods')} value={methods} onChange={setMethods} options={(['modern', 'compatible'] as const).map((v) => ({ value: v, label: t(`methods.${v}`), hint: t(`methods.${v}Hint`) }))} /></Field>
        {p && p.ways.length > 0 && <p role="status">{t('ssh.ways', { list: p.ways.join(', ') })}</p>}
        {p && p.ways.length === 0 && <Notice tone="danger" title={t('ssh.noWay')}>{t('ssh.noWayWhat')}</Notice>}
        {!!p?.overruled.length && <Notice tone="warning" title={t('ssh.overruled', { list: p.overruled.join(', ') })}>{t('ssh.overruledWhat')}</Notice>}
        {plan.fault && <FaultNotice fault={plan.fault} />}
        <WayIn />
      </Form>
    </Dialog>
  );
}

/** The way through the provider, if SSH should fail (CLD-10). Nothing is said if it is prepared and tried. */
function WayIn() {
  const t = useT('sec');
  const may = useCan('cloud.read');
  const { data } = useWish<{ problem?: Fault; due: boolean }>('cloud.rescue.get', {}, { enabled: may });
  if (!data || (!data.problem && !data.due)) return null;
  return <Notice tone="info" title={t(data.problem ? 'ssh.rescueMissing' : 'ssh.rescueUntried')} action={{ label: t('ssh.rescue'), run: () => openApp('cloud', { tab: 'rescue' }) }}>{data.problem?.message ?? t('ssh.rescueWhat')}</Notice>;
}
