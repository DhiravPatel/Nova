import { Plus } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, notify, openApp, useAction, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Dialog, FaultNotice, Field, FileButton, Form, KeyValue, Notice, Page, State, Table, TextArea, TextInput, Time, Toolbar, View, type Column } from '@/ui';
import { has, Trouble, useShop } from './shop.tsx';
import type { Key, Source, Sources as All } from './types.ts';

const print = (s: string) => s.replace(/(.{4})(?=.)/g, '$1 ');

/** PKG-08: where software comes from, and what each origin may do. */
export function Sources() {
  const t = useT('packages');
  const { stop } = useShop();
  const state = useWish<All>('packages.sources', {}, { on: ['package.*', 'update.*'] });
  const [one, setOne] = useState('');
  const [add, setAdd] = useState<{ from?: Source } | null>(null);
  const may = can('packages.sources');
  const danger = (s: Source) => s.on && s.warnings.some((w) => w !== 'not-used' && w !== 'not-encrypted');
  const columns: Column<Source>[] = [
    { id: 'name', header: t('source.name'), value: (s) => s.name, cell: (s) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{s.name}</span><span className="truncate font-mono text-small text-soft">{s.address}</span></span> },
    { id: 'state', header: t('source.state'), width: 250, value: (s) => (s.on ? s.warnings.map((w) => t(`warning.${w}`)).join(', ') : t('source.off')), cell: (s) => (
      !s.on ? <State tone="off">{t('source.off')}</State> : s.warnings.length ? <State tone={danger(s) ? 'danger' : 'warning'}>{t(`warning.${s.warnings[0]}`)}</State> : s.silent ? <State tone="warning">{t('source.silent')}</State> : <State tone="success">{t('source.fine')}</State>
    ) },
    { id: 'owner', header: t('source.owner'), width: 130, hideBelow: 620, value: (s) => t(s.nova ? 'source.nova' : s.own ? 'source.system' : 'source.other') },
    { id: 'used', header: t('source.used'), width: 110, align: 'end', hideBelow: 520, value: (s) => s.used },
  ];
  const s = state.data?.list.find((x) => x.id === one);
  return (
    <Page toolbar={<Toolbar label={t('tab.sources')}><Toolbar.Space />{may && <Button icon={Plus} disabledReason={stop} onClick={() => setAdd({})}>{t('source.add')}</Button>}</Toolbar>}>
      <div className="flex h-full min-h-0 flex-col">
        {!!state.data?.unsafe && <div className="shrink-0 p-(--pad)"><Notice tone="warning" title={t('source.unsafe', { count: state.data.unsafe })}>{t('source.unsafeBody')}</Notice></div>}
        <div className="min-h-0 flex-1">
          <View state={state} isEmpty={(d) => d.list.length === 0} empty={{ title: t('source.none'), body: t('source.noneBody') }}>
            {(d) => <Table label={t('tab.sources')} rows={d.list} rowKey={(x) => x.id} columns={columns} sortedByServer onOpen={(x) => setOne(x.id)} summary={t('source.count', { count: d.list.length })} />}
          </View>
        </div>
      </div>
      {s && <One s={s} may={may} stop={stop} onClose={() => setOne('')} onMirror={() => { setOne(''); setAdd({ from: s }); }} />}
      {add && state.data && <Add all={state.data} from={add.from} onClose={() => setAdd(null)} />}
    </Page>
  );
}

function One({ s, may, stop, onClose, onMirror }: { s: Source; may: boolean; stop?: string; onClose: () => void; onMirror: () => void }) {
  const t = useT('packages');
  const invalidate = 'packages.*';
  const off = useAction<{ id: string; name: string }>('packages.source-remove', {
    faults: 'inline', invalidate, done: () => t('source.removed', { name: s.name }), onDone: onClose,
    ask: () => ({ title: t('source.removeAsk', { name: s.name }), body: t('source.removeBody', { count: s.used }), verb: t('source.remove', { name: s.name }), keep: t('source.keep'), danger: true }),
  });
  const back = useAction<{ id: string; name: string }>('packages.source-restore', {
    faults: 'inline', invalidate, done: () => t('source.returned', { name: s.name }), onDone: onClose,
    ask: () => ({ title: t('source.backAsk', { name: s.name }), body: t('source.backBody'), verb: t('source.back', { name: s.name }), keep: t('source.leave') }),
  });
  const input = { id: s.id, name: s.name };
  const fault = off.fault ?? back.fault;
  return (
    <Dialog open size="large" onClose={onClose} title={s.name} footer={
      <>
        <Button onClick={onClose}>{t('close')}</Button>
        {may && s.on && !s.nova && s.keys.length > 0 && <Button disabledReason={stop} onClick={onMirror}>{t('mirror.go')}</Button>}
        {may && s.on && !s.own && !s.nova && <Button variant="danger" busy={off.busy} disabledReason={stop} onClick={() => void off.run(input)}>{t('source.remove', { name: s.name })}</Button>}
        {may && !s.on && <Button variant="primary" busy={back.busy} disabledReason={stop} onClick={() => void back.run(input)}>{t('source.back', { name: s.name })}</Button>}
      </>
    }>
      <div className="flex flex-col gap-4">
        {s.problem && <Trouble fault={s.problem}>{s.problem.code === 'PKG-08-E1' && <p>{t('source.newKey')}</p>}</Trouble>}
        {s.silent && <Notice tone="warning" title={t('source.silent')}>{t('silent.why', { why: s.silent })}</Notice>}
        {s.warnings.length > 0 && <ul className="list-disc pl-5">{s.warnings.map((w) => <li key={w}><span className="font-semibold">{t(`warning.${w}`)}.</span> {t(`warningWhy.${w}`)}</li>)}</ul>}
        <KeyValue items={[
          { label: t('source.address'), value: <span className="font-mono">{s.address}</span>, copy: s.address }, ...(s.suites.length ? [{ label: t('source.suites'), value: [...s.suites, ...s.parts].join(' ') }] : []),
          { label: t('source.may'), value: s.own ? t('source.mayOwn') : t(s.limited ? 'source.mayOnly' : 'source.mayAll') }, ...(s.only.length ? [{ label: t('source.first'), value: s.only.join(', ') }] : []),
          { label: t('source.used'), value: s.used ? t('source.usedBy', { count: s.used, names: s.names.join(', ') }) : t('source.unused') }, { label: t('source.file'), value: <span className="font-mono">{s.file}</span> },
          ...(s.lists ? [{ label: t('source.lists'), value: <Time at={s.lists} /> }] : []),
        ]} />
        {s.keys.map((k) => <KeyBox key={k.print} k={k} />)}
        {s.others.length > 0 && <div><p className="font-semibold">{t('source.others')}</p><ul>{s.others.map((x) => <li key={x.name}>{t('source.otherWay', { name: x.name, app: x.newer })} {has(x.newer) && <Button small onClick={() => openApp(x.newer)}>{t('search.newerGo', { app: x.newer })}</Button>}</li>)}</ul></div>}
        {fault && <FaultNotice fault={fault} />}
      </div>
    </Dialog>
  );
}

function KeyBox({ k }: { k: Key }) {
  const t = useT('packages');
  return (
    <div className="rounded-md border border-line p-3">
      <p className="flex flex-wrap items-center gap-2"><span className="font-semibold">{k.owner || t('key.nobody')}</span>{k.revoked ? <Badge tone="danger">{t('key.revoked')}</Badge> : k.expired && <Badge tone="danger">{t('key.expired')}</Badge>}</p>
      <p className="font-mono [overflow-wrap:anywhere]">{print(k.print)}</p>
      <p className="text-small text-soft">{k.created && t('key.created', { date: format.date(k.created) })} {t('key.ends', { known: String(!!k.ends), date: k.ends ? format.date(k.ends) : '' })}</p>
    </div>
  );
}

const list = (s: string) => s.split(/[\s,]+/).filter(Boolean);

/** Adds an origin with its key, or puts an own mirror in the place of others. */
function Add({ all, from, onClose }: { all: All; from?: Source; onClose: () => void }) {
  const t = useT('packages');
  const apt = all.family === 'apt';
  const [name, setName] = useState(from ? t('mirror.name', { name: from.name }).slice(0, 60) : '');
  const [address, setAddress] = useState('');
  const [suites, setSuites] = useState(from?.suites.join(' ') ?? '');
  const [parts, setParts] = useState(from?.parts.join(' ') ?? (apt ? 'main' : ''));
  const [key, setKey] = useState('');
  const [keys, setKeys] = useState<Key[] | null>(null);
  const [chosen, setChosen] = useState('');
  const [same, setSame] = useState(false);
  const [replace, setReplace] = useState<'own' | 'everything'>('own');
  const [only, setOnly] = useState('');
  const [instead, setInstead] = useState<string[]>(from ? [from.id] : []);
  const read = useAction<{ key: string }, Key[]>('packages.read-key', { faults: 'inline' });
  const add = useAction<Record<string, unknown>, Source>('packages.source-add', {
    faults: 'inline', invalidate: 'packages.*',
    ask: () => ({ title: t(from ? 'mirror.ask' : 'source.addAsk', { name }), body: t(from ? 'mirror.askBody' : replace === 'own' ? 'source.addOwn' : 'source.addAll'), verb: t('source.addVerb', { name }), keep: t('source.keepOut') }),
    onDone: () => { notify({ tone: 'success', text: t('source.added', { name }) }); onClose(); },
  });
  const look = async (text: string) => {
    setKey(text); setKeys(null); setSame(false);
    const l = await read.run({ key: text });
    if (!l) return;
    setKeys(l);
    setChosen(l[0]?.print ?? '');
  };
  const mates = from ? all.list.filter((s) => s.on && !s.nova && s.keys.length > 0 && s.keys[0]!.print === from.keys[0]!.print) : [];
  const send = () => void add.run({
    name: name.trim(), address: address.trim(), ...(apt && { suites: list(suites), parts: list(parts) }),
    ...(from ? { instead } : { key, print: chosen, replace, only: replace === 'own' ? list(only) : [] }),
  });
  const k = keys?.find((x) => x.print === chosen);
  const why = from ? (instead.length ? undefined : t('mirror.choose')) : !k ? t('key.first') : k.expired || k.revoked ? t('key.bad') : !same ? t('key.compare') : undefined;
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t(from ? 'mirror.title' : 'source.add')} description={t(from ? 'mirror.body' : 'source.addBody')}>
      <Form submit={t('source.addVerb', { name: name.trim() || t('source.this') })} onSubmit={send} onCancel={onClose} busy={add.busy} fault={add.fault} disabledReason={why}>
        <Field label={t('source.publisher')} hint={t('source.publisherHint')} required><TextInput value={name} onChange={setName} maxLength={60} /></Field>
        <Field label={t('source.address')} hint={t(from ? 'mirror.addressHint' : 'source.addressHint')} required><TextInput mono value={address} onChange={setAddress} /></Field>
        {apt && <>
          <Field label={t('source.suites')} hint={t('source.suitesHint')} required><TextInput mono value={suites} onChange={setSuites} /></Field>
          <Field label={t('source.parts')} hint={t('source.partsHint')}><TextInput mono value={parts} onChange={setParts} /></Field>
        </>}
        {from ? (
          <div role="group" aria-label={t('mirror.instead')} className="flex flex-col gap-1">
            <p className="font-semibold">{t('mirror.instead')}</p>
            {mates.map((s) => <Checkbox key={s.id} checked={instead.includes(s.id)} onChange={(v) => setInstead((l) => (v ? [...l, s.id] : l.filter((x) => x !== s.id)))} label={`${s.name} (${s.suites.join(' ')})`} hint={s.address} />)}
          </div>
        ) : <>
          <Field label={t('key.label')} hint={t('key.hint')} required><TextArea mono rows={5} value={key} onChange={(v) => { setKey(v); setKeys(null); setSame(false); }} /></Field>
          <div className="flex flex-wrap gap-2">
            <Button busy={read.busy} disabledReason={key.trim() ? undefined : t('key.empty')} onClick={() => void look(key)}>{t('key.read')}</Button>
            <FileButton accept=".asc,.key,.txt" onFiles={(f) => void f[0]?.text().then(look)}>{t('key.file')}</FileButton>
          </div>
          {read.fault && <FaultNotice fault={read.fault} />}
          {keys && keys.length > 1 && <Choice label={t('key.which')} value={chosen} onChange={(v) => { setChosen(v); setSame(false); }} options={keys.map((x) => ({ value: x.print, label: x.owner || t('key.nobody'), hint: print(x.print) }))} />}
          {k && <><KeyBox k={k} /><Checkbox checked={same} onChange={setSame} label={t('key.same')} hint={t('key.sameHint')} /></>}
          <Choice label={t('source.may')} value={replace} onChange={setReplace} options={[
            { value: 'own', label: t('source.mayOnly'), hint: t('source.mayOnlyHint') }, { value: 'everything', label: t('source.mayAll'), hint: t('source.mayAllHint') },
          ]} />
          {replace === 'own' && <Field label={t('source.first')} hint={t('source.firstHint')}><TextInput mono value={only} onChange={setOnly} /></Field>}
        </>}
      </Form>
    </Dialog>
  );
}
