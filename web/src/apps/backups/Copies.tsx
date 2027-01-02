import { ArrowLeft, DatabaseBackup, FolderOpen, FolderSync, Lock, LockOpen, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, listApps, notifyFault, openApp, useAction, useWindow, useWish, wish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Bytes, Empty, KeyValue, List, Notice, Page, Section, Select, State, Time, Toolbar, View } from '@/ui';
import { RestoreProject } from './Restore.tsx';
import type { Copies, Copy, Fate, Overview, Part } from './types.ts';
import { CopyMark, isVolume, live, targetName, useExpected, useGo, useProjects } from './work.tsx';

/** "Only 90 percent of the usual files are left", as a sentence. */
function unusualWords(t: T, u: string) {
  const [kind, n] = u.split(':') as [string, string?];
  return t(t.has(`unusual.${kind}`) ? `unusual.${kind}` : 'unusual.other', { n: Number(n ?? 0) });
}
const protectWords = (t: T, why: string) => (why === 'attack' || why === 'person' ? t(`protect.${why}`) : t('protect.why', { why }));
const fateWords = (t: T, f: Fate | undefined, c: Copy) => (c.until && f?.why === 'until' ? t('fate.untilDate', { date: format.date(c.until) }) : f ? t(t.has(`fate.${f.why}`) ? `fate.${f.why}` : 'fate.other') : null);

/** A window of the databases may show something else. */
const clear = { db: undefined, file: undefined, tab: undefined, query: undefined, connect: undefined, install: undefined, admit: undefined };

/** All copies, the newest first: of everything, of one plan, or those that contain a project. */
export function Timeline({ o, plan, project }: { o: Overview; plan?: string; project?: string }) {
  const t = useT('bkp');
  const go = useGo();
  const projects = useProjects(o);
  const input = { ...(plan && { plan }), ...(project && { project }), limit: 50 };
  const state = useWish<Copies>('backups.copies', input, { on: live, keep: true });
  const [older, setOlder] = useState<{ copies: Copy[]; more: boolean }>();
  const [busy, setBusy] = useState(false);
  const fresh = state.data?.copies ?? [];
  const all = [...fresh, ...(older?.copies ?? []).filter((c) => !fresh.some((x) => x.id === c.id))];
  const next = async () => {
    setBusy(true);
    try {
      const out = await wish<Copies>('backups.copies', { ...input, before: all.at(-1)!.at }, { reading: true });
      setOlder((l) => ({ copies: [...(l?.copies ?? []), ...out.copies], more: out.more }));
    } catch (e) {
      notifyFault(e);
    }
    setBusy(false);
  };
  const value = plan ? `plan ${plan}` : project ? `project ${project}` : '';
  return (
    <Page toolbar={
      <Toolbar label={t('copies.title')}>
        <span className="w-64 max-w-full"><Select label={t('copies.of')} value={value} onChange={(v) => { const [kind, id] = v.split(' '); go({ tab: 'copies', ...(kind && { [kind]: id }) }); }}
          options={[{ value: '', label: t('copies.all') }, ...o.plans.map((p) => ({ value: `plan ${p.id}`, label: t('run.plan', { name: p.name }) })), ...projects.map((p) => ({ value: `project ${p.id}`, label: t('run.project', { name: p.name }) }))]} /></span>
      </Toolbar>
    }>
      <View state={state} isEmpty={() => all.length === 0} empty={{ title: t(project ? 'copies.noneOf' : 'copies.none'), body: t('copies.noneBody') }}>
        {(d) => (
          <div className="h-full overflow-y-auto">
            <List label={t('copies.title')} items={all} itemKey={(c) => c.id} onOpen={(c) => go({ copy: c.id })} render={(c) => <Row c={c} fate={d.fates[c.id]} plan={plan ? undefined : o.plans.find((p) => p.id === c.plan)?.name} />} />
            {(older ? older.more : d.more) && <div className="p-(--pad)"><Button busy={busy} onClick={next}>{t('copies.older')}</Button></div>}
          </div>
        )}
      </View>
    </Page>
  );
}

function Row({ c, fate, plan }: { c: Copy; fate?: Fate; plan?: string }) {
  const t = useT('bkp');
  return (
    <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
      <span className="font-semibold tabular-nums">{c.name}</span>
      <CopyMark copy={c} />
      <span className="text-soft"><Time at={c.at} /></span>
      {c.state !== 'running' && <span className="text-soft">{t('copies.size', { size: format.bytes(c.raw), fresh: format.bytes(c.new) })}</span>}
      {c.unusual && !c.seen && <Badge tone="warning">{t('unusual.mark')}</Badge>}
      {c.protect && <Badge>{t('protect.mark')}</Badge>}
      {plan && <span className="text-soft">{plan}</span>}
      {c.note && <span className="min-w-0 [overflow-wrap:anywhere]">{c.note}</span>}
      {fate && !fate.stays && <span className="w-full text-small text-soft">{fateWords(t, fate, c)}</span>}
    </span>
  );
}

/** One copy: what is in it, where it lies, how long it stays, and what can be brought back. */
export function CopyPage({ id, o }: { id: string; o: Overview }) {
  const t = useT('bkp');
  const go = useGo();
  const state = useWish<Copies>('backups.copies', { copy: id }, { on: live, keep: true });
  const back = { label: t('copies.back'), run: () => go({ tab: 'copies' }) };
  return (
    <View state={state} isEmpty={(d) => !d.copies.some((c) => c.id === id)} empty={{ title: t('copy.gone'), body: t('copy.goneBody'), action: back }}>
      {(d) => <Inside c={d.copies.find((c) => c.id === id)!} o={o} />}
    </View>
  );
}

function Inside({ c, o }: { c: Copy; o: Overview }) {
  const t = useT('bkp');
  const go = useGo();
  const { setTitle } = useWindow();
  const [part, setPart] = useState<Part>();
  const rule = useWish<Copies>('backups.copies', { plan: c.plan, limit: 1 }, { on: live, enabled: !!c.plan });
  const invalidate = ['backups.copies', 'backups.overview'];
  const protect = useAction<{ copy: string; on: boolean }>('backups.copy.protect', { invalidate, done: (_, i) => t(i.on ? 'protect.done' : 'protect.over'), undo: (_, i) => ({ action: 'backups.copy.protect', input: { ...i, on: !i.on } }) });
  const known = useExpected();
  const remove = useAction<{ copy: string; name: string }>('backups.copy.remove', {
    invalidate, onDone: () => go({ tab: 'copies', plan: c.plan }), done: (_, i) => t('copy.removed', { name: i.name }),
    ask: (i) => ({ title: t('copy.removeAsk', { name: i.name }), body: t('copy.removeBody'), verb: t('copy.remove'), keep: t('copy.keep'), danger: true }),
  });
  useEffect(() => {
    setTitle(c.name);
    return () => setTitle('');
  }, [c.name, setTitle]);
  const may = can('backups.manage');
  const over = c.state !== 'running';
  const readable = over && c.state !== 'removed';
  const fate = fateWords(t, rule.data?.fates[c.id], c);
  const plan = o.plans.find((p) => p.id === c.plan);
  return (
    <Page padded toolbar={
      <Toolbar label={c.name}>
        <Button icon={ArrowLeft} onClick={() => go({ tab: 'copies', plan: c.plan })}>{t('copies.back')}</Button>
        <Toolbar.Space />
        {may && over && <Button icon={c.protect ? LockOpen : Lock} busy={protect.busy} onClick={() => protect.run({ copy: c.id, on: !c.protect })}>{t(c.protect ? 'protect.end' : 'protect.go')}</Button>}
        {may && over && <Button icon={Trash2} busy={remove.busy} disabledReason={c.protect ? t('protect.first') : undefined} onClick={() => remove.run({ copy: c.id, name: c.name })}>{t('copy.remove')}</Button>}
      </Toolbar>
    }>
      <div className="mb-4 flex flex-wrap items-center gap-3"><h1 className="text-title font-semibold tabular-nums">{t('copy.title', { name: c.name })}</h1><CopyMark copy={c} /></div>
      <div className="mb-6 flex flex-col gap-3 empty:hidden">
        {c.error && <Notice tone={c.state === 'damaged' ? 'danger' : 'warning'} title={c.error.message}>{c.error.next}</Notice>}
        {c.unusual && !c.seen && <Notice tone="warning" title={unusualWords(t, c.unusual)} action={may && c.plan ? { label: t('unusual.known'), run: () => known.run({ plan: c.plan!, on: false }) } : undefined}>{t('unusual.body')}</Notice>}
      </div>
      <Section title={t('copy.contains')}>
        <ul className="divide-y divide-line">
          {c.parts.map((p) => (
            <li key={`${p.kind} ${p.id}`} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2">
              <div className="min-w-0 flex-1 basis-56">
                <p className="font-semibold [overflow-wrap:anywhere]">{p.kind === 'records' ? t('kind.records') : p.kind === 'database' ? t(isVolume(p.id) ? 'part.volume' : 'part.database', { name: display(p.name) }) : display(p.kind === 'folder' ? (p.dir ?? p.name) : p.name)}</p>
                {p.error ? <State tone="danger">{t('part.missing', { why: p.error.message })}</State> : p.kind === 'database' ? <p className="text-soft">{p.version && !isVolume(p.id) && `${t('part.version', { version: p.version })} · `}{format.bytes(p.bytes)}</p> : <p className="text-soft">{t('part.facts', { count: p.files, size: format.bytes(p.bytes) })}{p.databases > 0 && ` ${t('part.databases', { count: p.databases })}`}</p>}
                {p.failed > 0 && <State tone="warning">{t('part.failed', { count: p.failed })}</State>}
                {p.changed > 0 && <p className="text-small text-soft">{t('part.changed', { count: p.changed })}</p>}
                {p.kind === 'records' && <p className="text-small text-soft">{t('part.records')}</p>}
              </div>
              {!p.error && isVolume(p.id) && readable && can('backups.restore') && can('volumes.manage') && <Button icon={DatabaseBackup} onClick={() => openApp('containers', { section: 'volumes', volume: undefined, restore: p.id.slice('volume-'.length), copy: c.id })}>{t('part.restoreVolume')}</Button>}
              {!p.error && p.kind === 'database' && !isVolume(p.id) && readable && can('backups.restore') && listApps().some((a) => a.id === 'databases') && <Button icon={DatabaseBackup} onClick={() => openApp('databases', { ...clear, restore: p.id, copy: c.id })}>{t('part.restore')}</Button>}
              {!p.error && readable && p.kind !== 'records' && p.kind !== 'database' && <div className="flex flex-wrap gap-2">
                <Button icon={FolderOpen} onClick={() => go({ copy: c.id, kind: p.kind, part: p.id })}>{t('browse.open')}</Button>
                {p.kind === 'project' && can('backups.restore') && <Button icon={FolderSync} onClick={() => setPart(p)}>{t('project.open')}</Button>}
              </div>}
            </li>
          ))}
        </ul>
        {c.parts.length === 0 && <Empty title={t(over ? 'copy.empty' : 'copy.state.running')} />}
      </Section>
      <Section title={t('copy.about')}>
        <KeyValue items={[
          ...(plan ? [{ label: t('copy.plan'), value: plan.name }] : []),
          { label: t('copy.why'), value: t(t.has(`copy.because.${c.why}`) ? `copy.because.${c.why}` : 'copy.because.other') },
          ...(c.note ? [{ label: t('copy.note'), value: c.note }] : []),
          ...(over ? [{ label: t('copy.size'), value: <><Bytes value={c.raw} /> · {t('copy.new', { size: format.bytes(c.new) })}</> }] : []),
          ...(c.ended ? [{ label: t('copy.took'), value: format.duration(Date.parse(c.ended) - Date.parse(c.at)) }] : []),
          { label: t('copy.tested'), value: c.tested ? <Time at={c.tested} /> : t('never') },
          ...(fate || c.protect ? [{ label: t('copy.fate'), value: c.protect ? protectWords(t, c.protect) : fate }] : []),
        ]} />
      </Section>
      {c.held.length > 0 && (
        <Section title={t('copy.places')}>
          <ul>{c.held.map((h) => <li key={h.target} className="flex flex-wrap gap-x-3"><State tone={{ there: 'success', absent: 'warning', gone: 'off', kept: 'info' }[h.state] as 'success'}>{t(`held.${h.state}`)}</State><span>{targetName(t, o.targets, h.target)}</span>{h.error && <span className="text-soft">{h.error}</span>}</li>)}</ul>
        </Section>
      )}
      {part && <RestoreProject c={c} part={part} known={o.open.concat(o.plans.flatMap((p) => p.covers ?? [])).some((x) => x.kind === 'project' && x.id === part.id)} onClose={() => setPart(undefined)} />}
    </Page>
  );
}
