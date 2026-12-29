import { Folder, FileText, House, Server, HardDrive } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { download, format, toFault, useAction, useWish, wish, type NovaFault } from '@/sdk';
import { Button, Checkbox, Choice, Code, Dialog, FaultNotice, Field, Form, KeyValue, Notice, NumberInput, Segmented, Select, Table, TextInput, Tree, View, type Column, type TreeNode } from '@/ui';
import { display, inside, join, parentOf, steps } from './names.ts';
import { decide, type Choice as Answer, type Upload } from './uploads.ts';
import type { Conflict, Entry, Measured, PageOf, Place, Plan, Planned, Policy, TrashEntry } from './types.ts';
import { name, programs, type Work } from './work.tsx';

/** Folders of the server as a tree, read while they are opened. */
export function FolderTree({ selected, onSelect, label }: { selected: string; onSelect: (path: string) => void; label: string }) {
  const t = useT('fil');
  const places = useWish<Place[]>('files.places', {}, { keep: true });
  const [kids, setKids] = useState<Record<string, string[]>>({});
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const load = async (path: string) => {
    const p = await wish<PageOf>('files.list', { path, foldersOnly: true, limit: 1000 }).catch(() => null);
    setKids((k) => ({ ...k, [path]: p?.entries.map((e) => e.name) ?? [] }));
  };
  const node = (id: string, path: string, icon: typeof Folder, text: string): TreeNode => ({
    id, label: text, icon,
    children: kids[path]?.map((n) => node(id + (path === '/' ? '' : '/') + n, join(path, n), Folder, display(n))) ?? 'later',
  });
  const icon = { home: House, root: Server, disk: HardDrive, project: Folder };
  const text = (p: Place) => (p.kind === 'home' ? t('tree.home') : p.kind === 'root' ? t('tree.root') : name(p.path));
  // The same folder can stand below two places, so the identity begins with the place.
  const nodes = (places.data ?? []).map((p, i) => node(`${i}:${p.path}`, p.path, icon[p.kind], text(p)));
  const at = (id: string) => id.slice(id.indexOf(':') + 1);
  return (
    <Tree label={label} nodes={nodes} expanded={open} selected={[...(places.data ?? []).keys()].map((i) => `${i}:${selected}`).find((id) => inside(selected, places.data![Number(id.split(':')[0])]!.path)) ?? null}
      onSelect={(id) => onSelect(at(id))}
      onExpand={(id, on) => {
        setOpen((o) => {
          const n = new Set(o);
          if (on) n.add(id); else n.delete(id);
          return n;
        });
        if (on) void load(at(id));
      }} />
  );
}

export function NewDialog({ folder, entries, onClose, onMade, onOpen }: { folder: string; entries: Entry[]; onClose: () => void; onOpen: (path: string) => void; onMade: (path: string, kind: string, hidden: boolean) => void }) {
  const t = useT('fil');
  const [kind, setKind] = useState<'folder' | 'file' | 'template'>('folder');
  const [template, setTemplate] = useState('readme');
  const [text, setText] = useState('');
  const make = useAction<{ folder: string; name: string; kind: string; template?: string }, { path: string; kind: string; hidden: boolean; undo?: string }>('files.create', {
    faults: 'inline',
    done: (o) => t('new.done', { name: name(o.path) }),
    undo: (o) => (o.undo ? { action: 'files.undo', input: { id: o.undo } } : null),
    onDone: (o) => { onClose(); onMade(o.path, o.kind, o.hidden); },
  });
  const usual = { readme: 'README.md', gitignore: '.gitignore', env: '.env.example' } as Record<string, string>;
  const value = text.trim();
  const twin = entries.find((e) => e.name === value);
  const parts = value.split('/').filter(Boolean);
  const taken = make.fault?.code === 'FIL-03-E1' || twin;
  return (
    <Dialog open onClose={onClose} title={t('new.title')} description={t('new.where', { folder: display(folder) })}>
      <Form submit={t(`new.submit.${kind}`)} busy={make.busy} onCancel={onClose} fault={make.fault && make.fault.code !== 'FIL-03-E1' ? make.fault : null}
        onSubmit={() => make.run({ folder, name: value.replace(/\/+$/, ''), kind, ...(kind === 'template' ? { template } : {}) })}>
        <Field required label={t('new.kind')}>
          <Segmented label={t('new.kind')} value={kind} onChange={(k) => { setKind(k); if (k === 'template' && !value) setText(usual[template]!); }}
            options={[{ value: 'folder', label: t('new.folder'), icon: Folder }, { value: 'file', label: t('new.file'), icon: FileText }, { value: 'template', label: t('new.template') }]} />
        </Field>
        {kind === 'template' && (
          <Field required label={t('new.template')}>
            <Select value={template} onChange={(v) => { setTemplate(v); if (!value || Object.values(usual).includes(value)) setText(usual[v]!); }}
              options={['readme', 'gitignore', 'env'].map((v) => ({ value: v, label: t(`new.templates.${v}`) }))} />
          </Field>
        )}
        <Field label={t('name')} required error={make.fault?.code === 'FIL-03-E1' ? make.fault.message : null}
          check={() => (value.startsWith('/') || parts.some((p) => p === '.' || p === '..') ? t('new.invalid') : twin ? t(twin.kind === 'folder' ? 'new.folderExists' : 'new.fileExists', { name: display(twin.name) }) : null)}
          hint={parts.length > 1 ? t('new.between', { folders: parts.slice(0, -1).join('/') }) : parts.at(-1)?.startsWith('.') ? t('new.hidden') : t('new.hint')}>
          <TextInput mono value={text} onChange={(v) => { setText(v); make.clear(); }} autoFocus />
        </Field>
        {taken && <Button onClick={() => { onClose(); onOpen(join(folder, twin?.name ?? value.replace(/\/+$/, ''))); }}>{t('new.openIt')}</Button>}
      </Form>
    </Dialog>
  );
}

export function RenameDialog({ folder, names, onClose, onDone }: { folder: string; names: string[]; onClose: () => void; onDone: (names: string[]) => void }) {
  return names.length === 1 ? <RenameOne folder={folder} old={names[0]!} onClose={onClose} onDone={onDone} /> : <RenameMany folder={folder} names={names} onClose={onClose} onDone={onDone} />;
}

type RenameIn = { folder: string; items: { from: string; to: string }[]; pattern?: string };
function useRename(onDone: (to: string[]) => void, onClose: () => void) {
  const t = useT('fil');
  return useAction<RenameIn, { count: number; undo?: string }>('files.rename', {
    faults: 'inline',
    done: (o, i) => (i.items.length === 1 ? t('rename.done', { name: display(i.items[0]!.to) }) : t('rename.doneMany', { count: o.count })),
    undo: (o) => (o.undo ? { action: 'files.undo', input: { id: o.undo } } : null),
    onDone: (_, i) => { onClose(); onDone(i.items.map((x) => x.to)); },
  });
}

function RenameOne({ folder, old, onClose, onDone }: { folder: string; old: string; onClose: () => void; onDone: (names: string[]) => void }) {
  const t = useT('fil');
  const [text, setText] = useState(display(old));
  const facts = useWish<Measured>('files.measure', { paths: [join(folder, old)] });
  const go = useRename(onDone, onClose);
  // A name that only looks the same has not been changed by the person.
  const to = text === display(old) ? old : text;
  return (
    <Dialog open onClose={onClose} title={t('rename.title', { name: display(old) })} size="small">
      <Form submit={t('rename.submit')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => (to === old ? onClose() : go.run({ folder, items: [{ from: old, to }] }))}>
        <Field label={t('rename.new')} required check={() => (/\//.test(text) ? t('rename.slash') : null)}>
          <TextInput mono value={text} onChange={(v) => { setText(v); go.clear(); }} autoFocus />
        </Field>
        {!!facts.data?.openBy.length && <Notice tone="warning">{t('rename.inUse', { name: display(old), program: programs(facts.data) })}</Notice>}
      </Form>
    </Dialog>
  );
}

function RenameMany({ folder, names, onClose, onDone }: { folder: string; names: string[]; onClose: () => void; onDone: (names: string[]) => void }) {
  const t = useT('fil');
  const [p, setP] = useState({ mode: 'replace', find: '', with: '', text: '', behind: false, start: 1, digits: 2, keepEnding: true, ignoreCase: false });
  const [fixed, setFixed] = useState<Record<string, string>>({});
  const [out, setOut] = useState<ReadonlySet<string>>(new Set());
  const put = (x: Partial<typeof p>) => { setP({ ...p, ...x }); setFixed({}); };
  const pattern = useMemo(() => {
    const { mode, keepEnding } = p;
    if (mode === 'replace') return { mode, keepEnding, find: p.find, with: p.with, ignoreCase: p.ignoreCase };
    if (mode === 'text') return { mode, keepEnding, text: p.text, behind: p.behind };
    if (mode === 'counter') return { mode, keepEnding, text: p.text, start: p.start, digits: p.digits };
    return { mode, keepEnding };
  }, [p]);
  const chosen = useMemo(() => names.filter((n) => !out.has(n)), [names, out]);
  const plan = useWish<Planned[]>('files.rename.plan', { folder, names: chosen, pattern }, { keep: true, enabled: chosen.length > 0 });
  const go = useRename(onDone, onClose);
  const rows = (plan.data ?? []).map((r) => (fixed[r.from] ? { ...r, to: fixed[r.from]!, problem: undefined } : r));
  const bad = rows.filter((r) => r.problem && r.problem !== 'same');
  const good = rows.filter((r) => !r.problem);
  const columns: Column<Planned>[] = [
    { id: 'from', header: t('rename.before'), value: (r) => display(r.from), mono: true },
    { id: 'to', header: t('rename.after'), value: (r) => display(r.to), mono: true, cell: (r) => <span className={r.problem === 'same' ? 'text-soft' : r.problem ? 'text-danger' : ''}>{display(r.to)}</span> },
    { id: 'note', header: t('rename.note'), value: (r) => (r.problem ? t(`rename.problem.${r.problem}`, { name: display(r.to) }) : r.inUse ? t('rename.openIn', { program: r.inUse }) : ''), width: 260 },
  ];
  return (
    <Dialog open sticky onClose={onClose} size="large" title={t('rename.titleMany', { count: names.length })}>
      <Form submit={t('rename.submitMany', { count: good.length })} busy={go.busy} fault={go.fault} onCancel={onClose}
        onSubmit={() => good.length > 0 && !bad.length && !plan.refreshing && go.run({ folder, pattern: p.mode, items: good.map((r) => ({ from: r.from, to: r.to })) })}>
        <Segmented label={t('rename.pattern')} value={p.mode} onChange={(mode) => put({ mode })} options={['replace', 'text', 'counter', 'date'].map((m) => ({ value: m, label: t(`rename.mode.${m}`) }))} />
        <div className="flex flex-wrap items-end gap-4">
          {p.mode === 'replace' && <><Field label={t('rename.find')}><TextInput mono value={p.find} onChange={(find) => put({ find })} autoFocus /></Field><Field label={t('rename.with')}><TextInput mono value={p.with} onChange={(w) => put({ with: w })} /></Field></>}
          {(p.mode === 'text' || p.mode === 'counter') && <Field label={t(p.mode === 'text' ? 'rename.add' : 'rename.base')}><TextInput mono value={p.text} onChange={(text) => put({ text })} autoFocus /></Field>}
          {p.mode === 'counter' && <><Field required label={t('rename.start')}><NumberInput min={0} max={1_000_000} value={p.start} onChange={(v) => put({ start: v ?? 0 })} /></Field><Field required label={t('rename.digits')}><NumberInput min={1} max={9} value={p.digits} onChange={(v) => put({ digits: v ?? 1 })} /></Field></>}
          {p.mode === 'text' && <Checkbox label={t('rename.behind')} checked={p.behind} onChange={(behind) => put({ behind })} />}
          {p.mode === 'replace' && <Checkbox label={t('rename.ignoreCase')} checked={p.ignoreCase} onChange={(ignoreCase) => put({ ignoreCase })} />}
          <Checkbox label={t('rename.keepEnding')} checked={p.keepEnding} onChange={(keepEnding) => put({ keepEnding })} />
        </div>
        {p.mode === 'date' && <p className="text-soft">{t('rename.dateHint')}</p>}
        {bad.length > 0 && (
          <Notice tone="warning" title={t('rename.conflicts', { count: bad.length })}>
            <div className="mt-2 flex gap-2">
              {bad.some((r) => r.suggestion) && <Button small onClick={() => setFixed(Object.fromEntries(rows.flatMap((r) => (fixed[r.from] ? [[r.from, fixed[r.from]!]] : r.problem !== 'same' && r.suggestion ? [[r.from, r.suggestion]] : []))))}>{t('rename.useCounter')}</Button>}
              <Button small onClick={() => setOut(new Set([...out, ...bad.map((r) => r.from)]))}>{t('rename.leaveOut')}</Button>
            </div>
          </Notice>
        )}
        <div className="h-72 overflow-hidden rounded-md border border-line">
          <View state={plan}>{() => <Table label={t('rename.preview')} rows={rows} rowKey={(r) => r.from} columns={columns} fileName={false} sortedByServer sort={null} onSort={() => undefined} summary={t('rename.summary', { count: good.length, total: names.length })}
            menu={([r]) => [{ label: t('rename.leaveThis'), run: () => setOut(new Set([...out, r!.from])) }]} />}</View>
        </div>
      </Form>
    </Dialog>
  );
}

function PolicyChoice({ value, onChange, merge, conflicts }: { value: Policy; onChange: (p: Policy) => void; merge?: boolean; conflicts: { name: string; note?: ReactNode }[] }) {
  const t = useT('fil');
  return (
    <div className="flex flex-col gap-3">
      <ul className="max-h-32 overflow-auto rounded-md border border-line px-3 py-2">
        {conflicts.slice(0, 200).map((c) => <li key={c.name} className="flex flex-wrap justify-between gap-x-3"><span className="[overflow-wrap:anywhere]">{display(c.name)}</span><span className="text-small text-soft">{c.note}</span></li>)}
      </ul>
      <Choice label={t('conflict.label')} value={value} onChange={onChange}
        options={(['skip', 'keepBoth', 'replace', ...(merge ? ['merge'] : [])] as Policy[]).map((v) => ({ value: v, label: t(`conflict.${v}`), hint: t(`conflict.${v}Hint`) }))} />
    </div>
  );
}

const BIG = 10e9;
/** "Send to": target, what will happen, and the one question about names in use. */
export function SendDialog({ paths, move: first, to: preset, conflicts: known, work, onClose }: { paths: string[]; move: boolean; to?: string; conflicts?: Conflict[]; work: Work; onClose: () => void }) {
  const t = useT('fil');
  const [to, setTo] = useState(preset ?? parentOf(paths[0]!));
  const [move, setMove] = useState(first);
  const [policy, setPolicy] = useState<Policy>('keepBoth');
  const [verify, setVerify] = useState(false);
  const plan = useWish<Plan>('files.transfer.plan', { paths, to, move }, { keep: true });
  const conflicts = plan.data?.conflicts ?? known ?? [];
  const p = plan.data;
  const small = !!p && !p.instant && p.bytes > p.free;
  const same = move && paths.every((x) => parentOf(x) === to);
  const go = () => {
    if (plan.fault || small || same) return;
    onClose();
    work.transfer(paths, to, move, { ...(conflicts.length ? { conflict: policy } : {}), ...(verify ? { verify } : {}) });
  };
  return (
    <Dialog open onClose={onClose} size={preset ? 'normal' : 'large'} title={paths.length === 1 ? t('send.title', { name: name(paths[0]!) }) : t('send.titleMany', { count: paths.length })}>
      <Form submit={t(move ? 'send.move' : 'send.copy', { count: paths.length })} onSubmit={go} onCancel={onClose}>
        {!preset && (
          <>
            <Segmented label={t('send.how')} value={move ? 'move' : 'copy'} onChange={(v) => setMove(v === 'move')} options={[{ value: 'copy', label: t('send.asCopy') }, { value: 'move', label: t('send.asMove') }]} />
            <div className="h-56 overflow-hidden rounded-md border border-line"><FolderTree label={t('send.folders')} selected={to} onSelect={setTo} /></div>
            <Field label={t('send.to')} hint={same ? t('send.same') : undefined} required><TextInput mono value={display(to)} onChange={setTo} /></Field>
          </>
        )}
        {plan.fault && <FaultNotice fault={plan.fault} />}
        {p && !plan.fault && (
          <p role="status" className="text-soft">
            {p.instant ? t('send.instant') : t(p.partial ? 'send.atLeast' : 'send.amount', { files: p.files, size: format.bytes(p.bytes), free: format.bytes(p.free) })}
          </p>
        )}
        {small && <Notice tone="danger" title={t('send.tooSmall', { need: format.bytes(p.bytes), free: format.bytes(p.free) })}>{t('send.tooSmallNext')}</Notice>}
        {p?.network && <Notice>{t(p.bytes > BIG ? 'send.networkBig' : 'send.network')}</Notice>}
        {conflicts.length > 0 && !plan.fault && (
          <>
            <p className="font-semibold">{t('conflict.title', { count: conflicts.length, folder: display(to) })}</p>
            <PolicyChoice value={policy} onChange={setPolicy} merge={conflicts.some((c) => c.kind === 'folder' && c.exists === 'folder')}
              conflicts={conflicts.map((c) => ({ name: c.name, note: c.exists === 'folder' ? t('conflict.folder') : t('conflict.there', { size: format.bytes(c.existsSize), when: format.ago(c.existsModifiedAt) }) }))} />
          </>
        )}
        {p && !p.instant && <Checkbox label={t('send.verify')} hint={t('send.verifyHint')} checked={verify} onChange={setVerify} />}
      </Form>
    </Dialog>
  );
}

export function UploadQuestion({ upload }: { upload: Upload }) {
  const t = useT('fil');
  const [policy, setPolicy] = useState<Policy>('keepBoth');
  return (
    <Dialog open sticky onClose={() => decide(upload.key, null)} title={t('conflict.title', { count: upload.conflicts.length, folder: display(upload.folder) })}>
      <Form submit={t('upload.goWith')} cancel={t('upload.dont')} onCancel={() => decide(upload.key, null)} onSubmit={() => decide(upload.key, policy as Answer)}>
        <PolicyChoice value={policy} onChange={setPolicy} conflicts={upload.conflicts.map((c) => ({ name: c }))} />
      </Form>
    </Dialog>
  );
}

export function DownloadDialog({ paths, measured: m, onClose }: { paths: string[]; measured: Measured; onClose: () => void }) {
  const t = useT('fil');
  const packed = paths.length > 1 || m.folders > 0;
  const [form, setForm] = useState<'zip' | 'tar'>('zip');
  const [lean, setLean] = useState(m.heavy.length > 0);
  const heavy = m.heavy.reduce((n, h) => n + h.size, 0);
  const size = Math.max(0, m.bytes - (lean ? heavy : 0));
  return (
    <Dialog open onClose={onClose} title={paths.length === 1 ? t('download.title', { name: name(paths[0]!) }) : t('download.titleMany', { count: paths.length })}>
      <Form submit={t('download.submit')} onCancel={onClose} onSubmit={() => {
        onClose();
        download('files.download', { paths, ...(packed ? { format: form, ...(lean && m.heavy.length ? { leaveOut: ['dependencies', 'builds'] } : {}) } : {}) });
      }}>
        <p>{t(m.partial ? 'download.atLeast' : 'download.facts', { files: m.files, size: format.bytes(size) })}</p>
        {packed && <Choice label={t('download.format')} value={form} onChange={setForm} options={[{ value: 'zip', label: t('download.zip'), hint: t('download.zipHint') }, { value: 'tar', label: t('download.tar'), hint: t('download.tarHint') }]} />}
        {packed && m.heavy.length > 0 && <Checkbox checked={lean} onChange={setLean} label={t('download.lean', { size: format.bytes(heavy) })} hint={format.list(m.heavy.slice(0, 5).map((h) => display(h.path)))} />}
        {m.secrets.length > 0 && <Notice tone="warning" title={t('download.secrets', { count: m.secrets.length })}>{format.list(m.secrets.slice(0, 10).map(display))}</Notice>}
        {m.unreadable.length > 0 && <Notice tone="warning">{t('download.unreadable', { count: m.unreadable.length })}</Notice>}
      </Form>
    </Dialog>
  );
}

/** Putting back: to the old place, or to another one if the old place is gone. */
export function RestoreDialog({ entries, fault, onClose, restore }: { entries: TrashEntry[]; fault: NovaFault | null; onClose: () => void; restore: (more: Record<string, unknown>) => Promise<unknown> }) {
  const t = useT('fil');
  const gone = fault?.code === 'FIL-08-E2';
  const taken = fault?.code === 'FIL-NAMES-TAKEN';
  const [how, setHow] = useState<'create' | 'other'>(gone ? 'create' : 'other');
  const [to, setTo] = useState('/');
  const [policy, setPolicy] = useState<Policy>('keepBoth');
  const [bad, setBad] = useState<NovaFault | null>(null);
  const [busy, setBusy] = useState(false);
  const conflicts = (fault?.data?.['conflicts'] ?? []) as Conflict[];
  return (
    <Dialog open onClose={onClose} title={gone ? fault.message : taken ? t('restore.taken') : t('restore.elsewhere')}
      description={gone ? <Code>{display(parentOf(entries[0]!.path))}</Code> : undefined}>
      <Form submit={t('restore.submit', { count: entries.length })} busy={busy} fault={bad} onCancel={onClose} onSubmit={async () => {
        setBusy(true);
        try {
          await restore(taken ? { conflict: policy } : how === 'create' ? { createFolder: true } : { to });
          onClose();
        } catch (e) {
          setBad(toFault(e));
        }
        setBusy(false);
      }}>
        {gone && <Choice label={t('restore.how')} value={how} onChange={setHow} options={[{ value: 'create', label: t('restore.create') }, { value: 'other', label: t('restore.other') }]} />}
        {taken && <PolicyChoice value={policy} onChange={setPolicy} conflicts={conflicts.length ? conflicts.map((c) => ({ name: c.name })) : entries.map((e) => ({ name: steps(e.path).at(-1)! }))} />}
        {!taken && how === 'other' && (
          <>
            <div className="h-56 overflow-hidden rounded-md border border-line"><FolderTree label={t('send.folders')} selected={to} onSelect={setTo} /></div>
            <Field label={t('send.to')} required><TextInput mono value={display(to)} onChange={setTo} /></Field>
          </>
        )}
      </Form>
    </Dialog>
  );
}

export const Facts = ({ e }: { e: Entry }) => {
  const t = useT('fil');
  return (
    <KeyValue items={[
      { label: t('size'), value: `${format.bytes(e.size)} (${format.exactBytes(e.size)})` },
      { label: t('changed'), value: format.exact(e.modifiedAt) },
      { label: t('owner'), value: `${e.owner} · ${e.group}` },
      { label: t('mode'), value: <Code>{e.mode}</Code> },
      ...(e.target ? [{ label: t('target'), value: <Code>{display(e.target)}</Code> }] : []),
    ]} />
  );
};
