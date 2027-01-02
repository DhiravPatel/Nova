import { Copy, DatabaseBackup, FolderOpen, History, HardDrive, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useCan, useRun, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Code, Dialog, Field, Form, JobProgress, KeyValue, Notice, Page, SearchInput, State, Table, TextInput, Time, Toolbar, View, type MenuItem } from '@/ui';
import { GuardReason } from '../Create.tsx';
import { EngineChoice, NoEngine, ProjectField, useEngine } from '../frame.tsx';
import { Browse } from './Browse.tsx';
import type { Seen, Volume } from './types.ts';

const nameRule = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,127}$/;
/** What lies in a volume, in words. */
export function useHolds() {
  const t = useT('ctr');
  return (v: { seen?: Seen; database?: string }) => (v.database ? t('volumes.databaseOf', { name: v.database }) : !v.seen ? t('volumes.notLooked') : v.seen.empty ? t('volumes.empty') : v.seen.kind ? `${t.has(`volumes.kinds.${v.seen.kind}`) ? t(`volumes.kinds.${v.seen.kind as 'mysql'}`) : v.seen.kind} ${v.seen.major ?? ''}`.trim() : t('volumes.files', { count: v.seen.files, more: v.seen.sure ? 'no' : 'yes' }));
}

/** Volumes: what they hold, who uses them, and what happens when one goes. */
export default function VolumesPage() {
  const { params, setParams } = useWindow();
  const e = useEngine();
  if (e.look.data && !e.engine) return <NoEngine />;
  const name = String(params.volume ?? '');
  return name && e.engine ? <Browse key={name} engine={e.engine.kind} name={name} full={e.full} back={() => setParams({ volume: undefined, path: undefined })} /> : <All e={e} />;
}

function All({ e }: { e: ReturnType<typeof useEngine> }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const holds = useHolds();
  const wanted = String(params.restore ?? ''); // engine/name, from a copy in Backups
  const [search, setSearch] = useState('');
  const [at, setAt] = useState<{ volume: Volume; what: 'copy' | 'label' | 'remove' | 'back' } | 'new' | null>(null);
  const may = useCan('volumes.manage');
  const engine = e.engine?.kind ?? '';
  const state = useWish<{ volumes: Volume[]; counting: boolean }>('volumes.list', { engine }, { on: ['volume.*', 'container.*', 'engine.*'], enabled: !!engine });
  const save = useCan('backups.run');
  const restore = useCan('backups.restore');
  const backUp = useRun<object>('volumes.backup', () => state.retry());
  const why = !may ? t('no.right') : !e.full ? t('no.view') : undefined;
  const open = (v: Volume) => setParams({ volume: v.name, path: undefined });
  const menu = ([v]: Volume[]): MenuItem[] => (!v ? [] : [
    { label: t('volumes.look'), icon: FolderOpen, run: () => open(v), disabledReason: !may ? t('no.right') : v.kind !== 'local' ? t('volumes.onlyLocal') : undefined },
    { label: t('volumes.label'), icon: Pencil, run: () => setAt({ volume: v, what: 'label' }), disabledReason: may ? undefined : t('no.right') }, { label: t('volumes.copy'), icon: Copy, run: () => setAt({ volume: v, what: 'copy' }), disabledReason: why ?? (v.kind !== 'local' ? t('volumes.onlyLocal') : undefined) },
    { label: t('volumes.backUp'), icon: DatabaseBackup, run: () => void backUp.go({ engine, name: v.name }), disabledReason: !may || !save ? t('no.right') : undefined }, { label: t('volumes.back'), icon: History, run: () => setAt({ volume: v, what: 'back' }), disabledReason: !may || !restore ? t('no.right') : undefined },
    'divider', { label: t('volumes.remove'), icon: Trash2, danger: true, run: () => setAt({ volume: v, what: 'remove' }), disabledReason: why ?? (v.users.length ? t('images.usedBy', { names: v.users.map((u) => u.name).join(', '), count: v.users.length }) : undefined) },
  ]);
  return (
    <Page toolbar={<Toolbar label={t('bar')}><EngineChoice of={e} /><SearchInput value={search} onChange={setSearch} label={t('volumes.search')} /><Toolbar.Space /><Button variant="primary" icon={Plus} disabledReason={why} onClick={() => setAt('new')}>{t('volumes.new')}</Button></Toolbar>}>
      {backUp.job && <div className="p-(--pad)"><JobProgress job={backUp.job} /></div>}
      {backUp.fault && <div className="p-(--pad)"><Notice tone="danger" title={backUp.fault.message} onClose={backUp.clear} action={backUp.fault.code === 'BKP-01-E1' ? { label: t('volumes.toBackups'), run: () => openApp('backups') } : undefined}>{backUp.fault.next}</Notice></div>}
      <View state={state} isEmpty={(d) => !d.volumes.length} empty={{ icon: HardDrive, title: t('volumes.none'), body: t('volumes.noneBody'), action: why ? undefined : { label: t('volumes.new'), run: () => setAt('new') } }}
        search={search && state.data && !found(state.data.volumes, search).length ? { text: search, clear: () => setSearch('') } : undefined}>
        {(d) => (
          <Table label={t('section.volumes')} rows={found(d.volumes, search)} rowKey={(v) => v.name} onOpen={may ? (v) => { if (v.kind === 'local') open(v); } : undefined} menu={menu} fileName="volumes" scope={engine}
            summary={`${t('volumes.count', { count: d.volumes.length })}${d.counting ? ` ${t('volumes.counting')}` : ''}`}
            columns={[
              { id: 'name', header: t('col.name'), value: (v) => v.label || v.name, sortable: true, cell: (v) => <span className="flex min-w-0 items-center gap-2" title={v.name}><span className="truncate">{v.label || (v.nameless ? v.name.slice(0, 12) : v.name)}</span>{v.nameless && <Badge>{t('volumes.nameless')}</Badge>}{v.kind !== 'local' && <Badge>{t(`volumes.kind.${v.kind}`)}</Badge>}</span> },
              { id: 'use', header: t('images.use'), value: (v) => v.users.map((u) => u.name).join(', '), width: 180, cell: (v) => <State tone={v.users.some((u) => u.running) ? 'success' : v.users.length ? 'neutral' : 'off'}>{v.users.length ? v.users.map((u) => u.name).join(', ') : t('images.unused')}</State> },
              { id: 'holds', header: t('volumes.holds'), value: (v) => holds(v), width: 170, hideBelow: 560 },
              { id: 'size', header: t('images.size'), value: (v) => (v.size < 0 ? null : v.size), width: 100, align: 'end', sortable: true, hideBelow: 460, cell: (v) => (v.size < 0 ? '–' : format.bytes(v.size)) },
              { id: 'backup', header: t('volumes.backup'), value: (v) => v.backup ?? null, width: 130, sortable: true, hideBelow: 680, cell: (v) => (v.backup ? <Time at={v.backup} /> : '–') },
              { id: 'at', header: t('created'), value: (v) => v.at, width: 120, sortable: true, hideBelow: 760, cell: (v) => <Time at={v.at} /> },
            ]} />
        )}
      </View>
      {at === 'new' && <New engine={engine} onClose={() => setAt(null)} />}
      {at && at !== 'new' && at.what === 'copy' && <CopyOf engine={engine} volume={at.volume} onClose={() => setAt(null)} />}
      {at && at !== 'new' && at.what === 'label' && <Label engine={engine} volume={at.volume} onClose={() => setAt(null)} />}
      {at && at !== 'new' && at.what === 'back' && <Back engine={engine} name={at.volume.name} title={at.volume.label || at.volume.name} onClose={() => setAt(null)} />}
      {wanted.includes('/') && <Back key={wanted} engine={wanted.slice(0, wanted.indexOf('/'))} name={wanted.slice(wanted.indexOf('/') + 1)} title={wanted.slice(wanted.indexOf('/') + 1)} copy={String(params.copy ?? '')} onClose={() => setParams({ restore: undefined, copy: undefined }, { replace: true })} />}
      {at && at !== 'new' && at.what === 'remove' && <Remove engine={engine} volume={at.volume} onClose={() => setAt(null)} copy={() => setAt({ volume: at.volume, what: 'copy' })} />}
    </Page>
  );
}
const found = (l: Volume[], text: string) => l.filter((v) => [v.name, v.label, v.project, v.seen?.kind, ...v.users.map((u) => u.name)].some((x) => x?.toLowerCase().includes(text.trim().toLowerCase())));

function New({ engine, onClose }: { engine: string; onClose: () => void }) {
  const t = useT('ctr');
  const [name, setName] = useState('');
  const [label, setLabel] = useState('');
  const [kind, setKind] = useState<'own' | 'folder'>('own');
  const [folder, setFolder] = useState('');
  const [project, setProject] = useState('');
  const act = useAction<object, object>('volumes.create', { faults: 'inline', invalidate: 'volumes.list', done: () => t('volumes.made', { name }), onDone: onClose, ask: () => ({ title: t('volumes.askTitle', { name }), body: t('volumes.askBody'), verb: t('volumes.askVerb'), keep: t('guard.leave') }) });
  const input = { engine, name, ...(label && { label }), ...(kind === 'folder' && { folder: folder.trim() }), ...(project && { project }) };
  return (
    <>
      <Dialog open onClose={onClose} title={t('volumes.new')} description={t('volumes.newBody')}>
        <Form submit={t('volumes.make')} busy={act.busy} fault={act.fault?.code === 'CTR-GUARD-ASKS' ? null : act.fault} onCancel={onClose} onSubmit={() => void act.run(input)}>
          <Field label={t('col.name')} required hint={t('volumes.nameHint')} check={() => (name && !nameRule.test(name) ? t('volumes.nameWrong') : null)}><TextInput mono autoFocus value={name} onChange={setName} /></Field>
          <Field label={t('volumes.labelField')} hint={t('volumes.labelHint')}><TextInput maxLength={100} value={label} onChange={setLabel} /></Field>
          <Choice label={t('volumes.where')} value={kind} onChange={setKind} options={[{ value: 'own', label: t('volumes.byEngine'), hint: t('volumes.byEngineHint') }, { value: 'folder', label: t('volumes.byFolder'), hint: t('volumes.byFolderHint') }]} />
          {kind === 'folder' && <Field label={t('hostFolder')} required check={() => (folder && !folder.startsWith('/') ? t('form.pathWrong') : null)}><TextInput mono value={folder} onChange={setFolder} /></Field>}
          <ProjectField value={project} onChange={setProject} hint={t('volumes.projectHint')} />
        </Form>
      </Dialog>
      {act.fault?.code === 'CTR-GUARD-ASKS' && <GuardReason fault={act.fault} name={name} verb={t('volumes.make')} onClose={act.clear} go={(reason) => void act.run({ ...input, reason })} />}
    </>
  );
}

function Label({ engine, volume: v, onClose }: { engine: string; volume: Volume; onClose: () => void }) {
  const t = useT('ctr');
  const [label, setLabel] = useState(v.label ?? '');
  const act = useAction<object, object>('volumes.label', { faults: 'inline', invalidate: 'volumes.list', onDone: onClose });
  return (
    <Dialog open size="small" onClose={onClose} title={t('volumes.label')} description={t('volumes.labelHint')}>
      <Form submit={t('health.save')} busy={act.busy} fault={act.fault} onCancel={onClose} onSubmit={() => void act.run({ engine, name: v.name, label: label.trim() })}><Field label={t('volumes.labelField')}><TextInput autoFocus maxLength={100} value={label} onChange={setLabel} /></Field></Form>
    </Dialog>
  );
}

function CopyOf({ engine, volume: v, onClose }: { engine: string; volume: Volume; onClose: () => void }) {
  const t = useT('ctr');
  const [to, setTo] = useState(`${v.nameless ? v.name.slice(0, 12) : v.name}-copy`);
  const [running, setRunning] = useState(false);
  const [done, setDone] = useState(false);
  const run = useRun<object>('volumes.copy', () => setDone(true));
  return (
    <Dialog open onClose={onClose} title={t('volumes.copyOf', { name: v.label || v.name })} description={t('volumes.copyBody')}>
      <Form submit={t('volumes.copyDo')} busy={run.busy} fault={run.fault?.code === 'CTR-VOLUME-RUNNING' ? null : run.fault} onCancel={onClose} cancel={done ? t('guard.close') : undefined} onSubmit={() => void run.go({ engine, name: v.name, to, ...(running && { running }) })}>
        <Field label={t('volumes.to')} required check={() => (to && !nameRule.test(to) ? t('volumes.nameWrong') : null)}><TextInput mono autoFocus value={to} onChange={setTo} /></Field>
        {(run.fault?.code === 'CTR-VOLUME-RUNNING' || running) && <Notice tone="warning" title={run.fault?.message}><p>{run.fault?.next}</p><Checkbox checked={running} onChange={setRunning} label={t('volumes.copyRunning')} /></Notice>}
        {run.job && <JobProgress job={run.job} />}
        {done && <Notice tone="success" title={t('volumes.copied', { name: to })} />}
      </Form>
    </Dialog>
  );
}

interface Moment { copy: string; name: string; at: string; bytes: number }

/** A copy from the backups becomes a new volume. The present one is not touched (CTR-18). */
function Back({ engine, name, title, copy, onClose }: { engine: string; name: string; title: string; copy?: string; onClose: () => void }) {
  const t = useT('ctr');
  // The volume may be gone. Then the copy that was chosen in Backups is enough.
  const state = useWish<{ copies: Moment[]; why?: string }>('volumes.copies', { engine, name }, { enabled: !copy });
  const [chosen, setChosen] = useState(copy ?? '');
  const [to, setTo] = useState(`${name.slice(0, 100)}-restored`);
  const [done, setDone] = useState(false);
  const run = useRun<object>('volumes.restore', () => setDone(true));
  const from = chosen || state.data?.copies[0]?.copy || '';
  const form = (l: Moment[]) => (
    <Form submit={t('volumes.backDo')} busy={run.busy} fault={run.fault} onCancel={onClose} cancel={done ? t('guard.close') : undefined} onSubmit={() => void run.go({ engine, name, copy: from, to })}>
      {l.length > 0 && <Choice label={t('volumes.moment')} value={from} onChange={setChosen} options={l.map((c) => ({ value: c.copy, label: format.dateTime(c.at), hint: format.bytes(c.bytes) }))} />}
      <Field label={t('volumes.to')} required check={() => (!nameRule.test(to) ? t('volumes.nameWrong') : to === name ? t('volumes.nameOther') : null)}><TextInput mono value={to} onChange={setTo} /></Field>
      {run.job && <JobProgress job={run.job} />}
      {done && <Notice tone="success" title={t('volumes.copied', { name: to })} />}
    </Form>
  );
  return (
    <Dialog open onClose={onClose} title={t('volumes.backOf', { name: title })} description={t('volumes.backBody')}>
      {copy ? form([]) : <View state={state} skeleton="text" isEmpty={(d) => !d.copies.length} empty={{ icon: History, title: t('volumes.noBackup'), body: state.data?.why ? t(t.has(`volumes.whyNot.${state.data.why}`) ? `volumes.whyNot.${state.data.why as 'app'}` : 'volumes.whyNot.app') : t('volumes.noBackupBody') }}>{(d) => form(d.copies)}</View>}
    </Dialog>
  );
}

/** Nothing brings a volume back, so the dialog says what is in it. */
function Remove({ engine, volume: v, onClose, copy }: { engine: string; volume: Volume; onClose: () => void; copy: () => void }) {
  const t = useT('ctr');
  const holds = useHolds();
  const [data, setData] = useState(false);
  const act = useAction<object, object>('volumes.remove', { faults: 'inline', invalidate: 'volumes.list', done: () => t('volumes.gone', { name: v.label || v.name }), onDone: onClose, ask: () => ({ title: t('volumes.removeTitle', { name: v.label || v.name }), body: t('volumes.removeBody'), verb: t('volumes.removeVerb'), keep: t('volumes.keep') }) });
  const loses = !v.seen?.empty || act.fault?.code === 'CTR-18-E2';
  return (
    <Dialog open onClose={onClose} title={t('volumes.removeTitle', { name: v.label || v.name })} description={t('volumes.removeBody')}>
      <Form danger submit={t('volumes.removeVerb')} cancel={t('volumes.keep')} busy={act.busy} fault={act.fault?.code === 'CTR-18-E2' ? null : act.fault} disabledReason={loses && !data ? t('volumes.confirmFirst') : undefined} onCancel={onClose} onSubmit={() => void act.run({ engine, name: v.name, ...(data && { data }) })}>
        <KeyValue items={[{ label: t('col.name'), value: <Code>{v.name}</Code> }, { label: t('volumes.holds'), value: holds(v) }, { label: t('images.size'), value: v.size < 0 ? t('volumes.sizeUnknown') : format.bytes(v.size) }, ...(v.seen && !v.seen.empty ? [{ label: t('volumes.lastChange'), value: <Time at={v.seen.at} /> }, { label: t('volumes.some'), value: v.seen.names.slice(0, 5).join(', ') }] : []), { label: t('volumes.backup'), value: v.backup ? <Time at={v.backup} /> : t('volumes.noBackup') }]} />
        {loses && <Notice tone="warning" title={act.fault?.code === 'CTR-18-E2' ? act.fault.message : t('volumes.holdsData')} action={v.kind === 'local' ? { label: t('volumes.copyFirst'), run: copy } : undefined}><Checkbox checked={data} onChange={setData} label={t('volumes.loseYes')} /></Notice>}
      </Form>
    </Dialog>
  );
}
