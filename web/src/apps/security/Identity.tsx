import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useCan, useWish } from '@/sdk';
import { Button, Checkbox, Choice, Combobox, Dialog, Empty, Field, Form, KeyValue, List, Notice, Page, Section, State, TextInput, Time, View } from '@/ui';
import { word } from './shared.tsx';
import type { Identity as I, IdentityIn } from './types.ts';

const get = 'security.identity.get';

/** Who may ask the cloud for the keys of this machine (SEC-17). */
export function Identity() {
  const t = useT('sec');
  const may = useCan('security.harden');
  const state = useWish<I>(get, {}, { keep: true, everyMs: 60_000 });
  const [edit, setEdit] = useState(false);
  const newer = useAction('security.identity.newer', { invalidate: [get, 'cloud.get'], done: () => t('ident.newerDone'), ask: () => ({ title: t('ident.newerAsk'), body: t('ident.newerBody'), verb: t('ident.newer'), keep: t('ident.keep') }) });
  return (
    <Page>
      <View state={state}>
        {(i) => i.state === 'elsewhere' || i.state === 'none' ? <Empty title={t(`ident.state.${i.state}`)} body={t(`ident.stateWhat.${i.state}`)} /> : (
          <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
            <p className="text-read">{t('ident.what')}</p>
            {i.state === 'unknown' && <Notice tone="warning" title={t('ident.state.unknown')} action={{ label: t('ident.cloud'), run: () => openApp('cloud') }}>{t('ident.stateWhat.unknown')}</Notice>}
            {!i.usable && <Notice tone="warning" title={t('wall.noNft')}>{t('wall.noNftNext')}</Notice>}
            {i.choice && !i.active && i.usable && <Notice tone="danger" title={t('ident.inactive')}>{t('ident.inactiveWhat')}</Notice>}
            {i.secrets.length > 0 && <Notice tone="danger" title={t('ident.secrets')}>{t('ident.secretsWhat', { kinds: i.secrets.map((k) => word(t, 'kind', k)).join(', ') })}</Notice>}
            <Section title={t('ident.now')} actions={may && i.usable && <Button variant="primary" onClick={() => setEdit(true)}>{t('ident.change')}</Button>}>
              <KeyValue items={[
                { label: t('ident.allowed'), value: i.choice && i.active ? <State tone={i.choice.allow === 'all' ? 'warning' : 'success'}>{t(`ident.allow.${i.choice.allow}`)}{i.choice.allow === 'chosen' && `: ${[...i.choice.accounts, ...(i.choice.containers ? [t('ident.containers')] : [])].join(', ')}`}</State> : <State tone="warning">{t('ident.open')}</State> },
                { label: t('ident.role'), value: i.role || t('ident.roleUnknown') },
                { label: t('ident.older'), value: <State tone={i.older === 'no' ? 'success' : i.older === 'yes' ? 'warning' : 'neutral'}>{t(`ident.olderIs.${i.older}`)}</State> },
                ...(i.choice ? [{ label: t('ident.by'), value: <>{i.choice.by} <Time at={i.choice.at} /></> }] : []),
              ]} />
            </Section>
            {i.older === 'yes' && <Notice tone="warning" title={t('ident.olderTitle')} action={may ? { label: t('ident.newer'), run: () => void newer.run({}) } : undefined}>{t('ident.olderWhat')}</Notice>}
            {i.wide.length > 0 && <Notice tone="warning" title={t('ident.wide')}><p>{t('ident.wideWhat')}</p><ul>{i.wide.map((w) => <li key={w} className="font-mono text-small [overflow-wrap:anywhere]">{w}</li>)}</ul></Notice>}
            <Section title={t('ident.askers')} description={t('ident.askersWhat')}>
              {i.askers.length === 0 ? <p className="text-soft">{i.choice ? t('ident.askersNone') : t('ident.askersFirst')}</p> : (
                <List label={t('ident.askers')} items={i.askers} itemKey={(a) => a.account || a.address || ''} render={(a) => (
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0 flex-1 basis-56"><span className="font-semibold [overflow-wrap:anywhere]">{a.account || t('ident.container', { address: a.address ?? '' })}</span><p className="text-small text-soft">{t('ident.since')} <Time at={a.since} as="date" /></p></div>
                    <State tone={a.allowed ? 'info' : 'success'}>{t(a.always ? 'ident.always' : a.allowed ? 'ident.may' : 'ident.mayNot')}</State>
                  </div>
                )} />
              )}
            </Section>
            <p className="text-small text-soft">{t('ident.limit')}</p>
            {edit && <Change i={i} onClose={() => setEdit(false)} />}
          </div>
        )}
      </View>
    </Page>
  );
}

function Change({ i, onClose }: { i: I; onClose: () => void }) {
  const t = useT('sec');
  const [allow, setAllow] = useState<IdentityIn['allow']>(i.choice?.allow ?? 'chosen');
  // Whoever has used it is suggested.
  const [accounts, setAccounts] = useState(i.choice?.accounts ?? i.askers.filter((a) => a.account && !a.always).map((a) => a.account!));
  const [containers, setContainers] = useState(i.choice?.containers ?? i.askers.some((a) => a.address));
  const [known, setKnown] = useState<string[]>([]);
  const [add, setAdd] = useState('');
  const [reason, setReason] = useState('');
  const go = useAction<IdentityIn>('security.identity.set', {
    faults: 'inline', invalidate: [get, 'security.score.get'], onDone: onClose, done: () => t('ident.done'),
    ask: () => ({ title: t(`ident.ask.${allow}`), body: t('ident.askBody'), verb: t('ident.go'), keep: t('ident.keep') }),
  });
  const chosen = allow === 'chosen';
  const needs = go.fault?.code === 'SEC-17-E1' ? String(go.fault.data?.who ?? '') : '';
  const inContainer = !!go.fault?.data?.container;
  const allowIt = () => { setAllow('chosen'); if (inContainer) setContainers(true); else setAccounts((l) => [...new Set([...l, needs])]); go.clear(); };
  return (
    <Dialog open onClose={onClose} title={t('ident.change')} description={t('ident.changeWhat')}>
      <Form submit={t('ident.go')} busy={go.busy} fault={needs ? null : go.fault} onCancel={onClose}
        disabledReason={chosen && !accounts.length && !containers ? t('ident.chooseOne') : undefined}
        onSubmit={() => go.run({ allow, accounts: chosen ? accounts : [], containers: chosen && containers, known, reason: reason.trim() })}>
        <Choice<IdentityIn['allow']> label={t('ident.allowed')} value={allow} onChange={setAllow} options={(['nobody', 'chosen', 'all'] as const).map((v) => ({ value: v, label: t(`ident.allow.${v}`), hint: t(`ident.allowWhat.${v}`) }))} />
        {chosen && (
          <>
            {accounts.length > 0 && <ul aria-label={t('ident.accounts')}>{accounts.map((a) => <li key={a} className="flex items-center justify-between gap-2 py-1"><span className="[overflow-wrap:anywhere]">{a}</span><Button small aria-label={t('ident.removeOf', { name: a })} onClick={() => setAccounts((l) => l.filter((x) => x !== a))}>{t('block.remove')}</Button></li>)}</ul>}
            <Field label={t('ident.add')} hint={t('ident.addHint')}><Combobox value={add} onChange={setAdd} options={i.accounts.filter((a) => !accounts.includes(a)).map((a) => ({ value: a, label: a }))} /></Field>
            <div><Button small disabledReason={i.accounts.includes(add) ? undefined : t('ident.addFirst')} onClick={() => { setAccounts((l) => [...new Set([...l, add])]); setAdd(''); }}>{t('ident.addGo')}</Button></div>
            <Checkbox label={t('ident.containers')} hint={t('ident.containersWhat')} checked={containers} onChange={setContainers} />
          </>
        )}
        <Field label={t('door.reason')}><TextInput value={reason} onChange={setReason} maxLength={200} /></Field>
        {needs && (
          <Notice tone="warning" title={go.fault!.message}>
            <p>{t('ident.needs')}</p>
            <div className="flex flex-wrap gap-2 pt-2"><Button small onClick={allowIt}>{t('ident.allowIt')}</Button><Button small onClick={() => { setKnown((l) => [...l, needs]); go.clear(); }}>{t('ident.shutIt')}</Button></div>
          </Notice>
        )}
        {known.length > 0 && <p className="text-small text-soft">{t('ident.shut', { list: known.join(', ') })}</p>}
      </Form>
    </Dialog>
  );
}
