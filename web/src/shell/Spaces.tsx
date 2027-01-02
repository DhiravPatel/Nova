import { Ellipsis, FolderKanban, Layers, Plus, RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { useAction } from '@/sdk/action.ts';
import { useWish } from '@/sdk/cache.ts';
import { format } from '@/sdk/format.ts';
import { can } from '@/sdk/me.ts';
import { ask } from '@/sdk/questions.ts';
import { useStore } from '@/sdk/store.ts';
import { cx } from '@/ui/base.ts';
import { Button, Dialog, FaultNotice, Field, Form, Menu, IconButton, Select, TextInput, Tooltip, type MenuItem } from '@/ui';
import { area, BIN_DAYS, desk, placeAll, spaceOf, SPACES, type Desk, type Space } from './desk.ts';
import { keysOf } from './keymap.ts';
import { spacesOpen } from './panels.ts';
import { allowedApp } from './registry.ts';
import { addSpace, changeSpace, emptyBin, goSpace, openProjectSpace, removeSpace, restoreSpace, spaceName, templateOf, windowsIn } from './spaces.ts';
import { useShell } from './texts.ts';

/** The workspace that is shown, in the bar. */
export function SpaceButton({ className }: { className: string }) {
  const t = useShell();
  const d = useStore(desk);
  const s = spaceOf(d);
  if (d.spaces.length < 2 && !s.name && !d.bin.length) {
    return <Tooltip text={t('spaces.title')} keys={keysOf('spaces')}><button type="button" aria-label={t('spaces.title')} onClick={() => spacesOpen.set(true)} className={className}><Layers size={17} aria-hidden /></button></Tooltip>;
  }
  const name = spaceName(d, s);
  return (
    <Tooltip text={t('spaces.title')} keys={keysOf('spaces')}>
      <button type="button" aria-label={t('spaces.button', { name })} onClick={() => spacesOpen.set(true)} className={cx(className, 'min-w-0 shrink')}>
        <Layers size={17} aria-hidden /><span className="max-w-32 truncate max-md:hidden">{name}</span>
      </button>
    </Tooltip>
  );
}

/** A small picture of where the windows lie. It shows no contents. */
function Preview({ d, s }: { d: Desk; s: Space }) {
  const a = useStore(area);
  const boxes = placeAll({ ...d, space: s.id }, a, 8);
  const l = windowsIn(d, s).filter((w) => !w.min).sort((x, y) => d.stack.indexOf(x.id) - d.stack.indexOf(y.id)).slice(-12);
  return (
    <span aria-hidden className="relative block aspect-[16/9] w-full overflow-hidden rounded-sm border border-line bg-ground">
      {l.map((w) => {
        const b = boxes.get(w.id)!;
        const Icon = allowedApp(w.app)?.icon;
        return <span key={w.id} className="absolute flex items-center justify-center overflow-hidden rounded-[2px] border border-edge bg-panel text-soft" style={{ left: `${(b.x / a.w) * 100}%`, top: `${(b.y / a.h) * 100}%`, width: `${(b.w / a.w) * 100}%`, height: `${(b.h / a.h) * 100}%` }}>{Icon && <Icon size={14} />}</span>;
      })}
    </span>
  );
}

export function SpacesDialog() {
  const t = useShell();
  const open = useStore(spacesOpen);
  return <Dialog open={open} onClose={() => spacesOpen.set(false)} title={t('spaces.title')} description={t('spaces.about')} size="large">{open && <Overview />}</Dialog>;
}

function Overview() {
  const t = useShell();
  const d = useStore(desk);
  const [edit, setEdit] = useState<Space | 'new' | null>(null);
  const save = useAction<{ project: string; workspace: unknown }>('desktop.workspace.set', { done: () => t('spaces.standardSaved') });
  if (edit) return <EditSpace key={edit === 'new' ? 'new' : edit.id} space={edit === 'new' ? null : edit} onClose={() => setEdit(null)} />;
  const go = (s: Space) => { spacesOpen.set(false); goSpace(s.id); };
  const items = (s: Space): MenuItem[] => [
    { label: t('spaces.change'), run: () => setEdit(s) },
    ...(s.project && s.id === d.space && can('projects.edit') ? [{ label: t('spaces.standard'), run: async () => {
      if (await ask({ title: t('spaces.standardAsk', { name: s.project!.name }), body: t('spaces.standardBody'), verb: t('spaces.standardVerb') }) === 'yes') await save.run({ project: s.project!.id, workspace: templateOf(desk.get()) });
    } }] : []),
    ...(d.spaces.length > 1 ? ['divider' as const, { label: t('spaces.remove'), danger: true, run: () => removeSpace(s.id) }] : []),
  ];
  return (
    <>
      <ul className="grid grid-cols-[repeat(auto-fill,minmax(12rem,1fr))] gap-3">
        {d.spaces.map((s, i) => {
          const name = spaceName(d, s);
          const here = s.id === d.space;
          return (
            <li key={s.id} className={cx('rounded-md border p-2', here ? 'border-accent bg-tint' : 'border-line')}>
              <button type="button" onClick={() => go(s)} aria-current={here || undefined} aria-label={t('spaces.open', { name, count: windowsIn(d, s).length })} autoFocus={here} className="block w-full rounded-sm text-start"><Preview d={d} s={s} /></button>
              <div className="mt-1 flex items-center gap-1">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-semibold">{name}</p>
                  <p className="truncate text-small text-soft">{s.project ? s.project.name : t('spaces.count', { count: windowsIn(d, s).length })}{i < 9 && d.spaces.length > 1 && ` · Alt+${i + 1}`}</p>
                </div>
                <Menu align="end" items={() => items(s)} trigger={<IconButton small plain icon={Ellipsis} label={t('spaces.more', { name })} />} />
              </div>
            </li>
          );
        })}
      </ul>
      <div className="mt-4"><Button icon={Plus} onClick={() => setEdit('new')} disabledReason={d.spaces.length >= SPACES ? t('spaces.full', { count: SPACES }) : undefined}>{t('spaces.new')}</Button></div>
      {d.bin.length > 0 && (
        <section className="mt-5 border-t border-line pt-3">
          <div className="flex items-center justify-between gap-2"><h3 className="font-semibold">{t('spaces.bin')}</h3><Button small variant="quiet" onClick={async () => { if (await ask({ title: t('spaces.binEmptyAsk'), body: t('spaces.binEmptyBody'), verb: t('spaces.binEmpty'), danger: true }) === 'yes') emptyBin(); }}>{t('spaces.binEmpty')}</Button></div>
          <ul className="mt-1 divide-y divide-line">
            {d.bin.toReversed().map((b) => (
              <li key={b.space.id + b.at} className="flex items-center gap-2 py-1.5">
                <span className="min-w-0 flex-1"><span className="block truncate">{b.space.name}</span><span className="block text-small text-soft">{t('spaces.binUntil', { count: b.windows.length, date: format.date(b.at + BIN_DAYS * 86_400_000) })}</span></span>
                <Button small icon={RotateCcw} onClick={() => { restoreSpace(b.space.id); spacesOpen.set(false); }}>{t('spaces.restore')}<span className="sr-only"> {b.space.name}</span></Button>
              </li>
            ))}
          </ul>
        </section>
      )}
    </>
  );
}

function EditSpace({ space, onClose }: { space: Space | null; onClose: () => void }) {
  const t = useShell();
  const d = desk.get();
  const [name, setName] = useState(space ? spaceName(d, space) : t('spaces.numbered', { n: d.spaces.length + 1 }));
  const [typed, setTyped] = useState(!!space);
  const [project, setProject] = useState(space?.project?.id ?? '');
  const may = can('projects.read');
  const l = useWish<{ projects: { id: string; name: string; path?: string }[] }>('projects.list', {}, { enabled: may, on: 'project.*' });
  const wrong = () => (!name.trim() || [...name.trim()].length > 40 ? t('spaces.nameRule') : null);
  const projects = l.data?.projects ?? [];
  const choose = (id: string) => {
    setProject(id);
    // The project gives its name until the person writes one.
    if (!typed && id) setName(projects.find((p) => p.id === id)!.name.slice(0, 40));
  };
  const submit = () => {
    if (wrong()) return;
    const p = projects.find((x) => x.id === project);
    const tied = p ? { id: p.id, name: p.name, ...(p.path && { path: p.path }) } : project && space?.project?.id === project ? space.project : undefined;
    if (space) changeSpace(space.id, { name, project: tied });
    else if (tied && !d.spaces.some((s) => s.project?.id === tied.id)) void openProjectSpace(tied).then(() => changeSpace(desk.get().space, { name }));
    else if (!addSpace({ name, ...(tied && { project: tied }) })) return;
    if (!space) spacesOpen.set(false);
    onClose();
  };
  return (
    <Form submit={space ? t('spaces.save') : t('spaces.create')} onCancel={onClose} onSubmit={submit}>
      <Field label={t('spaces.name')} hint={t('spaces.nameHint')} required check={wrong}><TextInput value={name} onChange={(v) => { setTyped(true); setName(v); }} /></Field>
      {may && (l.fault ? <FaultNotice fault={l.fault} /> : (
        <Field label={t('spaces.tied')} hint={t('spaces.tiedHint')}>
          <Select value={project} onChange={choose} options={[{ value: '', label: t('spaces.nothing') }, ...projects.map((p) => ({ value: p.id, label: p.name, icon: FolderKanban })), ...(space?.project && !projects.some((p) => p.id === space.project!.id) ? [{ value: space.project.id, label: space.project.name }] : [])]} />
        </Field>
      ))}
    </Form>
  );
}
