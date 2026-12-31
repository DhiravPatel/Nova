import { ArrowLeft, Eye, Power, RefreshCw, Search, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { can, copyText, format, notify, openApp, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Code, Dialog, Field, Form, IconButton, KeyValue, Notice, Page, Section, Segmented, Select, State, TextInput, Time, Toolbar, View } from '@/ui';
import { Mark } from './App.tsx';
import { noValue, sent, ValueFields, type NewValue } from './Store.tsx';
import type { Detail, Scope, Use } from './types.ts';

export function DetailPage({ id, scopes, onBack, onOpen }: { id: string; scopes: Scope[]; onBack: () => void; onOpen: (id: string) => void }) {
  const t = useT('scr');
  const state = useWish<Detail>('secrets.get', { secret: id }, { on: ['secret.*', 'project.*', 'job.*'], keep: true });
  return (
    <Page padded toolbar={<Toolbar label={t('detail.bar')}><Button icon={ArrowLeft} onClick={onBack}>{t('detail.back')}</Button></Toolbar>}>
      <View state={state} skeleton="text">{(d) => <About key={d.id} d={d} scope={scopes.find((x) => x.id === d.project)} retry={state.retry} onGone={onBack} onOpen={onOpen} />}</View>
    </Page>
  );
}

function About({ d, scope, retry, onGone, onOpen }: { d: Detail; scope: Scope | undefined; retry: () => void; onGone: () => void; onOpen: (id: string) => void }) {
  const t = useT('scr');
  const [at, setAt] = useState<'show' | 'change' | 'edit' | 'use'>();
  const may = can('secrets.write');
  const off = useAction<{ secret: string; off: boolean }>('secrets.edit', { invalidate: ['secrets.get', 'secrets.list'], done: (_, i) => t(i.off ? 'detail.nowOff' : 'detail.nowOn', { name: d.name }), undo: (_, i) => ({ action: 'secrets.edit', input: { ...i, off: !i.off } }) });
  const quiet = useAction<{ secret: string; quiet: number }>('secrets.edit', { done: () => t('detail.quietDone') });
  const find = useAction<{ project: string }, { found: number; files: number; whole: boolean }>('secrets.search', { invalidate: ['secrets.get', 'secrets.list'], done: (o) => t(o.whole ? 'copies.done' : 'copies.partly', { count: o.files }) });
  const remove = useAction<{ secret: string; name: string }>('secrets.delete', {
    invalidate: 'secrets.list', onDone: onGone, done: () => t('remove.done', { name: d.name }),
    ask: () => ({ title: t('remove.ask', { name: d.name }), body: d.uses.length ? t('remove.used', { count: d.uses.length }) : t('remove.body'), verb: t('remove.verb'), keep: t('remove.keep'), danger: true }),
  });
  const rotate = useRun<Record<string, unknown>>('secrets.rotate', retry);
  const old = d.steps && d.steps.state === 'done' && d.versions.some((v) => v.n === d.steps!.old);
  const open = d.steps && d.steps.state !== 'done';
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <h1 className="font-mono text-title font-semibold [overflow-wrap:anywhere]">{d.name}</h1>
        {d.env && <Badge tone={d.env === 'production' ? 'danger' : 'neutral'}>{t(`env.${d.env}`)}</Badge>}
        <Mark s={d} />
      </div>
      <div className="mb-6 flex flex-wrap gap-2">
        {may && <Button variant="primary" icon={RefreshCw} busy={rotate.busy} disabledReason={open && d.steps!.state !== 'failed' ? t('change.open') : undefined} onClick={() => setAt('change')}>{t('change.verb')}</Button>}
        <Button icon={Eye} disabledReason={d.hidden ? t('show.never') : can('secrets.reveal') ? undefined : t('show.denied')} onClick={() => setAt('show')}>{t('show.verb')}</Button>
        {may && <Button icon={Power} busy={off.busy} onClick={() => off.run({ secret: d.id, off: !d.off })}>{t(d.off ? 'detail.on' : 'detail.off')}</Button>}
        {may && <Button icon={Trash2} busy={remove.busy} onClick={() => remove.run({ secret: d.id, name: d.name })}>{t('remove.verb')}</Button>}
      </div>
      <div className="mb-6 flex flex-col gap-3 empty:hidden">
        {rotate.fault && <Notice tone="danger" title={rotate.fault.message} onClose={rotate.clear}>{rotate.fault.next}</Notice>}
        {d.left !== undefined && d.left <= 30 && <Notice tone={d.left < 0 ? 'danger' : 'warning'} title={t(d.left < 0 ? 'ends.over' : 'ends.soon', { days: Math.abs(d.left) })} action={may && d.left >= 0 ? { label: t('ends.later'), run: () => quiet.run({ secret: d.id, quiet: 7 }) } : undefined}>{t('ends.body')}</Notice>}
        {d.files.length > 0 && <Notice tone="warning" title={t('copies.found', { count: d.files.length })}><ul>{d.files.map((f) => <li key={f.file}><Code>{f.line ? `${display(f.file)}:${f.line}` : display(f.file)}</Code></li>)}</ul><p>{t('copies.foundBody')}</p></Notice>}
        {d.same.length > 0 && <Notice title={t('same.title')}>{d.same.map((x) => <span key={x.id} className="mr-3 inline-block"><Button small variant="quiet" onClick={() => onOpen(x.id)}>{t('same.one', { name: x.name, env: t(`env.${x.env}`) })}</Button></span>)}</Notice>}
        {d.steps && <Progressed d={d} busy={rotate.busy} onGo={(how) => rotate.go({ secret: d.id, name: d.name, how })} back={!!old} may={may} />}
      </div>
      <Section title={t('uses.title')} description={t('uses.body')} actions={may && d.project !== '' && (scope?.programs.length ?? 0) > 0 && <Button onClick={() => setAt('use')}>{t('uses.add')}</Button>}>
        {d.uses.length === 0 ? <p className="text-soft">{t(d.project ? 'uses.none' : 'uses.noneServer')}</p> : <ul className="divide-y divide-line">{d.uses.map((u) => <UseRow key={`${u.kind} ${u.target}`} d={d} u={u} may={may} />)}</ul>}
        {d.outside && <p className="mt-2 text-small text-soft">{d.origin ? t('uses.outsideBy', { origin: d.origin }) : t('uses.outside')}</p>}
      </Section>
      <Section title={t('detail.about')} actions={may && <Button onClick={() => setAt('edit')}>{t('edit.open')}</Button>}>
        <KeyValue items={[
          { label: t('col.place'), value: d.projectName || t('server') },
          { label: t('col.kind'), value: d.origin ? t('detail.kindOf', { kind: t(`kind.${d.kind}`), origin: d.origin }) : t(`kind.${d.kind}`) },
          { label: t('detail.owner'), value: d.ownerName || t('someone') },
          ...(d.note ? [{ label: t('store.note'), value: d.note }] : []),
          { label: t('store.ends'), value: d.ends ? format.date(d.ends) : t('ends.none') },
          { label: t('col.changed'), value: <Time at={d.changedAt} /> },
          { label: t('detail.used'), value: d.usedAt ? <Time at={d.usedAt} /> : t('detail.never') },
        ]} />
      </Section>
      <Section title={t('seen.title')} description={t('seen.body')}>
        {d.seen.length === 0 ? <p className="text-soft">{t('seen.none')}</p> : <ul className="divide-y divide-line">{d.seen.map((s, i) => <li key={i} className="flex flex-wrap gap-3 py-1.5"><strong>{s.person || t('someone')}</strong><Time at={s.at} /><span className="text-soft">{s.reason}</span></li>)}</ul>}
      </Section>
      {d.project !== '' && (
        <Section title={t('copies.title')} description={t('copies.body')} actions={scope?.mine && <Button icon={Search} busy={find.busy} onClick={() => find.run({ project: d.project })}>{t('copies.search')}</Button>}>
          <p className="text-soft">{d.searched ? t('copies.at', { time: format.dateTime(d.searched) }) : t('copies.notYet')}</p>
        </Section>
      )}
      {at === 'show' && <Show d={d} onClose={() => { setAt(undefined); retry(); }} />}
      {at === 'change' && <ChangeDialog d={d} busy={rotate.busy} onClose={() => setAt(undefined)} onGo={(v) => { setAt(undefined); void rotate.go({ secret: d.id, name: d.name, ...v }); }} />}
      {at === 'edit' && <Edit d={d} onClose={() => { setAt(undefined); retry(); }} />}
      {at === 'use' && scope && <Assign d={d} scope={scope} onClose={() => { setAt(undefined); retry(); }} />}
    </>
  );
}

function UseRow({ d, u, may }: { d: Detail; u: Use; may: boolean }) {
  const t = useT('scr');
  const base = { project: d.project, env: d.env, name: d.name, target: u.target };
  const drop = useAction<Record<string, unknown>>('secrets.assign', { invalidate: ['secrets.get', 'secrets.list'], done: () => t('uses.dropped'), undo: () => ({ action: 'secrets.assign', input: { ...base, form: u.form, under: u.under } }) });
  if (u.kind === 'module') return <li className="py-1.5">{u.name || t('uses.nova')}</li>;
  return (
    <li className="flex flex-wrap items-center gap-3 py-1.5">
      <span className="min-w-0 flex-1">{u.target === '*' ? t('uses.every', { project: d.projectName }) : u.name}<span className="block text-small text-soft">{t(u.form === 'file' ? 'uses.file' : 'uses.variable', { name: u.under })}</span></span>
      {u.stale ? <State tone="warning">{t('uses.stale')}</State> : u.running ? <State tone="success">{t('uses.running')}</State> : null}
      {u.stale && <Button small onClick={() => openApp('projects', { project: d.project })}>{t('uses.project')}</Button>}
      {may && <IconButton small icon={Trash2} label={t('uses.drop', { name: u.name })} onClick={() => drop.run({ ...base, remove: true })} />}
    </li>
  );
}

/** What the last guided change did, and the way on or back. */
function Progressed({ d, busy, onGo, back, may }: { d: Detail; busy: boolean; onGo: (how: 'continue' | 'back') => void; back: boolean; may: boolean }) {
  const t = useT('scr');
  const s = d.steps!;
  const tone = ({ running: 'info', stopped: 'warning', failed: 'danger', done: 'success' } as const)[s.state];
  return (
    <Notice tone={tone} title={t(`change.is.${s.state}`, { time: format.dateTime(s.at) })}>
      {s.steps.length > 0 && <ul className="my-1">{s.steps.map((x) => <li key={x.program}><State tone={({ waiting: 'off', done: 'success', failed: 'danger', undone: 'off' } as const)[x.state]}>{t(`change.step.${x.state}`, { name: x.name })}</State>{x.error && <span className="block pl-5 text-small">{x.error}</span>}</li>)}</ul>}
      {s.state === 'done' && d.outside && <p>{t('change.removeOld')}</p>}
      {may && (s.state === 'stopped' || back) && <div className="mt-2 flex gap-2">{s.state === 'stopped' && <Button small variant="primary" busy={busy} onClick={() => onGo('continue')}>{t('change.continue')}</Button>}<Button small busy={busy} onClick={() => onGo('back')}>{t('change.back')}</Button></div>}
    </Notice>
  );
}

/** The value exists only in this window and only for a short time. */
function Show({ d, onClose }: { d: Detail; onClose: () => void }) {
  const t = useT('scr');
  const [how, setHow] = useState<'copy' | 'show'>('copy');
  const [reason, setReason] = useState('');
  const [value, setValue] = useState<string>();
  const [left, setLeft] = useState(0);
  const get = useAction<Record<string, unknown>, { value: string; hide: number }>('secrets.reveal', {
    faults: 'inline', ask: () => ({ title: t('show.ask', { name: d.name }), body: t('show.askBody'), verb: t(`show.go.${how}`), keep: t('show.keep') }),
  });
  const shown = value !== undefined;
  useEffect(() => {
    if (!shown) return;
    if (left <= 0) { setValue(undefined); onClose(); return; }
    const timer = setTimeout(() => setLeft((n) => n - 1), 1000);
    return () => clearTimeout(timer);
  }, [shown, left, onClose]);
  const go = async () => {
    const o = await get.run({ secret: d.id, name: d.name, reason: reason.trim() });
    if (!o) return;
    if (how === 'show') { setValue(o.value); setLeft(o.hide); return; }
    const ok = await copyText(o.value);
    notify(ok ? { tone: 'success', text: t('show.copied', { name: d.name }) } : { tone: 'warning', text: t('show.notCopied') });
    // Browsers allow this only while the window has the focus.
    if (ok) setTimeout(() => void navigator.clipboard?.readText().then((x) => (x === o.value ? navigator.clipboard.writeText('') : undefined)).catch(() => {}), 60_000);
    onClose();
  };
  return (
    <Dialog open onClose={onClose} title={t('show.title', { name: d.name })} description={shown ? undefined : t('show.body')}>
      {shown ? (
        <div className="flex flex-col gap-3">
          <pre data-secret="" className="max-h-60 overflow-auto rounded-md border border-line bg-sunken p-3 font-mono whitespace-pre-wrap [overflow-wrap:anywhere]">{value}</pre>
          <p role="timer" className="text-soft">{t('show.left', { count: left })}</p>
          <div><Button onClick={onClose}>{t('show.hide')}</Button></div>
        </div>
      ) : (
        <Form submit={t(`show.go.${how}`)} busy={get.busy} fault={get.fault} onCancel={onClose} onSubmit={go}>
          <Field label={t('show.how')}><Segmented label={t('show.how')} value={how} onChange={setHow} options={(['copy', 'show'] as const).map((x) => ({ value: x, label: t(`show.${x}`) }))} /></Field>
          {how === 'show' && <p className="text-soft">{t('show.shared')}</p>}
          <Field label={t('show.reason')} hint={t('show.reasonHint')} required={d.reason}><TextInput value={reason} onChange={setReason} /></Field>
        </Form>
      )}
    </Dialog>
  );
}

function ChangeDialog({ d, busy, onClose, onGo }: { d: Detail; busy: boolean; onClose: () => void; onGo: (v: Record<string, unknown>) => void }) {
  const t = useT('scr');
  const [v, setV] = useState<NewValue>(d.outside ? { ...noValue, how: 'enter' } : noValue);
  const running = d.uses.filter((u) => u.running);
  return (
    <Dialog open sticky onClose={onClose} title={t('change.title', { name: d.name })}>
      <Form submit={t('change.verb')} busy={busy} onCancel={onClose} onSubmit={() => onGo(sent(v))}>
        <ol className="list-decimal pl-5">
          {d.outside && <li>{d.origin ? t('change.atOrigin', { origin: d.origin }) : t('change.atSource')}</li>}
          <li>{t('change.store')}</li>
          <li>{running.length ? t('change.restart') : t('change.nothing')}</li>
          <li>{t(d.outside ? 'change.removeOld' : 'change.keep')}</li>
        </ol>
        {running.length > 0 && <Notice tone="warning">{t('change.gap')}</Notice>}
        <ValueFields v={v} onChange={setV} only={d.outside ? ['enter', 'lines'] : undefined} />
      </Form>
    </Dialog>
  );
}

function Edit({ d, onClose }: { d: Detail; onClose: () => void }) {
  const t = useT('scr');
  const [note, setNote] = useState(d.note);
  const [ends, setEnds] = useState(d.ends?.slice(0, 10) ?? '');
  const [hidden, setHidden] = useState(d.hidden);
  const save = useAction<Record<string, unknown>>('secrets.edit', { faults: 'inline', invalidate: ['secrets.get', 'secrets.list'], onDone: onClose, done: () => t('edit.done') });
  return (
    <Dialog open sticky onClose={onClose} title={t('edit.title', { name: d.name })}>
      <Form submit={t('edit.verb')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ secret: d.id, note, ends, ...(hidden !== d.hidden && { hidden }) })}>
        <Field label={t('store.ends')} hint={t('store.endsHint')}><TextInput type="date" value={ends} onChange={setEnds} /></Field>
        <Field label={t('store.note')}><TextInput value={note} onChange={setNote} /></Field>
        {!d.hidden && <Checkbox checked={hidden} onChange={setHidden} label={t('store.hidden')} hint={t('store.hiddenHint')} />}
      </Form>
    </Dialog>
  );
}

function Assign({ d, scope, onClose }: { d: Detail; scope: Scope; onClose: () => void }) {
  const t = useT('scr');
  const [target, setTarget] = useState('*');
  const [form, setForm] = useState<'variable' | 'file'>('variable');
  const [under, setUnder] = useState(d.name);
  const save = useAction<Record<string, unknown>>('secrets.assign', { faults: 'inline', invalidate: ['secrets.get', 'secrets.list'], onDone: onClose, done: () => t('uses.done') });
  return (
    <Dialog open onClose={onClose} title={t('uses.addTitle', { name: d.name })}>
      <Form submit={t('uses.add')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ project: d.project, env: d.env, name: d.name, target, form, under })}>
        <Field label={t('uses.program')} required><Select value={target} onChange={setTarget} options={[{ value: '*', label: t('uses.every', { project: scope.name }) }, ...scope.programs.map((x) => ({ value: x.id, label: x.name }))]} /></Field>
        <Field label={t('uses.as')} hint={t(form === 'file' ? 'uses.fileHint' : 'uses.variableHint')}><Segmented label={t('uses.as')} value={form} onChange={setForm} options={[{ value: 'variable', label: t('uses.asVariable') }, { value: 'file', label: t('uses.asFile') }]} /></Field>
        <Field label={t('uses.under')} hint={t('uses.underHint')} required><TextInput mono value={under} onChange={setUnder} /></Field>
      </Form>
    </Dialog>
  );
}
