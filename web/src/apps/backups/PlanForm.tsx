import { FolderPlus, Trash2 } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { format, toFault, useAction, useMe, useWish, wish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Bytes, Button, Checkbox, Choice, Dialog, Disclosure, Field, Form, IconButton, Notice, NumberInput, Segmented, Select, TextArea, TextInput } from '@/ui';
import { KeepFields } from './Keep.tsx';
import type { Estimate, Every, Folder, Keep, Often, Overview, Plan, PlanOut, Size } from './types.ts';
import { clock, isVolume, keepWords, targetName, useProjects } from './work.tsx';

interface Thing { key: string; name: string; input: { project: string } | { folder: Folder } }

/** Measures one thing after the other, so that a slow one does not hold up what is known already. */
function useSizes(things: Thing[], on: boolean) {
  const [sizes, setSizes] = useState<Record<string, Size | Fault>>({});
  const known = useRef(new Set<string>());
  const list = useRef(things);
  list.current = things;
  const keys = things.map((x) => x.key).join('\n');
  useEffect(() => {
    if (!on) return;
    const stop = new AbortController();
    void (async () => {
      for (const x of list.current) {
        if (stop.signal.aborted) return;
        if (known.current.has(x.key)) continue;
        let got: Size | Fault;
        try {
          got = await wish<Size>('backups.size', x.input, { signal: stop.signal, reading: true });
        } catch (e) {
          got = toFault(e);
        }
        if (stop.signal.aborted) return;
        known.current.add(x.key);
        setSizes((s) => ({ ...s, [x.key]: got }));
      }
    })();
    return () => stop.abort();
  }, [keys, on]);
  return sizes;
}
const measured = (x: Size | Fault | undefined): x is Size => !!x && 'bytes' in x;

export function PlanForm({ o, plan, onDone, onCancel }: { o: Overview; plan?: Plan; onDone: () => void; onCancel?: () => void }) {
  const t = useT('bkp');
  const account = useMe()?.person.account ?? '';
  const projects = useProjects(o);
  const servers = useProjects(o, 'database');
  const [name, setName] = useState(plan?.name ?? (o.plans.length ? '' : t('plan.first')));
  const [everything, setEverything] = useState(plan?.everything ?? o.plans.length === 0);
  const [chosen, setChosen] = useState<string[]>(plan?.projects ?? (o.plans.length ? o.open.filter((x) => x.kind === 'project').map((x) => x.id) : []));
  const [databases, setDatabases] = useState<string[]>(plan ? (plan.databases ?? []) : o.plans.length ? o.open.filter((x) => x.kind === 'database').map((x) => x.id) : []);
  const [folders, setFolders] = useState<Folder[]>(plan?.folders ?? []);
  const [records, setRecords] = useState(plan?.records ?? o.plans.length === 0);
  const [targets, setTargets] = useState<string[]>(plan?.targets ?? o.targets.map((x) => x.id));
  const [every, setEvery] = useState<Every>(plan?.every ?? 'day');
  // Without a choice, the server takes a quiet time.
  const [at, setAt] = useState(plan ? String(plan.at) : '');
  const [weekday, setWeekday] = useState(String(plan?.weekday ?? 0));
  const [keep, setKeep] = useState<Keep>(o.usual);
  // Untouched, the plan takes the keeping times of the settings.
  const [own, setOwn] = useState(false);
  const [test, setTest] = useState<Often | ''>(plan?.test ?? '');
  const [missing, setMissing] = useState<number | null>(plan?.missing ?? null);
  const [unusual, setUnusual] = useState<number | null>(plan?.unusual ?? 50);
  const [adding, setAdding] = useState(false);
  const [measure, setMeasure] = useState(!plan);
  const save = useAction<Record<string, unknown>, PlanOut>('backups.plan.set', {
    faults: 'inline', invalidate: ['backups.overview', 'backups.copies'], onDone, done: (out) => t(plan ? 'plan.saved' : out.job ? 'plan.began' : 'plan.made', { name: out.plan.name }),
    undo: (out) => (out.before ? { action: 'backups.plan.back', input: { plan: out.before } } : null),
  });

  const folderKey = (f: Folder) => `folder ${f.account} ${f.dir} ${f.all ? 1 : 0} ${(f.skip ?? []).join(' ')}`;
  const things: Thing[] = [
    ...projects.map((p) => ({ key: `project ${p.id}`, name: p.name, input: { project: p.id } })),
    // Only the person with the account may have a folder measured.
    ...folders.filter((f) => f.account === account).map((f) => ({ key: folderKey(f), name: f.dir, input: { folder: f } })),
  ];
  const sizes = useSizes(things, measure);
  const included = things.filter((x) => !('project' in x.input) || everything || chosen.includes(x.input.project));
  const ready = included.map((x) => sizes[x.key]).filter(measured);
  const bytes = ready.reduce((n, s) => n + s.bytes, 0);
  const waiting = measure && included.some((x) => !sizes[x.key]);
  const estimate = useWish<Estimate>('backups.estimate', { bytes, keep: plan?.keep ?? keep, targets }, { enabled: bytes > 0 && targets.length > 0 && !waiting, keep: true });
  const left = ready.flatMap((s) => (s.left ?? []).map((l) => ({ ...l, of: s.name })));

  const size = (key: string) => {
    if (!measure) return null;
    const s = sizes[key];
    if (!s) return <span className="text-soft">{t('size.measuring')}</span>;
    if (!measured(s)) return <span className="text-warning">{t('size.unknown', { why: s.message })}</span>;
    return <span className="text-soft">{s.partial ? t('size.least', { size: format.bytes(s.bytes) }) : <Bytes value={s.bytes} />}</span>;
  };
  const toggle = (l: string[], id: string, on: boolean) => (on ? [...l, id] : l.filter((x) => x !== id));
  const times = [...new Set([...Array.from({ length: 48 }, (_, i) => i * 30), ...(at ? [Number(at)] : [])])].sort((a, b) => a - b);
  const nothing = !everything && !records && chosen.length + folders.length + databases.length === 0;
  const send = () => save.run({
    ...(plan && { plan: plan.id }), name: name.trim(), everything, projects: everything ? [] : chosen, folders, databases: everything ? [] : databases, records, targets, every, weekday: Number(weekday), ...(at && { at: Number(at) }), ...(!plan && own && { keep }),
    ...(test && { test }), ...(missing && (every === (plan?.every ?? 'day') || missing !== plan?.missing) && { missing }), ...(unusual && { unusual }),
  });
  return (
    <>
      <Form submit={t(plan ? 'plan.save' : 'plan.create')} busy={save.busy} fault={save.fault} onCancel={onCancel} onSubmit={send}>
        <Field label={t('plan.name')} required><TextInput value={name} onChange={setName} maxLength={60} /></Field>
        <Field label={t('what.title')} required check={() => (nothing ? t('what.nothing') : null)}>
          <Choice label={t('what.title')} value={everything ? 'all' : 'some'} onChange={(v) => setEverything(v === 'all')} options={[{ value: 'all', label: t('what.all'), hint: t('what.allHint') }, { value: 'some', label: t('what.some'), hint: t('what.someHint') }]} />
        </Field>
        <ul className="divide-y divide-line rounded-md border border-line px-3">
          {projects.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center justify-between gap-x-3 py-1.5">
              {everything ? <span className="min-w-0 [overflow-wrap:anywhere]">{p.name}</span> : <Checkbox label={p.name} checked={chosen.includes(p.id)} onChange={(v) => setChosen(toggle(chosen, p.id, v))} />}
              {size(`project ${p.id}`)}
            </li>
          ))}
          {folders.map((f) => (
            <li key={folderKey(f)} className="flex flex-wrap items-center justify-between gap-x-3 py-1.5">
              <span className="min-w-0 [overflow-wrap:anywhere]">{display(f.dir)}</span>
              <span className="flex items-center gap-2">{f.account === account ? size(folderKey(f)) : <span className="text-soft">{f.account}</span>}<IconButton small icon={Trash2} label={t('folder.drop', { name: display(f.dir) })} onClick={() => setFolders(folders.filter((x) => x !== f))} /></span>
            </li>
          ))}
          {servers.map((d) => (
            <li key={`database ${d.id}`} className="py-1.5">
              {everything ? <span className="[overflow-wrap:anywhere]">{t(isVolume(d.id) ? 'part.volume' : 'what.database', { name: display(d.name) })}</span> : <Checkbox label={t(isVolume(d.id) ? 'part.volume' : 'what.database', { name: display(d.name) })} hint={t(isVolume(d.id) ? 'what.volumeHint' : 'what.databaseHint')} checked={databases.includes(d.id)} onChange={(v) => setDatabases(toggle(databases, d.id, v))} />}
            </li>
          ))}
          <li className="py-1.5"><Checkbox label={t('kind.records')} hint={t('what.recordsHint')} checked={records} onChange={setRecords} /></li>
        </ul>
        <div className="flex flex-wrap gap-2">
          {account && <Button icon={FolderPlus} onClick={() => setAdding(true)}>{t('folder.add')}</Button>}
          {!measure && <Button onClick={() => setMeasure(true)}>{t('size.measure')}</Button>}
        </div>
        {left.length > 0 && (
          <Disclosure title={t('left.title', { size: format.bytes(left.reduce((n, l) => n + Math.max(0, l.bytes), 0)) })}>
            <p className="mb-1 text-soft">{t('left.body')}</p>
            <ul>{left.slice(0, 40).map((l, i) => <li key={i} className="[overflow-wrap:anywhere]">{l.path ? `${l.of}: ${display(l.path)}` : t('left.rest', { name: l.of })} · {t(t.has(`left.${l.why}`) ? `left.${l.why}` : 'left.other')} · <Bytes value={l.bytes} /></li>)}</ul>
            {left.length > 40 && <p>{t('left.more', { count: left.length - 40 })}</p>}
          </Disclosure>
        )}
        <Field label={t('plan.where')} hint={targets.length === 1 ? t('where.two') : undefined} required check={() => (targets.length ? null : t('where.nothing'))}>
          <div role="group" aria-label={t('plan.where')}>{o.targets.map((x) => <Checkbox key={x.id} label={x.name} checked={targets.includes(x.id)} onChange={(v) => setTargets(toggle(targets, x.id, v))} />)}</div>
        </Field>
        <Field label={t('plan.when')} hint={t('when.hint')} required>
          <Segmented<Every> label={t('plan.when')} value={every} onChange={setEvery} options={(['hour', 'day', 'week'] as const).map((value) => ({ value, label: t(`every.${value}`) }))} />
        </Field>
        {every === 'week' && <Field label={t('when.day')} required><Select value={weekday} onChange={setWeekday} options={['1', '2', '3', '4', '5', '6', '0'].map((value) => ({ value, label: t(`day.${value}`) }))} /></Field>}
        {every !== 'hour' && <Field label={t('when.time')} required><Select value={at} onChange={setAt} options={[...(plan ? [] : [{ value: '', label: t('when.quiet') }]), ...times.map((x) => ({ value: String(x), label: clock(x) }))]} /></Field>}
        {!plan && (
          <Field label={t('keep.title')} hint={own ? undefined : keepWords(t, o.usual)} required>
            <Segmented label={t('keep.title')} value={own ? 'own' : 'usual'} onChange={(v) => { setOwn(v === 'own'); setKeep(o.usual); }} options={[{ value: 'usual', label: t('keep.usual') }, { value: 'own', label: t('keep.own') }]} />
          </Field>
        )}
        {!plan && own && <KeepFields keep={keep} onChange={setKeep} />}
        <Disclosure title={t('plan.more')}>
          <div className="flex flex-col gap-4">
            <Field label={t('test.often')} hint={t('test.oftenHint')}><Select<Often | ''> value={test} onChange={setTest} options={[...(plan ? [] : [{ value: '' as const, label: t('often.usual') }]), ...(['week', 'month', 'quarter', ...(plan?.test === 'never' ? ['never' as const] : [])] as const).map((value) => ({ value, label: t(`often.${value}`) }))]} /></Field>
            <Field label={t('plan.missing')} hint={t('plan.missingHint')}><NumberInput min={1} max={744} unit={t('unit.hours')} value={missing} onChange={setMissing} /></Field>
            <Field label={t('plan.unusual')} hint={t('plan.unusualHint')}><NumberInput min={10} max={100} unit="%" value={unusual} onChange={setUnusual} /></Field>
          </div>
        </Disclosure>
        {estimate.data && bytes > 0 && targets.length > 0 && !waiting && (
          <Notice tone={estimate.data.short ? 'warning' : 'info'} title={t('estimate.first', { size: format.bytes(estimate.data.first) })}>
            <p>{t('estimate.all', { size: format.bytes(estimate.data.all) })}{estimate.data.seconds > 0 && ` ${t('estimate.time', { time: format.duration(estimate.data.seconds * 1000) })}`}</p>
            {estimate.data.short && <p>{t('estimate.short', { target: targetName(t, o.targets, estimate.data.short.target), count: estimate.data.short.days })}</p>}
          </Notice>
        )}
      </Form>
      {adding && <AddFolder account={account} onClose={() => setAdding(false)} onAdd={(f) => { setFolders([...folders.filter((x) => x.account !== f.account || x.dir !== f.dir), f]); setAdding(false); }} />}
    </>
  );
}

function AddFolder({ account, onAdd, onClose }: { account: string; onAdd: (f: Folder) => void; onClose: () => void }) {
  const t = useT('bkp');
  const [dir, setDir] = useState('');
  const [skip, setSkip] = useState('');
  const [all, setAll] = useState(false);
  const lines = skip.split('\n').map((x) => x.trim().replace(/^\/+/, '')).filter(Boolean);
  return (
    <Dialog open onClose={onClose} title={t('folder.add')} description={t('folder.body', { account })}>
      <Form submit={t('folder.add')} onCancel={onClose} onSubmit={() => onAdd({ account, dir: dir.trim().replace(/\/+$/, ''), ...(lines.length && { skip: lines }), ...(all && { all }) })}>
        <Field label={t('folder.path')} hint={t('folder.pathHint')} required check={() => (/^\/[^/]/.test(dir.trim()) ? null : t('folder.wrong'))}><TextInput mono value={dir} onChange={setDir} autoFocus /></Field>
        <Field label={t('folder.skip')} hint={t('folder.skipHint')}><TextArea mono rows={3} value={skip} onChange={setSkip} /></Field>
        <Checkbox label={t('folder.all')} hint={t('folder.allHint')} checked={all} onChange={setAll} />
      </Form>
    </Dialog>
  );
}
