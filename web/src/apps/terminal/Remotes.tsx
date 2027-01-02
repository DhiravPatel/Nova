import { ArrowLeft, Download, KeyRound, Pencil, Plug, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { toFault, useAction, useWish, wish, type Fault } from '@/sdk';
import type { ShellInfo } from '@/shared/terminal';
import { Badge, Button, Checkbox, Code, CopyButton, Dialog, DialogView, FaultNotice, Field, Form, List, NumberInput, Notice, Select, TextArea, TextInput, Time, View } from '@/ui';

interface Hop { host: string; port: number; user: string; key: string }
export interface Connection extends Hop { id?: string; name: string; via?: Hop; usedAt?: string }
interface Key { id: string; name: string; type: string; public?: string; locked?: boolean }
interface All { connections: Connection[]; keys: Key[]; recent?: string }
interface Identity { host: string; port: number; state: 'new' | 'changed' | 'revoked'; type: string; print: string; key: string; before: string[]; via?: boolean }
type To = { id: string } | { to: Omit<Connection, 'id' | 'name' | 'usedAt'> };
type Page = { is: 'list' } | { is: 'edit'; c?: Connection } | { is: 'import' } | { is: 'keys' } | { is: 'trust'; i: Identity; to: To } | { is: 'refused'; f: Fault };

/** Other machines that this server can reach (TRM-10). */
export function Remotes({ account, size, onOpen, onClose }: { account: string; size: () => { cols: number; rows: number }; onOpen: (i: ShellInfo) => void; onClose: () => void }) {
  const t = useT('trm');
  const [page, setPage] = useState<Page>({ is: 'list' });
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const all = useWish<All>('terminal.remotes', {}, { keep: true });
  const go = (p: Page) => { setFault(null); setPage(p); };
  const open = async (to: To) => {
    setBusy(true);
    setFault(null);
    try {
      onOpen(await wish<ShellInfo>('terminal.remote.open', { ...to, ...size() }));
    } catch (e) {
      const f = toFault(e);
      const i = f.data?.['identity'] as Identity | undefined;
      if (i && (f.code === 'TRM-10-NEW' || f.code === 'TRM-10-E1')) go({ is: 'trust', i, to });
      else if (f.code === 'TRM-10-E2') go({ is: 'refused', f });
      else if (f.code !== 'CANCELLED') setFault(f);
    } finally {
      setBusy(false);
    }
  };
  const back = <Button variant="quiet" icon={ArrowLeft} onClick={() => go({ is: 'list' })}>{t('far.back')}</Button>;
  const title = page.is === 'edit' ? t(page.c?.id ? 'far.edit' : 'far.new') : t({ list: 'far.title', import: 'far.import', keys: 'far.keys', trust: 'far.trust', refused: 'far.refused' }[page.is]);
  return (
    <Dialog open onClose={onClose} size="large" title={title} description={page.is === 'list' ? t('far.about') : page.is === 'keys' ? t('far.keysAbout') : undefined}>
      <div className="flex flex-col gap-3">
        {page.is !== 'list' && <div>{back}</div>}
        {fault && <FaultNotice fault={fault} />}
        <DialogView state={all}>
          {(a) => (
            <>
              {page.is === 'list' && <Connections all={a} busy={busy} go={go} open={open} />}
              {page.is === 'edit' && <Edit c={page.c} keys={a.keys} recent={a.recent} account={account} busy={busy} onOpen={open} onSaved={() => go({ is: 'list' })} />}
              {page.is === 'import' && <Import had={a.connections} onDone={() => go({ is: 'list' })} />}
              {page.is === 'keys' && <Keys keys={a.keys} />}
              {page.is === 'trust' && <Trust i={page.i} busy={busy} onTrusted={() => void open(page.to)} />}
              {page.is === 'refused' && (
                <div className="flex flex-col gap-3">
                  <Notice tone="warning" title={page.f.message}>{t('far.refusedNext', { host: String(page.f.data?.['at'] ?? '') })}</Notice>
                  {typeof page.f.data?.['public'] === 'string' && <Public line={page.f.data['public']} />}
                </div>
              )}
            </>
          )}
        </DialogView>
      </div>
    </Dialog>
  );
}

const where = (h: Hop) => `${h.user}@${h.host}${h.port === 22 ? '' : `:${h.port}`}`;
const Public = ({ line }: { line: string }) => {
  const t = useT('trm');
  return <div className="flex flex-wrap items-center gap-2"><code className="min-w-0 flex-1 rounded-sm bg-sunken px-2 py-1 [overflow-wrap:anywhere]">{line}</code><CopyButton text={line} label={t('far.copyKey')} /></div>;
};

function Connections({ all, busy, go, open }: { all: All; busy: boolean; go: (p: Page) => void; open: (to: To) => Promise<void> }) {
  const t = useT('trm');
  const remove = useAction<{ id: string; name: string }, Connection>('terminal.remote.remove', {
    invalidate: 'terminal.remotes', done: (_, i) => t('far.removed', { name: i.name }), undo: (c) => ({ action: 'terminal.remote.save', input: { ...c, usedAt: undefined } }),
  });
  return (
    <>
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" icon={Plus} onClick={() => go({ is: 'edit' })}>{t('far.new')}</Button>
        <Button icon={Download} onClick={() => go({ is: 'import' })}>{t('far.import')}</Button>
        <Button icon={KeyRound} onClick={() => go({ is: 'keys' })}>{t('far.keys')}</Button>
      </div>
      <View state={{ data: all.connections, fault: null, loading: false }} isEmpty={(l) => !l.length} empty={{ title: t('far.none'), body: t('far.noneBody') }}>
        {(l) => (
          <List label={t('far.title')} items={l} itemKey={(c) => c.id!} render={(c) => (
            <span className="flex flex-wrap items-center gap-2">
              <span className="min-w-40 flex-1">
                <span className="block truncate font-semibold">{c.name}</span>
                <span className="block truncate text-small text-soft">{where(c)}{c.via && ` · ${t('far.through', { host: c.via.host })}`}{c.usedAt && <> · {t('far.used')} <Time at={c.usedAt} /></>}</span>
              </span>
              <Button small variant="primary" icon={Plug} busy={busy} aria-label={t('far.connectNamed', { name: c.name })} onClick={() => void open({ id: c.id! })}>{t('far.open')}</Button>
              <Button small icon={Pencil} aria-label={t('far.editNamed', { name: c.name })} onClick={() => go({ is: 'edit', c })}>{t('far.change')}</Button>
              <Button small icon={Trash2} aria-label={t('far.removeNamed', { name: c.name })} onClick={() => void remove.run({ id: c.id!, name: c.name })}>{t('arrange.remove')}</Button>
            </span>
          )} />
        )}
      </View>
    </>
  );
}

function HopFields({ h, set, keys, label }: { h: Hop; set: (h: Hop) => void; keys: Key[]; label?: string }) {
  const t = useT('trm');
  return (
    <fieldset className="flex flex-col gap-3">
      {label && <legend className="mb-2 font-semibold">{label}</legend>}
      <div className="flex flex-wrap gap-3">
        <div className="min-w-48 flex-1"><Field label={t('far.host')} required hint={t('far.hostHint')}><TextInput mono value={h.host} onChange={(host) => set({ ...h, host })} maxLength={253} /></Field></div>
        <div className="w-32"><Field label={t('far.port')} required><NumberInput value={h.port} min={1} max={65535} onChange={(p) => p !== null && set({ ...h, port: p })} /></Field></div>
      </div>
      <Field label={t('far.user')} required><TextInput mono value={h.user} onChange={(user) => set({ ...h, user })} maxLength={64} /></Field>
      <Field label={t('far.key')} required hint={t('far.keyHint')}>
        <Select value={h.key} onChange={(key) => set({ ...h, key })} options={[
          ...keys.map((k) => ({ value: k.id, label: k.name, hint: [k.id.startsWith('kept:') ? t('far.kept') : t('far.file'), k.locked && t('far.locked')].filter(Boolean).join(' · ') })),
          ...(h.key !== 'ask' && !keys.some((k) => k.id === h.key) ? [{ value: h.key, label: t('far.gone') }] : []),
          { value: 'ask', label: t('far.ask'), hint: t('far.askHint') },
        ]} />
      </Field>
    </fieldset>
  );
}

function Edit({ c, keys, recent, account, busy, onOpen, onSaved }: { c?: Connection; keys: Key[]; recent?: string; account: string; busy: boolean; onOpen: (to: To) => Promise<void>; onSaved: () => void }) {
  const t = useT('trm');
  const key = (recent && keys.some((k) => k.id === recent) ? recent : keys[0]?.id) ?? 'ask';
  const fresh = (): Hop => ({ host: '', port: 22, user: account, key });
  const [name, setName] = useState(c?.name ?? '');
  const [h, setH] = useState<Hop>(c ? { host: c.host, port: c.port, user: c.user, key: c.key } : fresh);
  const [via, setVia] = useState<Hop | undefined>(c?.via);
  const target = { ...h, ...(via ? { via } : {}) };
  const save = useAction<Connection, Connection>('terminal.remote.save', { faults: 'inline', invalidate: 'terminal.remotes', done: (x) => t('arrange.saved', { name: x.name }) });
  const keep = async () => {
    const x = await save.run({ ...(c?.id ? { id: c.id } : {}), name: name.trim() || h.host, ...target });
    return x;
  };
  return (
    <Form submit={t('far.save')} busy={save.busy || busy} fault={save.fault} onSubmit={async () => { if (await keep()) onSaved(); }}>
      <Field label={t('arrange.name')} hint={t('far.nameHint')}><TextInput value={name} onChange={setName} maxLength={60} /></Field>
      <HopFields h={h} set={setH} keys={keys} />
      <Checkbox checked={!!via} onChange={(on) => setVia(on ? c?.via ?? fresh() : undefined)} label={t('far.via')} hint={t('far.viaHint')} />
      {via && <HopFields h={via} set={setVia} keys={keys} label={t('far.entry')} />}
      <div><Button icon={Plug} busy={busy} disabledReason={h.host.trim() && h.user.trim() ? undefined : t('far.incomplete')} onClick={() => void onOpen({ to: target })}>{t('far.once')}</Button></div>
    </Form>
  );
}

interface Brought { name: string; host: string; port: number; user: string; key: string; via?: Hop; left: string[] }
function Import({ had, onDone }: { had: Connection[]; onDone: () => void }) {
  const t = useT('trm');
  const found = useWish<{ found: Brought[] }>('terminal.remote.import');
  const [chosen, setChosen] = useState<string[]>([]);
  const save = useAction<Connection, Connection>('terminal.remote.save', { invalidate: 'terminal.remotes' });
  return (
    <DialogView state={found} isEmpty={(f) => !f.found.length} empty={{ title: t('far.nothing'), body: t('far.nothingBody') }}>
      {(f) => (
        <Form submit={t('far.take', { count: chosen.length })} busy={save.busy} disabledReason={chosen.length ? undefined : t('far.choose')} onSubmit={async () => {
          for (const x of f.found) {
            if (!chosen.includes(x.name)) continue;
            const { left: _, ...c } = x;
            if (!(await save.run(c))) return; // the notice says why
          }
          onDone();
        }}>
          <List label={t('far.import')} items={f.found} itemKey={(x) => x.name} render={(x) => {
            const has = had.some((c) => c.name === x.name);
            return <Checkbox checked={chosen.includes(x.name)} onChange={(on) => setChosen((l) => (on ? [...l, x.name] : l.filter((n) => n !== x.name)))} label={x.name}
              hint={[where(x), has && t('far.has'), x.left.length && t('far.left', { names: x.left.join(', ') })].filter(Boolean).join(' · ')} />;
          }} />
        </Form>
      )}
    </DialogView>
  );
}

function Keys({ keys }: { keys: Key[] }) {
  const t = useT('trm');
  const [name, setName] = useState('');
  const [bring, setBring] = useState(false);
  const [text, setText] = useState('');
  const after = { faults: 'inline' as const, invalidate: 'terminal.remotes', done: (k: Key) => t('arrange.saved', { name: k.name }), onDone: () => { setName(''); setText(''); setBring(false); } };
  const make = useAction<{ name: string }, Key>('terminal.remote.key.make', after);
  const take = useAction<{ name: string; private: string }, Key>('terminal.remote.key.bring', after);
  const remove = useAction<{ id: string; name: string }>('terminal.remote.key.remove', {
    invalidate: 'terminal.remotes', done: (_, i) => t('far.removed', { name: i.name }),
    ask: (i) => ({ title: t('far.keyTitle', { name: i.name }), body: t('far.keyBody'), verb: t('far.keyVerb'), keep: t('far.keyKeep'), danger: true }),
  });
  const act = bring ? take : make;
  return (
    <div className="flex flex-col gap-4">
      <List label={t('far.keys')} items={keys} itemKey={(k) => k.id} render={(k) => (
        <span className="flex flex-col gap-1">
          <span className="flex flex-wrap items-center gap-2"><span className="font-semibold">{k.name}</span><Badge>{k.id.startsWith('kept:') ? t('far.kept') : t('far.file')}</Badge>{k.locked && <Badge>{t('far.locked')}</Badge>}<span className="flex-1" />
            {k.id.startsWith('kept:') && <Button small icon={Trash2} aria-label={t('far.removeNamed', { name: k.name })} onClick={() => void remove.run({ id: k.id, name: k.name })}>{t('arrange.remove')}</Button>}</span>
          {k.public && <Public line={k.public} />}
        </span>
      )} />
      <Form submit={t(bring ? 'far.keyTake' : 'far.keyMake')} busy={act.busy} fault={act.fault} onSubmit={() => (bring ? take.run({ name: name.trim(), private: text }) : make.run({ name: name.trim() }))}>
        <Field label={t('far.keyName')} required><TextInput value={name} onChange={setName} maxLength={60} /></Field>
        <Checkbox checked={bring} onChange={setBring} label={t('far.keyBring')} hint={t('far.keyBringHint')} />
        {bring && <Field label={t('far.private')} required hint={t('far.privateHint')}><TextArea mono rows={6} value={text} onChange={setText} /></Field>}
      </Form>
    </div>
  );
}

const SHOW = 'ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub';
/** Nobody is sent on by one click: after a change the fingerprint has to come from the other machine. */
function Trust({ i, busy, onTrusted }: { i: Identity; busy: boolean; onTrusted: () => void }) {
  const t = useT('trm');
  const [print, setPrint] = useState('');
  const [same, setSame] = useState(false);
  const trust = useAction<{ host: string; port: number; key: string; print: string }>('terminal.remote.trust', { faults: 'inline', onDone: onTrusted });
  const changed = i.state !== 'new';
  const head = <Notice tone={changed ? 'danger' : 'info'} title={t(`far.is.${i.state}`)}>{t(`far.isNext.${i.state}`, { host: i.host })}</Notice>;
  const facts = (
    <dl className="flex flex-col gap-2">
      <div><dt className="text-small text-soft">{t('far.shows', { type: i.type.replace(/^ssh-|^ecdsa-sha2-/, '') })}</dt><dd><Code>{i.print}</Code></dd></div>
      {i.before.length > 0 && <div><dt className="text-small text-soft">{t('far.before')}</dt><dd className="flex flex-col gap-1">{i.before.map((b) => <Code key={b}>{b}</Code>)}</dd></div>}
    </dl>
  );
  if (i.state === 'revoked') return <div className="flex flex-col gap-3">{head}{facts}</div>;
  return (
    <Form submit={t('far.trustVerb')} busy={trust.busy || busy} fault={trust.fault} disabledReason={changed ? (print.trim() ? undefined : t('far.paste')) : same ? undefined : t('far.compare')}
      onSubmit={() => trust.run({ host: i.host, port: i.port, key: i.key, print: changed ? print.trim() : i.print })}>
      {head}{facts}
      <p>{t('far.how')} <Code>{SHOW}</Code></p>
      {changed ? <Field label={t('far.print')} required hint={t('far.printHint')}><TextInput mono value={print} onChange={setPrint} /></Field> : <Checkbox checked={same} onChange={setSame} label={t('far.compared')} />}
    </Form>
  );
}
