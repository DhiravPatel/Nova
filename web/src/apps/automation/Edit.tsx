import { ArrowLeft, FlaskConical, Plus, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useMe, useRun, useUnsaved, useWindow, useWish, type WishState } from '@/sdk';
import { Button, Checkbox, Choice, Combobox, Disclosure, Field, Form, IconButton, LogView, Notice, NumberInput, Page, Segmented, Select, TextArea, TextInput, Toolbar, View } from '@/ui';
import { inZone, span } from './parts.tsx';
import type { Details, Draft, Listing, Preview, Schedule, Sources, Variable } from './types.ts';

const here = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
const zones = () => ['UTC', ...Intl.supportedValuesOf('timeZone').filter((z) => z !== 'UTC')].map((z) => ({ value: z, label: z }));

interface Fields extends Draft { headers: string }

function first(l: Listing): Fields {
  return {
    name: '', what: { kind: l.commands ? 'command' : 'request', command: '', request: { method: 'GET', url: '' }, vars: [] }, when: 'every day at 03:00', zone: here(), spread: 0, missed: l.missed, headers: '',
    limits: { seconds: l.seconds, retries: l.commands ? 0 : 2, repeatable: !l.commands, overlap: 'skip', priority: 'low', must: '', mustNot: '', keepDays: l.keepDays, keepMb: 50 },
  };
}
const from = (d: Details): Fields => ({
  id: d.id, name: d.name, project: d.project, when: d.written, zone: d.zone, spread: d.spread, missed: d.missed, limits: { must: '', mustNot: '', ...d.limits },
  what: { ...d.what, request: d.what.request ?? { method: 'GET', url: '' }, command: d.what.command ?? '' }, headers: Object.entries(d.what.request?.headers ?? {}).map(([n, v]) => `${n}: ${v}`).join('\n'),
});
/** What is sent: nothing of the kinds that were not chosen. */
function draft({ headers, ...f }: Fields): Draft {
  const web = f.what.kind === 'request';
  const list = Object.fromEntries(headers.split('\n').map((l) => l.trim()).filter(Boolean).map((l) => { const i = l.indexOf(':'); return i < 0 ? [l, ''] : [l.slice(0, i).trim(), l.slice(i + 1).trim()]; }));
  return {
    ...f, name: f.name.trim(), project: f.project || undefined,
    what: { ...f.what, vars: f.what.vars.filter((v) => v.name), command: web ? undefined : f.what.command, dir: web ? undefined : f.what.dir || undefined, request: web ? { ...f.what.request!, headers: list } : undefined, source: f.what.kind === 'snippet' || f.what.kind === 'task' || f.what.kind === 'nova' ? f.what.source : undefined },
  };
}

/** A new schedule, or a change of one. */
export function Edit({ id, list }: { id: string; list: WishState<Listing> }) {
  const one = useWish<Details>('automation.get', { id }, { enabled: !!id });
  const state = { ...(id ? one : list), data: list.data && (id ? one.data : list.data) ? { list: list.data, old: id ? one.data : undefined } : undefined };
  return <View state={state} skeleton="text">{(d) => <Editor list={d.list} old={d.old} />}</View>;
}

function Editor({ list, old: latest }: { list: Listing; old?: Details }) {
  const t = useT('aut');
  const me = useMe();
  const { params, setParams } = useWindow();
  // The version that was opened: a change by others is refused when saving and does not replace what was typed.
  const [old] = useState(latest);
  const [f, setF] = useState<Fields>(() => (old ? from(old) : first(list)));
  const [begun] = useState(() => JSON.stringify(f));
  const dirty = JSON.stringify(f) !== begun;
  const put = (x: Partial<Fields>) => setF((a) => ({ ...a, ...x }));
  const what = (x: Partial<Draft['what']>) => setF((a) => ({ ...a, what: { ...a.what, ...x } }));
  const limits = (x: Partial<Draft['limits']>) => setF((a) => ({ ...a, limits: { ...a.limits, ...x } }));
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list');
  const sent = params.snippet && typeof params.project === 'string' ? params.project : undefined;
  const at = sent ?? f.project;
  const sources = useWish<Sources>('automation.sources', { ...(at && { project: at }) }, { keep: true });
  const back = () => setParams({ edit: undefined, snippet: undefined, project: undefined });
  // A snippet sends itself here with all its values (RBK-01).
  const wanted = old ? undefined : sources.data?.snippets.find((o) => o.id === params.snippet);
  useEffect(() => {
    if (!wanted) return;
    setF((a) => ({ ...a, project: sent ?? a.project, name: a.name || wanted.name, what: { ...a.what, kind: 'snippet', source: wanted.id, command: wanted.command ?? '', dir: wanted.dir ?? a.what.dir } }));
    setParams({ snippet: undefined, project: undefined }, { replace: true });
  }, [wanted, sent, setParams]);
  const save = useAction<Draft & { seen?: string }, Schedule>('automation.save', {
    faults: 'inline', done: (s) => t(old ? 'form.changed' : 'form.saved', { name: s.name }), invalidate: ['automation.list', 'automation.get'], onDone: (s) => setParams({ edit: undefined, snippet: undefined, schedule: s.id }),
    undo: (s) => (old ? { action: 'automation.save', input: { ...draft(from(old)), id: old.id } } : { action: 'automation.remove', input: { id: s.id, name: s.name } }),
  });
  useUnsaved(dirty && !save.busy ? { name: f.name || t('form.new') } : null);
  const times = useTimes(f.when, f.zone, old?.id);
  const field = String(save.fault?.data?.['field'] ?? '');
  const wrong = (n: string) => (field === n ? save.fault?.message : undefined);
  const kinds = [
    ...(list.commands ? [{ value: 'command' as const, label: t('form.command') }] : []), { value: 'request' as const, label: t('form.request') },
    ...(sources.data?.snippets.length || f.what.kind === 'snippet' ? [{ value: 'snippet' as const, label: t('form.snippet') }] : []),
    ...(sources.data?.tasks.length || f.what.kind === 'task' ? [{ value: 'task' as const, label: t('form.task') }] : []),
  ];
  const offers = f.what.kind === 'snippet' ? sources.data?.snippets : sources.data?.tasks;
  const web = f.what.kind === 'request';
  const own = f.what.kind === 'nova'; // only its module changes what it does
  const choose = (kind: Draft['what']['kind']) => {
    what({ kind, source: undefined });
    // Reading an address twice does no harm; of a command nobody knows.
    if (!old) limits(kind === 'request' ? { repeatable: true, retries: 2 } : { repeatable: false, retries: 0 });
  };
  const changesWork = old && !old.mine && JSON.stringify([draft(f).what, f.project]) !== JSON.stringify([draft(from(old)).what, old.project]);
  return (
    <Page toolbar={<Toolbar label={t('form.new')}><IconButton icon={ArrowLeft} label={t('back')} onClick={back} /><span className="min-w-0 truncate font-semibold">{old ? t('form.change', { name: old.name }) : t('form.new')}</span></Toolbar>}>
      <div className="mx-auto max-w-prose">
        <Form submit={t('form.save')} busy={save.busy} fault={save.fault} onCancel={back} onSubmit={() => save.run({ ...draft(f), ...(old && { seen: old.changed }) })}>
          <Field label={t('form.name')} hint={t('form.nameHint')} error={wrong('name')} required><TextInput value={f.name} onChange={(name) => put({ name })} /></Field>
          {own && <Notice title={f.what.command}>{t('form.own')}</Notice>}
          {!own && <Field label={t('form.kind')}><Segmented label={t('form.kind')} value={f.what.kind} onChange={choose} options={kinds} /></Field>}
          {!own && !list.commands && <p className="text-soft">{t('form.noCommands')}</p>}
          {(f.what.kind === 'snippet' || f.what.kind === 'task') && (
            <Field label={t('form.source')} error={wrong('source')} required><Select value={f.what.source ?? ''} onChange={(v) => { const o = offers?.find((x) => x.id === v); what({ source: v, command: o?.command ?? f.what.command, dir: o?.dir ?? f.what.dir }); }} options={(offers ?? []).map((o) => ({ value: o.id, label: o.name }))} /></Field>
          )}
          {web ? (
            <>
              <Field label={t('form.method')}><Select value={f.what.request!.method} onChange={(method) => { what({ request: { ...f.what.request!, method } }); if (method === 'POST' || method === 'PATCH') limits({ repeatable: false, retries: 0 }); }} options={['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE'].map((m) => ({ value: m, label: m }))} /></Field>
              <Field label={t('form.url')} hint={t('form.urlHint')} error={wrong('url')} required><TextInput mono inputMode="url" value={f.what.request!.url} onChange={(url) => what({ request: { ...f.what.request!, url } })} /></Field>
            </>
          ) : !own && <Field label={t('form.command')} hint={t('form.commandHint')} error={wrong('command')} required><TextArea mono rows={3} value={f.what.command ?? ''} onChange={(command) => what({ command, ...(f.what.source && { kind: 'command', source: undefined }) })} /></Field>}
          {!own && projects.data && projects.data.projects.length > 0 && <Field label={t('form.project')} error={wrong('project')}><Select value={f.project ?? ''} onChange={(v) => { put({ project: v || undefined }); what({ env: v ? (f.what.env ?? 'development') : undefined }); }} options={[{ value: '', label: t('form.noProject') }, ...projects.data.projects.map((p) => ({ value: p.id, label: p.name }))]} /></Field>}
          {f.project && <Field label={t('form.env')} hint={t('form.envHint')}><Segmented label={t('form.env')} value={f.what.env ?? 'development'} onChange={(env) => what({ env })} options={['development', 'test', 'production'].map((e) => ({ value: e, label: t(`env.${e}` as 'env.test') }))} /></Field>}
          {!web && !own && <Field label={t('form.dir')} hint={t('form.dirHint')} error={wrong('dir')}><TextInput mono value={f.what.dir ?? ''} onChange={(dir) => what({ dir })} /></Field>}

          <Field label={t('form.time')} hint={t('form.timeHint')} error={wrong('when') ?? (times.fault ? `${times.fault.message} ${times.fault.next}` : undefined)} required><TextInput value={f.when} onChange={(when) => put({ when })} /></Field>
          <Field label={t('form.zone')} error={wrong('zone')} required><Combobox strict value={f.zone} onChange={(zone) => put({ zone })} options={zones()} /></Field>
          <Times of={times.data} zone={f.zone} />

          <Disclosure title={t('form.more')} open={['seconds', 'retries', 'spread', 'must', 'mustNot', 'keepDays', 'keepMb', 'vars', 'headers', 'body', 'input'].includes(field)}>
            <div className="flex flex-col gap-4">
              <Field label={t('form.seconds')} error={wrong('seconds')} check={() => (f.limits.seconds >= 1 && f.limits.seconds <= 604_800 ? null : t('form.timeLimit'))}><NumberInput value={f.limits.seconds / 60} onChange={(v) => limits({ seconds: Math.round((v ?? 0) * 60) })} min={1 / 60} max={10_080} unit={t('form.unit.minutes')} /></Field>
              {!!old?.suggest && old.suggest !== f.limits.seconds && <p className="text-soft">{t('form.suggest', { time: span(old.suggest) })} <Button small onClick={() => limits({ seconds: old.suggest })}>{t('form.useSuggest')}</Button></p>}
              <Checkbox checked={f.limits.repeatable} onChange={(repeatable) => limits({ repeatable, ...(!repeatable && { retries: 0 }) })} label={t('form.repeatable')} hint={t('form.repeatableHint')} />
              {f.limits.repeatable && <Field label={t('form.retries')} hint={t('form.retriesHint')} error={wrong('retries')}><NumberInput value={f.limits.retries} onChange={(v) => limits({ retries: v ?? 0 })} min={0} max={10} unit={t('form.unit.times')} /></Field>}
              <Field label={t('form.overlap')}><Select value={f.limits.overlap} onChange={(overlap) => limits({ overlap })} options={(['skip', 'wait', 'end'] as const).map((v) => ({ value: v, label: t(`overlap.${v}`) }))} /></Field>
              <Field label={t('form.missed')}><Choice label={t('form.missed')} value={f.missed} onChange={(missed) => put({ missed })} options={(['never', 'once', 'all'] as const).map((v) => ({ value: v, label: t(`missed.${v}`) }))} /></Field>
              <Field label={t('form.priority')} hint={t('form.priorityHint')}><Segmented label={t('form.priority')} value={f.limits.priority} onChange={(priority) => limits({ priority })} options={(['low', 'normal', 'high'] as const).map((v) => ({ value: v, label: t(`priority.${v}`) }))} /></Field>
              <Field label={t('form.spread')} hint={t('form.spreadHint')} error={wrong('spread')}><NumberInput value={f.spread / 60} onChange={(v) => put({ spread: Math.round((v ?? 0) * 60) })} min={0} max={360} unit={t('form.unit.minutes')} /></Field>
              {!own && <Field label={t('form.must')} hint={t('form.wordHint')} error={wrong('must')}><TextInput value={f.limits.must ?? ''} onChange={(must) => limits({ must })} /></Field>}
              {!own && <Field label={t('form.mustNot')} error={wrong('mustNot')}><TextInput value={f.limits.mustNot ?? ''} onChange={(mustNot) => limits({ mustNot })} /></Field>}
              <Field label={t('form.keepDays')} error={wrong('keepDays')}><NumberInput value={f.limits.keepDays} onChange={(v) => limits({ keepDays: v ?? 0 })} min={1} max={730} unit={t('form.unit.days')} /></Field>
              <Field label={t('form.keepMb')} error={wrong('keepMb')}><NumberInput value={f.limits.keepMb} onChange={(v) => limits({ keepMb: v ?? 0 })} min={1} max={5000} unit={t('form.unit.mb')} /></Field>
              {web && <Field label={t('form.headers')} hint={t('form.headersHint', { example: '${TOKEN}' })} error={wrong('headers')}><TextArea mono rows={3} value={f.headers} onChange={(headers) => put({ headers })} /></Field>}
              {web && !['GET', 'HEAD'].includes(f.what.request!.method) && <Field label={t('form.body')} error={wrong('body')}><TextArea mono rows={3} value={f.what.request!.body ?? ''} onChange={(body) => what({ request: { ...f.what.request!, body } })} /></Field>}
              {!own && <Variables list={f.what.vars} onChange={(vars) => what({ vars })} error={wrong('vars')} />}
            </div>
          </Disclosure>
          {changesWork ? <Notice tone="warning">{t('form.newOwner', { owner: old.ownerName })}</Notice> : !own && (!old || old.mine) && <p className="text-soft">{t('form.as', { account: me.person.account })}</p>}
          {!own && <Try of={draft(f)} disabled={!f.name.trim() || (web ? !f.what.request!.url : !f.what.command?.trim())} />}
        </Form>
      </div>
    </Page>
  );
}

/** The next times for what is typed, asked a moment after the last key. */
function useTimes(when: string, zone: string, id?: string) {
  const [asked, setAsked] = useState({ when, zone });
  useEffect(() => {
    const x = setTimeout(() => setAsked({ when, zone }), 300);
    return () => clearTimeout(x);
  }, [when, zone]);
  return useWish<Preview>('automation.preview', { ...asked, ...(id && { id }) }, { enabled: !!asked.when.trim() && !!asked.zone });
}

function Times({ of: p, zone }: { of?: Preview; zone: string }) {
  const t = useT('aut');
  if (!p) return null;
  return (
    <div className="flex flex-col gap-2" aria-live="polite">
      {p.start ? <p>{t('form.startsWith')}</p> : <div><p className="font-semibold">{t('form.next')}</p><p className="text-soft">{p.words}</p><ul>{p.times.map((x) => <li key={x}>{inZone(x, zone)}</li>)}</ul></div>}
      {p.close.map((c) => <Notice key={c.name} tone="warning" title={t('form.close', { name: c.name, time: format.duration(c.usualMs) })}>{t('form.closeBody')}</Notice>)}
    </div>
  );
}

function Variables({ list, onChange, error }: { list: Variable[]; onChange: (l: Variable[]) => void; error?: string }) {
  const t = useT('aut');
  const set = (i: number, x: Partial<Variable>) => onChange(list.map((v, n) => (n === i ? { ...v, ...x } : v)));
  return (
    <fieldset className="flex flex-col gap-3">
      <legend className="font-semibold">{t('form.vars')}</legend>
      <p className="text-soft">{t('form.varsHint')}</p>
      {error && <Notice tone="danger">{error}</Notice>}
      {list.map((v, i) => (
        <div key={i} className="flex flex-col gap-2 border-b border-line pb-3">
          <div className="flex items-end gap-2">
            <div className="min-w-0 flex-1"><Field label={t('form.varName')}><TextInput mono value={v.name} onChange={(name) => set(i, { name })} /></Field></div>
            <div className="min-w-0 flex-1"><Field label={t('form.varValue')}><TextInput mono value={v.value} onChange={(value) => set(i, { value })} /></Field></div>
            <IconButton icon={Trash2} label={t('form.varRemove', { name: v.name })} onClick={() => onChange(list.filter((_, n) => n !== i))} />
          </div>
          <Checkbox checked={!!v.ask} onChange={(ask) => set(i, { ask })} label={t('form.varAsk')} />
        </div>
      ))}
      <div><Button small icon={Plus} onClick={() => onChange([...list, { name: '', value: '' }])}>{t('form.varAdd')}</Button></div>
    </fieldset>
  );
}

/** A real run in the surroundings of the later schedule, which finds what differs from a terminal (AUT-01). */
function Try({ of, disabled }: { of: Draft; disabled: boolean }) {
  const t = useT('aut');
  const [done, setDone] = useState<{ trial: string; ms: number } | null>(null);
  const run = useRun<Draft, { trial: string; ms: number }>('automation.try', (o) => setDone(o));
  const trial = done?.trial ?? String((run.fault?.data?.['trial'] as string | undefined) ?? '');
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-3">
        <Button icon={FlaskConical} busy={run.busy} disabledReason={disabled ? t('form.commandHint') : undefined} onClick={() => { setDone(null); void run.go(of); }}>{t('form.try')}</Button>
        <span className="min-w-0 flex-1 text-soft">{t('form.tryHint')}</span>
      </div>
      {done && <Notice tone="success" title={t('form.tried')}>{t('form.triedTime', { time: format.duration(done.ms) })}</Notice>}
      {run.fault && <Notice tone="danger" title={run.fault.message}>{run.fault.next}</Notice>}
      {trial && <div className="h-64 rounded-md border border-line"><LogView key={trial} label={t('form.tryLog')} fileName="trial" stream="automation.try.log" input={{ trial }} empty={{ title: t('form.tryEmpty') }} /></div>}
    </div>
  );
}
