import { ArrowLeft, Check, CircleArrowUp, DatabaseBackup, ExternalLink, FileCode, Lock, RotateCcw, ScrollText, Trash2, Undo2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { can, format, notify, openApp, useAction, useRun, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Code, Dialog, Field, Form, FaultNotice, JobProgress, List, Notice, Page, Section, Select, State, TextInput, Toolbar, View } from '@/ui';
import { FileEdit } from './FileEdit.tsx';
import { SignIn } from './Install.tsx';
import { AppStateView } from './Installed.tsx';
import { Remove } from './Remove.tsx';
import type { AppDetail, BackupCopy, Before, Done, Follow, UpdateDone } from './types.ts';
import { Update } from './Update.tsx';
import { canOpen, changes, openPage, planBackup, size } from './work.tsx';

/**
 * A dialog that changes the application keeps the picture it began with. The work
 * changes the state, and the dialog would else vanish before it tells how it ended.
 */
function Held({ a, when, children }: { a: AppDetail; when: boolean; children: (a: AppDetail) => ReactNode }) {
  const [first, setFirst] = useState<AppDetail>();
  if (when && !first) setFirst(a);
  return first ? children(first) : null;
}

/** One installed application: how it is, its address, new versions, its data. */
export function Detail({ id }: { id: string }) {
  const t = useT('app');
  const { params, setParams } = useWindow();
  const state = useWish<AppDetail>('store.get', { app: id }, { on: changes, everyMs: 30_000, keep: true });
  const a = state.data;
  const [file, setFile] = useState(false);
  const [publish, setPublish] = useState(false);
  const may = can('store.install');
  const back = () => setParams({ app: undefined, update: undefined, remove: undefined });
  const calm = a?.state === 'ready' || a?.state === 'unready';
  const busy = a && !calm ? t('busy') : undefined;
  return (
    <Page padded toolbar={(
      <Toolbar label={a ? display(a.name) : t('tab.installed')}>
        <Button variant="quiet" icon={ArrowLeft} onClick={back}>{t('back')}</Button>
        <Toolbar.Space />
        {a && canOpen(a) && <Button icon={ExternalLink} onClick={() => openPage(a)}>{t('open', { name: display(a.name) })}</Button>}
        {a?.newer && may && <Button variant="primary" icon={CircleArrowUp} disabledReason={busy} onClick={() => setParams({ update: true })}>{t('update.to', { version: a.newer })}</Button>}
      </Toolbar>
    )}>
      <View state={state} skeleton="text">
        {(d) => (
          <div className="mx-auto flex max-w-3xl flex-col gap-2">
            <h2 className="flex flex-wrap items-center gap-3 text-large font-semibold">{display(d.name)} <AppStateView a={d} t={t} /></h2>
            <p className="text-soft">{t('card.of', { title: d.title, version: d.version })} · {d.host ? display(d.host) : t('private')} · {t('installed.by', { name: display(d.by), date: format.date(d.at) })}</p>
            {d.state === 'unready' && <Unready a={d} again={state.retry} onGone={back} />}
            {(d.ended || d.gone) && <Notice tone="warning" title={t(d.ended ? 'kept.ended' : 'gone')}>{t(d.ended ? 'kept.endedBody' : 'goneBody')}</Notice>}
            {d.state === 'ready' && may && !d.opened && <Opened a={d} again={state.retry} onPublish={() => setPublish(true)} />}
            {d.hasData && d.backup === 'none' && calm && <Notice tone="warning" title={t('backup.none')} action={planBackup(t, d.project)}>{t('backup.noneBody')}</Notice>}
            <Section title={t('in')}><SignIn a={d} /></Section>
            <Address a={d} may={may && calm} publish={() => setPublish(true)} again={state.retry} />
            <Versions a={d} may={may && calm} again={state.retry} />
            {d.hasData && may && <Backups a={d} calm={calm} again={state.retry} />}
            <Section title={t('parts')}>
              <List label={t('parts')} items={d.parts} itemKey={(p) => p.container} render={(p) => (
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <strong>{display(p.service)}</strong><State tone={p.state === 'running' && p.health !== 'unhealthy' ? 'success' : 'danger'}>{p.health === 'unhealthy' ? t('part.unhealthy') : p.state === 'running' ? t('part.running') : t('part.stopped')}</State>
                  <span className="min-w-0 basis-full text-small text-soft"><Code>{p.image}</Code></span>
                </div>
              )} />
              <div className="mt-3 flex flex-wrap gap-2">
                {may && <Button icon={FileCode} disabledReason={busy} onClick={() => setFile(true)}>{t('file.open')}</Button>}
                {can('containers.read') && <Button icon={ScrollText} onClick={() => openApp('containers', { section: 'stacks' })}>{t('partsOpen')}</Button>}
              </div>
              {d.edited && <p className="mt-2 text-small text-soft">{t('file.edited')}</p>}
            </Section>
            {may && (
              <Section title={t('remove.title')} description={t('remove.about')}>
                <Button variant="danger" icon={Trash2} disabledReason={busy} onClick={() => setParams({ remove: true })}>{t('remove.do', { name: display(d.name) })}</Button>
              </Section>
            )}
            {file && <FileEdit a={d} onClose={() => { setFile(false); state.retry(); }} />}
            {publish && <Publish a={d} onClose={() => { setPublish(false); state.retry(); }} />}
            {params.update === true && may && <Held a={d} when={calm && !!d.newer}>{(x) => <Update a={x} onClose={() => { setParams({ update: undefined }); state.retry(); }} />}</Held>}
            {params.remove === true && may && <Held a={d} when={calm}>{(x) => <Remove a={x} onClose={() => setParams({ remove: undefined })} onGone={() => setParams({ app: undefined, remove: undefined })} />}</Held>}
          </div>
        )}
      </View>
    </Page>
  );
}

/** Something did not become ready: what its parts said, and the two ways on (APP-02-E1). */
function Unready({ a, again, onGone }: { a: AppDetail; again: () => void; onGone: () => void }) {
  const t = useT('app');
  const retry = useRun<{ app: string }, Done>('store.retry', again);
  const drop = useRun<{ app: string; name: string }>('store.discard', onGone, () => ({ title: t('unready.ask', { name: display(a.name) }), body: t('unready.askBody'), verb: t('unready.drop'), keep: t('unready.leave'), danger: true }));
  const p = retry.fault ?? drop.fault ?? a.problem;
  const parts = (p?.data?.parts ?? []) as { service: string; state: string; detail?: string }[];
  // Only a new one can be thrown away at once. One with a history goes through "Remove".
  const fresh = a.problem?.code === 'APP-02-E1' && !a.before.length;
  const job = retry.job ?? drop.job;
  return (
    <div className="flex flex-col gap-3">
      {p && <FaultNotice fault={p} />}
      {parts.filter((x) => x.detail).map((x) => <p key={x.service}><strong>{display(x.service)}</strong>: <Code>{x.detail!}</Code></p>)}
      {job ? <JobProgress job={job} /> : can('store.install') && (
        <div className="flex flex-wrap gap-2">
          <Button icon={RotateCcw} busy={retry.busy} onClick={() => void retry.go({ app: a.id })}>{t('unready.again')}</Button>
          {fresh && <Button variant="danger" icon={Trash2} busy={drop.busy} onClick={() => void drop.go({ app: a.id, name: a.name })}>{t('unready.drop')}</Button>}
        </div>
      )}
    </div>
  );
}

/** Before others can reach it, the first account has to exist. */
function Opened({ a, again, onPublish }: { a: AppDetail; again: () => void; onPublish: () => void }) {
  const t = useT('app');
  const open = a.account.kind === 'open';
  const done = useAction<{ app: string }>('store.setup.done', { done: () => t('first.noted'), onDone: () => { again(); if (a.wish) onPublish(); } });
  return (
    <Notice tone="warning" title={t(open ? 'first.openTitle' : 'first.setupTitle')}>
      <p>{t(open ? 'first.openBody' : 'first.setupBody')}</p>
      <div className="mt-2"><Button small icon={Check} busy={done.busy} onClick={() => void done.run({ app: a.id })}>{t(open ? 'first.openDone' : 'first.setupDone')}</Button></div>
    </Notice>
  );
}

function Address({ a, may, publish, again }: { a: AppDetail; may: boolean; publish: () => void; again: () => void }) {
  const t = useT('app');
  const run = useRun<{ app: string; name: string }, Done>('store.private', () => { notify({ tone: 'success', text: t('address.isPrivate', { name: display(a.name) }) }); again(); }, () => ({ title: t('address.ask', { host: a.host ?? '' }), body: t('address.askBody'), verb: t('address.private'), keep: t('address.leave') }));
  return (
    <Section title={t('address.title')} description={a.host ? t('address.public', { host: display(a.host) }) : t('address.none')}>
      {run.fault && <div className="mb-3"><FaultNotice fault={run.fault} /></div>}
      {run.job && <JobProgress job={run.job} />}
      {may && !run.job && (
        <div className="flex flex-wrap gap-2">
          {a.host
            ? <><Button icon={Lock} busy={run.busy} onClick={() => void run.go({ app: a.id, name: a.name })}>{t('address.private')}</Button>{can('domains.read') && <Button variant="quiet" onClick={() => openApp('domains', { address: a.address })}>{t('address.open')}</Button>}</>
            : <Button disabledReason={a.state !== 'ready' ? t('state.unready') : a.opened ? undefined : t('address.first')} onClick={publish}>{t('address.connect')}</Button>}
        </div>
      )}
    </Section>
  );
}

function Publish({ a, onClose }: { a: AppDetail; onClose: () => void }) {
  const t = useT('app');
  const [address, setAddress] = useState(a.wish ?? '');
  const run = useRun<{ app: string; name: string; address: string }, Done>('store.publish', () => { notify({ tone: 'success', text: t('address.done', { host: display(address) }) }); onClose(); }, () => ({ title: t('address.askPublic', { name: display(a.name), host: display(address) }), body: t('address.askPublicBody'), verb: t('address.connect'), keep: t('address.stay') }));
  return (
    <Dialog open onClose={onClose} title={t('address.connect')}>
      {run.job ? <JobProgress job={run.job} /> : (
        <Form submit={t('address.connect')} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => run.go({ app: a.id, name: a.name, address: address.trim() })}>
          <Field label={t('install.addressName')} hint={t('install.addressExample')} required check={() => (/^[^\s/:]+\.[^\s/:]+$/.test(address.trim()) ? null : t('install.addressRule'))}><TextInput value={address} onChange={setAddress} mono autoFocus /></Field>
        </Form>
      )}
    </Dialog>
  );
}

const follows: Follow[] = ['tell', 'small', 'window'];

/** New versions, when they come, and the way back (APP-03). */
function Versions({ a, may, again }: { a: AppDetail; may: boolean; again: () => void }) {
  const t = useT('app');
  const follow = useAction<{ app: string; follow: Follow }>('store.follow', { done: () => t('follow.done'), onDone: again });
  const back = useRun<{ app: string; name: string; copy: string }, UpdateDone>('store.update.back', (r) => { notify({ tone: 'success', text: t('before.done', { version: r.to }) }); again(); }, (i) => {
    const b = a.before.find((x) => x.id === i.copy)!;
    return { title: t('before.ask', { name: display(a.name), date: format.dateTime(b.at) }), body: t('before.askBody', { version: b.version }), verb: t('before.back'), keep: t('before.leave'), danger: true };
  });
  return (
    <Section title={t('versions')} description={a.newer ? t('update.there', { version: a.newer }) : a.gone ? t('goneBody') : t('update.none')}>
      {a.itself && <p className="mb-2">{t('update.itself')}</p>}
      {a.skipped.length > 0 && <p className="mb-2 text-soft">{t('update.skipped', { list: format.list(a.skipped) })}</p>}
      {may && <Field required label={t('follow.label')} hint={t(`follow.${a.follow}Hint`)}><Select value={a.follow} onChange={(v) => void follow.run({ app: a.id, follow: v })} options={follows.map((value) => ({ value, label: t(`follow.${value}`) }))} /></Field>}
      {back.fault && <div className="my-3"><FaultNotice fault={back.fault} /></div>}
      {back.job && <JobProgress job={back.job} />}
      {a.before.length > 0 && !back.job && (
        <div className="mt-3">
          <h3 className="mb-1 font-semibold">{t('before.title')}</h3>
          <List label={t('before.title')} items={a.before} itemKey={(b) => b.id} render={(b: Before) => (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <span className="min-w-0 flex-1 basis-56">{t(`before.${b.why}`, { version: b.version, date: format.dateTime(b.at) })} <span className="text-small text-soft">{t('before.until', { date: format.date(b.until) })}</span></span>
              {may && <Button small icon={Undo2} busy={back.busy} onClick={() => void back.go({ app: a.id, name: a.name, copy: b.id })}>{t('before.back')}</Button>}
            </div>
          )} />
        </div>
      )}
    </Section>
  );
}

function Backups({ a, calm, again }: { a: AppDetail; calm: boolean; again: () => void }) {
  const t = useT('app');
  const state = useWish<{ copies: BackupCopy[] }>('store.copies', { app: a.id }, { on: 'backup.*', enabled: can('backups.restore') });
  const run = useRun<{ app: string; name: string; copy: string }, UpdateDone>('store.restore', () => { notify({ tone: 'success', text: t('copies.done') }); again(); }, (i) => {
    const c = state.data?.copies.find((x) => x.copy === i.copy);
    return { title: t('copies.ask', { name: display(a.name), date: format.dateTime(c?.at ?? '') }), body: t('copies.askBody'), verb: t('copies.back'), keep: t('copies.leave'), danger: true };
  });
  if (!can('backups.restore')) return null;
  return (
    <Section title={t('copies.title')} description={t('copies.body')}>
      {run.fault && <div className="mb-3"><FaultNotice fault={run.fault} /></div>}
      {run.job ? <JobProgress job={run.job} /> : (
        <View state={state} isEmpty={(d) => !d.copies.length} empty={{ icon: DatabaseBackup, title: t('copies.empty'), ...(a.backup === 'none' && { action: planBackup(t, a.project) }) }}>
          {(d) => <List label={t('copies.title')} items={d.copies} itemKey={(c) => c.copy} render={(c) => (
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <strong className="tabular-nums">{format.dateTime(c.at)}</strong><span className="text-soft">{t('copies.version', { version: c.version })} · {size(c.bytes)}</span>{c.tested && <Badge tone="success">{t('copies.tested')}</Badge>}
              <span className="ml-auto"><Button small icon={Undo2} disabledReason={calm ? undefined : t('busy')} busy={run.busy} onClick={() => void run.go({ app: a.id, name: a.name, copy: c.copy })}>{t('copies.back')}</Button></span>
            </div>
          )} />}
        </View>
      )}
    </Section>
  );
}
