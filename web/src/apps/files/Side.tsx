import { ArrowDown, ArrowUp, Box, Clock, File, Folder, FolderSearch, House, MoreHorizontal, Pause, Pin, Play, Star, Tag, Trash2, TriangleAlert } from 'lucide-react';
import { useState, type DragEvent, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { can, droppedFiles, holdsFiles, openApp, pinObject, startFileDrag, useWish, type FileRef } from '@/sdk';
import { Button, Dialog, Disclosure, envColours, Field, Form, IconButton, LineButton, Menu, Popover, Select, TextInput, View, type MenuItem } from '@/ui';
import { FolderTree } from './dialogs.tsx';
import { change, clearRecent, colours, dropLabel, favour, forget, nearest, pauseRecent, saveLabel, useMarks } from './marks.ts';
import { baseOf, display, join, parentOf } from './names.ts';
import type { Favourite, Label } from './types.ts';
import { name } from './work.tsx';

interface Props { path: string; go: (path: string, show?: string) => void; openTab?: (path: string) => void }

/** The usual places of one person: favourites, projects, labels and recent items (FIL-16), and below them all folders. */
export function Side({ path, go, openTab }: Props) {
  const t = useT('fil');
  const marks = useMarks();
  const [dialog, setDialog] = useState<{ is: 'name' | 'place'; f: Favourite } | { is: 'label'; l?: Label } | { is: 'items'; l: Label } | null>(null);
  const [over, setOver] = useState(false);
  const close = () => setDialog(null);
  const m = marks.data;
  const middle = (p: string) => ({ onAuxClick: (e: React.MouseEvent) => { if (e.button === 1) { e.preventDefault(); openTab?.(p); } } });
  const drop = {
    onDragOver: (e: DragEvent) => {
      if (!holdsFiles(e.dataTransfer)) return;
      e.preventDefault();
      e.stopPropagation();
      e.dataTransfer.dropEffect = 'copy';
      setOver(true);
    },
    onDragLeave: (e: DragEvent) => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(false); },
    onDrop: (e: DragEvent) => {
      setOver(false);
      const files = droppedFiles(e.dataTransfer);
      if (!files) return;
      e.preventDefault();
      e.stopPropagation();
      favour(files.map((f) => f.path));
    },
  };
  const visit = (p: string, folder?: boolean) => (folder ? go(p) : go(parentOf(p), baseOf(p)));
  const favourites = m?.favourites ?? [];
  const menuOf = (f: Favourite, i: number): MenuItem[] => [
    ...(f.gone ? [] : [
      ...(f.folder && openTab ? [{ label: t('do.openTab'), icon: Folder, run: () => openTab(f.path) }] : []),
      ...(f.folder ? [{ label: t('side.pin'), icon: Pin, run: () => pinObject({ kind: 'folder', id: f.path, name: f.name }) }] : []),
    ]),
    { label: t('side.rename'), icon: Tag, run: () => setDialog({ is: 'name', f }) },
    { label: t('side.repoint'), icon: FolderSearch, run: () => setDialog({ is: 'place', f }) },
    { label: t('side.up'), icon: ArrowUp, disabledReason: i === 0 ? t('side.first') : undefined, run: () => change(f.id, { position: i - 1 }) },
    { label: t('side.down'), icon: ArrowDown, disabledReason: i === favourites.length - 1 ? t('side.last') : undefined, run: () => change(f.id, { position: i + 1 }) },
    'divider',
    { label: t('side.remove'), icon: Trash2, run: () => forget(f) },
  ];
  return (
    <nav aria-label={t('side.label')} className="flex h-full min-h-0 flex-col overflow-auto py-1" {...drop}>
      {over && <p role="status" className="bg-tint px-3 py-1 text-small">{t('side.drop')}</p>}
      {marks.fault && !m && <div className="p-2 text-small text-soft">{marks.fault.message}</div>}
      <Part title={t('side.favourites')} open>
        {m && !favourites.length && <p className="px-3 pb-1 text-small text-soft">{t('side.noFavourites')}</p>}
        <ul aria-label={t('side.favourites')}>
          {favourites.map((f, i) => (
            <Line key={f.id} icon={f.gone ? TriangleAlert : f.folder ? Star : File} text={f.name} title={display(f.path)} on={f.path === path} note={f.gone ? t(f.folder ? 'side.gone' : 'side.goneFile') : undefined}
              run={() => (f.gone ? setDialog({ is: 'place', f }) : visit(f.path, f.folder))} drag={{ path: f.path, folder: f.folder }} {...(f.folder ? middle(f.path) : {})}
              menu={{ label: t('side.menu', { name: f.name }), items: () => menuOf(f, i) }} />
          ))}
        </ul>
      </Part>
      {!!m?.projects.length && (
        <Part title={t('side.projects')} open>
          <ul aria-label={t('side.projects')}>{m.projects.map((p) => <Line key={p.id} icon={Folder} text={p.name} title={display(p.path)} on={p.path === path} run={() => go(p.path)} drag={{ path: p.path, folder: true }} {...middle(p.path)} />)}</ul>
        </Part>
      )}
      <Part title={t('side.labels')} open={!!m?.labels.length}>
        <ul aria-label={t('side.labels')}>
          {m?.labels.map((l) => (
            <Line key={l.id} dot={l.colour} text={l.name} title={l.projectName ? t('side.ofProject', { name: l.projectName }) : undefined} note={l.projectName} count={l.count} run={() => setDialog({ is: 'items', l })}
              menu={l.mine === false ? undefined : { label: t('side.menu', { name: l.name }), items: () => [{ label: t('label.change'), icon: Tag, run: () => setDialog({ is: 'label', l }) }, { label: t('label.remove'), icon: Trash2, danger: true, run: () => dropLabel(l) }] }} />
          ))}
        </ul>
        <div className="px-2"><Button small variant="quiet" icon={Tag} onClick={() => setDialog({ is: 'label' })}>{t('label.new')}</Button></div>
      </Part>
      <Part title={t('side.recent')}>
        {m?.paused ? <p className="px-3 text-small text-soft">{t('side.paused')}</p> : m && !m.recent.length && <p className="px-3 text-small text-soft">{t('side.noRecent')}</p>}
        <ul aria-label={t('side.recent')}>
          {m?.recent.map((r) => <Line key={r.path} icon={r.gone ? TriangleAlert : r.folder ? Folder : File} text={name(r.path)} title={display(r.path)} note={r.gone ? t('side.goneFile') : nearest(r.path)} run={() => visit(r.path, r.folder)} drag={{ path: r.path, folder: r.folder }} />)}
        </ul>
        <div className="flex flex-wrap px-2">
          <Button small variant="quiet" icon={m?.paused ? Play : Pause} onClick={() => pauseRecent(!m?.paused)}>{t(m?.paused ? 'side.resume' : 'side.pause')}</Button>
          {!!m?.recent.length && <Button small variant="quiet" icon={Clock} onClick={clearRecent}>{t('side.clear')}</Button>}
        </div>
      </Part>
      {can('volumes.manage') && <Part title={t('side.volumes')}><Volumes /></Part>}
      <Part title={t('tree.label')} open><div className="h-80"><FolderTree label={t('tree.label')} selected={path} onSelect={(p) => p !== path && go(p)} /></div></Part>
      {dialog?.is === 'name' && <NameDialog f={dialog.f} onClose={close} />}
      {dialog?.is === 'place' && <PlaceDialog f={dialog.f} onClose={close} />}
      {dialog?.is === 'label' && <LabelDialog label={dialog.l} projects={m?.projects ?? []} onClose={close} />}
      {dialog?.is === 'items' && <ItemsDialog label={dialog.l} onClose={close} visit={(p, f) => { close(); visit(p, f); }} />}
    </nav>
  );
}

interface Volume { name: string; kind: string; label?: string; nameless?: boolean }

/** Volumes of containers. Their files lie behind the engine, so the containers show them. Asked only when somebody looks. */
function Volumes() {
  const t = useT('fil');
  const look = useWish<{ engines: { kind: string; name: string; use: string }[] }>('containers.list', {}, { on: ['engine.*'] });
  const engines = (look.data?.engines ?? []).filter((e) => e.use === 'full' || e.use === 'view');
  if (look.data && !engines.length) return <p className="px-3 text-small text-soft">{t('side.noEngine')}</p>;
  return <View state={look} skeleton="text">{() => <>{engines.map((e) => <VolumesOf key={e.kind} engine={e.kind} name={engines.length > 1 ? e.name : undefined} />)}</>}</View>;
}

function VolumesOf({ engine, name: title }: { engine: string; name?: string }) {
  const t = useT('fil');
  const state = useWish<{ volumes: Volume[] }>('volumes.list', { engine }, { on: ['volume.*', 'engine.*'] });
  return (
    <View state={state} skeleton="text">
      {(d) => {
        const list = d.volumes.filter((v) => v.kind === 'local');
        return list.length
          ? <ul aria-label={title ? `${t('side.volumes')}: ${title}` : t('side.volumes')}>{list.map((v) => <Line key={v.name} icon={Box} text={v.label || (v.nameless ? v.name.slice(0, 12) : v.name)} title={v.name} note={title} run={() => void openApp('containers', { section: 'volumes', on: engine, volume: v.name, path: undefined })} />)}</ul>
          : <p className="px-3 text-small text-soft">{t('side.noVolumes')}</p>;
      }}
    </View>
  );
}

/** The same list for windows without room for a side. */
export function Places(p: Props) {
  const t = useT('fil');
  const [open, setOpen] = useState(false);
  return (
    <Popover label={t('side.label')} open={open} onOpenChange={setOpen} trigger={<IconButton icon={Star} label={t('side.label')} />}>
      <div className="-m-2 h-96"><Side {...p} go={(path, show) => { setOpen(false); p.go(path, show); }} /></div>
    </Popover>
  );
}

const Part = ({ title, open, children }: { title: string; open?: boolean; children: ReactNode }) => <section aria-label={title} className="shrink-0 px-1 pb-1"><Disclosure title={title} open={open}>{children}</Disclosure></section>;

export const Dot = ({ colour }: { colour: string }) => <span aria-hidden className="inline-block size-2.5 shrink-0 rounded-full" style={{ backgroundColor: envColours[colour as keyof typeof envColours] ?? envColours.graphite }} />;

function Line({ icon: Icon = House, dot, text, title, note, count, on, run, menu, drag, onAuxClick }: {
  icon?: typeof Folder; dot?: string; text: string; title?: string; note?: string; count?: number; on?: boolean; run: () => void; menu?: { label: string; items: () => MenuItem[] }; drag?: FileRef; onAuxClick?: (e: React.MouseEvent) => void;
}) {
  return (
    <li className={`flex items-center rounded-sm ${on ? 'bg-tint' : 'hover:bg-hover'}`}>
      <LineButton title={title} current={on} onClick={run} onAuxClick={onAuxClick} onDragStart={drag && ((e) => startFileDrag(e, [drag]))}>
        {dot ? <Dot colour={dot} /> : <Icon size={16} aria-hidden className="shrink-0 text-soft" />}
        <span className="min-w-0 truncate">{text}</span>
        {note && <span className="min-w-0 flex-1 truncate text-small text-soft">{note}</span>}
        {count !== undefined && <span className="ml-auto text-small text-soft tabular-nums">{count}</span>}
      </LineButton>
      {menu && <Menu align="end" trigger={<IconButton small plain icon={MoreHorizontal} label={menu.label} />} items={menu.items} />}
    </li>
  );
}

function NameDialog({ f, onClose }: { f: Favourite; onClose: () => void }) {
  const t = useT('fil');
  const [text, setText] = useState(f.name);
  return (
    <Dialog open onClose={onClose} size="small" title={t('side.rename')} description={t('side.renameNote')}>
      <Form submit={t('side.rename')} onCancel={onClose} onSubmit={() => { onClose(); change(f.id, { name: text.trim() }); }}>
        <Field label={t('name')} required><TextInput autoFocus maxLength={60} value={text} onChange={setText} /></Field>
      </Form>
    </Dialog>
  );
}

function PlaceDialog({ f, onClose }: { f: Favourite; onClose: () => void }) {
  const t = useT('fil');
  const [to, setTo] = useState(parentOf(f.path));
  // A file keeps its name; only its folder is chosen.
  const path = f.folder ? to : join(to, baseOf(f.path));
  return (
    <Dialog open onClose={onClose} title={f.gone ? t(f.folder ? 'side.gone' : 'side.goneFile') : t('side.repoint')} description={t('side.was', { path: display(f.path) })}>
      <Form submit={t('side.use', { name: name(path) })} onCancel={onClose} onSubmit={() => { onClose(); change(f.id, { path }); }}>
        <div className="h-64 overflow-hidden rounded-md border border-line"><FolderTree label={t('send.folders')} selected={to} onSelect={setTo} /></div>
        {f.gone && <div><Button icon={Trash2} onClick={() => { onClose(); forget(f); }}>{t('side.remove')}</Button></div>}
      </Form>
    </Dialog>
  );
}

export function LabelDialog({ label, projects, onClose, onMade }: { label?: Label; projects: { id: string; name: string }[]; onClose: () => void; onMade?: (l: Label) => void }) {
  const t = useT('fil');
  const [text, setText] = useState(label?.name ?? '');
  const [colour, setColour] = useState<string>(label?.colour ?? 'blue');
  const [project, setProject] = useState(label?.project ?? '');
  const save = saveLabel.use((l) => { onClose(); onMade?.(l); });
  return (
    <Dialog open onClose={onClose} size="small" title={t(label ? 'label.change' : 'label.new')} description={t('label.note')}>
      <Form submit={t(label ? 'label.save' : 'label.make')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ id: label?.id, name: text.trim(), colour, project: project || undefined })}>
        <Field label={t('name')} required><TextInput autoFocus maxLength={40} value={text} onChange={(v) => { setText(v); save.clear(); }} /></Field>
        <Field label={t('label.colour')} required><Select value={colour} onChange={setColour} options={colours.map((c) => ({ value: c, label: t(`label.colours.${c}`) }))} /></Field>
        {!label && projects.length > 0 && <Field label={t('label.for')} required><Select value={project} onChange={setProject} options={[{ value: '', label: t('label.mine') }, ...projects.map((p) => ({ value: p.id, label: t('label.project', { name: p.name }) }))]} /></Field>}
      </Form>
    </Dialog>
  );
}

function ItemsDialog({ label, onClose, visit }: { label: Label; onClose: () => void; visit: (path: string, folder?: boolean) => void }) {
  const t = useT('fil');
  const items = useWish<{ path: string; folder?: boolean; gone?: boolean }[]>('files.label.items', { id: label.id }, { on: ['file.*'] });
  return (
    <Dialog open onClose={onClose} title={t('label.items', { name: label.name })} description={label.projectName ? t('side.ofProject', { name: label.projectName }) : undefined}>
      <View state={items} isEmpty={(l) => !l.length} empty={{ icon: Tag, title: t('label.empty'), body: t('label.emptyBody') }}>
        {(l) => <ul aria-label={t('label.items', { name: label.name })} className="max-h-96 overflow-auto">{l.map((x) => <Line key={x.path} icon={x.gone ? TriangleAlert : x.folder ? Folder : File} text={name(x.path)} title={display(x.path)} note={x.gone ? t('side.goneFile') : nearest(x.path)} run={() => visit(x.path, x.folder)} />)}</ul>}
      </View>
    </Dialog>
  );
}
