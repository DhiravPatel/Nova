import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Code, Dialog, Disclosure, Notice, Page, Section, Select, State as Mark, Table, View } from '@/ui';
import { PythonEnvironment } from './PythonEnvironment.tsx';
import { ProjectSupport } from './Support.tsx';
import type { DepSet, DepsOut, Need, Needs, Project, Runtimes } from './types.ts';
import { Weaknesses } from './Weaknesses.tsx';

/** The versions of the languages and the packages of a project. */
export function Dependencies({ p }: { p: Project }) {
  const t = useT('prj');
  const state = useWish<Needs>('projects.runtimes', { project: p.id }, { on: ['project.*', 'file.*'], keep: true });
  return (
    <Page padded>
      <View state={state} isEmpty={(n) => !n.needs.length && !n.sets.length} empty={{ title: t('deps.none'), body: t('deps.noneBody') }}>
        {(n) => (
          <>
            {n.needs.length > 0 && <Section title={t('deps.languages')} description={t('deps.languagesBody')}><div className="flex flex-col gap-3">{n.needs.map((x) => <Language key={x.lang} p={p} need={x} />)}</div><ProjectSupport project={p.id} /></Section>}
            {n.env && <PythonEnvironment key={`${n.env.place} ${n.env.state}`} p={p} env={n.env} retry={state.retry} />}
            {n.sets.map((x) => <Packages key={x.manager} p={p} set={x} last={n.last[x.manager]} confined={n.confined} retry={state.retry} />)}
            {n.sets.length > 0 && <Weaknesses p={p} />}
          </>
        )}
      </View>
    </Page>
  );
}

function Language({ p, need: n }: { p: Project; need: Need }) {
  const t = useT('prj');
  const all = useWish<Runtimes>('runtimes.list', {}, { on: 'project.*' });
  const set = useAction<{ project: string; lang: string; version: string }, { before: unknown[] }>('projects.runtimes.set', {
    invalidate: 'projects.runtimes', done: (_, i) => t('deps.versionSet', { version: i.version }), undo: (o, i) => ({ action: 'projects.runtimes.set', input: { ...i, undo: o.before } }),
  });
  const install = useRun<{ lang: string; version: string }>('runtimes.install');
  const here = all.data?.installed.filter((v) => v.lang === n.lang && !v.system).map((v) => v.version) ?? [];
  return (
    <div className="rounded-md border border-line p-3">
      <div className="flex flex-wrap items-center gap-3">
        <strong>{n.name}</strong>
        {n.use ? <Mark tone="success">{n.use}</Mark> : <Mark tone="warning">{t('home.lacks', { name: n.get ?? n.wish })}</Mark>}
        {n.file && <span className="text-small text-soft">{t('deps.from', { file: display(n.file), wish: n.wish })}</span>}
        <span className="flex-1" />
        {!n.use && n.get && can('runtimes.install') && <Button small busy={install.busy} onClick={() => install.go({ lang: n.lang, version: n.get! })}>{t('runtimes.install', { version: n.get })}</Button>}
        {here.length > 0 && can('projects.edit') && <span className="w-40"><Select label={t('deps.version', { name: n.name })} value={here.includes(n.use ?? '') ? n.use! : ''} onChange={(version) => version && set.run({ project: p.id, lang: n.lang, version })} options={[...(here.includes(n.use ?? '') ? [] : [{ value: '', label: t('deps.choose') }]), ...here.map((v) => ({ value: v, label: v }))]} /></span>}
      </div>
      {install.fault && <div className="mt-2"><Notice tone="danger" title={install.fault.message} onClose={install.clear}>{install.fault.next}</Notice></div>}
      {n.clash && <div className="mt-2"><Notice tone="warning" title={t('deps.clash')}>{n.files.map((f) => t('deps.says', { file: display(f.file), text: display(f.text) })).join(' ')} {t('deps.clashBody')}</Notice></div>}
    </div>
  );
}

type In = { project: string; manager: string; mode?: string; plan?: string; allow?: string[]; gentle?: boolean };
interface Change { name: string; from?: string; to?: string }

function Packages({ p, set, last, confined, retry }: { p: Project; set: DepSet; last: DepsOut | undefined; confined: boolean; retry: () => void }) {
  const t = useT('prj');
  const run = useRun<In, DepsOut>('projects.dependencies.install', retry);
  const [updates, setUpdates] = useState<{ plan: string; changes: Change[] }>();
  const look = useAction<{ project: string; manager: string; mode: string }, { plan: string; changes: Change[] }>('projects.dependencies.plan', { onDone: setUpdates });
  const back = useAction<{ project: string; manager: string }>('projects.dependencies.restore', { done: () => t('deps.restored'), invalidate: 'projects.runtimes' });
  const [allow, setAllow] = useState<string[]>([]);
  const [gentle, setGentle] = useState(false);
  const base = { project: p.id, manager: set.manager };
  const may = can('projects.run') && set.works;
  const go = (more: Partial<In> = {}) => run.go({ ...base, ...(gentle && { gentle }), ...more });
  const f = run.fault;
  return (
    <Section title={t('deps.packages', { manager: set.manager })} description={set.lock ? t('deps.locked', { file: display(set.lock) }) : t('deps.unlocked', { file: display(set.file) })}
      actions={may && p.trusted && <>
        <Button busy={look.busy} onClick={() => look.run({ ...base, mode: 'update' })}>{t('deps.updates')}</Button>
        <Button variant={set.state === 'ok' ? 'normal' : 'primary'} busy={run.busy} onClick={() => go()}>{t(set.state === 'ok' ? 'deps.again' : 'deps.install')}</Button>
      </>}>
      <div className="flex flex-col gap-3">
        <Mark tone={set.state === 'ok' ? 'success' : 'warning'}>{t(`deps.state.${set.state}`, { manager: set.manager })}</Mark>
        {!set.works && <Notice title={t('deps.byHand', { manager: set.manager })}>{t('deps.byHandBody')}</Notice>}
        {!confined && set.works && <Notice tone="warning" title={t('deps.open')}>{t('deps.openBody')}</Notice>}
        {!p.trusted && <Notice tone="warning" title={t('trust.first')}>{t('deps.foreign')}</Notice>}
        {f && (
          <Notice tone="danger" title={f.message} onClose={run.clear} action={f.code === 'RUN-03-E2' ? { label: t('deps.gentle'), run: () => { setGentle(true); void go({ gentle: true }); } } : f.code === 'RUN-03-E1' ? { label: t('deps.updates'), run: () => look.run({ ...base, mode: 'update' }) } : { label: t('again'), run: () => go() }}>
            <p>{f.next}</p>{f.detail && <pre className="mt-2 max-h-40 overflow-auto text-small whitespace-pre-wrap">{f.detail}</pre>}
          </Notice>
        )}
        {last && (
          <>
            <p className="text-small text-soft">{t('deps.last', { changed: last.changed, total: last.total, time: format.duration(last.ms) })}{last.loose && ` ${t('deps.loose')}`}</p>
            {last.asks.length > 0 && (
              <Notice tone="warning" title={t('deps.asks', { count: last.asks.length })}>
                <p className="mb-2">{t('deps.asksBody')}</p>
                {last.asks.map((a) => <Checkbox key={a.package} checked={allow.includes(a.package)} onChange={(on) => setAllow((l) => (on ? [...l, a.package] : l.filter((x) => x !== a.package)))} label={a.package} hint={a.commands.join(' ; ')} />)}
                {may && <div className="mt-2"><Button small busy={run.busy} disabledReason={allow.length ? undefined : t('deps.pick')} onClick={() => go({ allow })}>{t('deps.allow', { count: allow.length })}</Button></div>}
              </Notice>
            )}
            {last.weaknesses.length > 0 && <Notice tone="danger" title={t('deps.weak', { count: last.weaknesses.length })}><ul>{last.weaknesses.map((w) => <li key={w.package}><Code>{w.package}</Code> <Badge>{t(`severity.${w.severity}`)}</Badge> {t(w.fix ? 'deps.fix' : 'deps.noFix')}</li>)}</ul></Notice>}
            {!last.checked && <p className="text-small text-soft">{t('deps.unchecked')}</p>}
            {last.undo && may && <div><Button small busy={back.busy} onClick={() => back.run(base)}>{t('deps.restore')}</Button></div>}
            {last.ran.length > 0 && <Disclosure title={t('deps.ran', { count: last.ran.length })}><p className="font-mono text-small">{last.ran.join(', ')}</p></Disclosure>}
          </>
        )}
      </div>
      {updates && (
        <Dialog open size="large" onClose={() => setUpdates(undefined)} title={t('deps.updateTitle')} description={updates.changes.length ? t('deps.updateBody') : t('deps.newest')}
          footer={updates.changes.length > 0 && <><Button onClick={() => setUpdates(undefined)}>{t('deps.leave')}</Button><Button variant="primary" onClick={() => { setUpdates(undefined); void go({ mode: 'update', plan: updates.plan }); }}>{t('deps.update', { count: updates.changes.length })}</Button></>}>
          {updates.changes.length > 0 && <div className="h-80"><Table label={t('deps.updateTitle')} rows={updates.changes} rowKey={(c) => c.name} fileName={false}
            columns={[{ id: 'name', header: t('deps.package'), value: (c) => c.name }, { id: 'from', header: t('deps.now'), value: (c) => c.from ?? t('deps.new'), mono: true, width: 130 }, { id: 'to', header: t('deps.then'), value: (c) => c.to ?? t('deps.gone'), mono: true, width: 130 }]} /></div>}
        </Dialog>
      )}
    </Section>
  );
}
