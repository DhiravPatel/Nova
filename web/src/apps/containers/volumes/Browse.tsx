import { ArrowLeft, Download, File, FilePen, Folder, FolderPlus, Link2, Pencil, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { ask, download, format, invalidate, notify, notifyFault, upload, useAction, useCan, useUnsaved, useWindow, useWish, wish, toFault, type Fault } from '@/sdk';
import { Breadcrumbs, Button, Dialog, DialogView, Field, FileButton, Form, IconButton, Notice, Page, Progress, Table, TextArea, TextInput, Time, Toolbar, View, type MenuItem } from '@/ui';
import { Body } from '../frame.tsx';
import type { Entry, Files } from './types.ts';

const icons = { file: File, folder: Folder, link: Link2, other: File };
const join = (dir: string, name: string) => (dir ? `${dir}/${name}` : name);

/** The files of a volume. NOVA looks through a helper of its own, so no program of the volume runs. */
export function Browse({ engine, name, full, back }: { engine: string; name: string; full: boolean; back: () => void }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const path = String(params.path ?? '');
  const may = useCan('volumes.manage');
  const at = { engine, name };
  const state = useWish<Files>('volumes.files', { ...at, path });
  const [more, setMore] = useState<Entry[]>([]);
  const [loading, setLoading] = useState(false);
  const [asking, setAsking] = useState<{ what: 'folder' } | { what: 'rename'; entry: Entry } | null>(null);
  const [edit, setEdit] = useState('');
  const [sending, setSending] = useState<{ name: string; sent: number; total: number } | null>(null);
  const change = useAction<{ engine: string; name: string; path: string; do: string; to?: string }, Files>('volumes.files.change', {
    invalidate: 'volumes.files', done: (_, i) => (i.do === 'remove' ? t('vfiles.removed', { name: i.path.split('/').at(-1)! }) : null), undo: (o, i) => (o.undo ? { action: 'volumes.files.change', input: { ...at, path: i.path, do: 'undo', to: o.undo } } : null), onDone: () => setMore([]),
  });
  useEffect(() => setMore([]), [path, state.data]);
  // The helper leaves when nobody looks any more.
  useEffect(() => () => void wish('volumes.close', { engine, name }).catch(() => undefined), [engine, name]);
  const go = (p: string) => setParams({ path: p || undefined });
  const open = (e: Entry) => { if (e.kind === 'folder') go(join(path, e.name)); else if (e.kind === 'file') download('volumes.files.read', { ...at, path: join(path, e.name) }); };
  const why = !may ? t('no.right') : !full ? t('no.view') : state.data?.database ? t('vfiles.database', { name: state.data.database }) : undefined;
  const all = [...(state.data?.entries ?? []), ...more];
  const send = async (files: globalThis.File[]) => {
    for (const f of files) {
      try {
        if (all.some((e) => e.name === f.name)) {
          if (await ask({ title: t('vfiles.replace', { name: f.name }), body: t('vfiles.replaceBody'), verb: t('vfiles.replaceDo'), keep: t('vfiles.replaceKeep') }) !== 'yes') continue;
          await wish('volumes.files.change', { ...at, path: join(path, f.name), do: 'remove' });
        }
        setSending({ name: f.name, sent: 0, total: f.size });
        await upload('volumes.files.write', { ...at, path: join(path, f.name), size: f.size }, f, { onProgress: (sent, total) => setSending({ name: f.name, sent, total }) });
        notify({ tone: 'success', text: t('vfiles.sent', { name: f.name }) });
      } catch (x) {
        notifyFault(x);
        break;
      } finally {
        setSending(null);
      }
    }
    invalidate('volumes.files');
  };
  const menu = ([e]: Entry[]): MenuItem[] => (!e ? [] : [
    { label: t('vfiles.save'), icon: Download, run: () => open(e), disabledReason: e.kind === 'file' ? undefined : t('vfiles.onlyFiles') }, { label: t('vfiles.edit'), icon: FilePen, run: () => setEdit(join(path, e.name)), disabledReason: why ?? (e.kind !== 'file' ? t('vfiles.onlyFilesEdit') : e.size > 2 ** 20 ? t('vfiles.tooLarge') : undefined) }, { label: t('vfiles.rename'), icon: Pencil, run: () => setAsking({ what: 'rename', entry: e }), disabledReason: why },
    'divider', { label: t('vfiles.remove'), icon: Trash2, danger: true, run: () => void change.run({ ...at, path: join(path, e.name), do: 'remove' }), disabledReason: why },
  ]);
  const parts = path ? path.split('/') : [];
  const owner = (e: Entry) => `${state.data?.owners?.[e.uid] ?? e.uid}:${state.data?.groups?.[e.gid] ?? e.gid}`;
  const head = (
    <>
      {state.data?.database && <div className="p-(--pad)"><Notice tone="warning" title={t('vfiles.database', { name: state.data.database })}>{t('vfiles.databaseBody')}</Notice></div>}
      {sending && <div className="p-(--pad)"><Progress label={t('vfiles.sending', { name: sending.name })} done={sending.sent} total={sending.total} step={t('vfiles.sending', { name: sending.name })} /></div>}
    </>
  );
  return (
    <Page toolbar={(
      <Toolbar label={t('bar')}>
        <IconButton icon={ArrowLeft} label={t('volumes.back')} onClick={back} /><Breadcrumbs label={t('vfiles.place')} parts={[{ label: name, go: path ? () => go('') : undefined }, ...parts.map((p, i) => ({ label: p, go: i < parts.length - 1 ? () => go(parts.slice(0, i + 1).join('/')) : undefined }))]} /><Toolbar.Space />
        {!why && <><Button icon={FolderPlus} onClick={() => setAsking({ what: 'folder' })}>{t('vfiles.folder')}</Button><FileButton multiple onFiles={(f) => void send(f)}>{t('vfiles.send')}</FileButton></>}
      </Toolbar>
    )}>
      <Body head={head}>
        <View state={state} isEmpty={(d) => !d.entries?.length} empty={{ icon: Folder, title: t('vfiles.empty'), body: t('vfiles.emptyBody') }} partial={null}>
          {(d) => (
            <Table label={t('vfiles.title', { name })} rows={all} rowKey={(e) => e.name} onOpen={open} menu={menu} fileName={false} scope={path} summary={t('vfiles.count', { shown: all.length, count: d.total ?? all.length })}
              onEnd={() => {
                if (loading || all.length >= (d.total ?? 0)) return;
                setLoading(true);
                void wish<Files>('volumes.files', { ...at, path, from: all.length }).then((o) => setMore((l) => [...l, ...(o.entries ?? [])]), notifyFault).finally(() => setLoading(false));
              }}
              columns={[
                { id: 'name', header: t('col.name'), value: (e) => e.name, cell: (e) => { const Icon = icons[e.kind]; return <span className="flex min-w-0 items-center gap-2"><Icon size={16} aria-label={t(`vfiles.kind.${e.kind}`)} className="shrink-0 text-soft" /><span className="truncate">{e.name}{e.target && ` → ${e.target}`}</span></span>; } },
                { id: 'size', header: t('images.size'), value: (e) => e.size, width: 100, align: 'end', cell: (e) => (e.kind === 'file' ? format.bytes(e.size) : '–') },
                { id: 'at', header: t('vfiles.changed'), value: (e) => e.at, width: 130, hideBelow: 520, cell: (e) => <Time at={e.at} /> }, { id: 'owner', header: t('vfiles.owner'), value: owner, width: 150, mono: true, hideBelow: 660 }, { id: 'mode', header: t('vfiles.mode'), value: (e) => e.mode, width: 80, mono: true, hideBelow: 760 },
              ]} />
          )}
        </View>
      </Body>
      {edit && <EditText at={{ ...at, path: edit }} onClose={() => setEdit('')} />}
      {asking && <NameOf asking={asking} taken={all.map((e) => e.name)} busy={change.busy} onClose={() => setAsking(null)} go={async (n) => { const ok = await change.run(asking.what === 'folder' ? { ...at, path: join(path, n), do: 'folder' } : { ...at, path: join(path, asking.entry.name), do: 'rename', to: join(path, n) }); if (ok) setAsking(null); }} />}
    </Page>
  );
}

/** Changes a text file. What a program wrote into it meanwhile is never overwritten. */
function EditText({ at, onClose }: { at: { engine: string; name: string; path: string }; onClose: () => void }) {
  const t = useT('ctr');
  const name = at.path.split('/').at(-1)!;
  const state = useWish<{ text: string; version: string }>('volumes.files.text', at);
  const [text, setText] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const old = state.data;
  // The field knows only one kind of line end, so the file gets its own back.
  const crlf = !!old && old.text.includes('\r\n') && !/[^\r]\n/.test(old.text);
  const shown = old?.text.replaceAll('\r\n', '\n') ?? '';
  const dirty = text !== undefined && text !== shown;
  useUnsaved(dirty && !busy ? { name } : null);
  // What is read now would be too old the next time.
  useEffect(() => () => invalidate('volumes.files.text'), []);
  const save = async () => {
    if (!old || text === undefined) return;
    setBusy(true); setFault(null);
    try {
      const body = new Blob([crlf ? text.replaceAll('\n', '\r\n') : text]);
      const o = await upload<{ undo?: string }>('volumes.files.write', { ...at, size: body.size, version: old.version }, body);
      invalidate('volumes.files');
      notify({ tone: 'success', text: t('vfiles.saved', { name }), ...(o?.undo && { undo: () => wish('volumes.files.change', { ...at, do: 'undo', to: o.undo }).then(() => invalidate('volumes.files'), notifyFault) }) });
      onClose();
    } catch (x) {
      setFault(toFault(x));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open size="large" onClose={onClose} title={t('vfiles.editOf', { name })} description={t('vfiles.editBody')}>
      <DialogView state={state} skeleton="text">
        {() => <Form submit={t('vfiles.keep')} busy={busy} fault={fault} onCancel={onClose} disabledReason={dirty ? undefined : t('vfiles.noChange')} onSubmit={() => void save()}><TextArea mono autoFocus rows={18} label={t('vfiles.textOf', { name })} value={text ?? shown} onChange={setText} /></Form>}
      </DialogView>
    </Dialog>
  );
}

function NameOf({ asking, taken, busy, onClose, go }: { asking: { what: 'folder' } | { what: 'rename'; entry: Entry }; taken: string[]; busy: boolean; onClose: () => void; go: (name: string) => void }) {
  const t = useT('ctr');
  const old = asking.what === 'rename' ? asking.entry.name : '';
  const [name, setName] = useState(old);
  return (
    <Dialog open size="small" onClose={onClose} title={old ? t('vfiles.renameOf', { name: old }) : t('vfiles.folder')}>
      <Form submit={old ? t('vfiles.rename') : t('vfiles.folderDo')} busy={busy} onCancel={onClose} onSubmit={() => go(name)}>
        <Field label={t('col.name')} required check={() => (name.includes('/') || name === '.' || name === '..' ? t('vfiles.nameWrong') : name !== old && taken.includes(name) ? t('vfiles.nameTaken') : null)}><TextInput autoFocus value={name} onChange={setName} /></Field>
      </Form>
    </Dialog>
  );
}
