import { useState } from 'react';
import { useT } from '@/i18n';
import { saveText, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Code, CodeBlock, Dialog, Disclosure, Field, Form, List, Notice, Page, SearchInput, Segmented, Select, State, TextArea, TextInput, Time, View } from '@/ui';
import { networks } from './nets.ts';
import { newPair, type Pair } from './newkey.ts';
import type { Gone, HostKey, Key, KeyIn, Keys as K } from './types.ts';

const after = ['security.keys.list', 'security.changes', 'security.ssh.get'];
const YEAR = 365 * 86_400_000;
const label = (k: Key) => k.owner || k.places.find((p) => p.comment)?.comment || k.fingerprint;
/** Without an owner first, they are the interesting ones. */
const rank = (k: Key) => (k.refused ? 9 : k.gone ? 0 : !k.owner ? 1 : k.weak ? 2 : 3);

/** All keys for all accounts, with their owners (SEC-05). */
export function Keys() {
  const t = useT('sec');
  const { params, setParams } = useWindow();
  const may = useCan('security.keys');
  const state = useWish<K>('security.keys.list', {}, { on: ['ssh.*', 'person.*', 'protection.reverted'], keep: true });
  const [find, setFind] = useState('');
  const [name, setName] = useState<Key>();
  const [drop, setDrop] = useState<Key>();
  const add = !!params.addKey || !!params.account;
  const fits = (k: Key) => [k.owner, k.fingerprint, k.kind, ...k.places.flatMap((p) => [p.account, p.comment])].some((x) => x.toLowerCase().includes(find.toLowerCase()));
  return (
    <Page>
      <View state={state} isEmpty={(d) => !d.keys.length && !d.gone.length && !add} partial={state.data?.unread.length ? { missing: t('keys.unread', { list: state.data.unread.join(', ') }) } : null}
        empty={{ title: t('keys.none'), body: t('keys.noneWhat'), action: may ? { label: t('keys.add'), run: () => setParams({ addKey: true }) } : undefined }}>
        {(d) => {
          const all = [...d.keys].sort((a, b) => rank(a) - rank(b) || label(a).localeCompare(label(b)));
          const found = all.filter(fits);
          const unknown = d.keys.filter((k) => !k.owner && !k.refused).length;
          return (
            <div className="flex max-w-4xl flex-col gap-4 p-(--pad)">
              {d.keysFrom && <Notice tone="info" title={t('ssh.keysFrom')}>{d.keysFrom}</Notice>}
              {unknown > 0 && <Notice tone="warning" title={t('keys.unknown', { count: unknown })}>{t('keys.unknownWhat')}</Notice>}
              <div className="flex flex-wrap items-center gap-2">
                <div className="min-w-0 flex-1 basis-48"><SearchInput label={t('keys.search')} value={find} onChange={setFind} /></div>
                {may && <Button variant="primary" onClick={() => setParams({ addKey: true })}>{t('keys.add')}</Button>}
              </div>
              {found.length === 0 && find ? <p role="status">{t('keys.nothing', { text: find })}</p> : (
                <List label={t('section.keys')} items={found.slice(0, 200)} itemKey={(k) => k.fingerprint} render={(k) => <Line k={k} since={d.since} onName={may ? () => setName(k) : undefined} onDrop={may && !k.refused ? () => setDrop(k) : undefined} />} />
              )}
              {found.length > 200 && <p className="text-soft">{t('keys.more', { count: found.length - 200 })}</p>}
              <Back gone={d.gone} may={may} />
              {add && may && <AddKey d={d} account={typeof params.account === 'string' ? params.account : undefined} onClose={() => setParams({ addKey: undefined, account: undefined }, { replace: true })} />}
              {name && <Owner d={d} k={name} onClose={() => setName(undefined)} />}
              {drop && <Remove k={drop} onClose={() => setDrop(undefined)} />}
            </div>
          );
        }}
      </View>
    </Page>
  );
}

function Line({ k, since, onName, onDrop }: { k: Key; since: string; onName?: () => void; onDrop?: () => void }) {
  const t = useT('sec');
  const last = k.uses[0];
  const other = k.places.find((p) => p.by)?.by;
  return (
    <div className="flex flex-wrap items-start justify-between gap-2">
      <div className="min-w-0 flex-1 basis-64">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-semibold [overflow-wrap:anywhere]">{k.owner || t('keys.noOwner')}</span>
          {k.refused && <State tone="off">{t('keys.refused')}</State>}
          {k.gone && <State tone="danger">{t('keys.gone')}</State>}
          {k.weak && <State tone="warning">{t('keys.weak')}</State>}
          {k.authority && <Badge>{t('keys.authority')}</Badge>}
          {k.since && Date.now() - Date.parse(k.since) > YEAR && <Badge>{t('keys.old')}</Badge>}
        </div>
        <ul className="text-small">{k.places.map((p) => (
          <li key={`${p.file}:${p.line}`}>{t('keys.place', { account: p.account })}{p.comment && !k.owner && <span className="text-soft"> {t('keys.comment', { text: p.comment })}</span>}{p.options.length > 0 && <span className="text-soft"> {t('keys.limited')}</span>}{p.over && <span className="text-soft"> {t('keys.over')}</span>}</li>
        ))}</ul>
        <p className="text-small text-soft">{last ? <>{t('keys.last', { from: last.from, account: last.account })} <Time at={last.last} /></> : <>{t('keys.unused')} <Time at={since} as="date" /></>}</p>
        {other && <p className="text-small">{t('keys.other', { name: other })}</p>}
        <p className="text-small text-soft"><Code>{k.fingerprint}</Code> {k.kind} {k.bits}</p>
      </div>
      <div className="flex flex-wrap gap-2">
        {onName && <Button small onClick={onName}>{t(k.owner ? 'keys.rename' : 'keys.name')}</Button>}
        {onDrop && <Button small onClick={onDrop} aria-label={t('keys.removeOf', { name: label(k) })}>{t('keys.remove')}</Button>}
      </div>
    </div>
  );
}

/** A person of NOVA, or the name of a machine or of somebody else. */
function OwnerField({ d, person, owner, set }: { d: K; person: string; owner: string; set: (person: string, owner: string) => void }) {
  const t = useT('sec');
  return (
    <>
      <Field label={t('keys.owner')} hint={t('keys.ownerHint')}><Select value={person} onChange={(v) => set(v, owner)} options={[...d.people.map((p) => ({ value: p.id, label: p.name })), { value: '', label: t('keys.someone') }]} /></Field>
      {!person && <Field label={t('keys.ownerName')} hint={t('keys.ownerNameHint')} required check={() => (owner.trim() ? null : t('keys.ownerNeeded'))}><TextInput value={owner} onChange={(v) => set('', v)} maxLength={80} /></Field>}
    </>
  );
}

function Owner({ d, k, onClose }: { d: K; k: Key; onClose: () => void }) {
  const t = useT('sec');
  const [who, setWho] = useState({ person: k.person ?? '', owner: k.person ? '' : k.owner });
  const go = useAction<{ fingerprint: string; person: string; owner: string }>('security.keys.owner', { faults: 'inline', done: () => t('keys.named'), invalidate: after, onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('keys.nameTitle')} description={<Code>{k.fingerprint}</Code>} size="small">
      <Form submit={t('keys.nameGo')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ fingerprint: k.fingerprint, ...who })}>
        <OwnerField d={d} {...who} set={(person, owner) => setWho({ person, owner })} />
      </Form>
    </Dialog>
  );
}

function Remove({ k, onClose }: { k: Key; onClose: () => void }) {
  const t = useT('sec');
  const accounts = [...new Set(k.places.filter((p) => p.own).map((p) => p.account))];
  const [account, setAccount] = useState(k.removable ? accounts[0]! : '');
  const go = useAction<{ fingerprint: string; account: string }>('security.keys.remove', {
    faults: 'inline', done: () => t('keys.removed'), invalidate: after, onDone: onClose, ask: () => ({ title: t('keys.removeAsk', { name: label(k) }), body: t('keys.removeBody'), verb: t('keys.remove'), keep: t('ask.keep') }),
  });
  const last = k.uses[0];
  return (
    <Dialog open onClose={onClose} title={t('keys.removeTitle', { name: label(k) })}>
      <Form submit={t('keys.remove')} danger busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ fingerprint: k.fingerprint, account })}>
        {last ? <Notice tone="warning" title={t('keys.usedLast', { from: last.from, account: last.account })}><Time at={last.last} as="dateTime" /></Notice> : <p>{t('keys.neverUsed')}</p>}
        <Field label={t('keys.where')}>
          <Select value={account} onChange={setAccount} options={[...(k.removable ? accounts.map((a) => ({ value: a, label: t('keys.fromAccount', { account: a }) })) : []), { value: '', label: t('keys.everywhere') }]} />
        </Field>
        {!account && <p className="text-small text-soft">{t('keys.everywhereWhat')}</p>}
      </Form>
    </Dialog>
  );
}

function Back({ gone, may }: { gone: Gone[]; may: boolean }) {
  const t = useT('sec');
  const go = useAction<{ id: string }>('security.keys.back', { done: () => t('keys.backDone'), invalidate: after, ask: () => ({ title: t('keys.backAsk'), body: t('keys.backBody'), verb: t('keys.back'), keep: t('ask.keep'), danger: false }) });
  if (!gone.length) return null;
  return (
    <Disclosure title={t('keys.goneTitle', { count: gone.length })}>
      <List label={t('keys.goneName')} items={gone} itemKey={(g) => g.id} render={(g) => (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0 flex-1 basis-64"><span className="font-semibold">{g.owner || g.fingerprint}</span> <span className="text-small text-soft">{t(`keys.way.${g.way}`, { name: g.by, list: g.accounts.join(', ') })} <Time at={g.at} /></span></div>
          {may && <Button small busy={go.busy} onClick={() => go.run({ id: g.id })}>{t('keys.back')}</Button>}
        </div>
      )} />
    </Disclosure>
  );
}

const ends = { '': 0, '1d': 1, '7d': 7, '30d': 30, '365d': 365 };

function AddKey({ d, account: first, onClose }: { d: K; account?: string; onClose: () => void }) {
  const t = useT('sec');
  const [way, setWay] = useState<'paste' | 'host' | 'make'>('paste');
  const [key, setKey] = useState('');
  const [pair, setPair] = useState<Pair>();
  const [saved, setSaved] = useState(false);
  const [cannot, setCannot] = useState(false);
  const [host, setHost] = useState('github');
  const [user, setUser] = useState('');
  const [found, setFound] = useState<HostKey[]>();
  const [account, setAccount] = useState(first ?? (d.accounts.includes(d.account) ? d.account : d.accounts[0] ?? ''));
  const mine = d.people.find((p) => p.account === d.account);
  const [who, setWho] = useState({ person: mine?.id ?? '', owner: '' });
  const [from, setFrom] = useState('');
  const [end, setEnd] = useState<keyof typeof ends>('');
  const [tunnel, setTunnel] = useState(false);
  const nets = networks(from);
  const fetch = useAction<{ host: string; user: string }, HostKey[]>('security.keys.fetch', { faults: 'inline', onDone: (l) => { setFound(l); setKey(l[0]?.key ?? ''); } });
  const go = useAction<KeyIn>('security.keys.add', {
    faults: 'inline', done: () => t('keys.added', { account }), invalidate: after, onDone: onClose, ask: (x) => ({ title: t('keys.addAsk', { account: x.account }), body: t('keys.addBody'), verb: t('keys.add'), keep: t('ask.keep') }),
  });
  const turn = (w: typeof way) => { setWay(w); setKey(''); setFound(undefined); setPair(undefined); setSaved(false); };
  const make = async () => {
    const p = await newPair('nova');
    setCannot(!p);
    if (p) { setPair(p); setKey(p.publicKey); }
  };
  const wrong = () => (/PRIVATE KEY/.test(key) ? t('keys.private') : /^(ssh-|ecdsa-|sk-)\S+ \S+/.test(key.trim()) ? null : t('keys.keyWrong'));
  return (
    <Dialog open onClose={onClose} title={t('keys.add')} sticky>
      <Form submit={t('keys.add')} busy={go.busy} fault={go.fault} onCancel={onClose} disabledReason={way === 'make' && pair && !saved ? t('keys.saveFirst') : !key && way !== 'paste' ? t('keys.noKeyYet') : undefined}
        onSubmit={() => go.run({ account, key: key.trim(), ...who, from: nets.list, tunnel, ...(ends[end] ? { until: new Date(Date.now() + ends[end] * 86_400_000).toISOString() } : {}) })}>
        <Segmented label={t('keys.from')} value={way} onChange={turn} options={(['paste', 'host', 'make'] as const).map((v) => ({ value: v, label: t(`keys.by.${v}`) }))} />
        {way === 'paste' && <Field label={t('keys.key')} hint={t('keys.keyHint')} required check={wrong}><TextArea value={key} onChange={setKey} rows={3} mono /></Field>}
        {way === 'host' && (
          <>
            <div className="flex flex-wrap items-end gap-2">
              <Field label={t('keys.host')}><Select value={host} onChange={setHost} options={[{ value: 'github', label: 'GitHub' }, { value: 'gitlab', label: 'GitLab' }, { value: 'codeberg', label: 'Codeberg' }]} /></Field>
              <Field label={t('keys.user')}><TextInput value={user} onChange={setUser} mono /></Field>
              <Button busy={fetch.busy} disabledReason={user.trim() ? undefined : t('keys.userNeeded')} onClick={() => fetch.run({ host, user: user.trim() })}>{t('keys.fetch')}</Button>
            </div>
            {fetch.fault && <Notice tone="danger" title={fetch.fault.message}>{fetch.fault.next}</Notice>}
            {found && (found.length ? <Field label={t('keys.which')} hint={t('keys.whichHint')}><Select value={key} onChange={setKey} options={found.map((k) => ({ value: k.key, label: k.fingerprint, hint: k.kind }))} /></Field> : <p role="status">{t('keys.hostNone')}</p>)}
          </>
        )}
        {way === 'make' && !pair && <div><p className="mb-2">{t('keys.makeWhat')}</p><Button onClick={make}>{t('keys.make')}</Button></div>}
        {way === 'make' && cannot && <Notice tone="warning" title={t('keys.cannot')}><p>{t('keys.cannotNext')}</p><CodeBlock label={t('out.command')} text="ssh-keygen -t ed25519" /></Notice>}
        {way === 'make' && pair && <Notice tone="warning" title={t('keys.secretOnce')}><p>{t('keys.secretWhat')}</p><Button small onClick={() => { saveText('nova_ed25519', pair.privateKey); setSaved(true); }}>{t('keys.save')}</Button></Notice>}
        <Field label={t('keys.account')}><Select value={account} onChange={setAccount} options={d.accounts.map((a) => ({ value: a, label: a }))} /></Field>
        <OwnerField d={d} {...who} set={(person, owner) => setWho({ person, owner })} />
        <Disclosure title={t('keys.limits')}>
          <div className="flex flex-col gap-4">
            <p className="text-small text-soft">{t('keys.limitsWhat')}</p>
            <Field label={t('keys.only')} hint={t('door.fromHint')} check={() => (nets.wrong ? t('net.wrong', { text: nets.wrong }) : null)}><TextArea value={from} onChange={setFrom} rows={2} mono /></Field>
            <Field label={t('keys.end')}><Select<keyof typeof ends> value={end} onChange={setEnd} options={(Object.keys(ends) as (keyof typeof ends)[]).map((v) => ({ value: v, label: v ? t('keys.days', { count: ends[v] }) : t('time.none') }))} /></Field>
            <Checkbox checked={tunnel} onChange={setTunnel} label={t('keys.tunnel')} hint={t('keys.tunnelHint')} />
          </div>
        </Disclosure>
      </Form>
    </Dialog>
  );
}
